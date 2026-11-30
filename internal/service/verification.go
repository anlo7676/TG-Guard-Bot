package service

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"

	"tgguard/internal/domain"
	"tgguard/internal/i18n"
	"tgguard/internal/state"
	"tgguard/internal/store"
)

func verifyLock(chat, user int64) string { return fmt.Sprintf("verify:lock:%d:%d", chat, user) }
func (s *Service) Join(ctx context.Context, chat domain.Chat, u domain.User) error {
	if chat.Type != "supergroup" || u.IsBot {
		return nil
	}
	if e := s.Group(ctx, chat); e != nil {
		return e
	}
	if ok, e := s.Store.GroupAuthorized(ctx, chat.ID); e != nil || !ok {
		return e
	}
	if e := s.Store.Join(ctx, chat.ID, u, "member"); e != nil {
		return e
	}
	protected, e := s.Protected(ctx, chat.ID, u)
	if e != nil {
		return e
	}
	settings, e := s.Store.Settings(ctx, chat.ID)
	if e != nil {
		return e
	}
	kind, e := s.Store.ListStatus(ctx, chat.ID, u.ID, u.Username)
	if e != nil {
		return e
	}
	if kind == "black" {
		return s.Punish(ctx, store.Log{EventKey: fmt.Sprintf("blackjoin:%d:%d:%d", chat.ID, u.ID, time.Now().Unix()/60), ChatID: chat.ID, UserID: u.ID, Decision: domain.Decision{Action: "ban", Reason: "blacklist"}, Source: "blacklist"}, 0)
	}
	if !protected {
		if result, matched := s.automaticProfile(ctx, chat.ID, u.ID, settings, true); matched {
			l, err := s.profileLog(ctx, chat.ID, u.ID, 0, fmt.Sprintf("profile-join:%d:%d:%d", chat.ID, u.ID, time.Now().Unix()/60), result)
			if err != nil {
				return err
			}
			return s.Punish(ctx, l, 0)
		}
	}
	if protected || !settings.VerificationEnabled {
		return s.welcomeOnly(ctx, chat, u, settings)
	}
	unlock, e := s.State.Lock(ctx, verifyLock(chat.ID, u.ID), 60*time.Second)
	if e != nil {
		return e
	}
	defer unlock()
	alreadyVerified, e := s.Store.VerifiedCurrentJoin(ctx, chat.ID, u.ID)
	if e != nil {
		return e
	}
	if busy, e := s.Store.VerificationTakenOver(ctx, chat.ID, u.ID); e != nil || busy {
		if e != nil {
			return e
		}
		return fmt.Errorf("成员权限正在处理中，请稍后重试")
	}
	if alreadyVerified {
		return nil
	}
	v, e := s.Store.ActiveVerification(ctx, chat.ID, u.ID)
	if e != nil && e != sql.ErrNoRows {
		return e
	}
	if e == sql.ErrNoRows {
		token, e := state.Token()
		if e != nil {
			return e
		}
		v = store.Verification{Token: token, ChatID: chat.ID, UserID: u.ID, Type: settings.VerificationType, Status: "pending", FailAction: settings.VerificationFailAction, ExpiresAt: time.Now().UTC().Add(time.Duration(settings.VerificationTimeout) * time.Second)}
		if e = prepareVerification(&v, settings.Language); e != nil {
			return e
		}
		if e = s.Store.CreateVerification(ctx, v); e != nil {
			return e
		}
	}
	if v.Status != "pending" {
		return nil
	}
	// Persist first so a crash after restriction can still be recovered by the timeout worker.
	if e = s.executor().Restrict(ctx, chat.ID, u.ID, 0); e != nil {
		return e
	}
	if v.PromptID == 0 {
		markup := map[string]any{"inline_keyboard": [][]map[string]string{{{"text": i18n.Text(settings.Language, "verify_button"), "url": "https://t.me/" + s.Bot.Username + "?start=verify_" + v.Token}}}}
		id, e := s.sendWelcome(ctx, chat, u, settings, true, markup)
		if e != nil {
			return e
		}
		if e = s.Store.VerificationPrompt(ctx, v.Token, id); e != nil {
			return e
		}
	}
	return s.State.Put(ctx, "verify:"+v.Token, v, time.Until(v.ExpiresAt)+time.Minute)
}

func prepareVerification(v *store.Verification, language string) error {
	var answer string
	switch v.Type {
	case "math":
		a, err := rand.Int(rand.Reader, big.NewInt(19))
		if err != nil {
			return err
		}
		b, err := rand.Int(rand.Reader, big.NewInt(19))
		if err != nil {
			return err
		}
		x, y := a.Int64()+1, b.Int64()+1
		v.Question = fmt.Sprintf("%d + %d = ?", x, y)
		answer = strconv.FormatInt(x+y, 10)
	case "button":
		v.Question = i18n.Text(language, "human_question")
		answer = "human"
	case "channel":
		answer = "joined"
	default:
		return fmt.Errorf("unknown verification type %q", v.Type)
	}
	v.AnswerHash = store.HashAnswer(v.Token, answer)
	return nil
}

func (s *Service) StartVerification(ctx context.Context, m domain.Message, token string) error {
	if m.Chat.Type != "private" || m.From == nil {
		return nil
	}
	v, e := s.Store.Verification(ctx, token)
	if e == sql.ErrNoRows {
		return s.Say(ctx, m.Chat.ID, "zh_CN", "invalid_verify")
	}
	if e != nil {
		return e
	}
	if v.UserID == m.From.ID && v.Status == "verified" {
		return s.text(ctx, m.Chat.ID, "这次验证已完成，无需重复验证；重新入群请使用新的验证链接。")
	}
	if v.UserID != m.From.ID {
		return s.text(ctx, m.Chat.ID, "这不是你的入群验证，无需操作。只有该验证对应的新成员可以完成验证。")
	}
	if v.Status == "cancelled" || v.Status == "releasing" {
		return s.text(ctx, m.Chat.ID, "这次验证已结束或由管理员接管。如仍无法发言，请联系群管理员处理。")
	}
	if v.Status != "pending" || time.Now().After(v.ExpiresAt) {
		if v.FailAction == "mute" && (v.Status == "expired" || v.Status == "expiring" || v.Status == "pending") {
			return s.SelfVerificationMenu(ctx, m)
		}
		return s.Say(ctx, m.Chat.ID, "zh_CN", "invalid_verify")
	}
	if ok, e := s.Store.GroupAuthorized(ctx, v.ChatID); e != nil {
		return e
	} else if !ok {
		return s.text(ctx, m.Chat.ID, "该群授权已暂停，验证已停止。")
	}
	member, e := s.Bot.Member(ctx, v.ChatID, v.UserID)
	if e != nil {
		return e
	}
	if !member.Present() {
		return s.Say(ctx, m.Chat.ID, "zh_CN", "invalid_verify")
	}
	settings, e := s.Store.Settings(ctx, v.ChatID)
	if e != nil {
		return e
	}
	if v.Type == "channel" {
		return s.channelVerificationPrompt(ctx, v.UserID, token, settings, "channel_question")
	}
	var markup any
	if v.Type == "button" {
		markup = map[string]any{"inline_keyboard": [][]map[string]string{{{"text": i18n.Text(settings.Language, "robot"), "callback_data": "v:" + token + ":robot"}, {"text": i18n.Text(settings.Language, "human"), "callback_data": "v:" + token + ":human"}, {"text": i18n.Text(settings.Language, "skip"), "callback_data": "v:" + token + ":skip"}}}}
	} else {
		markup = map[string]any{"force_reply": true, "selective": true}
	}
	id, e := s.Bot.Send(ctx, m.Chat.ID, i18n.Text(settings.Language, "answer_hint", v.Question), markup, 0)
	if e != nil {
		return e
	}
	return s.State.Put(ctx, fmt.Sprintf("verify:prompt:%d:%d", m.From.ID, id), token, time.Until(v.ExpiresAt))
}
func (s *Service) VerificationReply(ctx context.Context, m domain.Message) error {
	if m.From == nil || m.Reply == nil || m.Reply.From == nil || m.Reply.From.ID != s.Bot.ID {
		return s.Home(ctx, m)
	}
	var token string
	if e := s.State.Get(ctx, fmt.Sprintf("verify:prompt:%d:%d", m.From.ID, m.Reply.ID), &token); e != nil {
		if !errors.Is(e, redis.Nil) {
			return e
		}
		return s.text(ctx, m.Chat.ID, "这条操作提示已过期或不再有效。设置操作请重新打开对应菜单；入群验证请打开私聊主菜单的「自助验证」，或发送 /verify。")
	}
	return s.AnswerVerification(ctx, token, m.From.ID, strings.TrimSpace(m.Text), fmt.Sprintf("message:%d:%d", m.Chat.ID, m.ID))
}
func (s *Service) AnswerVerification(ctx context.Context, token string, user int64, answer string, events ...string) error {
	v, e := s.Store.Verification(ctx, token)
	if e == sql.ErrNoRows {
		return s.Say(ctx, user, "zh_CN", "invalid_verify")
	}
	if e != nil {
		return e
	}
	if v.UserID != user {
		return s.text(ctx, user, "这不是你的入群验证，不能替他人提交答案。")
	}
	unlock, e := s.State.Lock(ctx, verifyLock(v.ChatID, user), 60*time.Second)
	if e != nil {
		return e
	}
	defer unlock()
	v, e = s.Store.Verification(ctx, token)
	if e != nil {
		return e
	}
	if v.Status == "verified" {
		return s.text(ctx, user, "你已通过这次验证，无需重复提交。")
	}
	if v.Status == "cancelled" || v.Status == "releasing" {
		return s.text(ctx, user, "这次验证已结束或由管理员接管。如仍无法发言，请联系群管理员处理。")
	}
	if !strings.HasPrefix(v.Token, "self_") {
		if busy, e := s.Store.VerificationTakenOver(ctx, v.ChatID, v.UserID); e != nil || busy {
			if e != nil {
				return e
			}
			return s.text(ctx, user, "管理员正在处理你的发言权限，请稍后重试。")
		}
	}
	if v.Status == "completing" {
		return s.finishVerification(ctx, v)
	}
	if v.Type == "channel" && v.Status == "pending" && time.Now().Before(v.ExpiresAt) {
		settings, err := s.Store.Settings(ctx, v.ChatID)
		if err != nil {
			return err
		}
		if answer != "joined" {
			return s.channelVerificationPrompt(ctx, user, token, settings, "channel_question")
		}
		ok, err := s.verificationChannelMember(ctx, user, settings)
		if err != nil {
			slog.Warn("channel verification unavailable", "chat_id", v.ChatID, "error", err)
			return s.Say(ctx, user, settings.Language, "channel_unavailable")
		}
		if !ok {
			return s.channelVerificationPrompt(ctx, user, token, settings, "channel_not_joined")
		}
	}
	v, e = s.Store.Answer(ctx, token, user, answer, events...)
	if errors.Is(e, store.ErrVerification) {
		return s.Say(ctx, user, "zh_CN", "invalid_verify")
	}
	if e != nil {
		return e
	}
	return s.finishVerification(ctx, v)
}

func verificationTerminal(status string) bool {
	return status == "verified" || status == "expired" || status == "cancelled" || status == "blocked" || status == "left"
}
func (s *Service) finishVerification(ctx context.Context, v store.Verification) error {
	if strings.HasPrefix(v.Token, "self_") {
		return s.finishSelfVerification(ctx, v)
	}
	if verificationTerminal(v.Status) {
		settings, e := s.Store.Settings(ctx, v.ChatID)
		if e != nil {
			return e
		}
		return s.finishVerificationNotices(ctx, v, settings)
	}

	if busy, e := s.Store.VerificationTakenOver(ctx, v.ChatID, v.UserID); e != nil || busy {
		if e != nil {
			return e
		}
		return fmt.Errorf("verification awaiting punishment reconciliation")
	}
	m, e := s.Bot.Member(ctx, v.ChatID, v.UserID)
	if e != nil {
		return e
	}
	settings, e := s.Store.Settings(ctx, v.ChatID)
	if e != nil {
		return e
	}
	authorized, e := s.Store.GroupAuthorized(ctx, v.ChatID)
	if e != nil {
		return e
	}
	status := "expired"
	if !authorized || !settings.VerificationEnabled || v.Status == "releasing" {
		if m.Status == "restricted" {
			if e = s.executor().Restore(ctx, v.ChatID, v.UserID); e != nil {
				return e
			}
		}
		if v.KickStarted && v.FailAction == "kick" {
			if e = s.releaseKick(ctx, v.ChatID, v.UserID); e != nil {
				return e
			}
		}
		status = "cancelled"
	} else if v.Status == "completing" {
		if !m.Present() {
			status = "left"
		} else {
			kind, e := s.Store.ListStatus(ctx, v.ChatID, v.UserID, m.User.Username)
			if e != nil {
				return e
			}
			if kind == "black" && !m.Admin() && !s.IsSuperAdmin(v.UserID) {
				if e = s.executor().Ban(ctx, v.ChatID, v.UserID); e != nil {
					return e
				}
				status = "blocked"
			} else {
				if !m.Admin() {
					if e = s.executor().Restore(ctx, v.ChatID, v.UserID); e != nil {
						return e
					}
				}
				status = "verified"
			}
		}
	} else if v.Status == "expiring" {
		protected, e := s.Protected(ctx, v.ChatID, m.User)
		if e != nil {
			return e
		}
		if protected && m.Status == "restricted" {
			if e = s.executor().Restore(ctx, v.ChatID, v.UserID); e != nil {
				return e
			}
			status = "cancelled"
		}
		if !protected {
			// Always finish the unban half of a kick, including retries after a partial failure.
			if v.FailAction == "kick" {
				if m.Present() {
					if e = s.Store.BeginVerificationKick(ctx, v.Token); e != nil {
						return e
					}
					v.KickStarted = true
					if e = s.executor().Ban(ctx, v.ChatID, v.UserID); e != nil {
						return e
					}
				}
				if v.KickStarted {
					if e = s.releaseKick(ctx, v.ChatID, v.UserID); e != nil {
						return e
					}
				}
			} else if v.FailAction == "ban" && m.Present() {
				if e = s.executor().Ban(ctx, v.ChatID, v.UserID); e != nil {
					return e
				}
			}
		}
	} else {
		return nil
	}
	// Keep completing recoverable until the group welcome has been delivered.
	if status == "verified" && settings.WelcomeEnabled {
		// Remove the obsolete challenge before publishing the successful-join welcome.
		// Retain its durable ID until the whole workflow finishes so failures can retry.
		if v.PromptID > 0 {
			if e = s.executor().Delete(ctx, v.ChatID, v.PromptID); e != nil {
				return e
			}
			v.PromptID = 0
		}
		var chat domain.Chat
		if e = s.Bot.Call(ctx, "getChat", map[string]any{"chat_id": v.ChatID}, &chat); e != nil {
			return e
		}
		chat.ID = v.ChatID
		if e = s.welcomeLocked(ctx, chat, m.User, settings); e != nil {
			return e
		}
	}
	if e = s.Store.FinishVerification(ctx, v, status); e != nil {
		return e
	}
	if e = s.State.R.Del(ctx, "verify:"+v.Token).Err(); e != nil {
		slog.Warn("verification cache cleanup failed", "error", e)
	}
	v.Status = status
	return s.finishVerificationNotices(ctx, v, settings)
}
func (s *Service) finishVerificationNotices(ctx context.Context, v store.Verification, settings domain.Settings) error {
	done, e := s.Store.VerificationNoticesDone(ctx, v.Token)
	if e != nil || done {
		return e
	}
	if v.PromptID > 0 {
		if e := s.executor().Delete(ctx, v.ChatID, v.PromptID); e != nil {
			return e
		}
	}
	if v.Status == "verified" {
		if e := s.Say(ctx, v.UserID, settings.Language, "verified"); e != nil {
			return e
		}
	}
	if e := s.Store.FinishVerificationNotices(ctx, v.Token); e != nil {
		return e
	}
	s.LogChannel(ctx, v.ChatID, fmt.Sprintf("验证记录：用户 %d，状态 %s", v.UserID, v.Status))
	return nil
}

func (s *Service) SweepVerification(ctx context.Context) error {
	vs, e := s.Store.DueVerifications(ctx)
	if e != nil {
		return e
	}
	recoverGroups(ctx, vs, func(v store.Verification) int64 { return v.ChatID }, func(ctx context.Context, v store.Verification) {
		if ctx.Err() != nil {
			return
		}
		c, cancel := context.WithTimeout(ctx, 8*time.Second)
		unlock, e := s.State.Lock(c, verifyLock(v.ChatID, v.UserID), 60*time.Second)
		if e == nil {
			current, readErr := s.Store.Verification(c, v.Token)
			if readErr != nil {
				e = readErr
			} else if current.Status == "completing" || current.Status == "expiring" || current.Status == "releasing" || verificationTerminal(current.Status) {
				e = s.finishVerification(c, current)
			}
			unlock()
		}
		cancel()
		if e != nil {
			slog.Error("verification recovery failed", "chat_id", v.ChatID, "user_id", v.UserID, "error", e)
			c, done := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			if retryErr := s.Store.VerificationRetry(c, v.Token, e); retryErr != nil {
				slog.Error("verification retry scheduling failed", "error", retryErr)
			}
			done()
		}
	})
	return nil
}

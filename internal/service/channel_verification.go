package service

import (
	"context"
	"fmt"

	"tgguard/internal/domain"
	"tgguard/internal/i18n"
)

// Query Telegram directly: a cached membership must not grant verification.
func (s *Service) verificationChannelMember(ctx context.Context, user int64, settings domain.Settings) (bool, error) {
	if settings.VerificationChannelID == 0 || settings.VerificationChannelURL == "" {
		return false, fmt.Errorf("channel verification target is missing")
	}
	var chat domain.Chat
	if err := s.Bot.Call(ctx, "getChat", map[string]any{"chat_id": settings.VerificationChannelID}, &chat); err != nil {
		return false, err
	}
	if chat.Type != "channel" {
		return false, fmt.Errorf("verification target is not a channel")
	}
	bot, err := s.Bot.Member(ctx, settings.VerificationChannelID, s.Bot.ID)
	if err != nil {
		return false, err
	}
	if !bot.Admin() {
		return false, fmt.Errorf("bot must be a channel administrator")
	}
	member, err := s.Bot.Member(ctx, settings.VerificationChannelID, user)
	return err == nil && member.Present(), err
}

func (s *Service) channelVerificationPrompt(ctx context.Context, user int64, token string, settings domain.Settings, messageKey string) error {
	if settings.VerificationChannelID == 0 || settings.VerificationChannelURL == "" {
		return s.Say(ctx, user, settings.Language, "channel_unavailable")
	}
	rows := [][]map[string]string{
		{{"text": i18n.Text(settings.Language, "channel_join"), "url": settings.VerificationChannelURL}},
		{{"text": i18n.Text(settings.Language, "channel_confirm"), "callback_data": "v:" + token + ":joined"}},
	}
	_, err := s.Bot.Send(ctx, user, i18n.Text(settings.Language, messageKey), map[string]any{"inline_keyboard": rows}, 0)
	return err
}

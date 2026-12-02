package store

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
)

func (s *Store) LearnProfileAvatar(ctx context.Context, chat, user int64, hash, domain string, signature []byte) error {
	b, err := hex.DecodeString(hash)
	if err != nil || len(b) != 32 || chat >= 0 || user <= 0 || domain == "" || len(signature) > 3077 {
		return errors.New("invalid avatar sample")
	}
	// ASCII encoding keeps Web JSON backup/restore lossless (binary -> UTF-8
	// strings would corrupt arbitrary signature bytes).
	var encoded any
	if len(signature) > 0 {
		encoded = base64.RawStdEncoding.EncodeToString(signature)
	}
	_, err = s.DB.ExecContext(ctx, `INSERT INTO profile_avatar_samples(chat_id,avatar_hash,source_user_id,matched_domain,visual_signature) VALUES(?,?,?,?,?) ON DUPLICATE KEY UPDATE visual_signature=COALESCE(VALUES(visual_signature),visual_signature)`, chat, hash, user, domain, encoded)
	return err
}

type ProfileAvatarSample struct {
	Hash, Domain string
	Signature    []byte
}

func (s *Store) ProfileAvatarSamples(ctx context.Context, chat int64, after string) ([]ProfileAvatarSample, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT avatar_hash,matched_domain,visual_signature FROM profile_avatar_samples WHERE chat_id=? AND avatar_hash>? AND visual_signature IS NOT NULL ORDER BY avatar_hash LIMIT 100`, chat, after)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ProfileAvatarSample{}
	for rows.Next() {
		var sample ProfileAvatarSample
		var encoded string
		if err := rows.Scan(&sample.Hash, &sample.Domain, &encoded); err != nil {
			return nil, err
		}
		sample.Signature, err = base64.RawStdEncoding.DecodeString(encoded)
		if err != nil {
			return nil, errors.New("invalid stored avatar signature")
		}
		out = append(out, sample)
	}
	return out, rows.Err()
}

func (s *Store) ProfileAvatarDomain(ctx context.Context, chat int64, hash string) (string, error) {
	var domain string
	err := s.DB.QueryRowContext(ctx, `SELECT matched_domain FROM profile_avatar_samples WHERE chat_id=? AND avatar_hash=?`, chat, hash).Scan(&domain)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return domain, err
}

func (s *Store) ProfilePunishmentStatus(ctx context.Context, key string) (string, error) {
	var status string
	err := s.DB.QueryRowContext(ctx, `SELECT status FROM punishments WHERE event_key=?`, key).Scan(&status)
	return status, err
}

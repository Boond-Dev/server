package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/boond-dev/server/internal/domain"
	"github.com/boond-dev/server/internal/platform"
	"github.com/jackc/pgx/v5"
)

type EmailToken struct {
	UserID  int64
	Email   string
	Purpose string
	Payload map[string]any
}

func (s *Store) CreateEmailToken(ctx context.Context, userID int64, purpose, email string, payload map[string]any, ttl time.Duration) (string, error) {
	token := platform.RandomToken(32)
	raw, _ := json.Marshal(payload)
	_, err := s.DB.Exec(ctx, `INSERT INTO email_tokens (user_id, purpose, token_hash, email, payload, expires_at)
		VALUES ($1,$2,$3,$4,$5::jsonb,$6)`,
		userID, purpose, platform.TokenHash(token), email, string(raw), time.Now().Add(ttl))
	return token, err
}

func (s *Store) ConsumeEmailToken(ctx context.Context, token, purpose string) (*EmailToken, error) {
	var out EmailToken
	var email *string
	var payload []byte
	err := s.DB.QueryRow(ctx, `UPDATE email_tokens SET used_at=now()
		WHERE token_hash=$1 AND purpose=$2 AND used_at IS NULL AND expires_at > now()
		RETURNING user_id, email::text, payload`,
		platform.TokenHash(token), purpose).Scan(&out.UserID, &email, &payload)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, domain.NewError(400, "invalid_token", "invalid or expired token")
	}
	if err != nil {
		return nil, err
	}
	if email != nil {
		out.Email = *email
	}
	out.Purpose = purpose
	if len(payload) > 0 {
		_ = json.Unmarshal(payload, &out.Payload)
	}
	return &out, nil
}

func (s *Store) PeekEmailToken(ctx context.Context, token, purpose string) (*EmailToken, error) {
	var out EmailToken
	var email *string
	var payload []byte
	var used *time.Time
	err := s.DB.QueryRow(ctx, `SELECT user_id, email::text, payload, used_at FROM email_tokens
		WHERE token_hash=$1 AND purpose=$2 AND expires_at > now()`,
		platform.TokenHash(token), purpose).Scan(&out.UserID, &email, &payload, &used)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, domain.NewError(400, "invalid_token", "invalid or expired token")
	}
	if err != nil {
		return nil, err
	}
	if used != nil {
		return nil, domain.NewError(400, "invalid_token", "token already used")
	}
	if email != nil {
		out.Email = *email
	}
	out.Purpose = purpose
	if len(payload) > 0 {
		_ = json.Unmarshal(payload, &out.Payload)
	}
	return &out, nil
}

// DeleteEmailTokens invalidates every unused token of a purpose for a user. A
// password reset must not leave older reset links working.
func (s *Store) DeleteEmailTokens(ctx context.Context, userID int64, purpose string) error {
	_, err := s.DB.Exec(ctx, `DELETE FROM email_tokens WHERE user_id=$1 AND purpose=$2 AND used_at IS NULL`,
		userID, purpose)
	return err
}

package store

import (
	"context"
	"time"

	"github.com/boond-dev/server/internal/platform"
)

func (s *Store) CreateSession(ctx context.Context, userID int64, token string, expires time.Time, ip, ua string) error {
	_, err := s.DB.Exec(ctx, `INSERT INTO sessions (user_id, token_hash, expires_at, ip, user_agent)
		VALUES ($1,$2,$3,NULLIF($4,'')::inet,$5)`,
		userID, platform.TokenHash(token), expires, ip, ua)
	return err
}

func (s *Store) RevokeSession(ctx context.Context, token string) error {
	_, err := s.DB.Exec(ctx, `UPDATE sessions SET revoked_at=now()
		WHERE token_hash=$1 AND revoked_at IS NULL`, platform.TokenHash(token))
	return err
}

func (s *Store) RevokeAllSessions(ctx context.Context, userID int64) error {
	_, err := s.DB.Exec(ctx, `UPDATE sessions SET revoked_at=now()
		WHERE user_id=$1 AND revoked_at IS NULL`, userID)
	if err != nil {
		return err
	}
	_, err = s.DB.Exec(ctx, `UPDATE oauth_tokens SET revoked_at=now()
		WHERE user_id=$1 AND revoked_at IS NULL`, userID)
	return err
}

func (s *Store) TouchSession(ctx context.Context, token string) {
	_, _ = s.DB.Exec(ctx, `UPDATE sessions SET last_seen_at=now()
		WHERE token_hash=$1 AND last_seen_at < now() - interval '1 hour'`, platform.TokenHash(token))
}

func (s *Store) BearerUserID(ctx context.Context, token string) (int64, error) {
	var id int64
	err := s.DB.QueryRow(ctx, `SELECT user_id FROM oauth_tokens
		WHERE access_hash=$1 AND revoked_at IS NULL
		  AND (access_expires_at IS NULL OR access_expires_at > now())`,
		platform.TokenHash(token)).Scan(&id)
	return id, err
}

type SessionInfo struct {
	ID        string    `json:"id"`
	Created   time.Time `json:"created"`
	LastSeen  time.Time `json:"lastSeen"`
	Expires   time.Time `json:"expires"`
	IP        string    `json:"ip"`
	UserAgent string    `json:"userAgent"`
	Current   bool      `json:"current"`
}

func (s *Store) ListSessions(ctx context.Context, userID int64, currentHash []byte) ([]SessionInfo, error) {
	rows, err := s.DB.Query(ctx, `SELECT id::text, created_at, last_seen_at, expires_at,
		coalesce(host(ip),''), coalesce(user_agent,''), token_hash=$2
		FROM sessions WHERE user_id=$1 AND revoked_at IS NULL AND expires_at > now()
		ORDER BY last_seen_at DESC`, userID, currentHash)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SessionInfo
	for rows.Next() {
		var item SessionInfo
		if err := rows.Scan(&item.ID, &item.Created, &item.LastSeen, &item.Expires,
			&item.IP, &item.UserAgent, &item.Current); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *Store) RevokeSessionByID(ctx context.Context, userID int64, id string) error {
	_, err := s.DB.Exec(ctx, `UPDATE sessions SET revoked_at=now()
		WHERE id=$1 AND user_id=$2 AND revoked_at IS NULL`, id, userID)
	return err
}

// BumpUserLastAction publishes a change so polling clients refetch the user.
func (s *Store) BumpUserLastAction(ctx context.Context, userID int64) error {
	_, err := s.DB.Exec(ctx, `UPDATE users SET last_action=nextval('last_action_seq'), updated_at=now()
		WHERE id=$1`, userID)
	return err
}

// RevokeAllOAuthTokens revokes every access and refresh token the user has issued
// to OAuth clients and reports how many were still active.
func (s *Store) RevokeAllOAuthTokens(ctx context.Context, userID int64) (int64, error) {
	tag, err := s.DB.Exec(ctx, `UPDATE oauth_tokens SET revoked_at=now()
		WHERE user_id=$1 AND revoked_at IS NULL`, userID)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

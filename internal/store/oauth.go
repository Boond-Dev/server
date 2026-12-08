package store

import (
	"context"
	"errors"
	"time"

	"github.com/boond-dev/server/internal/domain"
	"github.com/boond-dev/server/internal/platform"
	"github.com/jackc/pgx/v5"
)

type OAuthClientRecord struct {
	domain.OAuthClient
	SecretHash []byte
}

type AuthCode struct {
	ClientID    string
	UserID      int64
	RedirectURI string
	Scope       []string
	Challenge   string
	ChallengeM  string
}

type TokenPair struct {
	AccessToken  string
	RefreshToken string
	ExpiresIn    int64
	Scope        []string
	UserID       int64
	ClientID     string
}

const oauthClientColumns = `id, name, description, site, coalesce(icon,''), redirects, created_at`

func scanOAuthClient(row pgx.Row) (domain.OAuthClient, error) {
	var c domain.OAuthClient
	err := row.Scan(&c.ID, &c.Name, &c.Description, &c.Site, &c.Icon, &c.Redirects, &c.Created)
	return c, err
}

func (s *Store) CreateOAuthClient(ctx context.Context, ownerID int64, name, description, site string, redirects []string, secret string) (*domain.OAuthClient, error) {
	id := platform.RandomHex(12)
	_, err := s.DB.Exec(ctx, `INSERT INTO oauth_clients
		(id, owner_id, name, description, site, redirects, secret_hash)
		VALUES ($1,$2,$3,$4,$5,$6,$7)`,
		id, ownerID, name, description, site, redirects, platform.TokenHash(secret))
	if err != nil {
		return nil, err
	}
	c, err := s.OAuthClientByID(ctx, id)
	if err != nil {
		return nil, err
	}
	c.Secret = secret
	return c, nil
}

func (s *Store) ListOAuthClients(ctx context.Context, ownerID int64) ([]domain.OAuthClient, error) {
	rows, err := s.DB.Query(ctx, `SELECT `+oauthClientColumns+` FROM oauth_clients
		WHERE owner_id=$1 ORDER BY created_at DESC`, ownerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.OAuthClient{}
	for rows.Next() {
		c, err := scanOAuthClient(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) OAuthClientByID(ctx context.Context, id string) (*domain.OAuthClient, error) {
	c, err := scanOAuthClient(s.DB.QueryRow(ctx, `SELECT `+oauthClientColumns+` FROM oauth_clients WHERE id=$1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, domain.NotFound("client not found")
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}

func (s *Store) OAuthClientRecord(ctx context.Context, id string) (*OAuthClientRecord, error) {
	var c OAuthClientRecord
	err := s.DB.QueryRow(ctx, `SELECT id, name, description, site, coalesce(icon,''),
		redirects, created_at, secret_hash FROM oauth_clients WHERE id=$1`, id).
		Scan(&c.ID, &c.Name, &c.Description, &c.Site, &c.Icon, &c.Redirects, &c.Created, &c.SecretHash)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, domain.NotFound("client not found")
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}

func (s *Store) UpdateOAuthClient(ctx context.Context, ownerID int64, id, name, description, site string, redirects []string, icon string) (*domain.OAuthClient, error) {
	tag, err := s.DB.Exec(ctx, `UPDATE oauth_clients SET name=$3, description=$4, site=$5,
		redirects=$6, icon=$7, updated_at=now() WHERE id=$1 AND owner_id=$2`,
		id, ownerID, name, description, site, redirects, icon)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() == 0 {
		return nil, domain.NotFound("client not found")
	}
	_, _ = s.DB.Exec(ctx, `UPDATE oauth_codes SET used_at=now() WHERE client_id=$1 AND used_at IS NULL`, id)
	return s.OAuthClientByID(ctx, id)
}

func (s *Store) SetOAuthClientIcon(ctx context.Context, ownerID int64, id, icon string) (*domain.OAuthClient, error) {
	tag, err := s.DB.Exec(ctx, `UPDATE oauth_clients SET icon=$3, updated_at=now()
		WHERE id=$1 AND owner_id=$2`, id, ownerID, icon)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() == 0 {
		return nil, domain.NotFound("client not found")
	}
	return s.OAuthClientByID(ctx, id)
}

func (s *Store) DeleteOAuthClient(ctx context.Context, ownerID int64, id string) error {
	tag, err := s.DB.Exec(ctx, `DELETE FROM oauth_clients WHERE id=$1 AND owner_id=$2`, id, ownerID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return domain.NotFound("client not found")
	}
	return nil
}

func (s *Store) ResetOAuthSecret(ctx context.Context, ownerID int64, id, secret string) (*domain.OAuthClient, error) {
	tag, err := s.DB.Exec(ctx, `UPDATE oauth_clients SET secret_hash=$3, updated_at=now()
		WHERE id=$1 AND owner_id=$2`, id, ownerID, platform.TokenHash(secret))
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() == 0 {
		return nil, domain.NotFound("client not found")
	}
	_, _ = s.DB.Exec(ctx, `UPDATE oauth_tokens SET revoked_at=now() WHERE client_id=$1 AND revoked_at IS NULL`, id)
	c, err := s.OAuthClientByID(ctx, id)
	if err != nil {
		return nil, err
	}
	c.Secret = secret
	return c, nil
}

func (s *Store) RevokeOAuthClient(ctx context.Context, userID int64, id string) error {
	var ownerID int64
	if err := s.DB.QueryRow(ctx, `SELECT owner_id FROM oauth_clients WHERE id=$1`, id).Scan(&ownerID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.NotFound("client not found")
		}
		return err
	}
	if ownerID == userID {
		if _, err := s.DB.Exec(ctx, `UPDATE oauth_tokens SET revoked_at=now()
			WHERE client_id=$1 AND revoked_at IS NULL`, id); err != nil {
			return err
		}
		_, err := s.DB.Exec(ctx, `UPDATE oauth_clients SET test_token=NULL, test_token_hash=NULL,
			test_token_expires_at=NULL WHERE id=$1`, id)
		return err
	}
	tag, err := s.DB.Exec(ctx, `UPDATE oauth_tokens SET revoked_at=now()
		WHERE client_id=$1 AND user_id=$2 AND revoked_at IS NULL`, id, userID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return domain.NotFound("connection not found")
	}
	return nil
}

func (s *Store) OAuthTestToken(ctx context.Context, ownerID int64, id string, rotate bool) (string, error) {
	var owner int64
	err := s.DB.QueryRow(ctx, `SELECT owner_id FROM oauth_clients WHERE id=$1`, id).Scan(&owner)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", domain.NotFound("client not found")
	}
	if err != nil {
		return "", err
	}
	if owner != ownerID {
		return "", domain.Forbidden("not your client")
	}
	if !rotate {
		// A GET must not mutate: return the current token while it is still
		// valid, and only mint one when there is nothing to show.
		var existing *string
		var expires *time.Time
		if err := s.DB.QueryRow(ctx, `SELECT test_token, test_token_expires_at
			FROM oauth_clients WHERE id=$1`, id).Scan(&existing, &expires); err == nil &&
			existing != nil && *existing != "" && expires != nil && expires.After(time.Now()) {
			return *existing, nil
		}
	}
	token := "rdtest_" + platform.RandomToken(32)
	expires := time.Now().Add(24 * time.Hour)
	// test_token holds the plaintext so the developer settings page can show it
	// without rotating; the hash is what the bearer path verifies.
	if _, err := s.DB.Exec(ctx, `UPDATE oauth_clients SET test_token=$2,
		test_token_hash=$3, test_token_expires_at=$4 WHERE id=$1`, id, token,
		platform.TokenHash(token), expires); err != nil {
		return "", err
	}
	// Keep the token in oauth_tokens too, so the normal bearer path works.
	_, _ = s.DB.Exec(ctx, `UPDATE oauth_tokens SET revoked_at=now()
		WHERE client_id=$1 AND test AND revoked_at IS NULL`, id)
	_, err = s.DB.Exec(ctx, `INSERT INTO oauth_tokens (client_id, user_id, access_hash, test, scope, access_expires_at)
		VALUES ($1,$2,$3,TRUE,ARRAY['raindrops','collections','tags','filters','highlights','import','backups','user'],$4)`,
		id, ownerID, platform.TokenHash(token), expires)
	if err != nil {
		return "", err
	}
	return token, nil
}

func (s *Store) OAuthConnections(ctx context.Context, userID int64) ([]domain.OAuthConnection, error) {
	rows, err := s.DB.Query(ctx, `SELECT DISTINCT c.id, c.name, c.description, c.site,
		coalesce(c.icon,''), c.redirects, c.created_at
		FROM oauth_clients c JOIN oauth_tokens t ON t.client_id=c.id
		WHERE t.user_id=$1 AND t.revoked_at IS NULL
		ORDER BY c.created_at DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.OAuthConnection{}
	for rows.Next() {
		var c domain.OAuthConnection
		if err := rows.Scan(&c.ID, &c.Name, &c.Description, &c.Site, &c.Icon, &c.Redirects, &c.Created); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) CreateAuthCode(ctx context.Context, clientID string, userID int64, redirect string, scope []string, challenge, method string) (string, error) {
	code := "rdc_" + platform.RandomToken(32)
	_, err := s.DB.Exec(ctx, `INSERT INTO oauth_codes
		(code_hash, client_id, user_id, redirect_uri, scope, code_challenge, code_challenge_method, expires_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,now()+interval '10 minutes')`,
		platform.TokenHash(code), clientID, userID, redirect, scope, nullString(challenge), nullString(method))
	return code, err
}

// LookupAuthCode reads an unused, unexpired code without consuming it, so the
// caller can validate client, redirect URI and PKCE before burning it. Otherwise
// any authenticated client could invalidate a code it does not own.
func (s *Store) LookupAuthCode(ctx context.Context, code string) (*AuthCode, error) {
	var a AuthCode
	err := s.DB.QueryRow(ctx, `SELECT client_id, user_id, redirect_uri, scope,
		coalesce(code_challenge,''), coalesce(code_challenge_method,'')
		FROM oauth_codes WHERE code_hash=$1 AND used_at IS NULL AND expires_at > now()`,
		platform.TokenHash(code)).Scan(&a.ClientID, &a.UserID, &a.RedirectURI, &a.Scope, &a.Challenge, &a.ChallengeM)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, domain.NewError(400, "invalid_grant", "invalid or expired code")
	}
	if err != nil {
		return nil, err
	}
	return &a, nil
}

// RefreshTokenClient returns the client a refresh token belongs to without
// revoking anything, so a mismatched client cannot burn the token.
func (s *Store) RefreshTokenClient(ctx context.Context, refresh string) (string, error) {
	var clientID string
	err := s.DB.QueryRow(ctx, `SELECT coalesce(client_id,'') FROM oauth_tokens WHERE refresh_hash=$1`,
		platform.TokenHash(refresh)).Scan(&clientID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", domain.NewError(400, "invalid_grant", "invalid refresh token")
	}
	return clientID, err
}

func (s *Store) ConsumeAuthCode(ctx context.Context, code string) (*AuthCode, error) {
	var a AuthCode
	err := s.DB.QueryRow(ctx, `UPDATE oauth_codes SET used_at=now()
		WHERE code_hash=$1 AND used_at IS NULL AND expires_at > now()
		RETURNING client_id, user_id, redirect_uri, scope,
		coalesce(code_challenge,''), coalesce(code_challenge_method,'')`,
		platform.TokenHash(code)).Scan(&a.ClientID, &a.UserID, &a.RedirectURI, &a.Scope, &a.Challenge, &a.ChallengeM)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, domain.NewError(400, "invalid_grant", "invalid or expired code")
	}
	return &a, err
}

func (s *Store) CreateOAuthToken(ctx context.Context, clientID string, userID int64, scope []string, ttl time.Duration) (*TokenPair, error) {
	return s.createOAuthToken(ctx, clientID, userID, scope, ttl, platform.RandomHex(16))
}

func (s *Store) createOAuthToken(ctx context.Context, clientID string, userID int64, scope []string, ttl time.Duration, family string) (*TokenPair, error) {
	access := "rdt_" + platform.RandomToken(32)
	refresh := "rdr_" + platform.RandomToken(32)
	expires := time.Now().Add(ttl)
	_, err := s.DB.Exec(ctx, `INSERT INTO oauth_tokens
		(client_id, user_id, access_hash, refresh_hash, scope, access_expires_at,
		 refresh_expires_at, family_id)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`,
		clientID, userID, platform.TokenHash(access), platform.TokenHash(refresh), scope, expires,
		time.Now().Add(30*24*time.Hour), family)
	if err != nil {
		return nil, err
	}
	return &TokenPair{AccessToken: access, RefreshToken: refresh, ExpiresIn: int64(ttl.Seconds()), Scope: scope, UserID: userID, ClientID: clientID}, nil
}

func (s *Store) RefreshOAuthToken(ctx context.Context, refresh string, ttl time.Duration) (*TokenPair, error) {
	var clientID string
	var userID int64
	var scope []string
	var family *string
	var revoked *time.Time
	var expires *time.Time
	err := s.DB.QueryRow(ctx, `SELECT coalesce(client_id,''), user_id, scope, family_id,
		revoked_at, refresh_expires_at FROM oauth_tokens WHERE refresh_hash=$1`,
		platform.TokenHash(refresh)).Scan(&clientID, &userID, &scope, &family, &revoked, &expires)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, domain.NewError(400, "invalid_grant", "invalid refresh token")
	}
	if err != nil {
		return nil, err
	}
	if revoked != nil {
		if family != nil && *family != "" {
			_, _ = s.DB.Exec(ctx, `UPDATE oauth_tokens SET revoked_at=now()
				WHERE family_id=$1 AND revoked_at IS NULL`, *family)
		}
		return nil, domain.NewError(400, "invalid_grant", "refresh token reuse detected")
	}
	if expires != nil && expires.Before(time.Now()) {
		return nil, domain.NewError(400, "invalid_grant", "refresh token expired")
	}
	tag, err := s.DB.Exec(ctx, `UPDATE oauth_tokens SET revoked_at=now()
		WHERE refresh_hash=$1 AND revoked_at IS NULL`, platform.TokenHash(refresh))
	if err != nil || tag.RowsAffected() == 0 {
		return nil, domain.NewError(400, "invalid_grant", "invalid refresh token")
	}
	familyID := ""
	if family != nil {
		familyID = *family
	}
	if familyID == "" {
		familyID = platform.RandomHex(16)
	}
	return s.createOAuthToken(ctx, clientID, userID, scope, ttl, familyID)
}

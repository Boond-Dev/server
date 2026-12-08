package store

import (
	"context"
	"errors"
	"time"

	"github.com/boond-dev/server/internal/domain"
	"github.com/jackc/pgx/v5"
)

func (s *Store) SetTFAPending(ctx context.Context, userID int64, sealed string) error {
	_, err := s.DB.Exec(ctx, `UPDATE users SET totp_pending=$2, updated_at=now() WHERE id=$1`, userID, sealed)
	return err
}

func (s *Store) EnableTFA(ctx context.Context, userID int64, sealed string, recoveryHashes []string) error {
	_, err := s.DB.Exec(ctx, `UPDATE users SET totp_secret=$2, totp_pending=NULL, tfa_enabled=TRUE,
		tfa_recovery_hashes=$3, updated_at=now(), last_action=nextval('last_action_seq') WHERE id=$1`,
		userID, sealed, recoveryHashes)
	return err
}

func (s *Store) DisableTFA(ctx context.Context, userID int64) error {
	_, err := s.DB.Exec(ctx, `UPDATE users SET tfa_enabled=FALSE, totp_secret=NULL, totp_pending=NULL,
		tfa_recovery_hashes='{}', updated_at=now(), last_action=nextval('last_action_seq') WHERE id=$1`, userID)
	return err
}

func (s *Store) SetEmailConfirmed(ctx context.Context, userID int64) error {
	_, err := s.DB.Exec(ctx, `UPDATE users SET email_confirmed=TRUE, updated_at=now(),
		last_action=nextval('last_action_seq') WHERE id=$1`, userID)
	return err
}

type TFAChallenge struct {
	UserID   int64
	JTI      string
	Redirect string
	Expires  time.Time
	Used     *time.Time
	Failures int
	Locked   *time.Time
}

func (s *Store) CreateTFAChallenge(ctx context.Context, userID int64, jti, redirect string, expires time.Time) error {
	_, err := s.DB.Exec(ctx, `INSERT INTO tfa_challenges (user_id, jti, redirect, expires_at)
		VALUES ($1,$2,$3,$4)`, userID, jti, redirect, expires)
	return err
}

func (s *Store) GetTFAChallenge(ctx context.Context, jti string) (*TFAChallenge, error) {
	var c TFAChallenge
	err := s.DB.QueryRow(ctx, `SELECT user_id, jti, redirect, expires_at, used_at, failures, locked_until
		FROM tfa_challenges WHERE jti=$1`, jti).
		Scan(&c.UserID, &c.JTI, &c.Redirect, &c.Expires, &c.Used, &c.Failures, &c.Locked)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, domain.NotFound("challenge not found")
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}

func (s *Store) ConsumeTFAChallenge(ctx context.Context, jti string) error {
	tag, err := s.DB.Exec(ctx, `UPDATE tfa_challenges SET used_at=now()
		WHERE jti=$1 AND used_at IS NULL AND expires_at > now()
		  AND (locked_until IS NULL OR locked_until < now())`, jti)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return domain.Unauthorized("invalid challenge")
	}
	return nil
}

func (s *Store) FailTFAChallenge(ctx context.Context, jti string) {
	_, _ = s.DB.Exec(ctx, `UPDATE tfa_challenges SET failures=failures+1,
		locked_until=CASE WHEN failures+1 >= 5 THEN now()+interval '15 minutes' ELSE locked_until END
		WHERE jti=$1`, jti)
}

func (s *Store) MarkJWTUsed(ctx context.Context, userID int64, jti string, expires time.Time) error {
	tag, err := s.DB.Exec(ctx, `INSERT INTO jwt_replay (jti, user_id, expires_at, used_at)
		VALUES ($1,$2,$3,now()) ON CONFLICT (jti) DO NOTHING`, jti, userID, expires)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return domain.Unauthorized("token already used")
	}
	return nil
}

func (s *Store) RevokeTFAChallenges(ctx context.Context, userID int64) error {
	_, err := s.DB.Exec(ctx, `UPDATE tfa_challenges SET used_at=now() WHERE user_id=$1 AND used_at IS NULL`, userID)
	return err
}

func (s *Store) UseRecoveryCode(ctx context.Context, userID int64, hash string) (bool, error) {
	var hashes []string
	if err := s.DB.QueryRow(ctx, `SELECT tfa_recovery_hashes FROM users WHERE id=$1`, userID).Scan(&hashes); err != nil {
		return false, err
	}
	found := -1
	for i, h := range hashes {
		if h == hash {
			found = i
			break
		}
	}
	if found < 0 {
		return false, nil
	}
	next := append(append([]string{}, hashes[:found]...), hashes[found+1:]...)
	_, err := s.DB.Exec(ctx, `UPDATE users SET tfa_recovery_hashes=$2 WHERE id=$1`, userID, next)
	return err == nil, err
}

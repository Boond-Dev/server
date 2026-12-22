package store

import (
	"context"
	"errors"
	"time"

	"github.com/boond-dev/server/internal/domain"
	"github.com/jackc/pgx/v5"
)

func (s *Store) GetUserS3(ctx context.Context, userID int64) (*domain.UserS3Backup, error) {
	var out domain.UserS3Backup
	var created, updated time.Time
	var lastTest *time.Time
	var lastOK *bool
	err := s.DB.QueryRow(ctx, `SELECT user_id, endpoint, region, bucket, prefix,
		access_key, secret_key, path_style, sse, enabled, created_at, updated_at,
		last_test_at, last_test_ok, last_test_error
		FROM user_s3_backups WHERE user_id=$1`, userID).
		Scan(&out.UserID, &out.Endpoint, &out.Region, &out.Bucket, &out.Prefix,
			&out.AccessKey, &out.SecretKey, &out.PathStyle, &out.SSE, &out.Enabled,
			&created, &updated, &lastTest, &lastOK, &out.LastTestErr)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, domain.NotFound("S3 backup destination not configured")
	}
	if err != nil {
		return nil, err
	}
	createdTime := domain.NewTime(created)
	updatedTime := domain.NewTime(updated)
	out.Created = &createdTime
	out.Updated = &updatedTime
	if lastTest != nil {
		t := domain.NewTime(*lastTest)
		out.LastTestAt = &t
	}
	out.LastTestOK = lastOK
	return &out, nil
}

// SaveUserS3 upserts the non-secret fields and preserves the existing sealed
// secret when sealedSecret is empty.
func (s *Store) SaveUserS3(ctx context.Context, userID int64, in domain.UserS3Backup, sealedSecret string) error {
	_, err := s.DB.Exec(ctx, `INSERT INTO user_s3_backups
		(user_id, endpoint, region, bucket, prefix, access_key, secret_key,
		 path_style, sse, enabled)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
		ON CONFLICT (user_id) DO UPDATE SET
			endpoint=EXCLUDED.endpoint, region=EXCLUDED.region, bucket=EXCLUDED.bucket,
			prefix=EXCLUDED.prefix, access_key=EXCLUDED.access_key,
			secret_key=CASE WHEN $7 = '' THEN user_s3_backups.secret_key ELSE EXCLUDED.secret_key END,
			path_style=EXCLUDED.path_style, sse=EXCLUDED.sse, enabled=EXCLUDED.enabled,
			updated_at=now()`,
		userID, in.Endpoint, in.Region, in.Bucket, in.Prefix, in.AccessKey, sealedSecret,
		in.PathStyle, in.SSE, in.Enabled)
	return err
}

func (s *Store) DeleteUserS3(ctx context.Context, userID int64) error {
	_, err := s.DB.Exec(ctx, `DELETE FROM user_s3_backups WHERE user_id=$1`, userID)
	return err
}

func (s *Store) SetUserS3Test(ctx context.Context, userID int64, ok bool, failure string) error {
	_, err := s.DB.Exec(ctx, `UPDATE user_s3_backups SET last_test_at=now(),
		last_test_ok=$2, last_test_error=$3, updated_at=now() WHERE user_id=$1`,
		userID, ok, failure)
	return err
}

// Reserve a location before writing so cancelled uploads remain discoverable.
// A retry must use the same object until its previous copy has been removed.
func (s *Store) SetBackupRemote(ctx context.Context, userID int64, id, destination, location, failure string) error {
	tag, err := s.DB.Exec(ctx, `UPDATE backups SET destination=$3, remote_location=$4, remote_error=$5
 WHERE id=$1 AND user_id=$2 AND status='ready' AND NOT delete_pending AND
 (destination='local' OR (destination=$3 AND remote_location=$4))`, id, userID, destination, location, failure)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return domain.Validation("backup", "remove the existing remote copy before changing its destination")
	}
	return nil
}

func (s *Store) CheckBackupLocation(ctx context.Context, userID int64, id, destination, location string) error {
	var matches bool
	err := s.DB.QueryRow(ctx, `SELECT destination=$3 AND remote_location=$4 FROM backups WHERE user_id=$1 AND id=$2`, userID, id, destination, location).Scan(&matches)
	if err != nil {
		return err
	}
	if !matches {
		return domain.Validation("backup", "the S3 location has changed or is unknown. Restore the original destination settings")
	}
	return nil
}

func (s *Store) ClearBackupRemote(ctx context.Context, userID int64, id, location string) error {
	tag, err := s.DB.Exec(ctx, `UPDATE backups SET destination='local',remote_error='',remote_location='' WHERE user_id=$1 AND id=$2 AND remote_location=$3`, userID, id, location)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return domain.Validation("backup", "remote location changed")
	}
	return nil
}

// LeaseBackupRemote serializes remote mutation with retention and admin
// deletion across processes. Recover after a crash without a pinned DB pool
// connection. Callers enforce a shorter deadline on the network operation.
func (s *Store) LeaseBackupRemote(ctx context.Context, userID int64, id string) (func(), error) {
	var until time.Time
	err := s.DB.QueryRow(ctx, `UPDATE backups SET remote_busy_until=now()+interval '16 minutes'
 WHERE user_id=$1 AND id=$2 AND (remote_busy_until IS NULL OR remote_busy_until<now())
 RETURNING remote_busy_until`, userID, id).Scan(&until)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, domain.Validation("backup", "backup busy or unavailable")
	}
	if err != nil {
		return nil, err
	}
	return func() {
		release, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = s.DB.Exec(release, `UPDATE backups SET remote_busy_until=NULL
 WHERE user_id=$1 AND id=$2 AND remote_busy_until=$3`, userID, id, until)
	}, nil
}

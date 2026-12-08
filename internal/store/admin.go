package store

import (
	"context"
	"errors"
	"time"

	"github.com/boond-dev/server/internal/domain"
	"github.com/jackc/pgx/v5"
)

type AdminUser struct {
	ID             int64     `json:"id"`
	Name           string    `json:"name"`
	FullName       string    `json:"fullName"`
	Email          string    `json:"email"`
	EmailConfirmed bool      `json:"emailConfirmed"`
	Admin          bool      `json:"admin"`
	TFAEnabled     bool      `json:"tfaEnabled"`
	ActiveSessions int       `json:"activeSessions"`
	Registered     time.Time `json:"registered"`
	Updated        time.Time `json:"updated"`
}

// AdminSecurityState is what the admin user list needs to offer TFA reset and
// session revocation without a second round trip per user.
type AdminSecurityState struct {
	TFAEnabled     bool `json:"tfaEnabled"`
	ActiveSessions int  `json:"activeSessions"`
}

func (s *Store) AdminListUsers(ctx context.Context) ([]AdminUser, error) {
	rows, err := s.DB.Query(ctx, `SELECT u.id, u.username::text, u.full_name, u.email::text,
		u.email_confirmed, u.is_admin, u.registered_at, u.updated_at,
		u.tfa_enabled,
		(SELECT count(*) FROM sessions se WHERE se.user_id=u.id
			AND se.revoked_at IS NULL AND se.expires_at > now())
		FROM users u WHERE u.deleted_at IS NULL ORDER BY u.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AdminUser{}
	for rows.Next() {
		var u AdminUser
		if err := rows.Scan(&u.ID, &u.Name, &u.FullName, &u.Email, &u.EmailConfirmed, &u.Admin,
			&u.Registered, &u.Updated, &u.TFAEnabled, &u.ActiveSessions); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

func (s *Store) AdminUserSecurity(ctx context.Context, userID int64) (AdminSecurityState, error) {
	var out AdminSecurityState
	err := s.DB.QueryRow(ctx, `SELECT u.tfa_enabled,
		(SELECT count(*) FROM sessions se WHERE se.user_id=u.id
			AND se.revoked_at IS NULL AND se.expires_at > now())
		FROM users u WHERE u.id=$1 AND u.deleted_at IS NULL`, userID).Scan(&out.TFAEnabled, &out.ActiveSessions)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, domain.NotFound("user not found")
	}
	return out, err
}

// AdminResetTFA disables 2FA, drops the pending enrolment secret and invalidates
// any in-flight challenges, so the user can sign in again with just a password.
func (s *Store) AdminResetTFA(ctx context.Context, userID int64) error {
	if err := s.DisableTFA(ctx, userID); err != nil {
		return err
	}
	return s.RevokeTFAChallenges(ctx, userID)
}

func (s *Store) AdminCountAdmins(ctx context.Context) (int, error) {
	var n int
	err := s.DB.QueryRow(ctx, `SELECT count(*) FROM users WHERE is_admin AND deleted_at IS NULL`).Scan(&n)
	return n, err
}

func (s *Store) AdminDeleteUser(ctx context.Context, id int64) error {
	tag, err := s.DB.Exec(ctx, `UPDATE users SET deleted_at=now(), updated_at=now(),
		last_action=nextval('last_action_seq') WHERE id=$1 AND deleted_at IS NULL`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return domain.NotFound("user not found")
	}
	return nil
}

func (s *Store) AdminBackup(ctx context.Context, id string) (*domain.Backup, int64, error) {
	var b domain.Backup
	var created time.Time
	var userID int64
	err := s.DB.QueryRow(ctx, `SELECT id, user_id, created_at, status, formats, size, item_count, collection_count, highlight_count, coalesce(error,''), destination, remote_error
		FROM backups WHERE id=$1`, id).Scan(&b.ID, &userID, &created, &b.Status, &b.Formats, &b.Size, &b.Items, &b.Collections, &b.Highlights, &b.Error, &b.Destination, &b.RemoteError)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, 0, domain.NotFound("backup not found")
	}
	if err != nil {
		return nil, 0, err
	}
	b.Created = domain.NewTime(created)
	return &b, userID, nil
}

func (s *Store) AdminDeleteBackup(ctx context.Context, id string) (int64, error) {
	var userID int64
	err := s.DB.QueryRow(ctx, `DELETE FROM backups WHERE id=$1 RETURNING user_id`, id).Scan(&userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, domain.NotFound("backup not found")
	}
	return userID, err
}

func (s *Store) AdminListBackups(ctx context.Context) ([]map[string]any, error) {
	rows, err := s.DB.Query(ctx, `SELECT b.id, b.user_id, u.username::text, u.email,
		b.created_at, b.status, b.formats, b.size, b.item_count, b.collection_count,
		b.highlight_count, coalesce(b.error,''), b.destination, b.remote_error
		FROM backups b JOIN users u ON u.id=b.user_id
		ORDER BY b.created_at DESC LIMIT 500`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, username, email, status, formatErr, destination, remoteErr string
		var userID, size int64
		var items, collections, highlights int
		var created time.Time
		var formats []string
		if err := rows.Scan(&id, &userID, &username, &email, &created, &status, &formats,
			&size, &items, &collections, &highlights, &formatErr, &destination, &remoteErr); err != nil {
			return nil, err
		}
		out = append(out, map[string]any{
			"id": id, "userId": userID, "username": username, "email": email,
			"created": domain.NewTime(created), "status": status, "formats": formats,
			"size": size, "items": items, "collections": collections, "highlights": highlights,
			"error": formatErr, "destination": destination, "remoteError": remoteErr,
		})
	}
	return out, rows.Err()
}

// AdminBackupOverview returns per-user backup coverage and the current number
// of live bookmarks, so the operator can spot a stale or empty backup.
func (s *Store) AdminBackupOverview(ctx context.Context) ([]map[string]any, error) {
	rows, err := s.DB.Query(ctx, `SELECT u.id, u.username::text, u.email,
		(SELECT count(*) FROM raindrops r WHERE r.owner_id=u.id AND r.deleted_at IS NULL AND r.collection_id <> -99) AS current_items,
		count(b.id) AS backup_count,
		count(b.id) FILTER (WHERE b.status='ready') AS ready_count,
		max(b.created_at) AS latest,
		coalesce(sum(b.size) FILTER (WHERE b.status='ready'), 0) AS total_size
		FROM users u LEFT JOIN backups b ON b.user_id=u.id
		WHERE u.deleted_at IS NULL
		GROUP BY u.id, u.username, u.email
		ORDER BY u.username`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, current, backupCount, readyCount, totalSize int64
		var username, email string
		var latest *time.Time
		if err := rows.Scan(&id, &username, &email, &current, &backupCount, &readyCount, &latest, &totalSize); err != nil {
			return nil, err
		}
		item := map[string]any{
			"userId": id, "username": username, "email": email,
			"currentItems": current, "backupCount": backupCount,
			"readyCount": readyCount, "totalSize": totalSize,
		}
		if latest != nil {
			item["latest"] = domain.NewTime(*latest)
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

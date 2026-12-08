package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/mail"
	"regexp"
	"strings"
	"time"

	"github.com/boond-dev/server/internal/domain"
	"github.com/boond-dev/server/internal/platform"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const defaultConfig = `{"lang":"en","last_collection":0,"raindrops_sort":"-created","raindrops_hide":[],"raindrops_grid_cover_size":2,"raindrops_list_cover_size":1,"raindrops_list_cover_right":false,"raindrops_click":"new_tab","raindrops_buttons":["select","new_tab","copy","edit","remove"],"raindrops_search_by_score":true,"raindrops_search_incollection":false,"filters_hide":false,"tags_sort":"_id","tags_hide":false,"default_collection_view":"list","nested_view_legacy":false,"font_size":0,"font_color":"","font_family":"","broken_level":"default","add_default_collection":0,"add_auto_save":false,"mobile_add_auto_save":false,"browser_extension_mode":"clipper","acknowledge":[],"ai_suggestions":true,"ai_assistant":false}`

var groupIDRe = regexp.MustCompile(`^g[0-9]+$`)

const userColumns = `u.id, u.username::text, u.full_name, u.email::text, u.email_md5, u.email_confirmed,
	coalesce(u.password_hash,''), coalesce(u.avatar,''), u.pro, u.pro_expire, u.config,
	u.files_used_bytes, u.files_quota_bytes, u.files_last_check_point,
	u.registered_at, u.updated_at, u.last_action, u.tfa_enabled,
	coalesce(u.totp_secret,''), coalesce(u.totp_pending,''), u.tfa_recovery_hashes, u.is_admin`

func scanUser(row pgx.Row) (*domain.User, int64, error) {
	var u domain.User
	var proExpire *time.Time
	var config []byte
	var registered, updated time.Time
	var lastAction int64
	err := row.Scan(
		&u.ID, &u.Name, &u.FullName, &u.Email, &u.EmailMD5, &u.EmailConfirmed,
		&u.PasswordHash, &u.Avatar, &u.Pro, &proExpire, &config,
		&u.Files.Used, &u.Files.Size, &u.Files.LastCheckPoint,
		&registered, &updated, &lastAction, &u.TFA.Enabled,
		&u.TOTPSecret, &u.TOTPPending, &u.RecoveryHashes, &u.Admin,
	)
	if err != nil {
		return nil, 0, err
	}
	if proExpire != nil {
		t := domain.NewTime(*proExpire)
		u.ProExpire = &t
	}
	u.Registered = domain.NewTime(registered)
	u.LastUpdate = domain.NewTime(updated)
	u.Password = u.PasswordHash != ""
	u.Pro = true
	if u.Config == nil {
		u.Config = map[string]any{}
	}
	if len(config) > 0 {
		_ = json.Unmarshal(config, &u.Config)
	}
	return &u, lastAction, nil
}

func (s *Store) CountUsers(ctx context.Context) (int, error) {
	var n int
	err := s.DB.QueryRow(ctx, `SELECT count(*) FROM users WHERE deleted_at IS NULL`).Scan(&n)
	return n, err
}

func (s *Store) ListUserIDs(ctx context.Context) ([]int64, error) {
	rows, err := s.DB.Query(ctx, `SELECT id FROM users WHERE deleted_at IS NULL ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

func (s *Store) GetUserByLogin(ctx context.Context, login string) (*domain.User, error) {
	row := s.DB.QueryRow(ctx, `SELECT `+userColumns+` FROM users u
		WHERE u.deleted_at IS NULL AND (u.username = $1 OR u.email = $1)`, login)
	u, _, err := scanUser(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, domain.NotFound("user not found")
	}
	if err != nil {
		return nil, err
	}
	if err := s.loadGroups(ctx, u); err != nil {
		return nil, err
	}
	return u, nil
}

func (s *Store) GetUserByID(ctx context.Context, id int64) (*domain.User, error) {
	row := s.DB.QueryRow(ctx, `SELECT `+userColumns+` FROM users u
		WHERE u.id = $1 AND u.deleted_at IS NULL`, id)
	u, _, err := scanUser(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, domain.NotFound("user not found")
	}
	if err != nil {
		return nil, err
	}
	if err := s.loadGroups(ctx, u); err != nil {
		return nil, err
	}
	return u, nil
}

func (s *Store) GetUserByUsername(ctx context.Context, username string) (*domain.User, error) {
	row := s.DB.QueryRow(ctx, `SELECT `+userColumns+` FROM users u
		WHERE u.username=$1 AND u.deleted_at IS NULL`, username)
	u, _, err := scanUser(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, domain.NotFound("user not found")
	}
	if err != nil {
		return nil, err
	}
	return u, s.loadGroups(ctx, u)
}

func (s *Store) GetUserBySessionHash(ctx context.Context, hash []byte) (*domain.User, error) {
	row := s.DB.QueryRow(ctx, `SELECT `+userColumns+` FROM users u
		JOIN sessions s ON s.user_id = u.id
		WHERE s.token_hash = $1 AND s.revoked_at IS NULL AND s.expires_at > now()
		  AND u.deleted_at IS NULL`, hash)
	u, _, err := scanUser(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, domain.Unauthorized("session expired")
	}
	if err != nil {
		return nil, err
	}
	if err := s.loadGroups(ctx, u); err != nil {
		return nil, err
	}
	return u, nil
}

func (s *Store) BearerScopes(ctx context.Context, hash []byte) ([]string, error) {
	var scope []string
	err := s.DB.QueryRow(ctx, `SELECT scope FROM oauth_tokens
		WHERE access_hash=$1 AND revoked_at IS NULL
		  AND (access_expires_at IS NULL OR access_expires_at > now())`, hash).Scan(&scope)
	if err != nil {
		return nil, err
	}
	return scope, nil
}

func (s *Store) GetUserByBearerHash(ctx context.Context, hash []byte) (*domain.User, error) {
	row := s.DB.QueryRow(ctx, `SELECT `+userColumns+` FROM users u
		JOIN oauth_tokens t ON t.user_id = u.id
		WHERE t.access_hash = $1 AND t.revoked_at IS NULL
		  AND (t.access_expires_at IS NULL OR t.access_expires_at > now())
		  AND u.deleted_at IS NULL`, hash)
	u, _, err := scanUser(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, domain.Unauthorized("token expired")
	}
	if err != nil {
		return nil, err
	}
	if err := s.loadGroups(ctx, u); err != nil {
		return nil, err
	}
	return u, nil
}

func (s *Store) CreateUser(ctx context.Context, username, email, fullName, passwordHash string, quota int64) (*domain.User, error) {
	username = trim(username)
	email = trim(email)
	fullName = trim(fullName)
	if addr, err := mail.ParseAddress(email); err == nil && addr.Address != "" {
		email = strings.ToLower(addr.Address)
	}
	if username == "" || email == "" {
		return nil, domain.Validation("email", "email required")
	}
	if fullName == "" {
		fullName = username
	}
	var id int64
	err := s.InTx(ctx, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO users
			(username, full_name, email, email_md5, password_hash, config, files_quota_bytes)
			VALUES ($1,$2,$3,$4,$5,$6::jsonb,$7)
			RETURNING id`,
			username, fullName, email, platform.EmailMD5(email), nullString(passwordHash), defaultConfig, quota).Scan(&id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO user_groups (user_id, public_id, title, sort)
			VALUES ($1,'g1','My Collections',0)`, id); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO user_stats (user_id) VALUES ($1)`, id)
		return err
	})
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return nil, domain.Conflict("username or email already exists")
		}
		return nil, err
	}
	return s.GetUserByID(ctx, id)
}

func (s *Store) SaveUser(ctx context.Context, u *domain.User) error {
	config, err := json.Marshal(u.Config)
	if err != nil {
		return err
	}
	var updated time.Time
	err = s.DB.QueryRow(ctx, `UPDATE users SET
		username=$2, full_name=$3, email=$4, email_md5=$5, email_confirmed=$6,
		password_hash=$7, avatar=$8, pro=TRUE, pro_expire=$9, config=$10::jsonb,
		files_used_bytes=$11, files_quota_bytes=$12, is_admin=$13, updated_at=now(),
		last_action=nextval('last_action_seq')
		WHERE id=$1 AND deleted_at IS NULL
		RETURNING updated_at`,
		u.ID, u.Name, u.FullName, u.Email, u.EmailMD5, u.EmailConfirmed,
		nullString(u.PasswordHash), nullString(u.Avatar), u.ProExpire, string(config),
		u.Files.Used, u.Files.Size, u.Admin).Scan(&updated)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.NotFound("user not found")
	}
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return domain.Conflict("username or email already exists")
		}
		return err
	}
	u.LastUpdate = domain.NewTime(updated)
	return s.RefreshStats(ctx, u.ID)
}

func (s *Store) SetUsername(ctx context.Context, id int64, name string) error {
	_, err := s.DB.Exec(ctx, `UPDATE users SET username=$2, updated_at=now(),
		last_action=nextval('last_action_seq') WHERE id=$1 AND deleted_at IS NULL`, id, name)
	return err
}

func (s *Store) SetFullName(ctx context.Context, id int64, fullName string) error {
	_, err := s.DB.Exec(ctx, `UPDATE users SET full_name=$2, updated_at=now(),
		last_action=nextval('last_action_seq') WHERE id=$1 AND deleted_at IS NULL`, id, fullName)
	return err
}

func (s *Store) SetEmail(ctx context.Context, id int64, email string) error {
	_, err := s.DB.Exec(ctx, `UPDATE users SET email=$2, email_md5=$3, email_confirmed=FALSE,
		updated_at=now(), last_action=nextval('last_action_seq')
		WHERE id=$1 AND deleted_at IS NULL`, id, email, platform.EmailMD5(email))
	return err
}

func (s *Store) SetAvatar(ctx context.Context, id int64, avatar string) error {
	_, err := s.DB.Exec(ctx, `UPDATE users SET avatar=$2, updated_at=now(),
		last_action=nextval('last_action_seq') WHERE id=$1 AND deleted_at IS NULL`, id, nullString(avatar))
	return err
}

func (s *Store) CountAdmins(ctx context.Context) (int, error) {
	var n int
	err := s.DB.QueryRow(ctx, `SELECT count(*) FROM users WHERE is_admin AND deleted_at IS NULL`).Scan(&n)
	return n, err
}

func (s *Store) SetAdmin(ctx context.Context, id int64, admin bool) error {
	_, err := s.DB.Exec(ctx, `UPDATE users SET is_admin=$2, updated_at=now(),
		last_action=nextval('last_action_seq') WHERE id=$1 AND deleted_at IS NULL`, id, admin)
	return err
}

func (s *Store) SetPasswordHash(ctx context.Context, id int64, hash string) error {
	_, err := s.DB.Exec(ctx, `UPDATE users SET password_hash=$2, updated_at=now(),
		last_action=nextval('last_action_seq') WHERE id=$1 AND deleted_at IS NULL`, id, nullString(hash))
	return err
}

func (s *Store) DeleteUser(ctx context.Context, id int64) error {
	_, err := s.DB.Exec(ctx, `UPDATE users SET deleted_at=now(), updated_at=now(),
		last_action=nextval('last_action_seq') WHERE id=$1 AND deleted_at IS NULL`, id)
	return err
}

func (s *Store) loadGroups(ctx context.Context, u *domain.User) error {
	u.Groups = []domain.Group{}
	rows, err := s.DB.Query(ctx, `SELECT id, public_id, title, hidden, sort
		FROM user_groups WHERE user_id=$1 ORDER BY sort, public_id`, u.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var g domain.Group
		var id string
		if err := rows.Scan(&g.DBID, &g.ID, &g.Title, &g.Hidden, &g.Sort); err != nil {
			return err
		}
		_ = id
		u.Groups = append(u.Groups, g)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for i := range u.Groups {
		ids, err := s.groupCollectionIDs(ctx, u.Groups[i].DBID)
		if err != nil {
			return err
		}
		u.Groups[i].Collections = ids
	}
	return nil
}

func (s *Store) groupCollectionIDs(ctx context.Context, groupID string) ([]int64, error) {
	rows, err := s.DB.Query(ctx, `SELECT collection_id FROM group_collections
		WHERE group_id=$1 ORDER BY position`, groupID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (s *Store) ReplaceGroups(ctx context.Context, userID int64, groups []domain.Group) error {
	if len(groups) > 20 {
		return domain.Validation("groups", "too many groups")
	}
	seen := map[string]bool{}
	usedCollections := map[int64]bool{}
	for i, g := range groups {
		if g.ID == "" {
			g.ID = fmt.Sprintf("g%d", i+1)
		}
		if !groupIDRe.MatchString(g.ID) {
			return domain.Validation("groups", "invalid group id")
		}
		if seen[g.ID] {
			return domain.Validation("groups", "duplicate group id")
		}
		seen[g.ID] = true
		if strings.TrimSpace(g.Title) == "" || len([]rune(g.Title)) > 1000 {
			return domain.Validation("groups", "invalid group title")
		}
		if len(g.Collections) > 10000 {
			return domain.Validation("groups", "too many collections")
		}
		for _, id := range g.Collections {
			if id <= 0 {
				continue
			}
			if usedCollections[id] {
				return domain.Validation("groups", "collection appears in more than one group")
			}
			c, err := s.GetCollection(ctx, userID, id)
			if err != nil || !c.Access.Root {
				return domain.Validation("groups", "collection is not an accessible root")
			}
			usedCollections[id] = true
		}
	}
	return s.InTx(ctx, func(tx pgx.Tx) error {
		if groups == nil {
			groups = []domain.Group{}
		}
		// Serialize group replacement per user. Concurrent PUT /user requests
		// otherwise both DELETE and INSERT the same public_id; one transaction's
		// snapshot cannot see the other's insert and hits the unique constraint.
		var locked int64
		if err := tx.QueryRow(ctx, `SELECT id FROM users WHERE id=$1 FOR UPDATE`, userID).Scan(&locked); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM user_groups WHERE user_id=$1`, userID); err != nil {
			return err
		}
		for i, g := range groups {
			if g.ID == "" {
				g.ID = fmt.Sprintf("g%d", i+1)
			}
			var groupID string
			if err := tx.QueryRow(ctx, `INSERT INTO user_groups (user_id, public_id, title, hidden, sort)
				VALUES ($1,$2,$3,$4,$5) RETURNING id`, userID, g.ID, g.Title, g.Hidden, i).Scan(&groupID); err != nil {
				return err
			}
			for pos, cid := range g.Collections {
				if cid <= 0 {
					continue
				}
				if _, err := tx.Exec(ctx, `INSERT INTO group_collections (group_id, collection_id, position)
					VALUES ($1,$2,$3) ON CONFLICT DO NOTHING`, groupID, cid, pos); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func (s *Store) RefreshStats(ctx context.Context, userID int64) error {
	_, err := s.DB.Exec(ctx, `
		INSERT INTO user_stats (user_id, all_count, unsorted_count, trash_count, duplicates_count, broken_count, changed_at)
		SELECT $1,
			count(*) FILTER (WHERE collection_id <> -99 AND deleted_at IS NULL),
			count(*) FILTER (WHERE collection_id = -1 AND deleted_at IS NULL),
			count(*) FILTER (WHERE collection_id = -99 AND deleted_at IS NULL),
			count(*) FILTER (WHERE duplicate_of IS NOT NULL AND collection_id <> -99 AND deleted_at IS NULL),
			count(*) FILTER (WHERE broken AND collection_id <> -99 AND deleted_at IS NULL),
			now()
		FROM raindrops WHERE owner_id = $1
		ON CONFLICT (user_id) DO UPDATE SET
			all_count=excluded.all_count, unsorted_count=excluded.unsorted_count,
			trash_count=excluded.trash_count, duplicates_count=excluded.duplicates_count,
			broken_count=excluded.broken_count, changed_at=now()`, userID)
	return err
}

// Stats returns the cached counters. Mutations refresh user_stats, so a GET must
// not write: the first call for a user seeds the row and later calls only read.
func (s *Store) Stats(ctx context.Context, userID int64) (domain.Stats, error) {
	var st domain.Stats
	st.Result = true
	read := func() error {
		var all, unsorted, trash, duplicates, broken int
		var changed time.Time
		if err := s.DB.QueryRow(ctx, `SELECT all_count, unsorted_count, trash_count,
			duplicates_count, broken_count, changed_at
			FROM user_stats WHERE user_id=$1`, userID).Scan(&all, &unsorted, &trash, &duplicates, &broken, &changed); err != nil {
			return err
		}
		st.Items = []domain.StatsItem{{ID: 0, Count: all}, {ID: -1, Count: unsorted}, {ID: -99, Count: trash}}
		st.Meta = domain.StatsMeta{Pro: true, ID: userID, ChangedBookmarks: domain.NewTime(changed),
			Duplicates: domain.StatsItem{ID: 0, Count: duplicates}, Broken: domain.StatsItem{ID: 0, Count: broken}}
		return nil
	}
	err := read()
	if errors.Is(err, pgx.ErrNoRows) {
		if err := s.RefreshStats(ctx, userID); err != nil {
			return st, err
		}
		err = read()
	}
	if err != nil {
		return st, err
	}
	return st, nil
}

func nullString(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func trim(s string) string {
	for len(s) > 0 && (s[0] == ' ' || s[0] == '\t' || s[0] == '\n' || s[0] == '\r') {
		s = s[1:]
	}
	for len(s) > 0 {
		c := s[len(s)-1]
		if c != ' ' && c != '\t' && c != '\n' && c != '\r' {
			break
		}
		s = s[:len(s)-1]
	}
	return s
}

package store

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/boond-dev/server/internal/domain"
	"github.com/boond-dev/server/internal/platform"
	"github.com/jackc/pgx/v5"
)

type Collaborator struct {
	ID         int64  `json:"_id,omitempty"`
	Email      string `json:"email"`
	EmailMD5   string `json:"email_MD5,omitempty"`
	FullName   string `json:"fullName,omitempty"`
	Registered string `json:"registered,omitempty"`
	Role       string `json:"role"`
	Pending    bool   `json:"pending,omitempty"`
	InviteID   string `json:"-"`
}

func (s *Store) SharingList(ctx context.Context, userID, collectionID int64) ([]Collaborator, error) {
	c, err := s.GetCollection(ctx, userID, collectionID)
	if err != nil {
		return nil, err
	}
	if c.Access.Level < 2 {
		return nil, domain.Forbidden("no access to sharing")
	}
	viewer := c.Access.Level == 2
	rows, err := s.DB.Query(ctx, `SELECT u.id, u.email::text, u.email_md5, u.full_name, u.registered_at, cs.role
		FROM collection_shares cs JOIN users u ON u.id=cs.user_id
		WHERE cs.collection_id=$1 AND u.deleted_at IS NULL
		ORDER BY cs.created_at, u.id`, collectionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Collaborator
	for rows.Next() {
		var c Collaborator
		var registered time.Time
		if err := rows.Scan(&c.ID, &c.Email, &c.EmailMD5, &c.FullName, &registered, &c.Role); err != nil {
			return nil, err
		}
		c.Registered = domain.NewTime(registered).UTC().Format("2006-01-02T15:04:05.000Z")
		if viewer && c.ID != userID {
			c.Email = ""
			c.EmailMD5 = ""
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if c.Access.Level == 4 {
		invites, err := s.pendingInvites(ctx, collectionID)
		if err != nil {
			return nil, err
		}
		out = append(out, invites...)
	}
	if out == nil {
		out = []Collaborator{}
	}
	return out, nil
}

func (s *Store) pendingInvites(ctx context.Context, collectionID int64) ([]Collaborator, error) {
	rows, err := s.DB.Query(ctx, `SELECT id::text, coalesce(email::text,''), role
		FROM collection_invites
		WHERE collection_id=$1 AND revoked_at IS NULL AND accepted_at IS NULL
		  AND email IS NOT NULL AND (expires_at IS NULL OR expires_at > now())
		ORDER BY created_at`, collectionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Collaborator
	for rows.Next() {
		var c Collaborator
		if err := rows.Scan(&c.InviteID, &c.Email, &c.Role); err != nil {
			return nil, err
		}
		c.Pending = true
		c.EmailMD5 = platform.EmailMD5(c.Email)
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) CreateInvite(ctx context.Context, userID, collectionID int64, role string, emails []string, rotate bool) ([]string, []string, string, error) {
	if role != "member" && role != "viewer" {
		return nil, nil, "", domain.Validation("role", "role must be member or viewer")
	}
	c, err := s.GetCollection(ctx, userID, collectionID)
	if err != nil {
		return nil, nil, "", err
	}
	if c.Access.Level != 4 {
		return nil, nil, "", domain.Forbidden("only the owner can invite")
	}
	if len(emails) > 10 {
		return nil, nil, "", domain.Validation("emails", "at most 10 emails")
	}
	var pending int
	if err := s.DB.QueryRow(ctx, `SELECT count(*) FROM collection_invites
		WHERE collection_id=$1 AND revoked_at IS NULL AND accepted_at IS NULL
		  AND (expires_at IS NULL OR expires_at > now())`, collectionID).Scan(&pending); err != nil {
		return nil, nil, "", err
	}
	if pending+len(emails) > 100 {
		return nil, nil, "", domain.NewError(403, "too_many_invites", "too many pending invitations")
	}
	token, _, err := newInviteToken()
	if err != nil {
		return nil, nil, "", err
	}
	if len(emails) > 0 {
		links := make([]string, 0, len(emails))
		for _, raw := range emails {
			email := strings.ToLower(strings.TrimSpace(raw))
			if email == "" || !strings.Contains(email, "@") {
				return nil, nil, "", domain.Validation("emails", "invalid email")
			}
			t, _, err := newInviteToken()
			if err != nil {
				return nil, nil, "", err
			}
			_, err = s.DB.Exec(ctx, `INSERT INTO collection_invites
				(collection_id, token_hash, role, email, reusable, created_by)
				VALUES ($1,$2,$3,$4,FALSE,$5)`, collectionID, platform.TokenHash(t), role, email, userID)
			if err != nil {
				return nil, nil, "", err
			}
			links = append(links, t)
		}
		if err := s.bumpCollectionTree(ctx, collectionID); err != nil {
			return nil, nil, "", err
		}
		return emails, links, "", nil
	}
	// Reusable links are stored only as hashes, so a new link always rotates the
	// previous one. The response contains the plaintext exactly once.
	if _, err := s.DB.Exec(ctx, `UPDATE collection_invites SET revoked_at=now()
		WHERE collection_id=$1 AND reusable AND revoked_at IS NULL`, collectionID); err != nil {
		return nil, nil, "", err
	}
	if _, err := s.DB.Exec(ctx, `INSERT INTO collection_invites
		(collection_id, token_hash, role, reusable, created_by)
		VALUES ($1,$2,$3,TRUE,$4)`, collectionID, platform.TokenHash(token), role, userID); err != nil {
		return nil, nil, "", err
	}
	if err := s.bumpCollectionTree(ctx, collectionID); err != nil {
		return nil, nil, "", err
	}
	return nil, nil, token, nil
}

func newInviteToken() (string, []byte, error) {
	token := platform.RandomToken(32)
	return token, platform.TokenHash(token), nil
}

func (s *Store) Unshare(ctx context.Context, userID, collectionID int64) error {
	c, err := s.GetCollection(ctx, userID, collectionID)
	if err != nil {
		return err
	}
	if c.Access.Level < 2 {
		return domain.Forbidden("no access")
	}
	var users []int64
	if c.Access.Level == 4 {
		rows, err := s.DB.Query(ctx, `SELECT user_id FROM collection_shares WHERE collection_id=$1`, collectionID)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			users = append(users, id)
		}
		rows.Close()
		if _, err := s.DB.Exec(ctx, `DELETE FROM collection_shares WHERE collection_id=$1`, collectionID); err != nil {
			return err
		}
		if len(users) > 0 {
			if _, err := s.DB.Exec(ctx, `DELETE FROM group_collections WHERE collection_id=$1
				AND group_id IN (SELECT id FROM user_groups WHERE user_id = ANY($2))`, collectionID, users); err != nil {
				return err
			}
			_, _ = s.DB.Exec(ctx, `UPDATE users SET last_action=nextval('last_action_seq') WHERE id = ANY($1)`, users)
		}
		if _, err := s.DB.Exec(ctx, `UPDATE collection_invites SET revoked_at=now()
			WHERE collection_id=$1 AND revoked_at IS NULL`, collectionID); err != nil {
			return err
		}
	} else {
		if _, err := s.DB.Exec(ctx, `DELETE FROM collection_shares WHERE collection_id=$1 AND user_id=$2`, collectionID, userID); err != nil {
			return err
		}
		_, _ = s.DB.Exec(ctx, `DELETE FROM group_collections WHERE collection_id=$1
			AND group_id IN (SELECT id FROM user_groups WHERE user_id=$2)`, collectionID, userID)
	}
	invalidateAccessCache(ctx, append([]int64{userID}, users...)...)
	return s.bumpCollectionTree(ctx, collectionID)
}

func (s *Store) UpdateShareRole(ctx context.Context, ownerID, collectionID, targetID int64, role string) error {
	if role != "member" && role != "viewer" {
		return domain.Validation("role", "role must be member or viewer")
	}
	c, err := s.GetCollection(ctx, ownerID, collectionID)
	if err != nil {
		return err
	}
	if c.Access.Level != 4 {
		return domain.Forbidden("only the owner can change roles")
	}
	if targetID == c.User.ID || targetID == ownerID {
		return domain.Validation("userId", "cannot change the owner's role")
	}
	tag, err := s.DB.Exec(ctx, `UPDATE collection_shares SET role=$3, updated_at=now()
		WHERE collection_id=$1 AND user_id=$2`, collectionID, targetID, role)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return domain.NotFound("collaborator not found")
	}
	_, _ = s.DB.Exec(ctx, `UPDATE users SET last_action=nextval('last_action_seq') WHERE id=$1`, targetID)
	invalidateAccessCache(ctx, ownerID, targetID)
	return s.bumpCollectionTree(ctx, collectionID)
}

func (s *Store) RemoveShare(ctx context.Context, ownerID, collectionID, targetID int64) error {
	c, err := s.GetCollection(ctx, ownerID, collectionID)
	if err != nil {
		return err
	}
	if c.Access.Level != 4 {
		return domain.Forbidden("only the owner can remove collaborators")
	}
	if targetID == c.User.ID || targetID == ownerID {
		return domain.Validation("userId", "cannot remove the owner")
	}
	if _, err := s.DB.Exec(ctx, `DELETE FROM collection_shares WHERE collection_id=$1 AND user_id=$2`, collectionID, targetID); err != nil {
		return err
	}
	_, _ = s.DB.Exec(ctx, `DELETE FROM group_collections WHERE collection_id=$1
		AND group_id IN (SELECT id FROM user_groups WHERE user_id=$2)`, collectionID, targetID)
	_, _ = s.DB.Exec(ctx, `UPDATE users SET last_action=nextval('last_action_seq') WHERE id=$1`, targetID)
	invalidateAccessCache(ctx, ownerID, targetID)
	return s.bumpCollectionTree(ctx, collectionID)
}

func (s *Store) JoinByToken(ctx context.Context, userID int64, token string) (int64, string, error) {
	var inviteID string
	var collectionID int64
	var role string
	var email *string
	var reusable bool
	var accepted *time.Time
	var revoked *time.Time
	var expires *time.Time
	err := s.DB.QueryRow(ctx, `SELECT id::text, collection_id, role, email::text, reusable,
		accepted_at, revoked_at, expires_at FROM collection_invites WHERE token_hash=$1`,
		platform.TokenHash(token)).Scan(&inviteID, &collectionID, &role, &email, &reusable, &accepted, &revoked, &expires)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, "", domain.NewError(403, "CollaboratorsIncorrectToken", "incorrect token")
	}
	if err != nil {
		return 0, "", err
	}
	if revoked != nil || (expires != nil && expires.Before(time.Now())) {
		return 0, "", domain.NewError(403, "CollaboratorsIncorrectToken", "incorrect token")
	}
	if accepted != nil && !reusable {
		return 0, "", domain.NewError(403, "CollaboratorsAlready", "already joined")
	}
	u, err := s.GetUserByID(ctx, userID)
	if err != nil {
		return 0, "", err
	}
	if email != nil && !strings.EqualFold(*email, u.Email) {
		return 0, "", domain.NewError(403, "CollaboratorsIncorrectToken", "token is for another email")
	}
	tag, err := s.DB.Exec(ctx, `INSERT INTO collection_shares (collection_id, user_id, role, created_by)
		VALUES ($1,$2,$3,(SELECT created_by FROM collection_invites WHERE id=$4))
		ON CONFLICT (collection_id, user_id) DO NOTHING`, collectionID, userID, role, inviteID)
	if err != nil {
		return 0, "", err
	}
	if tag.RowsAffected() == 0 {
		return 0, "", domain.NewError(403, "CollaboratorsAlready", "already joined")
	}
	if !reusable {
		if _, err := s.DB.Exec(ctx, `UPDATE collection_invites SET accepted_at=now(), accepted_by=$2
			WHERE id=$1`, inviteID, userID); err != nil {
			return 0, "", err
		}
	}
	if err := s.appendToFirstGroup(ctx, userID, collectionID); err != nil {
		return 0, "", err
	}
	_, _ = s.DB.Exec(ctx, `UPDATE users SET last_action=nextval('last_action_seq') WHERE id=$1`, userID)
	invalidateAccessCache(ctx, userID)
	if err := s.bumpCollectionTree(ctx, collectionID); err != nil {
		return 0, "", err
	}
	return collectionID, role, nil
}

func (s *Store) JoinCollection(ctx context.Context, userID, collectionID int64, token string) (string, error) {
	cid, role, err := s.JoinByToken(ctx, userID, token)
	if err != nil {
		return "", err
	}
	if cid != collectionID {
		return "", domain.NewError(403, "CollaboratorsNoCollection", "token is for another collection")
	}
	return role, nil
}

func (s *Store) bumpCollectionTree(ctx context.Context, collectionID int64) error {
	_, err := s.DB.Exec(ctx, `WITH RECURSIVE tree AS (
		SELECT id FROM collections WHERE id=$1
		UNION ALL SELECT c.id FROM collections c JOIN tree t ON c.parent_id=t.id
	) UPDATE collections SET last_action=nextval('last_action_seq'), updated_at=now(),
		version=version+1 WHERE id IN (SELECT id FROM tree)`, collectionID)
	return err
}

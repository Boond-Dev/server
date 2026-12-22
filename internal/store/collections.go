package store

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/boond-dev/server/internal/domain"
	"github.com/boond-dev/server/internal/platform"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const accessibleIDsSQL = `
		WITH RECURSIVE roots AS (
			SELECT c.id FROM collections c WHERE c.owner_id = $1
			UNION
			SELECT c.id FROM collections c
			JOIN collection_shares s ON s.collection_id = c.id
			WHERE s.user_id = $1
		), tree AS (
			SELECT id FROM roots
			UNION
			SELECT c.id FROM collections c JOIN tree t ON c.parent_id = t.id
		)
		SELECT id FROM tree`

const collectionColumns = `c.id, c.owner_id, c.parent_id, c.title, c.description, c.slug,
	c.public, c.expanded, c.view, c.sort, c.color, c.cover, c.count,
	c.created_at, c.updated_at, c.last_action, c.version`

func (s *Store) accessibleCollectionIDs(ctx context.Context, userID int64) ([]int64, map[int64]string, map[int64]int64, error) {
	cache := cacheFrom(ctx)
	if entry, ok := cache.get(userID); ok {
		return entry.ids, entry.shares, entry.parents, nil
	}
	rows, err := s.DB.Query(ctx, accessibleIDsSQL, userID)
	if err != nil {
		return nil, nil, nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, nil, nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, nil, err
	}
	shares := map[int64]string{}
	parents := map[int64]int64{}
	if len(ids) == 0 {
		return ids, shares, parents, nil
	}
	rows, err = s.DB.Query(ctx, `SELECT collection_id, role FROM collection_shares WHERE user_id=$1`, userID)
	if err != nil {
		return nil, nil, nil, err
	}
	for rows.Next() {
		var id int64
		var role string
		if err := rows.Scan(&id, &role); err != nil {
			rows.Close()
			return nil, nil, nil, err
		}
		shares[id] = role
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, nil, err
	}
	rows, err = s.DB.Query(ctx, `SELECT id, coalesce(parent_id,0) FROM collections WHERE id = ANY($1)`, ids)
	if err != nil {
		return nil, nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, parent int64
		if err := rows.Scan(&id, &parent); err != nil {
			return nil, nil, nil, err
		}
		parents[id] = parent
	}
	if err := rows.Err(); err != nil {
		return nil, nil, nil, err
	}
	cache.put(userID, accessEntry{ids: ids, shares: shares, parents: parents})
	return ids, shares, parents, nil
}

func (s *Store) AccessibleCollectionIDs(ctx context.Context, userID int64) ([]int64, error) {
	ids, _, _, err := s.accessibleCollectionIDs(ctx, userID)
	return ids, err
}

func (s *Store) ListCollections(ctx context.Context, userID int64) ([]domain.Collection, error) {
	ids, shares, parents, err := s.accessibleCollectionIDs(ctx, userID)
	if err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return []domain.Collection{}, nil
	}
	rows, err := s.DB.Query(ctx, `SELECT `+collectionColumns+`
		FROM collections c WHERE c.id = ANY($1)
		ORDER BY c.parent_id NULLS FIRST, c.sort, c.id`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	byID := map[int64]*domain.Collection{}
	var list []domain.Collection
	for rows.Next() {
		c, _, err := scanCollection(rows)
		if err != nil {
			return nil, err
		}
		byID[c.ID] = c
		list = append(list, *c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range list {
		c := &list[i]
		c.Access = s.accessFor(c, userID, shares, parents, byID)
		c.Author = c.Access.Level == 4
		if c.Access.Root && !c.Author {
			c.Parent = nil
			c.ParentID = nil
		}
		if c.Access.Level > 0 && c.Access.Level < 4 {
			c.Collaborators = collaboratorRef(c.ID)
		}
	}
	return list, nil
}

func (s *Store) GetCollection(ctx context.Context, userID, id int64) (*domain.Collection, error) {
	ids, shares, parents, err := s.accessibleCollectionIDs(ctx, userID)
	if err != nil {
		return nil, err
	}
	if !containsID(ids, id) {
		return nil, domain.NotFound("collection not found")
	}
	row := s.DB.QueryRow(ctx, `SELECT `+collectionColumns+` FROM collections c WHERE c.id=$1`, id)
	c, _, err := scanCollection(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, domain.NotFound("collection not found")
	}
	if err != nil {
		return nil, err
	}
	byID := map[int64]*domain.Collection{id: c}
	c.Access = s.accessFor(c, userID, shares, parents, byID)
	c.Author = c.Access.Level == 4
	if c.Access.Root && !c.Author {
		c.Parent = nil
		c.ParentID = nil
	}
	if c.Access.Level > 0 && c.Access.Level < 4 {
		c.Collaborators = collaboratorRef(c.ID)
	}
	return c, nil
}

func (s *Store) accessFor(c *domain.Collection, userID int64, shares map[int64]string, parents map[int64]int64, byID map[int64]*domain.Collection) domain.Access {
	level := 0
	root := false
	if c.User.ID == userID {
		level = 4
		root = c.Parent == nil
	} else {
		cur := c.ID
		for cur != 0 {
			if role, ok := shares[cur]; ok {
				if role == "member" && level < 3 {
					level = 3
				}
				if role == "viewer" && level < 2 {
					level = 2
				}
				// The collection where the caller's share is attached is their root.
				if cur == c.ID && level >= 2 {
					root = true
				}
			}
			next := parents[cur]
			if next == cur {
				break
			}
			cur = next
		}
		if level == 0 && c.Public {
			level = 1
			root = c.Parent == nil
		}
	}
	return domain.Access{For: userID, Level: level, Root: root, Draggable: level == 4}
}

func (s *Store) CreateCollection(ctx context.Context, ownerID int64, in domain.CollectionInput) (*domain.Collection, error) {
	title := ""
	if in.Title != nil {
		title = strings.TrimSpace(*in.Title)
	}
	if title == "" {
		return nil, domain.Validation("title", "title is required")
	}
	if len([]rune(title)) > 1000 {
		return nil, domain.Validation("title", "title is too long")
	}
	view := "list"
	if in.View != nil {
		view = *in.View
	}
	if !validView(view) {
		return nil, domain.Validation("view", "`"+view+"` is not a valid view")
	}
	var parent any
	collectionOwner := ownerID
	if in.ParentID != nil && *in.ParentID > 0 {
		p, err := s.GetCollection(ctx, ownerID, *in.ParentID)
		if err != nil {
			return nil, domain.NotFound("parent collection not found")
		}
		if p.Access.Level < 3 {
			return nil, domain.Forbidden("no write access to parent collection")
		}
		if p.User.ID != ownerID {
			collectionOwner = p.User.ID
		}
		parent = *in.ParentID
	}
	sort := float64(0)
	if in.Sort != nil {
		sort = *in.Sort
	} else {
		_ = s.DB.QueryRow(ctx, `SELECT coalesce(max(sort),0)+1 FROM collections
			WHERE owner_id=$1 AND parent_id IS NOT DISTINCT FROM $2`, collectionOwner, parent).Scan(&sort)
	}
	cover := []string{}
	if in.Cover != nil {
		cover = *in.Cover
	}
	coverJSON, _ := json.Marshal(cover)
	color := "#0c797d"
	if in.Color != nil && *in.Color != "" {
		color = *in.Color
	}
	if !validColor(color) {
		return nil, domain.Validation("color", "invalid color")
	}
	if len(cover) > 1 {
		return nil, domain.Validation("cover", "at most one cover")
	}
	desc := ""
	if in.Description != nil {
		desc = *in.Description
	}
	public := in.Public != nil && *in.Public
	if public {
		var confirmed bool
		if err := s.DB.QueryRow(ctx, `SELECT email_confirmed FROM users WHERE id=$1`, collectionOwner).Scan(&confirmed); err != nil {
			return nil, err
		}
		if !confirmed {
			return nil, domain.NewError(422, "email_unverified", "email must be confirmed before publishing")
		}
	}
	baseSlug := platform.Slugify(title)
	if in.Slug != nil && strings.TrimSpace(*in.Slug) != "" {
		baseSlug = platform.Slugify(*in.Slug)
	}
	slug := baseSlug
	for i := 2; ; i++ {
		var exists bool
		err := s.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM collections WHERE owner_id=$1 AND slug=$2)`, collectionOwner, slug).Scan(&exists)
		if err != nil {
			return nil, err
		}
		if !exists {
			break
		}
		slug = fmt.Sprintf("%s-%d", baseSlug, i)
	}
	if in.Sort != nil {
		if _, err := s.DB.Exec(ctx, `UPDATE collections SET sort=sort+1
			WHERE owner_id=$1 AND parent_id IS NOT DISTINCT FROM $2 AND sort >= $3`,
			collectionOwner, parent, sort); err != nil {
			return nil, err
		}
	}
	var id int64
	err := s.DB.QueryRow(ctx, `INSERT INTO collections
		(owner_id, parent_id, title, description, slug, public, view, sort, color, cover)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10::jsonb) RETURNING id`,
		collectionOwner, parent, title, desc, slug, public, view, sort, color, string(coverJSON)).Scan(&id)
	if err != nil {
		return nil, err
	}
	if parent == nil && collectionOwner == ownerID {
		_ = s.appendToFirstGroup(ctx, ownerID, id)
	}
	invalidateAccessCache(ctx, ownerID, collectionOwner)
	return s.GetCollection(ctx, ownerID, id)
}

func (s *Store) appendToFirstGroup(ctx context.Context, userID, collectionID int64) error {
	var groupID string
	err := s.DB.QueryRow(ctx, `SELECT id FROM user_groups WHERE user_id=$1 ORDER BY sort, public_id LIMIT 1`, userID).Scan(&groupID)
	if errors.Is(err, pgx.ErrNoRows) {
		if err := s.DB.QueryRow(ctx, `INSERT INTO user_groups (user_id, public_id, title, sort)
			VALUES ($1,'g1','My Collections',0) RETURNING id`, userID).Scan(&groupID); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	var pos int
	_ = s.DB.QueryRow(ctx, `SELECT coalesce(max(position),-1)+1 FROM group_collections WHERE group_id=$1`, groupID).Scan(&pos)
	_, err = s.DB.Exec(ctx, `INSERT INTO group_collections (group_id, collection_id, position)
		VALUES ($1,$2,$3) ON CONFLICT DO NOTHING`, groupID, collectionID, pos)
	return err
}

func (s *Store) UpdateCollection(ctx context.Context, userID, id int64, in domain.CollectionInput) (*domain.Collection, error) {
	c, err := s.GetCollection(ctx, userID, id)
	if err != nil {
		return nil, err
	}
	if c.Access.Level < 3 {
		return nil, domain.Forbidden("no write access to this collection")
	}
	owner := c.Access.Level == 4
	if in.ParentSet && !owner {
		return nil, domain.Forbidden("only the owner can move this collection")
	}
	if in.Public != nil && !owner {
		return nil, domain.Forbidden("only the owner can change public access")
	}
	if in.Title != nil {
		title := strings.TrimSpace(*in.Title)
		if title == "" {
			return nil, domain.Validation("title", "title cannot be empty")
		}
		if len([]rune(title)) > 1000 {
			return nil, domain.Validation("title", "title is too long")
		}
		c.Title = title
	}
	if in.Description != nil {
		c.Description = *in.Description
	}
	if in.View != nil {
		if !validView(*in.View) {
			return nil, domain.Validation("view", "`"+*in.View+"` is not a valid view")
		}
		c.View = *in.View
	}
	if in.Slug != nil && owner {
		slug := platform.Slugify(*in.Slug)
		var exists bool
		if err := s.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM collections
			WHERE owner_id=$1 AND slug=$2 AND id<>$3)`, c.User.ID, slug, id).Scan(&exists); err != nil {
			return nil, err
		}
		if exists {
			return nil, domain.Conflict("slug already exists")
		}
		c.Slug = slug
	}
	if in.Public != nil {
		if *in.Public && !c.Public {
			var confirmed bool
			if err := s.DB.QueryRow(ctx, `SELECT email_confirmed FROM users WHERE id=$1`, c.User.ID).Scan(&confirmed); err != nil {
				return nil, err
			}
			if !confirmed {
				return nil, domain.NewError(422, "email_unverified", "email must be confirmed before publishing")
			}
		}
		c.Public = *in.Public
	}
	if in.Expanded != nil {
		c.Expanded = *in.Expanded
	}
	if in.Color != nil {
		if !validColor(*in.Color) {
			return nil, domain.Validation("color", "invalid color")
		}
		c.Color = *in.Color
	}
	if in.Cover != nil {
		if len(*in.Cover) > 1 {
			return nil, domain.Validation("cover", "at most one cover")
		}
		c.Cover = *in.Cover
	}
	oldSort := c.Sort
	if in.Sort != nil {
		c.Sort = *in.Sort
	}
	parent := c.ParentID
	oldParent := c.ParentID
	if in.ParentSet || in.ParentID != nil {
		if in.ParentID == nil || *in.ParentID == 0 {
			parent = nil
		} else {
			p, err := s.GetCollection(ctx, userID, *in.ParentID)
			if err != nil {
				return nil, err
			}
			if p.User.ID != userID {
				return nil, domain.Forbidden("parent collection is not owned by you")
			}
			if p.ID == id || s.isDescendant(ctx, p.ID, id) {
				return nil, domain.Validation("parent.$id", "collection cycle")
			}
			pid := p.ID
			parent = &pid
		}
	}
	parentChanged := !sameInt64(oldParent, parent)
	if parentChanged && in.Sort == nil {
		_ = s.DB.QueryRow(ctx, `SELECT coalesce(max(sort),0)+1 FROM collections
			WHERE owner_id=$1 AND parent_id IS NOT DISTINCT FROM $2 AND id<>$3`,
			c.User.ID, parent, id).Scan(&c.Sort)
	}
	sortChanged := c.Sort != oldSort || parentChanged
	if sortChanged {
		if _, err := s.DB.Exec(ctx, `UPDATE collections SET sort=sort+1
			WHERE owner_id=$1 AND parent_id IS NOT DISTINCT FROM $2 AND id<>$3 AND sort >= $4`,
			c.User.ID, parent, id, c.Sort); err != nil {
			return nil, err
		}
	}
	cover, _ := json.Marshal(c.Cover)
	cmd, err := s.DB.Exec(ctx, `UPDATE collections SET title=$2, description=$3, public=$4,
		expanded=$5, view=$6, sort=$7, color=$8, cover=$9::jsonb, parent_id=$10, slug=$11,
		updated_at=now(), version=version+1, last_action=nextval('last_action_seq')
		WHERE id=$1`,
		id, c.Title, c.Description, c.Public, c.Expanded, c.View, c.Sort, c.Color, string(cover), parent, c.Slug)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return nil, domain.Conflict("slug already exists")
		}
		return nil, err
	}
	if cmd.RowsAffected() == 0 {
		return nil, domain.NotFound("collection not found")
	}
	if owner {
		if parent == nil {
			_ = s.appendToFirstGroup(ctx, userID, id)
		} else {
			_, _ = s.DB.Exec(ctx, `DELETE FROM group_collections WHERE collection_id=$1`, id)
		}
	}
	invalidateAccessCache(ctx, userID)
	return s.GetCollection(ctx, userID, id)
}

func (s *Store) isDescendant(ctx context.Context, candidate, ancestor int64) bool {
	var exists bool
	err := s.DB.QueryRow(ctx, `WITH RECURSIVE tree AS (
		SELECT id, parent_id FROM collections WHERE id=$1
		UNION ALL SELECT c.id,c.parent_id FROM collections c JOIN tree t ON c.id=t.parent_id
	) SELECT EXISTS(SELECT 1 FROM tree WHERE id=$2)`, candidate, ancestor).Scan(&exists)
	return err == nil && exists
}

func (s *Store) DeleteCollection(ctx context.Context, userID, id int64) error {
	c, err := s.GetCollection(ctx, userID, id)
	if err != nil {
		return err
	}
	if c.Access.Level != 4 {
		return domain.Forbidden("only the owner can delete this collection")
	}
	err = s.InTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `WITH RECURSIVE tree AS (
			SELECT id FROM collections WHERE id=$1
			UNION ALL SELECT c.id FROM collections c JOIN tree t ON c.parent_id=t.id
		) SELECT id FROM tree`, id)
		if err != nil {
			return err
		}
		var ids []int64
		for rows.Next() {
			var cid int64
			if err := rows.Scan(&cid); err != nil {
				rows.Close()
				return err
			}
			ids = append(ids, cid)
		}
		rows.Close()
		if len(ids) == 0 {
			return domain.NotFound("collection not found")
		}
		if _, err := tx.Exec(ctx, `UPDATE raindrops SET
			trashed_from_collection_id=collection_id, collection_id=-99, removed=TRUE,
			updated_at=now() WHERE collection_id = ANY($1) AND deleted_at IS NULL`, ids); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM collections WHERE id = ANY($1)`, ids); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE tags SET count=(SELECT count(*) FROM raindrop_tags rt
			JOIN raindrops r ON r.id=rt.raindrop_id
			WHERE rt.tag_id=tags.id AND r.deleted_at IS NULL AND r.collection_id <> -99)
			WHERE owner_id=$1`, userID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE users SET last_action=nextval('last_action_seq'), updated_at=now() WHERE id=$1`, userID); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return err
	}
	invalidateAccessCache(ctx, userID)
	return s.RefreshStats(ctx, userID)
}

func (s *Store) EmptyTrash(ctx context.Context, userID int64) error {
	_, err := s.PurgeTrash(ctx, userID)
	return err
}

func (s *Store) PurgeTrash(ctx context.Context, userID int64) ([]PurgedFile, error) {
	var files []PurgedFile
	err := s.InTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `DELETE FROM raindrops WHERE owner_id=$1 AND collection_id=-99 RETURNING file_json,creator_id`, userID)
		if err != nil {
			return err
		}
		files, err = s.recordPurges(ctx, tx, rows)
		if err != nil {
			return err
		}
		if err = s.recountTagsTx(ctx, tx, userID); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE users SET last_action=nextval('last_action_seq'), updated_at=now() WHERE id=$1`, userID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return files, s.RefreshStats(ctx, userID)
}

func (s *Store) BulkCollections(ctx context.Context, userID int64, expanded *bool, sort *string, view *string) error {
	if expanded != nil {
		if _, err := s.DB.Exec(ctx, `UPDATE collections SET expanded=$2, updated_at=now(),
			version=version+1, last_action=nextval('last_action_seq') WHERE owner_id=$1`, userID, *expanded); err != nil {
			return err
		}
	}
	if view != nil && validView(*view) {
		if _, err := s.DB.Exec(ctx, `UPDATE collections SET view=$2, updated_at=now(),
			version=version+1, last_action=nextval('last_action_seq') WHERE owner_id=$1`, userID, *view); err != nil {
			return err
		}
	}
	if sort != nil {
		switch *sort {
		case "title", "-title":
			dir := "ASC"
			if *sort == "-title" {
				dir = "DESC"
			}
			if _, err := s.DB.Exec(ctx, `WITH ranked AS (
				SELECT id, row_number() OVER (PARTITION BY parent_id ORDER BY lower(title) `+dir+`, id) - 1 AS pos
				FROM collections WHERE owner_id=$1
			) UPDATE collections c SET sort=r.pos FROM ranked r WHERE c.id=r.id`, userID); err != nil {
				return err
			}
		case "-count":
			if _, err := s.DB.Exec(ctx, `WITH ranked AS (
				SELECT id, row_number() OVER (PARTITION BY parent_id ORDER BY count DESC, id) - 1 AS pos
				FROM collections WHERE owner_id=$1
			) UPDATE collections c SET sort=r.pos FROM ranked r WHERE c.id=r.id`, userID); err != nil {
				return err
			}
		}
		if _, err := s.DB.Exec(ctx, `UPDATE users SET last_action=nextval('last_action_seq'), updated_at=now() WHERE id=$1`, userID); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) CleanCollections(ctx context.Context, userID int64) (int, error) {
	total := 0
	for {
		tag, err := s.DB.Exec(ctx, `DELETE FROM collections c WHERE c.owner_id=$1 AND c.count=0
			AND NOT EXISTS (SELECT 1 FROM collections ch WHERE ch.parent_id=c.id)`, userID)
		if err != nil {
			return total, err
		}
		n := int(tag.RowsAffected())
		total += n
		if n == 0 {
			break
		}
	}
	if total > 0 {
		// Clients poll last_action; without a bump they keep showing the deleted
		// collections until something else happens.
		if _, err := s.DB.Exec(ctx, `UPDATE users SET last_action=nextval('last_action_seq'),
			updated_at=now() WHERE id=$1`, userID); err != nil {
			return total, err
		}
	}
	invalidateAccessCache(ctx, userID)
	return total, nil
}

func (s *Store) LastAction(ctx context.Context, userID, collectionID int64) (string, string, error) {
	if collectionID <= 0 {
		var last int64
		var updated domain.Time
		var version int64
		err := s.DB.QueryRow(ctx, `SELECT last_action, updated_at, 0 FROM users WHERE id=$1`, userID).Scan(&last, &updated, &version)
		if errors.Is(err, pgx.ErrNoRows) {
			return "", "", domain.NotFound("user not found")
		}
		if err != nil {
			return "", "", err
		}
		return fmt.Sprintf("%s:%d", updated.UTC().Format("2006-01-02T15:04:05.000Z"), last), "0", nil
	}
	var last, version int64
	var updated domain.Time
	err := s.DB.QueryRow(ctx, `SELECT last_action, updated_at, version FROM collections WHERE id=$1`, collectionID).Scan(&last, &updated, &version)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", domain.NotFound("collection not found")
	}
	if err != nil {
		return "", "", err
	}
	return fmt.Sprintf("%s:%d", updated.UTC().Format("2006-01-02T15:04:05.000Z"), last), fmt.Sprint(version), nil
}

func (s *Store) RecountCollection(ctx context.Context, id int64) {
	_, _ = s.DB.Exec(ctx, `UPDATE collections SET count=(SELECT count(*) FROM raindrops
		WHERE collection_id=$1 AND deleted_at IS NULL), updated_at=now() WHERE id=$1`, id)
}

func (s *Store) appendCollectionToGroups(ctx context.Context, userID, collectionID int64) error {
	return s.appendToFirstGroup(ctx, userID, collectionID)
}

func validView(v string) bool {
	return v == "list" || v == "simple" || v == "grid" || v == "masonry"
}

func sameInt64(a, b *int64) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func validColor(v string) bool {
	if len(v) != 7 || v[0] != '#' {
		return false
	}
	for _, r := range v[1:] {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')) {
			return false
		}
	}
	return true
}

func containsID(ids []int64, id int64) bool {
	for _, v := range ids {
		if v == id {
			return true
		}
	}
	return false
}

func collaboratorRef(id int64) *domain.StringRef {
	sum := md5.Sum([]byte(fmt.Sprintf("collection:%d", id)))
	return &domain.StringRef{ID: hex.EncodeToString(sum[:])[:24]}
}

func scanCollection(row pgx.Row) (*domain.Collection, int64, error) {
	var c domain.Collection
	var parent *int64
	var cover []byte
	var created, updated domain.Time
	var last, version int64
	err := row.Scan(&c.ID, &c.User.ID, &parent, &c.Title, &c.Description, &c.Slug,
		&c.Public, &c.Expanded, &c.View, &c.Sort, &c.Color, &cover, &c.Count,
		&created, &updated, &last, &version)
	if err != nil {
		return nil, 0, err
	}
	c.Created = created
	c.LastUpdate = updated
	if parent != nil {
		c.Parent = &domain.Ref{ID: *parent}
		c.ParentID = parent
	}
	if len(cover) > 0 {
		_ = json.Unmarshal(cover, &c.Cover)
	}
	if c.Cover == nil {
		c.Cover = []string{}
	}
	return &c, last, nil
}

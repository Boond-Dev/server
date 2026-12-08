package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/boond-dev/server/internal/domain"
	"github.com/boond-dev/server/internal/platform"
	"github.com/jackc/pgx/v5"
)

const raindropColumns = `r.id, r.owner_id, r.creator_id, r.collection_id,
	coalesce(r.trashed_from_collection_id,0), r.title, r.excerpt, r.note, r.link,
	r.canonical_url, r.duplicate_key, r.domain, r.type, r.cover, r.media,
	r.important, r.broken, r.removed, r.duplicate_of, r.cache_status, r.cache_size,
	r.cache_created_at, r.file_json, r.order_index, r.reminder_at, r.created_at,
	r.updated_at, coalesce(cu.full_name,''), r.deleted_at`

// CountLiveRaindrops returns the number of non-trashed bookmarks owned by a
// user. It is used by the backup worker to detect a stale empty backup.
func (s *Store) CountLiveRaindrops(ctx context.Context, userID int64) (int, error) {
	var n int
	err := s.DB.QueryRow(ctx, `SELECT count(*) FROM raindrops
		WHERE owner_id=$1 AND deleted_at IS NULL AND collection_id <> -99`, userID).Scan(&n)
	return n, err
}

func (s *Store) ListRaindrops(ctx context.Context, userID, collectionID int64, search, sort string, page, perpage int, nested bool) ([]*domain.Raindrop, int, error) {
	if perpage <= 0 {
		perpage = 25
	}
	if perpage > 50 {
		perpage = 50
	}
	if page < 0 {
		page = 0
	}
	ids, err := s.AccessibleCollectionIDs(ctx, userID)
	if err != nil {
		return nil, 0, err
	}
	where := []string{"r.deleted_at IS NULL"}
	args := []any{}
	add := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}
	switch collectionID {
	case 0:
		userArg := add(userID)
		if len(ids) == 0 {
			where = append(where, "r.collection_id = -1", "r.owner_id = "+userArg)
		} else {
			where = append(where, "(r.collection_id = ANY("+add(ids)+") OR (r.collection_id = -1 AND r.owner_id = "+userArg+"))")
		}
	case -1:
		where = append(where, "r.collection_id = -1", "r.owner_id = "+add(userID))
	case -99:
		where = append(where, "r.collection_id = -99", "r.owner_id = "+add(userID))
	default:
		if !containsID(ids, collectionID) {
			return nil, 0, domain.NotFound("collection not found")
		}
		scope := []int64{collectionID}
		if nested {
			scope = s.descendantIDs(ctx, collectionID)
		}
		where = append(where, "r.collection_id = ANY("+add(scope)+")")
	}
	if search != "" {
		clause, searchArgs, err := buildSearch(search)
		if err != nil {
			return nil, 0, err
		}
		where = append(where, clause)
		args = append(args, searchArgs...)
	}
	// The search builder uses ? placeholders; convert them to $N after all args are known.
	whereSQL := strings.Join(where, " AND ")
	whereSQL, args = numberPlaceholders(whereSQL, args)

	countSQL := `SELECT count(*) FROM raindrops r JOIN users cu ON cu.id=r.creator_id WHERE ` + whereSQL
	var total int
	if err := s.DB.QueryRow(ctx, countSQL, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rankPrefix := ""
	if search != "" && (sort == "score" || sort == "") {
		// websearch_to_tsquery is immutable, so the GIN index on search_vector can
		// serve the @@ filter and the ranking (a tsquery built at runtime from a
		// parameter forces a sequential scan).
		rankArg := addArg(&args, search)
		rankPrefix = fmt.Sprintf("ts_rank(r.search_vector, websearch_to_tsquery('simple', %s)) DESC, ", rankArg)
	}
	order := rankPrefix + orderClause(sort)
	limit := addArg(&args, perpage)
	offset := addArg(&args, pageOffset(page, perpage))
	sql := `SELECT ` + raindropColumns + ` FROM raindrops r JOIN users cu ON cu.id=r.creator_id
		WHERE ` + whereSQL + ` ORDER BY ` + order + ` LIMIT ` + limit + ` OFFSET ` + offset
	rows, err := s.DB.Query(ctx, sql, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var items []*domain.Raindrop
	for rows.Next() {
		r, err := scanRaindrop(rows)
		if err != nil {
			return nil, 0, err
		}
		items = append(items, r)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	// Two batched queries instead of two per row: a 50-item page used to cost 101
	// round trips.
	if err := s.loadBatchTagsAndHighlights(ctx, userID, items); err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

// loadBatchTagsAndHighlights fills Tags and Highlights for a whole page with two
// queries (one per relation) instead of two per raindrop.
func (s *Store) loadBatchTagsAndHighlights(ctx context.Context, userID int64, items []*domain.Raindrop) error {
	if len(items) == 0 {
		return nil
	}
	ids := make([]int64, 0, len(items))
	byID := make(map[int64]*domain.Raindrop, len(items))
	for _, item := range items {
		ids = append(ids, item.ID)
		byID[item.ID] = item
		item.Tags = []string{}
		item.Highlights = []domain.Highlight{}
	}

	tagRows, err := s.DB.Query(ctx, `SELECT rt.raindrop_id, t.display_name FROM raindrop_tags rt
		JOIN tags t ON t.id=rt.tag_id WHERE rt.raindrop_id = ANY($1)
		ORDER BY rt.raindrop_id, lower(t.display_name)`, ids)
	if err != nil {
		return err
	}
	for tagRows.Next() {
		var raindropID int64
		var name string
		if err := tagRows.Scan(&raindropID, &name); err != nil {
			tagRows.Close()
			return err
		}
		if item := byID[raindropID]; item != nil {
			item.Tags = append(item.Tags, name)
		}
	}
	tagRows.Close()
	if err := tagRows.Err(); err != nil {
		return err
	}

	highlightRows, err := s.DB.Query(ctx, `SELECT raindrop_id, id, text, note, color, position,
		created_at, updated_at FROM highlights
		WHERE raindrop_id = ANY($1) AND user_id=$2
		ORDER BY raindrop_id, created_at`, ids, userID)
	if err != nil {
		return err
	}
	defer highlightRows.Close()
	for highlightRows.Next() {
		var raindropID int64
		var h domain.Highlight
		var pos []byte
		if err := highlightRows.Scan(&raindropID, &h.ID, &h.Text, &h.Note, &h.Color, &pos,
			&h.Created, &h.LastUpdate); err != nil {
			return err
		}
		if len(pos) > 0 {
			h.Position = pos
		}
		if item := byID[raindropID]; item != nil {
			item.Highlights = append(item.Highlights, h)
		}
	}
	return highlightRows.Err()
}

func (s *Store) GetRaindrop(ctx context.Context, userID, id int64) (*domain.Raindrop, error) {
	row := s.DB.QueryRow(ctx, `SELECT `+raindropColumns+` FROM raindrops r
		JOIN users cu ON cu.id=r.creator_id WHERE r.id=$1 AND r.deleted_at IS NULL`, id)
	r, err := scanRaindrop(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, domain.NotFound("raindrop not found")
	}
	if err != nil {
		return nil, err
	}
	if !s.canReadRaindrop(ctx, userID, r) {
		return nil, domain.NotFound("raindrop not found")
	}
	if err := s.loadRaindropTags(ctx, r); err != nil {
		return nil, err
	}
	if err := s.loadRaindropHighlights(ctx, userID, r); err != nil {
		return nil, err
	}
	return r, nil
}

func (s *Store) DeleteRaindrop(ctx context.Context, userID, id int64) error {
	current, err := s.GetRaindrop(ctx, userID, id)
	if err != nil {
		return err
	}
	if !s.canWriteRaindrop(ctx, userID, current) {
		return domain.Forbidden("no write access")
	}
	err = s.InTx(ctx, func(tx pgx.Tx) error {
		if current.CollectionID == -99 {
			if _, err := tx.Exec(ctx, `DELETE FROM raindrops WHERE id=$1`, id); err != nil {
				return err
			}
		} else {
			if _, err := tx.Exec(ctx, `UPDATE raindrops SET trashed_from_collection_id=collection_id,
				collection_id=-99, removed=TRUE, updated_at=now() WHERE id=$1`, id); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE collections SET count=(SELECT count(*) FROM raindrops
			WHERE collection_id=$1 AND deleted_at IS NULL), updated_at=now(),
			version=version+1, last_action=nextval('last_action_seq') WHERE id=$1`, current.CollectionID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE tags SET count=(SELECT count(*) FROM raindrop_tags rt
			JOIN raindrops r ON r.id=rt.raindrop_id
			WHERE rt.tag_id=tags.id AND r.deleted_at IS NULL AND r.collection_id <> -99)
			WHERE owner_id=$1`, current.User.ID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE users SET last_action=nextval('last_action_seq'), updated_at=now() WHERE id=$1`, userID)
		return err
	})
	if err != nil {
		return err
	}
	return s.RefreshStats(ctx, current.User.ID)
}

func (s *Store) allScopeIDs(ctx context.Context, userID, collectionID int64, search string) ([]int64, error) {
	var ids []int64
	for page := 0; ; page++ {
		list, total, err := s.ListRaindrops(ctx, userID, collectionID, search, "sort", page, 50, false)
		if err != nil {
			return nil, err
		}
		for _, r := range list {
			ids = append(ids, r.ID)
		}
		if len(ids) >= total || len(list) == 0 {
			break
		}
	}
	return ids, nil
}

// PurgedFile describes a blob that became unreachable because its raindrop was
// hard-deleted. The caller removes it from storage and returns the quota.
type PurgedFile struct {
	Key   string
	Size  int64
	Owner int64
}

func (s *Store) BatchDeleteRaindrops(ctx context.Context, userID, collectionID int64, ids []int64, dangerAll bool, search string) (int, []PurgedFile, error) {
	if len(ids) == 0 && !dangerAll {
		return 0, nil, domain.Validation("ids", "nothing selected")
	}
	if len(ids) == 0 {
		all, err := s.allScopeIDs(ctx, userID, collectionID, search)
		if err != nil {
			return 0, nil, err
		}
		ids = all
	}
	if len(ids) == 0 {
		return 0, nil, nil
	}
	items := make([]*domain.Raindrop, 0, len(ids))
	for _, id := range ids {
		item, err := s.GetRaindrop(ctx, userID, id)
		if err != nil {
			return 0, nil, err
		}
		// Read access (collaborator/viewer) is not enough to delete: the single
		// item path checks write access, and batch delete must not be a way
		// around it.
		if !s.canWriteRaindrop(ctx, userID, item) {
			return 0, nil, domain.Forbidden("no write access")
		}
		items = append(items, item)
	}
	purged := make([]PurgedFile, 0, 2)
	owners := map[int64]bool{}
	err := s.InTx(ctx, func(tx pgx.Tx) error {
		for _, item := range items {
			if item.CollectionID == -99 {
				if _, err := tx.Exec(ctx, `DELETE FROM raindrops WHERE id=$1`, item.ID); err != nil {
					return err
				}
				if item.File != nil && item.File.Key != "" {
					purged = append(purged, PurgedFile{Key: item.File.Key, Size: item.File.Size, Owner: item.User.ID})
				}
			} else {
				if _, err := tx.Exec(ctx, `UPDATE raindrops SET trashed_from_collection_id=collection_id,
					collection_id=-99, removed=TRUE, updated_at=now() WHERE id=$1`, item.ID); err != nil {
					return err
				}
			}
			if item.CollectionID > 0 {
				if _, err := tx.Exec(ctx, `UPDATE collections SET count=(SELECT count(*) FROM raindrops
					WHERE collection_id=$1 AND deleted_at IS NULL), updated_at=now(),
					version=version+1, last_action=nextval('last_action_seq') WHERE id=$1`, item.CollectionID); err != nil {
					return err
				}
			}
			owners[item.User.ID] = true
		}
		if _, err := tx.Exec(ctx, `UPDATE users SET last_action=nextval('last_action_seq'), updated_at=now() WHERE id=$1`, userID); err != nil {
			return err
		}
		for owner := range owners {
			if err := s.recountTagsTx(ctx, tx, owner); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return 0, nil, err
	}
	for owner := range owners {
		_ = s.RefreshStats(ctx, owner)
	}
	return len(items), purged, nil
}

func (s *Store) loadRaindropTags(ctx context.Context, r *domain.Raindrop) error {
	rows, err := s.DB.Query(ctx, `SELECT t.display_name FROM raindrop_tags rt
		JOIN tags t ON t.id=rt.tag_id WHERE rt.raindrop_id=$1 ORDER BY lower(t.display_name)`, r.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	r.Tags = []string{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return err
		}
		r.Tags = append(r.Tags, name)
	}
	return rows.Err()
}

// loadRaindropHighlights returns only the viewer's own highlights. Highlights are
// per-user annotations (see ListHighlights), so a collaborator must not see the
// notes someone else wrote on a shared bookmark.
func (s *Store) loadRaindropHighlights(ctx context.Context, userID int64, r *domain.Raindrop) error {
	rows, err := s.DB.Query(ctx, `SELECT id, text, note, color, position, created_at, updated_at
		FROM highlights WHERE raindrop_id=$1 AND user_id=$2 ORDER BY created_at`, r.ID, userID)
	if err != nil {
		return err
	}
	defer rows.Close()
	r.Highlights = []domain.Highlight{}
	for rows.Next() {
		var h domain.Highlight
		var pos []byte
		if err := rows.Scan(&h.ID, &h.Text, &h.Note, &h.Color, &pos, &h.Created, &h.LastUpdate); err != nil {
			return err
		}
		if len(pos) > 0 {
			h.Position = pos
		}
		r.Highlights = append(r.Highlights, h)
	}
	return rows.Err()
}

func (s *Store) setTagsTx(ctx context.Context, tx pgx.Tx, ownerID, raindropID int64, tags []string) error {
	oldRows, err := tx.Query(ctx, `SELECT tag_id FROM raindrop_tags WHERE raindrop_id=$1`, raindropID)
	if err != nil {
		return err
	}
	var affected []int64
	for oldRows.Next() {
		var id int64
		if err := oldRows.Scan(&id); err != nil {
			oldRows.Close()
			return err
		}
		affected = append(affected, id)
	}
	oldRows.Close()
	if err := oldRows.Err(); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM raindrop_tags WHERE raindrop_id=$1`, raindropID); err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, raw := range tags {
		name := strings.TrimSpace(raw)
		if name == "" || len([]rune(name)) > 100 || seen[strings.ToLower(name)] {
			continue
		}
		seen[strings.ToLower(name)] = true
		var tagID int64
		if err := tx.QueryRow(ctx, `INSERT INTO tags (owner_id, name, display_name, count, last_used_at)
			VALUES ($1,$2,$3,0,now())
			ON CONFLICT (owner_id, name) DO UPDATE SET last_used_at=now()
			RETURNING id`, ownerID, name, name).Scan(&tagID); err != nil {
			return err
		}
		affected = append(affected, tagID)
		if _, err := tx.Exec(ctx, `INSERT INTO raindrop_tags (raindrop_id, tag_id) VALUES ($1,$2)
			ON CONFLICT DO NOTHING`, raindropID, tagID); err != nil {
			return err
		}
	}
	if len(affected) == 0 {
		return nil
	}
	_, err = tx.Exec(ctx, `UPDATE tags SET count=(SELECT count(*) FROM raindrop_tags rt
		JOIN raindrops r ON r.id=rt.raindrop_id
		WHERE rt.tag_id=tags.id AND r.deleted_at IS NULL AND r.collection_id <> -99)
		WHERE id = ANY($1)`, affected)
	return err
}

func (s *Store) setHighlightsTx(ctx context.Context, tx pgx.Tx, userID, raindropID int64, inputs []domain.HighlightInput) error {
	for _, in := range inputs {
		if in.ID == "" {
			if in.Text == nil || strings.TrimSpace(*in.Text) == "" {
				continue
			}
			id := platform.RandomHex(12)
			_, err := tx.Exec(ctx, `INSERT INTO highlights (id, raindrop_id, user_id, text, note, color, position)
				VALUES ($1,$2,$3,$4,$5,$6,$7::jsonb)`, id, raindropID, userID, *in.Text,
				ptrString(in.Note), colorOr(in.Color), jsonOrNull(in.Position))
			if err != nil {
				return err
			}
			continue
		}
		if in.Text != nil && strings.TrimSpace(*in.Text) == "" {
			// Scope by author: an id alone would let a collaborator delete somebody
			// else's highlight on the same bookmark.
			if _, err := tx.Exec(ctx, `DELETE FROM highlights WHERE id=$1 AND raindrop_id=$2 AND user_id=$3`,
				in.ID, raindropID, userID); err != nil {
				return err
			}
			continue
		}
		_, err := tx.Exec(ctx, `UPDATE highlights SET text=coalesce($4,text), note=coalesce($5,note),
			color=coalesce($6,color), position=coalesce($7::jsonb,position), updated_at=now()
			WHERE id=$1 AND raindrop_id=$2 AND user_id=$3`, in.ID, raindropID, userID, in.Text, in.Note, in.Color, jsonOrNull(in.Position))
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) resolveWriteOwner(ctx context.Context, userID, collectionID int64) (int64, error) {
	if collectionID == -1 {
		return userID, nil
	}
	if collectionID <= 0 {
		return 0, domain.Validation("collectionId", "invalid collection")
	}
	c, err := s.GetCollection(ctx, userID, collectionID)
	if err != nil {
		return 0, err
	}
	if c.Access.Level < 3 {
		return 0, domain.Forbidden("no write access to collection")
	}
	return c.User.ID, nil
}

func (s *Store) canReadRaindrop(ctx context.Context, userID int64, r *domain.Raindrop) bool {
	if r.User.ID == userID {
		return true
	}
	if r.CollectionID <= 0 {
		return false
	}
	c, err := s.GetCollection(ctx, userID, r.CollectionID)
	return err == nil && c.Access.Level >= 1
}

func (s *Store) canWriteRaindrop(ctx context.Context, userID int64, r *domain.Raindrop) bool {
	if r.User.ID == userID {
		return true
	}
	if r.CollectionID <= 0 {
		return false
	}
	c, err := s.GetCollection(ctx, userID, r.CollectionID)
	return err == nil && c.Access.Level >= 3
}

func (s *Store) descendantIDs(ctx context.Context, id int64) []int64 {
	rows, err := s.DB.Query(ctx, `WITH RECURSIVE tree AS (
		SELECT id FROM collections WHERE id=$1
		UNION ALL SELECT c.id FROM collections c JOIN tree t ON c.parent_id=t.id
	) SELECT id FROM tree`, id)
	if err != nil {
		return []int64{id}
	}
	defer rows.Close()
	out := []int64{}
	for rows.Next() {
		var cid int64
		_ = rows.Scan(&cid)
		out = append(out, cid)
	}
	if len(out) == 0 {
		return []int64{id}
	}
	return out
}

func scanRaindrop(row pgx.Row) (*domain.Raindrop, error) {
	var r domain.Raindrop
	var trashed *int64
	var cover *string
	var media, fileJSON []byte
	var duplicate *int64
	var cacheStatus *string
	var cacheSize *int64
	var cacheCreated *time.Time
	var reminder *time.Time
	var created, updated, deleted *time.Time
	var creatorName string
	err := row.Scan(&r.ID, &r.User.ID, &r.CreatorID, &r.CollectionID, &trashed,
		&r.Title, &r.Excerpt, &r.Note, &r.Link, &r.Canonical, &r.DuplicateKey, &r.Domain,
		&r.Type, &cover, &media, &r.Important, &r.Broken, &r.Removed, &duplicate,
		&cacheStatus, &cacheSize, &cacheCreated, &fileJSON, &r.Order, &reminder,
		&created, &updated, &creatorName, &deleted)
	if err != nil {
		return nil, err
	}
	if trashed != nil {
		r.TrashedFrom = *trashed
	}
	_ = deleted
	if cover != nil {
		r.Cover = *cover
	}
	if len(media) > 0 {
		_ = json.Unmarshal(media, &r.Media)
	}
	if r.Media == nil {
		r.Media = []domain.Media{}
	}
	if duplicate != nil {
		r.Duplicate = duplicate
	}
	if cacheStatus != nil {
		r.Cache = &domain.Cache{Status: *cacheStatus, Size: ptrInt64(cacheSize)}
		if cacheCreated != nil {
			t := domain.NewTime(*cacheCreated)
			r.Cache.Created = &t
		}
	}
	if len(fileJSON) > 0 {
		var f domain.File
		if json.Unmarshal(fileJSON, &f) == nil && f.Name != "" {
			r.File = &f
		}
	}
	if reminder != nil {
		t := domain.NewTime(*reminder)
		r.Reminder = &domain.Reminder{Date: &t}
	}
	r.Created = domain.NewTime(*created)
	r.LastUpdate = domain.NewTime(*updated)
	r.Collection = domain.Ref{ID: r.CollectionID}
	if creatorName != "" && r.CreatorID != 0 && r.CreatorID != r.User.ID {
		r.CreatorRef = &domain.CreatorRef{ID: r.CreatorID, FullName: creatorName}
	}
	if r.Highlights == nil {
		r.Highlights = []domain.Highlight{}
	}
	return &r, nil
}

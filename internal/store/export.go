package store

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/boond-dev/server/internal/domain"
	"github.com/jackc/pgx/v5"
)

func (s *Store) ExportRaindrops(ctx context.Context, userID, collectionID int64, search, sort string, ids []int64) ([]*domain.Raindrop, error) {
	wanted := map[int64]bool{}
	for _, id := range ids {
		wanted[id] = true
	}
	var out []*domain.Raindrop
	for page := 0; ; page++ {
		items, total, err := s.ListRaindrops(ctx, userID, collectionID, search, sort, page, 50, true)
		if err != nil {
			return nil, err
		}
		for _, item := range items {
			if len(wanted) == 0 || wanted[item.ID] {
				out = append(out, item)
			}
		}
		if len(items) == 0 || (page+1)*50 >= total {
			break
		}
	}
	return out, nil
}

// ExportCollections returns the user's collections with IDs and parent links.
// Unlike CollectionPaths this preserves titles containing "/" and enables a
// nested HTML/JSON backup tree.
func (s *Store) ExportCollections(ctx context.Context, userID int64) ([]*domain.Collection, error) {
	return exportCollections(ctx, s.DB, userID)
}

type exportReader interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

// BackupSnapshot reads related rows in a single snapshot, bypassing any older request cache.
func (s *Store) BackupSnapshot(ctx context.Context, userID int64) ([]*domain.Raindrop, []*domain.Collection, error) {
	tx, err := s.DB.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, nil, err
	}
	defer tx.Rollback(context.Background())
	cols, err := exportCollections(ctx, tx, userID)
	if err != nil {
		return nil, nil, err
	}
	rows, err := tx.Query(ctx, `SELECT `+raindropColumns+` FROM raindrops r JOIN users cu ON cu.id=r.creator_id
 WHERE r.deleted_at IS NULL AND ((r.owner_id=$1 AND r.collection_id IN (-1,-99))
 OR r.collection_id IN (`+accessibleIDsSQL+`))
 ORDER BY r.collection_id, r.order_index, r.id LIMIT 100001`, userID)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var items []*domain.Raindrop
	for rows.Next() {
		item, err := scanRaindrop(rows)
		if err != nil {
			return nil, nil, err
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	if len(items) > 100000 || len(cols) > 100000 {
		return nil, nil, domain.Validation("backup", "restore supports at most 100000 bookmarks and folders each")
	}
	if err := loadBatchTagsAndHighlights(ctx, tx, userID, items); err != nil {
		return nil, nil, err
	}
	return items, cols, tx.Commit(ctx)
}

func exportCollections(ctx context.Context, db exportReader, userID int64) ([]*domain.Collection, error) {
	rows, err := db.Query(ctx, `SELECT id, parent_id, title, description, slug, public,
		expanded, view, sort, color, cover, created_at, updated_at
		FROM collections WHERE owner_id=$1 ORDER BY sort, id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*domain.Collection{}
	for rows.Next() {
		var c domain.Collection
		var parent *int64
		var cover []byte
		var created, updated time.Time
		if err := rows.Scan(&c.ID, &parent, &c.Title, &c.Description, &c.Slug, &c.Public,
			&c.Expanded, &c.View, &c.Sort, &c.Color, &cover, &created, &updated); err != nil {
			return nil, err
		}
		c.ParentID = parent
		c.Created = domain.NewTime(created)
		c.LastUpdate = domain.NewTime(updated)
		if len(cover) > 0 {
			_ = json.Unmarshal(cover, &c.Cover)
		}
		if c.Cover == nil {
			c.Cover = []string{}
		}
		out = append(out, &c)
	}
	return out, rows.Err()
}

// CollectionPaths returns "Parent/Child" paths for collections owned by the
// user. Unknown collections fall back to their numeric id.
func (s *Store) CollectionPaths(ctx context.Context, userID int64) (map[int64]string, error) {
	rows, err := s.DB.Query(ctx, `SELECT id, coalesce(parent_id,0), title FROM collections WHERE owner_id=$1`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type node struct {
		parent int64
		title  string
	}
	nodes := map[int64]node{}
	for rows.Next() {
		var id int64
		var n node
		if err := rows.Scan(&id, &n.parent, &n.title); err != nil {
			return nil, err
		}
		nodes[id] = n
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	paths := map[int64]string{}
	var build func(int64, int) string
	build = func(id int64, depth int) string {
		if depth > 64 {
			return ""
		}
		n, ok := nodes[id]
		if !ok {
			return ""
		}
		prefix := ""
		if n.parent != 0 {
			prefix = build(n.parent, depth+1)
		}
		if prefix == "" {
			return n.title
		}
		return prefix + "/" + n.title
	}
	for id := range nodes {
		paths[id] = build(id, 0)
	}
	return paths, nil
}

func JoinTags(tags []string) string {
	return strings.Join(tags, ",")
}

package store

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/boond-dev/server/internal/domain"
	"github.com/boond-dev/server/internal/platform"
	"github.com/jackc/pgx/v5"
)

type ImportFolder struct {
	Title    string
	SourceID int64
	Parent   int // index in the pre-order plan, -1 for roots
	System   bool
	Items    []ImportItem
}

type ImportItem struct {
	Input       domain.RaindropInput
	Trashed     bool
	TrashedFrom int64
}

// CommitImport validates the complete plan before mutating anything. The receipt
// and library share one transaction, including the replacement mode's removals.
func (s *Store) CommitImport(ctx context.Context, uid int64, key, fingerprint, mode string, folders []ImportFolder) error {
	prepared := make([][]*preparedRaindrop, len(folders))
	for i, f := range folders {
		if f.Parent < -1 || f.Parent >= i || strings.TrimSpace(f.Title) == "" || len([]rune(f.Title)) > 1000 {
			return domain.Validation("file", "invalid import folder")
		}
		for _, item := range f.Items {
			in := item.Input
			in.CollectionID = nil // resolve exclusively from the validated folder path
			p, err := s.prepareRaindrop(ctx, uid, in)
			if err != nil {
				return err
			}
			prepared[i] = append(prepared[i], p)
		}
	}
	err := s.InTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT id FROM users WHERE id=$1 FOR UPDATE`, uid); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `INSERT INTO import_commits(user_id,import_id,fingerprint) VALUES($1,$2,$3) ON CONFLICT DO NOTHING`, uid, key, fingerprint)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			var prev string
			if err := tx.QueryRow(ctx, `SELECT fingerprint FROM import_commits WHERE user_id=$1 AND import_id=$2`, uid, key).Scan(&prev); err != nil {
				return err
			}
			if prev != fingerprint {
				return domain.Validation("importId", "import id reused for different input")
			}
			return nil
		}
		if mode == "from_scratch" {
			if _, err := tx.Exec(ctx, `UPDATE raindrops SET trashed_from_collection_id=collection_id, collection_id=-99,removed=true,updated_at=clock_timestamp()
    WHERE owner_id=$1 AND collection_id<>-99 AND deleted_at IS NULL`, uid); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `DELETE FROM collections WHERE owner_id=$1`, uid); err != nil {
				return err
			}
		}
		ids := make([]int64, len(folders))
		origins := map[int64]int64{}
		for i, f := range folders {
			if f.System {
				ids[i] = -1
				continue
			}
			var parent any
			if f.Parent >= 0 {
				parent = ids[f.Parent]
			}
			id, err := importDestination(ctx, tx, uid, parent, strings.TrimSpace(f.Title), mode == "new")
			if err != nil {
				return err
			}
			ids[i] = id
			if f.SourceID > 0 {
				origins[f.SourceID] = id
			}
		}
		for i, f := range folders {
			for j, item := range f.Items {
				p := prepared[i][j]
				p.collectionID = ids[i]
				if mode == "new" && !item.Trashed {
					var exists bool
					if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM raindrops WHERE owner_id=$1 AND duplicate_key=$2 AND collection_id<>-99 AND deleted_at IS NULL)`, uid, p.norm.DuplicateKey).Scan(&exists); err != nil {
						return err
					}
					if exists {
						continue
					}
				}
				id, err := s.insertRaindropTx(ctx, tx, uid, p, true)
				if err != nil {
					return err
				}
				if item.Trashed {
					from := origins[item.TrashedFrom]
					if from == 0 {
						from = -1
					}
					if _, err := tx.Exec(ctx, `UPDATE raindrops SET collection_id=-99,removed=true,trashed_from_collection_id=$2,duplicate_of=NULL WHERE id=$1`, id, from); err != nil {
						return err
					}
				}
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE collections SET count=(SELECT count(*) FROM raindrops WHERE collection_id=collections.id AND deleted_at IS NULL),
   updated_at=now(),last_action=nextval('last_action_seq'),version=version+1 WHERE owner_id=$1 AND id=ANY($2)`, uid, ids); err != nil {
			return err
		}
		if err := s.recountTagsTx(ctx, tx, uid); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE users SET last_action=nextval('last_action_seq'), updated_at=now() WHERE id=$1`, uid)
		return err
	})
	if err != nil {
		return err
	}
	invalidateAccessCache(ctx, uid)
	return s.RefreshStats(ctx, uid)
}

// A parent is either newly private or passed the same checks on the previous
// level. Never choose a public/shared folder, even for an exact title match.
func importDestination(ctx context.Context, tx pgx.Tx, uid int64, parent any, title string, reuse bool) (int64, error) {
	var id int64
	if reuse {
		err := tx.QueryRow(ctx, `SELECT c.id FROM collections c WHERE owner_id=$1 AND parent_id IS NOT DISTINCT FROM $2 AND title=$3 AND NOT public
   AND NOT EXISTS(SELECT 1 FROM collection_shares WHERE collection_id=c.id)
   AND NOT EXISTS(SELECT 1 FROM collection_invites WHERE collection_id=c.id AND revoked_at IS NULL AND (expires_at IS NULL OR expires_at>now()))
   ORDER BY id LIMIT 1 FOR UPDATE`, uid, parent, title).Scan(&id)
		if err == nil {
			return id, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return 0, err
		}
	}
	base := platform.Slugify(title)
	slug := base
	for suffix := 2; ; suffix++ {
		err := tx.QueryRow(ctx, `INSERT INTO collections(owner_id,parent_id,title,slug,sort)
    SELECT $1,$2,$3,$4,coalesce(max(sort),0)+1 FROM collections WHERE owner_id=$1 AND parent_id IS NOT DISTINCT FROM $2
    ON CONFLICT(owner_id,slug) DO NOTHING RETURNING id`, uid, parent, title, slug).Scan(&id)
		if err == nil {
			break
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return 0, err
		}
		slug = fmt.Sprintf("%s-%d", base, suffix)
	}
	if parent == nil {
		if _, err := tx.Exec(ctx, `INSERT INTO user_groups(user_id,public_id) SELECT $1,'g1' WHERE NOT EXISTS(SELECT 1 FROM user_groups WHERE user_id=$1) ON CONFLICT DO NOTHING`, uid); err != nil {
			return 0, err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO group_collections(group_id,collection_id,position)
    SELECT g.id,$2,coalesce((SELECT max(position) FROM group_collections WHERE group_id=g.id),-1)+1
    FROM user_groups g WHERE user_id=$1 ORDER BY sort,public_id LIMIT 1`, uid, id); err != nil {
			return 0, err
		}
	}
	return id, nil
}

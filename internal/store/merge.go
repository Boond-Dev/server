package store

import (
	"context"

	"github.com/boond-dev/server/internal/domain"
	"github.com/jackc/pgx/v5"
)

func (s *Store) MergeCollections(ctx context.Context, userID, to int64, ids []int64) (int, error) {
	if to <= 0 {
		return 0, domain.Validation("to", "destination is required")
	}
	dest, err := s.GetCollection(ctx, userID, to)
	if err != nil {
		return 0, err
	}
	if dest.Access.Level != 4 || dest.User.ID != userID {
		return 0, domain.Forbidden("merge destination must belong to the source owner")
	}
	// Resolve the whole source subtree before opening the transaction: GetCollection
	// takes its own pooled connection, so calling it from inside InTx can exhaust
	// MaxConns when several merges run at once.
	sources := make([][]int64, 0, len(ids))
	for _, source := range ids {
		if source == to || source <= 0 {
			continue
		}
		c, err := s.GetCollection(ctx, userID, source)
		if err != nil {
			return 0, err
		}
		if c.Access.Level != 4 {
			return 0, domain.Forbidden("only the owner can merge a collection")
		}
		subtree := s.descendantIDs(ctx, source)
		// Merging a collection into one of its own descendants would move the
		// bookmarks into a collection that is then deleted (and raindrops have no
		// FK), silently orphaning them while reporting success.
		for _, id := range subtree {
			if id == to {
				return 0, domain.Validation("to", "destination collection is inside a collection being merged")
			}
		}
		sources = append(sources, subtree)
	}
	moved := 0
	err = s.InTx(ctx, func(tx pgx.Tx) error {
		var maxOrder float64
		_ = tx.QueryRow(ctx, `SELECT coalesce(max(order_index),0) FROM raindrops
			WHERE collection_id=$1 AND deleted_at IS NULL`, to).Scan(&maxOrder)
		for _, sourceIDs := range sources {
			if len(sourceIDs) == 0 {
				continue
			}
			tag, err := tx.Exec(ctx, `UPDATE raindrops SET collection_id=$2,
				order_index=order_index+$3, updated_at=now()
				WHERE collection_id = ANY($1) AND deleted_at IS NULL`, sourceIDs, to, maxOrder+1)
			if err != nil {
				return err
			}
			moved += int(tag.RowsAffected())
			if _, err := tx.Exec(ctx, `DELETE FROM collections WHERE id = ANY($1)`, sourceIDs); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE collections SET count=(SELECT count(*) FROM raindrops
			WHERE collection_id=$1 AND deleted_at IS NULL), updated_at=now(),
			version=version+1, last_action=nextval('last_action_seq') WHERE id=$1`, to); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE users SET last_action=nextval('last_action_seq'), updated_at=now() WHERE id=$1`, userID)
		return err
	})
	if err != nil {
		return 0, err
	}
	invalidateAccessCache(ctx, userID)
	return moved, s.RefreshStats(ctx, userID)
}

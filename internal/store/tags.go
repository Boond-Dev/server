package store

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/boond-dev/server/internal/domain"
	"github.com/jackc/pgx/v5"
)

func (s *Store) ListTags(ctx context.Context, userID, collectionID int64, nested bool) ([]domain.TagCount, error) {
	ids, err := s.tagScopeIDs(ctx, userID, collectionID, nested)
	if err != nil {
		return nil, err
	}
	// Unsorted (-1) is a shared sentinel id, so it must be matched by owner, not
	// by collection id: keeping -1 inside ids made this list every other user's
	// Unsorted tags.
	rows, err := s.DB.Query(ctx, `SELECT min(t.name::text), count(DISTINCT r.id)
		FROM tags t JOIN raindrop_tags rt ON rt.tag_id=t.id
		JOIN raindrops r ON r.id=rt.raindrop_id
		WHERE r.deleted_at IS NULL AND r.collection_id <> -99
		  AND (r.collection_id = ANY($2::bigint[]) OR (r.collection_id = -1 AND r.owner_id = $1))
		GROUP BY lower(t.name) ORDER BY count(DISTINCT r.id) DESC, lower(min(t.name::text))`, userID, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.TagCount{}
	for rows.Next() {
		var t domain.TagCount
		if err := rows.Scan(&t.ID, &t.Count); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) tagScopeIDs(ctx context.Context, userID, collectionID int64, nested bool) ([]int64, error) {
	switch collectionID {
	case 0:
		// Deliberately without the -1 sentinel: callers add the owner-scoped
		// "collection_id = -1 AND owner_id = $user" clause so Unsorted rows of
		// other users can never be matched.
		return s.AccessibleCollectionIDs(ctx, userID)
	case -1:
		return []int64{-1}, nil
	case -99:
		return []int64{-99}, nil
	default:
		ids, err := s.AccessibleCollectionIDs(ctx, userID)
		if err != nil {
			return nil, err
		}
		if !containsID(ids, collectionID) {
			return nil, domain.NotFound("collection not found")
		}
		if nested {
			return s.descendantIDs(ctx, collectionID), nil
		}
		return []int64{collectionID}, nil
	}
}

func (s *Store) tagScopeSQL(ctx context.Context, userID, collectionID int64, nested bool, argStart int) (string, []any, error) {
	ids, err := s.tagScopeIDs(ctx, userID, collectionID, nested)
	if err != nil {
		return "", nil, err
	}
	// Unsorted is matched by owner, never by the -1 id, which every user shares.
	switch collectionID {
	case 0:
		return fmt.Sprintf("(r.collection_id = ANY($%d::bigint[]) OR (r.collection_id = -1 AND r.owner_id = $%d))",
			argStart, argStart+1), []any{ids, userID}, nil
	case -1:
		return fmt.Sprintf("r.collection_id = -1 AND r.owner_id = $%d", argStart), []any{userID}, nil
	case -99:
		return fmt.Sprintf("r.collection_id = -99 AND r.owner_id = $%d", argStart), []any{userID}, nil
	}
	return fmt.Sprintf("r.collection_id = ANY($%d::bigint[])", argStart), []any{ids}, nil
}

func (s *Store) RenameTags(ctx context.Context, userID, collectionID int64, names []string, replace string) error {
	replace = strings.TrimSpace(replace)
	if replace == "" {
		return domain.Validation("replace", "replace is required")
	}
	if len([]rune(replace)) > 100 {
		return domain.Validation("replace", "tag too long")
	}
	if len(names) == 0 {
		return domain.Validation("tags", "tags are required")
	}
	insertScopeSQL, scopeArgs, err := s.tagScopeSQL(ctx, userID, collectionID, true, 3)
	if err != nil {
		return err
	}
	deleteScopeSQL, _, err := s.tagScopeSQL(ctx, userID, collectionID, true, 2)
	if err != nil {
		return err
	}
	return s.InTx(ctx, func(tx pgx.Tx) error {
		var targetID int64
		if err := tx.QueryRow(ctx, `INSERT INTO tags (owner_id, name, display_name, count, last_used_at)
			VALUES ($1,$2,$3,0,now())
			ON CONFLICT (owner_id, name) DO UPDATE SET last_used_at=now()
			RETURNING id`, userID, replace, replace).Scan(&targetID); err != nil {
			return err
		}
		for _, name := range names {
			name = strings.TrimSpace(name)
			if name == "" || strings.EqualFold(name, replace) {
				continue
			}
			var sourceID int64
			err := tx.QueryRow(ctx, `SELECT id FROM tags WHERE owner_id=$1 AND name=$2`, userID, name).Scan(&sourceID)
			if errors.Is(err, pgx.ErrNoRows) {
				continue
			}
			if err != nil {
				return err
			}
			insertArgs := append([]any{sourceID, targetID}, scopeArgs...)
			if _, err := tx.Exec(ctx, `INSERT INTO raindrop_tags (raindrop_id, tag_id)
				SELECT rt.raindrop_id, $2 FROM raindrop_tags rt
				JOIN raindrops r ON r.id=rt.raindrop_id
				WHERE rt.tag_id=$1 AND r.deleted_at IS NULL AND `+insertScopeSQL+`
				ON CONFLICT DO NOTHING`, insertArgs...); err != nil {
				return err
			}
			deleteArgs := append([]any{sourceID}, scopeArgs...)
			if _, err := tx.Exec(ctx, `DELETE FROM raindrop_tags rt USING raindrops r
				WHERE rt.raindrop_id=r.id AND rt.tag_id=$1 AND r.deleted_at IS NULL AND `+deleteScopeSQL,
				deleteArgs...); err != nil {
				return err
			}
			var left int
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM raindrop_tags WHERE tag_id=$1`, sourceID).Scan(&left); err != nil {
				return err
			}
			if left == 0 {
				if _, err := tx.Exec(ctx, `DELETE FROM tags WHERE id=$1`, sourceID); err != nil {
					return err
				}
			}
		}
		return s.recountTagsTx(ctx, tx, userID)
	})
}

func (s *Store) DeleteTags(ctx context.Context, userID, collectionID int64, names []string) error {
	if len(names) == 0 {
		return domain.Validation("tags", "tags are required")
	}
	scopeSQL, scopeArgs, err := s.tagScopeSQL(ctx, userID, collectionID, true, 2)
	if err != nil {
		return err
	}
	return s.InTx(ctx, func(tx pgx.Tx) error {
		for _, name := range names {
			name = strings.TrimSpace(name)
			if name == "" {
				continue
			}
			var id int64
			err := tx.QueryRow(ctx, `SELECT id FROM tags WHERE owner_id=$1 AND name=$2`, userID, name).Scan(&id)
			if errors.Is(err, pgx.ErrNoRows) {
				continue
			}
			if err != nil {
				return err
			}
			args := append([]any{id}, scopeArgs...)
			if _, err := tx.Exec(ctx, `DELETE FROM raindrop_tags rt USING raindrops r
				WHERE rt.raindrop_id=r.id AND rt.tag_id=$1 AND r.deleted_at IS NULL AND `+scopeSQL,
				args...); err != nil {
				return err
			}
			var left int
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM raindrop_tags WHERE tag_id=$1`, id).Scan(&left); err != nil {
				return err
			}
			if left == 0 {
				if _, err := tx.Exec(ctx, `DELETE FROM tags WHERE id=$1`, id); err != nil {
					return err
				}
			}
		}
		return s.recountTagsTx(ctx, tx, userID)
	})
}

func (s *Store) RecentTags(ctx context.Context, userID int64, limit int) ([]domain.TagCount, error) {
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	rows, err := s.DB.Query(ctx, `SELECT name::text, count FROM tags
		WHERE owner_id=$1 ORDER BY last_used_at DESC, lower(name) LIMIT $2`, userID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.TagCount{}
	for rows.Next() {
		var t domain.TagCount
		if err := rows.Scan(&t.ID, &t.Count); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) recountTagsTx(ctx context.Context, tx pgx.Tx, ownerID int64) error {
	_, err := tx.Exec(ctx, `UPDATE tags SET count=(SELECT count(*) FROM raindrop_tags rt
		JOIN raindrops r ON r.id=rt.raindrop_id
		WHERE rt.tag_id=tags.id AND r.deleted_at IS NULL AND r.collection_id <> -99)
		WHERE owner_id=$1`, ownerID)
	return err
}

func (s *Store) Filters(ctx context.Context, userID, collectionID int64, search string, nested bool) (domain.Filters, error) {
	f := domain.Filters{Result: true, Tags: []domain.TagCount{}, Types: []domain.TagCount{}, Created: []domain.TagCount{}, Lang: []domain.TagCount{}}
	ids, err := s.AccessibleCollectionIDs(ctx, userID)
	if err != nil {
		return f, err
	}
	where := "r.deleted_at IS NULL"
	args := []any{}
	add := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}
	switch collectionID {
	case 0:
		userArg := add(userID)
		if len(ids) == 0 {
			where += " AND r.collection_id = -1 AND r.owner_id = " + userArg
		} else {
			where += " AND (r.collection_id = ANY(" + add(ids) + ") OR (r.collection_id = -1 AND r.owner_id = " + userArg + "))"
		}
	case -1:
		where += " AND r.collection_id = -1 AND r.owner_id = " + add(userID)
	case -99:
		where += " AND r.collection_id = -99 AND r.owner_id = " + add(userID)
	default:
		if !containsID(ids, collectionID) {
			return f, domain.NotFound("collection not found")
		}
		scope := []int64{collectionID}
		if nested {
			scope = s.descendantIDs(ctx, collectionID)
		}
		where += " AND r.collection_id = ANY(" + add(scope) + ")"
	}
	if search != "" {
		clause, sargs, err := buildSearch(search)
		if err != nil {
			return f, err
		}
		where += " AND " + clause
		args = append(args, sargs...)
	}
	where, args = numberPlaceholders(where, args)
	var important, notag, broken, duplicate, note, highlights, reminder int
	err = s.DB.QueryRow(ctx, `SELECT
		count(*) FILTER (WHERE r.important),
		count(*) FILTER (WHERE NOT EXISTS (SELECT 1 FROM raindrop_tags rt WHERE rt.raindrop_id=r.id)),
		count(*) FILTER (WHERE r.broken),
		count(*) FILTER (WHERE r.duplicate_of IS NOT NULL),
		count(*) FILTER (WHERE r.note <> ''),
		count(*) FILTER (WHERE EXISTS (SELECT 1 FROM highlights h WHERE h.raindrop_id=r.id)),
		count(*) FILTER (WHERE r.reminder_at IS NOT NULL)
		FROM raindrops r WHERE `+where, args...).Scan(&important, &notag, &broken, &duplicate, &note, &highlights, &reminder)
	if err != nil {
		return f, err
	}
	f.Important = domain.Count{Count: important}
	f.Notag = domain.Count{Count: notag}
	f.Broken = domain.Count{Count: broken}
	f.Duplicate = domain.Count{Count: duplicate}
	f.Duplicates = domain.Count{Count: duplicate}
	f.Note = domain.Count{Count: note}
	f.Highlights = domain.Count{Count: highlights}
	f.Reminder = domain.Count{Count: reminder}
	tags, err := s.ListTags(ctx, userID, collectionID, nested)
	if err != nil {
		return f, err
	}
	f.Tags = tags
	typeRows, err := s.DB.Query(ctx, `SELECT r.type, count(*) FROM raindrops r WHERE `+where+`
		GROUP BY r.type ORDER BY count(*) DESC, r.type`, args...)
	if err != nil {
		return f, err
	}
	defer typeRows.Close()
	for typeRows.Next() {
		var t domain.TagCount
		if err := typeRows.Scan(&t.ID, &t.Count); err != nil {
			return f, err
		}
		f.Types = append(f.Types, t)
	}
	createdRows, err := s.DB.Query(ctx, `SELECT to_char(r.created_at, 'YYYY-MM'), count(*)
		FROM raindrops r WHERE `+where+` GROUP BY 1 ORDER BY 1 DESC LIMIT 24`, args...)
	if err != nil {
		return f, err
	}
	defer createdRows.Close()
	for createdRows.Next() {
		var t domain.TagCount
		if err := createdRows.Scan(&t.ID, &t.Count); err != nil {
			return f, err
		}
		f.Created = append(f.Created, t)
	}
	return f, nil
}

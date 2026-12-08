package store

import (
	"context"
	"fmt"

	"github.com/boond-dev/server/internal/domain"
)

func (s *Store) ListHighlights(ctx context.Context, userID, collectionID int64, page, perpage int, nested bool) ([]domain.Highlight, int, error) {
	if page < 0 {
		page = 0
	}
	if perpage <= 0 {
		perpage = 25
	}
	if perpage > 50 {
		perpage = 50
	}
	ids, err := s.AccessibleCollectionIDs(ctx, userID)
	if err != nil {
		return nil, 0, err
	}
	where := "h.user_id=$1 AND r.deleted_at IS NULL AND r.collection_id <> -99"
	args := []any{userID}
	add := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}
	switch collectionID {
	case 0:
		if len(ids) == 0 {
			where += " AND r.collection_id = -1 AND r.owner_id = " + add(userID)
		} else {
			where += " AND (r.collection_id = ANY(" + add(ids) + ") OR (r.collection_id = -1 AND r.owner_id = " + add(userID) + "))"
		}
	case -1:
		where += " AND r.collection_id = -1 AND r.owner_id = " + add(userID)
	case -99:
		where += " AND r.collection_id = -99 AND r.owner_id = " + add(userID)
	default:
		if !containsID(ids, collectionID) {
			return nil, 0, domain.NotFound("collection not found")
		}
		scope := []int64{collectionID}
		if nested {
			scope = s.descendantIDs(ctx, collectionID)
		}
		where += " AND r.collection_id = ANY(" + add(scope) + ")"
	}
	var total int
	if err := s.DB.QueryRow(ctx, `SELECT count(*) FROM highlights h
		JOIN raindrops r ON r.id=h.raindrop_id WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	limit := addArg(&args, perpage)
	offset := addArg(&args, pageOffset(page, perpage))
	rows, err := s.DB.Query(ctx, `SELECT h.id, h.text, h.note, h.color, h.position,
		h.created_at, h.updated_at, r.id, r.title, r.link FROM highlights h
		JOIN raindrops r ON r.id=h.raindrop_id WHERE `+where+`
		ORDER BY h.created_at DESC, h.id DESC LIMIT `+limit+` OFFSET `+offset, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []domain.Highlight{}
	for rows.Next() {
		var h domain.Highlight
		var pos []byte
		if err := rows.Scan(&h.ID, &h.Text, &h.Note, &h.Color, &pos, &h.Created,
			&h.LastUpdate, &h.RaindropRef, &h.Title, &h.Link); err != nil {
			return nil, 0, err
		}
		if len(pos) > 0 {
			h.Position = pos
		}
		out = append(out, h)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	for i := range out {
		tags, err := s.publicTags(ctx, out[i].RaindropRef)
		if err != nil {
			return nil, 0, err
		}
		out[i].Tags = tags
	}
	return out, total, nil
}

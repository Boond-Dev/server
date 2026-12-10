package store

import (
	"context"
	"encoding/json"

	"github.com/boond-dev/server/internal/domain"
)

// EnrichRaindropMetadata fills the fields that are still empty after a bookmark
// was created, using metadata parsed from its page. A value the user (or the
// client) already supplied is never overwritten, which is what makes background
// enrichment safe to run after the create response has already been returned.
//
// It reports whether the row actually changed so the caller can skip a
// last_action bump when there was nothing to add.
func (s *Store) EnrichRaindropMetadata(ctx context.Context, userID, id int64,
	title, excerpt, cover string, media []domain.Media, itemType string) (bool, error) {
	rawMedia := "[]"
	if len(media) > 0 {
		if encoded, err := json.Marshal(media); err == nil {
			rawMedia = string(encoded)
		}
	}

	tag, err := s.DB.Exec(ctx, `UPDATE raindrops SET
			title   = CASE WHEN coalesce(title, '') = '' THEN $3 ELSE title END,
			excerpt = CASE WHEN coalesce(excerpt, '') = '' THEN $4 ELSE excerpt END,
			cover   = CASE WHEN coalesce(cover, '') = '' AND $5 <> '' THEN $5 ELSE cover END,
			media   = CASE WHEN coalesce(jsonb_array_length(media), 0) = 0 AND $6 <> '[]'::jsonb
			               THEN $6::jsonb ELSE media END,
			type    = CASE WHEN coalesce(type, '') IN ('', 'link') AND $7 <> '' AND $7 <> 'link'
			               THEN $7 ELSE type END,
			updated_at = now()
		WHERE id=$1 AND owner_id=$2 AND deleted_at IS NULL
		  AND (
			(coalesce(title, '') = '' AND $3 <> '')
			OR (coalesce(excerpt, '') = '' AND $4 <> '')
			OR (coalesce(cover, '') = '' AND $5 <> '')
			OR (coalesce(jsonb_array_length(media), 0) = 0 AND $6 <> '[]'::jsonb)
			OR (coalesce(type, '') IN ('', 'link') AND $7 <> '' AND $7 <> 'link')
		  )`,
		id, userID, title, excerpt, cover, rawMedia, itemType)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

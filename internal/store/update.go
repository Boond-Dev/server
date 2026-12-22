package store

import (
	"context"
	"encoding/json"

	"github.com/boond-dev/server/internal/domain"
	"github.com/boond-dev/server/internal/platform"
	"github.com/jackc/pgx/v5"
)

type preparedUpdate struct {
	current       *domain.Raindrop
	input         domain.RaindropInput
	oldCollection int64
	trashedFrom   int64
	duplicate     bool
}

func (s *Store) applyRaindropUpdate(ctx context.Context, userID int64, current *domain.Raindrop, in domain.RaindropInput) (*preparedUpdate, error) {
	oldCollection := current.CollectionID
	if in.CollectionID != nil && *in.CollectionID != current.CollectionID {
		if *in.CollectionID == -99 {
			// Trash is a per-user pseudo collection, not a real destination, so
			// resolveWriteOwner (which rejects non-positive ids) must not be used
			// here: moving an item to Trash via collectionId:-99 was impossible.
			current.Removed = true
			current.CollectionID = -99
			current.Collection = domain.Ref{ID: -99}
		} else {
			owner, err := s.resolveWriteOwner(ctx, userID, *in.CollectionID)
			if err != nil {
				return nil, err
			}
			current.User = domain.Ref{ID: owner}
			current.CollectionID = *in.CollectionID
			current.Collection = domain.Ref{ID: *in.CollectionID}
		}
	}
	if in.Link != nil {
		norm, err := platform.NormalizeURL(*in.Link)
		if err != nil {
			return nil, domain.Validation("link", err.Error())
		}
		current.Link = norm.Link
		current.Domain = norm.Domain
		current.Duplicate = nil
	}
	if in.Title != nil {
		current.Title = *in.Title
	}
	if in.Excerpt != nil {
		current.Excerpt = *in.Excerpt
	}
	if in.Note != nil {
		current.Note = *in.Note
	}
	if in.Type != nil {
		if !validRaindropType(*in.Type) {
			return nil, domain.Validation("type", "invalid type")
		}
		current.Type = *in.Type
	}
	if in.Cover != nil {
		current.Cover = *in.Cover
	}
	if in.Media != nil {
		current.Media = *in.Media
	}
	if in.Important != nil {
		current.Important = *in.Important
	}
	if in.Order != nil {
		current.Order = *in.Order
	}
	if in.Reminder != nil {
		current.Reminder = in.Reminder
	}
	trashedFrom := current.TrashedFrom
	if in.Removed != nil && *in.Removed {
		if current.CollectionID > 0 {
			trashedFrom = current.CollectionID
		}
		current.Removed = true
		current.CollectionID = -99
		current.Collection = domain.Ref{ID: -99}
	}
	if in.Removed != nil && !*in.Removed && current.CollectionID == -99 {
		current.Removed = false
		if trashedFrom > 0 {
			var exists bool
			_ = s.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM collections WHERE id=$1)`, trashedFrom).Scan(&exists)
			if exists {
				current.CollectionID = trashedFrom
			} else {
				current.CollectionID = -1
			}
		} else {
			current.CollectionID = -1
		}
		trashedFrom = 0
		current.Collection = domain.Ref{ID: current.CollectionID}
	}
	if in.CollectionID != nil {
		if *in.CollectionID == -99 {
			if oldCollection > 0 {
				trashedFrom = oldCollection
			}
		} else if *in.CollectionID > 0 {
			trashedFrom = 0
		}
		current.Removed = current.CollectionID == -99
	}
	current.Removed = current.CollectionID == -99
	effectiveTags := current.Tags
	if in.Tags != nil {
		effectiveTags = *in.Tags
	}
	if err := validateRaindropValues(current.Title, current.Excerpt, current.Note, effectiveTags); err != nil {
		return nil, err
	}
	return &preparedUpdate{current: current, input: in, oldCollection: oldCollection, trashedFrom: trashedFrom, duplicate: in.Link != nil}, nil
}

func (s *Store) execRaindropUpdateTx(ctx context.Context, tx pgx.Tx, userID int64, p *preparedUpdate) error {
	current := p.current
	norm, _ := platform.NormalizeURL(current.Link)
	mediaJSON, _ := json.Marshal(current.Media)
	reminder := reminderTime(current.Reminder)
	duplicateClause := ""
	if p.duplicate {
		duplicateClause = ", duplicate_of=NULL"
	}
	reminderReset := ""
	if p.input.Reminder != nil {
		reminderReset = ", reminder_sent_at=NULL"
	}
	tag, err := tx.Exec(ctx, `UPDATE raindrops SET collection_id=$2, owner_id=$3, title=$4,
		excerpt=$5, note=$6, link=$7, canonical_url=$8, duplicate_key=$9, domain=$10,
		type=$11, cover=$12, media=$13::jsonb, important=$14, removed=$15,
		order_index=$16, reminder_at=$17, trashed_from_collection_id=$18`+reminderReset+`, updated_at=greatest(clock_timestamp(),updated_at+interval '1 microsecond')`+duplicateClause+`
		WHERE id=$1 AND deleted_at IS NULL AND updated_at=$19`,
		current.ID, current.CollectionID, current.User.ID, current.Title, current.Excerpt,
		current.Note, norm.Link, norm.Link, norm.DuplicateKey, norm.Domain, current.Type,
		nullString(current.Cover), string(mediaJSON), current.Important, current.CollectionID == -99,
		current.Order, reminder, nullInt64(p.trashedFrom), current.LastUpdate.Time)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return domain.Conflict("bookmark changed during edit, reload and retry")
	}
	key := norm.DuplicateKey
	if current.CollectionID == -99 {
		key = ""
	}
	if err := s.markDuplicateTx(ctx, tx, current.User.ID, current.ID, key); err != nil {
		return err
	}
	if p.input.Tags != nil {
		if err := s.setTagsTx(ctx, tx, current.User.ID, current.ID, *p.input.Tags); err != nil {
			return err
		}
	}
	if len(p.input.Highlights) > 0 {
		if err := s.setHighlightsTx(ctx, tx, userID, current.ID, p.input.Highlights); err != nil {
			return err
		}
	}
	if p.oldCollection != current.CollectionID {
		for _, cid := range []int64{p.oldCollection, current.CollectionID} {
			if cid <= 0 {
				continue
			}
			if _, err := tx.Exec(ctx, `UPDATE collections SET count=(SELECT count(*) FROM raindrops
				WHERE collection_id=$1 AND deleted_at IS NULL), updated_at=now(),
				version=version+1, last_action=nextval('last_action_seq') WHERE id=$1`, cid); err != nil {
				return err
			}
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE users SET last_action=nextval('last_action_seq'), updated_at=now() WHERE id=$1`, userID); err != nil {
		return err
	}
	return nil
}

func (s *Store) UpdateRaindrop(ctx context.Context, userID, id int64, in domain.RaindropInput) (*domain.Raindrop, error) {
	current, err := s.GetRaindrop(ctx, userID, id)
	if err != nil {
		return nil, err
	}
	if !s.canWriteRaindrop(ctx, userID, current) {
		return nil, domain.Forbidden("no write access")
	}
	p, err := s.applyRaindropUpdate(ctx, userID, current, in)
	if err != nil {
		return nil, err
	}
	err = s.InTx(ctx, func(tx pgx.Tx) error {
		return s.execRaindropUpdateTx(ctx, tx, userID, p)
	})
	if err != nil {
		return nil, err
	}
	_ = s.RefreshStats(ctx, userID)
	if p.current.User.ID != userID {
		_ = s.RefreshStats(ctx, p.current.User.ID)
	}
	return s.GetRaindrop(ctx, userID, id)
}

func (s *Store) BatchUpdateRaindrops(ctx context.Context, userID, collectionID int64, ids []int64, dangerAll bool, search string, in domain.RaindropInput) (int, error) {
	if len(ids) == 0 && !dangerAll {
		return 0, domain.Validation("ids", "nothing selected")
	}
	if len(ids) == 0 {
		all, err := s.allScopeIDs(ctx, userID, collectionID, search)
		if err != nil {
			return 0, err
		}
		ids = all
	}
	if len(ids) == 0 {
		return 0, nil
	}
	ids = uniqueRaindropIDs(ids)
	prepared := make([]*preparedUpdate, 0, len(ids))
	for _, id := range ids {
		current, err := s.GetRaindrop(ctx, userID, id)
		if err != nil {
			return 0, err
		}
		if !s.canWriteRaindrop(ctx, userID, current) {
			return 0, domain.Forbidden("no write access")
		}
		next := in
		if in.Tags != nil {
			tags := append([]string{}, current.Tags...)
			for _, t := range *in.Tags {
				if !containsString(tags, t) {
					tags = append(tags, t)
				}
			}
			next.Tags = &tags
		}
		if in.Media != nil {
			media := append([]domain.Media{}, current.Media...)
			media = append(media, (*in.Media)...)
			next.Media = &media
		}
		p, err := s.applyRaindropUpdate(ctx, userID, current, next)
		if err != nil {
			return 0, err
		}
		prepared = append(prepared, p)
	}
	err := s.InTx(ctx, func(tx pgx.Tx) error {
		for _, p := range prepared {
			if err := s.execRaindropUpdateTx(ctx, tx, userID, p); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	owners := map[int64]bool{userID: true}
	for _, p := range prepared {
		owners[p.current.User.ID] = true
	}
	for owner := range owners {
		_ = s.RefreshStats(ctx, owner)
	}
	return len(prepared), nil
}

package store

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/boond-dev/server/internal/domain"
	"github.com/boond-dev/server/internal/platform"
	"github.com/jackc/pgx/v5"
)

type preparedRaindrop struct {
	ownerID       int64
	collectionID  int64
	title         string
	excerpt       string
	note          string
	typ           string
	cover         string
	mediaJSON     []byte
	order         float64
	explicitOrder bool
	created       time.Time
	tags          []string
	tagsProvided  bool
	highlights    []domain.HighlightInput
	important     bool
	reminder      any
	norm          platform.NormalizedURL
}

func (s *Store) prepareRaindrop(ctx context.Context, userID int64, in domain.RaindropInput) (*preparedRaindrop, error) {
	if in.Link == nil || strings.TrimSpace(*in.Link) == "" {
		return nil, domain.Validation("link", "link is required")
	}
	norm, err := platform.NormalizeURL(*in.Link)
	if err != nil {
		return nil, domain.Validation("link", err.Error())
	}
	collectionID := int64(-1)
	if in.CollectionID != nil {
		collectionID = *in.CollectionID
	}
	if collectionID == -99 {
		return nil, domain.Validation("collectionId", "cannot create directly in Trash")
	}
	ownerID, err := s.resolveWriteOwner(ctx, userID, collectionID)
	if err != nil {
		return nil, err
	}
	title := strings.TrimSpace(ptrString(in.Title))
	if title == "" {
		title = norm.Link
	}
	typ := ptrString(in.Type)
	if typ == "" {
		typ = "link"
	}
	if !validRaindropType(typ) {
		return nil, domain.Validation("type", "invalid type")
	}
	media := []domain.Media{}
	if in.Media != nil {
		media = *in.Media
	}
	mediaJSON, _ := json.Marshal(media)
	tags := []string{}
	if in.Tags != nil {
		tags = *in.Tags
	}
	if err := validateRaindropValues(title, ptrString(in.Excerpt), ptrString(in.Note), tags); err != nil {
		return nil, err
	}
	created := time.Now().UTC()
	if in.Created != nil && !in.Created.IsZero() {
		created = in.Created.UTC()
	}
	p := &preparedRaindrop{
		ownerID: ownerID, collectionID: collectionID, title: title,
		excerpt: ptrString(in.Excerpt), note: ptrString(in.Note), typ: typ,
		cover: ptrString(in.Cover), mediaJSON: mediaJSON, created: created,
		tags: tags, tagsProvided: in.Tags != nil, highlights: in.Highlights,
		important: ptrBool(in.Important), reminder: reminderTime(in.Reminder), norm: norm,
	}
	if in.Order != nil {
		p.order = *in.Order
		p.explicitOrder = true
	}
	return p, nil
}

func (s *Store) insertRaindropTx(ctx context.Context, tx pgx.Tx, userID int64, p *preparedRaindrop, batch bool) (int64, error) {
	order := p.order
	if !p.explicitOrder {
		if err := tx.QueryRow(ctx, `SELECT coalesce(max(order_index),0)+1 FROM raindrops
			WHERE collection_id=$1 AND owner_id=$2 AND deleted_at IS NULL`, p.collectionID, p.ownerID).Scan(&order); err != nil {
			return 0, err
		}
	} else {
		if _, err := tx.Exec(ctx, `UPDATE raindrops SET order_index=order_index+1, updated_at=clock_timestamp()
			WHERE collection_id=$1 AND order_index >= $2 AND owner_id=$3 AND deleted_at IS NULL`, p.collectionID, order, p.ownerID); err != nil {
			return 0, err
		}
	}
	var id int64
	err := tx.QueryRow(ctx, `INSERT INTO raindrops
		(owner_id, creator_id, collection_id, title, excerpt, note, link, canonical_url,
		 duplicate_key, domain, type, cover, media, important, removed, order_index,
		 reminder_at, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13::jsonb,$14,FALSE,$15,$16,$17,$17)
		RETURNING id`,
		p.ownerID, userID, p.collectionID, p.title, p.excerpt, p.note,
		p.norm.Link, p.norm.Link, p.norm.DuplicateKey, p.norm.Domain, p.typ,
		nullString(p.cover), string(p.mediaJSON), p.important, order,
		p.reminder, p.created).Scan(&id)
	if err != nil {
		return 0, err
	}
	if err := s.markDuplicateTx(ctx, tx, p.ownerID, id, p.norm.DuplicateKey); err != nil {
		return 0, err
	}
	if p.tagsProvided {
		if err := s.setTagsTx(ctx, tx, p.ownerID, id, p.tags); err != nil {
			return 0, err
		}
	}
	if len(p.highlights) > 0 {
		if err := s.setHighlightsTx(ctx, tx, userID, id, p.highlights); err != nil {
			return 0, err
		}
	}
	if !batch {
		if p.collectionID > 0 {
			if _, err := tx.Exec(ctx, `UPDATE collections SET count=(SELECT count(*) FROM raindrops
				WHERE collection_id=$1 AND deleted_at IS NULL), updated_at=now(),
				version=version+1, last_action=nextval('last_action_seq') WHERE id=$1`, p.collectionID); err != nil {
				return 0, err
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE users SET last_action=nextval('last_action_seq'), updated_at=now() WHERE id=$1`, userID); err != nil {
			return 0, err
		}
	}
	return id, nil
}

func (s *Store) refreshAfterCreates(ctx context.Context, userID int64, items []*preparedRaindrop) {
	_ = s.RefreshStats(ctx, userID)
	seen := map[int64]bool{userID: true}
	for _, p := range items {
		if !seen[p.ownerID] {
			seen[p.ownerID] = true
			_ = s.RefreshStats(ctx, p.ownerID)
		}
	}
}

func (s *Store) CreateRaindrop(ctx context.Context, userID int64, in domain.RaindropInput) (*domain.Raindrop, error) {
	p, err := s.prepareRaindrop(ctx, userID, in)
	if err != nil {
		return nil, err
	}
	var id int64
	err = s.InTx(ctx, func(tx pgx.Tx) error {
		var err error
		id, err = s.insertRaindropTx(ctx, tx, userID, p, false)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.refreshAfterCreates(ctx, userID, []*preparedRaindrop{p})
	return s.GetRaindrop(ctx, userID, id)
}

// CreateRaindrops creates a batch atomically. All inputs are validated before any
// row is written, and a failure rolls the entire batch back.
func (s *Store) CreateRaindrops(ctx context.Context, userID int64, ins []domain.RaindropInput) ([]*domain.Raindrop, error) {
	prepared := make([]*preparedRaindrop, 0, len(ins))
	for _, in := range ins {
		p, err := s.prepareRaindrop(ctx, userID, in)
		if err != nil {
			return nil, err
		}
		prepared = append(prepared, p)
	}
	ids := make([]int64, 0, len(prepared))
	err := s.InTx(ctx, func(tx pgx.Tx) error {
		collections := map[int64]bool{}
		for _, p := range prepared {
			id, err := s.insertRaindropTx(ctx, tx, userID, p, true)
			if err != nil {
				return err
			}
			ids = append(ids, id)
			if p.collectionID > 0 {
				collections[p.collectionID] = true
			}
		}
		for cid := range collections {
			if _, err := tx.Exec(ctx, `UPDATE collections SET count=(SELECT count(*) FROM raindrops
				WHERE collection_id=$1 AND deleted_at IS NULL), updated_at=now(),
				version=version+1, last_action=nextval('last_action_seq') WHERE id=$1`, cid); err != nil {
				return err
			}
		}
		_, err := tx.Exec(ctx, `UPDATE users SET last_action=nextval('last_action_seq'), updated_at=now() WHERE id=$1`, userID)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.refreshAfterCreates(ctx, userID, prepared)
	out := make([]*domain.Raindrop, 0, len(ids))
	for _, id := range ids {
		item, err := s.GetRaindrop(ctx, userID, id)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, nil
}

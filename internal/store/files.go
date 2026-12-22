package store

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/boond-dev/server/internal/domain"
)

func (s *Store) SetRaindropFile(ctx context.Context, userID, id int64, f domain.File, link string) error {
	r, err := s.GetRaindrop(ctx, userID, id)
	if err != nil {
		return err
	}
	if !s.canWriteRaindrop(ctx, userID, r) {
		return domain.Forbidden("no write access")
	}
	raw, err := json.Marshal(f)
	if err != nil {
		return err
	}
	_, err = s.DB.Exec(ctx, `UPDATE raindrops SET file_json=$2::jsonb, link=$3, canonical_url=$3,
		domain='file', updated_at=now() WHERE id=$1`,
		id, string(raw), link)
	if err != nil {
		return err
	}
	_, _ = s.DB.Exec(ctx, `UPDATE collections SET updated_at=now(), last_action=nextval('last_action_seq'),
		version=version+1 WHERE id=$1`, r.CollectionID)
	return nil
}

func (s *Store) CanSetRaindropCover(ctx context.Context, userID int64, r *domain.Raindrop) bool {
	return s.canWriteRaindrop(ctx, userID, r)
}

func (s *Store) SetRaindropCover(ctx context.Context, userID, id int64, cover string) (*domain.Raindrop, error) {
	r, err := s.GetRaindrop(ctx, userID, id)
	if err != nil {
		return nil, err
	}
	if !s.canWriteRaindrop(ctx, userID, r) {
		return nil, domain.Forbidden("no write access")
	}
	media := append([]domain.Media{{Link: cover, Type: "image"}}, r.Media...)
	raw, _ := json.Marshal(media)
	err = s.DB.QueryRow(ctx, `UPDATE raindrops SET cover=$2, media=$3::jsonb, updated_at=now() WHERE id=$1 AND updated_at=$4 RETURNING updated_at`,
		id, cover, string(raw), r.LastUpdate.Time).Scan(&r.LastUpdate)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, domain.Conflict("bookmark changed during cover upload")
	}
	if err != nil {
		return nil, err
	}
	r.Cover = cover
	r.Media = media
	return r, nil
}

func (s *Store) SetCollectionCover(ctx context.Context, userID, id int64, cover string) (*domain.Collection, error) {
	c, err := s.GetCollection(ctx, userID, id)
	if err != nil {
		return nil, err
	}
	if c.Access.Level != 4 {
		return nil, domain.Forbidden("only the owner can set a cover")
	}
	raw, _ := json.Marshal([]string{cover})
	err = s.DB.QueryRow(ctx, `UPDATE collections SET cover=$2::jsonb, updated_at=now(),
		version=version+1, last_action=nextval('last_action_seq') WHERE id=$1 AND owner_id=$3 AND updated_at=$4 RETURNING updated_at`, id, string(raw), userID, c.LastUpdate.Time).Scan(&c.LastUpdate)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, domain.Conflict("collection changed during cover upload")
	}
	if err != nil {
		return nil, err
	}
	c.Cover = []string{cover}
	return c, nil
}

// ReserveFileUsage atomically checks and reserves quota. It returns false when
// the upload would exceed the user's quota.
func (s *Store) ReserveFileUsage(ctx context.Context, userID, delta int64) (bool, error) {
	if delta <= 0 {
		return true, nil
	}
	tag, err := s.DB.Exec(ctx, `UPDATE users SET files_used_bytes=files_used_bytes+$2,
		updated_at=now() WHERE id=$1 AND files_used_bytes+$2 <= files_quota_bytes`, userID, delta)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

func (s *Store) AddFileUsage(ctx context.Context, userID, delta int64) error {
	if delta == 0 {
		return nil
	}
	_, err := s.DB.Exec(ctx, `UPDATE users SET files_used_bytes=greatest(0, files_used_bytes+$2),
		updated_at=now() WHERE id=$1`, userID, delta)
	return err
}

func (s *Store) FileUsage(ctx context.Context, userID int64) (int64, int64, error) {
	var used, quota int64
	err := s.DB.QueryRow(ctx, `SELECT files_used_bytes, files_quota_bytes FROM users WHERE id=$1`, userID).Scan(&used, &quota)
	return used, quota, err
}

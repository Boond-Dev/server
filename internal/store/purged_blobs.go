package store

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"

	"github.com/boond-dev/server/internal/domain"
	"github.com/jackc/pgx/v5"
)

// recordPurges consumes DELETE ... RETURNING file_json, creator_id. Uploads
// charge the uploader, whose ID stays in the blob key across ownership moves.
func (s *Store) recordPurges(ctx context.Context, tx pgx.Tx, rows pgx.Rows) ([]PurgedFile, error) {
	defer rows.Close()
	var out []PurgedFile
	for rows.Next() {
		var raw []byte
		var creator int64
		if err := rows.Scan(&raw, &creator); err != nil {
			return nil, err
		}
		if len(raw) == 0 {
			continue
		}
		var f domain.File
		if err := json.Unmarshal(raw, &f); err != nil {
			return nil, err
		}
		if f.Key == "" {
			continue
		}
		if parts := strings.SplitN(f.Key, "/", 3); len(parts) == 3 && parts[0] == "files" {
			if billed, err := strconv.ParseInt(parts[1], 10, 64); err == nil && billed > 0 {
				creator = billed
			}
		}
		out = append(out, PurgedFile{Key: f.Key, Size: f.Size, Owner: creator})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, f := range out {
		tag, err := tx.Exec(ctx, `INSERT INTO purged_blobs(blob_key) VALUES($1) ON CONFLICT DO NOTHING`, f.Key)
		if err != nil {
			return nil, err
		}
		if f.Size > 0 && tag.RowsAffected() == 1 {
			if _, err := tx.Exec(ctx, `UPDATE users SET files_used_bytes=greatest(0,files_used_bytes-$2),updated_at=now() WHERE id=$1`, f.Owner, f.Size); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

func (s *Store) PendingPurges(ctx context.Context) ([]PurgedFile, error) {
	rows, err := s.DB.Query(ctx, `UPDATE purged_blobs SET retry_at=now()+interval '5 minutes'
		WHERE blob_key IN (SELECT blob_key FROM purged_blobs WHERE retry_at<=now() ORDER BY retry_at LIMIT 200 FOR UPDATE SKIP LOCKED)
		RETURNING blob_key`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var files []PurgedFile
	for rows.Next() {
		var f PurgedFile
		if err := rows.Scan(&f.Key); err != nil {
			return nil, err
		}
		files = append(files, f)
	}
	return files, rows.Err()
}

func (s *Store) CompletePurges(ctx context.Context, keys []string) error {
	_, err := s.DB.Exec(ctx, `DELETE FROM purged_blobs WHERE blob_key=ANY($1)`, keys)
	return err
}

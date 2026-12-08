package store

import (
	"context"
	"net/url"
	"strings"
)

// Links returns the extension link cache in the exact format the browser
// extension expects: one "<id></-rl-/><percent-encoded-link>" line per active
// raindrop. It never truncates silently.
func (s *Store) Links(ctx context.Context, userID int64) (string, error) {
	ids, err := s.AccessibleCollectionIDs(ctx, userID)
	if err != nil {
		return "", err
	}
	// No early return when the user has no collections: the query below also
	// matches their own Unsorted items, which used to disappear entirely.
	rows, err := s.DB.Query(ctx, `SELECT id, link FROM raindrops
		WHERE deleted_at IS NULL AND collection_id <> -99
		  AND (owner_id=$1 OR collection_id = ANY($2))
		ORDER BY created_at DESC, id DESC`, userID, ids)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var b strings.Builder
	for rows.Next() {
		var id int64
		var link string
		if err := rows.Scan(&id, &link); err != nil {
			return "", err
		}
		b.WriteString(itoa(id))
		b.WriteString("</-rl-/>")
		b.WriteString(url.PathEscape(link))
		b.WriteByte('\n')
	}
	return b.String(), rows.Err()
}

func itoa(n int64) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	neg := n < 0
	if neg {
		n = -n
	}
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

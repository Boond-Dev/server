//go:build integration

package store

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/boond-dev/server/internal/domain"
	"github.com/jackc/pgx/v5"
)

func TestIntegrationMutationIntegrity(t *testing.T) {
	st := testStore(t)
	ctx := context.Background()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	owner, err := st.CreateUser(ctx, "folderowner", "folder@example.com", "Folder", "", 1000)
	check(err)
	member, err := st.CreateUser(ctx, "uploader", "upload@example.com", "Upload", "", 1000)
	check(err)
	shared, err := st.CreateCollection(ctx, owner.ID, domain.CollectionInput{Title: strptr("Team")})
	check(err)
	source, err := st.CreateCollection(ctx, member.ID, domain.CollectionInput{Title: strptr("Source")})
	check(err)
	_, err = st.DB.Exec(ctx, "UPDATE users SET email_confirmed=TRUE WHERE id=$1", owner.ID)
	check(err)
	_, _, token, err := st.CreateInvite(ctx, owner.ID, shared.ID, "member", nil, false)
	check(err)
	_, _, err = st.JoinByToken(ctx, member.ID, token)
	check(err)
	if _, err = st.MergeCollections(ctx, member.ID, shared.ID, []int64{source.ID}); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("cross-owner merge: %v", err)
	}
	_, err = st.GetCollection(ctx, member.ID, source.ID)
	check(err)

	order := 1.0
	first, err := st.CreateRaindrop(ctx, owner.ID, domain.RaindropInput{Link: strptr("https://example.com/a"), Order: &order})
	check(err)
	second, err := st.CreateRaindrop(ctx, member.ID, domain.RaindropInput{Link: strptr("https://example.com/b")})
	check(err)
	if second.Order != 1 {
		t.Fatalf("other account influenced default order: %v", second.Order)
	}
	_, err = st.CreateRaindrop(ctx, member.ID, domain.RaindropInput{Link: strptr("https://example.com/c"), Order: &order})
	check(err)
	fresh, err := st.GetRaindrop(ctx, owner.ID, first.ID)
	check(err)
	if fresh.Order != first.Order {
		t.Fatal("insert moved another owner's bookmark")
	}

	stale, err := st.applyRaindropUpdate(ctx, owner.ID, fresh, domain.RaindropInput{Important: boolptr(true)})
	check(err)
	_, err = st.UpdateRaindrop(ctx, owner.ID, first.ID, domain.RaindropInput{Note: strptr("saved")})
	check(err)
	err = st.InTx(ctx, func(tx pgx.Tx) error { return st.execRaindropUpdateTx(ctx, tx, owner.ID, stale) })
	if !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("stale update: %v", err)
	}
	fresh, err = st.GetRaindrop(ctx, owner.ID, first.ID)
	check(err)
	if fresh.Note != "saved" || fresh.Important {
		t.Fatalf("lost edit: %+v", fresh)
	}

	// Charge a baseline so a double refund is observable even with a zero floor.
	check(st.AddFileUsage(ctx, member.ID, 50))
	check(st.AddFileUsage(ctx, owner.ID, 50))
	upload := func(name string) int64 {
		item, err := st.CreateRaindrop(ctx, member.ID, domain.RaindropInput{Link: strptr("https://example.com/" + name), CollectionID: &shared.ID})
		check(err)
		check(st.AddFileUsage(ctx, member.ID, 10))
		check(st.SetRaindropFile(ctx, member.ID, item.ID, domain.File{Key: fmt.Sprintf("files/%d/random/%s", member.ID, name), Name: name, Size: 10}, "https://example.com/"+name))
		check(st.DeleteRaindrop(ctx, owner.ID, item.ID))
		return item.ID
	}
	a, b, c := upload("a"), upload("b"), upload("c")
	n, files, err := st.BatchDeleteRaindrops(ctx, owner.ID, -99, []int64{a, a}, false, "")
	check(err)
	if n != 1 || len(files) != 1 || files[0].Owner != member.ID {
		t.Fatalf("batch refund %d %+v", n, files)
	}
	_, err = st.UpdateRaindrop(ctx, owner.ID, b, domain.RaindropInput{Removed: boolptr(false)})
	check(err)
	files, err = st.PurgeTrash(ctx, owner.ID)
	check(err)
	if len(files) != 1 || files[0].Key != fmt.Sprintf("files/%d/random/c", member.ID) {
		t.Fatalf("purged wrong files %+v", files)
	}
	if _, err = st.GetRaindrop(ctx, owner.ID, c); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("row not purged: %v", err)
	}
	restored, err := st.GetRaindrop(ctx, owner.ID, b)
	check(err)
	if restored.File == nil || restored.CollectionID != shared.ID {
		t.Fatal("restored file lost")
	}
	for uid, want := range map[int64]int64{member.ID: 60, owner.ID: 50} {
		used, _, err := st.FileUsage(ctx, uid)
		check(err)
		if used != want {
			t.Fatalf("usage for %d: got %d want %d", uid, used, want)
		}
	}
	pending, err := st.PendingPurges(ctx)
	check(err)
	if len(pending) != 2 {
		t.Fatalf("pending %+v", pending)
	}
	check(st.CompletePurges(ctx, []string{pending[0].Key, pending[1].Key}))

	// Hold a restore uncommitted until the purge tries to lock the same row.
	// A pre-delete file listing would see it in Trash and schedule its deletion.
	d := upload("race")
	raceCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	tx, err := st.DB.Begin(raceCtx)
	check(err)
	defer tx.Rollback(ctx)
	_, err = tx.Exec(raceCtx, `UPDATE raindrops SET collection_id=$2,removed=false,updated_at=now() WHERE id=$1`, d, shared.ID)
	check(err)
	type purgeResult struct {
		files []PurgedFile
		err   error
	}
	done := make(chan purgeResult, 1)
	go func() {
		files, err := st.PurgeTrash(raceCtx, owner.ID)
		done <- purgeResult{files, err}
	}()
	for {
		var waiting bool
		check(tx.QueryRow(raceCtx, `SELECT EXISTS (SELECT FROM pg_locks WHERE NOT granted AND pg_backend_pid()=ANY(pg_blocking_pids(pid)))`).Scan(&waiting))
		if waiting {
			break
		}
		select {
		case res := <-done:
			t.Fatalf("purge finished before restore committed: %+v", res)
		case <-time.After(10 * time.Millisecond):
		}
	}
	check(tx.Commit(raceCtx))
	result := <-done
	check(result.err)
	if len(result.files) != 0 {
		t.Fatalf("scheduled restored blob for deletion: %+v", result.files)
	}
	pending, err = st.PendingPurges(ctx)
	check(err)
	if len(pending) != 0 {
		t.Fatalf("unexpected pending purges: %+v", pending)
	}
	used, _, err := st.FileUsage(ctx, member.ID)
	check(err)
	if used != 70 {
		t.Fatalf("refunded restored file: %d", used)
	}
}

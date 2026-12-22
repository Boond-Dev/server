//go:build integration

package httpapi

import (
	"context"
	"fmt"
	"testing"

	"github.com/boond-dev/server/internal/domain"
)

func TestIntegrationBackupLifecycle(t *testing.T) {
	_, st := integrationServer(t)
	ctx := context.Background()
	u, err := st.CreateUser(ctx, "backupchecks", "checks@example.com", "Checks", "unused", 100<<20)
	if err != nil {
		t.Fatal(err)
	}
	s := testServer(t)
	s.store = st
	b, err := st.CreateBackup(ctx, u.ID, []string{"zip"})
	if err != nil {
		t.Fatal(err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := s.fillBackup(cancelled, u, b); err == nil {
		t.Fatal("cancelled backup succeeded")
	}
	latest, err := st.LatestBackup(ctx, u.ID)
	if err != nil || latest.Status != "failed" {
		t.Fatalf("status=%+v err=%v", latest, err)
	}
	_, err = st.DB.Exec(ctx, `INSERT INTO backups(id,user_id,status,created_at) SELECT lpad(to_hex(i),24,'0'),$1,'ready',now()-i*interval '1 minute' FROM generate_series(1,101) i`, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	id := fmt.Sprintf("%024x", 101)
	release, err := st.LeaseBackupRemote(ctx, u.ID, id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.LeaseBackupRemote(ctx, u.ID, id); err == nil {
		t.Fatal("double lease")
	}
	if expired, err := st.PrunableBackups(ctx, u.ID, 100); err != nil || len(expired) != 0 {
		t.Fatal("pruned busy backup")
	}
	release()
	if err := st.SetBackupRemote(ctx, u.ID, id, "user", "A", ""); err != nil {
		t.Fatal(err)
	}
	if err := st.CheckBackupLocation(ctx, u.ID, id, "user", "B"); err == nil {
		t.Fatal("accepted wrong location")
	}
	for range 2 {
		expired, err := st.PrunableBackups(ctx, u.ID, 100)
		if err != nil || len(expired) != 1 || expired[0].ID != id {
			t.Fatalf("expired=%+v error=%v", expired, err)
		}
	}
	if _, err := st.DB.Exec(ctx, `INSERT INTO backups(id,user_id,status,created_at) VALUES ('000000000000000000000fff',$1,'queued',now()-interval '1 hour')`, u.ID); err != nil {
		t.Fatal(err)
	}
	pending, err := st.BackupMaintenance(ctx)
	if err != nil || len(pending) != 1 || pending[0].ID != id || pending[0].UserID != u.ID {
		t.Fatalf("pending = %+v, %v", pending, err)
	}
	interrupted, err := st.GetBackup(ctx, u.ID, "000000000000000000000fff")
	if err != nil || interrupted.Status != "failed" {
		t.Fatalf("interrupted job = %+v, %v", interrupted, err)
	}
	if _, err := st.ListBackups(ctx, u.ID); err != nil {
		t.Fatal(err)
	}
	var inputs []domain.RaindropInput
	for i := range 55 {
		link := fmt.Sprintf("https://example.com/%d", i)
		inputs = append(inputs, domain.RaindropInput{Link: &link})
	}
	rows, err := st.CreateRaindrops(ctx, u.ID, inputs)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteRaindrop(ctx, u.ID, rows[0].ID); err != nil {
		t.Fatal(err)
	}
	snapshot, _, err := st.BackupSnapshot(ctx, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[int64]bool{}
	for _, item := range snapshot {
		seen[item.ID] = true
	}
	if len(snapshot) != 55 || len(seen) != 55 || !seen[rows[0].ID] {
		t.Fatal("inconsistent snapshot")
	}
}

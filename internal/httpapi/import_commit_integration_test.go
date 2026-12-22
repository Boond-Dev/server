//go:build integration

package httpapi

import (
	"context"
	"testing"

	"github.com/boond-dev/server/internal/domain"
	"github.com/boond-dev/server/internal/store"
)

func TestIntegrationAtomicImport(t *testing.T) {
	ts, st := integrationServer(t)
	c := newClient(t, ts.URL)
	ctx := context.Background()
	cred := map[string]any{"name": "importer", "email": "importer@example.com", "password": "password123"}
	c.do("POST", "/v1/auth/email/signup", cred, 200)
	c.do("POST", "/v1/auth/email/login", cred, 200)
	if _, err := st.DB.Exec(ctx, `INSERT INTO collections(owner_id,title,slug,public) VALUES(1,'Work','published',true),(1,'Team','team',false);
 INSERT INTO collections(owner_id,title,slug,parent_id) SELECT 1,'Work','nested',id FROM collections WHERE slug='team'`); err != nil {
		t.Fatal(err)
	}
	data := []byte(`{"schema":"boond.backup.v1","collections":[{"_id":7,"title":"Work"},{"_id":8,"title":"Unsorted"}],"raindrops":[
 {"link":"https://example.org/private","collectionId":7,"note":"private note","highlights":[{"text":"important"}]},
 {"link":"https://example.org/real","collectionId":8},
 {"link":"https://example.org/trash","collectionId":-99,"trashedFrom":7},
 {"link":"https://example.org/root","collectionId":-1}]}`)
	preview := c.upload("/v1/import/file", "import", "backup.json", data, nil)
	fields := map[string]string{"importId": preview["importId"].(string), "mode": "new"}
	for i := 0; i < 2; i++ {
		c.upload("/v1/import/commit", "import", "backup.json", data, fields)
	}
	assertState := func() {
		t.Helper()
		var ok bool
		err := st.DB.QueryRow(ctx, `SELECT count(*)=4 AND count(*) FILTER(WHERE link LIKE '%/private' AND r.note='private note' AND c.title='Work' AND NOT c.public AND c.parent_id IS NULL AND EXISTS(SELECT 1 FROM highlights WHERE raindrop_id=r.id))=1
 AND count(*) FILTER(WHERE link LIKE '%/real' AND c.title='Unsorted')=1
 AND count(*) FILTER(WHERE link LIKE '%/root' AND collection_id=-1)=1
 AND count(*) FILTER(WHERE collection_id=-99 AND removed AND trashed_from_collection_id=(SELECT collection_id FROM raindrops WHERE link LIKE '%/private'))=1
 FROM raindrops r LEFT JOIN collections c ON c.id=r.collection_id`).Scan(&ok)
		if err != nil || !ok {
			t.Fatalf("wrong destination, repeated import, or lost trash state: %v", err)
		}
	}
	assertState()
	// Fail after replacement has already removed the old tree and inserted a row.
	if _, err := st.DB.Exec(ctx, `ALTER TABLE raindrops ADD CONSTRAINT test_late_failure CHECK(title<>'fail-late')`); err != nil {
		t.Fatal(err)
	}
	link, title := "https://example.org/ok", "fail-late"
	plan := []store.ImportFolder{{Parent: -1, Title: "Replacement", Items: []store.ImportItem{
		{Input: domain.RaindropInput{Link: &link}}, {Input: domain.RaindropInput{Link: &link, Title: &title}},
	}}}
	if err := st.CommitImport(ctx, 1, "rollback", "test", "from_scratch", plan); err == nil {
		t.Fatal("expected late failure")
	}
	assertState()
	if _, err := st.DB.Exec(ctx, `ALTER TABLE raindrops DROP CONSTRAINT test_late_failure`); err != nil {
		t.Fatal(err)
	}
	var trashed, origin int64
	if err := st.DB.QueryRow(ctx, `SELECT id, trashed_from_collection_id FROM raindrops WHERE collection_id=-99`).Scan(&trashed, &origin); err != nil {
		t.Fatal(err)
	}
	removed := false
	restored, err := st.UpdateRaindrop(ctx, 1, trashed, domain.RaindropInput{Removed: &removed})
	if err != nil || restored.CollectionID != origin || restored.Removed {
		t.Fatalf("restore = %+v, %v", restored, err)
	}
	if err := st.CommitImport(ctx, 1, "rollback", "test", "from_scratch", plan); err != nil {
		t.Fatal(err)
	}
	var live int
	if err := st.DB.QueryRow(ctx, `SELECT count(*) FROM raindrops WHERE collection_id<>-99`).Scan(&live); err != nil || live != 2 {
		t.Fatalf("replacement live=%d err=%v", live, err)
	}
}

package httpapi

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/boond-dev/server/internal/domain"
)

// A backup with duplicate ids and a self-parent used to make nodes[1] its own
// child. collectImportCounts then recursed forever, and Go stack exhaustion is a
// fatal runtime error, so one upload could kill the process.
func TestParseBackupJSONRejectsCycles(t *testing.T) {
	cases := map[string]map[string]any{
		"self parent": {
			"collections": []any{
				map[string]any{"_id": float64(1), "title": "A", "parentId": float64(1)},
			},
		},
		"two node cycle": {
			"collections": []any{
				map[string]any{"_id": float64(1), "title": "A", "parentId": float64(2)},
				map[string]any{"_id": float64(2), "title": "B", "parentId": float64(1)},
			},
		},
		"duplicate ids": {
			"collections": []any{
				map[string]any{"_id": float64(1), "title": "A", "parentId": float64(2)},
				map[string]any{"_id": float64(1), "title": "A again", "parentId": float64(1)},
				map[string]any{"_id": float64(2), "title": "B"},
			},
		},
	}
	for name, body := range cases {
		if _, err := parseBackupJSON(body); err == nil {
			t.Fatalf("%s: accepted a cyclic backup", name)
		}
	}
}

func TestParseBackupJSONRejectsExcessiveDepth(t *testing.T) {
	cols := make([]any, 0, maxImportDepth+8)
	for i := 1; i <= maxImportDepth+5; i++ {
		cols = append(cols, map[string]any{
			"_id": float64(i), "title": fmt.Sprintf("C%d", i), "parentId": float64(i - 1),
		})
	}
	if _, err := parseBackupJSON(map[string]any{"collections": cols}); err == nil {
		t.Fatal("accepted an over-deep collection tree")
	}
}

func TestParseBackupJSONKeepsValidTree(t *testing.T) {
	root, err := parseBackupJSON(map[string]any{
		"collections": []any{
			map[string]any{"_id": float64(10), "title": "Work"},
			map[string]any{"_id": float64(11), "title": "Nested", "parentId": float64(10)},
			map[string]any{"title": "No id"},
		},
		"raindrops": []any{
			map[string]any{"link": "https://example.com/a", "title": "A", "collectionId": float64(11)},
			map[string]any{"link": "https://example.com/b", "title": "B"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	counts := importCounts{}
	for _, item := range importItems(root) {
		collectImportCounts(item, &counts)
	}
	// 2 collections + the id-less one + the synthetic "Unsorted" bucket.
	if counts.Folders != 4 || counts.Bookmarks != 2 {
		t.Fatalf("counts=%+v", counts)
	}
}

// Defence in depth: even a node wired to itself must not recurse forever.
func TestCollectImportCountsStopsOnCycle(t *testing.T) {
	node := &importNode{Title: "loop", Bookmarks: []importBookmark{{Link: "https://example.com"}}}
	node.Folders = []*importNode{node}
	counts := importCounts{}
	collectImportCounts(node, &counts)
	if counts.Folders == 0 {
		t.Fatal("no folders counted")
	}
}

func TestLooksLikeBackupManifest(t *testing.T) {
	if looksLikeBackupManifest([]byte(`{"count":42}`)) {
		t.Fatal("plain export summary treated as a backup")
	}
	if !looksLikeBackupManifest([]byte(`{"collections":[],"raindrops":[]}`)) {
		t.Fatal("empty backup manifest rejected")
	}
	if !looksLikeBackupManifest([]byte(`{"raindrops":[{"link":"https://example.com"}]}`)) {
		t.Fatal("raindrops-only manifest rejected")
	}
}

func TestVerifyBackupChecksum(t *testing.T) {
	user := &domain.User{ID: 1, Name: "u", Email: "u@example.com"}
	items := []*domain.Raindrop{{
		ID: 5, Title: "T", Link: "https://example.com/a", Type: "article",
		Reminder: &domain.Reminder{Date: &domain.Time{Time: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}},
		Order:    12.5, Media: []domain.Media{{Link: "https://example.com/i.png", Type: "image"}},
		File: &domain.File{Name: "a.pdf", Size: 10, Type: "application/pdf", Key: "files/1/x/a.pdf"},
	}}
	cols := []*domain.Collection{{ID: 3, Title: "C"}}
	raw, err := buildBackupManifest(user, items, cols)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if err := verifyBackupChecksum(m); err != nil {
		t.Fatalf("genuine manifest rejected: %v", err)
	}

	// Any edit after production invalidates the digest.
	m["counts"].(map[string]any)["raindrops"] = float64(999)
	if err := verifyBackupChecksum(m); err == nil {
		t.Fatal("tampered manifest accepted")
	}

	// A manifest without a checksum (older export) is still importable.
	delete(m, "checksum")
	if err := verifyBackupChecksum(m); err != nil {
		t.Fatalf("checksum-less manifest rejected: %v", err)
	}
}

func TestParseBackupJSONRestoresRichFields(t *testing.T) {
	root, err := parseBackupJSON(map[string]any{
		"collections": []any{map[string]any{"_id": float64(1), "title": "Kept"}},
		"raindrops": []any{map[string]any{
			"_id": float64(9), "link": "https://example.com/rich", "title": "Rich",
			"collectionId": float64(1), "type": "video", "important": true, "broken": true,
			"order":    float64(42.5),
			"media":    []any{map[string]any{"link": "https://example.com/v.mp4", "type": "video", "width": float64(640), "height": float64(360)}},
			"file":     map[string]any{"name": "doc.pdf", "size": float64(100), "type": "application/pdf", "key": "files/1/x/doc.pdf"},
			"reminder": map[string]any{"date": "2026-02-03T04:05:06Z"},
			"tags":     []any{"keep"},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	items := importItems(root)
	if len(items) != 1 || len(items[0].Bookmarks) != 1 {
		t.Fatalf("items=%+v", items)
	}
	b := items[0].Bookmarks[0]
	if b.Type != "video" || !b.Important || !b.Broken || b.Order != 42.5 {
		t.Fatalf("scalars lost: %+v", b)
	}
	if len(b.Media) != 1 || b.Media[0].Width != 640 || b.Media[0].Height != 360 {
		t.Fatalf("media lost: %+v", b.Media)
	}
	if b.File == nil || b.File.Key != "files/1/x/doc.pdf" {
		t.Fatalf("file lost: %+v", b.File)
	}
	if b.Reminder == nil || b.Reminder.Date == nil {
		t.Fatalf("reminder lost: %+v", b.Reminder)
	}
}

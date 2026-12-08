package httpapi

import (
	"fmt"
	"testing"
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

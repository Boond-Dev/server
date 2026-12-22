package httpapi

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/boond-dev/server/internal/domain"
	"github.com/boond-dev/server/internal/store"
)

// Commit reparses the original file, never accepting a client-selected destination
// or a storage key from an uploaded manifest.
func (s *Server) commitImport(w http.ResponseWriter, r *http.Request, userID int64, roots []*importNode, data []byte) {
	mode, key := r.FormValue("mode"), r.FormValue("importId")
	if _, err := hex.DecodeString(key); err != nil || len(key) != 32 || (mode != "new" && mode != "all" && mode != "from_scratch") || len(roots) == 0 {
		s.fail(w, r, domain.Validation("import", "invalid import id, mode or empty file"))
		return
	}
	folders, err := importPlan(roots)
	if err == nil {
		fingerprint := fmt.Sprintf("%s:%x", mode, sha256.Sum256(data))
		err = s.store.CommitImport(r.Context(), userID, key, fingerprint, mode, folders)
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": true, "importId": key})
}

func importPlan(roots []*importNode) ([]store.ImportFolder, error) {
	var folders []store.ImportFolder
	var walk func([]*importNode, int, int) error
	walk = func(nodes []*importNode, parent, depth int) error {
		if depth > maxImportDepth && len(nodes) > 0 {
			return domain.Validation("file", "collection nesting too deep")
		}
		for _, n := range nodes {
			folder := store.ImportFolder{Title: n.Title, SourceID: n.SourceID, Parent: parent, System: n.System}
			for _, b := range n.Bookmarks {
				// Use the same wire conversion and validation as normal batch creation.
				raw, err := json.Marshal(b)
				if err != nil {
					return err
				}
				var p raindropPayload
				if err = json.Unmarshal(raw, &p); err != nil {
					return domain.Validation("file", "invalid bookmark metadata")
				}
				if err = p.validate(); err != nil {
					return err
				}
				for i := range p.Highlights {
					p.Highlights[i].ID = ""
				}
				folder.Items = append(folder.Items, store.ImportItem{Input: p.input(), Trashed: b.Trashed, TrashedFrom: b.TrashedFrom})
			}
			idx := len(folders)
			folders = append(folders, folder)
			if err := walk(n.Folders, idx, depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	err := walk(roots, -1, 1)
	return folders, err
}

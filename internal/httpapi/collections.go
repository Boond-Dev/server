package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/boond-dev/server/internal/archive"
	"github.com/boond-dev/server/internal/domain"
	"github.com/boond-dev/server/internal/icons"
)

func (s *Server) listCollections(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	list, err := s.store.ListCollections(r.Context(), u.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	roots := make([]domain.Collection, 0, len(list))
	for _, c := range list {
		if c.Access.Root {
			roots = append(roots, c)
		}
	}
	writeItems(w, roots)
}

func (s *Server) listAllCollections(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	list, err := s.store.ListCollections(r.Context(), u.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeItems(w, list)
}

func (s *Server) listChildCollections(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	list, err := s.store.ListCollections(r.Context(), u.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	children := make([]domain.Collection, 0)
	for _, c := range list {
		if !c.Access.Root {
			children = append(children, c)
		}
	}
	writeItems(w, children)
}

func (s *Server) getCollection(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	id, err := parseID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	c, err := s.store.GetCollection(r.Context(), u.ID, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeOK(w, c)
}

func (s *Server) createCollection(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	in, err := parseCollectionInput(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	c, err := s.store.CreateCollection(r.Context(), u.ID, in)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": true, "item": c})
}

func (s *Server) updateCollection(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	id, err := parseID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	in, err := parseCollectionInput(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	c, err := s.store.UpdateCollection(r.Context(), u.ID, id, in)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": true, "item": c})
}

func (s *Server) deleteCollection(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	id, err := parseID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if id == -99 {
		if err := s.emptyTrash(r, u.ID); err != nil {
			s.fail(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"result": true})
		return
	}
	c, err := s.store.GetCollection(r.Context(), u.ID, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if c.Access.Level != 4 {
		// Raindrop's "Leave" action issues DELETE /collection/{id}. Collaborators
		// must leave the share, not delete the owner's collection.
		if c.Access.Level < 2 {
			s.fail(w, r, domain.Forbidden("only the owner can delete this collection"))
			return
		}
		if err := s.store.Unshare(r.Context(), u.ID, id); err != nil {
			s.fail(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"result": true})
		return
	}
	if err := s.store.DeleteCollection(r.Context(), u.ID, id); err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": true})
}

func (s *Server) updateCollections(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	m, err := s.decodeMap(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var expanded *bool
	var view, sortBy *string
	if v, ok := jsonBool(m, "expanded"); ok {
		expanded = &v
	}
	if v, ok := jsonString(m, "view"); ok {
		view = &v
	}
	if v, ok := jsonString(m, "sort"); ok {
		sortBy = &v
	}
	if expanded == nil && view == nil && sortBy == nil {
		s.fail(w, r, domain.Validation("body", "nothing to update"))
		return
	}
	if err := s.store.BulkCollections(r.Context(), u.ID, expanded, sortBy, view); err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": true})
}

func (s *Server) deleteCollections(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var body struct {
		IDs []int64 `json:"ids"`
	}
	if err := decodeJSON(r, &body); err != nil || len(body.IDs) == 0 || len(body.IDs) > 100 {
		s.fail(w, r, domain.Validation("ids", "select between 1 and 100 collections"))
		return
	}
	count := 0
	var firstErr error
	for _, id := range body.IDs {
		var err error
		if id == -99 {
			if err = s.emptyTrash(r, u.ID); err == nil {
				count++
			}
		} else if err = s.store.DeleteCollection(r.Context(), u.ID, id); err == nil {
			count++
		}
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	// Partial success is normal (ids the caller cannot delete), but reporting
	// success when nothing at all was deleted hides real authorization failures.
	if count == 0 && firstErr != nil {
		s.fail(w, r, firstErr)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": true, "modified": count})
}

func (s *Server) cleanCollections(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	n, err := s.store.CleanCollections(r.Context(), u.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": true, "count": n})
}

func (s *Server) collectionLastAction(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	id, err := parseID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if id > 0 {
		if _, err := s.store.GetCollection(r.Context(), u.ID, id); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	last, version, err := s.store.LastAction(r.Context(), u.ID, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": true, "lastAction": last, "version": version})
}

func (s *Server) emptyTrash(r *http.Request, userID int64) error {
	files, err := s.store.TrashFiles(r.Context(), userID)
	if err != nil {
		return err
	}
	if err := s.store.EmptyTrash(r.Context(), userID); err != nil {
		return err
	}
	for _, f := range files {
		if s.blobs != nil && f.Key != "" {
			_ = s.blobs.Delete(f.Key)
		}
		_ = s.store.AddFileUsage(r.Context(), userID, -f.Size)
	}
	return nil
}

func (s *Server) covers(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query().Get("q")
	if query == "" {
		query = pathParam(r, "text")
	}
	items, err := icons.Search(query, 60)
	if err != nil {
		s.fail(w, r, domain.Internal(err))
		return
	}
	base := strings.TrimRight(s.cfg.APIURL.String(), "/")
	for gi := range items {
		for ii := range items[gi].Icons {
			if items[gi].Icons[ii].Asset != "" || items[gi].Icons[ii].Remote != "" {
				items[gi].Icons[ii].PNG = base + "/v1/icons/cover/" +
					url.PathEscape(items[gi].Icons[ii].Pack) + "/" +
					url.PathEscape(items[gi].Icons[ii].Key)
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": true, "items": items})
}

func (s *Server) iconCover(w http.ResponseWriter, r *http.Request) {
	pack, key := pathParam(r, "pack"), pathParam(r, "key")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	// The web app can be served from another origin with COEP enabled. Icon
	// images are embedded with <img>, so they need an explicit CORP grant.
	w.Header().Set("Cross-Origin-Resource-Policy", "cross-origin")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")

	if data, contentType, ok := icons.Asset(pack, key); ok {
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		_, _ = w.Write(data)
		return
	}

	remote, ok := icons.RemoteURL(pack, key)
	if !ok {
		s.fail(w, r, domain.NotFound("icon not found"))
		return
	}
	cacheKey := "icon:" + pack + "/" + key
	if entry, ok := s.getIconCache(cacheKey); ok {
		s.writeIcon(w, r, entry)
		return
	}
	body, _, err := archive.Fetch(r.Context(), remote, 1<<20, 15*time.Second)
	if err != nil || !bytes.Contains(body, []byte("<svg")) {
		s.fail(w, r, domain.NewError(http.StatusBadGateway, "icon_fetch_failed", "icon source unavailable"))
		return
	}
	body = icons.NeutralizeSVG(body)
	entry := iconCacheEntry{data: body, contentType: "image/svg+xml", expires: time.Now().Add(7 * 24 * time.Hour)}
	s.setIconCache(cacheKey, entry)
	s.writeIcon(w, r, entry)
}

func (s *Server) iconFont(w http.ResponseWriter, r *http.Request) {
	// Fonts are public assets; FontFace/CSS fetches do not reliably carry
	// cross-origin credentials.
	pack := pathParam(r, "pack")
	data, ok := icons.Font(pack)
	if !ok {
		s.fail(w, r, domain.NotFound("icon font not found"))
		return
	}
	w.Header().Set("Content-Type", "font/woff2")
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	_, _ = w.Write(data)
}

func parseCollectionInput(r *http.Request) (domain.CollectionInput, error) {
	var in domain.CollectionInput
	var m map[string]json.RawMessage
	if err := decodeJSON(r, &m); err != nil {
		return in, domain.Validation("body", "invalid JSON body")
	}
	if v, ok := jsonString(m, "title"); ok {
		in.Title = &v
	}
	if v, ok := jsonString(m, "description"); ok {
		in.Description = &v
	}
	if v, ok := jsonString(m, "view"); ok {
		in.View = &v
	}
	if v, ok := jsonString(m, "color"); ok {
		in.Color = &v
	}
	if v, ok := jsonString(m, "slug"); ok {
		in.Slug = &v
	}
	if v, ok := jsonBool(m, "public"); ok {
		in.Public = &v
	}
	if v, ok := jsonBool(m, "expanded"); ok {
		in.Expanded = &v
	}
	if v, ok := jsonFloat(m, "sort"); ok {
		in.Sort = &v
	} else if v, ok := jsonFloat(m, "order"); ok {
		in.Sort = &v
	}
	if raw, ok := m["parentId"]; ok {
		in.ParentSet = true
		var id int64
		var s string
		if json.Unmarshal(raw, &id) == nil && id > 0 {
			in.ParentID = &id
		} else if json.Unmarshal(raw, &s) == nil && s != "" && s != "root" {
			s = strings.TrimSpace(s)
			if id2, err := parseNumericID(s); err == nil {
				in.ParentID = &id2
			}
		}
	} else if raw, ok := m["parent"]; ok {
		in.ParentSet = true
		var ref domain.Ref
		if json.Unmarshal(raw, &ref) == nil && ref.ID > 0 {
			in.ParentID = &ref.ID
		}
	}
	if raw, ok := m["cover"]; ok {
		var arr []string
		var single string
		if json.Unmarshal(raw, &arr) == nil {
			if len(arr) > 10 {
				return domain.CollectionInput{}, domain.Validation("cover", "too many covers")
			}
			for _, cover := range arr {
				if cover != "" && !validateMediaURL(cover) {
					return domain.CollectionInput{}, domain.Validation("cover", "cover must be an https URL")
				}
			}
			in.Cover = &arr
		} else if json.Unmarshal(raw, &single) == nil {
			if single != "" && !validateMediaURL(single) {
				return domain.CollectionInput{}, domain.Validation("cover", "cover must be an https URL")
			}
			in.Cover = &[]string{single}
		}
	}
	return in, nil
}

func parseNumericID(s string) (int64, error) {
	var id int64
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0, domain.NotFound("not found")
		}
		id = id*10 + int64(r-'0')
	}
	if id <= 0 {
		return 0, domain.NotFound("not found")
	}
	return id, nil
}

package httpapi

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/boond-dev/server/internal/domain"
	"github.com/boond-dev/server/internal/platform"
)

type raindropPayload struct {
	Link         *string                 `json:"link"`
	Title        *string                 `json:"title"`
	Excerpt      *string                 `json:"excerpt"`
	Note         *string                 `json:"note"`
	Type         *string                 `json:"type"`
	Cover        *string                 `json:"cover"`
	Tags         *[]string               `json:"tags"`
	Media        *[]domain.Media         `json:"media"`
	Important    *bool                   `json:"important"`
	CollectionID *int64                  `json:"collectionId"`
	Collection   *domain.Ref             `json:"collection"`
	Order        *float64                `json:"order"`
	Removed      *bool                   `json:"removed"`
	Reminder     *domain.Reminder        `json:"reminder"`
	Created      *domain.Time            `json:"created"`
	PleaseParse  json.RawMessage         `json:"pleaseParse"`
	Highlights   []domain.HighlightInput `json:"highlights"`
}

func (p raindropPayload) input() domain.RaindropInput {
	in := domain.RaindropInput{
		Link: p.Link, Title: p.Title, Excerpt: p.Excerpt, Note: p.Note, Type: p.Type,
		Cover: p.Cover, Tags: p.Tags, Media: p.Media, Important: p.Important,
		CollectionID: p.CollectionID, Order: p.Order, Removed: p.Removed,
		Reminder: p.Reminder, Created: p.Created, Highlights: p.Highlights,
	}
	if p.Collection != nil && p.CollectionID == nil {
		id := p.Collection.ID
		in.CollectionID = &id
	}
	if len(p.PleaseParse) > 0 && string(p.PleaseParse) != "null" {
		in.PlayParse = true
	}
	return in
}

func (s *Server) listRaindrops(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	collectionID, err := parseID(r, "collectionId")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	q := r.URL.Query()
	page, _ := strconv.Atoi(q.Get("page"))
	perpage, _ := strconv.Atoi(q.Get("perpage"))
	nested := q.Get("nested") == "true" || q.Get("nested") == "1"
	var items []*domain.Raindrop
	var count int
	if rawIDs := q.Get("ids"); rawIDs != "" {
		items, count, err = s.listSelectedRaindrops(r, u.ID, collectionID, rawIDs, page, perpage)
	} else {
		items, count, err = s.store.ListRaindrops(r.Context(), u.ID, collectionID, q.Get("search"), q.Get("sort"), page, perpage, nested)
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if q.Get("search") != "" && !s.store.RecentSearchRecent(r.Context(), u.ID, collectionID, q.Get("search")) {
		_ = s.store.RecordRecentSearch(r.Context(), u.ID, collectionID, q.Get("search"))
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": true, "items": items, "count": count})
}

func validateMediaURL(raw string) bool {
	if len(raw) > 2048 || raw == "" {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil {
		return false
	}
	if u.Scheme == "https" && u.Host != "" {
		return true
	}
	return u.Scheme == "http" && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1")
}

func (p raindropPayload) validate() error {
	if p.Title != nil && len(*p.Title) > 4096 {
		return domain.Validation("title", "title is too long")
	}
	if p.Excerpt != nil && len(*p.Excerpt) > 64<<10 {
		return domain.Validation("excerpt", "excerpt is too long")
	}
	if p.Note != nil && len(*p.Note) > 256<<10 {
		return domain.Validation("note", "note is too long")
	}
	if p.Tags != nil && len(*p.Tags) > 100 {
		return domain.Validation("tags", "too many tags")
	}
	if p.Cover != nil && *p.Cover != "" && !validateMediaURL(*p.Cover) {
		return domain.Validation("cover", "cover must be an https URL")
	}
	if p.Media != nil {
		if len(*p.Media) > 20 {
			return domain.Validation("media", "too many media entries")
		}
		for _, m := range *p.Media {
			if !validateMediaURL(m.Link) {
				return domain.Validation("media", "media link must be an https URL")
			}
		}
	}
	return nil
}

func (s *Server) createRaindrops(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var body struct {
		Items []raindropPayload `json:"items"`
	}
	if err := decodeJSON(r, &body); err != nil {
		s.fail(w, r, domain.Validation("body", "invalid JSON body"))
		return
	}
	if len(body.Items) == 0 || len(body.Items) > 1000 {
		s.fail(w, r, domain.Validation("items", "items must contain 1–1000 entries"))
		return
	}
	inputs := make([]domain.RaindropInput, 0, len(body.Items))
	for _, p := range body.Items {
		if err := p.validate(); err != nil {
			s.fail(w, r, err)
			return
		}
		inputs = append(inputs, p.input())
	}
	created, err := s.store.CreateRaindrops(r.Context(), u.ID, inputs)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// Large batches are the import path. Queuing 500–1000 archive fetches per
	// request would turn a 4,000-bookmark import into thousands of outbound
	// requests; keep archive capture for normal single/small-batch adds.
	if len(created) <= 20 {
		for i, item := range created {
			if i < len(body.Items) && body.Items[i].input().PlayParse {
				s.scheduleArchive(u.ID, item.ID, item.Link)
				s.scheduleMetadataEnrich(u.ID, item.ID, item.Link)
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": true, "items": created})
}

func (s *Server) getRaindrop(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	id, err := parseID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	item, err := s.store.GetRaindrop(r.Context(), u.ID, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if _, ok := r.URL.Query()["html"]; ok {
		item.HTML = html.EscapeString(item.Excerpt)
	}
	writeOK(w, item)
}

func (s *Server) createRaindrop(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var p raindropPayload
	if err := decodeJSON(r, &p); err != nil {
		s.fail(w, r, domain.Validation("body", "invalid JSON body"))
		return
	}
	if err := p.validate(); err != nil {
		s.fail(w, r, err)
		return
	}
	item, err := s.store.CreateRaindrop(r.Context(), u.ID, p.input())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if p.input().PlayParse {
		s.scheduleArchive(u.ID, item.ID, item.Link)
		// The client only guarantees a title; the description, cover, media and
		// type come from the page. Fill them in the background without touching
		// anything the client already sent.
		s.scheduleMetadataEnrich(u.ID, item.ID, item.Link)
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": true, "item": item})
}

func (s *Server) updateRaindrop(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	id, err := parseID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var p raindropPayload
	if err := decodeJSON(r, &p); err != nil {
		s.fail(w, r, domain.Validation("body", "invalid JSON body"))
		return
	}
	if err := p.validate(); err != nil {
		s.fail(w, r, err)
		return
	}
	item, err := s.store.UpdateRaindrop(r.Context(), u.ID, id, p.input())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if p.input().PlayParse {
		s.scheduleArchive(u.ID, item.ID, item.Link)
		// The client only guarantees a title; the description, cover, media and
		// type come from the page. Fill them in the background without touching
		// anything the client already sent.
		s.scheduleMetadataEnrich(u.ID, item.ID, item.Link)
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": true, "item": item})
}

func (s *Server) deleteRaindrop(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	id, err := parseID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	item, _ := s.store.GetRaindrop(r.Context(), u.ID, id)
	if err := s.store.DeleteRaindrop(r.Context(), u.ID, id); err != nil {
		s.fail(w, r, err)
		return
	}
	if item != nil && item.CollectionID == -99 && item.File != nil && item.File.Key != "" && s.blobs != nil {
		_ = s.blobs.Delete(item.File.Key)
		_ = s.store.AddFileUsage(r.Context(), u.ID, -item.File.Size)
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": true})
}

func (s *Server) batchUpdateRaindrops(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	cid, err := parseID(r, "collectionId")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	m, err := s.decodeMap(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var ids []int64
	if raw, ok := m["ids"]; ok {
		_ = json.Unmarshal(raw, &ids)
		delete(m, "ids")
	}
	if raw, ok := m["set"]; ok {
		var set map[string]json.RawMessage
		if json.Unmarshal(raw, &set) == nil {
			for k, v := range set {
				m[k] = v
			}
		}
		delete(m, "set")
	}
	body, _ := json.Marshal(m)
	var p raindropPayload
	if err := json.Unmarshal(body, &p); err != nil {
		s.fail(w, r, domain.Validation("body", "invalid JSON body"))
		return
	}
	danger := r.URL.Query().Get("dangerAll") == "true" || r.URL.Query().Get("dangerAll") == "1"
	if err := p.validate(); err != nil {
		s.fail(w, r, err)
		return
	}
	n, err := s.store.BatchUpdateRaindrops(r.Context(), u.ID, cid, ids, danger, r.URL.Query().Get("search"), p.input())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": true, "modified": n})
}

func (s *Server) batchDeleteRaindrops(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	cid, err := parseID(r, "collectionId")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var body struct {
		IDs []int64 `json:"ids"`
	}
	if err := decodeJSON(r, &body); err != nil {
		s.fail(w, r, domain.Validation("body", "invalid JSON body"))
		return
	}
	if len(body.IDs) > 10000 {
		s.fail(w, r, domain.Validation("ids", "at most 10000 ids per delete"))
		return
	}
	danger := r.URL.Query().Get("dangerAll") == "true" || r.URL.Query().Get("dangerAll") == "1"
	n, purged, err := s.store.BatchDeleteRaindrops(r.Context(), u.ID, cid, body.IDs, danger, r.URL.Query().Get("search"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// Hard-deleting trashed items drops their rows; the single-item delete also
	// removes the stored file and refunds the quota, so batch delete must too.
	for _, f := range purged {
		if s.blobs != nil {
			_ = s.blobs.Delete(f.Key)
		}
		if f.Size > 0 {
			_ = s.store.AddFileUsage(r.Context(), f.Owner, -f.Size)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": true, "modified": n})
}

func (s *Server) raindropsLinks(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	body, err := s.store.Links(r.Context(), u.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	sum := sha256.Sum256([]byte(body))
	etag := `"` + hex.EncodeToString(sum[:16]) + `"`
	w.Header().Set("ETag", etag)
	if strings.Contains(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "private, no-store")
	_, _ = w.Write([]byte(body))
}

func (s *Server) recentSearches(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	items, err := s.store.RecentSearches(r.Context(), u.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeItems(w, items)
}

func (s *Server) clearRecentSearches(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	n, err := s.store.ClearRecentSearches(r.Context(), u.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": true, "modified": n})
}

func (s *Server) suggest(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireUser(w, r); !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": true, "item": map[string]any{
		"collections": []any{}, "tags": []string{}, "new_tags": []string{},
	}})
}

func (s *Server) preview(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	id, err := parseID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	item, err := s.store.GetRaindrop(r.Context(), u.ID, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; img-src * data:; style-src 'unsafe-inline'; frame-ancestors 'self'")
	_, _ = fmt.Fprintf(w, `<!doctype html><meta charset="utf-8"><title>%s</title><article style="max-width:48rem;margin:2rem auto;font-family:system-ui"><h1>%s</h1><p>%s</p><a href="%s" rel="noopener">Open original</a></article>`,
		html.EscapeString(item.Title), html.EscapeString(item.Title), html.EscapeString(item.Excerpt), html.EscapeString(item.Link))
}

func (s *Server) listSelectedRaindrops(r *http.Request, userID, collectionID int64, raw string, page, perpage int) ([]*domain.Raindrop, int, error) {
	if perpage <= 0 {
		perpage = 25
	}
	if perpage > 50 {
		perpage = 50
	}
	if page < 0 {
		page = 0
	}
	var out []*domain.Raindrop
	for _, part := range strings.Split(raw, ",") {
		id, err := strconv.ParseInt(strings.TrimSpace(part), 10, 64)
		if err != nil || id <= 0 {
			continue
		}
		item, err := s.store.GetRaindrop(r.Context(), userID, id)
		if err != nil {
			continue
		}
		switch collectionID {
		case 0:
			if item.CollectionID == -99 {
				continue
			}
		case -1, -99:
			if item.CollectionID != collectionID || item.User.ID != userID {
				continue
			}
		default:
			if item.CollectionID != collectionID {
				continue
			}
		}
		out = append(out, item)
		if len(out) >= 1000 {
			break
		}
	}
	total := len(out)
	// Clamp the page before multiplying: a huge page value overflows int and
	// yields a negative slice bound, which panics.
	if maxPage := total / perpage; page > maxPage {
		page = maxPage
	}
	start := page * perpage
	if start > total {
		start = total
	}
	end := start + perpage
	if end > total {
		end = total
	}
	return out[start:end], total, nil
}

func (s *Server) urlExists(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var urls []string
	if r.Method == http.MethodGet {
		if v := r.URL.Query().Get("url"); v != "" {
			urls = []string{v}
		}
	} else {
		var body struct {
			URLs []string `json:"urls"`
		}
		if err := decodeJSON(r, &body); err == nil {
			urls = body.URLs
		}
	}
	if len(urls) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"result": true, "ids": []int64{}, "duplicates": []any{}})
		return
	}
	if len(urls) > 1000 {
		urls = urls[:1000]
	}
	matches, err := s.store.FindURLs(r.Context(), u.ID, urls)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	inputByKey := map[string]string{}
	for _, raw := range urls {
		if n, err := platform.NormalizeURL(raw); err == nil {
			inputByKey[n.DuplicateKey] = raw
		}
	}
	ids := []int64{}
	dups := []map[string]any{}
	for _, m := range matches {
		ids = append(ids, m.ID)
		link := m.Link
		if v, ok := inputByKey[m.Key]; ok {
			link = v
		}
		dups = append(dups, map[string]any{"link": link, "_id": m.ID})
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": true, "ids": ids, "duplicates": dups})
}

package httpapi

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/boond-dev/server/internal/archive"
	"github.com/boond-dev/server/internal/domain"
	"github.com/boond-dev/server/internal/platform"
)

func (s *Server) parseURL(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireUser(w, r); !ok {
		return
	}
	raw := strings.TrimSpace(r.URL.Query().Get("url"))
	if raw == "" {
		writeJSON(w, http.StatusOK, map[string]any{"result": true, "error": "invalid_url", "errorMessage": "url is required"})
		return
	}
	norm, err := platform.NormalizeURL(raw)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"result": true, "error": "invalid_url", "errorMessage": err.Error()})
		return
	}
	meta := s.fetchPageMetadata(r.Context(), norm.Link)
	// Fall back to a title derived from the path when the page could not be read
	// (offline, bot wall, non-HTML), so the client always gets something usable.
	title := meta.Title
	if title == "" {
		title = pathTitle(norm.Link)
	}
	canonical := norm.Link
	if meta.Canonical != "" {
		canonical = meta.Canonical
	}
	media := []any{}
	for _, m := range meta.Media {
		media = append(media, map[string]any{"link": m.Link, "type": m.Type})
	}
	itemType := meta.Type
	if itemType == "" {
		itemType = "link"
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": true, "item": map[string]any{
		"title": title, "excerpt": meta.Excerpt, "media": media, "type": itemType,
		"parser": "local",
		"meta": map[string]any{
			"possibleArticle": meta.PossibleArticle,
			"canonical":       canonical,
			"tags":            []string{},
		},
	}})
}

// pathTitle is the last-resort title used when a page cannot be fetched.
func pathTitle(link string) string {
	title := ""
	if u, err := url.Parse(link); err == nil {
		title = strings.TrimPrefix(u.Path, "/")
		title = strings.ReplaceAll(title, "-", " ")
		title = strings.ReplaceAll(title, "_", " ")
	}
	if title == "" {
		if u, err := url.Parse(link); err == nil {
			title = u.Hostname()
		}
	}
	return title
}

// fetchPageMetadata loads a page with the SSRF-safe fetcher and parses its tags.
// Errors are not fatal: callers fall back to URL-derived values.
func (s *Server) fetchPageMetadata(ctx context.Context, link string) pageMetadata {
	if _, err := archive.ValidatePublicURL(link); err != nil {
		return pageMetadata{}
	}
	body, contentType, err := archive.Fetch(ctx, link, maxMetadataBody, 8*time.Second)
	if err != nil || len(body) == 0 {
		return pageMetadata{}
	}
	if contentType != "" && !isHTMLContentType(contentType) {
		return pageMetadata{}
	}
	return parsePageMetadata(body, link)
}

func isHTMLContentType(ct string) bool {
	ct = strings.ToLower(strings.TrimSpace(ct))
	return ct == "" || strings.Contains(ct, "text/html") || strings.Contains(ct, "application/xhtml")
}

func (s *Server) iframeable(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireUser(w, r); !ok {
		return
	}
	raw := strings.TrimSpace(r.URL.Query().Get("url"))
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	if _, _, err := archive.Fetch(ctx, raw, 4096, 5*time.Second); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"result": false})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": true})
}

func publicHost(host string) bool {
	if host == "" {
		return false
	}
	ips, err := net.LookupIP(host)
	if err != nil || len(ips) == 0 {
		return false
	}
	for _, ip := range ips {
		if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
			ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast() {
			return false
		}
	}
	return true
}

func (s *Server) cacheFile(w http.ResponseWriter, r *http.Request) {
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
	if item.Cache == nil || item.Cache.Status != "ready" || s.blobs == nil {
		s.fail(w, r, domain.NewError(http.StatusNotFound, "cache_not_ready", "cache is not ready"))
		return
	}
	if r.URL.Query().Get("json") == "1" {
		link := strings.TrimRight(s.cfg.APIURL.String(), "/") + fmt.Sprintf("/v1/raindrop/%d/cache", item.ID)
		writeJSON(w, http.StatusOK, map[string]any{"result": true, "link": link})
		return
	}
	key := fmt.Sprintf("cache/%d/%d.html", item.User.ID, item.ID)
	f, size, err := s.blobs.Open(key)
	if err != nil {
		s.fail(w, r, domain.NewError(http.StatusNotFound, "cache_not_ready", "cache is not ready"))
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'; img-src https: data:; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'; frame-ancestors 'self'")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.URL.Query().Has("download") {
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="archive-%d.html"`, item.ID))
	}
	http.ServeContent(w, r, "archive.html", time.Time{}, io.NewSectionReader(f, 0, size))
}

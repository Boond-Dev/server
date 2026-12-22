package httpapi

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/boond-dev/server/internal/domain"
	"github.com/boond-dev/server/internal/store"
)

var publicTemplate = template.Must(template.New("public").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<link rel="icon" type="image/svg+xml" href="/favicon.svg">
<link rel="alternate icon" href="/favicon.ico">
<title>{{.Data.Title}} — {{.Data.Owner.FullName}}</title>
<meta name="description" content="{{.Data.Description}}">
<meta name="robots" content="index,follow">
<link rel="canonical" href="{{.Canonical}}">
<meta property="og:type" content="website">
<meta property="og:title" content="{{.Data.Title}}">
<meta property="og:description" content="{{.Data.Description}}">
<meta property="og:url" content="{{.Canonical}}">
{{if .Cover}}<meta property="og:image" content="{{.Cover}}">{{end}}
<meta name="twitter:card" content="summary_large_image">
<style>
:root{color-scheme:light dark;--fg:#1d232a;--muted:#667;--bg:#fff;--line:#e6e8eb;--accent:{{.Data.Color}}}
@media(prefers-color-scheme:dark){:root{--fg:#e8eaed;--muted:#aab;--bg:#14171a;--line:#2a2f36}}
*{box-sizing:border-box}body{margin:0;background:var(--bg);color:var(--fg);font:16px/1.5 system-ui,-apple-system,Segoe UI,sans-serif}
main{max-width:54rem;margin:0 auto;padding:2rem 1.25rem 4rem}header{border-bottom:1px solid var(--line);padding-bottom:1rem;margin-bottom:1.5rem}
main{overflow-wrap:anywhere}header{border-inline-start:4px solid var(--accent);padding-inline-start:1rem}
h1{font-size:1.8rem;margin:.2rem 0}.muted{color:var(--muted)}a{color:var(--fg);text-underline-offset:.18em}
ul.items{list-style:none;padding:0;margin:0}ul.items li{padding:1rem 0;border-bottom:1px solid var(--line)}
ul.items h2{font-size:1.1rem;margin:0 0 .25rem}ul.items p{margin:.25rem 0}
.tags span{display:inline-block;font-size:.8rem;border:1px solid var(--line);border-radius:999px;padding:.1rem .5rem;margin:.2rem .25rem 0 0}
nav.tree{display:flex;flex-wrap:wrap;gap:.5rem;margin:1rem 0}nav.tree a{border:1px solid var(--line);border-radius:.4rem;padding:.2rem .5rem;text-decoration:none}
.pager{display:flex;gap:1rem;margin-top:2rem}.embed main{max-width:40rem;padding:1rem}.embed header{border:0}
</style>
</head>
<body class="{{if .Embed}}embed{{end}}">
<main>
<header>
<p class="muted">{{.Data.Owner.FullName}} · {{.Data.Count}} drops</p>
<h1>{{.Data.Title}}</h1>
{{if .Data.Description}}<p>{{.Data.Description}}</p>{{end}}
</header>
{{if gt (len .Data.Tree) 1}}<nav class="tree">{{range .Data.Tree}}<a href="{{$.Base}}/{{$.Username}}/{{.Slug}}-{{.ID}}">{{.Title}} ({{.Count}})</a>{{end}}</nav>{{end}}
<ul class="items">
{{range .Data.Items}}
<li>
<h2><a href="{{.Link}}" rel="noopener noreferrer">{{if .Title}}{{.Title}}{{else}}{{.Link}}{{end}}</a></h2>
{{if .Excerpt}}<p>{{.Excerpt}}</p>{{end}}
<p class="muted">{{.Domain}}{{if .Created}} · {{.Created.Format "2006-01-02"}}{{end}}</p>
{{if .Tags}}<p class="tags">{{range .Tags}}<span>{{.}}</span>{{end}}</p>{{end}}
</li>
{{end}}
</ul>
{{if .HasPages}}<div class="pager">{{if .Prev}}<a href="{{.Prev}}">Previous</a>{{end}}{{if .Next}}<a href="{{.Next}}">Next</a>{{end}}</div>{{end}}
<p class="muted" style="margin-top:3rem">Powered by Boond.</p>
</main>
</body>
</html>`))

type publicPage struct {
	Data      *store.PublicCollectionData
	Base      string
	Username  string
	Canonical string
	Cover     string
	Embed     bool
	HasPages  bool
	Prev      string
	Next      string
}

func (s *Server) publicCollection(w http.ResponseWriter, r *http.Request) {
	username := pathParam(r, "username")
	slug := pathParam(r, "slug")
	if username == "" {
		username = s.hostUsername(r)
		slug = strings.TrimPrefix(r.URL.Path, "/")
	}
	s.renderPublic(w, r, username, slug, strings.HasSuffix(r.URL.Path, "/share") || r.URL.Query().Get("embed") == "1")
}

func (s *Server) publicCollectionHost(w http.ResponseWriter, r *http.Request) {
	username := s.hostUsername(r)
	if username == "" {
		s.fail(w, r, domainNotFound())
		return
	}
	slug := strings.Trim(strings.TrimPrefix(r.URL.Path, "/"), "/")
	s.renderPublic(w, r, username, slug, false)
}

func (s *Server) renderPublic(w http.ResponseWriter, r *http.Request, username, slug string, embed bool) {
	username = strings.TrimSpace(username)
	slug = strings.TrimSpace(slug)
	if username == "" || slug == "" {
		s.publicNotFound(w, r)
		return
	}
	// A path-style view suffix is accepted as /view/<query>; the parse below also
	// handles the plain ?theme=&sort=&page=&perpage= form.
	if raw := pathParam(r, "view"); raw != "" {
		if vals, err := url.ParseQuery(raw); err == nil {
			q := r.URL.Query()
			for k, v := range vals {
				q[k] = v
			}
			r.URL.RawQuery = q.Encode()
		}
	}
	data, err := s.store.FindPublicCollection(r.Context(), username, slug)
	if err != nil {
		s.publicNotFound(w, r)
		return
	}
	q := r.URL.Query()
	page, _ := strconv.Atoi(q.Get("page"))
	perpage, _ := strconv.Atoi(q.Get("perpage"))
	sortBy := q.Get("sort")
	if sortBy == "" {
		sortBy = "-created"
	}
	if err := s.store.PublicItems(r.Context(), data, page, perpage, sortBy, q.Get("search")); err != nil {
		s.publicNotFound(w, r)
		return
	}
	base := strings.TrimRight(s.cfg.PublicURL.String(), "/")
	if r.URL.Query().Get("format") == "json" || acceptsJSON(r) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "public, max-age=60, stale-while-revalidate=300")
		_ = json.NewEncoder(w).Encode(map[string]any{"result": true, "item": data})
		return
	}
	canonical := base + "/p/" + url.PathEscape(username) + "/" + url.PathEscape(slug)
	pageData := &publicPage{
		Data: data, Base: base, Username: username, Canonical: canonical, Embed: embed,
	}
	if len(data.Cover) > 0 {
		pageData.Cover = data.Cover[0]
	}
	if data.Total > (data.Page+1)*data.Perpage {
		pageData.Next = publicPagerURL(canonical, r.URL, data.Page+1, embed)
		pageData.HasPages = true
	}
	if data.Page > 0 {
		pageData.Prev = publicPagerURL(canonical, r.URL, data.Page-1, embed)
		pageData.HasPages = true
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=60, stale-while-revalidate=300")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	frame := "'self'"
	if embed {
		frame = "*"
	}
	w.Header().Set("Content-Security-Policy", "default-src 'none'; img-src https: http: data:; style-src 'unsafe-inline'; base-uri 'none'; form-action 'self'; frame-ancestors "+frame)
	var buf bytes.Buffer
	if err := publicTemplate.Execute(&buf, pageData); err != nil {
		s.publicNotFound(w, r)
		return
	}
	_, _ = w.Write(buf.Bytes())
}

func publicPagerURL(canonical string, current *url.URL, page int, embed bool) string {
	q := current.Query()
	q.Set("page", strconv.Itoa(page))
	if embed {
		q.Set("embed", "1")
	}
	return canonical + "?" + q.Encode()
}

func (s *Server) publicFeed(w http.ResponseWriter, r *http.Request) {
	username := pathParam(r, "username")
	slug := pathParam(r, "slug")
	data, err := s.store.FindPublicCollection(r.Context(), username, slug)
	if err != nil {
		s.publicNotFound(w, r)
		return
	}
	if err := s.store.PublicItems(r.Context(), data, 0, 50, "-created", ""); err != nil {
		s.publicNotFound(w, r)
		return
	}
	base := strings.TrimRight(s.cfg.PublicURL.String(), "/")
	canonical := base + "/p/" + url.PathEscape(username) + "/" + url.PathEscape(slug)
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?><rss version="2.0"><channel>`)
	writeXMLElement(&b, "title", data.Title)
	writeXMLElement(&b, "link", canonical)
	writeXMLElement(&b, "description", data.Description)
	for _, it := range data.Items {
		b.WriteString("<item>")
		title := it.Title
		if title == "" {
			title = it.Link
		}
		writeXMLElement(&b, "title", title)
		writeXMLElement(&b, "link", it.Link)
		writeXMLElement(&b, "guid", fmt.Sprintf("%s/%d", canonical, it.ID))
		if it.Excerpt != "" {
			writeXMLElement(&b, "description", it.Excerpt)
		}
		if !it.Created.IsZero() {
			writeXMLElement(&b, "pubDate", it.Created.UTC().Format(time.RFC1123Z))
		}
		b.WriteString("</item>")
	}
	b.WriteString("</channel></rss>")
	w.Header().Set("Content-Type", "application/rss+xml; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=300")
	_, _ = w.Write([]byte(b.String()))
}

func writeXMLElement(b *strings.Builder, name, value string) {
	if value == "" {
		return
	}
	b.WriteByte('<')
	b.WriteString(name)
	b.WriteByte('>')
	var escaped bytes.Buffer
	_ = xml.EscapeText(&escaped, []byte(value))
	b.Write(escaped.Bytes())
	b.WriteString("</")
	b.WriteString(name)
	b.WriteByte('>')
}

func (s *Server) publicNotFound(w http.ResponseWriter, r *http.Request) {
	if acceptsJSON(r) {
		s.fail(w, r, domainNotFound())
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNotFound)
	_, _ = w.Write([]byte(`<!doctype html><meta charset="utf-8"><title>Not found</title><body style="font-family:system-ui;max-width:40rem;margin:4rem auto"><h1>Not found</h1><p>This public collection does not exist or is no longer public.</p></body>`))
}

func (s *Server) hostUsername(r *http.Request) string {
	host := r.Host
	if i := strings.LastIndex(host, ":"); i > 0 {
		host = host[:i]
	}
	suffix := "." + s.cfg.PageDomain
	if s.cfg.PageDomain != "" && strings.HasSuffix(host, suffix) {
		sub := strings.TrimSuffix(host, suffix)
		if sub != "" && sub != "www" {
			return sub
		}
	}
	return ""
}

func acceptsJSON(r *http.Request) bool {
	accept := r.Header.Get("Accept")
	return strings.Contains(accept, "application/json")
}

func domainNotFound() error {
	return domain.NotFound("not found")
}

package httpapi

import (
	"bytes"
	"encoding/json"
	"net/url"
	"strings"

	"github.com/boond-dev/server/internal/domain"
	xhtml "golang.org/x/net/html"
)

// pageMetadata is what a bookmark needs from the target page. The official
// Raindrop server fills these in on `pleaseParse` and on /import/url/parse, which
// is why a bookmark created with only a title still ends up with a description;
// Boond used to return an empty excerpt and a title guessed from the URL path.
type pageMetadata struct {
	Title           string
	Excerpt         string
	Canonical       string
	Type            string
	Media           []domain.Media
	PossibleArticle bool
}

// maxMetadataBody bounds how much of a page is read to find its tags.
const maxMetadataBody = 512 << 10

// parsePageMetadata extracts OpenGraph/Twitter/plain tags from an HTML document.
// It is pure: the caller decides whether fetching the URL is allowed.
func parsePageMetadata(body []byte, pageURL string) pageMetadata {
	var meta pageMetadata

	doc, err := xhtml.Parse(bytes.NewReader(body))
	if err != nil {
		return meta
	}

	props := map[string]string{}
	var (
		docTitle string
		canon    string
		images   []string
		jsonLD   []string
	)

	var walk func(*xhtml.Node)
	walk = func(n *xhtml.Node) {
		if n.Type == xhtml.ElementNode {
			switch n.Data {
			case "meta":
				var key, content, nameAttr string
				for _, a := range n.Attr {
					switch strings.ToLower(a.Key) {
					case "property", "name", "itemprop":
						if key == "" {
							key = strings.ToLower(strings.TrimSpace(a.Val))
							nameAttr = strings.ToLower(a.Key)
						} else if nameAttr == "property" && strings.ToLower(a.Key) == "content" {
							content = a.Val
						}
					case "content":
						if content == "" {
							content = a.Val
						}
					}
				}
				if key == "" || content == "" {
					return
				}
				// First occurrence wins: pages often repeat tags, and the first is
				// the one the author wrote (the last is frequently an iframe's).
				if _, seen := props[key]; !seen {
					props[key] = strings.TrimSpace(content)
				}
			case "title":
				if docTitle == "" && n.FirstChild != nil {
					docTitle = strings.TrimSpace(n.FirstChild.Data)
				}
			case "link":
				for _, a := range n.Attr {
					if strings.EqualFold(a.Key, "rel") && strings.Contains(strings.ToLower(a.Val), "canonical") {
						for _, b := range n.Attr {
							if strings.EqualFold(b.Key, "href") {
								canon = strings.TrimSpace(b.Val)
							}
						}
					}
				}
			case "img":
				var src string
				for _, a := range n.Attr {
					switch strings.ToLower(a.Key) {
					case "src", "data-src":
						if src == "" {
							src = strings.TrimSpace(a.Val)
						}
					}
				}
				if src != "" && len(images) < 9 {
					images = append(images, src)
				}
			case "script":
				if strings.EqualFold(attrValue(n, "type"), "application/ld+json") && n.FirstChild != nil {
					jsonLD = append(jsonLD, n.FirstChild.Data)
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)

	pick := func(keys ...string) string {
		for _, k := range keys {
			if v, ok := props[k]; ok && v != "" {
				return v
			}
		}
		return ""
	}

	siteName := pick("og:site_name")
	title := pick("og:title", "twitter:title", "title", "dc.title")
	if title == "" {
		title = docTitle
	}
	meta.Title = cleanTitle(title, siteName, pageURL)

	excerpt := pick("og:description", "twitter:description", "description", "dc.description")
	meta.Excerpt = cleanExcerpt(excerpt, meta.Title)

	meta.Canonical = canon
	if meta.Canonical == "" {
		meta.Canonical = pick("og:url")
	}

	for _, raw := range []string{
		pick("og:image:secure_url"), pick("og:image", "og:image:url"),
		pick("twitter:image", "twitter:image:src"),
	} {
		if raw == "" {
			continue
		}
		if url := absoluteMediaURL(raw, meta.Canonical, pageURL); url != "" {
			meta.Media = append(meta.Media, domain.Media{Link: url, Type: "image"})
		}
	}
	if len(meta.Media) == 0 && len(images) > 0 {
		if url := absoluteMediaURL(images[0], meta.Canonical, pageURL); url != "" {
			meta.Media = append(meta.Media, domain.Media{Link: url, Type: "image"})
		}
	}

	// JSON-LD fills the gaps when a page has no OpenGraph tags.
	for _, raw := range jsonLD {
		var parsed any
		if json.Unmarshal([]byte(raw), &parsed) != nil {
			continue
		}
		for _, obj := range jsonLDObjects(parsed) {
			if meta.Title == "" {
				if s, _ := obj["headline"].(string); s != "" {
					meta.Title = strings.TrimSpace(s)
				} else if s, _ := obj["name"].(string); s != "" {
					meta.Title = strings.TrimSpace(s)
				}
			}
			if meta.Excerpt == "" {
				if s, _ := obj["description"].(string); s != "" {
					meta.Excerpt = strings.TrimSpace(s)
				}
			}
			if t, _ := obj["@type"].(string); t != "" && meta.Type == "" {
				meta.Type = metadataTypeFromSchema(t)
			}
		}
	}

	if meta.Type == "" {
		meta.Type = metadataTypeFromOG(pick("og:type"))
	}
	if meta.Type == "" {
		meta.Type = "link"
	}
	meta.PossibleArticle = meta.Type == "article"
	return meta
}

func jsonLDObjects(parsed any) []map[string]any {
	var out []map[string]any
	add := func(v any) {
		switch t := v.(type) {
		case map[string]any:
			out = append(out, t)
			if graph, ok := t["@graph"].([]any); ok {
				for _, g := range graph {
					if gm, ok := g.(map[string]any); ok {
						out = append(out, gm)
					}
				}
			}
		case []any:
			for _, item := range t {
				if im, ok := item.(map[string]any); ok {
					out = append(out, im)
				}
			}
		}
	}
	add(parsed)
	return out
}

// cleanTitle drops a "SiteName - " prefix and a " · SiteName" / " - SiteName"
// suffix. GitHub, for example, serves "GitHub - owner/repo: description · GitHub";
// the useful part is in the middle.
func cleanTitle(title, siteName, pageURL string) string {
	title = strings.TrimSpace(title)
	if title == "" {
		return ""
	}
	site := strings.TrimSpace(siteName)
	if site == "" {
		site = hostLabel(pageURL)
	}
	if site != "" {
		for _, prefix := range []string{site + " - ", site + ": ", site + " | "} {
			if len(title) > len(prefix) && strings.EqualFold(title[:len(prefix)], prefix) {
				title = title[len(prefix):]
				break
			}
		}
		for _, suffix := range []string{" · " + site, " - " + site, " | " + site, " — " + site} {
			if len(title) > len(suffix) && strings.EqualFold(title[len(title)-len(suffix):], suffix) {
				title = title[:len(title)-len(suffix)]
				break
			}
		}
	}
	return strings.TrimSpace(title)
}

// cleanExcerpt removes a trailing " - <something already in the title>" that
// sites append to their description (GitHub: "<description> - owner/repo").
func cleanExcerpt(excerpt, title string) string {
	excerpt = strings.TrimSpace(excerpt)
	if excerpt == "" {
		return ""
	}
	if idx := strings.LastIndex(excerpt, " - "); idx > 0 {
		tail := strings.TrimSpace(excerpt[idx+3:])
		if tail != "" && title != "" && strings.Contains(strings.ToLower(title), strings.ToLower(tail)) {
			excerpt = strings.TrimSpace(excerpt[:idx])
		}
	}
	if strings.EqualFold(excerpt, title) {
		return ""
	}
	if len(excerpt) > 10000 {
		excerpt = excerpt[:10000]
	}
	return excerpt
}

func metadataTypeFromOG(ogType string) string {
	switch {
	case ogType == "":
		return ""
	case strings.HasPrefix(ogType, "article"), ogType == "book", ogType == "profile":
		if ogType == "book" {
			return "book"
		}
		if ogType == "profile" {
			return "link"
		}
		return "article"
	case strings.HasPrefix(ogType, "video"):
		return "video"
	case strings.HasPrefix(ogType, "music"):
		return "audio"
	}
	return "link"
}

func metadataTypeFromSchema(schemaType string) string {
	switch strings.ToLower(schemaType) {
	case "article", "newsarticle", "blogposting", "techarticle", "report":
		return "article"
	case "videoobject", "movie", "clip":
		return "video"
	case "audioobject", "podcastepisode", "musicrecording":
		return "audio"
	case "imageobject", "photograph":
		return "image"
	case "book":
		return "book"
	}
	return ""
}

func absoluteMediaURL(raw, canonical, pageURL string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	base := canonical
	if base == "" {
		base = pageURL
	}
	abs := resolveURL(raw, base)
	if abs == "" || !(strings.HasPrefix(abs, "https://") || strings.HasPrefix(abs, "http://")) {
		return ""
	}
	return abs
}

// resolveURL resolves a possibly relative reference against a base document URL.
func resolveURL(ref, base string) string {
	b, err := url.Parse(base)
	if err != nil || b == nil {
		return ""
	}
	r, err := url.Parse(ref)
	if err != nil || r == nil {
		return ""
	}
	return b.ResolveReference(r).String()
}

func attrValue(n *xhtml.Node, key string) string {
	for _, a := range n.Attr {
		if strings.EqualFold(a.Key, key) {
			return a.Val
		}
	}
	return ""
}

func hostLabel(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u == nil {
		return ""
	}
	host := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
	if host == "" {
		return ""
	}
	// "github.com" -> "github"
	label := strings.Split(host, ".")[0]
	if len(label) > 1 {
		return strings.ToUpper(label[:1]) + label[1:]
	}
	return label
}

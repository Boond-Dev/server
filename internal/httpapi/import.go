package httpapi

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/boond-dev/server/internal/domain"
	"github.com/boond-dev/server/internal/platform"
	xhtml "golang.org/x/net/html"
)

type importBookmark struct {
	Link       string   `json:"link"`
	Title      string   `json:"title,omitempty"`
	Excerpt    string   `json:"excerpt,omitempty"`
	Note       string   `json:"note,omitempty"`
	Cover      string   `json:"cover,omitempty"`
	Type       string   `json:"type,omitempty"`
	Important  bool     `json:"important,omitempty"`
	Broken     bool     `json:"broken,omitempty"`
	Tags       []string `json:"tags,omitempty"`
	Created    string   `json:"created,omitempty"`
	LastUpdate string   `json:"lastUpdate,omitempty"`
	Highlights []any    `json:"highlights,omitempty"`
	// Restoring a backup should keep everything the export carried, so clients can
	// recreate the bookmark as it was rather than as a bare link.
	Media    []domain.Media   `json:"media,omitempty"`
	File     *domain.File     `json:"file,omitempty"`
	Reminder *domain.Reminder `json:"reminder,omitempty"`
	Order    float64          `json:"order,omitempty"`
	// Trashed marks items that were in Trash when the backup was taken.
	Trashed     bool  `json:"trashed,omitempty"`
	TrashedFrom int64 `json:"trashedFrom,omitempty"`
}

type importNode struct {
	SourceID  int64            `json:"sourceId,omitempty"`
	System    bool             `json:"system,omitempty"`
	Title     string           `json:"title"`
	Folders   []*importNode    `json:"folders"`
	Bookmarks []importBookmark `json:"bookmarks"`
}

type importCounts struct {
	Bookmarks  int `json:"bookmarks"`
	Folders    int `json:"folders"`
	Tags       int `json:"tags"`
	Duplicates int `json:"duplicates"`
	Highlights int `json:"highlights"`
}

func (s *Server) importFile(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireUser(w, r); ok {
		s.readImport(w, r, 0)
	}
}

func (s *Server) importCommit(w http.ResponseWriter, r *http.Request) {
	if u, ok := s.requireSessionUser(w, r); ok {
		s.readImport(w, r, u.ID)
	}
}

func (s *Server) readImport(w http.ResponseWriter, r *http.Request, commitUser int64) {
	r.Body = http.MaxBytesReader(w, r.Body, s.cfg.MaxUploadBytes+(2<<20))
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		s.fail(w, r, domain.NewError(http.StatusRequestEntityTooLarge, "file_size_limit", "File size limit"))
		return
	}
	defer r.MultipartForm.RemoveAll()
	f, header, err := r.FormFile("import")
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"result": false, "error": -1, "errorMessage": "no file"})
		return
	}
	defer f.Close()
	if header.Size > s.cfg.MaxUploadBytes {
		s.fail(w, r, domain.NewError(http.StatusRequestEntityTooLarge, "file_size_limit", "File size limit"))
		return
	}
	importLimit := s.cfg.MaxUploadBytes
	if importLimit > 64<<20 {
		importLimit = 64 << 20
	}
	data, err := io.ReadAll(io.LimitReader(f, importLimit+1))
	if err == nil && int64(len(data)) > importLimit {
		s.fail(w, r, domain.NewError(http.StatusRequestEntityTooLarge, "file_size_limit", "import is too large"))
		return
	}
	if err != nil {
		s.fail(w, r, domain.Validation("import", "could not read file"))
		return
	}
	if int64(len(data)) > s.cfg.MaxUploadBytes {
		s.fail(w, r, domain.NewError(http.StatusRequestEntityTooLarge, "file_size_limit", "File size limit"))
		return
	}
	root, err := parseImportFile(header.Filename, data)
	if err != nil {
		s.fail(w, r, domain.NewError(http.StatusUnprocessableEntity, "file_invalid", "File is invalid"))
		return
	}
	items := importItems(root)
	counts := importCounts{}
	for _, item := range items {
		collectImportCounts(item, &counts)
	}
	if counts.Bookmarks > 100000 || counts.Folders > 100000 {
		s.fail(w, r, domain.NewError(http.StatusUnprocessableEntity, "file_invalid", "File is too large"))
		return
	}
	if commitUser != 0 {
		s.commitImport(w, r, commitUser, items, data)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": true, "items": items, "count": counts, "importId": platform.RandomHex(16)})
}

// importItems returns the client-facing root folders. The parser uses a
// synthetic container to hold top-level bookmarks and folders; the official
// client expects the roots themselves, otherwise it creates an extra
// "Imported" collection and nests every real root underneath it.
func importItems(root *importNode) []*importNode {
	if root == nil {
		return []*importNode{}
	}
	items := append([]*importNode{}, root.Folders...)
	if len(root.Bookmarks) > 0 {
		items = append(items, &importNode{
			Title: "Unsorted", System: true, Folders: []*importNode{}, Bookmarks: root.Bookmarks,
		})
	}
	return items
}

func parseImportFile(filename string, data []byte) (*importNode, error) {
	return parseImportFileDepth(filename, data, 0)
}

func parseImportFileDepth(filename string, data []byte, depth int) (*importNode, error) {
	name := strings.ToLower(filename)
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("empty")
	}
	// ZIP magic; inspect the first supported member.
	if len(trimmed) > 4 && string(trimmed[:2]) == "PK" {
		if depth > 0 {
			return nil, fmt.Errorf("nested archives are not supported")
		}
		return parseImportZip(data)
	}
	head := strings.ToLower(string(trimmed[:min(len(trimmed), 1024)]))
	switch {
	case strings.Contains(head, "netscape-bookmark-file") || strings.Contains(head, "<dl") || strings.HasSuffix(name, ".html") || strings.HasSuffix(name, ".htm"):
		return parseNetscape(data)
	case strings.HasSuffix(name, ".json") || strings.HasPrefix(string(trimmed), "[") || strings.HasPrefix(string(trimmed), "{"):
		return parseImportJSON(data)
	case strings.HasSuffix(name, ".csv") || (strings.Contains(head, "url") && strings.Contains(head, ",")):
		return parseImportCSV(data)
	case strings.Contains(head, "<en-export"):
		return parseENEX(data)
	default:
		return parseImportTXT(data)
	}
}

func parseImportZip(data []byte) (*importNode, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}
	if len(zr.File) > 1000 {
		return nil, fmt.Errorf("too many archive members")
	}
	// Prefer the full-fidelity manifest over the lossy HTML/CSV members.
	for _, preferred := range []string{"backup.json", "manifest.json"} {
		for _, f := range zr.File {
			if strings.EqualFold(filepath.Base(f.Name), preferred) {
				if f.UncompressedSize64 > 64<<20 {
					return nil, fmt.Errorf("archive member too large")
				}
				rc, err := f.Open()
				if err != nil {
					return nil, err
				}
				body, err := io.ReadAll(io.LimitReader(rc, 64<<20))
				rc.Close()
				if err != nil {
					return nil, err
				}
				// The server's own /export ZIP writes manifest.json = {"count":N},
				// which parses to an empty tree. Only trust a manifest.json that
				// actually holds a backup, otherwise keep looking for HTML/CSV.
				if preferred == "manifest.json" && !looksLikeBackupManifest(body) {
					continue
				}
				return parseImportFileDepth(f.Name, body, 1)
			}
		}
	}
	for _, f := range zr.File {
		name := strings.ToLower(f.Name)
		if !strings.HasSuffix(name, ".html") && !strings.HasSuffix(name, ".htm") &&
			!strings.HasSuffix(name, ".csv") && !strings.HasSuffix(name, ".json") &&
			!strings.HasSuffix(name, ".txt") {
			continue
		}
		if f.UncompressedSize64 > 64<<20 {
			return nil, fmt.Errorf("archive member too large")
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		body, err := io.ReadAll(io.LimitReader(rc, 64<<20))
		rc.Close()
		if err != nil {
			return nil, err
		}
		return parseImportFileDepth(f.Name, body, 1)
	}
	return nil, fmt.Errorf("no supported member")
}

func parseNetscape(data []byte) (*importNode, error) {
	root := &importNode{Title: "Imported", Folders: []*importNode{}, Bookmarks: []importBookmark{}}
	cur := root
	stack := []*importNode{}
	var pending *importNode
	var lastBookmark *importBookmark
	z := xhtml.NewTokenizer(bytes.NewReader(data))
	nodes := 0
	for {
		tt := z.Next()
		if tt == xhtml.ErrorToken {
			if z.Err() == io.EOF {
				break
			}
			return nil, z.Err()
		}
		nodes++
		if nodes > 200000 {
			return nil, fmt.Errorf("too many nodes")
		}
		tok := z.Token()
		switch tt {
		case xhtml.StartTagToken:
			switch tok.Data {
			case "h3":
				text := nextText(z)
				pending = &importNode{Title: strings.TrimSpace(text), Folders: []*importNode{}, Bookmarks: []importBookmark{}}
				cur.Folders = append(cur.Folders, pending)
			case "dl":
				if pending != nil {
					stack = append(stack, cur)
					cur = pending
					pending = nil
				}
			case "a":
				link := attr(tok, "href")
				if link == "" {
					continue
				}
				b := importBookmark{Link: link, Title: strings.TrimSpace(nextText(z))}
				if v := attr(tok, "tags"); v != "" {
					b.Tags = splitTags(v)
				}
				b.Cover = attr(tok, "data-cover")
				b.Note = attr(tok, "data-note")
				b.Important = strings.EqualFold(attr(tok, "data-important"), "true")
				if v := attr(tok, "add_date"); v != "" {
					b.Created = unixToRFC(v)
				}
				if v := attr(tok, "last_modified"); v != "" {
					b.LastUpdate = unixToRFC(v)
				}
				cur.Bookmarks = append(cur.Bookmarks, b)
				lastBookmark = &cur.Bookmarks[len(cur.Bookmarks)-1]
			case "dd":
				if lastBookmark != nil {
					text, boundary, boundaryTag := nextTextBoundary(z)
					lastBookmark.Excerpt = strings.TrimSpace(text)
					// A <DD> description is followed by the next <DT> or by the
					// folder's </DL>. nextText has to consume the boundary token
					// to read the text, so close the folder here when that token
					// was </DL>; otherwise the next root folder is nested inside
					// the previous one.
					if boundary == xhtml.EndTagToken && boundaryTag == "dl" && len(stack) > 0 {
						cur = stack[len(stack)-1]
						stack = stack[:len(stack)-1]
					}
				}
			}
		case xhtml.EndTagToken:
			switch tok.Data {
			case "dl":
				if len(stack) > 0 {
					cur = stack[len(stack)-1]
					stack = stack[:len(stack)-1]
				}
			}
		}
	}
	return root, nil
}

func nextText(z *xhtml.Tokenizer) string {
	text, _, _ := nextTextBoundary(z)
	return text
}

// nextTextBoundary returns the text and the start/end tag that terminated it.
// The boundary token is consumed by the tokenizer, so callers that care about
// it (notably <DD> followed by </DL>) must handle it themselves.
func nextTextBoundary(z *xhtml.Tokenizer) (string, xhtml.TokenType, string) {
	var b strings.Builder
	for {
		tt := z.Next()
		if tt == xhtml.ErrorToken {
			return xhtml.UnescapeString(b.String()), tt, ""
		}
		if tt == xhtml.EndTagToken || tt == xhtml.StartTagToken {
			return xhtml.UnescapeString(b.String()), tt, strings.ToLower(z.Token().Data)
		}
		if tt == xhtml.TextToken {
			b.Write(z.Text())
		}
	}
}

func attr(tok xhtml.Token, key string) string {
	for _, a := range tok.Attr {
		if strings.EqualFold(a.Key, key) {
			return a.Val
		}
	}
	return ""
}

func splitTags(raw string) []string {
	var out []string
	seen := map[string]bool{}
	for _, t := range strings.Split(raw, ",") {
		t = strings.TrimSpace(t)
		if t != "" && !seen[strings.ToLower(t)] {
			seen[strings.ToLower(t)] = true
			out = append(out, t)
		}
	}
	return out
}

func parseImportCSV(data []byte) (*importNode, error) {
	raw := bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	r := csv.NewReader(bytes.NewReader(raw))
	r.FieldsPerRecord = -1
	header, err := r.Read()
	if err != nil {
		return nil, err
	}
	idx := map[string]int{}
	for i, h := range header {
		idx[strings.ToLower(strings.TrimSpace(h))] = i
	}
	if _, ok := idx["url"]; !ok {
		return nil, fmt.Errorf("missing url column")
	}
	root := &importNode{Title: "Imported", Folders: []*importNode{}, Bookmarks: []importBookmark{}}
	seen := map[string]bool{}
	for {
		row, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			continue
		}
		get := func(name string) string {
			i, ok := idx[name]
			if !ok || i >= len(row) {
				return ""
			}
			return strings.TrimSpace(row[i])
		}
		link := get("url")
		if !validImportLink(link) {
			continue
		}
		norm, _ := platform.NormalizeURL(link)
		if seen[norm.DuplicateKey] {
			continue
		}
		seen[norm.DuplicateKey] = true
		folder := root
		if path := strings.Trim(get("folder"), "/"); path != "" {
			for _, part := range strings.Split(path, "/") {
				part = strings.TrimSpace(part)
				if part == "" {
					continue
				}
				var next *importNode
				for _, f := range folder.Folders {
					if f.Title == part {
						next = f
						break
					}
				}
				if next == nil {
					next = &importNode{Title: part, Folders: []*importNode{}, Bookmarks: []importBookmark{}}
					folder.Folders = append(folder.Folders, next)
				}
				folder = next
			}
		}
		b := importBookmark{
			Link: link, Title: get("title"), Note: get("note"),
			Excerpt: get("excerpt"), Cover: get("cover"),
			Important: strings.EqualFold(get("important"), "true"),
		}
		b.Tags = splitTags(get("tags"))
		b.Created = normalizeImportTime(get("created"))
		b.LastUpdate = normalizeImportTime(get("last_update"))
		folder.Bookmarks = append(folder.Bookmarks, b)
	}
	return root, nil
}

// verifyBackupChecksum recomputes the sha256 digest the producer embedded. A
// truncated or hand-edited backup otherwise restores silently as a partial
// account. Manifests without a checksum (older exports) are accepted as-is.
func verifyBackupChecksum(m map[string]any) error {
	raw, ok := m["checksum"].(string)
	if !ok || raw == "" {
		return nil
	}
	if algo, _ := m["checksumAlgorithm"].(string); algo != "" && !strings.EqualFold(algo, "sha256") {
		return fmt.Errorf("unsupported checksum algorithm %q", algo)
	}
	want := strings.TrimPrefix(raw, "sha256:")
	got, err := backupChecksum(m)
	if err != nil {
		return fmt.Errorf("backup checksum: %w", err)
	}
	if !strings.EqualFold(got, want) {
		return fmt.Errorf("backup checksum mismatch: the file is truncated or was modified")
	}
	return nil
}

// backupChecksum digests a manifest exactly the way the exporter does: hash the
// document with the checksum field emptied, after a JSON round trip so both sides
// hash the same generic shape.
func backupChecksum(m map[string]any) (string, error) {
	copied := make(map[string]any, len(m))
	for k, v := range m {
		copied[k] = v
	}
	copied["checksum"] = ""
	canonical, err := json.Marshal(copied)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(canonical)
	return hex.EncodeToString(sum[:]), nil
}

// parseImportJSON parses a generic JSON export or a boond.backup.v1 manifest.
func parseImportJSON(data []byte) (*importNode, error) {
	var raw any
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	root := &importNode{Title: "Imported", Folders: []*importNode{}, Bookmarks: []importBookmark{}}
	switch v := raw.(type) {
	case []any:
		parseJSONArray(v, root)
	case map[string]any:
		if v["schema"] == backupSchema {
			if err := verifyBackupChecksum(v); err != nil {
				return nil, err
			}
			return parseBackupJSON(v)
		}
		if items, ok := v["items"].([]any); ok {
			parseJSONArray(items, root)
		} else {
			parseJSONNode(v, root)
		}
	default:
		return nil, fmt.Errorf("unsupported json")
	}
	return root, nil
}

// looksLikeBackupManifest reports whether a JSON member is a real backup rather
// than the {"count":N} summary written by the plain export.
func looksLikeBackupManifest(body []byte) bool {
	var probe struct {
		Collections json.RawMessage `json:"collections"`
		Raindrops   json.RawMessage `json:"raindrops"`
	}
	if err := json.Unmarshal(body, &probe); err != nil {
		return false
	}
	for _, raw := range [][]byte{probe.Collections, probe.Raindrops} {
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) > 0 && trimmed[0] == '[' {
			return true
		}
	}
	return false
}

// parseBackupJSON restores a boond.backup.v1 manifest. It rebuilds the
// collection tree from parentId links and attaches each raindrop to its
// collection, preserving metadata that plain Netscape HTML cannot represent.
//
// Duplicate ids and cyclic parent links are rejected: a node that is its own
// ancestor turns the tree into a graph, and every recursive walk over it (the
// counts below, the client's creation pass) would loop until the Go stack is
// exhausted, which is a fatal runtime error rather than a recoverable panic.
func parseBackupJSON(m map[string]any) (*importNode, error) {
	root := &importNode{Title: "Imported", Folders: []*importNode{}, Bookmarks: []importBookmark{}}
	cols, _ := m["collections"].([]any)
	nodes := make(map[int64]*importNode, len(cols))
	parents := make(map[int64]int64, len(cols))
	order := make([]int64, 0, len(cols))

	for _, raw := range cols {
		c, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		id := int64Field(c, "_id")
		if id == 0 {
			id = int64Field(c, "id")
		}
		n := &importNode{Title: stringField(c, "title"), Folders: []*importNode{}, Bookmarks: []importBookmark{}}
		if n.Title == "" {
			n.Title = "Imported"
		}
		if id == 0 {
			// Without an id it can never be a parent, so keep it top-level.
			root.Folders = append(root.Folders, n)
			continue
		}
		if _, dup := nodes[id]; dup {
			return nil, fmt.Errorf("backup has duplicate collection id %d", id)
		}
		n.SourceID = id
		nodes[id] = n
		parents[id] = int64Field(c, "parentId")
		order = append(order, id)
	}
	if err := validateImportParents(parents); err != nil {
		return nil, err
	}
	for _, id := range order {
		parentID := parents[id]
		parent, ok := nodes[parentID]
		if !ok || parentID == 0 {
			root.Folders = append(root.Folders, nodes[id])
			continue
		}
		parent.Folders = append(parent.Folders, nodes[id])
	}

	if drops, ok := m["raindrops"].([]any); ok {
		for _, raw := range drops {
			item, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			b, ok := parseJSONBookmark(item)
			if !ok {
				continue
			}
			// The versioned manifest distinguishes notes from descriptions,
			// even when the description is empty.
			b.Note, b.Excerpt = stringField(item, "note"), stringField(item, "excerpt")
			collectionID := int64Field(item, "collectionId")
			if n := nodes[collectionID]; n != nil {
				n.Bookmarks = append(n.Bookmarks, b)
			} else {
				root.Bookmarks = append(root.Bookmarks, b)
			}
		}
	}
	return root, nil
}

// maxImportDepth bounds both the parent chain and folder nesting. Real exports
// are a handful of levels deep; anything deeper is a malformed or hostile file.
const maxImportDepth = 128

func validateImportParents(parents map[int64]int64) error {
	for start := range parents {
		seen := map[int64]bool{start: true}
		current := start
		for depth := 0; ; depth++ {
			parent, ok := parents[current]
			if !ok || parent == 0 {
				break
			}
			if seen[parent] {
				return fmt.Errorf("backup collection tree contains a cycle")
			}
			seen[parent] = true
			current = parent
			if depth >= maxImportDepth {
				return fmt.Errorf("backup collection tree is too deep")
			}
		}
	}
	return nil
}

func int64Field(m map[string]any, key string) int64 {
	switch v := m[key].(type) {
	case float64:
		return int64(v)
	case int64:
		return v
	case json.Number:
		n, _ := v.Int64()
		return n
	}
	return 0
}

func parseJSONArray(items []any, parent *importNode) {
	for _, raw := range items {
		if m, ok := raw.(map[string]any); ok {
			parseJSONNode(m, parent)
		}
	}
}

func parseJSONNode(m map[string]any, parent *importNode) {
	if _, hasFolders := m["folders"]; hasFolders {
		n := &importNode{Title: stringField(m, "title"), Folders: []*importNode{}, Bookmarks: []importBookmark{}}
		if n.Title == "" {
			n.Title = "Imported"
		}
		parent.Folders = append(parent.Folders, n)
		if arr, ok := m["folders"].([]any); ok {
			parseJSONArray(arr, n)
		}
		if arr, ok := m["bookmarks"].([]any); ok {
			parseJSONBookmarks(arr, n)
		}
		return
	}
	if _, hasBookmarks := m["bookmarks"]; hasBookmarks {
		n := &importNode{Title: stringField(m, "title"), Folders: []*importNode{}, Bookmarks: []importBookmark{}}
		if n.Title == "" {
			n.Title = "Imported"
		}
		parent.Folders = append(parent.Folders, n)
		if arr, ok := m["bookmarks"].([]any); ok {
			parseJSONBookmarks(arr, n)
		}
		return
	}
	parseJSONBookmarks([]any{m}, parent)
}

func parseJSONBookmarks(arr []any, parent *importNode) {
	for _, raw := range arr {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if b, ok := parseJSONBookmark(m); ok {
			parent.Bookmarks = append(parent.Bookmarks, b)
		}
	}
}

func parseJSONBookmark(m map[string]any) (importBookmark, bool) {
	link := stringField(m, "link")
	if link == "" {
		link = stringField(m, "url")
	}
	if !validImportLink(link) {
		return importBookmark{}, false
	}
	b := importBookmark{
		Link: link, Title: stringField(m, "title"), Excerpt: stringField(m, "excerpt"),
		Note: stringField(m, "note"), Cover: stringField(m, "cover"),
		Important: boolField(m, "important"), Broken: boolField(m, "broken"),
		Type: stringField(m, "type"),
	}
	if raw, ok := m["media"].([]any); ok {
		for _, one := range raw {
			if media, ok := one.(map[string]any); ok {
				item := domain.Media{Link: stringField(media, "link"), Type: stringField(media, "type")}
				if v, ok := media["width"].(float64); ok {
					item.Width = int(v)
				}
				if v, ok := media["height"].(float64); ok {
					item.Height = int(v)
				}
				if item.Link != "" {
					b.Media = append(b.Media, item)
				}
			}
		}
	}
	if file, ok := m["file"].(map[string]any); ok {
		f := &domain.File{Name: stringField(file, "name"), Type: stringField(file, "type"), Key: stringField(file, "key")}
		if v, ok := file["size"].(float64); ok {
			f.Size = int64(v)
		}
		if f.Name != "" || f.Key != "" {
			b.File = f
		}
	}
	if reminder, ok := m["reminder"].(map[string]any); ok {
		if date := normalizeImportTime(stringField(reminder, "date")); date != "" {
			if parsed, err := time.Parse(time.RFC3339Nano, date); err == nil {
				b.Reminder = &domain.Reminder{Date: &domain.Time{Time: parsed}}
			} else if parsed, err := time.Parse(time.RFC3339, date); err == nil {
				b.Reminder = &domain.Reminder{Date: &domain.Time{Time: parsed}}
			}
		}
	}
	if order, ok := m["order"].(float64); ok {
		b.Order = order
	}
	// Items that were in Trash keep that state so a restore is faithful; the
	// collection itself is dropped because Trash is per account.
	b.Trashed = int64Field(m, "collectionId") == -99
	b.TrashedFrom = int64Field(m, "trashedFrom")
	if b.Excerpt == "" && b.Note != "" && stringField(m, "excerpt") == "" {
		// Backwards compatibility with JSON exports that used "note" for
		// the description field.
		b.Excerpt, b.Note = b.Note, ""
	}
	if tags, ok := m["tags"].([]any); ok {
		for _, t := range tags {
			if s, ok := t.(string); ok {
				b.Tags = append(b.Tags, s)
			}
		}
	}
	if h, ok := m["highlights"].([]any); ok {
		b.Highlights = h
	}
	b.Created = normalizeImportTime(stringField(m, "created"))
	b.LastUpdate = normalizeImportTime(stringField(m, "lastUpdate"))
	return b, true
}

func parseImportTXT(data []byte) (*importNode, error) {
	root := &importNode{Title: "Imported", Folders: []*importNode{}, Bookmarks: []importBookmark{}}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if !validImportLink(line) {
			continue
		}
		root.Bookmarks = append(root.Bookmarks, importBookmark{Link: line, Title: line})
	}
	if len(root.Bookmarks) == 0 {
		return nil, fmt.Errorf("no links")
	}
	return root, nil
}

func parseENEX(data []byte) (*importNode, error) {
	type enex struct {
		Notes []struct {
			Title   string `xml:"title"`
			Content string `xml:"content"`
		} `xml:"note"`
	}
	var e enex
	if err := xml.Unmarshal(data, &e); err != nil {
		return nil, err
	}
	root := &importNode{Title: "Imported", Folders: []*importNode{}, Bookmarks: []importBookmark{}}
	re := regexp.MustCompile(`(?i)href="([^"]+)"`)
	for _, n := range e.Notes {
		for _, m := range re.FindAllStringSubmatch(n.Content, -1) {
			if validImportLink(m[1]) {
				root.Bookmarks = append(root.Bookmarks, importBookmark{Link: m[1], Title: n.Title})
			}
		}
	}
	if len(root.Bookmarks) == 0 {
		return nil, fmt.Errorf("no links")
	}
	return root, nil
}

func collectImportCounts(n *importNode, c *importCounts) {
	collectImportCountsDepth(n, c, 0)
}

func collectImportCountsDepth(n *importNode, c *importCounts, depth int) {
	if n == nil || depth > maxImportDepth {
		return
	}
	c.Folders++
	c.Bookmarks += len(n.Bookmarks)
	tags := map[string]bool{}
	for _, b := range n.Bookmarks {
		for _, t := range b.Tags {
			tags[strings.ToLower(t)] = true
		}
		c.Highlights += len(b.Highlights)
	}
	c.Tags += len(tags)
	for _, f := range n.Folders {
		collectImportCountsDepth(f, c, depth+1)
	}
}

func validImportLink(link string) bool {
	link = strings.TrimSpace(link)
	if link == "" {
		return false
	}
	_, err := platform.NormalizeURL(link)
	return err == nil
}

func normalizeImportTime(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if t, err := domain.ParseTime(raw); err == nil {
		return t.UTC().Format("2006-01-02T15:04:05.000Z")
	}
	return ""
}

func stringField(m map[string]any, key string) string {
	if v, ok := m[key].(string); ok {
		return v
	}
	return ""
}

func boolField(m map[string]any, key string) bool {
	if v, ok := m[key].(bool); ok {
		return v
	}
	return false
}

func unixToRFC(raw string) string {
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return ""
	}
	if len(raw) >= 13 {
		return time.UnixMilli(n).UTC().Format("2006-01-02T15:04:05.000Z")
	}
	return time.Unix(n, 0).UTC().Format("2006-01-02T15:04:05.000Z")
}

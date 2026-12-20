package store

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/boond-dev/server/internal/domain"
)

func addArg(args *[]any, v any) string {
	*args = append(*args, v)
	return fmt.Sprintf("$%d", len(*args))
}

var placeholderRe = regexp.MustCompile(`\$(\d+)`)

// likeEscaper escapes the wildcards of a LIKE pattern so user input is matched
// literally (the pattern always uses ESCAPE '\').
var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

func escapeLike(s string) string { return likeEscaper.Replace(s) }

// numberPlaceholders converts the ? placeholders emitted by buildSearch into
// positional $N placeholders that follow the placeholders already present.
func numberPlaceholders(sql string, args []any) (string, []any) {
	max := 0
	for _, m := range placeholderRe.FindAllStringSubmatch(sql, -1) {
		if n, err := strconv.Atoi(m[1]); err == nil && n > max {
			max = n
		}
	}
	for i := 0; i < len(args); i++ {
		sql = strings.Replace(sql, "?", fmt.Sprintf("$%d", max+i+1), 1)
	}
	return sql, args
}

func orderClause(sort string) string {
	switch sort {
	case "created":
		return "r.created_at ASC, r.id ASC"
	case "-lastUpdate":
		return "r.updated_at DESC, r.id DESC"
	case "lastUpdate":
		return "r.updated_at ASC, r.id ASC"
	case "title":
		return "lower(r.title) ASC, r.id ASC"
	case "-title":
		return "lower(r.title) DESC, r.id DESC"
	case "domain":
		return "r.domain ASC, r.id ASC"
	case "-domain":
		return "r.domain DESC, r.id DESC"
	case "sort":
		return "r.order_index ASC, r.id ASC"
	case "-sort":
		return "r.order_index DESC, r.id DESC"
	case "score":
		return "r.created_at DESC, r.id DESC"
	default:
		return "r.created_at DESC, r.id DESC"
	}
}

func unquoteSearchValue(value string) string {
	if len(value) >= 2 && value[0] == '"' && value[len(value)-1] == '"' {
		return value[1 : len(value)-1]
	}
	return value
}

func substringPattern(value string) string {
	return "%" + escapeLike(unquoteSearchValue(strings.TrimSpace(value))) + "%"
}

func buildSearch(raw string) (string, []any, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "TRUE", nil, nil
	}
	if len(raw) > 2000 {
		return "", nil, domain.Validation("search", "query too long")
	}
	terms := splitSearchTerms(raw)
	var clauses []string
	var args []any
	orMode := false
	for _, term := range terms {
		if strings.EqualFold(term, "match:OR") || strings.EqualFold(term, "match:or") {
			orMode = true
			continue
		}
		negate := false
		if strings.HasPrefix(term, "-") && len(term) > 1 {
			negate = true
			term = term[1:]
		}
		term = unquoteSearchValue(term)
		if term == "" {
			continue
		}
		var clause string
		var a []any
		lower := strings.ToLower(term)
		switch {
		case strings.HasPrefix(term, "#"):
			name := unquoteSearchValue(strings.TrimPrefix(term, "#"))
			clause = `EXISTS (SELECT 1 FROM raindrop_tags rt JOIN tags t ON t.id=rt.tag_id
				WHERE rt.raindrop_id=r.id AND t.name = ?)`
			a = append(a, name)
		case strings.HasPrefix(lower, "type:"):
			clause = "r.type = ?"
			a = append(a, unquoteSearchValue(strings.TrimSpace(term[5:])))
		case lower == "important:true":
			clause = "r.important = TRUE"
		case lower == "notag:true":
			clause = "NOT EXISTS (SELECT 1 FROM raindrop_tags rt WHERE rt.raindrop_id=r.id)"
		case lower == "broken:true":
			clause = "r.broken = TRUE"
		case lower == "duplicate:true":
			clause = "r.duplicate_of IS NOT NULL"
		case lower == "file:true":
			clause = "r.file_json IS NOT NULL"
		case lower == "note:true":
			clause = "r.note <> ''"
		case strings.HasPrefix(lower, "cache.status:"):
			clause = "r.cache_status = ?"
			a = append(a, unquoteSearchValue(strings.TrimSpace(term[13:])))
		case strings.HasPrefix(lower, "title:"):
			clause = `r.title ILIKE ? ESCAPE '\'`
			a = append(a, substringPattern(term[6:]))
		case strings.HasPrefix(lower, "excerpt:"):
			clause = `r.excerpt ILIKE ? ESCAPE '\'`
			a = append(a, substringPattern(term[8:]))
		case strings.HasPrefix(lower, "note:"):
			clause = `r.note ILIKE ? ESCAPE '\'`
			a = append(a, substringPattern(term[5:]))
		case strings.HasPrefix(lower, "link:"):
			clause = `r.link ILIKE ? ESCAPE '\'`
			a = append(a, substringPattern(term[5:]))
		case strings.HasPrefix(lower, "domain:"):
			clause = "r.domain = ?"
			a = append(a, unquoteSearchValue(strings.TrimSpace(term[7:])))
		case strings.HasPrefix(lower, "created:"):
			c, v, err := dateClause("r.created_at", term[8:])
			if err != nil {
				return "", nil, domain.Validation("search", err.Error())
			}
			clause = c
			a = append(a, v...)
		case strings.HasPrefix(lower, "lastupdate:"):
			c, v, err := dateClause("r.updated_at", term[11:])
			if err != nil {
				return "", nil, domain.Validation("search", err.Error())
			}
			clause = c
			a = append(a, v...)
		default:
			// A word searches the full-text index first (which the GIN index on
			// r.search_vector can serve) and falls back to a substring match so
			// partial words ("wikipedia" -> "en.wikipedia.org/x") still hit.
			// The previous leading-wildcard ILIKE across four columns could never
			// use an index and scanned every row of the collection.
			like := "%" + escapeLike(term) + "%"
			clause = `(r.search_vector @@ websearch_to_tsquery('simple', ?) OR r.title ILIKE ? ESCAPE '\' OR ` +
				`r.excerpt ILIKE ? ESCAPE '\' OR r.note ILIKE ? ESCAPE '\' OR ` +
				`r.link ILIKE ? ESCAPE '\' OR r.domain ILIKE ? ESCAPE '\')`
			a = append(a, term, like, like, like, like, like)
		}
		if negate {
			clause = "NOT (" + clause + ")"
		}
		clauses = append(clauses, clause)
		args = append(args, a...)
	}
	if len(clauses) == 0 {
		return "TRUE", nil, nil
	}
	joiner := " AND "
	if orMode {
		joiner = " OR "
	}
	return "(" + strings.Join(clauses, joiner) + ")", args, nil
}

func splitSearchTerms(s string) []string {
	var out []string
	var cur strings.Builder
	inQuote := false
	for _, r := range s {
		switch r {
		case '"':
			inQuote = !inQuote
			cur.WriteRune(r)
		case ' ', '\t', '\n':
			if inQuote {
				cur.WriteRune(r)
			} else if cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
			}
		default:
			cur.WriteRune(r)
		}
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

func dateClause(column, raw string) (string, []any, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil, fmt.Errorf("empty date")
	}
	op := "="
	if strings.HasPrefix(raw, ">=") || strings.HasPrefix(raw, "<=") {
		op = raw[:2]
		raw = raw[2:]
	} else if strings.HasPrefix(raw, ">") || strings.HasPrefix(raw, "<") {
		op = raw[:1]
		raw = raw[1:]
	}
	layouts := []string{"2006-01-02", "2006-01", "2006"}
	var start time.Time
	var err error
	for _, l := range layouts {
		if start, err = time.Parse(l, raw); err == nil {
			break
		}
	}
	if err != nil {
		return "", nil, fmt.Errorf("invalid date %q", raw)
	}
	var end time.Time
	switch len(raw) {
	case 4:
		end = start.AddDate(1, 0, 0)
	case 7:
		end = start.AddDate(0, 1, 0)
	default:
		end = start.AddDate(0, 0, 1)
	}
	switch op {
	case ">":
		return column + " >= ?", []any{end}, nil
	case ">=":
		return column + " >= ?", []any{start}, nil
	case "<":
		return column + " < ?", []any{start}, nil
	case "<=":
		return column + " < ?", []any{end}, nil
	default:
		return column + " >= ? AND " + column + " < ?", []any{start, end}, nil
	}
}

func ptrString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func ptrBool(p *bool) bool {
	if p == nil {
		return false
	}
	return *p
}

func nullInt64(n int64) any {
	if n <= 0 {
		return nil
	}
	return n
}

func ptrInt64(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}

func reminderTime(r *domain.Reminder) any {
	if r == nil || r.Date == nil || r.Date.IsZero() {
		return nil
	}
	return r.Date.Time
}

func validateRaindropValues(title, excerpt, note string, tags []string) error {
	if len([]rune(title)) > 1000 {
		return domain.Validation("title", "title is too long")
	}
	if len([]rune(excerpt)) > 10000 {
		return domain.Validation("excerpt", "excerpt is too long")
	}
	if len([]rune(note)) > 10000 {
		return domain.Validation("note", "note is too long")
	}
	if len(tags) > 100 {
		return domain.Validation("tags", "too many tags")
	}
	for _, t := range tags {
		if len([]rune(t)) > 100 {
			return domain.Validation("tags", "tag is too long")
		}
	}
	return nil
}

func validRaindropType(t string) bool {
	switch t {
	case "link", "article", "image", "video", "document", "audio", "book":
		return true
	}
	return false
}

func containsString(list []string, v string) bool {
	for _, s := range list {
		if strings.EqualFold(s, v) {
			return true
		}
	}
	return false
}

func colorOr(p *string) string {
	if p == nil || *p == "" {
		return "yellow"
	}
	return *p
}

func jsonOrNull(raw []byte) any {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	return raw
}

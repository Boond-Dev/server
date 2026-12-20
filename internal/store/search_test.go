package store

import (
	"strings"
	"testing"
	"time"
)

func TestSearchPeriodBoundary(t *testing.T) {
	for _, tc := range []struct{ query, clause, end string }{
		{"created:>2024-02", "(r.created_at >= ?)", "2024-03-01"},
		{"lastUpdate:<=2024-02", "(r.updated_at < ?)", "2024-03-01"},
		{"created:>2024-02-29", "(r.created_at >= ?)", "2024-03-01"},
		{"lastUpdate:<=2024", "(r.updated_at < ?)", "2025-01-01"},
	} {
		end, err := time.Parse("2006-01-02", tc.end)
		if err != nil {
			t.Fatal(err)
		}
		sql, args, err := buildSearch(tc.query)
		if err != nil || sql != tc.clause || len(args) != 1 || args[0] != end {
			t.Errorf("%s: got %q %v %v", tc.query, sql, args, err)
		}
	}
}

func TestSearchQuotedValues(t *testing.T) {
	for _, tc := range []struct{ query, want string }{
		{`#"two words"`, "two words"},
		{`-#"two words"`, "two words"},
		{`title:"hello world"`, "%hello world%"},
		{`-note:"hello world"`, "%hello world%"},
		{`"hello world"`, "hello world"},
		{`"title:hello world"`, "%hello world%"},
		{`note:"true"`, "%true%"},
	} {
		sql, args, err := buildSearch(tc.query)
		if err != nil || len(args) == 0 || args[0] != tc.want || strings.HasPrefix(sql, "(NOT (") != strings.HasPrefix(tc.query, "-") {
			t.Errorf("%s: got %q %v %v", tc.query, sql, args, err)
		}
	}
}

func TestSearchFieldLiterals(t *testing.T) {
	for _, field := range []string{"title", "excerpt", "note", "link"} {
		sql, args, err := buildSearch(field + `:100%_a\b`)
		if err != nil || len(args) != 1 || args[0] != `%100\%\_a\\b%` || !strings.Contains(sql, `ILIKE ? ESCAPE '\'`) {
			t.Errorf("%s: got %q %v %v", field, sql, args, err)
		}
	}
}

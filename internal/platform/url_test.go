package platform

import (
	"net/url"
	"strings"
	"testing"
)

func TestNormalizeURLCollides(t *testing.T) {
	a, err := NormalizeURL("http://www.Example.com/a/?utm_source=x#frag")
	if err != nil {
		t.Fatal(err)
	}
	b, err := NormalizeURL("https://example.com/a")
	if err != nil {
		t.Fatal(err)
	}
	if a.DuplicateKey != b.DuplicateKey {
		t.Fatalf("keys differ: %q vs %q", a.DuplicateKey, b.DuplicateKey)
	}
	if a.Domain != "example.com" {
		t.Fatalf("domain=%q", a.Domain)
	}
}

func TestNormalizeURLKeepsPathCase(t *testing.T) {
	a, _ := NormalizeURL("https://example.com/A")
	b, _ := NormalizeURL("https://example.com/a")
	if a.DuplicateKey == b.DuplicateKey {
		t.Fatal("path case must be significant")
	}
}

func TestNormalizeURLRejectsBadScheme(t *testing.T) {
	if _, err := NormalizeURL("ftp://example.com/a"); err == nil {
		t.Fatal("expected error")
	}
	if _, err := NormalizeURL(""); err == nil {
		t.Fatal("expected error")
	}
}

func TestSlugify(t *testing.T) {
	cases := map[string]string{
		"Hello World": "hello-world",
		"  !!!  ":     "collection",
		"a/b_c.d":     "a-b-c-d",
	}
	for in, want := range cases {
		if got := Slugify(in); got != want {
			t.Errorf("Slugify(%q)=%q want %q", in, got, want)
		}
	}
}

func TestNormalizeURLKeepsIPv6Brackets(t *testing.T) {
	for _, raw := range []string{"https://[::1]/x", "http://[2001:db8::1]:8080/x", "https://[::1]:443/"} {
		norm, err := NormalizeURL(raw)
		if err != nil {
			t.Fatalf("%s: %v", raw, err)
		}
		if _, err := url.Parse(norm.Link); err != nil {
			t.Fatalf("%s produced unparseable link %q: %v", raw, norm.Link, err)
		}
		if _, err := url.Parse(norm.DuplicateKey); err != nil {
			t.Fatalf("%s produced unparseable key %q: %v", raw, norm.DuplicateKey, err)
		}
		if !strings.Contains(norm.Link, "[") || !strings.Contains(norm.Link, "]") {
			t.Fatalf("%s lost IPv6 brackets: %q", raw, norm.Link)
		}
	}
}

package httpapi

import (
	"bytes"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/boond-dev/server/internal/config"
	"github.com/boond-dev/server/internal/store"
)

func TestPublicReadabilityAndEmbedPager(t *testing.T) {
	current, _ := url.Parse("https://example.org/p/user/slug/share?search=one+two&sort=title&page=2")
	for _, page := range []int{1, 3} {
		u, err := url.Parse(publicPagerURL("/p/user/slug", current, page, true))
		if err != nil || u.Query().Get("embed") != "1" || u.Query().Get("search") != "one two" || u.Query().Get("sort") != "title" || u.Query().Get("page") == "2" {
			t.Fatalf("bad embedded navigation %v %v", u, err)
		}
	}
	if strings.Contains(publicPagerURL("/p/user/slug", current, 1, false), "embed=") {
		t.Fatal("normal pager enabled embed mode")
	}
	var out bytes.Buffer
	p := publicPage{Data: &store.PublicCollectionData{Color: "#ffffff", Items: []store.PublicItem{{Link: "https://example.org/" + strings.Repeat("a", 300)}}}}
	if err := publicTemplate.Execute(&out, p); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"overflow-wrap:anywhere", "a{color:var(--fg)", "prefers-color-scheme:dark", strings.Repeat("a", 300)} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q", want)
		}
	}
}

func TestSampleSecureCookieDefaults(t *testing.T) {
	sample, err := os.ReadFile("../../.env.example")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(sample), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "BOOND_SECURE_COOKIES=") {
			t.Fatal("sample overrides scheme inference")
		}
	}
	t.Setenv("BOOND_STORAGE_PATH", t.TempDir())
	t.Setenv("BOOND_SECURE_COOKIES", "")
	t.Setenv("BOOND_COOKIE_SAMESITE", "lax")
	for _, tc := range []struct {
		public, api string
		secure      bool
	}{
		{"http://localhost:8080", "http://localhost:8080", false},
		{"https://public.example", "https://api.example", true},
		{"http://localhost:8080", "https://api.example", true},
	} {
		t.Setenv("BOOND_PUBLIC_URL", tc.public)
		t.Setenv("BOOND_API_URL", tc.api)
		cfg, err := config.Load()
		if err != nil {
			t.Fatal(err)
		}
		s := testServer(t)
		s.cfg.SecureCookies = cfg.SecureCookies
		w := httptest.NewRecorder()
		s.writeSessionCookie(w, "session")
		if c := w.Result().Cookies(); len(c) != 1 || c[0].Secure != tc.secure || !c[0].HttpOnly {
			t.Fatalf("cookie flags %v", c)
		}
		w = httptest.NewRecorder()
		s.Handler().ServeHTTP(w, httptest.NewRequest("GET", "/healthz", nil))
		if (w.Header().Get("Strict-Transport-Security") != "") != tc.secure {
			t.Errorf("HSTS mismatch for %s", tc.api)
		}
	}
}

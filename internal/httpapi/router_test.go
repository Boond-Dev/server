package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/boond-dev/server/internal/config"
	"github.com/boond-dev/server/internal/icons"
	"github.com/boond-dev/server/internal/store"
)

func testServer(t *testing.T) *Server {
	t.Helper()
	public, _ := url.Parse("http://localhost:8080")
	cfg := config.Config{
		PublicURL: public, APIURL: public, AppURL: public, MediaURL: public,
		CookieName: "boond_session", AllowedOrigins: []string{"http://localhost:8080"},
		MaxBodyBytes: 32 << 20, RateLimitPerMin: 1000, CSRFRequireClient: true,
	}
	return New(cfg, &store.Store{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
}

func TestHealth(t *testing.T) {
	s := testServer(t)
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestAuthConfig(t *testing.T) {
	s := testServer(t)
	req := httptest.NewRequest(http.MethodGet, "/v1/auth/config", nil)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["signup"] == "" || body["signupEnabled"] == nil || body["inviteRequired"] == nil {
		t.Fatalf("auth config=%+v", body)
	}

	s.cfg.SignupMode = "invite"
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["inviteRequired"] != true || body["signupEnabled"] != true {
		t.Fatalf("invite auth config=%+v", body)
	}
}

func TestRoutesRequireAuth(t *testing.T) {
	s := testServer(t)
	paths := []string{
		"/v1/user", "/v1/user/stats", "/v1/collections", "/v1/collections/all",
		"/v1/collection/1000001", "/v1/raindrops/0", "/v1/raindrop/1000000001",
		"/v1/tags", "/v1/tags/0", "/v1/filters/0", "/rest/v1/user",
		"/v1/highlights", "/v1/highlights/1000001",
		"/v1/backup/0123456789abcdef01234567.html", "/v1/backups",
		"/v1/oauth/connections", "/v1/collection/1000001/lastAction",
	}
	for _, path := range paths {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s: status=%d body=%s", path, rec.Code, rec.Body.String())
		}
	}
}

func TestAdminLoginPage(t *testing.T) {
	s := testServer(t)
	req := httptest.NewRequest(http.MethodGet, "/admin", nil)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Admin console") {
		t.Fatalf("admin page status=%d body=%s", rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest(http.MethodGet, "/admin/api/users", nil)
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("admin api status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestRenderRequiresConfiguration(t *testing.T) {
	s := testServer(t)
	req := httptest.NewRequest(http.MethodGet, "/render?url=https%3A%2F%2Fexample.com", nil)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("render status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestCORSMatrix(t *testing.T) {
	s := testServer(t)
	s.cfg.AllowedOrigins = append(s.cfg.AllowedOrigins, "https://app.example", "chrome-extension://*", "moz-extension://*")
	handler := s.Handler()
	for _, tc := range []struct {
		name, origin string
		allowed      bool
	}{
		{"web", "https://app.example", true},
		{"chrome", "chrome-extension://abcdefghijklmnop", true},
		{"firefox", "moz-extension://11111111-1111-1111-1111-111111111111", true},
		{"unlisted", "https://other.example", false},
		{"no origin", "", false},
	} {
		for _, method := range []string{http.MethodGet, http.MethodOptions} {
			t.Run(tc.name+"/"+method, func(t *testing.T) {
				req := httptest.NewRequest(method, "/v1/auth/config", nil)
				if tc.origin != "" {
					req.Header.Set("Origin", tc.origin)
				}
				if method == http.MethodOptions {
					req.Header.Set("Access-Control-Request-Method", http.MethodGet)
				}
				rec := httptest.NewRecorder()
				handler.ServeHTTP(rec, req)
				want := ""
				if tc.allowed {
					want = tc.origin
					if rec.Code < 200 || rec.Code >= 300 {
						t.Fatalf("status = %d", rec.Code)
					}
				}
				if got := rec.Header().Get("Access-Control-Allow-Origin"); got != want {
					t.Errorf("allowed origin = %q, want %q", got, want)
				}
			})
		}
	}
}

func TestExtensionOriginsAllowed(t *testing.T) {
	s := testServer(t)
	s.cfg.AllowedOrigins = append(s.cfg.AllowedOrigins, "chrome-extension://*", "moz-extension://*")
	for _, origin := range []string{
		"chrome-extension://abcdefghijklmnop",
		"moz-extension://11111111-1111-1111-1111-111111111111",
	} {
		if !s.originAllowed(origin) {
			t.Fatalf("extension origin rejected: %s", origin)
		}
		req := httptest.NewRequest(http.MethodOptions, "/v1/raindrop/1", nil)
		req.Header.Set("Origin", origin)
		req.Header.Set("Access-Control-Request-Method", "DELETE")
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusNoContent || rec.Header().Get("Access-Control-Allow-Origin") != origin {
			t.Fatalf("preflight %s: status=%d headers=%v", origin, rec.Code, rec.Header())
		}
	}
	if s.originAllowed("https://evil.example") {
		t.Fatal("unlisted website origin accepted")
	}
}

func TestCoversArePublic(t *testing.T) {
	s := testServer(t)
	for _, path := range []string{"/v1/collections/covers", "/v1/collections/covers/"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Icons8 Flat Color") {
			t.Fatalf("%s: status=%d body=%s", path, rec.Code, rec.Body.String())
		}
	}
}

func TestIcons8CoverAsset(t *testing.T) {
	s := testServer(t)
	req := httptest.NewRequest(http.MethodGet, "/v1/collections/covers?q=bookmark", nil)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "i8-bookmark") ||
		!strings.Contains(rec.Body.String(), "/v1/icons/cover/i8/i8-bookmark") {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, "/v1/collections/covers?q=home", nil)
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "/v1/icons/cover/bx/") {
		t.Fatalf("remote cover URL status=%d body=%s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, "/v1/icons/cover/i8/i8-bookmark", nil)
	req.Header.Set("Origin", "http://localhost:8080")
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/svg+xml" ||
		rec.Header().Get("Cross-Origin-Resource-Policy") != "cross-origin" ||
		rec.Header().Get("Access-Control-Allow-Origin") != "http://localhost:8080" ||
		!strings.Contains(rec.Body.String(), "<svg") {
		t.Fatalf("asset status=%d type=%q corp=%q cors=%q body=%s", rec.Code,
			rec.Header().Get("Content-Type"), rec.Header().Get("Cross-Origin-Resource-Policy"),
			rec.Header().Get("Access-Control-Allow-Origin"), rec.Body.String())
	}
}

func TestRemoteIconURL(t *testing.T) {
	groups, err := icons.Search("home", 60)
	if err != nil {
		t.Fatal(err)
	}
	var box *icons.Icon
	for gi := range groups {
		for ii := range groups[gi].Icons {
			if groups[gi].Icons[ii].Pack == "bx" {
				box = &groups[gi].Icons[ii]
			}
		}
	}
	if box == nil {
		t.Fatal("Boxicons home not found")
	}
	remote, ok := icons.RemoteURL("bx", box.Key)
	if !ok || !strings.HasPrefix(remote, "https://cdn.jsdelivr.net/npm/boxicons@") ||
		!strings.HasSuffix(remote, ".svg") {
		t.Fatalf("remote=%q ok=%v", remote, ok)
	}
	if _, ok := icons.RemoteURL("fa", box.Key); ok {
		t.Fatal("remote URL lookup ignored pack")
	}
}

func TestAIRejected(t *testing.T) {
	s := testServer(t)
	req := httptest.NewRequest(http.MethodPost, "/rest/v2/ai/mcp", nil)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestAPIDocs(t *testing.T) {
	s := testServer(t)

	req := httptest.NewRequest(http.MethodGet, "/openapi.json", nil)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("openapi status=%d body=%s", rec.Code, rec.Body.String())
	}
	var spec map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &spec); err != nil {
		t.Fatal(err)
	}
	if spec["openapi"] == nil || spec["paths"] == nil {
		t.Fatalf("openapi document=%v", spec)
	}

	req = httptest.NewRequest(http.MethodGet, "/docs", nil)
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Boond API") {
		t.Fatalf("docs status=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Content-Security-Policy") == "" {
		t.Fatal("docs missing CSP")
	}
}

func TestBoondFavicon(t *testing.T) {
	s := testServer(t)
	for _, path := range []string{"/favicon.ico", "/favicon.svg"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || rec.Body.Len() == 0 {
			t.Fatalf("%s status=%d body=%s", path, rec.Code, rec.Body.String())
		}
		if rec.Header().Get("Content-Type") == "" {
			t.Fatalf("%s missing content type", path)
		}
	}
}

func TestExtensionCSRF(t *testing.T) {
	s := testServer(t)
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })

	req := httptest.NewRequest(http.MethodPost, "/v1/collection", nil)
	req = req.WithContext(context.WithValue(req.Context(), cookieKey, true))
	req.Header.Set("Origin", "chrome-extension://abcdefghijklmnop")
	req.Header.Set("X-Boond-Client", "extension")
	rec := httptest.NewRecorder()
	s.csrf(next).ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("extension csrf status=%d body=%s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodPost, "/v1/collection", nil)
	req = req.WithContext(context.WithValue(req.Context(), cookieKey, true))
	req.Header.Set("Origin", "https://evil.example")
	req.Header.Set("X-Boond-Client", "extension")
	rec = httptest.NewRecorder()
	s.csrf(next).ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("cross-site csrf status=%d", rec.Code)
	}
}

func TestCSRFNativeClients(t *testing.T) {
	s := testServer(t)
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})

	cases := []struct {
		name, origin, sfs, client string
		want                      int
	}{
		{"headerless native rejected by default", "", "", "", http.StatusForbidden},
		{"android marker", "", "", "android", http.StatusNoContent},
		{"ios marker", "", "", "ios", http.StatusNoContent},
		{"browser same-origin", "", "same-origin", "", http.StatusNoContent},
		{"allowed origin", "http://localhost:8080", "", "", http.StatusNoContent},
		{"cross-site fetch", "", "cross-site", "", http.StatusForbidden},
		{"null origin", "null", "", "", http.StatusForbidden},
		{"evil origin", "https://evil.example", "", "", http.StatusForbidden},
	}

	for _, tc := range cases {
		req := httptest.NewRequest(http.MethodPost, "/v1/collection", nil)
		req = req.WithContext(context.WithValue(req.Context(), cookieKey, true))
		if tc.origin != "" {
			req.Header.Set("Origin", tc.origin)
		}
		if tc.sfs != "" {
			req.Header.Set("Sec-Fetch-Site", tc.sfs)
		}
		if tc.client != "" {
			req.Header.Set("X-Boond-Client", tc.client)
		}
		rec := httptest.NewRecorder()
		s.csrf(next).ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Errorf("%s: status=%d want=%d body=%s", tc.name, rec.Code, tc.want, rec.Body.String())
		}
	}
}

func TestCSRFNativeLegacyOptOut(t *testing.T) {
	s := testServer(t)
	s.cfg.CSRFRequireClient = false
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	req := httptest.NewRequest(http.MethodPost, "/v1/collection", nil)
	req = req.WithContext(context.WithValue(req.Context(), cookieKey, true))
	rec := httptest.NewRecorder()
	s.csrf(next).ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("legacy headerless status=%d body=%s", rec.Code, rec.Body.String())
	}
}

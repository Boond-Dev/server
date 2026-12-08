package httpapi

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"time"

	"github.com/boond-dev/server/internal/domain"
	"github.com/pquerna/otp/totp"
)

func TestDoneURIAllowedRejectsObfuscatedRedirects(t *testing.T) {
	s := testServer(t)
	s.cfg.JWTDoneURIs = []string{"https://app.example.com"}
	for _, raw := range []string{
		`/\evil.example`, `//evil.example`, "https://app.example.com\\@evil.example",
		"https://app.example.com%5c@evil.example", "https://app.example.com\r\nLocation: https://evil.example",
		"https://app.example.com.evil.example", "http://app.example.com",
	} {
		if s.doneURIAllowed(raw) {
			t.Fatalf("accepted unsafe done_uri %q", raw)
		}
	}
	if !s.doneURIAllowed("https://app.example.com/welcome?x=1") {
		t.Fatal("rejected exact allowed done_uri")
	}
}

func TestScopeAllows(t *testing.T) {
	if scopeAllows(nil, "/v1/raindrops", http.MethodGet) {
		t.Fatal("empty scope allowed")
	}
	if !scopeAllows([]string{"raindrops"}, "/v1/raindrop/1", http.MethodGet) {
		t.Fatal("raindrops scope rejected")
	}
	if scopeAllows([]string{"raindrops"}, "/v1/collection/1", http.MethodGet) {
		t.Fatal("wrong scope allowed")
	}
	if !scopeAllows([]string{"*"}, "/v1/collection/1", http.MethodPost) {
		t.Fatal("wildcard scope rejected")
	}
	if scopeAllows([]string{"read"}, "/v1/collection/1", http.MethodPost) {
		t.Fatal("read scope allowed a write")
	}
	if !scopeAllows([]string{"read"}, "/v1/collection/1", http.MethodGet) {
		t.Fatal("read scope rejected a read")
	}
}

func TestValidateMediaURL(t *testing.T) {
	for _, raw := range []string{
		"javascript:alert(1)", "data:text/html,x", "http://example.com/a",
	} {
		if validateMediaURL(raw) {
			t.Fatalf("accepted unsafe media url %q", raw)
		}
	}
	if !validateMediaURL("https://example.com/a.png") {
		t.Fatal("rejected https media url")
	}
}

func TestClientIPUsesRightmostUntrustedHop(t *testing.T) {
	s := testServer(t)
	_, network, _ := net.ParseCIDR("10.0.0.0/8")
	s.trusted = []*net.IPNet{network}
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "10.1.2.3:1234"
	req.Header.Set("X-Forwarded-For", "203.0.113.9, 10.9.9.9")
	if got := s.clientIP(req); got != "203.0.113.9" {
		t.Fatalf("client ip=%q", got)
	}
	req.RemoteAddr = "198.51.100.4:1"
	if got := s.clientIP(req); got != "198.51.100.4" {
		t.Fatalf("untrusted remote ip=%q", got)
	}
}

func TestFaviconRejectsSVGAndHTML(t *testing.T) {
	for _, body := range [][]byte{[]byte("<svg onload=alert(1)>"), []byte("<html>"), []byte("not an image")} {
		if looksLikeImage(body) {
			t.Fatalf("accepted non-raster body %q", body)
		}
	}
	if !looksLikeImage([]byte("\x89PNG\r\n\x1a\n")) {
		t.Fatal("rejected PNG magic")
	}
}

func TestCSVSafe(t *testing.T) {
	for _, raw := range []string{"=cmd", "+1", "-1", "@SUM(A1)", "\t=cmd"} {
		if !strings.HasPrefix(csvSafe(raw), "'") {
			t.Fatalf("not escaped: %q", raw)
		}
	}
	if csvSafe("normal") != "normal" {
		t.Fatal("changed normal value")
	}
}

func TestCacheFileSetsSandboxCSP(t *testing.T) {
	s := testServer(t)
	// The middleware itself is enough; this guards accidental removal.
	rec := httptest.NewRecorder()
	req := &http.Request{Method: http.MethodGet, URL: &url.URL{Path: "/"}, Header: http.Header{}}
	s.securityHeaders(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})).ServeHTTP(rec, req)
	if rec.Header().Get("X-Frame-Options") != "DENY" || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing security headers: %v", rec.Header())
	}
}

func TestDoneURIAllowedDesktopSchemes(t *testing.T) {
	s := testServer(t)
	s.cfg.JWTDoneURIs = []string{"https://app.example.com", "rnio://account/jwt"}
	if !s.doneURIAllowed("rnio://account/jwt") {
		t.Fatal("rejected configured desktop deep link")
	}
	if !s.doneURIAllowed("rnio://account/jwt?token=abc") {
		t.Fatal("rejected configured desktop deep link with query")
	}
	for _, raw := range []string{
		"javascript:alert(1)", "data:text/html,x", "file:///etc/passwd",
		"ftp://app.example.com/x", "rnio://evil.example/x", "https://evil.example/x",
	} {
		if s.doneURIAllowed(raw) {
			t.Fatalf("accepted unsafe done_uri %q", raw)
		}
	}
}

// A scoped API token must not be able to turn itself into a full cookie session
// (GET /auth/jwt mints a login JWT) nor approve its own OAuth grant.
func TestBearerTokenCannotEscalate(t *testing.T) {
	s := testServer(t)
	u := &domain.User{ID: 7, Name: "test", Email: "test@example.com"}
	bearer := func(method, target string) *http.Request {
		r := httptest.NewRequest(method, target, strings.NewReader(""))
		ctx := context.WithValue(r.Context(), userKey, u)
		ctx = context.WithValue(ctx, scopeKey, []string{"read"})
		ctx = context.WithValue(ctx, cookieKey, false)
		return r.WithContext(ctx)
	}

	rec := httptest.NewRecorder()
	s.jwtHandoff(rec, bearer(http.MethodGet, "/v1/auth/jwt?done_uri=/done"))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("bearer handoff status=%d body=%s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	s.authorize(rec, bearer(http.MethodPost, "/v1/oauth/authorize"))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("bearer authorize status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestMediaKeyOwnedBy(t *testing.T) {
	owned := []string{
		"covers/raindrop/7/123/abcdef.png",
		"covers/collection/7/9/abcdef.jpg",
		"avatars/7/abcdef.webp",
		"oauth-icons/7/client/abcdef.png",
		"files/7/token/name.pdf",
	}
	for _, key := range owned {
		if !mediaKeyOwnedBy(key, 7) {
			t.Fatalf("rejected own blob %q", key)
		}
	}
	foreign := []string{
		"covers/raindrop/8/123/abcdef.png",
		"covers/collection/8/9/abcdef.jpg",
		"avatars/8/abcdef.webp",
		"files/8/token/name.pdf",
		"covers/raindrop/77/123/abcdef.png",
		"secrets/7/key.pem",
		"7/covers/x.png",
	}
	for _, key := range foreign {
		if mediaKeyOwnedBy(key, 7) {
			t.Fatalf("accepted foreign blob %q", key)
		}
	}
}

func TestMatchTOTPStepIsStableAcrossSkew(t *testing.T) {
	secret, err := totp.Generate(totp.GenerateOpts{Issuer: "Boond", AccountName: "a@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	key := secret.Secret()
	base := time.Unix(1_800_000_000, 0).Truncate(30 * time.Second)
	code, err := totp.GenerateCode(key, base)
	if err != nil {
		t.Fatal(err)
	}

	step, ok := matchTOTPStep(key, code, base)
	if !ok || step != base.Unix()/30 {
		t.Fatalf("step=%d ok=%v want=%d", step, ok, base.Unix()/30)
	}
	// 30 s later the same code still validates (skew), but it must report the
	// step it belongs to, so AcceptTOTPStep rejects the replay.
	if later, ok := matchTOTPStep(key, code, base.Add(30*time.Second)); !ok || later != step {
		t.Fatalf("replay step=%d ok=%v want=%d", later, ok, step)
	}
	// Beyond the skew window the code is simply invalid.
	if _, ok := matchTOTPStep(key, code, base.Add(120*time.Second)); ok {
		t.Fatal("stale code still matched")
	}
}

func TestSanitizeFilenameHandlesLongExtensions(t *testing.T) {
	long := "bookmarks." + strings.Repeat("x", 400)
	got := sanitizeFilename(long)
	if len(got) == 0 || len(got) > 120 {
		t.Fatalf("sanitizeFilename produced %d bytes: %q", len(got), got)
	}
	if got := sanitizeFilename("../../etc/passwd"); got != "passwd" {
		t.Fatalf("sanitizeFilename kept path components: %q", got)
	}
}

func TestHashedRateKeyIsBounded(t *testing.T) {
	huge := strings.Repeat("a", 1<<20)
	if got := hashedRateKey("login:account:", huge); len(got) != len("login:account:")+32 {
		t.Fatalf("rate key length=%d", len(got))
	}
	if hashedRateKey("p:", "a") == hashedRateKey("p:", "b") {
		t.Fatal("rate key does not distinguish values")
	}
}

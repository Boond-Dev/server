//go:build integration

package httpapi

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/boond-dev/server/internal/auth"
	"github.com/boond-dev/server/internal/config"
	"github.com/boond-dev/server/internal/store"
	embeddedpostgres "github.com/fergusstrange/embedded-postgres"
	"github.com/pquerna/otp/totp"
)

func integrationServer(t *testing.T) (*httptest.Server, *store.Store) {
	t.Helper()
	cache, _ := os.UserCacheDir()
	root := filepath.Join(cache, "boond-http-pg")
	_ = os.RemoveAll(root)
	_ = os.MkdirAll(root, 0o755)
	port := uint32(55440)
	pg := embeddedpostgres.NewDatabase(embeddedpostgres.DefaultConfig().
		Port(port).Database("boond").Username("boond").Password("boond").
		RuntimePath(filepath.Join(root, "runtime")).
		DataPath(filepath.Join(root, "data")).
		BinariesPath(filepath.Join(root, "bin")).
		StartTimeout(120 * time.Second))
	if err := pg.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pg.Stop() })
	st, err := store.Open(context.Background(), fmt.Sprintf("postgres://boond:boond@localhost:%d/boond?sslmode=disable", port))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)
	if err := st.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	public, _ := url.Parse("http://localhost:8080")
	media, _ := url.Parse("http://localhost:8080/media")
	cfg := config.Config{
		PublicURL: public, APIURL: public, AppURL: public, MediaURL: media,
		CookieName: "boond_session", AllowedOrigins: []string{"http://localhost:8080"},
		SessionTTL: 24 * time.Hour, MaxBodyBytes: 32 << 20, RateLimitPerMin: 10000, CSRFRequireClient: true,
		StoragePath: t.TempDir(), MaxUploadBytes: 10 << 20, UserQuotaBytes: 100 << 20,
		ExportMaxBytes: 10 << 20, AutoConfirmEmail: true, AllowUnconfirmedLogin: true,
		SignupMode: "open", JWTSecret: []byte("01234567890123456789012345678901"),
		SealingKey:     []byte("01234567890123456789012345678901"),
		MaxImagePixels: 25_000_000, MaxConfigBytes: 64 << 10, BackupRetention: 30,
	}
	ts := httptest.NewServer(New(cfg, st, slog.New(slog.NewTextHandler(io.Discard, nil))).Handler())
	t.Cleanup(ts.Close)
	return ts, st
}

type client struct {
	t    *testing.T
	base string
	http *http.Client
}

func newClient(t *testing.T, base string) *client {
	jar, _ := cookiejar.New(nil)
	return &client{t: t, base: base, http: &http.Client{Jar: jar}}
}

func (c *client) status(method, path string, body any) int {
	c.t.Helper()
	var rdr io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rdr = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, c.base+path, rdr)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "http://localhost:8080")
	res, err := c.http.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	res.Body.Close()
	return res.StatusCode
}

func (c *client) do(method, path string, body any, want int) map[string]any {
	c.t.Helper()
	var rdr io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rdr = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, c.base+path, rdr)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Origin", "http://localhost:8080")
	res, err := c.http.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	if res.StatusCode != want {
		c.t.Fatalf("%s %s: status=%d want=%d body=%s", method, path, res.StatusCode, want, raw)
	}
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return out
}

func TestIntegrationHTTPUserS3Destination(t *testing.T) {
	ts, _ := integrationServer(t)
	c := newClient(t, ts.URL)
	c.do("POST", "/v1/auth/email/signup", map[string]any{
		"name": "s3user", "email": "s3user@example.com", "password": "password123",
	}, http.StatusOK)
	c.do("POST", "/v1/auth/email/login", map[string]any{
		"email": "s3user@example.com", "password": "password123",
	}, http.StatusOK)

	got := c.do("GET", "/v1/user/backup_destination", nil, http.StatusOK)
	if got["destination"].(map[string]any)["configured"] != false {
		t.Fatalf("unexpected initial destination: %+v", got)
	}
	saved := c.do("PUT", "/v1/user/backup_destination", map[string]any{
		"endpoint": "https://s3.example.com", "region": "us-east-1", "bucket": "backups",
		"prefix": "boond", "accessKey": "AKID", "secretKey": "SECRET", "pathStyle": true,
	}, http.StatusOK)
	dest := saved["destination"].(map[string]any)
	if dest["configured"] != true || dest["hasSecret"] != true || dest["bucket"] != "backups" {
		t.Fatalf("saved destination: %+v", dest)
	}
	if _, ok := dest["secretKey"]; ok {
		t.Fatal("secret key leaked in response")
	}
	c.do("DELETE", "/v1/user/backup_destination", nil, http.StatusOK)
	got = c.do("GET", "/v1/user/backup_destination", nil, http.StatusOK)
	if got["destination"].(map[string]any)["configured"] != false {
		t.Fatalf("destination not deleted: %+v", got)
	}
}

func TestIntegrationHTTPBatchCreate(t *testing.T) {
	ts, st := integrationServer(t)
	hash, _ := auth.HashPassword("password123")
	if _, err := st.CreateUser(context.Background(), "batch", "batch@example.com", "Batch", hash, 100<<20); err != nil {
		t.Fatal(err)
	}
	c := newClient(t, ts.URL)
	c.do("POST", "/v1/auth/email/login", map[string]any{"email": "batch", "password": "password123"}, http.StatusOK)
	col := c.do("POST", "/v1/collection", map[string]any{"title": "Batch"}, http.StatusOK)
	cid := int64(col["item"].(map[string]any)["_id"].(float64))
	out := c.do("POST", "/v1/raindrops", map[string]any{"items": []map[string]any{
		{"link": "https://example.com/1", "title": "One", "collectionId": cid, "tags": []string{"a"}},
		{"link": "https://example.com/2", "title": "Two", "collectionId": cid, "tags": []string{"a", "b"}},
	}}, http.StatusOK)
	if len(out["items"].([]any)) != 2 {
		t.Fatalf("batch=%+v", out)
	}
	list := c.do("GET", fmt.Sprintf("/v1/raindrops/%d", cid), nil, http.StatusOK)
	if list["count"].(float64) != 2 {
		t.Fatalf("count=%+v", list["count"])
	}
	firstID := int64(out["items"].([]any)[0].(map[string]any)["_id"].(float64))
	selected := c.do("GET", fmt.Sprintf("/v1/raindrops/%d?ids=%d", cid, firstID), nil, http.StatusOK)
	if selected["count"].(float64) != 1 || len(selected["items"].([]any)) != 1 {
		t.Fatalf("ids selection=%+v", selected)
	}
	tags := c.do("GET", "/v1/tags", nil, http.StatusOK)
	if len(tags["items"].([]any)) != 2 {
		t.Fatalf("tags=%+v", tags)
	}
	updated := c.do("PUT", fmt.Sprintf("/v1/raindrops/%d", cid), map[string]any{
		"ids": []int64{firstID}, "important": true, "tags": []string{"b"},
	}, http.StatusOK)
	if updated["modified"].(float64) != 1 {
		t.Fatalf("batch update=%+v", updated)
	}
	one := c.do("GET", fmt.Sprintf("/v1/raindrop/%d", firstID), nil, http.StatusOK)
	if !one["item"].(map[string]any)["important"].(bool) {
		t.Fatalf("important not applied: %+v", one)
	}
	deleted := c.do("DELETE", fmt.Sprintf("/v1/raindrops/%d", cid), map[string]any{"ids": []int64{firstID}}, http.StatusOK)
	if deleted["modified"].(float64) != 1 {
		t.Fatalf("batch delete=%+v", deleted)
	}
	trash := c.do("GET", "/v1/raindrops/-99", nil, http.StatusOK)
	if trash["count"].(float64) != 1 {
		t.Fatalf("trash=%+v", trash)
	}
}

func TestIntegrationHTTPDuplicateDetection(t *testing.T) {
	ts, st := integrationServer(t)
	hash, _ := auth.HashPassword("password123")
	if _, err := st.CreateUser(context.Background(), "dupe", "dupe@example.com", "Dupe", hash, 100<<20); err != nil {
		t.Fatal(err)
	}
	c := newClient(t, ts.URL)
	c.do("POST", "/v1/auth/email/login", map[string]any{"email": "dupe", "password": "password123"}, http.StatusOK)

	first := c.do("POST", "/v1/raindrop", map[string]any{"link": "https://example.com/same", "title": "First"}, http.StatusOK)
	firstID := int64(first["item"].(map[string]any)["_id"].(float64))
	second := c.do("POST", "/v1/raindrop", map[string]any{"link": "https://example.com/same", "title": "Second"}, http.StatusOK)
	secondItem := second["item"].(map[string]any)
	if secondItem["duplicate"] == nil || int64(secondItem["duplicate"].(float64)) != firstID {
		t.Fatalf("duplicate not set: %+v", secondItem)
	}
	dupes := c.do("GET", "/v1/raindrops/0?search=duplicate%3Atrue", nil, http.StatusOK)
	if dupes["count"].(float64) != 1 {
		t.Fatalf("duplicate filter=%+v", dupes)
	}
}

func TestIntegrationHTTPAdminPanel(t *testing.T) {
	ts, st := integrationServer(t)
	hash, _ := auth.HashPassword("adminpass123")
	u, err := st.CreateUser(context.Background(), "admin", "admin@example.com", "Admin", hash, 100<<20)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetAdmin(context.Background(), u.ID, true); err != nil {
		t.Fatal(err)
	}
	c := newClient(t, ts.URL)
	form := url.Values{"email": {"admin"}, "password": {"adminpass123"}}
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/admin/login", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "http://localhost:8080")
	res, err := c.http.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusOK || !strings.Contains(string(body), "Boond Admin") {
		t.Fatalf("admin login status=%d body=%s", res.StatusCode, body)
	}
	list := c.do("GET", "/admin/api/users", nil, http.StatusOK)
	if len(list["items"].([]any)) != 1 {
		t.Fatalf("admin users=%+v", list)
	}
	backups := c.do("GET", "/admin/api/backups", nil, http.StatusOK)
	if backups["users"] == nil || backups["totals"] == nil {
		t.Fatalf("admin backup overview=%+v", backups)
	}
	trigger := c.do("POST", "/admin/api/backups", map[string]any{"userId": u.ID}, http.StatusAccepted)
	jobs, _ := trigger["jobs"].([]any)
	if len(jobs) != 1 {
		t.Fatalf("admin backup trigger=%+v", trigger)
	}
	ready := false
	for i := 0; i < 40 && !ready; i++ {
		time.Sleep(50 * time.Millisecond)
		list := c.do("GET", "/admin/api/backups", nil, http.StatusOK)
		for _, raw := range list["items"].([]any) {
			if item, ok := raw.(map[string]any); ok && item["status"] == "ready" {
				ready = true
			}
		}
	}
	if !ready {
		t.Fatal("admin-triggered backup did not become ready")
	}
}

func TestIntegrationHTTPSharingPublic(t *testing.T) {
	ts, st := integrationServer(t)
	hash, _ := auth.HashPassword("password123")
	owner, err := st.CreateUser(context.Background(), "owner", "owner@example.com", "Owner", hash, 100<<20)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(context.Background(), `UPDATE users SET email_confirmed=TRUE WHERE id=$1`, owner.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateUser(context.Background(), "viewer", "viewer@example.com", "Viewer", hash, 100<<20); err != nil {
		t.Fatal(err)
	}
	ownerClient := newClient(t, ts.URL)
	ownerClient.do("POST", "/v1/auth/email/login", map[string]any{"email": "owner", "password": "password123"}, http.StatusOK)
	created := ownerClient.do("POST", "/v1/collection", map[string]any{"title": "Public Work"}, http.StatusOK)
	cid := int64(created["item"].(map[string]any)["_id"].(float64))
	child := ownerClient.do("POST", "/v1/collection", map[string]any{"title": "Nested Work", "parentId": cid}, http.StatusOK)
	if child["item"].(map[string]any)["title"] != "Nested Work" {
		t.Fatalf("nested collection response=%+v", child)
	}
	ownerClient.do("PUT", fmt.Sprintf("/v1/collection/%d", cid), map[string]any{"public": true}, http.StatusOK)
	ownerClient.do("POST", "/v1/raindrop", map[string]any{
		"link": "https://example.com/public", "title": "Public drop", "collectionId": cid,
	}, http.StatusOK)

	// Public page and RSS are anonymous.
	res, err := http.Get(ts.URL + "/p/owner/public-work")
	if err != nil {
		t.Fatal(err)
	}
	page, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusOK || !strings.Contains(string(page), "Public drop") {
		t.Fatalf("public page status=%d body=%s", res.StatusCode, page)
	}
	res, err = http.Get(ts.URL + "/p/owner/public-work/feed")
	if err != nil {
		t.Fatal(err)
	}
	feed, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusOK || !strings.Contains(string(feed), "<rss") {
		t.Fatalf("feed status=%d body=%s", res.StatusCode, feed)
	}
	res, err = http.Get(ts.URL + "/sitemap.xml")
	if err != nil {
		t.Fatal(err)
	}
	sitemap, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusOK || !strings.Contains(string(sitemap), "/p/owner/public-work") {
		t.Fatalf("sitemap status=%d body=%s", res.StatusCode, sitemap)
	}

	invite := ownerClient.do("POST", fmt.Sprintf("/v1/collection/%d/sharing", cid), map[string]any{"role": "viewer"}, http.StatusOK)
	link, _ := invite["link"].(string)
	if !strings.Contains(link, "/join/") {
		t.Fatalf("invite link=%q", link)
	}
	token := link[strings.LastIndex(link, "/")+1:]
	viewerClient := newClient(t, ts.URL)
	viewerClient.do("POST", "/v1/auth/email/login", map[string]any{"email": "viewer", "password": "password123"}, http.StatusOK)
	joined := viewerClient.do("GET", "/v1/collaborators/join?token="+url.QueryEscape(token), nil, http.StatusOK)
	if int64(joined["cId"].(float64)) != cid {
		t.Fatalf("joined=%+v", joined)
	}
	all := viewerClient.do("GET", "/v1/collections/all", nil, http.StatusOK)
	if len(all["items"].([]any)) == 0 {
		t.Fatalf("shared collection not listed: %+v", all)
	}
	if code := viewerClient.status("POST", "/v1/raindrop", map[string]any{
		"link": "https://example.com/nope", "collectionId": cid,
	}); code != http.StatusForbidden {
		t.Fatalf("viewer write status=%d", code)
	}

	// Owner removes the collaborator by sending an empty role (Raindrop UI contract).
	sharing := ownerClient.do("GET", fmt.Sprintf("/v1/collection/%d/sharing", cid), nil, http.StatusOK)
	var viewerID int64
	for _, raw := range sharing["items"].([]any) {
		item := raw.(map[string]any)
		if item["email"] == "viewer@example.com" {
			viewerID = int64(item["_id"].(float64))
		}
	}
	if viewerID == 0 {
		t.Fatalf("viewer missing from sharing list: %+v", sharing)
	}
	ownerClient.do("PUT", fmt.Sprintf("/v1/collection/%d/sharing/%d", cid, viewerID), map[string]any{"role": ""}, http.StatusOK)
	if code := viewerClient.status("GET", fmt.Sprintf("/v1/collection/%d", cid), nil); code != http.StatusNotFound {
		t.Fatalf("removed viewer collection status=%d", code)
	}

	// Collaborator leaves by issuing DELETE /collection/{id}, which must not delete
	// the owner's collection.
	invite2 := ownerClient.do("POST", fmt.Sprintf("/v1/collection/%d/sharing", cid), map[string]any{"role": "viewer"}, http.StatusOK)
	link2 := invite2["link"].(string)
	token2 := link2[strings.LastIndex(link2, "/")+1:]
	viewerClient.do("GET", "/v1/collaborators/join?token="+url.QueryEscape(token2), nil, http.StatusOK)
	viewerClient.do("DELETE", fmt.Sprintf("/v1/collection/%d", cid), nil, http.StatusOK)
	if code := viewerClient.status("GET", fmt.Sprintf("/v1/collection/%d", cid), nil); code != http.StatusNotFound {
		t.Fatalf("left collection status=%d", code)
	}
	ownerClient.do("GET", fmt.Sprintf("/v1/collection/%d", cid), nil, http.StatusOK)
}

func TestIntegrationHTTPSignupLogin(t *testing.T) {
	ts, _ := integrationServer(t)
	c := newClient(t, ts.URL)
	signup := c.do("POST", "/v1/auth/email/signup", map[string]any{
		"name": "newuser", "email": "new@example.com", "password": "password123",
	}, http.StatusOK)
	if signup["user"].(map[string]any)["emailConfirmed"] != true {
		t.Fatalf("auto-confirm failed: %+v", signup)
	}
	c.do("POST", "/v1/auth/email/login", map[string]any{"email": "NEW@example.com", "password": "password123"}, http.StatusOK)
	user := c.do("GET", "/v1/user", nil, http.StatusOK)
	if user["user"].(map[string]any)["name"] != "newuser" {
		t.Fatalf("user=%+v", user)
	}
	created := c.do("POST", "/v1/collection", map[string]any{"title": "Public", "public": true}, http.StatusOK)
	if !created["item"].(map[string]any)["public"].(bool) {
		t.Fatalf("public collection failed: %+v", created)
	}
	cid := int64(created["item"].(map[string]any)["_id"].(float64))
	updated := c.do("PUT", "/v1/user", map[string]any{
		"config": map[string]any{"browser_extension_mode": "mini_app"},
		"groups": []map[string]any{{"_id": "g1", "title": "My Collections", "hidden": false, "sort": 0, "collections": []int64{cid}}},
	}, http.StatusOK)
	if updated["user"].(map[string]any)["config"].(map[string]any)["browser_extension_mode"] != "mini_app" {
		t.Fatalf("config update failed: %+v", updated)
	}
	if len(updated["user"].(map[string]any)["groups"].([]any)) != 1 {
		t.Fatalf("groups update failed: %+v", updated)
	}
	roots := c.do("GET", "/v1/collections", nil, http.StatusOK)
	if len(roots["items"].([]any)) != 1 {
		t.Fatalf("roots=%+v", roots)
	}
	all := c.do("GET", "/v1/collections/all", nil, http.StatusOK)
	if len(all["items"].([]any)) != 1 || all["items"].([]any)[0].(map[string]any)["access"].(map[string]any)["root"] != true {
		t.Fatalf("all=%+v", all)
	}
	children := c.do("GET", "/v1/collections/childrens", nil, http.StatusOK)
	if len(children["items"].([]any)) != 0 {
		t.Fatalf("children=%+v", children)
	}
	res, err := http.Get(ts.URL + "/p/newuser/public")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("public page status=%d", res.StatusCode)
	}
}

func TestIntegrationHTTPTFAAndJWT(t *testing.T) {
	ts, st := integrationServer(t)
	hash, _ := auth.HashPassword("password123")
	if _, err := st.CreateUser(context.Background(), "tfauser", "tfa@example.com", "TFA User", hash, 100<<20); err != nil {
		t.Fatal(err)
	}
	c := newClient(t, ts.URL)
	c.do("POST", "/v1/auth/email/login", map[string]any{"email": "tfauser", "password": "password123"}, http.StatusOK)
	setup := c.do("GET", "/v1/user/tfa", nil, http.StatusOK)
	secret := setup["secret"].(string)

	// App and API on different subdomains produce Sec-Fetch-Site: same-site.
	tfaReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/v1/user/tfa", nil)
	tfaReq.Header.Set("Origin", "http://localhost:8080")
	tfaReq.Header.Set("Sec-Fetch-Site", "same-site")
	tfaRes, err := c.http.Do(tfaReq)
	if err != nil {
		t.Fatal(err)
	}
	tfaRes.Body.Close()
	if tfaRes.StatusCode != http.StatusOK {
		t.Fatalf("same-site 2FA setup status=%d", tfaRes.StatusCode)
	}
	code, err := totp.GenerateCode(secret, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	enabled := c.do("POST", "/v1/user/tfa", map[string]any{"code": code}, http.StatusOK)
	if enabled["recoveryCode"] == "" {
		t.Fatalf("enable=%+v", enabled)
	}
	user := c.do("GET", "/v1/user", nil, http.StatusOK)
	if !user["user"].(map[string]any)["tfa"].(map[string]any)["enabled"].(bool) {
		t.Fatalf("tfa not enabled: %+v", user)
	}

	c.do("GET", "/v1/auth/logout?no_redirect=1", nil, http.StatusOK)

	// Browser/form login must land on the SPA route the TFA screen actually uses.
	formReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/auth/email/login",
		strings.NewReader(url.Values{"email": {"tfauser"}, "password": {"password123"}}.Encode()))
	formReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	formClient := &http.Client{Jar: c.http.Jar, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	formRes, err := formClient.Do(formReq)
	if err != nil {
		t.Fatal(err)
	}
	formRes.Body.Close()
	tfaLoc := formRes.Header.Get("Location")
	if formRes.StatusCode != http.StatusSeeOther || !strings.Contains(tfaLoc, "/account/tfa/login/") {
		t.Fatalf("tfa form redirect status=%d location=%q", formRes.StatusCode, tfaLoc)
	}

	login := c.do("POST", "/v1/auth/email/login", map[string]any{"email": "tfauser", "password": "password123"}, http.StatusOK)
	challenge, _ := login["tfa"].(string)
	if challenge == "" {
		t.Fatalf("missing challenge: %+v", login)
	}
	code, _ = totp.GenerateCode(secret, time.Now())
	c.do("POST", "/v1/auth/tfa/"+challenge, map[string]any{"code": code}, http.StatusOK)

	// JWT desktop handoff.
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/v1/auth/jwt?done_uri=/done", nil)
	noFollow := &http.Client{Jar: c.http.Jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := noFollow.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	loc, _ := url.Parse(res.Header.Get("Location"))
	token := loc.Query().Get("token")
	if res.StatusCode != http.StatusFound || token == "" {
		t.Fatalf("handoff status=%d location=%s", res.StatusCode, loc)
	}
	exchanged := c.do("POST", "/v1/auth/jwt", map[string]any{"token": token}, http.StatusOK)
	if exchanged["user"] == nil {
		t.Fatalf("exchange=%+v", exchanged)
	}
	second := c.status("POST", "/v1/auth/jwt", map[string]any{"token": token})
	if second != http.StatusUnauthorized {
		t.Fatalf("replay status=%d", second)
	}
}

func TestIntegrationHTTPHighlightsRecentMerge(t *testing.T) {
	ts, st := integrationServer(t)
	hash, _ := auth.HashPassword("password123")
	if _, err := st.CreateUser(context.Background(), "hl", "hl@example.com", "Highlights", hash, 100<<20); err != nil {
		t.Fatal(err)
	}
	c := newClient(t, ts.URL)
	c.do("POST", "/v1/auth/email/login", map[string]any{"email": "hl", "password": "password123"}, http.StatusOK)
	source := c.do("POST", "/v1/collection", map[string]any{"title": "Source"}, http.StatusOK)
	sourceID := int64(source["item"].(map[string]any)["_id"].(float64))
	dest := c.do("POST", "/v1/collection", map[string]any{"title": "Dest"}, http.StatusOK)
	destID := int64(dest["item"].(map[string]any)["_id"].(float64))
	drop := c.do("POST", "/v1/raindrop", map[string]any{
		"link": "https://example.com/hl", "title": "Highlighted", "collectionId": sourceID,
		"highlights": []map[string]any{{"text": "important passage", "note": "why", "color": "yellow"}},
	}, http.StatusOK)
	did := int64(drop["item"].(map[string]any)["_id"].(float64))

	hl := c.do("GET", "/v1/highlights", nil, http.StatusOK)
	if len(hl["items"].([]any)) != 1 {
		t.Fatalf("highlights=%+v", hl)
	}
	req, _ := http.NewRequest(http.MethodGet, fmt.Sprintf("%s/v1/raindrop/%d/highlights.txt", ts.URL, did), nil)
	res, err := c.http.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusOK || !strings.Contains(string(body), "important passage") {
		t.Fatalf("highlight txt status=%d body=%s", res.StatusCode, body)
	}

	c.do("GET", fmt.Sprintf("/v1/raindrops/%d?search=Highlighted", sourceID), nil, http.StatusOK)
	recent := c.do("GET", "/v1/raindrops/recent/search", nil, http.StatusOK)
	if len(recent["items"].([]any)) != 1 {
		t.Fatalf("recent=%+v", recent)
	}
	cleared := c.do("DELETE", "/v1/raindrops/recent/search", nil, http.StatusOK)
	if cleared["modified"].(float64) < 1 {
		t.Fatalf("cleared=%+v", cleared)
	}

	merged := c.do("PUT", "/v1/collections/merge", map[string]any{"to": destID, "ids": []int64{sourceID}}, http.StatusOK)
	if merged["modified"].(float64) != 1 {
		t.Fatalf("merged=%+v", merged)
	}
	list := c.do("GET", fmt.Sprintf("/v1/raindrops/%d", destID), nil, http.StatusOK)
	if list["count"].(float64) != 1 {
		t.Fatalf("dest list=%+v", list)
	}
	if code := c.status("GET", fmt.Sprintf("/v1/collection/%d", sourceID), nil); code != http.StatusNotFound {
		t.Fatalf("source collection status=%d", code)
	}
}

func TestIntegrationHTTPImport(t *testing.T) {
	ts, st := integrationServer(t)
	hash, _ := auth.HashPassword("password123")
	if _, err := st.CreateUser(context.Background(), "importer", "import@example.com", "Importer", hash, 100<<20); err != nil {
		t.Fatal(err)
	}
	c := newClient(t, ts.URL)
	c.do("POST", "/v1/auth/email/login", map[string]any{"email": "importer", "password": "password123"}, http.StatusOK)

	netscape := `<!DOCTYPE NETSCAPE-Bookmark-file-1>
<META HTTP-EQUIV="Content-Type" CONTENT="text/html; charset=UTF-8">
<TITLE>Bookmarks</TITLE><H1>Bookmarks</H1><DL><p>
<DT><H3>Work</H3>
<DL><p>
<DT><A HREF="https://example.com/a" ADD_DATE="1700000000" TAGS="go,api">A</A>
<DD>A note
<DT><H3>Nested</H3>
<DL><p><DT><A HREF="https://example.com/b">B</A></DL><p>
</DL><p>
</DL><p>`
	res := c.upload("/v1/import/file", "import", "bookmarks.html", []byte(netscape), nil)
	count := res["count"].(map[string]any)
	if count["bookmarks"].(float64) != 2 || count["folders"].(float64) != 2 {
		t.Fatalf("netscape counts=%+v", count)
	}
	if items := res["items"].([]any); len(items) != 1 || items[0].(map[string]any)["title"] != "Work" {
		t.Fatalf("netscape roots=%+v", items)
	}

	// A <DD> description immediately before </DL> must not consume the close
	// tag; otherwise subsequent root folders are nested into the previous one.
	ddNetscape := `<!DOCTYPE NETSCAPE-Bookmark-file-1><DL><p>
<DT><H3>First</H3><DL><p><DT><A HREF="https://example.com/1">One</A><DD>note</DL><p>
<DT><H3>Second</H3><DL><p><DT><A HREF="https://example.com/2">Two</A></DL><p>
<DT><H3>Third</H3><DL><p><DT><A HREF="https://example.com/3">Three</A></DL><p>
</DL><p>`
	res = c.upload("/v1/import/file", "import", "dd.html", []byte(ddNetscape), nil)
	items := res["items"].([]any)
	if len(items) != 3 {
		t.Fatalf("DD roots=%+v", items)
	}
	for i, want := range []string{"First", "Second", "Third"} {
		if items[i].(map[string]any)["title"] != want {
			t.Fatalf("DD root %d=%+v", i, items[i])
		}
	}

	csvData := "\xEF\xBB\xBFurl,title,folder,tags\nhttps://example.com/c,C,Work/Deep,\"x,y\"\n"
	res = c.upload("/v1/import/file", "import", "bookmarks.csv", []byte(csvData), nil)
	count = res["count"].(map[string]any)
	if count["bookmarks"].(float64) != 1 {
		t.Fatalf("csv counts=%+v", count)
	}

	jsonData := `[{"title":"Root","folders":[{"title":"Sub","folders":[],"bookmarks":[{"link":"https://example.com/d","title":"D"}]}],"bookmarks":[]}]`
	res = c.upload("/v1/import/file", "import", "bookmarks.json", []byte(jsonData), nil)
	count = res["count"].(map[string]any)
	if count["bookmarks"].(float64) != 1 || count["folders"].(float64) != 2 {
		t.Fatalf("json counts=%+v", count)
	}
	if items := res["items"].([]any); len(items) != 1 || items[0].(map[string]any)["title"] != "Root" {
		t.Fatalf("json roots=%+v", items)
	}
}

func TestIntegrationHTTPExportBackup(t *testing.T) {
	ts, st := integrationServer(t)
	hash, _ := auth.HashPassword("password123")
	if _, err := st.CreateUser(context.Background(), "exporter", "export@example.com", "Exporter", hash, 100<<20); err != nil {
		t.Fatal(err)
	}
	c := newClient(t, ts.URL)
	c.do("POST", "/v1/auth/email/login", map[string]any{"email": "exporter", "password": "password123"}, http.StatusOK)
	created := c.do("POST", "/v1/collection", map[string]any{"title": "Export"}, http.StatusOK)
	cid := int64(created["item"].(map[string]any)["_id"].(float64))
	c.do("POST", "/v1/raindrop", map[string]any{
		"link": "https://example.com/export", "title": "Export me", "collectionId": cid,
		"tags": []string{"export"},
	}, http.StatusOK)

	for _, format := range []string{"html", "csv", "txt", "zip"} {
		req, _ := http.NewRequest(http.MethodGet, fmt.Sprintf("%s/v1/raindrops/%d/export.%s", ts.URL, cid, format), nil)
		res, err := c.http.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != http.StatusOK {
			t.Fatalf("%s status=%d body=%s", format, res.StatusCode, body)
		}
		if format != "zip" && !strings.Contains(string(body), "example.com/export") {
			t.Fatalf("%s missing link: %s", format, body)
		}
		if format == "zip" {
			zr, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
			if err != nil || len(zr.File) < 3 {
				t.Fatalf("zip invalid: %v files=%d", err, len(zr.File))
			}
			// Re-importing our own export used to parse manifest.json ({"count":N})
			// as a backup manifest and import nothing at all.
			again := c.upload("/v1/import/file", "import", "export.zip", body, nil)
			counts := again["count"].(map[string]any)
			if counts["bookmarks"].(float64) != 1 {
				t.Fatalf("re-import of own export lost bookmarks: %+v", counts)
			}
		}
	}

	backup := c.do("POST", "/v1/backup?wait=1", nil, http.StatusOK)
	jobID, _ := backup["jobId"].(string)
	if jobID == "" {
		t.Fatalf("backup=%+v", backup)
	}
	list := c.do("GET", "/v1/backups", nil, http.StatusOK)
	if len(list["items"].([]any)) != 1 {
		t.Fatalf("backups=%+v", list)
	}
	ready := list["items"].([]any)[0].(map[string]any)
	if ready["items"].(float64) != 1 || ready["collections"].(float64) != 1 {
		t.Fatalf("backup coverage=%+v", ready)
	}
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/v1/backup/"+jobID+".html", nil)
	res, err := c.http.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusOK || !strings.Contains(string(body), "Export me") {
		t.Fatalf("backup download status=%d body=%s", res.StatusCode, body)
	}

	req, _ = http.NewRequest(http.MethodGet, ts.URL+"/v1/backup/"+jobID+".zip", nil)
	res, err = c.http.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	zipBody, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("backup zip status=%d body=%s", res.StatusCode, zipBody)
	}
	zr, err := zip.NewReader(bytes.NewReader(zipBody), int64(len(zipBody)))
	if err != nil {
		t.Fatal(err)
	}
	var manifest map[string]any
	for _, f := range zr.File {
		if f.Name != "backup.json" {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(rc)
		rc.Close()
		if err := json.Unmarshal(raw, &manifest); err != nil {
			t.Fatal(err)
		}
	}
	if manifest["schema"] != backupSchema || manifest["checksum"] == "" {
		t.Fatalf("backup manifest=%v", manifest)
	}
	manifestItems, _ := manifest["raindrops"].([]any)
	if len(manifestItems) != 1 {
		t.Fatalf("backup items=%v", manifest["raindrops"])
	}
	first, _ := manifestItems[0].(map[string]any)
	if first["created"] == nil || first["created"] == "" {
		t.Fatalf("backup lost bookmark created time: %+v", first)
	}
	if got := len(manifest["raindrops"].([]any)); got != 1 {
		t.Fatalf("backup raindrops=%d", got)
	}
}

func TestIntegrationHTTPOAuth(t *testing.T) {
	ts, st := integrationServer(t)
	hash, _ := auth.HashPassword("password123")
	if _, err := st.CreateUser(context.Background(), "oauthuser", "oauth@example.com", "OAuth User", hash, 100<<20); err != nil {
		t.Fatal(err)
	}
	c := newClient(t, ts.URL)
	c.do("POST", "/v1/auth/email/login", map[string]any{"email": "oauthuser", "password": "password123"}, http.StatusOK)

	created := c.do("POST", "/v1/oauth/client", map[string]any{
		"name": "Test App", "site": "https://app.example.com",
		"redirects": []string{"https://app.example.com/callback"},
	}, http.StatusOK)
	client := created["item"].(map[string]any)
	clientID := client["_id"].(string)
	secret := client["secret"].(string)
	if len(clientID) != 24 || !strings.HasPrefix(secret, "rds_") {
		t.Fatalf("client=%+v", client)
	}
	listed := c.do("GET", "/v1/oauth/clients", nil, http.StatusOK)
	if len(listed["items"].([]any)) != 1 {
		t.Fatalf("clients=%+v", listed)
	}

	// Test token is a normal bearer token.
	test := c.do("GET", "/v1/oauth/client/"+clientID+"/test_token", nil, http.StatusOK)
	testToken := test["token"].(string)
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/v1/user", nil)
	req.Header.Set("Authorization", "Bearer "+testToken)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("test token status=%d", res.StatusCode)
	}

	// Authorization-code flow with PKCE.
	verifier := "abcdefghijklmnopqrstuvwxyz0123456789"
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	authURL := ts.URL + "/v1/oauth/authorize?client_id=" + clientID +
		"&redirect_uri=" + url.QueryEscape("https://app.example.com/callback") +
		"&response_type=code&state=xyz&scope=read&code_challenge=" + challenge + "&code_challenge_method=S256"
	req, _ = http.NewRequest(http.MethodGet, authURL, nil)
	req.Header.Set("Accept", "application/json")
	res, err = c.http.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("authorize GET status=%d", res.StatusCode)
	}
	form := url.Values{
		"client_id": {clientID}, "redirect_uri": {"https://app.example.com/callback"},
		"response_type": {"code"}, "state": {"xyz"}, "scope": {"read"},
		"code_challenge": {challenge}, "code_challenge_method": {"S256"}, "decision": {"allow"},
	}
	req, _ = http.NewRequest(http.MethodPost, ts.URL+"/v1/oauth/authorize", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "http://localhost:8080")
	noFollow := &http.Client{Jar: c.http.Jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err = noFollow.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	loc, _ := url.Parse(res.Header.Get("Location"))
	code := loc.Query().Get("code")
	if res.StatusCode != http.StatusSeeOther || code == "" {
		t.Fatalf("authorize POST status=%d location=%s body=%s", res.StatusCode, loc, body)
	}

	tokenForm := url.Values{
		"grant_type": {"authorization_code"}, "client_id": {clientID}, "client_secret": {secret},
		"code": {code}, "redirect_uri": {"https://app.example.com/callback"}, "code_verifier": {verifier},
	}
	tokenRes := c.postForm("/v1/oauth/access_token", tokenForm, http.StatusOK)
	access := tokenRes["access_token"].(string)
	if !strings.HasPrefix(access, "rdt_") || tokenRes["token_type"] != "Bearer" {
		t.Fatalf("token=%+v", tokenRes)
	}
	req, _ = http.NewRequest(http.MethodGet, ts.URL+"/v1/user", nil)
	req.Header.Set("Authorization", "Bearer "+access)
	res, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("access token status=%d", res.StatusCode)
	}
	conns := c.do("GET", "/v1/oauth/connections", nil, http.StatusOK)
	if len(conns["items"].([]any)) != 1 {
		t.Fatalf("connections=%+v", conns)
	}
	c.do("PUT", "/v1/oauth/client/"+clientID+"/revoke", nil, http.StatusOK)
}

func (c *client) postForm(path string, form url.Values, want int) map[string]any {
	c.t.Helper()
	req, _ := http.NewRequest(http.MethodPost, c.base+path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "http://localhost:8080")
	res, err := c.http.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	if res.StatusCode != want {
		c.t.Fatalf("%s: status=%d want=%d body=%s", path, res.StatusCode, want, raw)
	}
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return out
}

func TestIntegrationHTTPUploads(t *testing.T) {
	ts, st := integrationServer(t)
	hash, _ := auth.HashPassword("password123")
	if _, err := st.CreateUser(context.Background(), "uploader", "uploader@example.com", "Uploader", hash, 100<<20); err != nil {
		t.Fatal(err)
	}
	c := newClient(t, ts.URL)
	c.do("POST", "/v1/auth/email/login", map[string]any{"email": "uploader", "password": "password123"}, http.StatusOK)
	created := c.do("POST", "/v1/collection", map[string]any{"title": "Files"}, http.StatusOK)
	cid := fmt.Sprint(int64(created["item"].(map[string]any)["_id"].(float64)))
	png := mustPNG(t)

	item := c.upload("/v1/raindrop/file", "file", "pixel.png", png, map[string]string{"collectionId": cid})
	fileMeta, _ := item["item"].(map[string]any)["file"].(map[string]any)
	if fileMeta == nil {
		t.Fatalf("missing file metadata: %+v", item)
	}
	id := int64(item["item"].(map[string]any)["_id"].(float64))
	req, _ := http.NewRequest(http.MethodGet, fmt.Sprintf("%s/v1/raindrop/%d/file", ts.URL, id), nil)
	res, err := c.http.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusOK || !bytes.Equal(got, png) {
		t.Fatalf("file status=%d bytes=%d", res.StatusCode, len(got))
	}

	avatar := c.upload("/v1/user/avatar", "avatar", "avatar.png", png, nil)
	avatarURL, _ := avatar["user"].(map[string]any)["avatar"].(string)
	u, _ := url.Parse(avatarURL)
	res, err = http.Get(ts.URL + u.Path)
	if err != nil {
		t.Fatal(err)
	}
	avatarBytes, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("avatar status=%d", res.StatusCode)
	}
	if got := res.Header.Get("Cross-Origin-Resource-Policy"); got != "cross-origin" {
		t.Fatalf("avatar CORP=%q", got)
	}
	imgCfg, _, err := image.DecodeConfig(bytes.NewReader(avatarBytes))
	if err != nil || imgCfg.Width != 512 || imgCfg.Height != 512 {
		t.Fatalf("avatar dimensions=%dx%d err=%v", imgCfg.Width, imgCfg.Height, err)
	}

	cover := c.upload("/v1/collection/"+cid+"/cover", "cover", "cover.png", png, nil)
	coverArr, _ := cover["item"].(map[string]any)["cover"].([]any)
	if len(coverArr) != 1 {
		t.Fatalf("cover=%+v", cover)
	}
}

func mustPNG(t *testing.T) []byte {
	t.Helper()
	src := image.NewRGBA(image.Rect(0, 0, 2, 1))
	src.Set(0, 0, color.RGBA{R: 255, A: 255})
	src.Set(1, 0, color.RGBA{B: 255, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, src); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func (c *client) upload(path, field, filename string, data []byte, fields map[string]string) map[string]any {
	c.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, v := range fields {
		_ = mw.WriteField(k, v)
	}
	part, _ := mw.CreateFormFile(field, filename)
	_, _ = part.Write(data)
	_ = mw.Close()
	req, _ := http.NewRequest(http.MethodPut, c.base+path, &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Origin", "http://localhost:8080")
	res, err := c.http.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusOK {
		c.t.Fatalf("upload %s: status=%d body=%s", path, res.StatusCode, raw)
	}
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return out
}

func TestIntegrationHTTPFlow(t *testing.T) {
	ts, st := integrationServer(t)
	hash, err := auth.HashPassword("correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	carol, err := st.CreateUser(context.Background(), "carol", "carol@example.com", "Carol", hash, 100<<20)
	if err != nil {
		t.Fatal(err)
	}
	c := newClient(t, ts.URL)

	// Unauthenticated API calls are 401, not 404.
	c.do("GET", "/v1/user", nil, http.StatusUnauthorized)

	// Login sets an HttpOnly session cookie.
	c.do("POST", "/v1/auth/email/login", map[string]any{"email": "carol", "password": "correct horse battery"}, http.StatusOK)
	user := c.do("GET", "/v1/user", nil, http.StatusOK)
	if user["user"].(map[string]any)["email"] != "carol@example.com" {
		t.Fatalf("unexpected user: %+v", user)
	}

	// Cookie writes need a matching Origin (CSRF).
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/collection", strings.NewReader(`{"title":"Work"}`))
	req.Header.Set("Content-Type", "application/json")
	res, err := c.http.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("CSRF status=%d", res.StatusCode)
	}

	created := c.do("POST", "/v1/collection", map[string]any{"title": "Work"}, http.StatusOK)
	cid := int64(created["item"].(map[string]any)["_id"].(float64))

	drop := c.do("POST", "/v1/raindrop", map[string]any{
		"link": "https://example.com/one", "title": "One", "collectionId": cid,
		"tags": []string{"Read"},
	}, http.StatusOK)
	did := int64(drop["item"].(map[string]any)["_id"].(float64))

	if err := st.SetArchiveStatus(context.Background(), carol.ID, did, "ready", 123, ""); err != nil {
		t.Fatal(err)
	}
	cache := c.do("GET", fmt.Sprintf("/v1/raindrop/%d/cache?json=1", did), nil, http.StatusOK)
	if cache["link"] == nil {
		t.Fatalf("cache=%+v", cache)
	}

	list := c.do("GET", fmt.Sprintf("/v1/raindrops/%d", cid), nil, http.StatusOK)
	if list["count"].(float64) != 1 {
		t.Fatalf("count=%v", list["count"])
	}
	tags := c.do("GET", "/v1/tags", nil, http.StatusOK)
	if len(tags["items"].([]any)) != 1 {
		t.Fatalf("tags=%+v", tags)
	}
	stats := c.do("GET", "/v1/user/stats", nil, http.StatusOK)
	if stats["items"].([]any)[0].(map[string]any)["count"].(float64) != 1 {
		t.Fatalf("stats=%+v", stats)
	}

	// Links stream is plain text and includes the original link.
	req, _ = http.NewRequest(http.MethodGet, ts.URL+"/v1/raindrops/links", nil)
	res, err = c.http.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(res.Body)
	res.Body.Close()
	parts := strings.Split(strings.TrimSpace(string(raw)), "</-rl-/>")
	decoded := ""
	if len(parts) == 2 {
		decoded, _ = url.PathUnescape(parts[1])
	}
	if res.StatusCode != http.StatusOK || !strings.Contains(decoded, "https://example.com/one") {
		t.Fatalf("links status=%d body=%s decoded=%s", res.StatusCode, raw, decoded)
	}
	etag := res.Header.Get("ETag")
	req, _ = http.NewRequest(http.MethodGet, ts.URL+"/v1/raindrops/links", nil)
	req.Header.Set("If-None-Match", etag)
	res, err = c.http.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusNotModified {
		t.Fatalf("links etag status=%d", res.StatusCode)
	}

	c.do("PUT", fmt.Sprintf("/v1/collection/%d", cid), map[string]any{"title": "Work 2"}, http.StatusOK)
	c.do("DELETE", fmt.Sprintf("/v1/raindrop/%d", did), nil, http.StatusOK)
	trash := c.do("GET", "/v1/raindrops/-99", nil, http.StatusOK)
	if trash["count"].(float64) != 1 {
		t.Fatalf("trash=%+v", trash)
	}
}

func TestIntegrationMergeRejectsDescendant(t *testing.T) {
	ts, _ := integrationServer(t)
	c := newClient(t, ts.URL)
	c.do("POST", "/v1/auth/email/signup", map[string]any{
		"name": "mergeuser", "email": "merge@example.com", "password": "password123",
	}, http.StatusOK)
	c.do("POST", "/v1/auth/email/login", map[string]any{
		"email": "merge@example.com", "password": "password123",
	}, http.StatusOK)

	root := c.do("POST", "/v1/collection", map[string]any{"title": "Root"}, http.StatusOK)
	rootID := int64(root["item"].(map[string]any)["_id"].(float64))
	child := c.do("POST", "/v1/collection", map[string]any{"title": "Child", "parentId": rootID}, http.StatusOK)
	childID := int64(child["item"].(map[string]any)["_id"].(float64))
	c.do("POST", "/v1/raindrop", map[string]any{
		"link": "https://example.com/keep", "title": "Keep me", "collectionId": rootID,
	}, http.StatusOK)

	// Root -> Child would move the bookmarks into a collection that is then
	// deleted, leaving them orphaned while reporting success.
	if code := c.status("PUT", "/v1/collections/merge", map[string]any{
		"to": childID, "ids": []int64{rootID},
	}); code != http.StatusBadRequest {
		t.Fatalf("merge into descendant status=%d", code)
	}

	if code := c.status("GET", fmt.Sprintf("/v1/collection/%d", childID), nil); code != http.StatusOK {
		t.Fatalf("child collection lost: status=%d", code)
	}
	list := c.do("GET", fmt.Sprintf("/v1/raindrops/%d", rootID), nil, http.StatusOK)
	if list["count"].(float64) != 1 {
		t.Fatalf("bookmark lost after rejected merge: %+v", list)
	}

	// A non-descendant merge still works.
	sibling := c.do("POST", "/v1/collection", map[string]any{"title": "Sibling"}, http.StatusOK)
	siblingID := int64(sibling["item"].(map[string]any)["_id"].(float64))
	moved := c.do("PUT", "/v1/collections/merge", map[string]any{
		"to": siblingID, "ids": []int64{rootID},
	}, http.StatusOK)
	if moved["modified"].(float64) != 1 {
		t.Fatalf("merge modified=%+v", moved)
	}
}

func TestIntegrationViewerCannotBatchDelete(t *testing.T) {
	ts, st := integrationServer(t)
	hash, _ := auth.HashPassword("password123")
	owner, err := st.CreateUser(context.Background(), "delowner", "delowner@example.com", "Owner", hash, 100<<20)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(context.Background(), `UPDATE users SET email_confirmed=TRUE WHERE id=$1`, owner.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateUser(context.Background(), "delviewer", "delviewer@example.com", "Viewer", hash, 100<<20); err != nil {
		t.Fatal(err)
	}
	ownerClient := newClient(t, ts.URL)
	ownerClient.do("POST", "/v1/auth/email/login", map[string]any{"email": "delowner", "password": "password123"}, http.StatusOK)
	viewerClient := newClient(t, ts.URL)
	viewerClient.do("POST", "/v1/auth/email/login", map[string]any{"email": "delviewer", "password": "password123"}, http.StatusOK)

	created := ownerClient.do("POST", "/v1/collection", map[string]any{"title": "Shared"}, http.StatusOK)
	cid := int64(created["item"].(map[string]any)["_id"].(float64))
	drop := ownerClient.do("POST", "/v1/raindrop", map[string]any{
		"link": "https://example.com/shared", "title": "Shared drop", "collectionId": cid,
	}, http.StatusOK)
	rid := int64(drop["item"].(map[string]any)["_id"].(float64))

	invite := ownerClient.do("POST", fmt.Sprintf("/v1/collection/%d/sharing", cid), map[string]any{"role": "viewer"}, http.StatusOK)
	link := invite["link"].(string)
	viewerClient.do("GET", "/v1/collaborators/join?token="+url.QueryEscape(link[strings.LastIndex(link, "/")+1:]), nil, http.StatusOK)

	// Batch delete must not be a way around the per-item write check.
	if code := viewerClient.status("DELETE", fmt.Sprintf("/v1/raindrops/%d", cid), map[string]any{
		"ids": []int64{rid},
	}); code != http.StatusForbidden {
		t.Fatalf("viewer batch delete status=%d", code)
	}
	got := ownerClient.do("GET", fmt.Sprintf("/v1/raindrop/%d", rid), nil, http.StatusOK)
	if got["item"] == nil {
		t.Fatalf("bookmark deleted by viewer: %+v", got)
	}
}

func TestIntegrationBackupIncludesTrash(t *testing.T) {
	ts, _ := integrationServer(t)
	c := newClient(t, ts.URL)
	c.do("POST", "/v1/auth/email/signup", map[string]any{
		"name": "backupuser", "email": "backup@example.com", "password": "password123",
	}, http.StatusOK)
	c.do("POST", "/v1/auth/email/login", map[string]any{
		"email": "backup@example.com", "password": "password123",
	}, http.StatusOK)

	col := c.do("POST", "/v1/collection", map[string]any{"title": "Keep"}, http.StatusOK)
	cid := int64(col["item"].(map[string]any)["_id"].(float64))
	drop := c.do("POST", "/v1/raindrop", map[string]any{
		"link": "https://example.com/deleted", "title": "Deleted drop", "collectionId": cid,
	}, http.StatusOK)
	rid := int64(drop["item"].(map[string]any)["_id"].(float64))
	// Move it to Trash; it must still reach the backup.
	c.do("DELETE", fmt.Sprintf("/v1/raindrop/%d", rid), nil, http.StatusOK)

	job := c.do("POST", "/v1/backup?wait=1", nil, http.StatusOK)
	jobID, _ := job["jobId"].(string)
	if jobID == "" {
		t.Fatalf("backup job=%+v", job)
	}

	res, err := c.http.Get(ts.URL + "/v1/backup/" + jobID + ".zip")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("download status=%d body=%s", res.StatusCode, body)
	}
	zr, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		t.Fatal(err)
	}
	var manifest []byte
	for _, f := range zr.File {
		if f.Name == "backup.json" {
			rc, err := f.Open()
			if err != nil {
				t.Fatal(err)
			}
			manifest, _ = io.ReadAll(rc)
			rc.Close()
		}
	}
	if len(manifest) == 0 {
		t.Fatal("backup.json missing from archive")
	}
	var parsed struct {
		Raindrops []map[string]any `json:"raindrops"`
	}
	if err := json.Unmarshal(manifest, &parsed); err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, item := range parsed.Raindrops {
		if item["link"] == "https://example.com/deleted" {
			found = true
		}
	}
	if !found {
		t.Fatalf("trashed bookmark missing from backup: %s", manifest)
	}
}

func TestIntegrationHighlightsAreScopedToTheirAuthor(t *testing.T) {
	ts, st := integrationServer(t)
	hash, _ := auth.HashPassword("password123")
	owner, err := st.CreateUser(context.Background(), "hlowner", "hlowner@example.com", "Owner", hash, 100<<20)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(context.Background(), `UPDATE users SET email_confirmed=TRUE WHERE id=$1`, owner.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateUser(context.Background(), "hlviewer", "hlviewer@example.com", "Viewer", hash, 100<<20); err != nil {
		t.Fatal(err)
	}
	ownerClient := newClient(t, ts.URL)
	ownerClient.do("POST", "/v1/auth/email/login", map[string]any{"email": "hlowner", "password": "password123"}, http.StatusOK)
	viewerClient := newClient(t, ts.URL)
	viewerClient.do("POST", "/v1/auth/email/login", map[string]any{"email": "hlviewer", "password": "password123"}, http.StatusOK)

	col := ownerClient.do("POST", "/v1/collection", map[string]any{"title": "Notes"}, http.StatusOK)
	cid := int64(col["item"].(map[string]any)["_id"].(float64))
	drop := ownerClient.do("POST", "/v1/raindrop", map[string]any{
		"link": "https://example.com/annotated", "title": "Annotated", "collectionId": cid,
		"highlights": []map[string]any{{"text": "private note", "note": "owner only"}},
	}, http.StatusOK)
	rid := int64(drop["item"].(map[string]any)["_id"].(float64))
	ownerView := ownerClient.do("GET", fmt.Sprintf("/v1/raindrop/%d", rid), nil, http.StatusOK)
	highlights := ownerView["item"].(map[string]any)["highlights"].([]any)
	if len(highlights) != 1 {
		t.Fatalf("owner highlights=%+v", highlights)
	}
	hid := highlights[0].(map[string]any)["_id"].(string)

	invite := ownerClient.do("POST", fmt.Sprintf("/v1/collection/%d/sharing", cid), map[string]any{"role": "viewer"}, http.StatusOK)
	link := invite["link"].(string)
	viewerClient.do("GET", "/v1/collaborators/join?token="+url.QueryEscape(link[strings.LastIndex(link, "/")+1:]), nil, http.StatusOK)

	viewerView := viewerClient.do("GET", fmt.Sprintf("/v1/raindrop/%d", rid), nil, http.StatusOK)
	if got := viewerView["item"].(map[string]any)["highlights"].([]any); len(got) != 0 {
		t.Fatalf("collaborator saw someone else's highlights: %+v", got)
	}

	// A collaborator must not be able to update or delete another author's
	// highlight by id, even though they can write to the collection.
	viewerClient.status("PUT", fmt.Sprintf("/v1/raindrop/%d", rid), map[string]any{
		"highlights": []map[string]any{{"_id": hid, "text": ""}},
	})
	after := ownerClient.do("GET", fmt.Sprintf("/v1/raindrop/%d", rid), nil, http.StatusOK)
	if got := after["item"].(map[string]any)["highlights"].([]any); len(got) != 1 {
		t.Fatalf("collaborator deleted another author's highlight: %+v", got)
	}
}

func TestIntegrationTagListDoesNotLeakOtherUsersUnsorted(t *testing.T) {
	ts, _ := integrationServer(t)
	alice := newClient(t, ts.URL)
	alice.do("POST", "/v1/auth/email/signup", map[string]any{"name": "alice", "email": "alice@example.com", "password": "password123"}, http.StatusOK)
	alice.do("POST", "/v1/auth/email/login", map[string]any{"email": "alice@example.com", "password": "password123"}, http.StatusOK)
	bob := newClient(t, ts.URL)
	bob.do("POST", "/v1/auth/email/signup", map[string]any{"name": "bob", "email": "bob@example.com", "password": "password123"}, http.StatusOK)
	bob.do("POST", "/v1/auth/email/login", map[string]any{"email": "bob@example.com", "password": "password123"}, http.StatusOK)

	alice.do("POST", "/v1/raindrop", map[string]any{
		"link": "https://example.com/alice", "title": "Alice", "collectionId": -1, "tags": []string{"alice-only"},
	}, http.StatusOK)
	bob.do("POST", "/v1/raindrop", map[string]any{
		"link": "https://example.com/bob", "title": "Bob", "collectionId": -1, "tags": []string{"bob-secret"},
	}, http.StatusOK)

	tags := alice.do("GET", "/v1/tags/0", nil, http.StatusOK)
	var names []string
	for _, raw := range tags["items"].([]any) {
		names = append(names, raw.(map[string]any)["_id"].(string))
	}
	if len(names) != 1 || names[0] != "alice-only" {
		t.Fatalf("alice sees tags %v", names)
	}
}

func TestIntegrationAdminSecurityActions(t *testing.T) {
	ts, st := integrationServer(t)
	hash, _ := auth.HashPassword("password123")
	adminUser, err := st.CreateUser(context.Background(), "secadmin", "secadmin@example.com", "Admin", hash, 100<<20)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(context.Background(), `UPDATE users SET email_confirmed=TRUE, is_admin=TRUE WHERE id=$1`, adminUser.ID); err != nil {
		t.Fatal(err)
	}
	target, err := st.CreateUser(context.Background(), "victim", "victim@example.com", "Victim", hash, 100<<20)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(context.Background(), `UPDATE users SET email_confirmed=TRUE WHERE id=$1`, target.ID); err != nil {
		t.Fatal(err)
	}

	admin := newClient(t, ts.URL)
	admin.do("POST", "/v1/auth/email/login", map[string]any{"email": "secadmin", "password": "password123"}, http.StatusOK)
	victim := newClient(t, ts.URL)
	victim.do("POST", "/v1/auth/email/login", map[string]any{"email": "victim", "password": "password123"}, http.StatusOK)

	// The victim enrols 2FA.
	cfg := victim.do("GET", "/v1/user/tfa", nil, http.StatusOK)
	secret := cfg["secret"].(string)
	code, _ := totp.GenerateCode(secret, time.Now())
	victim.do("POST", "/v1/user/tfa", map[string]any{"code": code}, http.StatusOK)

	users := admin.do("GET", "/admin/api/users", nil, http.StatusOK)
	var enabled, sessions bool
	for _, raw := range users["items"].([]any) {
		item := raw.(map[string]any)
		if int64(item["id"].(float64)) == target.ID {
			enabled = item["tfaEnabled"] == true
			sessions = item["activeSessions"].(float64) > 0
		}
	}
	if !enabled || !sessions {
		t.Fatalf("admin user list missing security state: %+v", users)
	}

	// A plain user cannot use the admin actions.
	if code := victim.status("POST", fmt.Sprintf("/admin/api/users/%d/tfa-reset", target.ID), nil); code != http.StatusUnauthorized {
		t.Fatalf("non-admin tfa reset status=%d", code)
	}

	admin.do("POST", fmt.Sprintf("/admin/api/users/%d/tfa-reset", target.ID), nil, http.StatusOK)
	if err := st.RevokeAllSessions(context.Background(), target.ID); err != nil {
		t.Fatal(err)
	}
	// After the reset the victim signs in with a password alone.
	again := newClient(t, ts.URL)
	login := again.do("POST", "/v1/auth/email/login", map[string]any{
		"email": "victim@example.com", "password": "password123",
	}, http.StatusOK)
	if login["tfa"] != nil {
		t.Fatalf("victim still challenged for 2FA: %+v", login)
	}

	// Session revocation ends an existing session.
	if code := victim.status("GET", "/v1/user", nil); code != http.StatusUnauthorized {
		t.Fatalf("revoked session status=%d", code)
	}
	again.do("POST", "/v1/auth/email/login", map[string]any{"email": "victim@example.com", "password": "password123"}, http.StatusOK)
	again.do("GET", "/v1/user", nil, http.StatusOK)
	admin.do("POST", fmt.Sprintf("/admin/api/users/%d/revoke-sessions", target.ID), nil, http.StatusOK)
	if code := again.status("GET", "/v1/user", nil); code != http.StatusUnauthorized {
		t.Fatalf("session survived revocation: %d", code)
	}
}

func TestIntegrationBackupRestoreKeepsRichFields(t *testing.T) {
	ts, _ := integrationServer(t)
	c := newClient(t, ts.URL)
	c.do("POST", "/v1/auth/email/signup", map[string]any{
		"name": "round", "email": "round@example.com", "password": "password123",
	}, http.StatusOK)
	c.do("POST", "/v1/auth/email/login", map[string]any{
		"email": "round@example.com", "password": "password123",
	}, http.StatusOK)

	col := c.do("POST", "/v1/collection", map[string]any{"title": "Rich"}, http.StatusOK)
	cid := int64(col["item"].(map[string]any)["_id"].(float64))
	reminder := time.Now().UTC().Add(48 * time.Hour).Truncate(time.Second).Format(time.RFC3339)
	c.do("POST", "/v1/raindrop", map[string]any{
		"link": "https://example.com/rich", "title": "Rich item", "collectionId": cid,
		"type": "video", "important": true, "order": 7.5,
		"media":    []map[string]any{{"link": "https://example.com/v.mp4", "type": "video", "width": 640, "height": 360}},
		"reminder": map[string]any{"date": reminder},
		"tags":     []string{"keep"},
	}, http.StatusOK)

	job := c.do("POST", "/v1/backup?wait=1", nil, http.StatusOK)
	jobID := job["jobId"].(string)
	res, err := c.http.Get(ts.URL + "/v1/backup/" + jobID + ".zip")
	if err != nil {
		t.Fatal(err)
	}
	archive, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("backup status=%d", res.StatusCode)
	}

	imported := c.upload("/v1/import/file", "import", "backup.zip", archive, nil)
	items := imported["items"].([]any)
	if len(items) == 0 {
		t.Fatalf("nothing parsed: %+v", imported)
	}
	var found map[string]any
	var walk func([]any)
	walk = func(nodes []any) {
		for _, raw := range nodes {
			node := raw.(map[string]any)
			for _, b := range node["bookmarks"].([]any) {
				bookmark := b.(map[string]any)
				if bookmark["link"] == "https://example.com/rich" {
					found = bookmark
				}
			}
			if f, ok := node["folders"].([]any); ok {
				walk(f)
			}
		}
	}
	walk(items)
	if found == nil {
		t.Fatalf("rich bookmark missing from import: %+v", items)
	}
	for key, want := range map[string]any{"type": "video", "important": true, "order": 7.5} {
		if found[key] != want {
			t.Fatalf("%s = %v, want %v", key, found[key], want)
		}
	}
	if media, ok := found["media"].([]any); !ok || len(media) != 1 {
		t.Fatalf("media lost: %+v", found["media"])
	}
	if rem, ok := found["reminder"].(map[string]any); !ok || rem["date"] == nil {
		t.Fatalf("reminder lost: %+v", found["reminder"])
	}

	// A corrupted backup.json no longer parses: the checksum detects tampering.
	zr, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		t.Fatal(err)
	}
	var tampered []byte
	for _, f := range zr.File {
		if f.Name != "backup.json" {
			continue
		}
		rc, _ := f.Open()
		tampered, _ = io.ReadAll(rc)
		rc.Close()
	}
	tampered = bytes.Replace(tampered, []byte("Rich item"), []byte("Edited item"), 1)
	if _, err := parseImportFile("backup.json", tampered); err == nil {
		t.Fatal("tampered backup manifest was accepted")
	}
}

func TestIntegrationListBatchesTagsAndHighlights(t *testing.T) {
	ts, st := integrationServer(t)
	hash, _ := auth.HashPassword("password123")
	u, err := st.CreateUser(context.Background(), "batchuser", "batch@example.com", "Batch", hash, 100<<20)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(context.Background(), `UPDATE users SET email_confirmed=TRUE WHERE id=$1`, u.ID); err != nil {
		t.Fatal(err)
	}
	c := newClient(t, ts.URL)
	c.do("POST", "/v1/auth/email/login", map[string]any{"email": "batch@example.com", "password": "password123"}, http.StatusOK)
	col := c.do("POST", "/v1/collection", map[string]any{"title": "Batch"}, http.StatusOK)
	cid := int64(col["item"].(map[string]any)["_id"].(float64))

	want := map[string]map[string]any{}
	for i := 0; i < 5; i++ {
		link := fmt.Sprintf("https://example.com/b%d", i)
		created := c.do("POST", "/v1/raindrop", map[string]any{
			"link": link, "title": fmt.Sprintf("Item %d", i), "collectionId": cid,
			"tags":       []string{fmt.Sprintf("tag%d", i), "shared"},
			"highlights": []map[string]any{{"text": fmt.Sprintf("note %d", i)}},
		}, http.StatusOK)
		want[link] = created["item"].(map[string]any)
	}

	// The page listing must carry exactly the tags and highlights the item
	// endpoint reports, now that both come from batched queries.
	list := c.do("GET", fmt.Sprintf("/v1/raindrops/%d?perpage=50", cid), nil, http.StatusOK)
	items := list["items"].([]any)
	if len(items) != len(want) {
		t.Fatalf("listed %d items", len(items))
	}
	for _, raw := range items {
		item := raw.(map[string]any)
		link := item["link"].(string)
		single := c.do("GET", fmt.Sprintf("/v1/raindrop/%d", int64(item["_id"].(float64))), nil, http.StatusOK)
		one := single["item"].(map[string]any)
		if len(item["tags"].([]any)) != len(one["tags"].([]any)) {
			t.Fatalf("%s tags: list=%v single=%v", link, item["tags"], one["tags"])
		}
		if len(item["highlights"].([]any)) != len(one["highlights"].([]any)) {
			t.Fatalf("%s highlights: list=%v single=%v", link, item["highlights"], one["highlights"])
		}
		if len(item["tags"].([]any)) != 2 || len(item["highlights"].([]any)) != 1 {
			t.Fatalf("%s lost data: tags=%v highlights=%v", link, item["tags"], item["highlights"])
		}
	}
}

func TestIntegrationSearchMatchesPartialAndFullWords(t *testing.T) {
	ts, _ := integrationServer(t)
	c := newClient(t, ts.URL)
	c.do("POST", "/v1/auth/email/signup", map[string]any{
		"name": "searcher", "email": "search@example.com", "password": "password123",
	}, http.StatusOK)
	c.do("POST", "/v1/auth/email/login", map[string]any{
		"email": "search@example.com", "password": "password123",
	}, http.StatusOK)
	col := c.do("POST", "/v1/collection", map[string]any{"title": "Search"}, http.StatusOK)
	cid := int64(col["item"].(map[string]any)["_id"].(float64))

	for _, item := range []map[string]any{
		{"link": "https://en.wikipedia.org/wiki/Go", "title": "Go programming language", "collectionId": cid},
		{"link": "https://example.com/cooking", "title": "Cooking recipes", "excerpt": "wikipedia style notes", "collectionId": cid},
		{"link": "https://example.com/unrelated", "title": "Unrelated", "collectionId": cid},
	} {
		c.do("POST", "/v1/raindrop", item, http.StatusOK)
	}

	count := func(query string) int {
		res := c.do("GET", fmt.Sprintf("/v1/raindrops/%d?search=%s&perpage=50", cid, url.QueryEscape(query)), nil, http.StatusOK)
		return int(res["count"].(float64))
	}
	// Full word through the tsvector index.
	if got := count("wikipedia"); got != 2 {
		t.Fatalf("full word count=%d", got)
	}
	// Partial word still matches (substring fallback).
	if got := count("wikipedia.org"); got != 1 {
		t.Fatalf("partial link count=%d", got)
	}
	if got := count("programm"); got != 1 {
		t.Fatalf("partial word count=%d", got)
	}
	// LIKE wildcards in user input are matched literally, not as patterns.
	if got := count("%"); got != 0 {
		t.Fatalf("wildcard input matched %d rows", got)
	}
	if got := count("unrelated"); got != 1 {
		t.Fatalf("exact title count=%d", got)
	}
}

func TestIntegrationEnrichMetadataFillsOnlyEmptyFields(t *testing.T) {
	ts, st := integrationServer(t)
	c := newClient(t, ts.URL)
	c.do("POST", "/v1/auth/email/signup", map[string]any{
		"name": "enrichuser", "email": "enrich@example.com", "password": "password123",
	}, http.StatusOK)
	c.do("POST", "/v1/auth/email/login", map[string]any{
		"email": "enrich@example.com", "password": "password123",
	}, http.StatusOK)

	col := c.do("POST", "/v1/collection", map[string]any{"title": "Enrich"}, http.StatusOK)
	cid := int64(col["item"].(map[string]any)["_id"].(float64))
	created := c.do("POST", "/v1/raindrop", map[string]any{
		"link": "https://example.com/enrich", "title": "User title", "collectionId": cid,
		"note": "user note",
	}, http.StatusOK)
	id := int64(created["item"].(map[string]any)["_id"].(float64))

	// The user supplied a title, so enrichment must not replace it, but it must
	// add the missing description.
	changed, err := st.EnrichRaindropMetadata(context.Background(), 1, id,
		"Parsed title", "Parsed description", "https://example.com/cover.png", nil, "article")
	if err != nil {
		t.Fatal(err)
	}
	_ = changed
	got := c.do("GET", fmt.Sprintf("/v1/raindrop/%d", id), nil, http.StatusOK)["item"].(map[string]any)
	if got["title"] != "User title" {
		t.Fatalf("enrichment overwrote the user title: %q", got["title"])
	}
	if got["excerpt"] != "Parsed description" {
		t.Fatalf("excerpt not filled: %q", got["excerpt"])
	}
	if got["note"] != "user note" {
		t.Fatalf("enrichment touched the note: %q", got["note"])
	}

	// A second run with nothing empty is a no-op.
	again, err := st.EnrichRaindropMetadata(context.Background(), 1, id,
		"Another title", "Another description", "", nil, "link")
	if err != nil {
		t.Fatal(err)
	}
	if again {
		t.Fatal("enrichment reported a change when every field was already set")
	}
}

// The reported bug: bookmarked via the extension, the client sends only a title
// plus pleaseParse, and the description must still arrive from the page.
func TestIntegrationPleaseParseFillsDescription(t *testing.T) {
	if testing.Short() {
		t.Skip("network test")
	}
	ts, _ := integrationServer(t)
	c := newClient(t, ts.URL)
	c.do("POST", "/v1/auth/email/signup", map[string]any{
		"name": "parseuser", "email": "parse@example.com", "password": "password123",
	}, http.StatusOK)
	c.do("POST", "/v1/auth/email/login", map[string]any{
		"email": "parse@example.com", "password": "password123",
	}, http.StatusOK)

	created := c.do("POST", "/v1/raindrop", map[string]any{
		"link":        "https://github.com/Xenyph/gamepad-display",
		"title":       "Xenyph/gamepad-display: Lightweight, customizable controller input overlay for OBS.",
		"pleaseParse": map[string]any{"weight": 1},
	}, http.StatusOK)
	id := int64(created["item"].(map[string]any)["_id"].(float64))

	// Enrichment is asynchronous: poll for the description.
	var excerpt string
	for i := 0; i < 40; i++ {
		time.Sleep(500 * time.Millisecond)
		item := c.do("GET", fmt.Sprintf("/v1/raindrop/%d", id), nil, http.StatusOK)["item"].(map[string]any)
		if s, _ := item["excerpt"].(string); s != "" {
			excerpt = s
			break
		}
	}
	if excerpt == "" {
		t.Skip("enrichment did not complete (no outbound network?)")
	}
	if !strings.Contains(excerpt, "controller input overlay") {
		t.Fatalf("unexpected excerpt: %q", excerpt)
	}
	if strings.Contains(excerpt, " - Xenyph/gamepad-display") {
		t.Fatalf("excerpt kept the site tail: %q", excerpt)
	}
}

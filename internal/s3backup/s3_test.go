package s3backup

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestUploadBackupSignsAndWrites(t *testing.T) {
	var gotPath, gotAuth, gotBody string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		raw, _ := io.ReadAll(r.Body)
		gotBody = string(raw)
		w.WriteHeader(http.StatusOK)
	}))
	defer ts.Close()

	c := New(ts.URL, "us-east-1", "bucket", "prefix", "AKID", "SECRET", true, "AES256")
	if err := c.UploadBackup(context.Background(), 7, "abc", []byte("zipdata")); err != nil {
		t.Fatal(err)
	}
	if gotPath != "/bucket/prefix/7/abc/backup.zip" {
		t.Fatalf("path=%q", gotPath)
	}
	if !strings.Contains(gotAuth, "AWS4-HMAC-SHA256") || !strings.Contains(gotAuth, "Credential=AKID/") {
		t.Fatalf("auth=%q", gotAuth)
	}
	if gotBody != "zipdata" {
		t.Fatalf("body=%q", gotBody)
	}
}

func TestUserEndpointPolicyRejectsPrivateAddress(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer ts.Close()
	c := NewWithPolicy(ts.URL, "us-east-1", "bucket", "prefix", "AKID", "SECRET", true, "", false)
	if err := c.Test(context.Background()); err == nil {
		t.Fatal("private user endpoint was accepted")
	}
}

func TestUploadRequiresConfig(t *testing.T) {
	c := New("", "us-east-1", "", "", "", "", true, "")
	if err := c.UploadBackup(context.Background(), 1, "x", []byte("x")); err == nil {
		t.Fatal("expected error")
	}
}

func TestCanonicalURIEncodesSubDelimiters(t *testing.T) {
	u, err := url.Parse(`https://s3.example.com/bucket/a$b&c(d)e=f:g/backup.zip`)
	if err != nil {
		t.Fatal(err)
	}
	got := canonicalURI(u)
	if got != "/bucket/a%24b%26c%28d%29e%3Df%3Ag/backup.zip" {
		t.Fatalf("canonical uri=%q", got)
	}
	empty, _ := url.Parse("https://s3.example.com")
	if canonicalURI(empty) != "/" {
		t.Fatalf("empty path=%q", canonicalURI(empty))
	}
}

func TestPublicIPRejectsNAT64AndSixToFour(t *testing.T) {
	for _, raw := range []string{"64:ff9b::a00:1", "2002:a00:1::", "::ffff:10.0.0.1", "::1", "10.1.2.3"} {
		if ip := net.ParseIP(raw); ip != nil && publicIP(ip) {
			t.Fatalf("accepted %s", raw)
		}
	}
	if ip := net.ParseIP("93.184.216.34"); !publicIP(ip) {
		t.Fatal("rejected a public address")
	}
}

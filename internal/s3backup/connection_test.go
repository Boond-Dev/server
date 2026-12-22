package s3backup

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestConditionalProbe(t *testing.T) {
	var paths []string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		if r.Method == "PUT" {
			if r.Header.Get("If-None-Match") != "*" {
				t.Error("unconditional write")
			}
			if len(paths) == 3 {
				w.WriteHeader(http.StatusPreconditionFailed)
			}
		}
	}))
	defer ts.Close()
	c := New(ts.URL, "", "bucket", "prefix", "key", "secret", true, "")
	if err := c.Test(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := c.Test(context.Background()); err == nil {
		t.Fatal("accepted conflict")
	}
	if len(paths) != 3 || paths[0] != paths[1] || paths[0] == paths[2] || strings.HasSuffix(paths[0], "/.boond-connection-test") {
		t.Fatal(paths)
	}
	before := c.Location(1, "abc")
	c.Prefix = "other"
	if before == c.Location(1, "abc") || strings.Contains(before, "secret") {
		t.Fatal("invalid object location")
	}
}

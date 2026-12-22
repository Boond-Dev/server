//go:build integration

package httpapi

import (
	"bytes"
	"context"
	"fmt"
	"mime/multipart"
	"net/http"
	"testing"

	"github.com/boond-dev/server/internal/auth"
	"github.com/boond-dev/server/internal/domain"
)

func TestIntegrationCoverFailureReleasesQuota(t *testing.T) {
	ts, st := integrationServer(t)
	ctx := context.Background()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	hash, err := auth.HashPassword("password123")
	check(err)
	owner, err := st.CreateUser(ctx, "coverowner", "cover@example.com", "Cover", hash, 100<<20)
	check(err)
	viewer, err := st.CreateUser(ctx, "coverviewer", "viewer@example.com", "Viewer", hash, 100<<20)
	check(err)
	_, err = st.DB.Exec(ctx, "UPDATE users SET email_confirmed=TRUE")
	check(err)
	title := "Shared"
	col, err := st.CreateCollection(ctx, owner.ID, domain.CollectionInput{Title: &title})
	check(err)
	_, _, token, err := st.CreateInvite(ctx, owner.ID, col.ID, "viewer", nil, false)
	check(err)
	_, _, err = st.JoinByToken(ctx, viewer.ID, token)
	check(err)
	// Force a setter failure after a valid owner upload.
	_, err = st.DB.Exec(ctx, `ALTER TABLE collections ADD CONSTRAINT no_new_covers CHECK (cover IS NULL OR cover::text='[]') NOT VALID`)
	check(err)
	for _, u := range []*domain.User{viewer, owner} {
		c := newClient(t, ts.URL)
		c.do("POST", "/v1/auth/email/login", map[string]any{"email": u.Name, "password": "password123"}, http.StatusOK)
		var buf bytes.Buffer
		form := multipart.NewWriter(&buf)
		part, err := form.CreateFormFile("cover", "pixel.png")
		check(err)
		_, err = part.Write(mustPNG(t))
		check(err)
		check(form.Close())
		req, err := http.NewRequest("PUT", fmt.Sprintf("%s/v1/collection/%d/cover", ts.URL, col.ID), &buf)
		check(err)
		req.Header.Set("Content-Type", form.FormDataContentType())
		req.Header.Set("Origin", "http://localhost:8080")
		res, err := c.http.Do(req)
		check(err)
		res.Body.Close()
		if (u == viewer && res.StatusCode != http.StatusForbidden) || (u == owner && res.StatusCode < 500) {
			t.Fatalf("unexpected response %s: %d", u.Name, res.StatusCode)
		}
		used, _, err := st.FileUsage(ctx, u.ID)
		check(err)
		if used != 0 {
			t.Fatalf("failed cover upload charged %d bytes", used)
		}
	}
}

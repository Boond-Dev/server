package httpapi

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/boond-dev/server/internal/domain"
	"github.com/boond-dev/server/internal/platform"
	"github.com/boond-dev/server/internal/store"
)

const oauthTokenTTL = 14 * 24 * time.Hour

func (s *Server) listOAuthClients(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	items, err := s.store.ListOAuthClients(r.Context(), u.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeItems(w, items)
}

func (s *Server) createOAuthClient(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var in struct {
		Name        string   `json:"name"`
		Description string   `json:"description"`
		Site        string   `json:"site"`
		Redirects   []string `json:"redirects"`
	}
	if err := decodeJSON(r, &in); err != nil {
		s.fail(w, r, domain.Validation("body", "invalid JSON body"))
		return
	}
	if strings.TrimSpace(in.Name) == "" {
		s.fail(w, r, domain.Validation("name", "name is required"))
		return
	}
	if err := validateRedirects(in.Redirects); err != nil {
		s.fail(w, r, err)
		return
	}
	if in.Site != "" && !validHTTPURL(in.Site, true) {
		s.fail(w, r, domain.Validation("site", "invalid site URL"))
		return
	}
	secret := "rds_" + platform.RandomToken(32)
	c, err := s.store.CreateOAuthClient(r.Context(), u.ID, in.Name, in.Description, in.Site, in.Redirects, secret)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": true, "item": c})
}

func (s *Server) getOAuthClient(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	id := pathParam(r, "id")
	c, err := s.store.OAuthClientByID(r.Context(), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var owner int64
	if err := s.store.DB.QueryRow(r.Context(), `SELECT owner_id FROM oauth_clients WHERE id=$1`, id).Scan(&owner); err != nil || owner != u.ID {
		s.fail(w, r, domain.NotFound("client not found"))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": true, "item": c})
}

func (s *Server) updateOAuthClient(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	id := pathParam(r, "id")
	current, err := s.store.OAuthClientByID(r.Context(), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var owner int64
	if err := s.store.DB.QueryRow(r.Context(), `SELECT owner_id FROM oauth_clients WHERE id=$1`, id).Scan(&owner); err != nil || owner != u.ID {
		s.fail(w, r, domain.NotFound("client not found"))
		return
	}
	var in struct {
		Name        *string   `json:"name"`
		Description *string   `json:"description"`
		Site        *string   `json:"site"`
		Icon        *string   `json:"icon"`
		Redirects   *[]string `json:"redirects"`
	}
	if err := decodeJSON(r, &in); err != nil {
		s.fail(w, r, domain.Validation("body", "invalid JSON body"))
		return
	}
	name, desc, site, icon := current.Name, current.Description, current.Site, current.Icon
	redirects := current.Redirects
	if in.Name != nil {
		name = *in.Name
	}
	if in.Description != nil {
		desc = *in.Description
	}
	if in.Site != nil {
		site = *in.Site
	}
	if in.Icon != nil {
		icon = *in.Icon
	}
	if in.Redirects != nil {
		redirects = *in.Redirects
	}
	if strings.TrimSpace(name) == "" {
		s.fail(w, r, domain.Validation("name", "name is required"))
		return
	}
	if site != "" && !validHTTPURL(site, true) {
		s.fail(w, r, domain.Validation("site", "invalid site URL"))
		return
	}
	if err := validateRedirects(redirects); err != nil {
		s.fail(w, r, err)
		return
	}
	c, err := s.store.UpdateOAuthClient(r.Context(), u.ID, id, name, desc, site, redirects, icon)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": true, "item": c})
}

func (s *Server) deleteOAuthClient(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	if err := s.store.DeleteOAuthClient(r.Context(), u.ID, pathParam(r, "id")); err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": true})
}

func (s *Server) revokeOAuthClient(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	if err := s.store.RevokeOAuthClient(r.Context(), u.ID, pathParam(r, "id")); err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": true})
}

func (s *Server) resetOAuthSecret(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	secret := "rds_" + platform.RandomToken(32)
	c, err := s.store.ResetOAuthSecret(r.Context(), u.ID, pathParam(r, "id"), secret)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": true, "item": c})
}

func (s *Server) oauthTestToken(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	rotate := r.Method == http.MethodPost || r.URL.Query().Get("rotate") == "1"
	token, err := s.store.OAuthTestToken(r.Context(), u.ID, pathParam(r, "id"), rotate)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": true, "token": token})
}

func (s *Server) uploadOAuthIcon(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	id := pathParam(r, "id")
	icon, err := s.saveImage(w, r, u.ID, "oauth-icons", id, "icon", 20<<20, 512)
	if err != nil {
		writeUploadImageError(w, err)
		return
	}
	c, err := s.store.SetOAuthClientIcon(r.Context(), u.ID, id, icon)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": true, "item": c})
}

func (s *Server) oauthConnections(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	items, err := s.store.OAuthConnections(r.Context(), u.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeItems(w, items)
}

func (s *Server) authorize(w http.ResponseWriter, r *http.Request) {
	// Granting access (POST) must come from a real browser session. With bearer
	// auth a token holding only `user` scope could POST decision=allow with any
	// scope it likes, including `*`, and trade it for an unrestricted token.
	// The GET only renders the consent screen, so readonly/token access is fine.
	var (
		u  *domain.User
		ok bool
	)
	if r.Method == http.MethodPost {
		u, ok = s.requireSessionUser(w, r)
	} else {
		u, ok = s.requireUser(w, r)
	}
	if !ok {
		return
	}
	if r.Method == http.MethodPost {
		if err := r.ParseForm(); err != nil {
			s.authorizeError(w, r, "invalid_request", "invalid form")
			return
		}
	} else {
		_ = r.ParseForm()
	}
	q := r.Form
	clientID := q.Get("client_id")
	redirect := q.Get("redirect_uri")
	respType := q.Get("response_type")
	if respType == "" {
		respType = "code"
	}
	if respType != "code" {
		s.authorizeError(w, r, "unsupported_response_type", "only code is supported")
		return
	}
	client, err := s.store.OAuthClientByID(r.Context(), clientID)
	if err != nil {
		s.authorizeError(w, r, "invalid_client", "unknown client")
		return
	}
	redirect, okRedirect := chooseRedirect(client.Redirects, redirect)
	if !okRedirect {
		s.authorizeError(w, r, "invalid_request", "redirect_uri is not registered")
		return
	}
	requested := normalizeScopes(splitScope(q.Get("scope")))
	if r.Method == http.MethodPost {
		decision := q.Get("decision")
		if decision == "" {
			decision = q.Get("approve")
		}
		if decision != "allow" && decision != "1" {
			redirectWithError(w, r, redirect, q.Get("state"), "access_denied")
			return
		}
		if method := q.Get("code_challenge_method"); method != "" && method != "S256" {
			s.authorizeError(w, r, "invalid_request", "only S256 PKCE is supported")
			return
		}
		if len(requested) == 0 {
			s.authorizeError(w, r, "invalid_scope", "no valid scopes requested")
			return
		}
		code, err := s.store.CreateAuthCode(r.Context(), client.ID, u.ID, redirect, requested,
			q.Get("code_challenge"), q.Get("code_challenge_method"))
		if err != nil {
			s.authorizeError(w, r, "server_error", "could not create code")
			return
		}
		vals := url.Values{"code": {code}}
		if state := q.Get("state"); state != "" {
			vals.Set("state", state)
		}
		http.Redirect(w, r, redirect+sepQuery(redirect)+vals.Encode(), http.StatusSeeOther)
		return
	}
	if acceptsJSON(r) {
		writeJSON(w, http.StatusOK, map[string]any{
			"result": true, "client": publicClient(client), "scopes": requested,
			"redirect_uri": redirect, "state": q.Get("state"), "user": u.Name,
		})
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'")
	granted := strings.Join(requested, ", ")
	if granted == "" {
		granted = "account access"
	}
	_, _ = fmt.Fprintf(w, `<!doctype html><meta charset="utf-8"><title>Authorize %s</title>
<body style="font-family:system-ui;max-width:34rem;margin:4rem auto">
<h1>Authorize %s</h1><p><strong>%s</strong> wants access to your Boond account.</p>
<p>Requested scope: <code>%s</code></p>
<form method="post" action="/v1/oauth/authorize">
<input type="hidden" name="client_id" value="%s"><input type="hidden" name="redirect_uri" value="%s">
<input type="hidden" name="response_type" value="code"><input type="hidden" name="state" value="%s">
<input type="hidden" name="scope" value="%s"><input type="hidden" name="code_challenge" value="%s">
<input type="hidden" name="code_challenge_method" value="%s">
<button name="decision" value="allow">Allow</button> <button name="decision" value="deny">Deny</button>
</form></body>`, html.EscapeString(client.Name), html.EscapeString(client.Name), html.EscapeString(u.FullName),
		html.EscapeString(granted),
		html.EscapeString(client.ID), html.EscapeString(redirect), html.EscapeString(q.Get("state")),
		html.EscapeString(q.Get("scope")), html.EscapeString(q.Get("code_challenge")),
		html.EscapeString(q.Get("code_challenge_method")))
}

func (s *Server) accessToken(w http.ResponseWriter, r *http.Request) {
	ct, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if ct == "application/json" {
		var body map[string]any
		if err := decodeJSON(r, &body); err != nil {
			oauthError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body")
			return
		}
		r.Form = url.Values{}
		for k, v := range body {
			if str, ok := v.(string); ok {
				r.Form.Set(k, str)
			}
		}
	} else if err := r.ParseForm(); err != nil {
		oauthError(w, http.StatusBadRequest, "invalid_request", "invalid form")
		return
	}
	grant := r.Form.Get("grant_type")
	clientID := r.Form.Get("client_id")
	clientSecret := r.Form.Get("client_secret")
	if u, p, ok := r.BasicAuth(); ok {
		clientID, clientSecret = u, p
	}
	switch grant {
	case "authorization_code":
		s.exchangeCode(w, r, clientID, clientSecret)
	case "refresh_token":
		s.exchangeRefresh(w, r, clientID, clientSecret)
	case "password":
		// Password-grant tokens bypass TFA and do not carry a scope/consent
		// decision. It is intentionally not supported; use authorization_code.
		oauthError(w, http.StatusBadRequest, "unsupported_grant_type", "password grant is disabled")
	default:
		oauthError(w, http.StatusBadRequest, "unsupported_grant_type", "unsupported grant_type")
	}
}

func (s *Server) exchangeCode(w http.ResponseWriter, r *http.Request, clientID, clientSecret string) {
	client, ok := s.checkClientSecret(w, r, clientID, clientSecret)
	if !ok {
		return
	}
	code := r.Form.Get("code")
	// Validate everything that can be validated before consuming the code: a
	// wrong client, redirect or PKCE verifier used to burn the code, letting a
	// stolen code be denied to its rightful owner.
	rec, err := s.store.LookupAuthCode(r.Context(), code)
	if err != nil {
		oauthError(w, http.StatusBadRequest, "invalid_grant", "invalid or expired code")
		return
	}
	if rec.ClientID != client.ID {
		oauthError(w, http.StatusBadRequest, "invalid_grant", "code was issued to another client")
		return
	}
	if redirect := r.Form.Get("redirect_uri"); redirect != "" && redirect != rec.RedirectURI {
		oauthError(w, http.StatusBadRequest, "invalid_grant", "redirect_uri mismatch")
		return
	}
	if rec.Challenge != "" {
		verifier := r.Form.Get("code_verifier")
		if !verifyPKCE(rec.Challenge, rec.ChallengeM, verifier) {
			oauthError(w, http.StatusBadRequest, "invalid_grant", "PKCE verification failed")
			return
		}
	}
	if _, err := s.store.ConsumeAuthCode(r.Context(), code); err != nil {
		oauthError(w, http.StatusBadRequest, "invalid_grant", "invalid or expired code")
		return
	}
	s.issueToken(w, r, client.ID, rec.UserID, rec.Scope)
}

func (s *Server) exchangeRefresh(w http.ResponseWriter, r *http.Request, clientID, clientSecret string) {
	client, ok := s.checkClientSecret(w, r, clientID, clientSecret)
	if !ok {
		return
	}
	refresh := r.Form.Get("refresh_token")
	// Peek at the owning client first; rotating on a mismatch would let any
	// authenticated client revoke somebody else's refresh token.
	owner, err := s.store.RefreshTokenClient(r.Context(), refresh)
	if err != nil {
		oauthError(w, http.StatusBadRequest, "invalid_grant", "invalid refresh token")
		return
	}
	if owner != client.ID {
		oauthError(w, http.StatusBadRequest, "invalid_grant", "refresh token belongs to another client")
		return
	}
	pair, err := s.store.RefreshOAuthToken(r.Context(), refresh, oauthTokenTTL)
	if err != nil {
		oauthError(w, http.StatusBadRequest, "invalid_grant", "invalid refresh token")
		return
	}
	s.writeTokenResponse(w, pair)
}

func (s *Server) issueToken(w http.ResponseWriter, r *http.Request, clientID string, userID int64, scope []string) {
	scope = normalizeScopes(scope)
	pair, err := s.store.CreateOAuthToken(r.Context(), clientID, userID, scope, oauthTokenTTL)
	if err != nil {
		oauthError(w, http.StatusInternalServerError, "server_error", "could not issue token")
		return
	}
	s.writeTokenResponse(w, pair)
}

func (s *Server) writeTokenResponse(w http.ResponseWriter, pair *store.TokenPair) {
	expires := time.Now().Add(time.Duration(pair.ExpiresIn) * time.Second).Unix()
	writeJSON(w, http.StatusOK, map[string]any{
		"access_token": pair.AccessToken, "refresh_token": pair.RefreshToken,
		"expires": expires, "expires_in": pair.ExpiresIn, "token_type": "Bearer",
	})
}

func (s *Server) checkClientSecret(w http.ResponseWriter, r *http.Request, clientID, secret string) (*store.OAuthClientRecord, bool) {
	client, err := s.store.OAuthClientRecord(r.Context(), clientID)
	if err != nil {
		oauthError(w, http.StatusUnauthorized, "invalid_client", "unknown client")
		return nil, false
	}
	if subtle.ConstantTimeCompare(client.SecretHash, platform.TokenHash(secret)) != 1 {
		oauthError(w, http.StatusUnauthorized, "invalid_client", "invalid client secret")
		return nil, false
	}
	return client, true
}

func verifyPKCE(challenge, method, verifier string) bool {
	if verifier == "" {
		return false
	}
	switch method {
	case "", "plain":
		return subtle.ConstantTimeCompare([]byte(challenge), []byte(verifier)) == 1
	case "S256":
		sum := sha256.Sum256([]byte(verifier))
		got := base64.RawURLEncoding.EncodeToString(sum[:])
		return subtle.ConstantTimeCompare([]byte(challenge), []byte(got)) == 1
	}
	return false
}

func chooseRedirect(registered []string, requested string) (string, bool) {
	if requested == "" {
		if len(registered) == 1 {
			return registered[0], true
		}
		return "", false
	}
	for _, r := range registered {
		if r == requested {
			return r, true
		}
	}
	return "", false
}

func redirectWithError(w http.ResponseWriter, r *http.Request, redirect, state, code string) {
	vals := url.Values{"error": {code}}
	if state != "" {
		vals.Set("state", state)
	}
	http.Redirect(w, r, redirect+sepQuery(redirect)+vals.Encode(), http.StatusSeeOther)
}

func (s *Server) authorizeError(w http.ResponseWriter, r *http.Request, code, message string) {
	if acceptsJSON(r) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"result": false, "error": code, "errorMessage": message})
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusBadRequest)
	_, _ = fmt.Fprintf(w, `<!doctype html><meta charset="utf-8"><title>OAuth error</title><body style="font-family:system-ui;max-width:34rem;margin:4rem auto"><h1>OAuth error</h1><p>%s</p></body>`, html.EscapeString(message))
}

func oauthError(w http.ResponseWriter, status int, code, description string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": code, "error_description": description})
}

func validateRedirects(redirects []string) error {
	for _, r := range redirects {
		if !validHTTPURL(r, true) {
			return domain.Validation("redirects", "invalid redirect URI "+r)
		}
	}
	return nil
}

func validHTTPURL(raw string, allowPath bool) bool {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" ||
		u.User != nil || u.Fragment != "" {
		return false
	}
	if u.Scheme == "http" && u.Hostname() != "localhost" && u.Hostname() != "127.0.0.1" {
		return false
	}
	if !allowPath && u.Path != "" && u.Path != "/" {
		return false
	}
	return true
}

func publicClient(c *domain.OAuthClient) map[string]any {
	return map[string]any{"_id": c.ID, "name": c.Name, "description": c.Description,
		"site": c.Site, "icon": c.Icon, "redirects": c.Redirects}
}

func splitScope(raw string) []string {
	var out []string
	for _, s := range strings.Fields(raw) {
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

func normalizeScopes(requested []string) []string {
	allowed := map[string]bool{
		"raindrops": true, "collections": true, "tags": true, "filters": true,
		"highlights": true, "import": true, "backups": true, "user": true,
		"read": true, "write": true,
	}
	if len(requested) == 0 {
		return []string{"raindrops", "collections", "tags", "user"}
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(requested))
	for _, scope := range requested {
		scope = strings.ToLower(strings.TrimSpace(scope))
		if scope == "*" {
			return []string{"*"}
		}
		if allowed[scope] && !seen[scope] {
			seen[scope] = true
			out = append(out, scope)
		}
	}
	return out
}

func sepQuery(raw string) string {
	if strings.Contains(raw, "?") {
		return "&"
	}
	return "?"
}

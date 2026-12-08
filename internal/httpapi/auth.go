package httpapi

import (
	"crypto/subtle"
	"encoding/json"
	"mime"
	"net/http"
	"net/mail"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/boond-dev/server/internal/auth"
	"github.com/boond-dev/server/internal/domain"
	"github.com/go-chi/chi/v5"
)

var usernameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

type loginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
	Redirect string `json:"redirect"`
}

type signupRequest struct {
	Name      string `json:"name"`
	Email     string `json:"email"`
	Password  string `json:"password"`
	Recaptcha string `json:"recaptcha"`
	Invite    string `json:"invite"`
}

func (s *Server) isForm(r *http.Request) bool {
	ct := r.Header.Get("Content-Type")
	mt, _, _ := mime.ParseMediaType(ct)
	return mt == "application/x-www-form-urlencoded" || mt == "multipart/form-data"
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var req loginRequest
	if s.isForm(r) {
		if err := r.ParseForm(); err != nil {
			s.fail(w, r, domain.Validation("form", "invalid form"))
			return
		}
		req.Email = r.FormValue("email")
		req.Password = r.FormValue("password")
		req.Redirect = r.FormValue("redirect")
	} else if err := decodeJSON(r, &req); err != nil {
		s.fail(w, r, domain.Validation("body", "invalid JSON body"))
		return
	}
	req.Email = strings.TrimSpace(req.Email)
	if req.Email == "" || req.Password == "" {
		s.loginFailure(w, r, req.Redirect, "Email and password are required", true)
		return
	}
	// Rate limit keys are built from user input; hash it so a very long or very
	// unusual address cannot create large, long-lived limiter entries.
	loginKey := hashedRateKey("login:account:", strings.ToLower(req.Email))
	if !s.limit(r, "login:ip:"+s.clientIP(r), 20, 15*time.Minute) ||
		!s.limit(r, loginKey, 10, 15*time.Minute) {
		s.fail(w, r, domain.NewError(http.StatusTooManyRequests, "rate_limit", "too many login attempts"))
		return
	}
	user, err := s.store.GetUserByLogin(r.Context(), req.Email)
	if err != nil {
		auth.DummyVerify(req.Password)
		s.loginFailure(w, r, req.Redirect, "Invalid email or password", true)
		return
	}
	if !auth.VerifyPassword(user.PasswordHash, req.Password) {
		s.loginFailure(w, r, req.Redirect, "Invalid email or password", true)
		return
	}
	if !user.EmailConfirmed && !s.cfg.AllowUnconfirmedLogin {
		s.fail(w, r, domain.NewError(http.StatusForbidden, "email_unconfirmed", "confirm your email before signing in"))
		return
	}
	if user.TFA.Enabled {
		token, jti, err := auth.MintToken(s.cfg.JWTSecret, "boond-tfa", user.ID, req.Redirect, 5*time.Minute)
		if err != nil {
			s.fail(w, r, domain.Internal(err))
			return
		}
		if err := s.store.CreateTFAChallenge(r.Context(), user.ID, jti, req.Redirect, time.Now().Add(5*time.Minute)); err != nil {
			s.fail(w, r, domain.Internal(err))
			return
		}
		if s.isForm(r) {
			http.Redirect(w, r, strings.TrimRight(s.cfg.AppURL.String(), "/")+"/account/tfa/login/"+url.PathEscape(token), http.StatusSeeOther)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"result": true, "tfa": token})
		return
	}
	if err := s.issueSession(w, r, user.ID); err != nil {
		s.fail(w, r, domain.Internal(err))
		return
	}
	if s.isForm(r) {
		http.Redirect(w, r, s.safeAppRedirect(req.Redirect), http.StatusSeeOther)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": true})
}

func (s *Server) loginFailure(w http.ResponseWriter, r *http.Request, redirect, message string, form bool) {
	if form && s.isForm(r) {
		target := s.safeAppRedirect("/account/login")
		sep := "?"
		if strings.Contains(target, "?") {
			sep = "&"
		}
		http.Redirect(w, r, target+sep+"error="+url.QueryEscape(message), http.StatusSeeOther)
		return
	}
	s.fail(w, r, domain.Unauthorized(message))
}

// authConfig is public so the login/signup screens can reflect the server's
// registration policy without attempting a signup to discover it.
func (s *Server) authConfig(w http.ResponseWriter, r *http.Request) {
	mode := s.cfg.SignupMode
	if mode == "" {
		mode = "closed"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"result":         true,
		"signup":         mode,
		"signupEnabled":  mode != "closed",
		"inviteRequired": mode == "invite",
		"passwordMin":    8,
	})
}

func (s *Server) signup(w http.ResponseWriter, r *http.Request) {
	var req signupRequest
	if err := decodeJSON(r, &req); err != nil {
		s.fail(w, r, domain.Validation("body", "invalid JSON body"))
		return
	}
	if !s.limit(r, "signup:"+s.clientIP(r), 5, time.Hour) {
		s.fail(w, r, domain.NewError(http.StatusTooManyRequests, "rate_limit", "too many signup attempts"))
		return
	}
	switch s.cfg.SignupMode {
	case "closed":
		s.fail(w, r, domain.NewError(http.StatusForbidden, "signup_closed", "account registration is disabled"))
		return
	case "invite":
		if subtle.ConstantTimeCompare([]byte(req.Invite), []byte(s.cfg.SignupInviteCode)) != 1 {
			s.fail(w, r, domain.NewError(http.StatusForbidden, "invite_required", "a valid invite code is required"))
			return
		}
	}
	req.Name = strings.TrimSpace(req.Name)
	req.Email = strings.ToLower(strings.TrimSpace(req.Email))
	if reservedUsername(req.Name) {
		s.fail(w, r, domain.Validation("name", "this username is reserved"))
		return
	}
	if !usernameRe.MatchString(req.Name) {
		s.fail(w, r, domain.Validation("name", "invalid username"))
		return
	}
	if req.Email == "" || req.Email == "0" {
		s.fail(w, r, domain.NewError(http.StatusBadRequest, "email_required", "email is required"))
		return
	}
	addr, err := mail.ParseAddress(req.Email)
	if err != nil || addr.Address == "" {
		s.fail(w, r, domain.Validation("email", "invalid email"))
		return
	}
	req.Email = strings.ToLower(addr.Address)
	if !validPassword(req.Password) {
		s.fail(w, r, domain.Validation("password", "password must be 8–256 characters"))
		return
	}
	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		s.fail(w, r, domain.Internal(err))
		return
	}
	user, err := s.store.CreateUser(r.Context(), req.Name, req.Email, req.Name, hash, s.cfg.UserQuotaBytes)
	if err != nil {
		// Do not disclose whether the username or email already exists.
		if domain.AsError(err).Status == http.StatusConflict {
			s.fail(w, r, domain.Conflict("could not create account"))
			return
		}
		s.fail(w, r, err)
		return
	}
	if s.cfg.AutoConfirmEmail {
		if err := s.store.SetEmailConfirmed(r.Context(), user.ID); err == nil {
			user, _ = s.store.GetUserByID(r.Context(), user.ID)
		}
	} else if token, err := s.store.CreateEmailToken(r.Context(), user.ID, "confirm", user.Email, nil, 24*time.Hour); err == nil {
		link := strings.TrimRight(s.cfg.AppURL.String(), "/") + "/account/confirm/" + token
		s.sendEmail(user.Email, "Confirm your Boond account", "Confirm your account:\n\n"+link)
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": true, "user": user})
}

func validPassword(password string) bool {
	return len(password) >= 8 && len(password) <= 256
}

func reservedUsername(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "admin", "administrator", "root", "support", "system", "boond", "security":
		return true
	}
	return false
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		if site := r.Header.Get("Sec-Fetch-Site"); site == "cross-site" {
			s.fail(w, r, domain.Forbidden("cross-site logout is not allowed"))
			return
		}
	}
	if c, err := r.Cookie(s.cfg.CookieName); err == nil && c.Value != "" {
		_ = s.store.RevokeSession(r.Context(), c.Value)
	}
	if u := userFrom(r.Context()); u != nil {
		if r.URL.Query().Has("all") && r.Method == http.MethodPost {
			_ = s.store.RevokeAllSessions(r.Context(), u.ID)
		}
	}
	s.clearSessionCookie(w)
	if r.URL.Query().Has("no_redirect") {
		writeJSON(w, http.StatusOK, map[string]any{"result": true})
		return
	}
	http.Redirect(w, r, s.cfg.AppURL.String()+"/account/login", http.StatusSeeOther)
}

func (s *Server) safeAppRedirect(raw string) string {
	if raw == "" {
		return s.cfg.AppURL.String()
	}
	u, err := url.Parse(raw)
	if err != nil {
		return s.cfg.AppURL.String()
	}
	if !u.IsAbs() {
		if !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") ||
			strings.ContainsAny(raw, "\r\n\t\\") {
			return s.cfg.AppURL.String()
		}
		return strings.TrimRight(s.cfg.AppURL.String(), "/") + raw
	}
	if sameOrigin(u.Scheme+"://"+u.Host, s.cfg.AppURL.String()) ||
		sameOrigin(u.Scheme+"://"+u.Host, s.cfg.PublicURL.String()) {
		return u.String()
	}
	return s.cfg.AppURL.String()
}

func (s *Server) fcmDevice(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var body struct {
		Token    string `json:"token"`
		Platform string `json:"platform"`
	}
	if err := decodeJSON(r, &body); err != nil || strings.TrimSpace(body.Token) == "" {
		s.fail(w, r, domain.Validation("token", "token is required"))
		return
	}
	if err := s.store.RegisterPushDevice(r.Context(), u.ID, strings.TrimSpace(body.Token), body.Platform); err != nil {
		s.fail(w, r, domain.Internal(err))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": true})
}

func (s *Server) connectProvider(w http.ResponseWriter, r *http.Request) {
	s.fail(w, r, domain.Unsupported("provider connection is not configured"))
}

func (s *Server) publicUser(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(pathParam(r, "name"))
	if name == "" {
		s.fail(w, r, domain.NotFound("not found"))
		return
	}
	u, err := s.store.GetUserByUsername(r.Context(), name)
	if err != nil {
		s.fail(w, r, domain.NotFound("not found"))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": true, "user": map[string]any{
		"_id": u.ID, "name": u.Name, "fullName": u.FullName,
		"avatar": u.Avatar, "pro": true, "registered": u.Registered,
	}})
}

func (s *Server) removeAccountPage(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireSessionUser(w, r); !ok {
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Referrer-Policy", "no-referrer")
	_, _ = w.Write([]byte(`<!doctype html><meta charset="utf-8"><title>Delete account</title>
<body style="font-family:system-ui;max-width:40rem;margin:4rem auto">
<h1>Delete your Boond account?</h1><p>This schedules deletion after 24 hours. Sessions are revoked immediately.</p>
<form method="post" action="/v1/user/remove">
<label>Password (leave blank for social-only accounts)<input type="password" name="password" autocomplete="current-password"></label>
<label>2FA code (if enabled)<input name="code" inputmode="numeric" autocomplete="one-time-code"></label>
<label>Type DELETE to confirm<input name="confirm" autocomplete="off"></label>
<button type="submit">Delete account</button></form></body>`))
}

func (s *Server) removeAccount(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireSessionUser(w, r)
	if !ok {
		return
	}
	_ = r.ParseForm()
	if r.FormValue("confirm") != "DELETE" {
		s.fail(w, r, domain.Validation("confirm", "type DELETE to confirm"))
		return
	}
	if u.PasswordHash != "" && !auth.VerifyPassword(u.PasswordHash, r.FormValue("password")) {
		s.fail(w, r, domain.Unauthorized("password is incorrect"))
		return
	}
	if u.TFA.Enabled && !s.verifyTFA(r, u, r.FormValue("code")) {
		s.fail(w, r, domain.Unauthorized("valid 2FA code required"))
		return
	}
	if err := s.store.DeleteUser(r.Context(), u.ID); err != nil {
		s.fail(w, r, err)
		return
	}
	_ = s.store.RevokeAllSessions(r.Context(), u.ID)
	s.clearSessionCookie(w)
	http.Redirect(w, r, s.cfg.AppURL.String(), http.StatusSeeOther)
}

func (s *Server) notImplementedHandler(message string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s.fail(w, r, domain.Unsupported(message))
	}
}

func (s *Server) decodeMap(r *http.Request) (map[string]json.RawMessage, error) {
	var m map[string]json.RawMessage
	if err := decodeJSON(r, &m); err != nil {
		return nil, domain.Validation("body", "invalid JSON body")
	}
	return m, nil
}

func jsonString(m map[string]json.RawMessage, key string) (string, bool) {
	raw, ok := m[key]
	if !ok {
		return "", false
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return "", false
	}
	return s, true
}

func jsonBool(m map[string]json.RawMessage, key string) (bool, bool) {
	raw, ok := m[key]
	if !ok {
		return false, false
	}
	var v bool
	if err := json.Unmarshal(raw, &v); err != nil {
		return false, false
	}
	return v, true
}

func jsonInt64(m map[string]json.RawMessage, key string) (int64, bool) {
	raw, ok := m[key]
	if !ok {
		return 0, false
	}
	var v int64
	if err := json.Unmarshal(raw, &v); err != nil {
		return 0, false
	}
	return v, true
}

func jsonFloat(m map[string]json.RawMessage, key string) (float64, bool) {
	raw, ok := m[key]
	if !ok {
		return 0, false
	}
	var v float64
	if err := json.Unmarshal(raw, &v); err != nil {
		return 0, false
	}
	return v, true
}

func pathParam(r *http.Request, key string) string {
	return chi.URLParam(r, key)
}

func (s *Server) issueSession(w http.ResponseWriter, r *http.Request, userID int64) error {
	token, _, err := auth.NewSessionToken()
	if err != nil {
		return err
	}
	if err := s.store.CreateSession(r.Context(), userID, token, time.Now().Add(s.cfg.SessionTTL), s.clientIP(r), r.UserAgent()); err != nil {
		return err
	}
	s.writeSessionCookie(w, token)
	return nil
}

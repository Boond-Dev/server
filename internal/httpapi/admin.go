package httpapi

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/mail"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/boond-dev/server/internal/auth"
	"github.com/boond-dev/server/internal/config"
	"github.com/boond-dev/server/internal/domain"
	"github.com/go-chi/chi/v5"
)

func (s *Server) adminRoutes(r chi.Router) {
	r.Get("/", s.adminIndex)
	r.Get("/login", s.adminLoginPage)
	r.Post("/login", s.adminLogin)
	r.Get("/logout", s.adminLogout)
	r.Post("/logout", s.adminLogout)
	r.Get("/api/users", s.adminListUsers)
	r.Post("/api/users", s.adminCreateUser)
	r.Put("/api/users/{id}", s.adminUpdateUser)
	r.Delete("/api/users/{id}", s.adminDeleteUser)
	r.Post("/api/users/{id}/tfa-reset", s.adminResetTFA)
	r.Post("/api/users/{id}/revoke-sessions", s.adminRevokeSessions)
	r.Get("/api/settings", s.adminGetSettings)
	r.Put("/api/settings", s.adminSaveSettings)
	r.Get("/api/backups", s.adminListBackups)
	r.Post("/api/backups", s.adminTriggerBackups)
	r.Delete("/api/backups", s.adminBatchDeleteBackups)
	r.Get("/api/backups/{id}/download", s.adminDownloadBackup)
	r.Delete("/api/backups/{id}", s.adminDeleteBackup)
	r.Get("/api/dump", s.adminDump)
}

func (s *Server) audit(r *http.Request, action, target string, detail map[string]any) {
	if u := userFrom(r.Context()); u != nil {
		s.store.RecordAudit(r.Context(), u.ID, action, target, detail, s.clientIP(r))
	}
}

func (s *Server) adminIndex(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r.Context())
	if u == nil {
		s.adminLoginPage(w, r)
		return
	}
	if !u.Admin {
		// A normal user may already have a session cookie. Send them to the
		// admin login instead of showing a bare 403, so they can authenticate
		// with an administrator account and replace that session.
		http.Redirect(w, r, "/admin/login?error=notadmin", http.StatusSeeOther)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
	page := strings.ReplaceAll(adminPanelHTML, "__ADMIN_USER__", htmlEscape(u.Name))
	_, _ = w.Write([]byte(page))
}

func (s *Server) adminLoginPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
	_, _ = w.Write([]byte(adminLoginHTML))
}

func (s *Server) adminLogin(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Redirect(w, r, "/admin/login?error=invalid", http.StatusSeeOther)
		return
	}
	login := strings.TrimSpace(r.FormValue("email"))
	password := r.FormValue("password")
	if !s.limit(r, "admin-login:"+s.clientIP(r), 5, 15*time.Minute) {
		http.Redirect(w, r, "/admin/login?error=ratelimit", http.StatusSeeOther)
		return
	}
	u, err := s.store.GetUserByLogin(r.Context(), login)
	if err != nil || !u.Admin || !auth.VerifyPassword(u.PasswordHash, password) {
		http.Redirect(w, r, "/admin/login?error=invalid", http.StatusSeeOther)
		return
	}
	if u.TFA.Enabled {
		// Complete the normal TFA login in the app, then the existing admin
		// session is accepted by /admin.
		http.Redirect(w, r, "/admin/login?error=tfa", http.StatusSeeOther)
		return
	}
	if err := s.issueSession(w, r, u.ID); err != nil {
		http.Error(w, "could not create session", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/admin", http.StatusSeeOther)
}

func (s *Server) adminLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(s.cfg.CookieName); err == nil && c.Value != "" {
		_ = s.store.RevokeSession(r.Context(), c.Value)
	}
	s.clearSessionCookie(w)
	http.Redirect(w, r, "/admin/login", http.StatusSeeOther)
}

func (s *Server) requireAdmin(w http.ResponseWriter, r *http.Request) (*domain.User, bool) {
	u := userFrom(r.Context())
	if viaCookie, _ := r.Context().Value(cookieKey).(bool); !viaCookie {
		s.fail(w, r, domain.Unauthorized("admin access requires a browser session"))
		return nil, false
	}
	if u == nil || !u.Admin {
		s.fail(w, r, domain.Unauthorized("admin access required"))
		return nil, false
	}
	return u, true
}

func (s *Server) adminListUsers(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	items, err := s.store.AdminListUsers(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": true, "items": items})
}

type adminUserRequest struct {
	Name     string `json:"name"`
	Email    string `json:"email"`
	FullName string `json:"fullName"`
	Password string `json:"password"`
	Admin    *bool  `json:"admin"`
}

func (s *Server) adminCreateUser(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	var req adminUserRequest
	if err := decodeJSON(r, &req); err != nil {
		s.fail(w, r, domain.Validation("body", "invalid JSON body"))
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.Email = strings.ToLower(strings.TrimSpace(req.Email))
	if !usernameRe.MatchString(req.Name) || reservedUsername(req.Name) {
		s.fail(w, r, domain.Validation("name", "invalid or reserved username"))
		return
	}
	addr, err := mail.ParseAddress(req.Email)
	if err != nil || addr.Address == "" {
		s.fail(w, r, domain.Validation("email", "invalid email"))
		return
	}
	req.Email = strings.ToLower(addr.Address)
	if len(req.Password) < 8 {
		s.fail(w, r, domain.Validation("password", "password must be at least 8 characters"))
		return
	}
	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		s.fail(w, r, domain.Internal(err))
		return
	}
	u, err := s.store.CreateUser(r.Context(), req.Name, req.Email, req.FullName, hash, s.cfg.UserQuotaBytes)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	_ = s.store.SetEmailConfirmed(r.Context(), u.ID)
	s.audit(r, "admin.user.create", u.Name, map[string]any{"user_id": u.ID, "admin": req.Admin != nil && *req.Admin})
	if req.Admin != nil && *req.Admin {
		_ = s.store.SetAdmin(r.Context(), u.ID, true)
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": true, "item": u})
}

func (s *Server) adminUpdateUser(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		s.fail(w, r, domain.Validation("id", "invalid user id"))
		return
	}
	var req adminUserRequest
	if err := decodeJSON(r, &req); err != nil {
		s.fail(w, r, domain.Validation("body", "invalid JSON body"))
		return
	}
	u, err := s.store.GetUserByID(r.Context(), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	originalEmail := u.Email
	if strings.TrimSpace(req.Name) != "" {
		if !usernameRe.MatchString(req.Name) || (req.Name != u.Name && reservedUsername(req.Name)) {
			s.fail(w, r, domain.Validation("name", "invalid or reserved username"))
			return
		}
		u.Name = strings.TrimSpace(req.Name)
	}
	if strings.TrimSpace(req.Email) != "" {
		email := strings.ToLower(strings.TrimSpace(req.Email))
		if _, err := mail.ParseAddress(email); err != nil {
			s.fail(w, r, domain.Validation("email", "invalid email"))
			return
		}
		u.Email = email
	}
	if strings.TrimSpace(req.FullName) != "" {
		u.FullName = strings.TrimSpace(req.FullName)
	}
	if req.Admin != nil {
		if id == actor.ID && !*req.Admin {
			s.fail(w, r, domain.Validation("admin", "you cannot remove your own admin access"))
			return
		}
		u.Admin = *req.Admin
	}
	if err := s.store.SetUsername(r.Context(), id, u.Name); err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.store.SetFullName(r.Context(), id, u.FullName); err != nil {
		s.fail(w, r, err)
		return
	}
	if !strings.EqualFold(originalEmail, u.Email) {
		if err := s.store.SetEmail(r.Context(), id, u.Email); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	if req.Admin != nil {
		if err := s.store.SetAdmin(r.Context(), id, u.Admin); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	if req.Password != "" {
		if len(req.Password) < 8 {
			s.fail(w, r, domain.Validation("password", "password must be at least 8 characters"))
			return
		}
		hash, err := auth.HashPassword(req.Password)
		if err != nil {
			s.fail(w, r, domain.Internal(err))
			return
		}
		if err := s.store.SetPasswordHash(r.Context(), id, hash); err != nil {
			s.fail(w, r, err)
			return
		}
		_ = s.store.RevokeAllSessions(r.Context(), id)
	}
	s.audit(r, "admin.user.update", strconv.FormatInt(id, 10), map[string]any{"user_id": id})
	writeJSON(w, http.StatusOK, map[string]any{"result": true})
}

func (s *Server) adminDeleteUser(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		s.fail(w, r, domain.Validation("id", "invalid user id"))
		return
	}
	if id == actor.ID {
		s.fail(w, r, domain.Validation("id", "you cannot delete your own account"))
		return
	}
	if err := s.store.AdminDeleteUser(r.Context(), id); err != nil {
		s.fail(w, r, err)
		return
	}
	s.audit(r, "admin.user.delete", strconv.FormatInt(id, 10), map[string]any{"user_id": id})
	writeJSON(w, http.StatusOK, map[string]any{"result": true})
}

func (s *Server) adminResetTFA(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		s.fail(w, r, domain.Validation("id", "invalid user id"))
		return
	}
	state, err := s.store.AdminUserSecurity(r.Context(), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !state.TFAEnabled {
		s.fail(w, r, domain.Validation("tfa", "this user does not have 2FA enabled"))
		return
	}
	if id == actor.ID {
		// Allowed, but deliberate: resetting your own 2FA weakens your own account.
		s.audit(r, "admin.user.tfa_reset.self", strconv.FormatInt(id, 10), map[string]any{"user_id": id})
	}
	if err := s.store.AdminResetTFA(r.Context(), id); err != nil {
		s.fail(w, r, err)
		return
	}
	// The user's enrolled devices and recovery codes are gone; make the change
	// visible to any client holding a stale user object.
	if err := s.store.BumpUserLastAction(r.Context(), id); err != nil {
		s.log.Warn("tfa reset: could not bump last action", "user_id", id, "error", err)
	}
	if u, err := s.store.GetUserByID(r.Context(), id); err == nil && u.Email != "" {
		s.sendEmail(u.Email, "Two-factor authentication was reset",
			"A Boond administrator reset two-factor authentication on your account.\n\n"+
				"Your previous authenticator and recovery codes no longer work. Sign in with your password and set up 2FA again.")
	}
	s.audit(r, "admin.user.tfa_reset", strconv.FormatInt(id, 10), map[string]any{"user_id": id})
	writeJSON(w, http.StatusOK, map[string]any{"result": true})
}

func (s *Server) adminRevokeSessions(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		s.fail(w, r, domain.Validation("id", "invalid user id"))
		return
	}
	if _, err := s.store.AdminUserSecurity(r.Context(), id); err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.store.RevokeAllSessions(r.Context(), id); err != nil {
		s.fail(w, r, err)
		return
	}
	// OAuth access/refresh tokens are a separate credential store and must not
	// outlive the sessions they were minted from.
	revoked, err := s.store.RevokeAllOAuthTokens(r.Context(), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.audit(r, "admin.user.revoke_sessions", strconv.FormatInt(id, 10),
		map[string]any{"user_id": id, "oauth_tokens": revoked})
	writeJSON(w, http.StatusOK, map[string]any{"result": true, "oauthTokens": revoked})
}

func (s *Server) adminGetSettings(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	overrides, err := s.store.Settings(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	items := make([]map[string]any, 0, len(config.EditableEnv))
	for _, key := range config.EditableEnv {
		secret := strings.Contains(key, "PASSWORD") || strings.Contains(key, "SECRET") ||
			strings.Contains(key, "ACCESS_KEY") || key == "BOOND_JWT_SECRET"
		value := os.Getenv(key)
		if secret {
			value = ""
		}
		items = append(items, map[string]any{
			"key": key, "value": value, "overridden": overrides[key] != "", "secret": secret,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": true, "items": items})
}

func (s *Server) adminSaveSettings(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	var values map[string]*string
	if err := decodeJSON(r, &values); err != nil {
		s.fail(w, r, domain.Validation("body", "invalid JSON body"))
		return
	}
	proposed := map[string]string{}
	for key, value := range values {
		if !config.IsEditableEnv(key) {
			continue
		}
		if value == nil {
			continue
		}
		secret := strings.Contains(key, "PASSWORD") || strings.Contains(key, "SECRET") ||
			strings.Contains(key, "ACCESS_KEY") || key == "BOOND_JWT_SECRET"
		if secret && *value == "" {
			continue
		}
		proposed[key] = *value
	}
	if err := config.ValidateOverrides(proposed); err != nil {
		s.fail(w, r, domain.Validation("settings", err.Error()))
		return
	}
	for key, value := range values {
		if !config.IsEditableEnv(key) {
			s.fail(w, r, domain.Validation("key", "not editable: "+key))
			return
		}
		secret := strings.Contains(key, "PASSWORD") || strings.Contains(key, "SECRET") ||
			strings.Contains(key, "ACCESS_KEY") || key == "BOOND_JWT_SECRET"
		if value == nil || (secret && *value == "") {
			if value != nil && *value == "" {
				continue
			}
			_ = s.store.DeleteSetting(r.Context(), key)
			s.audit(r, "admin.setting.delete", key, nil)
			continue
		}
		if secret && *value == "__clear__" {
			_ = s.store.DeleteSetting(r.Context(), key)
			s.audit(r, "admin.setting.delete", key, nil)
			continue
		}
		stored := *value
		if secret {
			sealed, err := auth.Seal(s.cfg.SealingKey, stored)
			if err != nil {
				s.fail(w, r, domain.Internal(err))
				return
			}
			stored = "enc:v1:" + sealed
		}
		if err := s.store.SetSetting(r.Context(), key, stored); err != nil {
			s.fail(w, r, err)
			return
		}
		s.audit(r, "admin.setting.set", key, nil)
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": true, "restartRequired": true})
}

func (s *Server) adminListBackups(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	items, err := s.store.AdminListBackups(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	users, err := s.store.AdminBackupOverview(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var totalSize int64
	for _, b := range items {
		if size, ok := b["size"].(int64); ok {
			totalSize += size
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"result": true, "items": items, "users": users,
		"totals": map[string]any{"backups": len(items), "users": len(users), "size": totalSize},
	})
}

func (s *Server) adminTriggerBackups(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	var req struct {
		UserID  *int64  `json:"userId"`
		UserIDs []int64 `json:"userIds"`
		All     bool    `json:"all"`
	}
	if err := decodeJSON(r, &req); err != nil {
		s.fail(w, r, domain.Validation("body", "invalid JSON body"))
		return
	}
	ids := append([]int64(nil), req.UserIDs...)
	if req.UserID != nil {
		ids = append(ids, *req.UserID)
	}
	if req.All {
		all, err := s.store.ListUserIDs(r.Context())
		if err != nil {
			s.fail(w, r, err)
			return
		}
		ids = all
	}
	seen := map[int64]bool{}
	ids = func() []int64 {
		out := make([]int64, 0, len(ids))
		for _, id := range ids {
			if id > 0 && !seen[id] {
				seen[id] = true
				out = append(out, id)
			}
		}
		return out
	}()
	if len(ids) == 0 {
		s.fail(w, r, domain.Validation("userIds", "choose at least one user"))
		return
	}
	if len(ids) > 100 {
		s.fail(w, r, domain.Validation("userIds", "at most 100 users per request"))
		return
	}
	if s.blobs == nil {
		s.fail(w, r, domain.Internal(errors.New("storage is not configured")))
		return
	}
	jobs := []map[string]any{}
	for _, id := range ids {
		u, err := s.store.GetUserByID(r.Context(), id)
		if err != nil {
			continue
		}
		b, err := s.createBackupRecord(r.Context(), u)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		jobs = append(jobs, map[string]any{"userId": id, "username": u.Name, "backupId": b.ID})
		go s.runAdminBackup(u, b)
	}
	s.audit(r, "admin.backup.trigger", "", map[string]any{"users": len(jobs)})
	writeJSON(w, http.StatusAccepted, map[string]any{"result": true, "jobs": jobs})
}

func (s *Server) runAdminBackup(u *domain.User, b *domain.Backup) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	select {
	case s.backupSlots <- struct{}{}:
		defer func() { <-s.backupSlots }()
	case <-ctx.Done():
		_ = s.store.FinishBackup(context.Background(), u.ID, b.ID, 0, 0, 0, 0, "backup timed out")
		return
	}
	if err := s.fillBackup(ctx, u, b); err != nil {
		s.log.Error("admin backup failed", "user_id", u.ID, "backup_id", b.ID, "error", err)
	}
}

func (s *Server) adminBatchDeleteBackups(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	var req struct {
		IDs []string `json:"ids"`
	}
	if err := decodeJSON(r, &req); err != nil || len(req.IDs) == 0 || len(req.IDs) > 100 {
		s.fail(w, r, domain.Validation("ids", "choose 1–100 backups"))
		return
	}
	deleted, failed := 0, 0
	for _, id := range req.IDs {
		if !backupIDRe.MatchString(id) {
			failed++
			continue
		}
		b, userID, err := s.store.AdminBackup(r.Context(), id)
		if err != nil {
			failed++
			continue
		}
		if _, err := s.store.AdminDeleteBackup(r.Context(), id); err != nil {
			failed++
			continue
		}
		if s.blobs != nil {
			for _, ext := range []string{"html", "csv", "zip"} {
				_ = s.blobs.Delete(fmt.Sprintf("backups/%d/%s/backup.%s", userID, id, ext))
			}
		}
		if b.Destination != "" && b.Destination != "local" {
			if client, err := s.s3ForBackupDestination(r.Context(), userID, b.Destination); err == nil && client != nil {
				_ = client.DeleteBackup(r.Context(), userID, id)
			}
		}
		deleted++
	}
	s.audit(r, "admin.backup.batch_delete", "", map[string]any{"deleted": deleted})
	writeJSON(w, http.StatusOK, map[string]any{"result": true, "deleted": deleted, "failed": failed})
}

func (s *Server) adminDownloadBackup(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	id := chi.URLParam(r, "id")
	b, userID, err := s.store.AdminBackup(r.Context(), id)
	if err != nil || b.Status != "ready" {
		s.fail(w, r, domain.NotFound("backup not found"))
		return
	}
	key := fmt.Sprintf("backups/%d/%s/backup.zip", userID, id)
	s.audit(r, "admin.backup.download", id, map[string]any{"user_id": userID})
	extendWriteDeadline(w, 30*time.Minute)
	if s.blobs == nil {
		s.fail(w, r, domain.NotFound("backup not found"))
		return
	}
	if f, size, err := s.blobs.Open(key); err == nil {
		defer f.Close()
		w.Header().Set("Content-Type", "application/zip")
		w.Header().Set("Content-Disposition", `attachment; filename="boond-backup-`+id+`.zip"`)
		http.ServeContent(w, r, "backup.zip", time.Time{}, io.NewSectionReader(f, 0, size))
		return
	}
	client, err := s.s3ForBackupDestination(r.Context(), userID, b.Destination)
	if err != nil || client == nil {
		s.fail(w, r, domain.NotFound("backup not found"))
		return
	}
	body, err := client.DownloadBackup(r.Context(), userID, id)
	if err != nil {
		s.fail(w, r, domain.NotFound("backup not found"))
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="boond-backup-`+id+`.zip"`)
	_, _ = w.Write(body)
}

func (s *Server) adminDeleteBackup(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	id := chi.URLParam(r, "id")
	b, userID, lookupErr := s.store.AdminBackup(r.Context(), id)
	if lookupErr != nil {
		s.fail(w, r, lookupErr)
		return
	}
	userID, err := s.store.AdminDeleteBackup(r.Context(), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if s.blobs != nil {
		for _, ext := range []string{"html", "csv", "zip"} {
			_ = s.blobs.Delete(fmt.Sprintf("backups/%d/%s/backup.%s", userID, id, ext))
		}
	}
	if b.Destination != "" && b.Destination != "local" {
		if client, err := s.s3ForBackupDestination(r.Context(), userID, b.Destination); err == nil && client != nil {
			_ = client.DeleteBackup(r.Context(), userID, id)
		}
	}
	s.audit(r, "admin.backup.delete", id, map[string]any{"user_id": userID})
	writeJSON(w, http.StatusOK, map[string]any{"result": true})
}

func (s *Server) adminDump(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r); !ok {
		return
	}
	if site := r.Header.Get("Sec-Fetch-Site"); site == "cross-site" {
		s.fail(w, r, domain.Forbidden("cross-site dump is not allowed"))
		return
	}
	s.audit(r, "admin.dump", "", nil)
	path, err := exec.LookPath("pg_dump")
	if err != nil {
		s.fail(w, r, domain.Unsupported("pg_dump is not installed in this image"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
	defer cancel()
	dbURL, err := url.Parse(s.cfg.DatabaseURL)
	if err != nil {
		s.fail(w, r, domain.Internal(err))
		return
	}
	password := ""
	if dbURL.User != nil {
		password, _ = dbURL.User.Password()
		dbURL.User = url.User(dbURL.User.Username())
	}
	cmd := exec.CommandContext(ctx, path, "--dbname="+dbURL.String(), "--no-owner", "--no-acl")
	cmd.Env = append(os.Environ(), "PGPASSWORD="+password)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		s.fail(w, r, domain.Internal(err))
		return
	}
	w.Header().Set("Content-Type", "application/sql")
	w.Header().Set("Content-Disposition", `attachment; filename="boond-`+time.Now().UTC().Format("20060102-150405")+`.sql"`)
	if err := cmd.Start(); err != nil {
		s.fail(w, r, domain.Internal(err))
		return
	}
	if _, err := io.Copy(w, stdout); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return
	}
	if err := cmd.Wait(); err != nil {
		s.log.Error("pg_dump failed", "error", err, "stderr", stderr.String())
	}
}

func htmlEscape(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&#34;", "'", "&#39;")
	return r.Replace(s)
}

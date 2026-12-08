package httpapi

import (
	"encoding/json"
	"net/http"
	"net/mail"
	"strings"
	"time"

	"github.com/boond-dev/server/internal/auth"
	"github.com/boond-dev/server/internal/domain"
	"github.com/boond-dev/server/internal/platform"
)

func (s *Server) getUser(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": true, "user": u})
}

func (s *Server) updateUser(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireSessionUser(w, r)
	if !ok {
		return
	}
	oldEmail := u.Email
	m, err := s.decodeMap(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if raw, ok := m["fullName"]; ok {
		var v string
		if json.Unmarshal(raw, &v) != nil || strings.TrimSpace(v) == "" {
			s.fail(w, r, domain.Validation("fullName", "fullName is required"))
			return
		}
		u.FullName = strings.TrimSpace(v)
	}
	if raw, ok := m["name"]; ok {
		var v string
		if json.Unmarshal(raw, &v) != nil || !usernameRe.MatchString(v) || (v != u.Name && reservedUsername(v)) {
			s.fail(w, r, domain.Validation("name", "invalid or reserved username"))
			return
		}
		u.Name = v
	}
	emailChanged := false
	if raw, ok := m["email"]; ok {
		var v string
		if json.Unmarshal(raw, &v) != nil {
			s.fail(w, r, domain.Validation("email", "invalid email"))
			return
		}
		v = strings.ToLower(strings.TrimSpace(v))
		addr, err := mail.ParseAddress(v)
		if err != nil || addr.Address == "" {
			s.fail(w, r, domain.Validation("email", "invalid email"))
			return
		}
		v = strings.ToLower(addr.Address)
		if v != u.Email {
			u.Email = v
			u.EmailMD5 = platform.EmailMD5(v)
			u.EmailConfirmed = false
			emailChanged = true
		}
	}
	if raw, ok := m["avatar"]; ok {
		var v string
		if json.Unmarshal(raw, &v) != nil || (v != "" && !validateMediaURL(v)) {
			s.fail(w, r, domain.Validation("avatar", "avatar must be an https URL"))
			return
		}
		u.Avatar = v
	}
	if raw, ok := m["config"]; ok {
		var cfg map[string]any
		if err := json.Unmarshal(raw, &cfg); err != nil {
			s.fail(w, r, domain.Validation("config", "invalid config"))
			return
		}
		if u.Config == nil {
			u.Config = map[string]any{}
		}
		for k, v := range cfg {
			u.Config[k] = v
		}
		rawConfig, _ := json.Marshal(u.Config)
		if int64(len(rawConfig)) > s.cfg.MaxConfigBytes || len(u.Config) > 500 {
			s.fail(w, r, domain.NewError(http.StatusRequestEntityTooLarge, "config_too_large", "config is too large"))
			return
		}
	}
	var groups *[]domain.Group
	if raw, ok := m["groups"]; ok {
		var g []domain.Group
		if err := json.Unmarshal(raw, &g); err != nil {
			s.fail(w, r, domain.Validation("groups", "invalid groups"))
			return
		}
		groups = &g
	}
	newPassword := ""
	if raw, ok := m["newpassword"]; ok {
		_ = json.Unmarshal(raw, &newPassword)
	}
	passwordChanged := false
	if emailChanged || newPassword != "" {
		var old string
		if raw, ok := m["oldpassword"]; ok {
			_ = json.Unmarshal(raw, &old)
		}
		if !auth.VerifyPassword(u.PasswordHash, old) {
			s.fail(w, r, domain.Validation("oldpassword", "oldpassword incorrect"))
			return
		}
		if u.TFA.Enabled {
			var code string
			if raw, ok := m["tfacode"]; ok {
				_ = json.Unmarshal(raw, &code)
			}
			if !s.verifyTFA(r, u, code) {
				s.fail(w, r, domain.Unauthorized("valid 2FA code required"))
				return
			}
		}
	}
	if newPassword != "" {
		if len(newPassword) < 8 || len(newPassword) > 256 {
			s.fail(w, r, domain.Validation("newpassword", "password must be 8–256 characters"))
			return
		}
		hash, err := auth.HashPassword(newPassword)
		if err != nil {
			s.fail(w, r, domain.Internal(err))
			return
		}
		u.PasswordHash = hash
		passwordChanged = true
	}
	if err := s.store.UpdateUserProfile(r.Context(), u.ID, u.Name, u.FullName, u.Email,
		u.EmailMD5, u.EmailConfirmed, u.Avatar, u.Config); err != nil {
		s.fail(w, r, err)
		return
	}
	if passwordChanged || emailChanged {
		if passwordChanged {
			if err := s.store.SetPasswordHash(r.Context(), u.ID, u.PasswordHash); err != nil {
				s.fail(w, r, err)
				return
			}
		}
		// Both a password change and an email change invalidate other sessions:
		// whoever was signed in with the old credentials must sign in again.
		_ = s.store.RevokeAllSessions(r.Context(), u.ID)
		_ = s.issueSession(w, r, u.ID)
	}
	if groups != nil {
		if err := s.store.ReplaceGroups(r.Context(), u.ID, *groups); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	if emailChanged {
		if token, err := s.store.CreateEmailToken(r.Context(), u.ID, "confirm", u.Email, nil, 24*time.Hour); err == nil {
			link := strings.TrimRight(s.cfg.AppURL.String(), "/") + "/account/confirm/" + token
			s.sendEmail(u.Email, "Confirm your new Boond email", "Confirm your new email address:\n\n"+link)
		}
		// Warn the previous address too: it is the only one guaranteed to reach
		// the real owner if the change was made with a stolen session.
		if oldEmail != "" && !strings.EqualFold(oldEmail, u.Email) {
			s.sendEmail(oldEmail, "Your Boond email address was changed",
				"The email address on your Boond account was changed to "+u.Email+".\n\nIf you did not do this, reset your password immediately.")
		}
	}
	fresh, err := s.store.GetUserByID(r.Context(), u.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": true, "user": fresh})
}

func (s *Server) sessionsList(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireSessionUser(w, r)
	if !ok {
		return
	}
	var hash []byte
	if c, err := r.Cookie(s.cfg.CookieName); err == nil {
		hash = auth.HashToken(c.Value)
	}
	items, err := s.store.ListSessions(r.Context(), u.ID, hash)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": true, "items": items})
}

func (s *Server) revokeSession(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireSessionUser(w, r)
	if !ok {
		return
	}
	if err := s.store.RevokeSessionByID(r.Context(), u.ID, pathParam(r, "id")); err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": true})
}

func (s *Server) userStats(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	st, err := s.store.Stats(r.Context(), u.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) subscription(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireUser(w, r); !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"result": true, "plan": "boond", "status": "active", "pro": true,
		"gateway": map[string]any{}, "links": map[string]any{},
		"currentPeriodEnd": nil, "cancelAtPeriodEnd": false,
	})
}

func (s *Server) iapStub(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireUser(w, r); !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": true, "valid": false})
}

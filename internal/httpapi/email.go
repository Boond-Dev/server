package httpapi

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/boond-dev/server/internal/auth"
	"github.com/boond-dev/server/internal/domain"
)

func (s *Server) forgotPassword(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email string `json:"email"`
	}
	if err := decodeJSON(r, &req); err != nil {
		s.fail(w, r, domain.Validation("body", "invalid JSON body"))
		return
	}
	req.Email = strings.TrimSpace(req.Email)
	// Per (IP, account) so one attacker cannot exhaust the victim's quota and lock
	// them out of resetting, plus a loose per-account cap against mailbombing.
	if !s.limit(r, hashedRateKey("forgot-account:"+s.clientIP(r)+":", strings.ToLower(req.Email)), 3, time.Hour) ||
		!s.limit(r, hashedRateKey("forgot-account-any:", strings.ToLower(req.Email)), 12, time.Hour) {
		s.fail(w, r, domain.NewError(http.StatusTooManyRequests, "rate_limit", "too many reset requests"))
		return
	}
	if u, err := s.store.GetUserByLogin(r.Context(), req.Email); err == nil {
		if token, err := s.store.CreateEmailToken(r.Context(), u.ID, "reset", u.Email, nil, time.Hour); err == nil {
			link := strings.TrimRight(s.cfg.AppURL.String(), "/") + "/account/recover/" + token
			s.sendEmail(u.Email, "Reset your Boond password", "Open this link to reset your password:\n\n"+link+"\n\nThis link expires in one hour.")
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": true})
}

func (s *Server) recoverPassword(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Token    string `json:"token"`
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &req); err != nil {
		s.fail(w, r, domain.Validation("body", "invalid JSON body"))
		return
	}
	if len(req.Password) < 8 {
		s.fail(w, r, domain.Validation("password", "password must be at least 8 characters"))
		return
	}
	tok, err := s.store.ConsumeEmailToken(r.Context(), req.Token, "reset")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		s.fail(w, r, domain.Internal(err))
		return
	}
	if err := s.store.SetPasswordHash(r.Context(), tok.UserID, hash); err != nil {
		s.fail(w, r, domain.Internal(err))
		return
	}
	// Any other outstanding reset link must stop working once the password has
	// been changed.
	_ = s.store.DeleteEmailTokens(r.Context(), tok.UserID, "reset")
	_ = s.store.RevokeAllSessions(r.Context(), tok.UserID)
	writeJSON(w, http.StatusOK, map[string]any{"result": true, "email": tok.Email})
}

func (s *Server) sendEmail(to, subject, body string) {
	if s.mailer == nil || !s.mailer.Configured() {
		s.log.Warn("smtp is not configured; email not sent", "to", to, "subject", subject)
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := s.mailer.Send(ctx, to, subject, body); err != nil {
			s.log.Error("send email", "to", to, "subject", subject, "error", err)
		}
	}()
}

func (s *Server) confirmEmail(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Token string `json:"token"`
	}
	if err := decodeJSON(r, &req); err != nil {
		s.fail(w, r, domain.Validation("body", "invalid JSON body"))
		return
	}
	tok, err := s.store.ConsumeEmailToken(r.Context(), req.Token, "confirm")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// The token carries the address it was sent to. If the account has since
	// changed email, an old link must not be able to confirm the new address.
	if u, err := s.store.GetUserByID(r.Context(), tok.UserID); err == nil && u != nil &&
		tok.Email != "" && !strings.EqualFold(u.Email, tok.Email) {
		s.fail(w, r, domain.Validation("token", "this confirmation link is for a previous email address"))
		return
	}
	if err := s.store.SetEmailConfirmed(r.Context(), tok.UserID); err != nil {
		s.fail(w, r, domain.Internal(err))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": true})
}

func (s *Server) sendEmailConfirm(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	if u.EmailConfirmed {
		writeJSON(w, http.StatusOK, map[string]any{"result": true})
		return
	}
	token, err := s.store.CreateEmailToken(r.Context(), u.ID, "confirm", u.Email, nil, 24*time.Hour)
	if err != nil {
		s.fail(w, r, domain.Internal(err))
		return
	}
	link := strings.TrimRight(s.cfg.AppURL.String(), "/") + "/account/confirm/" + token
	s.sendEmail(u.Email, "Confirm your Boond email", "Open this link to confirm your email address:\n\n"+link+"\n\nThis link expires in 24 hours.")
	writeJSON(w, http.StatusOK, map[string]any{"result": true})
}

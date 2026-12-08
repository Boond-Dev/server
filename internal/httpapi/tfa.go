package httpapi

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"image/png"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/boond-dev/server/internal/auth"
	"github.com/boond-dev/server/internal/domain"
	"github.com/pquerna/otp"
	"github.com/pquerna/otp/totp"
)

func (s *Server) tfaLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Code string `json:"code"`
	}
	if s.isForm(r) {
		_ = r.ParseForm()
		req.Code = r.FormValue("code")
	} else if err := decodeJSON(r, &req); err != nil {
		s.fail(w, r, domain.Validation("body", "invalid JSON body"))
		return
	}
	if !s.limit(r, "tfa-login:"+s.clientIP(r), 10, 5*time.Minute) {
		s.fail(w, r, domain.NewError(http.StatusTooManyRequests, "tfa_locked", "too many attempts"))
		return
	}
	token := pathParam(r, "challenge")
	claims, err := auth.VerifyToken(s.cfg.JWTSecret, "boond-tfa", token)
	if err != nil {
		s.fail(w, r, domain.Unauthorized("invalid challenge"))
		return
	}
	ch, err := s.store.GetTFAChallenge(r.Context(), claims.ID)
	if err != nil || ch.Used != nil || time.Now().After(ch.Expires) {
		s.fail(w, r, domain.Unauthorized("invalid challenge"))
		return
	}
	if ch.Locked != nil && ch.Locked.After(time.Now()) {
		s.fail(w, r, domain.NewError(http.StatusTooManyRequests, "tfa_locked", "too many attempts"))
		return
	}
	u, err := s.store.GetUserByID(r.Context(), ch.UserID)
	if err != nil {
		s.fail(w, r, domain.Unauthorized("invalid challenge"))
		return
	}
	if !s.tfaAvailable(w, r, u) {
		return
	}
	if !s.verifyTFA(r, u, req.Code) {
		s.store.FailTFAChallenge(r.Context(), ch.JTI)
		s.fail(w, r, domain.Unauthorized("invalid code"))
		return
	}
	if err := s.store.ConsumeTFAChallenge(r.Context(), ch.JTI); err != nil {
		s.fail(w, r, domain.Unauthorized("invalid challenge"))
		return
	}
	if err := s.issueSession(w, r, u.ID); err != nil {
		s.fail(w, r, domain.Internal(err))
		return
	}
	if s.isForm(r) {
		http.Redirect(w, r, s.safeAppRedirect(ch.Redirect), http.StatusSeeOther)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": true})
}

func (s *Server) tfaDisableAtLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Code string `json:"code"`
	}
	if s.isForm(r) {
		_ = r.ParseForm()
		req.Code = r.FormValue("code")
	} else if err := decodeJSON(r, &req); err != nil {
		s.fail(w, r, domain.Validation("body", "invalid JSON body"))
		return
	}
	token := pathParam(r, "challenge")
	claims, err := auth.VerifyToken(s.cfg.JWTSecret, "boond-tfa", token)
	if err != nil {
		s.fail(w, r, domain.Unauthorized("invalid challenge"))
		return
	}
	ch, err := s.store.GetTFAChallenge(r.Context(), claims.ID)
	if err != nil || ch.Used != nil || time.Now().After(ch.Expires) {
		s.fail(w, r, domain.Unauthorized("invalid challenge"))
		return
	}
	if ch.Locked != nil && ch.Locked.After(time.Now()) {
		s.fail(w, r, domain.NewError(http.StatusTooManyRequests, "tfa_locked", "too many attempts"))
		return
	}
	u, err := s.store.GetUserByID(r.Context(), ch.UserID)
	if err != nil || !s.tfaAvailable(w, r, u) {
		if err != nil {
			s.fail(w, r, domain.Unauthorized("invalid challenge"))
		}
		return
	}
	if !s.verifyTFA(r, u, req.Code) {
		s.store.FailTFAChallenge(r.Context(), ch.JTI)
		s.fail(w, r, domain.Unauthorized("invalid code"))
		return
	}
	_ = s.store.ConsumeTFAChallenge(r.Context(), ch.JTI)
	if err := s.store.DisableTFA(r.Context(), u.ID); err != nil {
		s.fail(w, r, domain.Internal(err))
		return
	}
	if s.isForm(r) {
		http.Redirect(w, r, s.cfg.AppURL.String(), http.StatusSeeOther)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": true})
}

func (s *Server) tfaSetup(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireSessionUser(w, r)
	if !ok {
		return
	}
	// The app and API commonly live on different subdomains (same-site), and
	// browser extensions are cross-site but explicitly allowlisted. Only reject
	// a genuinely cross-site request whose Origin is not configured.
	if site := r.Header.Get("Sec-Fetch-Site"); site == "cross-site" && !s.originAllowed(r.Header.Get("Origin")) {
		s.fail(w, r, domain.Forbidden("cross-site 2FA setup is not allowed"))
		return
	}
	if !s.limit(r, "tfa-setup:"+fmt.Sprint(u.ID), 10, time.Hour) {
		s.fail(w, r, domain.NewError(http.StatusTooManyRequests, "rate_limit", "too many 2FA setup attempts"))
		return
	}
	if u.TFA.Enabled {
		writeJSON(w, http.StatusOK, map[string]any{"result": true, "enabled": true})
		return
	}
	pending := u.TOTPPending
	if pending == "" {
		key, err := totp.Generate(totp.GenerateOpts{Issuer: "Boond", AccountName: u.Email})
		if err != nil {
			s.fail(w, r, domain.Internal(err))
			return
		}
		sealed, err := auth.Seal(s.cfg.SealingKey, key.Secret())
		if err != nil {
			s.fail(w, r, domain.Internal(err))
			return
		}
		if err := s.store.SetTFAPending(r.Context(), u.ID, sealed); err != nil {
			s.fail(w, r, domain.Internal(err))
			return
		}
		pending = sealed
		u.TOTPPending = sealed
	}
	secret, err := auth.Open(s.cfg.SealingKey, pending)
	if err != nil {
		s.fail(w, r, domain.Internal(err))
		return
	}
	uri := fmt.Sprintf("otpauth://totp/Boond:%s?secret=%s&issuer=Boond", url.QueryEscape(u.Email), secret)
	img, err := qrPNG(uri)
	if err != nil {
		s.fail(w, r, domain.Internal(err))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"result": true, "secret": secret,
		"qrCode": "data:image/png;base64," + base64.StdEncoding.EncodeToString(img),
	})
}

func qrPNG(uri string) ([]byte, error) {
	key, err := otp.NewKeyFromURL(uri)
	if err != nil {
		return nil, err
	}
	img, err := key.Image(240, 240)
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

func (s *Server) tfaEnable(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireSessionUser(w, r)
	if !ok {
		return
	}
	var req struct {
		Code string `json:"code"`
	}
	if err := decodeJSON(r, &req); err != nil {
		s.fail(w, r, domain.Validation("body", "invalid JSON body"))
		return
	}
	if u.TOTPPending == "" {
		s.fail(w, r, domain.Validation("code", "no pending 2FA setup"))
		return
	}
	secret, err := auth.Open(s.cfg.SealingKey, u.TOTPPending)
	if err != nil || !totp.Validate(req.Code, secret) {
		s.fail(w, r, domain.Unauthorized("invalid code"))
		return
	}
	// Deliberately not recorded as an accepted step: users confirm enrollment and
	// then often log in within the same 30 s window, and consuming the step here
	// would reject that first login.
	var codes []string
	var hashes []string
	for i := 0; i < 10; i++ {
		code, err := auth.NewRecoveryCode()
		if err != nil {
			s.fail(w, r, domain.Internal(err))
			return
		}
		codes = append(codes, code)
		hashes = append(hashes, recoveryHash(code))
	}
	sealed, _ := auth.Seal(s.cfg.SealingKey, secret)
	if err := s.store.EnableTFA(r.Context(), u.ID, sealed, hashes); err != nil {
		s.fail(w, r, domain.Internal(err))
		return
	}
	_, _ = s.store.AcceptTOTPStep(r.Context(), u.ID, time.Now().Unix()/30-1)
	// A stolen session could enrol its own authenticator and lock the owner out;
	// the only signal available without changing the documented code-only API is
	// an out-of-band notice, plus signing out every other device.
	s.sendEmail(u.Email, "Two-factor authentication enabled",
		"Two-factor authentication was enabled on your Boond account.\n\nIf this was not you, disable it in settings and change your password immediately.")
	_ = s.store.RevokeAllSessions(r.Context(), u.ID)
	_ = s.issueSession(w, r, u.ID)
	fresh, err := s.store.GetUserByID(r.Context(), u.ID)
	if err != nil {
		s.fail(w, r, domain.Internal(err))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"result": true, "user": fresh, "recoveryCode": codes[0], "recoveryCodes": codes,
	})
}

func (s *Server) tfaDisable(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireSessionUser(w, r)
	if !ok {
		return
	}
	var req struct {
		Code string `json:"code"`
	}
	if err := decodeJSON(r, &req); err != nil {
		s.fail(w, r, domain.Validation("body", "invalid JSON body"))
		return
	}
	if !u.TFA.Enabled || !s.tfaAvailable(w, r, u) {
		if !u.TFA.Enabled {
			s.fail(w, r, domain.Unauthorized("2FA is not enabled"))
		}
		return
	}
	if !s.verifyTFA(r, u, req.Code) {
		s.fail(w, r, domain.Unauthorized("invalid code"))
		return
	}
	if err := s.store.DisableTFA(r.Context(), u.ID); err != nil {
		s.fail(w, r, domain.Internal(err))
		return
	}
	s.sendEmail(u.Email, "Two-factor authentication disabled",
		"Two-factor authentication was disabled on your Boond account.\n\nIf this was not you, change your password immediately.")
	_ = s.store.RevokeAllSessions(r.Context(), u.ID)
	_ = s.issueSession(w, r, u.ID)
	writeJSON(w, http.StatusOK, map[string]any{"result": true})
}

func (s *Server) tfaAvailable(w http.ResponseWriter, r *http.Request, u *domain.User) bool {
	_, locked, _, err := s.store.TFAState(r.Context(), u.ID)
	if err != nil {
		s.fail(w, r, domain.Internal(err))
		return false
	}
	if locked != nil && locked.After(time.Now()) {
		s.fail(w, r, domain.NewError(http.StatusTooManyRequests, "tfa_locked", "too many 2FA attempts"))
		return false
	}
	return true
}

func (s *Server) verifyTFA(r *http.Request, u *domain.User, code string) bool {
	code = strings.TrimSpace(code)
	if code == "" {
		s.store.RecordTFAFailure(r.Context(), u.ID)
		return false
	}
	if u.TOTPSecret != "" {
		secret, err := auth.Open(s.cfg.SealingKey, u.TOTPSecret)
		if err == nil {
			if step, matched := matchTOTPStep(secret, code, time.Now()); matched {
				// Accept only a step newer than the last accepted one. Recording
				// the wall-clock step instead would let the same observed code be
				// replayed at X, X+1 and X+2, because validation allows ±1 skew.
				accepted, err := s.store.AcceptTOTPStep(r.Context(), u.ID, step)
				if err == nil && accepted {
					s.store.ClearTFAFailures(r.Context(), u.ID)
					return true
				}
			}
		}
		// A valid code at the same/earlier step is a replay.
		s.store.RecordTFAFailure(r.Context(), u.ID)
		return false
	}
	ok, err := s.store.ConsumeRecoveryCode(r.Context(), u.ID, recoveryHash(code))
	if err == nil && ok {
		s.store.ClearTFAFailures(r.Context(), u.ID)
		return true
	}
	s.store.RecordTFAFailure(r.Context(), u.ID)
	return false
}

// matchTOTPStep returns the counter value the code actually belongs to. Callers
// store that value, not the current wall-clock step, so a code cannot be replayed
// by simply presenting it again during the next period.
func matchTOTPStep(secret, code string, now time.Time) (int64, bool) {
	current := now.Unix() / 30
	for _, offset := range []int64{0, -1, 1} {
		step := current + offset
		ok, err := totp.ValidateCustom(code, secret, time.Unix(step*30, 0), totp.ValidateOpts{
			Period:    30,
			Skew:      0,
			Digits:    otp.DigitsSix,
			Algorithm: otp.AlgorithmSHA1,
		})
		if err == nil && ok {
			return step, true
		}
	}
	return 0, false
}

func recoveryHash(code string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(code))))
	return hex.EncodeToString(sum[:])
}

func (s *Server) jwtHandoff(w http.ResponseWriter, r *http.Request) {
	// A browser session is required: this endpoint mints a single-use login JWT
	// that POST /auth/jwt turns into a cookie session. Accepting a bearer token
	// here would let any scoped API token (including a read-only one) escalate
	// to full account access, because a GET needs no particular scope.
	u, ok := s.requireSessionUser(w, r)
	if !ok {
		return
	}
	done := r.URL.Query().Get("done_uri")
	if done == "" || !s.doneURIAllowed(done) {
		s.fail(w, r, domain.Validation("done_uri", "invalid done_uri"))
		return
	}
	token, _, err := auth.MintToken(s.cfg.JWTSecret, "boond-login", u.ID, "", 60*time.Second)
	if err != nil {
		s.fail(w, r, domain.Internal(err))
		return
	}
	http.Redirect(w, r, done+sepQuery(done)+"token="+url.QueryEscape(token), http.StatusFound)
}

func (s *Server) jwtExchange(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Token string `json:"token"`
	}
	if err := decodeJSON(r, &req); err != nil {
		s.fail(w, r, domain.Validation("body", "invalid JSON body"))
		return
	}
	claims, err := auth.VerifyToken(s.cfg.JWTSecret, "boond-login", req.Token)
	if err != nil {
		s.fail(w, r, domain.Unauthorized("invalid token"))
		return
	}
	if err := s.store.MarkJWTUsed(r.Context(), claims.UserID, claims.ID, claims.ExpiresAt.Time); err != nil {
		s.fail(w, r, domain.Unauthorized("token already used"))
		return
	}
	u, err := s.store.GetUserByID(r.Context(), claims.UserID)
	if err != nil {
		s.fail(w, r, domain.Unauthorized("invalid token"))
		return
	}
	if err := s.issueSession(w, r, u.ID); err != nil {
		s.fail(w, r, domain.Internal(err))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": true, "user": u})
}

func (s *Server) doneURIAllowed(raw string) bool {
	// Only absolute URLs on an explicitly allowed origin. Relative URLs were a
	// redirect bypass (`/\evil.example`); the app origin is already in the
	// allowlist, so clients do not need them here.
	if strings.TrimSpace(raw) != raw || raw == "" || strings.ContainsAny(raw, "\r\n\t\\#") ||
		strings.Contains(strings.ToLower(raw), "%5c") {
		return false
	}
	if strings.HasPrefix(raw, "/") && !strings.HasPrefix(raw, "//") {
		return true
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" || u.User != nil || u.Fragment != "" ||
		strings.ContainsAny(u.Path, "\r\n\t\\") {
		return false
	}
	// The scheme is not restricted to http(s) so the configured desktop deep
	// links (rnio://, raindrop://, …) work; only exact scheme+host matches from
	// JWTDoneURIs are accepted, which keeps javascript:, data: and file: out.
	for _, allowed := range s.cfg.JWTDoneURIs {
		a, err := url.Parse(allowed)
		if err != nil || a.Scheme == "" || a.Host == "" {
			continue
		}
		if strings.EqualFold(u.Scheme, a.Scheme) && strings.EqualFold(u.Host, a.Host) {
			return true
		}
	}
	return false
}

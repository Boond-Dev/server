package httpapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/boond-dev/server/internal/auth"
	"github.com/boond-dev/server/internal/blob"
	"github.com/boond-dev/server/internal/config"
	"github.com/boond-dev/server/internal/domain"
	"github.com/boond-dev/server/internal/mailer"
	"github.com/boond-dev/server/internal/platform"
	"github.com/boond-dev/server/internal/s3backup"
	"github.com/boond-dev/server/internal/store"
	"github.com/go-chi/chi/v5"
)

type ctxKey string

const (
	userKey    ctxKey = "user"
	cookieKey  ctxKey = "cookie-auth"
	scopeKey   ctxKey = "oauth-scopes"
	requestKey ctxKey = "request-id"
)

type Server struct {
	cfg           config.Config
	store         *store.Store
	blobs         *blob.Local
	log           *slog.Logger
	router        http.Handler
	limiter       *limiter
	trusted       []*net.IPNet
	mailer        *mailer.Mailer
	s3            *s3backup.Client
	iconMu        sync.Mutex
	iconCache     map[string]iconCacheEntry
	imageSlots    chan struct{}
	backupSlots   chan struct{}
	archiveJobs   chan archiveJob
	archiveOnce   sync.Once
	archiveMu     sync.Mutex
	archiveUsers  map[int64]int
	metadataJobs  chan metadataJob
	metadataOnce  sync.Once
	metadataMu    sync.Mutex
	metadataUsers map[int64]int
	touchMu       sync.Mutex
	touchedAt     map[string]time.Time
}

type limiter struct {
	mu      sync.Mutex
	windows map[string]*window
	limit   int
}

type window struct {
	start time.Time
	count int
}

func New(cfg config.Config, st *store.Store, log *slog.Logger) *Server {
	if log == nil {
		log = slog.Default()
	}
	var s3 *s3backup.Client
	if cfg.S3Enabled {
		s3 = s3backup.New(cfg.S3Endpoint, cfg.S3Region, cfg.S3Bucket, cfg.S3Prefix,
			cfg.S3AccessKey, cfg.S3SecretKey, cfg.S3PathStyle, cfg.S3SSE)
	}
	s := &Server{
		cfg: cfg, store: st, log: log, s3: s3,
		limiter:       &limiter{windows: map[string]*window{}, limit: cfg.RateLimitPerMin},
		mailer:        mailer.New(cfg.SMTPHost, cfg.SMTPPort, cfg.SMTPUsername, cfg.SMTPPassword, cfg.SMTPFrom, cfg.SMTPImplicitTLS, cfg.SMTPStartTLS),
		iconCache:     map[string]iconCacheEntry{},
		imageSlots:    make(chan struct{}, 2),
		backupSlots:   make(chan struct{}, 1),
		archiveJobs:   make(chan archiveJob, 4096),
		archiveUsers:  map[int64]int{},
		metadataJobs:  make(chan metadataJob, 512),
		metadataUsers: map[int64]int{},
	}
	for _, raw := range cfg.TrustedProxies {
		if _, network, err := net.ParseCIDR(raw); err == nil {
			s.trusted = append(s.trusted, network)
		}
	}
	if cfg.StoragePath != "" {
		if b, err := blob.NewLocal(cfg.StoragePath); err == nil {
			s.blobs = b
		} else {
			log.Error("storage disabled", "error", err, "path", cfg.StoragePath)
		}
	}
	s.router = s.routes()
	return s
}

func (s *Server) Handler() http.Handler { return s.router }

func (s *Server) routes() http.Handler {
	r := chi.NewRouter()
	r.Use(s.recoverer)
	r.Use(s.requestID)
	r.Use(s.logRequests)
	r.Use(s.securityHeaders)
	r.Use(s.cors)
	r.Use(s.bodyLimit)
	r.Use(s.collectionAccessCache)
	// rateLimit runs after authenticate so it can key on the authenticated user;
	// before it, the per-user branch was unreachable and every client behind one
	// NAT shared a single bucket.
	r.Use(s.authenticate)
	r.Use(s.rateLimit)
	r.Use(s.csrf)

	r.Get("/healthz", s.health)
	r.Get("/readyz", s.ready)
	r.Get("/version", s.version)
	r.Get("/openapi.json", s.openAPIJSON)
	r.Get("/docs", s.openAPIDocsPage)
	r.Get("/docs/", s.openAPIDocsPage)
	r.Get("/robots.txt", s.robots)
	r.Get("/sitemap.xml", s.sitemap)
	r.Get("/favicon.ico", s.boondFavicon)
	r.Get("/favicon.svg", s.boondFaviconSVG)
	r.Get("/favicon/{domain}", s.favicon)
	r.Get("/render", s.render)
	r.Get("/render/*", s.render)
	r.Get("/media/*", s.media)

	r.Get("/p/{username}/{slug}", s.publicCollection)
	r.Get("/p/{username}/{slug}/share", s.publicCollection)
	r.Get("/p/{username}/{slug}/feed", s.publicFeed)
	r.Get("/p/{username}/{slug}/view/{view}", s.publicCollection)
	r.Get("/{username}/{slug}/share", s.publicCollection)
	r.Get("/{username}/{slug}/feed", s.publicFeed)
	r.Get("/{username}/{slug}/view/{view}", s.publicCollection)
	r.Get("/{username}/{slug}", s.publicCollection)
	r.Get("/{slug}", s.publicCollectionHost)

	r.Route("/admin", s.adminRoutes)
	r.Route("/v1", s.apiRoutes)
	r.Route("/rest/v1", s.apiRoutes)
	r.NotFound(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/v2") || strings.HasPrefix(r.URL.Path, "/rest/v2") {
			s.aiNotImplemented(w)
			return
		}
		s.fail(w, r, domain.NotFound("not found"))
	})
	r.MethodNotAllowed(func(w http.ResponseWriter, r *http.Request) {
		s.fail(w, r, domain.NewError(http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed"))
	})
	return r
}

func (s *Server) apiRoutes(r chi.Router) {
	r.Route("/auth", s.authRoutes)
	r.Route("/user", s.userRoutes)
	r.Route("/oauth", s.oauthRoutes)
	r.Route("/collections", s.collectionsRoutes)
	r.Route("/collection", s.collectionRoutes)
	r.Route("/raindrops", s.raindropsRoutes)
	r.Route("/raindrop", s.raindropRoutes)
	r.Route("/tags", s.tagsRoutes)
	r.Get("/tag", s.legacyTagDelete)
	r.Get("/collaborators/join", s.joinByToken)
	r.Route("/filters", s.filtersRoutes)
	r.Route("/import", s.importRoutes)
	r.Get("/backups", s.backupsList)
	r.Get("/backup", s.backupGenerate)
	r.Post("/backup", s.backupGenerate)
	r.Get("/backup/{id}.{format}", s.backupDownload)
	r.Post("/backup/{id}/s3", s.uploadBackupToS3)
	r.Delete("/backup/{id}/s3", s.deleteBackupFromS3)
	r.Get("/highlights", s.highlightsList)
	r.Get("/highlights/{collectionId}", s.highlightsList)
	r.Get("/icons/font/{pack}", s.iconFont)
	r.Get("/icons/cover/{pack}/{key}", s.iconCover)
	r.HandleFunc("/ai/*", func(w http.ResponseWriter, r *http.Request) { s.aiNotImplemented(w) })
}

func (s *Server) authRoutes(r chi.Router) {
	r.Get("/config", s.authConfig)
	r.Post("/email/signup", s.signup)
	r.Post("/email/login", s.login)
	r.Post("/email/lost", s.forgotPassword)
	r.Post("/email/recover", s.recoverPassword)
	r.Post("/email/confirm", s.confirmEmail)
	r.Get("/logout", s.logout)
	r.Post("/logout", s.logout)
	r.Post("/jwt", s.jwtExchange)
	r.Get("/jwt", s.jwtHandoff)
	r.Post("/tfa/{challenge}", s.tfaLogin)
	r.Delete("/tfa/{challenge}", s.tfaDisableAtLogin)
	r.Get("/{provider}/native", s.notImplemented("native social login is not configured"))
	r.Get("/{provider}/callback", s.notImplemented("social login is not configured"))
	r.Get("/{provider}", s.notImplemented("social login is not configured"))
}

func (s *Server) userRoutes(r chi.Router) {
	r.Get("/", s.getUser)
	r.Put("/", s.updateUser)
	r.Get("/stats", s.userStats)
	r.Get("/sessions", s.sessionsList)
	r.Delete("/sessions/{id}", s.revokeSession)
	r.Get("/backup_destination", s.getUserS3)
	r.Put("/backup_destination", s.saveUserS3)
	r.Post("/backup_destination", s.saveUserS3)
	r.Delete("/backup_destination", s.deleteUserS3)
	r.Post("/backup_destination/test", s.testUserS3)
	r.Get("/subscription", s.subscription)
	r.Post("/subscription/google_restore", s.iapStub)
	r.Post("/subscription/apple_restore", s.iapStub)
	r.Get("/tfa", s.tfaSetup)
	r.Post("/tfa", s.tfaEnable)
	r.Delete("/tfa", s.tfaDisable)
	r.Post("/send_email_confirm", s.sendEmailConfirm)
	r.Get("/remove", s.removeAccountPage)
	r.Post("/remove", s.removeAccount)
	r.Put("/avatar", s.uploadAvatar)
	r.Post("/avatar", s.uploadAvatar)
	r.Post("/connect/fcm_device", s.fcmDevice)
	r.Get("/connect/{provider}", s.connectProvider)
	r.Get("/connect/{provider}/revoke", s.connectProvider)
	r.Get("/{name}", s.publicUser)
}

func (s *Server) collectionsRoutes(r chi.Router) {
	r.Get("/", s.listCollections)
	r.Get("/all", s.listAllCollections)
	r.Get("/childrens", s.listChildCollections)
	r.Get("/covers", s.covers)
	r.Get("/covers/", s.covers)
	r.Get("/covers/{text}", s.covers)
	r.Put("/", s.updateCollections)
	r.Delete("/", s.deleteCollections)
	r.Put("/merge", s.mergeCollections)
	r.Put("/clean", s.cleanCollections)
	r.Get("/{id}/lastAction", s.collectionLastAction)
}

func (s *Server) collectionRoutes(r chi.Router) {
	r.Post("/", s.createCollection)
	r.Get("/{id}", s.getCollection)
	r.Put("/{id}", s.updateCollection)
	r.Delete("/{id}", s.deleteCollection)
	r.Get("/{id}/lastAction", s.collectionLastAction)
	r.Get("/{id}/sharing", s.sharingList)
	r.Post("/{id}/sharing", s.sharingInvite)
	r.Delete("/{id}/sharing", s.sharingUnshare)
	r.Put("/{id}/sharing/{userId}", s.sharingUpdateUser)
	r.Delete("/{id}/sharing/{userId}", s.sharingRemoveUser)
	r.Post("/{id}/join", s.joinCollection)
	r.Put("/{id}/cover", s.uploadCollectionCover)
}

func (s *Server) raindropsRoutes(r chi.Router) {
	r.Post("/", s.createRaindrops)
	r.Get("/links", s.raindropsLinks)
	r.Get("/recent/search", s.recentSearches)
	r.Delete("/recent/search", s.clearRecentSearches)
	r.Get("/{collectionId}", s.listRaindrops)
	r.Put("/{collectionId}", s.batchUpdateRaindrops)
	r.Delete("/{collectionId}", s.batchDeleteRaindrops)
	r.Get("/{collectionId}/export.{format}", s.exportRaindrops)
	r.Get("/{collectionId}/filters", s.filters)
}

func (s *Server) raindropRoutes(r chi.Router) {
	r.Post("/", s.createRaindrop)
	r.Post("/suggest", s.suggest)
	r.Put("/file", s.uploadFile)
	r.Get("/preview/{id}", s.preview)
	r.Get("/{id}", s.getRaindrop)
	r.Put("/{id}", s.updateRaindrop)
	r.Delete("/{id}", s.deleteRaindrop)
	r.Put("/{id}/cover", s.uploadRaindropCover)
	r.Get("/{id}/file", s.downloadFile)
	r.Get("/{id}/cache", s.cacheFile)
	r.Get("/{id}/suggest", s.suggest)
	r.Get("/{id}/highlights.txt", s.exportHighlights)
	r.Get("/{id}/highlights.csv", s.exportHighlights)
}

func (s *Server) tagsRoutes(r chi.Router) {
	r.Get("/", s.listTags)
	r.Get("/recent", s.recentTags)
	r.Get("/{collectionId}", s.listTags)
	r.Put("/{collectionId}", s.renameTags)
	r.Delete("/{collectionId}", s.deleteTags)
	r.Put("/", s.renameTags)
	r.Delete("/", s.deleteTags)
}

func (s *Server) filtersRoutes(r chi.Router) {
	r.Get("/{collectionId}", s.filters)
}

func (s *Server) importRoutes(r chi.Router) {
	r.Get("/url/parse", s.parseURL)
	r.Get("/url/exists", s.urlExists)
	r.Post("/url/exists", s.urlExists)
	r.Get("/url/iframeable", s.iframeable)
	r.Put("/file", s.importFile)
	r.Post("/file", s.importFile)
	r.Put("/commit", s.importCommit)
}

func (s *Server) oauthRoutes(r chi.Router) {
	r.Get("/authorize", s.authorize)
	r.Post("/authorize", s.authorize)
	r.Post("/access_token", s.accessToken)
	r.Get("/connections", s.oauthConnections)
	r.Get("/clients", s.listOAuthClients)
	r.Post("/clients", s.createOAuthClient)
	r.Post("/client", s.createOAuthClient)
	r.Get("/client/{id}", s.getOAuthClient)
	r.Put("/client/{id}", s.updateOAuthClient)
	r.Delete("/client/{id}", s.deleteOAuthClient)
	r.Put("/client/{id}/revoke", s.revokeOAuthClient)
	r.Put("/client/{id}/reset_secret", s.resetOAuthSecret)
	r.Get("/client/{id}/test_token", s.oauthTestToken)
	r.Post("/client/{id}/test_token", s.oauthTestToken)
	r.Put("/client/{id}/icon", s.uploadOAuthIcon)
}

func (s *Server) notImplementedAuth(message string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, ok := s.requireUser(w, r); !ok {
			return
		}
		s.fail(w, r, domain.Unsupported(message))
	}
}

func (s *Server) notImplemented(message string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s.fail(w, r, domain.Unsupported(message))
	}
}

// ---- middleware ----

func (s *Server) recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				s.log.Error("panic", "error", rec, "path", r.URL.Path)
				s.fail(w, r, domain.Internal(fmt.Errorf("panic")))
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func (s *Server) requestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get("X-Request-ID")
		if id == "" || len(id) > 128 {
			id = platform.RandomHex(8)
		}
		w.Header().Set("X-Request-ID", id)
		ctx := context.WithValue(r.Context(), requestKey, id)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (s *Server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		ww := &statusWriter{ResponseWriter: w, status: 200}
		next.ServeHTTP(ww, r)
		s.log.Info("request", "method", r.Method, "path", r.URL.Path, "status", ww.status,
			"duration_ms", time.Since(start).Milliseconds(), "request_id", r.Context().Value(requestKey))
	})
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

// Unwrap lets http.ResponseController reach the underlying writer; without it
// extendReadDeadline/extendWriteDeadline silently did nothing.
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *statusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func (s *Server) cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin != "" && s.originAllowed(origin) {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Vary", "Origin")
			w.Header().Set("Access-Control-Allow-Credentials", "true")
			w.Header().Set("Access-Control-Expose-Headers", "ETag, Content-Type, Content-Disposition, Location, X-RateLimit-Limit, X-RateLimit-Remaining, X-RateLimit-Reset, RateLimit-Remaining, RateLimit-Reset")
		}
		if r.Method == http.MethodOptions {
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, Accept, Origin, X-Requested-With, X-Boond-Client, If-None-Match, Range")
			w.Header().Set("Access-Control-Max-Age", "600")
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func extendWriteDeadline(w http.ResponseWriter, d time.Duration) {
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(d))
}

func extendReadDeadline(w http.ResponseWriter, d time.Duration) {
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(d))
}

func (s *Server) collectionAccessCache(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(store.WithAccessCache(r.Context())))
	})
}

func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		if s.cfg.SecureCookies {
			h.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) bodyLimit(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body != nil && r.Method != http.MethodGet && r.Method != http.MethodHead {
			ct := r.Header.Get("Content-Type")
			if !strings.HasPrefix(ct, "multipart/form-data") {
				r.Body = http.MaxBytesReader(w, r.Body, s.cfg.MaxBodyBytes)
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var (
			user      *domain.User
			viaCookie bool
		)
		if h := r.Header.Get("Authorization"); strings.HasPrefix(strings.ToLower(h), "bearer ") {
			token := strings.TrimSpace(h[7:])
			hash := auth.HashToken(token)
			if u, err := s.store.GetUserByBearerHash(r.Context(), hash); err == nil {
				user = u
				if scopes, err := s.store.BearerScopes(r.Context(), hash); err == nil {
					r = r.WithContext(context.WithValue(r.Context(), scopeKey, scopes))
				}
			}
		} else if c, err := r.Cookie(s.cfg.CookieName); err == nil && c.Value != "" {
			viaCookie = true
			if u, err := s.store.GetUserBySessionHash(r.Context(), auth.HashToken(c.Value)); err == nil {
				user = u
				if s.shouldTouchSession(c.Value) {
					s.store.TouchSession(r.Context(), c.Value)
				}
			}
		}
		ctx := context.WithValue(r.Context(), userKey, user)
		ctx = context.WithValue(ctx, cookieKey, viaCookie)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// shouldTouchSession reports whether last_seen_at should be written for this
// session. The UPDATE is already guarded in SQL, but it still costs a round trip
// on every authenticated request, so it is throttled in-process too.
func (s *Server) shouldTouchSession(sessionHash string) bool {
	now := time.Now()
	s.touchMu.Lock()
	defer s.touchMu.Unlock()
	if s.touchedAt == nil {
		s.touchedAt = make(map[string]time.Time)
	}
	if len(s.touchedAt) > 20000 {
		for key, seen := range s.touchedAt {
			if now.Sub(seen) > 10*time.Minute {
				delete(s.touchedAt, key)
			}
		}
	}
	if last, ok := s.touchedAt[sessionHash]; ok && now.Sub(last) < time.Minute {
		return false
	}
	s.touchedAt[sessionHash] = now
	return true
}

func (s *Server) csrf(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions {
			next.ServeHTTP(w, r)
			return
		}
		if viaCookie, _ := r.Context().Value(cookieKey).(bool); !viaCookie {
			next.ServeHTTP(w, r)
			return
		}
		origin := r.Header.Get("Origin")
		if origin != "" && s.originAllowed(origin) {
			next.ServeHTTP(w, r)
			return
		}
		if origin == "" && strings.EqualFold(r.Header.Get("Sec-Fetch-Site"), "same-origin") {
			next.ServeHTTP(w, r)
			return
		}
		// Browser-extension pages use a generated chrome-extension:// or
		// moz-extension:// origin. The extension API client marks its requests;
		// requiring the marker keeps ordinary cross-site form posts out.
		if isExtensionRequest(r) {
			next.ServeHTTP(w, r)
			return
		}
		// Native clients (Android, CLI, curl) are not browsers: they send
		// neither Origin nor Sec-Fetch-Site, and they cannot attach a third
		// party's cookies. Browsers still send at least one of the two on a
		// cross-site write.
		if s.isNativeClient(r) {
			next.ServeHTTP(w, r)
			return
		}
		s.fail(w, r, domain.NewError(http.StatusForbidden, "csrf", "CSRF check failed"))
	})
}

func isExtensionRequest(r *http.Request) bool {
	if r.Header.Get("X-Boond-Client") != "extension" {
		return false
	}
	origin := strings.ToLower(strings.TrimSpace(r.Header.Get("Origin")))
	if origin == "" {
		return true
	}
	return strings.HasPrefix(origin, "chrome-extension://") || strings.HasPrefix(origin, "moz-extension://")
}

func (s *Server) isNativeClient(r *http.Request) bool {
	client := strings.ToLower(strings.TrimSpace(r.Header.Get("X-Boond-Client")))
	if client == "android" || client == "ios" {
		return true
	}
	if s.cfg.CSRFRequireClient {
		return false
	}
	// Legacy compatibility for installs that predate the native client marker.
	return r.Header.Get("Origin") == "" && r.Header.Get("Sec-Fetch-Site") == ""
}

func (s *Server) rateLimit(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := "ip:" + s.clientIP(r)
		if u := userFrom(r.Context()); u != nil {
			key = fmt.Sprintf("user:%d", u.ID)
		}
		if !s.limiter.allow(key, time.Now()) {
			w.Header().Set("Retry-After", "60")
			s.fail(w, r, domain.NewError(http.StatusTooManyRequests, "rate_limit", "rate limit exceeded"))
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (l *limiter) allow(key string, now time.Time) bool {
	return l.allowN(key, l.limit, time.Minute, now)
}

func (l *limiter) allowN(key string, limit int, duration time.Duration, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.windows) > 100_000 {
		for k, w := range l.windows {
			if now.Sub(w.start) > 10*time.Minute {
				delete(l.windows, k)
			}
		}
	}
	w := l.windows[key]
	if w == nil || now.Sub(w.start) >= duration {
		l.windows[key] = &window{start: now, count: 1}
		return true
	}
	if w.count >= limit {
		return false
	}
	w.count++
	return true
}

func (s *Server) limit(r *http.Request, key string, limit int, window time.Duration) bool {
	return s.limiter.allowN(key, limit, window, time.Now())
}

// hashedRateKey builds a limiter key from user-supplied text. The raw value can
// be arbitrarily long (a multi-megabyte "email"), and limiter entries live for
// the whole window, so only a fixed-size digest is kept.
func hashedRateKey(prefix, value string) string {
	sum := sha256.Sum256([]byte(value))
	return prefix + hex.EncodeToString(sum[:16])
}

func (s *Server) clientIP(r *http.Request) string {
	remote := hostOnly(r.RemoteAddr)
	if !s.isTrustedProxy(remote) {
		return remote
	}
	forwarded := r.Header.Get("X-Forwarded-For")
	if strings.TrimSpace(forwarded) == "" {
		forwarded = r.Header.Get("X-Real-IP")
	}
	parts := strings.Split(forwarded, ",")
	for i := len(parts) - 1; i >= 0; i-- {
		ip := hostOnly(strings.TrimSpace(parts[i]))
		if ip == "" {
			continue
		}
		if !s.isTrustedProxy(ip) {
			return ip
		}
	}
	return remote
}

func (s *Server) isTrustedProxy(raw string) bool {
	ip := net.ParseIP(raw)
	if ip == nil {
		return false
	}
	for _, network := range s.trusted {
		if network.Contains(ip) {
			return true
		}
	}
	return false
}

func hostOnly(hostport string) string {
	if host, _, err := net.SplitHostPort(hostport); err == nil {
		return host
	}
	return strings.Trim(hostport, "[]")
}

// ---- helpers ----

func userFrom(ctx context.Context) *domain.User {
	u, _ := ctx.Value(userKey).(*domain.User)
	return u
}

func (s *Server) requireSessionUser(w http.ResponseWriter, r *http.Request) (*domain.User, bool) {
	if viaCookie, _ := r.Context().Value(cookieKey).(bool); !viaCookie {
		s.fail(w, r, domain.NewError(http.StatusForbidden, "session_required", "browser session required"))
		return nil, false
	}
	return s.requireUser(w, r)
}

func (s *Server) requireUser(w http.ResponseWriter, r *http.Request) (*domain.User, bool) {
	u := userFrom(r.Context())
	if u == nil {
		s.fail(w, r, domain.Unauthorized("Unauthorized"))
		return nil, false
	}
	if viaCookie, _ := r.Context().Value(cookieKey).(bool); !viaCookie {
		scopes, _ := r.Context().Value(scopeKey).([]string)
		if !scopeAllows(scopes, r.URL.Path, r.Method) {
			s.fail(w, r, domain.NewError(http.StatusForbidden, "insufficient_scope", "OAuth token lacks the required scope"))
			return nil, false
		}
	}
	return u, true
}

func scopeAllows(scopes []string, apiPath, method string) bool {
	if len(scopes) == 0 {
		return false
	}
	for _, scope := range scopes {
		if scope == "*" || scope == "write" {
			return true
		}
		if scope == "read" && (method == http.MethodGet || method == http.MethodHead || method == http.MethodOptions) {
			return true
		}
	}
	required := ""
	switch {
	case strings.Contains(apiPath, "/raindrop"):
		required = "raindrops"
	case strings.Contains(apiPath, "/collection"):
		required = "collections"
	case strings.Contains(apiPath, "/tag") || strings.Contains(apiPath, "/tags"):
		required = "tags"
	case strings.Contains(apiPath, "/filter"):
		required = "filters"
	case strings.Contains(apiPath, "/highlight"):
		required = "highlights"
	case strings.Contains(apiPath, "/import"):
		required = "import"
	case strings.Contains(apiPath, "/backup"):
		required = "backups"
	case strings.Contains(apiPath, "/user"):
		required = "user"
	case strings.Contains(apiPath, "/oauth"):
		required = "user"
	}
	if required == "" {
		return true
	}
	for _, scope := range scopes {
		if scope == required {
			return true
		}
	}
	return false
}

func isExtensionOrigin(origin string) bool {
	origin = strings.ToLower(origin)
	return strings.HasPrefix(origin, "chrome-extension://") ||
		strings.HasPrefix(origin, "moz-extension://")
}

func (s *Server) originAllowed(origin string) bool {
	lower := strings.ToLower(strings.TrimSpace(origin))
	if strings.HasPrefix(lower, "chrome-extension://") || strings.HasPrefix(lower, "moz-extension://") {
		return true
	}
	for _, allowed := range s.cfg.AllowedOrigins {
		allowed = strings.TrimRight(allowed, "/")
		origin = strings.TrimRight(origin, "/")
		if strings.EqualFold(allowed, origin) {
			return true
		}
		// Extension origins are generated per installation (and the Chrome ID is
		// assigned at publish time), so allow an explicit scheme wildcard.
		if strings.HasSuffix(allowed, "://*") {
			prefix := strings.TrimSuffix(allowed, "*")
			if strings.HasPrefix(strings.ToLower(origin), strings.ToLower(prefix)) {
				return true
			}
		}
	}
	return false
}

func (s *Server) sameSiteMode() http.SameSite {
	switch strings.ToLower(s.cfg.CookieSameSite) {
	case "none":
		return http.SameSiteNoneMode
	case "strict":
		return http.SameSiteStrictMode
	default:
		return http.SameSiteLaxMode
	}
}

func (s *Server) writeSessionCookie(w http.ResponseWriter, token string) {
	sameSite := s.sameSiteMode()
	http.SetCookie(w, &http.Cookie{
		Name:     s.cfg.CookieName,
		Value:    token,
		Path:     "/",
		Domain:   s.cfg.CookieDomain,
		MaxAge:   int(s.cfg.SessionTTL.Seconds()),
		HttpOnly: true,
		Secure:   s.cfg.SecureCookies,
		SameSite: sameSite,
	})
}

func (s *Server) clearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     s.cfg.CookieName,
		Value:    "",
		Path:     "/",
		Domain:   s.cfg.CookieDomain,
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   s.cfg.SecureCookies,
		SameSite: s.sameSiteMode(),
	})
}

func decodeJSON(r *http.Request, dst any) error {
	dec := json.NewDecoder(r.Body)
	return dec.Decode(dst)
}

func parseID(r *http.Request, name string) (int64, error) {
	raw := chi.URLParam(r, name)
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, domain.NotFound("not found")
	}
	return id, nil
}

func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	e := domain.AsError(err)
	body := map[string]any{"result": false, "error": e.Code, "errorMessage": e.Message}
	if e.Status == http.StatusUnauthorized {
		body["auth"] = false
	}
	if e.Status >= 500 {
		s.log.Error("request failed", "error", e.Err, "path", r.URL.Path)
	}
	writeJSON(w, e.Status, body)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "private, no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeOK(w http.ResponseWriter, item any) {
	writeJSON(w, http.StatusOK, map[string]any{"result": true, "item": item})
}

func writeItems(w http.ResponseWriter, items any) {
	writeJSON(w, http.StatusOK, map[string]any{"result": true, "items": items})
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
}

func (s *Server) ready(w http.ResponseWriter, r *http.Request) {
	if err := s.store.Ping(r.Context()); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"status": "unavailable"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "ready"})
}

var (
	BuildVersion = "0.1.0-dev"
	BuildCommit  = "dev"
	BuildDate    = "unknown"
)

func (s *Server) version(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"name": "boond", "version": BuildVersion, "commit": BuildCommit, "date": BuildDate,
	})
}

func (s *Server) robots(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte("User-agent: *\nDisallow: /account\nDisallow: /my\nDisallow: /settings\nDisallow: /v1\nDisallow: /rest/v1\n"))
}

func (s *Server) sitemap(w http.ResponseWriter, r *http.Request) {
	entries, err := s.store.SitemapEntries(r.Context(), 50000)
	if err != nil {
		s.fail(w, r, domain.Internal(err))
		return
	}
	base := strings.TrimRight(s.cfg.PublicURL.String(), "/")
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?><urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">`)
	for _, e := range entries {
		loc := base + "/p/" + url.PathEscape(e.Username) + "/" + url.PathEscape(e.Slug) + "-" + strconv.FormatInt(e.ID, 10)
		b.WriteString("<url><loc>")
		var escaped bytes.Buffer
		_ = xml.EscapeText(&escaped, []byte(loc))
		b.Write(escaped.Bytes())
		b.WriteString("</loc></url>")
	}
	b.WriteString("</urlset>")
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=300")
	_, _ = w.Write([]byte(b.String()))
}

func (s *Server) aiNotImplemented(w http.ResponseWriter) {
	writeJSON(w, http.StatusNotImplemented, map[string]any{"result": false, "error": "not_implemented", "errorMessage": "AI features are not part of Boond"})
}

func (s *Server) originOrApp(r *http.Request) string {
	if o := r.Header.Get("Origin"); o != "" {
		return o
	}
	return s.cfg.AppURL.String()
}

func sameOrigin(raw, target string) bool {
	return strings.EqualFold(strings.TrimRight(raw, "/"), strings.TrimRight(target, "/"))
}

var _ = errors.Is

package config

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/hkdf"
)

type Config struct {
	Addr                  string
	DatabaseURL           string
	PublicURL             *url.URL
	APIURL                *url.URL
	AppURL                *url.URL
	MediaURL              *url.URL
	PageDomain            string
	CookieName            string
	CookieDomain          string
	CookieSameSite        string
	SecureCookies         bool
	CSRFRequireClient     bool
	SessionTTL            time.Duration
	AllowedOrigins        []string
	JWTSecret             []byte
	JWTSecretRotated      bool
	SealingKey            []byte
	JWTDoneURIs           []string
	SignupMode            string
	SignupInviteCode      string
	TrustedProxies        []string
	AutoConfirmEmail      bool
	AllowUnconfirmedLogin bool
	OAuthPasswordGrant    bool
	BootstrapEmail        string
	BootstrapUser         string
	BootstrapPass         string
	MigrateOnStart        bool
	MaxBodyBytes          int64
	MaxUploadBytes        int64
	UserQuotaBytes        int64
	RateLimitPerMin       int
	LinkCacheMaxSize      int64
	ExportMaxBytes        int64
	ArchiveMaxBytes       int64
	StoragePath           string
	AdminUser             string
	AdminEmail            string
	AdminPassword         string
	SMTPHost              string
	SMTPPort              int
	SMTPUsername          string
	SMTPPassword          string
	SMTPFrom              string
	SMTPImplicitTLS       bool
	SMTPStartTLS          bool
	AutoBackup            bool
	BackupInterval        time.Duration
	BackupRetention       int
	S3Enabled             bool
	S3Endpoint            string
	S3Region              string
	S3Bucket              string
	S3Prefix              string
	S3AccessKey           string
	S3SecretKey           string
	S3PathStyle           bool
	S3SSE                 string
	RenderURL             string
	MaxImagePixels        int64
	MaxConfigBytes        int64
	DBMaxConns            int
	UserS3AllowPrivate    bool
}

var (
	// Load mutates the package-level parseIssues collector, so concurrent calls
	// (an admin saving settings while another request validates them) raced.
	loadMu      sync.Mutex
	parseIssues []string
	// validateOnly stops Load from creating a secret file while it is only
	// validating candidate settings.
	validateOnly bool
)

// placeholderSecret is substituted for the real key during validation so that
// validating a new BOOND_STORAGE_PATH cannot create a fresh secret (which would
// invalidate every session and make sealed TOTP/S3/SMTP secrets unreadable).
const placeholderSecret = "boond-validation-only-placeholder-secret"

func Load() (Config, error) {
	loadMu.Lock()
	defer loadMu.Unlock()
	parseIssues = nil
	public, err := envURL("BOOND_PUBLIC_URL", "http://localhost:8080")
	if err != nil {
		return Config{}, err
	}
	api, err := envURL("BOOND_API_URL", public.String())
	if err != nil {
		return Config{}, err
	}
	app, err := envURL("BOOND_APP_URL", public.String())
	if err != nil {
		return Config{}, err
	}
	media, err := envURL("BOOND_MEDIA_URL", strings.TrimRight(public.String(), "/")+"/media")
	if err != nil {
		return Config{}, err
	}

	cfg := Config{
		Addr:           env("BOOND_ADDR", ":8080"),
		DatabaseURL:    env("BOOND_DATABASE_URL", "postgres://boond:boond@localhost:5432/boond?sslmode=disable"),
		PublicURL:      public,
		APIURL:         api,
		AppURL:         app,
		MediaURL:       media,
		PageDomain:     env("BOOND_PUBLIC_PAGE_DOMAIN", public.Hostname()),
		CookieName:     env("BOOND_COOKIE_NAME", "boond_session"),
		CookieDomain:   os.Getenv("BOOND_COOKIE_DOMAIN"),
		CookieSameSite: env("BOOND_COOKIE_SAMESITE", "lax"),
		SessionTTL:     envDuration("BOOND_SESSION_TTL", 30*24*time.Hour),
		AllowedOrigins: envList("BOOND_ALLOWED_ORIGINS", []string{public.Scheme + "://" + public.Host, api.Scheme + "://" + api.Host, app.Scheme + "://" + app.Host}),
		JWTDoneURIs: envList("BOOND_JWT_DONE_URIS", []string{
			app.Scheme + "://" + app.Host,
			public.Scheme + "://" + public.Host,
			// Desktop deep links (the Raindrop-derived desktop client registers
			// these schemes). Without them the documented handoff flow cannot
			// redirect back into the app.
			"rnio://account/jwt",
			"raindrop://account/jwt",
			"rniomacsafari://account/jwt",
		}),
		SignupMode:            env("BOOND_SIGNUP", "closed"),
		SignupInviteCode:      os.Getenv("BOOND_SIGNUP_INVITE_CODE"),
		TrustedProxies:        envList("BOOND_TRUSTED_PROXIES", nil),
		AutoConfirmEmail:      envBool("BOOND_AUTO_CONFIRM_EMAIL", false),
		AllowUnconfirmedLogin: envBool("BOOND_ALLOW_UNCONFIRMED_LOGIN", false),
		OAuthPasswordGrant:    envBool("BOOND_OAUTH_PASSWORD_GRANT", false),
		BootstrapEmail:        os.Getenv("BOOND_BOOTSTRAP_EMAIL"),
		BootstrapUser:         env("BOOND_BOOTSTRAP_USER", "admin"),
		BootstrapPass:         os.Getenv("BOOND_BOOTSTRAP_PASSWORD"),
		MigrateOnStart:        envBool("BOOND_MIGRATE_ON_START", true),
		MaxBodyBytes:          envInt64("BOOND_MAX_BODY_BYTES", 32<<20),
		MaxUploadBytes:        envInt64("BOOND_MAX_UPLOAD_BYTES", 300<<20),
		UserQuotaBytes:        envInt64("BOOND_USER_QUOTA_BYTES", 5<<30),
		RateLimitPerMin:       int(envInt64("BOOND_RATE_LIMIT_PER_MIN", 600)),
		LinkCacheMaxSize:      envInt64("BOOND_LINKS_MAX_BYTES", 64<<20),
		MaxImagePixels:        envInt64("BOOND_MAX_IMAGE_PIXELS", 25_000_000),
		MaxConfigBytes:        envInt64("BOOND_MAX_CONFIG_BYTES", 64<<10),
		DBMaxConns:            int(envInt64("BOOND_DB_MAX_CONNS", 10)),
		UserS3AllowPrivate:    envBool("BOOND_USER_S3_ALLOW_PRIVATE", false),
		ExportMaxBytes:        envInt64("BOOND_EXPORT_MAX_BYTES", 256<<20),
		ArchiveMaxBytes:       envInt64("BOOND_ARCHIVE_MAX_BYTES", 70<<20),
		StoragePath:           env("BOOND_STORAGE_PATH", "./data/media"),
		AdminUser:             env("BOOND_ADMIN_USER", "admin"),
		AdminEmail:            env("BOOND_ADMIN_EMAIL", "admin@localhost"),
		AdminPassword:         os.Getenv("BOOND_ADMIN_PASSWORD"),
		SMTPHost:              os.Getenv("BOOND_SMTP_HOST"),
		SMTPPort:              int(envInt64("BOOND_SMTP_PORT", 0)),
		SMTPUsername:          os.Getenv("BOOND_SMTP_USERNAME"),
		SMTPPassword:          os.Getenv("BOOND_SMTP_PASSWORD"),
		SMTPFrom:              env("BOOND_SMTP_FROM", "Boond <no-reply@localhost>"),
		SMTPImplicitTLS:       envBool("BOOND_SMTP_IMPLICIT_TLS", false),
		SMTPStartTLS:          envBool("BOOND_SMTP_STARTTLS", true),
		AutoBackup:            envBool("BOOND_AUTO_BACKUP", false),
		BackupInterval:        envDuration("BOOND_BACKUP_INTERVAL", 24*time.Hour),
		BackupRetention:       int(envInt64("BOOND_BACKUP_RETENTION", 30)),
		S3Enabled:             envBool("BOOND_S3_ENABLED", false),
		S3Endpoint:            os.Getenv("BOOND_S3_ENDPOINT"),
		S3Region:              env("BOOND_S3_REGION", "us-east-1"),
		S3Bucket:              os.Getenv("BOOND_S3_BUCKET"),
		S3Prefix:              env("BOOND_S3_PREFIX", "boond-backups"),
		S3AccessKey:           os.Getenv("BOOND_S3_ACCESS_KEY"),
		S3SecretKey:           os.Getenv("BOOND_S3_SECRET_KEY"),
		S3PathStyle:           envBool("BOOND_S3_PATH_STYLE", true),
		S3SSE:                 os.Getenv("BOOND_S3_SSE"),
		RenderURL:             os.Getenv("BOOND_RENDER_URL"),
	}
	cfg.SecureCookies = envBool("BOOND_SECURE_COOKIES", public.Scheme == "https" || api.Scheme == "https")
	cfg.CSRFRequireClient = envBool("BOOND_CSRF_REQUIRE_CLIENT", true)

	secret, rotated, err := loadOrCreateSecret(cfg.StoragePath)
	if err != nil {
		return Config{}, err
	}
	cfg.JWTSecret = secret
	cfg.JWTSecretRotated = rotated
	if len(secret) < 32 {
		return Config{}, errors.New("BOOND_JWT_SECRET must be at least 32 bytes")
	}
	if string(secret) == retiredExampleSecret {
		return Config{}, errors.New("BOOND_JWT_SECRET uses the retired public example value; rotate it")
	}
	cfg.SealingKey = hkdfKey(secret, "boond-totp-seal-v1")

	if cfg.DatabaseURL == "" {
		return Config{}, errors.New("BOOND_DATABASE_URL is required")
	}
	if cfg.SessionTTL <= 0 {
		return Config{}, errors.New("BOOND_SESSION_TTL must be positive")
	}
	if cfg.MaxBodyBytes <= 0 {
		return Config{}, errors.New("BOOND_MAX_BODY_BYTES must be positive")
	}
	if cfg.MaxUploadBytes > cfg.UserQuotaBytes {
		return Config{}, fmt.Errorf("BOOND_MAX_UPLOAD_BYTES (%d) exceeds BOOND_USER_QUOTA_BYTES (%d)", cfg.MaxUploadBytes, cfg.UserQuotaBytes)
	}
	if len(cfg.AllowedOrigins) == 0 {
		return Config{}, errors.New("BOOND_ALLOWED_ORIGINS must not be empty")
	}
	if cfg.BackupInterval <= 0 {
		return Config{}, errors.New("BOOND_BACKUP_INTERVAL must be positive")
	}
	if cfg.BackupRetention < 1 {
		return Config{}, errors.New("BOOND_BACKUP_RETENTION must be at least 1")
	}
	if cfg.S3Enabled {
		if cfg.S3Bucket == "" || cfg.S3AccessKey == "" || cfg.S3SecretKey == "" {
			return Config{}, errors.New("BOOND_S3_BUCKET, BOOND_S3_ACCESS_KEY, and BOOND_S3_SECRET_KEY are required when S3 is enabled")
		}
	}
	switch strings.ToLower(cfg.CookieSameSite) {
	case "lax", "strict", "none":
	default:
		return Config{}, errors.New("BOOND_COOKIE_SAMESITE must be lax, strict, or none")
	}
	if strings.EqualFold(cfg.CookieSameSite, "none") && !cfg.SecureCookies {
		return Config{}, errors.New("BOOND_COOKIE_SAMESITE=none requires BOOND_SECURE_COOKIES=true")
	}
	switch cfg.SignupMode {
	case "open", "closed", "invite":
	default:
		return Config{}, errors.New("BOOND_SIGNUP must be open, closed, or invite")
	}
	if cfg.SignupMode == "invite" && len(cfg.SignupInviteCode) < 8 {
		return Config{}, errors.New("BOOND_SIGNUP_INVITE_CODE must be at least 8 characters in invite mode")
	}
	if cfg.MaxImagePixels < 1_000_000 {
		return Config{}, errors.New("BOOND_MAX_IMAGE_PIXELS must be at least 1000000")
	}
	if cfg.MaxConfigBytes < 1024 {
		return Config{}, errors.New("BOOND_MAX_CONFIG_BYTES must be at least 1024")
	}
	if cfg.DBMaxConns < 1 {
		return Config{}, errors.New("BOOND_DB_MAX_CONNS must be positive")
	}
	for _, raw := range cfg.TrustedProxies {
		if _, _, err := net.ParseCIDR(raw); err != nil {
			return Config{}, fmt.Errorf("invalid BOOND_TRUSTED_PROXIES CIDR %q", raw)
		}
	}
	if len(parseIssues) > 0 {
		return Config{}, fmt.Errorf("invalid configuration: %s", strings.Join(parseIssues, "; "))
	}
	if cfg.SessionTTL <= 0 || cfg.MaxBodyBytes <= 0 || cfg.MaxUploadBytes <= 0 ||
		cfg.UserQuotaBytes < 0 || cfg.RateLimitPerMin <= 0 {
		return Config{}, errors.New("session/body/upload/quota/rate-limit values must be positive")
	}
	// These limits gate blob caps and the link cache; zero used to disable the cap
	// entirely (an unbounded cache or unlimited archive/export size).
	if cfg.ExportMaxBytes <= 0 || cfg.ArchiveMaxBytes <= 0 || cfg.LinkCacheMaxSize <= 0 ||
		cfg.MaxImagePixels <= 0 || cfg.MaxConfigBytes <= 0 {
		return Config{}, errors.New("export/archive/link-cache/image/config limits must be positive")
	}
	if cfg.RenderURL == "" {
		// empty means "no renderer"; that is a valid configuration.
	} else if !strings.HasPrefix(cfg.RenderURL, "https://") && !strings.HasPrefix(cfg.RenderURL, "http://") {
		return Config{}, errors.New("BOOND_RENDER_URL must be an http(s) URL")
	}
	return cfg, nil
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func envURL(key, def string) (*url.URL, error) {
	raw := env(key, def)
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return nil, fmt.Errorf("%s must be an absolute URL, got %q", key, raw)
	}
	u.Path = strings.TrimRight(u.Path, "/")
	return u, nil
}

func envDuration(key string, def time.Duration) time.Duration {
	if v := os.Getenv(key); v != "" {
		d, err := time.ParseDuration(v)
		if err == nil {
			return d
		}
		parseIssues = append(parseIssues, fmt.Sprintf("%s=%q is not a duration", key, v))
	}
	return def
}

func envBool(key string, def bool) bool {
	if v := os.Getenv(key); v != "" {
		b, err := strconv.ParseBool(v)
		if err == nil {
			return b
		}
		parseIssues = append(parseIssues, fmt.Sprintf("%s=%q is not a boolean", key, v))
	}
	return def
}

func envInt64(key string, def int64) int64 {
	if v := os.Getenv(key); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err == nil {
			return n
		}
		parseIssues = append(parseIssues, fmt.Sprintf("%s=%q is not an integer", key, v))
	}
	return def
}

func envList(key string, def []string) []string {
	raw := os.Getenv(key)
	if raw == "" {
		return def
	}
	var out []string
	for _, p := range strings.Split(raw, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// EditableEnv is the allowlist exposed by the admin settings tab. Values are
// persisted in the settings table and applied to os.Environ before config.Load
// on the next server start.
var EditableEnv = []string{
	"BOOND_PUBLIC_URL", "BOOND_API_URL", "BOOND_APP_URL", "BOOND_MEDIA_URL",
	"BOOND_PUBLIC_PAGE_BASE", "BOOND_PUBLIC_PAGE_DOMAIN", "BOOND_APP_HOST",
	"BOOND_ALLOWED_ORIGINS", "BOOND_JWT_DONE_URIS", "BOOND_SIGNUP",
	"BOOND_SIGNUP_INVITE_CODE", "BOOND_TRUSTED_PROXIES",
	"BOOND_ALLOW_UNCONFIRMED_LOGIN", "BOOND_OAUTH_PASSWORD_GRANT",
	"BOOND_MAX_IMAGE_PIXELS", "BOOND_MAX_CONFIG_BYTES", "BOOND_USER_S3_ALLOW_PRIVATE",
	"BOOND_COOKIE_NAME", "BOOND_COOKIE_DOMAIN", "BOOND_COOKIE_SAMESITE",
	"BOOND_SESSION_TTL", "BOOND_SECURE_COOKIES", "BOOND_CSRF_REQUIRE_CLIENT", "BOOND_AUTO_CONFIRM_EMAIL",
	"BOOND_MAX_BODY_BYTES", "BOOND_MAX_UPLOAD_BYTES", "BOOND_USER_QUOTA_BYTES",
	"BOOND_RATE_LIMIT_PER_MIN", "BOOND_LINKS_MAX_BYTES", "BOOND_EXPORT_MAX_BYTES",
	"BOOND_ARCHIVE_MAX_BYTES", "BOOND_STORAGE_PATH",
	"BOOND_SMTP_HOST", "BOOND_SMTP_PORT", "BOOND_SMTP_USERNAME",
	"BOOND_SMTP_PASSWORD", "BOOND_SMTP_FROM", "BOOND_SMTP_STARTTLS",
	"BOOND_SMTP_IMPLICIT_TLS", "BOOND_AUTO_BACKUP", "BOOND_BACKUP_INTERVAL",
	"BOOND_BACKUP_RETENTION", "BOOND_S3_ENABLED", "BOOND_S3_ENDPOINT",
	"BOOND_S3_REGION", "BOOND_S3_BUCKET", "BOOND_S3_PREFIX", "BOOND_S3_ACCESS_KEY",
	"BOOND_S3_SECRET_KEY", "BOOND_S3_PATH_STYLE", "BOOND_S3_SSE", "BOOND_RENDER_URL",
}

var editableEnvSet = func() map[string]bool {
	m := map[string]bool{}
	for _, key := range EditableEnv {
		m[key] = true
	}
	return m
}()

func IsEditableEnv(key string) bool { return editableEnvSet[key] }

// ApplyEnvOverrides applies persisted admin settings over process env values and
// reloads the configuration. The caller should run this immediately after the
// store is opened and before constructing HTTP services.
func ValidateOverrides(values map[string]string) error {
	// Validation must not materialise a secret for a candidate storage path.
	loadMu.Lock()
	validateOnly = true
	loadMu.Unlock()
	defer func() {
		loadMu.Lock()
		validateOnly = false
		loadMu.Unlock()
	}()
	old := make(map[string]string, len(values))
	present := make(map[string]bool, len(values))
	for key, value := range values {
		old[key], present[key] = os.LookupEnv(key)
		_ = os.Setenv(key, value)
	}
	_, err := Load()
	for key, value := range old {
		if present[key] {
			_ = os.Setenv(key, value)
		} else {
			_ = os.Unsetenv(key)
		}
	}
	return err
}

func ApplyEnvOverrides(settings map[string]string) (Config, error) {
	for key, value := range settings {
		if IsEditableEnv(key) {
			_ = os.Setenv(key, value)
		}
	}
	return Load()
}

const retiredExampleSecret = "cOOMEoQPjwcqelZH6BB6fhbDlAB14vYEYylugw0T-sI"

// loadOrCreateSecret returns the persisted signing secret. The retired public
// example value is never used: it is replaced once with a fresh persisted key so
// existing deployments recover automatically. That rotation intentionally
// invalidates sessions and old TOTP seals.
func loadOrCreateSecret(storagePath string) ([]byte, bool, error) {
	rawEnv := strings.TrimSpace(os.Getenv("BOOND_JWT_SECRET"))
	rotated := rawEnv == retiredExampleSecret
	if rawEnv != "" && rawEnv != retiredExampleSecret {
		return []byte(rawEnv), false, nil
	}
	path := os.Getenv("BOOND_SECRET_PATH")
	if path == "" {
		base := storagePath
		if base == "" {
			base = "./data/media"
		}
		path = filepath.Join(base, "secrets", "jwt.key")
	}
	if b, err := os.ReadFile(path); err == nil {
		_ = os.Chmod(path, 0o600)
		existing := strings.TrimSpace(string(b))
		if len(existing) < 32 {
			// Silently regenerating would invalidate sessions and make every sealed
			// TOTP/S3/SMTP secret unreadable, so stop and let the operator decide.
			return nil, false, fmt.Errorf("secret file %s is too short (%d bytes); restore it from a backup or delete it to generate a new one", path, len(existing))
		}
		if existing != retiredExampleSecret {
			return []byte(existing), rotated, nil
		}
		rotated = true
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, false, fmt.Errorf("read JWT secret: %w", err)
	}
	if validateOnly {
		return []byte(placeholderSecret), false, nil
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, false, fmt.Errorf("create secret directory: %w", err)
	}
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return nil, false, err
	}
	encoded := base64.RawURLEncoding.EncodeToString(secret)
	// Write to a temporary file and rename: a crash mid-write must not leave a
	// truncated key behind, which would silently rotate the secret next start.
	tmp, err := os.CreateTemp(dir, ".jwt.key-*")
	if err != nil {
		return nil, false, fmt.Errorf("persist JWT secret: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if _, err := tmp.WriteString(encoded + "\n"); err != nil {
		cleanup()
		return nil, false, fmt.Errorf("persist JWT secret: %w", err)
	}
	if err := tmp.Chmod(0o600); err != nil {
		cleanup()
		return nil, false, fmt.Errorf("persist JWT secret: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return nil, false, fmt.Errorf("persist JWT secret: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return nil, false, fmt.Errorf("persist JWT secret: %w", err)
	}
	return []byte(encoded), rotated, nil
}

func hkdfKey(secret []byte, info string) []byte {
	reader := hkdf.New(sha256.New, secret, nil, []byte(info))
	out := make([]byte, 32)
	if _, err := reader.Read(out); err != nil {
		panic(err)
	}
	return out
}

func RandomSecret() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

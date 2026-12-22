package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/boond-dev/server/internal/auth"
	"github.com/boond-dev/server/internal/config"
	"github.com/boond-dev/server/internal/httpapi"
	"github.com/boond-dev/server/internal/store"
)

var (
	version = "0.1.0-dev"
	commit  = "dev"
	date    = "unknown"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "boond:", err)
		os.Exit(1)
	}
}

func usage(w io.Writer) {
	fmt.Fprintf(w, `boond %s

Usage:
  boond [command]

Commands:
  serve        Start the API and web server (default)
  migrate      Apply database migrations and exit
  admin        Administrative tasks (reset-tfa, revoke-sessions)
  doctor       Print environment diagnostics
  healthcheck  Probe BOOND_HEALTHCHECK_URL and exit
  version      Print the version and exit
`, version)
}

func run() error {
	cmd := "serve"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	// Handle the pure-CLI commands before touching configuration or the database:
	// `boond --help` and `boond version` used to require a reachable Postgres.
	switch cmd {
	case "version", "--version", "-v":
		fmt.Printf("boond %s (%s, %s)\n", version, commit, date)
		return nil
	case "help", "--help", "-h":
		usage(os.Stdout)
		return nil
	case "healthcheck":
		return healthcheck()
	case "serve", "migrate", "admin", "doctor":
	default:
		usage(os.Stderr)
		return fmt.Errorf("unknown command %q", cmd)
	}
	fs := flag.NewFlagSet(cmd, flag.ExitOnError)
	_ = fs.Parse(os.Args[min(2, len(os.Args)):])

	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(log)

	httpapi.BuildVersion, httpapi.BuildCommit, httpapi.BuildDate = version, commit, date
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	if cfg.JWTSecretRotated {
		log.Warn("retired JWT secret was replaced with a new persisted key; all sessions are invalid and existing TOTP enrolments require recovery codes or re-enrolment")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	st, err := store.OpenWithMaxConns(ctx, cfg.DatabaseURL, cfg.DBMaxConns)
	cancel()
	if err != nil {
		return err
	}
	defer st.Close()

	// Admin-panel overrides live in PostgreSQL and must be applied before
	// services are constructed, so a restart is enough to change settings.
	if settings, err := st.Settings(context.Background()); err == nil && len(settings) > 0 {
		for key, value := range settings {
			if strings.HasPrefix(value, "enc:v1:") {
				plain, err := auth.Open(cfg.SealingKey, strings.TrimPrefix(value, "enc:v1:"))
				if err != nil {
					// Drop the value (so it does not override the environment with an
					// empty string) but say so: the sealing key changed and the
					// operator has to re-enter it.
					delete(settings, key)
					log.Warn("saved setting could not be decrypted with the current sealing key; re-enter it in the admin settings", "key", key)
					continue
				}
				settings[key] = plain
			} else if isSecretSetting(key) && value != "" {
				// Migrate values saved by older admin builds to encrypted-at-rest.
				if sealed, err := auth.Seal(cfg.SealingKey, value); err == nil {
					_ = st.SetSetting(context.Background(), key, "enc:v1:"+sealed)
				}
			}
		}
		if overridden, err := config.ApplyEnvOverrides(settings); err == nil {
			cfg = overridden
		} else {
			log.Error("saved admin settings are invalid; starting with environment values", "error", err)
		}
	}

	switch cmd {
	case "doctor":
		return doctor(cfg)
	case "migrate":
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		if err := st.Migrate(ctx); err != nil {
			return err
		}
		log.Info("migrations complete")
		return nil
	case "admin":
		return adminCommand(context.Background(), st, cfg)
	case "serve":
		if (cfg.PublicURL.Scheme == "https" || cfg.APIURL.Scheme == "https") && !cfg.SecureCookies {
			log.Warn("HTTPS configured with insecure session cookies and no application HSTS header. Remove BOOND_SECURE_COOKIES=false.")
		}
		if cfg.MigrateOnStart {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			err := st.Migrate(ctx)
			cancel()
			if err != nil {
				return err
			}
		}
		if err := bootstrap(context.Background(), st, cfg, log); err != nil {
			return err
		}
		if err := ensureAdmin(context.Background(), st, cfg, log); err != nil {
			return err
		}
		if n, err := st.RewriteMediaURLs(context.Background(), cfg.MediaURL.String()); err != nil {
			log.Warn("media URL rewrite failed", "error", err)
		} else if n > 0 {
			log.Info("rewrote legacy media URLs", "rows", n, "base", cfg.MediaURL.String())
		}
		// The loops share one cancellable context so they stop before the pool is
		// closed, and each is supervised: a panic in a background goroutine would
		// otherwise take the whole process down unrecovered.
		loopCtx, stopLoops := context.WithCancel(context.Background())
		defer stopLoops()
		go supervise(log, "reminders", func() { reminderLoop(loopCtx, st, log) })
		go supervise(log, "purge", func() { purgeLoop(loopCtx, st, log, cfg.StoragePath) })
		go supervise(log, "cleanup", func() { cleanupLoop(loopCtx, st, log) })
		return serve(cfg, st, log)
	default:
		return fmt.Errorf("unknown command %q (want serve, migrate, or version)", cmd)
	}
}

func isSecretSetting(key string) bool {
	return strings.Contains(key, "PASSWORD") || strings.Contains(key, "SECRET") ||
		strings.Contains(key, "ACCESS_KEY") || key == "BOOND_JWT_SECRET"
}

func healthcheck() error {
	raw := os.Getenv("BOOND_HEALTHCHECK_URL")
	if raw == "" {
		raw = "http://127.0.0.1:8080/healthz"
	}
	client := &http.Client{Timeout: 5 * time.Second}
	res, err := client.Get(raw)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("health endpoint returned %s", res.Status)
	}
	return nil
}

func doctor(cfg config.Config) error {
	var warnings []string
	if len(cfg.JWTSecret) < 32 {
		warnings = append(warnings, "JWT secret is shorter than 32 bytes")
	}
	if cfg.CookieSameSite == "none" && !cfg.SecureCookies {
		warnings = append(warnings, "SameSite=None requires Secure cookies")
	}
	if (cfg.PublicURL.Scheme == "https" || cfg.APIURL.Scheme == "https") && !cfg.SecureCookies {
		warnings = append(warnings, "HTTPS public or API URL with insecure cookies")
	}
	if len(cfg.TrustedProxies) == 0 {
		warnings = append(warnings, "no trusted proxies configured; X-Forwarded-For will be ignored")
	}
	if cfg.SignupMode == "open" {
		warnings = append(warnings, "open signup is enabled")
	}
	if cfg.SMTPHost == "" {
		warnings = append(warnings, "SMTP is not configured; email verification and password reset are unavailable")
	}
	if err := os.MkdirAll(cfg.StoragePath, 0o700); err != nil {
		warnings = append(warnings, "storage path is not writable: "+err.Error())
	} else {
		probe := filepath.Join(cfg.StoragePath, ".doctor-write-test")
		if err := os.WriteFile(probe, []byte("ok"), 0o600); err != nil {
			warnings = append(warnings, "storage path is not writable: "+err.Error())
		} else {
			_ = os.Remove(probe)
		}
	}
	for _, warning := range warnings {
		fmt.Fprintln(os.Stderr, "warning:", warning)
	}
	if len(warnings) == 0 {
		fmt.Println("configuration looks good")
	}
	return nil
}

func bootstrap(ctx context.Context, st *store.Store, cfg config.Config, log *slog.Logger) error {
	n, err := st.CountUsers(ctx)
	if err != nil {
		return err
	}
	if n > 0 || cfg.BootstrapEmail == "" {
		return nil
	}
	if cfg.BootstrapPass == "" {
		return errors.New("BOOND_BOOTSTRAP_PASSWORD is required when creating the first user")
	}
	if len(cfg.BootstrapPass) < 12 {
		return errors.New("BOOND_BOOTSTRAP_PASSWORD must be at least 12 characters")
	}
	hash, err := auth.HashPassword(cfg.BootstrapPass)
	if err != nil {
		return err
	}
	user, err := st.CreateUser(ctx, cfg.BootstrapUser, cfg.BootstrapEmail, cfg.BootstrapUser, hash, cfg.UserQuotaBytes)
	if err != nil {
		return fmt.Errorf("bootstrap user: %w", err)
	}
	_ = st.SetEmailConfirmed(ctx, user.ID)
	if err := st.SetAdmin(ctx, user.ID, true); err != nil {
		return err
	}
	log.Info("bootstrap administrator created", "user_id", user.ID, "username", user.Name)
	return nil
}

func ensureAdmin(ctx context.Context, st *store.Store, cfg config.Config, log *slog.Logger) error {
	n, err := st.AdminCountAdmins(ctx)
	if err != nil {
		return err
	}
	if n > 0 {
		return nil
	}
	if cfg.AdminPassword == "" {
		log.Warn("no administrator account exists; set BOOND_ADMIN_PASSWORD and restart, or run `boond admin create`")
		return nil
	}
	if len(cfg.AdminPassword) < 12 {
		return errors.New("BOOND_ADMIN_PASSWORD must be at least 12 characters")
	}
	if user, err := st.GetUserByUsername(ctx, cfg.AdminUser); err == nil {
		_ = user
		return errors.New("no administrator exists and BOOND_ADMIN_USER is already taken; run `boond admin create` with a different username")
	}
	hash, err := auth.HashPassword(cfg.AdminPassword)
	if err != nil {
		return err
	}
	user, err := st.CreateUser(ctx, cfg.AdminUser, cfg.AdminEmail, cfg.AdminUser, hash, cfg.UserQuotaBytes)
	if err != nil {
		return fmt.Errorf("create admin user: %w", err)
	}
	if err := st.SetEmailConfirmed(ctx, user.ID); err != nil {
		return err
	}
	if err := st.SetAdmin(ctx, user.ID, true); err != nil {
		return err
	}
	log.Info("created administrator account", "username", cfg.AdminUser)
	return nil
}

func adminCommand(ctx context.Context, st *store.Store, cfg config.Config) error {
	sub := "create"
	if len(os.Args) > 2 {
		sub = os.Args[2]
	}
	if sub == "promote" || sub == "reset-tfa" {
		user, err := st.GetUserByUsername(ctx, cfg.AdminUser)
		if err != nil {
			return err
		}
		if sub == "promote" {
			if err := st.SetAdmin(ctx, user.ID, true); err != nil {
				return err
			}
			fmt.Printf("promoted %s to administrator\n", user.Name)
			return nil
		}
		if err := st.DisableTFA(ctx, user.ID); err != nil {
			return err
		}
		if err := st.RevokeTFAChallenges(ctx, user.ID); err != nil {
			return err
		}
		fmt.Printf("disabled 2FA for %s\n", user.Name)
		return nil
	}
	password := os.Getenv("BOOND_ADMIN_PASSWORD")
	if len(password) < 12 {
		return errors.New("BOOND_ADMIN_PASSWORD must be at least 12 characters")
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		return err
	}
	switch sub {
	case "create":
		n, err := st.AdminCountAdmins(ctx)
		if err != nil {
			return err
		}
		if n > 0 {
			return errors.New("an administrator already exists")
		}
		if _, err := st.GetUserByUsername(ctx, cfg.AdminUser); err == nil {
			return fmt.Errorf("username %q is already taken", cfg.AdminUser)
		}
		user, err := st.CreateUser(ctx, cfg.AdminUser, cfg.AdminEmail, cfg.AdminUser, hash, cfg.UserQuotaBytes)
		if err != nil {
			return err
		}
		if err := st.SetEmailConfirmed(ctx, user.ID); err != nil {
			return err
		}
		if err := st.SetAdmin(ctx, user.ID, true); err != nil {
			return err
		}
		return nil
	case "reset-password":
		user, err := st.GetUserByUsername(ctx, cfg.AdminUser)
		if err != nil {
			return err
		}
		if !user.Admin {
			return errors.New("configured user is not an administrator (use `boond admin promote`)")
		}
		if err := st.SetPasswordHash(ctx, user.ID, hash); err != nil {
			return err
		}
		_ = st.RevokeAllSessions(ctx, user.ID)
		fmt.Printf("password reset for %s\n", user.Name)
	default:
		return errors.New("unknown admin subcommand (want create, promote, or reset-password)")
	}
	return nil
}
func supervise(log *slog.Logger, name string, fn func()) {
	defer func() {
		if r := recover(); r != nil {
			log.Error("background loop panicked", "loop", name, "panic", r)
		}
	}()
	fn()
}

func cleanupLoop(ctx context.Context, st *store.Store, log *slog.Logger) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		if err := st.CleanupExpired(ctx); err != nil {
			log.Error("expired auth cleanup", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func purgeLoop(ctx context.Context, st *store.Store, log *slog.Logger, storagePath string) {
	sweep := func() {
		ids, err := st.PurgeDeletedUsers(ctx, time.Now().UTC().Add(-24*time.Hour))
		if err != nil {
			log.Error("account purge", "error", err)
			return
		}
		for _, id := range ids {
			// Remove per-user media that the database cannot reference anymore.
			for _, prefix := range []string{"avatars", "files", "cache", "covers", "backups", "oauth-icons"} {
				_ = os.RemoveAll(filepath.Join(storagePath, prefix, strconv.FormatInt(id, 10)))
			}
			log.Info("purged deleted account", "user_id", id)
		}
	}
	sweep()
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			sweep()
		}
	}
}

func reminderLoop(ctx context.Context, st *store.Store, log *slog.Logger) {
	sweep := func() {
		due, err := st.RunReminderSweep(ctx, 100)
		if err != nil {
			log.Error("reminder sweep", "error", err)
			return
		}
		for _, r := range due {
			// FCM/SMTP delivery is pluggable. With neither configured, mark the
			// reminder delivered and log it instead of retrying forever.
			log.Info("reminder due", "raindrop_id", r.ID, "user_id", r.UserID)
		}
	}
	sweep()
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			sweep()
		}
	}
}

func serve(cfg config.Config, st *store.Store, log *slog.Logger) error {
	api := httpapi.New(cfg, st, log)
	workerCtx, stopWorkers := context.WithCancel(context.Background())
	defer stopWorkers()
	api.StartBackgroundWorkers(workerCtx)
	srv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           api.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       60 * time.Second,
		WriteTimeout:      120 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	errCh := make(chan error, 1)
	go func() {
		log.Info("boond listening", "addr", cfg.Addr, "public_url", cfg.PublicURL.String())
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	select {
	case err := <-errCh:
		return err
	case <-sig:
		log.Info("shutting down")
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		return srv.Shutdown(ctx)
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

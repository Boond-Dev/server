package httpapi

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/boond-dev/server/internal/domain"
)

var backupIDRe = regexp.MustCompile(`^[0-9a-f]{24}$`)

func (s *Server) backupsList(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	items, err := s.store.ListBackups(r.Context(), u.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeItems(w, items)
}

func (s *Server) backupGenerate(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet && !acceptsJSON(r) {
		s.fail(w, r, domain.NewError(http.StatusMethodNotAllowed, "method_not_allowed", "use POST to create a backup"))
		return
	}
	u, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	if !s.limit(r, "backup:"+fmt.Sprint(u.ID), 2, time.Hour) {
		s.fail(w, r, domain.NewError(http.StatusTooManyRequests, "rate_limit", "too many backup requests"))
		return
	}
	select {
	case s.backupSlots <- struct{}{}:
		defer func() { <-s.backupSlots }()
	default:
		s.fail(w, r, domain.NewError(http.StatusTooManyRequests, "backup_busy", "another backup is in progress"))
		return
	}
	if strings.EqualFold(r.Header.Get("Purpose"), "prefetch") || strings.EqualFold(r.Header.Get("Sec-Purpose"), "prefetch") {
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if s.blobs == nil {
		s.fail(w, r, domain.Internal(errors.New("storage is not configured")))
		return
	}
	if latest, err := s.store.LatestBackup(r.Context(), u.ID); err == nil && reuseBackup(latest) {
		s.writeBackupAccepted(w, r, latest.ID, latest.Status)
		return
	}
	b, err := s.createBackupRecord(r.Context(), u)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	status := b.Status
	if r.URL.Query().Get("wait") == "1" {
		if err := s.fillBackup(r.Context(), u, b); err != nil {
			s.fail(w, r, err)
			return
		}
		status = "ready"
	} else {
		go func() {
			s.backupSlots <- struct{}{}
			defer func() { <-s.backupSlots }()
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
			defer cancel()
			if err := s.fillBackup(ctx, u, b); err != nil {
				s.log.Error("backup failed", "user_id", u.ID, "backup_id", b.ID, "error", err)
				return
			}
			if u.Email != "" {
				link := strings.TrimRight(s.cfg.AppURL.String(), "/") + "/settings/backups"
				s.sendEmail(u.Email, "Your Boond backup is ready", "Your backup is ready to download:\n\n"+link)
			}
		}()
	}
	s.writeBackupAccepted(w, r, b.ID, status)
}

func (s *Server) createBackupRecord(ctx context.Context, u *domain.User) (*domain.Backup, error) {
	if s.blobs == nil {
		return nil, domain.Internal(errors.New("storage is not configured"))
	}
	return s.store.CreateBackup(ctx, u.ID, []string{"html", "csv", "zip"})
}

func (s *Server) createBackup(ctx context.Context, u *domain.User) (*domain.Backup, error) {
	b, err := s.createBackupRecord(ctx, u)
	if err != nil {
		return nil, err
	}
	if err := s.fillBackup(ctx, u, b); err != nil {
		return nil, err
	}
	return b, nil
}

func (s *Server) fillBackup(ctx context.Context, u *domain.User, b *domain.Backup) error {
	fail := func(err error) error {
		finalCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		if finishErr := s.store.FinishBackup(finalCtx, u.ID, b.ID, 0, 0, 0, 0, err.Error()); finishErr != nil {
			s.log.Error("backup failure recording failed", "backup_id", b.ID, "error", finishErr)
		}
		return err
	}
	items, collections, err := s.store.BackupSnapshot(ctx, u.ID)
	if err != nil {
		return fail(err)
	}
	htmlBody, csvBody, err := s.exportBuffers(items, collections)
	if err != nil {
		return fail(err)
	}
	manifest, err := buildBackupManifest(u, items, collections)
	if err != nil {
		return fail(err)
	}
	zipBody, err := backupZip(map[string][]byte{
		"backup.html": htmlBody.Bytes(),
		"backup.csv":  csvBody.Bytes(),
		"backup.json": manifest,
	})
	if err != nil {
		return fail(err)
	}
	if err := checkRestore(zipBody, s.cfg.MaxUploadBytes, len(items)); err != nil {
		return fail(err)
	}
	var total int64
	for _, part := range []struct {
		name string
		data []byte
	}{
		{"backup.html", htmlBody.Bytes()},
		{"backup.csv", csvBody.Bytes()},
		{"backup.zip", zipBody},
	} {
		key := fmt.Sprintf("backups/%d/%s/%s", u.ID, b.ID, part.name)
		n, err := s.blobs.Put(key, bytes.NewReader(part.data), s.cfg.ExportMaxBytes)
		if err != nil {
			return fail(domain.NewError(http.StatusRequestEntityTooLarge, "file_size_limit", "backup too large"))
		}
		total += n
	}
	highlights := 0
	for _, item := range items {
		highlights += len(item.Highlights)
	}
	if err := s.store.FinishBackup(ctx, u.ID, b.ID, total, len(items), len(collections), highlights, ""); err != nil {
		return fail(err)
	}
	b.Status = "ready"
	if client, destination, err := s.s3ForUser(ctx, u.ID); err != nil {
		s.log.Error("resolve backup destination", "user_id", u.ID, "backup_id", b.ID, "error", err)
		_ = s.store.SetBackupRemote(ctx, u.ID, b.ID, "local", "", err.Error())
	} else if client != nil {
		if err := s.uploadRemote(ctx, client, u.ID, b.ID, destination, zipBody); err != nil {
			s.log.Error("upload backup to s3", "user_id", u.ID, "backup_id", b.ID, "destination", destination, "error", err)
		}
	}
	s.pruneBackups(ctx, u.ID)
	return nil
}

func reuseBackup(b *domain.Backup) bool {
	age := time.Since(b.Created.Time)
	return (b.Status == "ready" && age < 10*time.Minute) || (b.Status == "queued" && age < 15*time.Minute)
}

// Run the actual archive reader before publishing a restore point. A small
// compressed file can still exceed the expanded manifest or nesting limits.
func checkRestore(data []byte, maxUpload int64, want int) error {
	if int64(len(data)) > min(maxUpload, int64(64<<20)) {
		return domain.Validation("backup", "backup exceeds import upload limit")
	}
	root, err := parseImportFile("backup.zip", data)
	if err != nil {
		return domain.Validation("backup", "backup cannot be imported: "+err.Error())
	}
	var counts importCounts
	roots := importItems(root)
	for _, item := range roots {
		collectImportCounts(item, &counts)
	}
	if counts.Bookmarks != want || counts.Bookmarks > 100000 || counts.Folders > 100000 {
		return domain.Validation("backup", "backup cannot restore all bookmarks and folders")
	}
	_, err = importPlan(roots)
	return err
}

func backupZip(parts map[string][]byte) ([]byte, error) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, name := range []string{"backup.json", "backup.html", "backup.csv"} {
		data, ok := parts[name]
		if !ok {
			continue
		}
		f, err := zw.Create(name)
		if err != nil {
			return nil, err
		}
		if _, err := f.Write(data); err != nil {
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func (s *Server) writeBackupAccepted(w http.ResponseWriter, r *http.Request, id, status string) {
	w.Header().Set("Cache-Control", "no-store")
	if strings.Contains(r.Header.Get("Accept"), "application/json") {
		writeJSON(w, http.StatusOK, map[string]any{"result": true, "jobId": id, "status": status})
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte("Backup accepted. Check its status in Settings → Backups.\n"))
}

func (s *Server) backupDownload(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	id := pathParam(r, "id")
	format := strings.ToLower(pathParam(r, "format"))
	if !backupIDRe.MatchString(id) {
		s.fail(w, r, domain.NotFound("backup not found"))
		return
	}
	if format != "html" && format != "csv" && format != "zip" {
		s.fail(w, r, domain.NotFound("backup not found"))
		return
	}
	b, err := s.store.GetBackup(r.Context(), u.ID, id)
	if err != nil || b.Status != "ready" {
		s.fail(w, r, domain.NotFound("backup not found"))
		return
	}
	if s.blobs == nil {
		s.fail(w, r, domain.NotFound("backup not found"))
		return
	}
	key := fmt.Sprintf("backups/%d/%s/backup.%s", u.ID, id, format)
	var body io.Reader
	var size int64
	if f, n, err := s.blobs.Open(key); err == nil {
		defer f.Close()
		body, size = f, n
	} else if format == "zip" && b.Destination != "" && b.Destination != "local" {
		client, err := s.backupClient(r.Context(), u.ID, id, b.Destination)
		if err != nil || client == nil {
			s.fail(w, r, domain.NotFound("backup not found"))
			return
		}
		data, err := client.DownloadBackup(r.Context(), u.ID, id)
		if err != nil {
			s.fail(w, r, domain.NotFound("backup not found"))
			return
		}
		body, size = bytes.NewReader(data), int64(len(data))
	} else {
		s.fail(w, r, domain.NotFound("backup not found"))
		return
	}
	extendWriteDeadline(w, 30*time.Minute)
	w.Header().Set("Content-Disposition", `attachment; filename="boond-backup-`+id+`.`+format+`"`)
	w.Header().Set("Cache-Control", "private, no-store")
	switch format {
	case "html":
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
	case "csv":
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	case "zip":
		w.Header().Set("Content-Type", "application/zip")
	}
	_, _ = io.Copy(w, io.LimitReader(body, size))
}

package httpapi

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/boond-dev/server/internal/auth"
	"github.com/boond-dev/server/internal/domain"
	"github.com/boond-dev/server/internal/s3backup"
)

func validS3Endpoint(raw string, allowPrivate bool) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil {
		return false
	}
	if u.Scheme == "https" {
		return true
	}
	return u.Scheme == "http" && allowPrivate
}

func (s *Server) userS3Response(u *domain.UserS3Backup, operator bool) map[string]any {
	out := map[string]any{
		"configured": u != nil,
		"operator":   operator,
		"hasSecret":  u != nil && u.SecretKey != "",
	}
	if u == nil {
		return out
	}
	out["endpoint"] = u.Endpoint
	out["region"] = u.Region
	out["bucket"] = u.Bucket
	out["prefix"] = u.Prefix
	out["accessKey"] = u.AccessKey
	out["pathStyle"] = u.PathStyle
	out["sse"] = u.SSE
	out["enabled"] = u.Enabled
	out["updated"] = u.Updated
	out["lastTestAt"] = u.LastTestAt
	out["lastTestOk"] = u.LastTestOK
	out["lastTestError"] = u.LastTestErr
	return out
}

func (s *Server) getUserS3(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireSessionUser(w, r)
	if !ok {
		return
	}
	cfg, err := s.store.GetUserS3(r.Context(), u.ID)
	if err != nil {
		if domain.AsError(err).Status == http.StatusNotFound {
			writeJSON(w, http.StatusOK, map[string]any{"result": true, "destination": s.userS3Response(nil, s.s3 != nil)})
			return
		}
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": true, "destination": s.userS3Response(cfg, s.s3 != nil)})
}

func (s *Server) saveUserS3(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireSessionUser(w, r)
	if !ok {
		return
	}
	var req struct {
		Endpoint  string `json:"endpoint"`
		Region    string `json:"region"`
		Bucket    string `json:"bucket"`
		Prefix    string `json:"prefix"`
		AccessKey string `json:"accessKey"`
		SecretKey string `json:"secretKey"`
		PathStyle bool   `json:"pathStyle"`
		SSE       string `json:"sse"`
		Enabled   *bool  `json:"enabled"`
	}
	if err := decodeJSON(r, &req); err != nil {
		s.fail(w, r, domain.Validation("body", "invalid JSON body"))
		return
	}
	req.Endpoint = strings.TrimRight(strings.TrimSpace(req.Endpoint), "/")
	req.Region = strings.TrimSpace(req.Region)
	req.Bucket = strings.TrimSpace(req.Bucket)
	req.Prefix = strings.Trim(strings.TrimSpace(req.Prefix), "/")
	req.AccessKey = strings.TrimSpace(req.AccessKey)
	if req.Region == "" {
		req.Region = "us-east-1"
	}
	if req.Bucket == "" || req.AccessKey == "" {
		s.fail(w, r, domain.Validation("bucket", "bucket and accessKey are required"))
		return
	}
	if req.Endpoint != "" && !validS3Endpoint(req.Endpoint, s.cfg.UserS3AllowPrivate) {
		s.fail(w, r, domain.Validation("endpoint", "endpoint must be https (or http when private S3 is enabled)"))
		return
	}
	if req.Prefix != "" && strings.Contains(req.Prefix, "..") {
		s.fail(w, r, domain.Validation("prefix", "invalid prefix"))
		return
	}
	if req.SSE != "" && req.SSE != "AES256" && req.SSE != "aws:kms" {
		s.fail(w, r, domain.Validation("sse", "sse must be AES256, aws:kms, or empty"))
		return
	}
	existing, _ := s.store.GetUserS3(r.Context(), u.ID)
	if req.SecretKey == "" && existing == nil {
		s.fail(w, r, domain.Validation("secretKey", "secretKey is required"))
		return
	}
	sealed := ""
	if req.SecretKey != "" {
		var err error
		sealed, err = auth.Seal(s.cfg.SealingKey, req.SecretKey)
		if err != nil {
			s.fail(w, r, domain.Internal(err))
			return
		}
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	in := domain.UserS3Backup{
		Endpoint: req.Endpoint, Region: req.Region, Bucket: req.Bucket, Prefix: req.Prefix,
		AccessKey: req.AccessKey, PathStyle: req.PathStyle, SSE: req.SSE, Enabled: enabled,
	}
	if err := s.store.SaveUserS3(r.Context(), u.ID, in, sealed); err != nil {
		s.fail(w, r, err)
		return
	}
	s.audit(r, "user.s3.save", "backup_destination", map[string]any{"bucket": req.Bucket})
	cfg, _ := s.store.GetUserS3(r.Context(), u.ID)
	writeJSON(w, http.StatusOK, map[string]any{"result": true, "destination": s.userS3Response(cfg, s.s3 != nil)})
}

func (s *Server) deleteUserS3(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireSessionUser(w, r)
	if !ok {
		return
	}
	if err := s.store.DeleteUserS3(r.Context(), u.ID); err != nil {
		s.fail(w, r, err)
		return
	}
	s.audit(r, "user.s3.delete", "backup_destination", nil)
	writeJSON(w, http.StatusOK, map[string]any{"result": true})
}

func (s *Server) testUserS3(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireSessionUser(w, r)
	if !ok {
		return
	}
	cfg, err := s.store.GetUserS3(r.Context(), u.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	client, err := s.userS3ClientFromConfig(cfg)
	if err != nil {
		s.fail(w, r, domain.Validation("secretKey", err.Error()))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	if err := client.Test(ctx); err != nil {
		_ = s.store.SetUserS3Test(r.Context(), u.ID, false, err.Error())
		s.fail(w, r, domain.NewError(http.StatusBadGateway, "s3_test_failed", err.Error()))
		return
	}
	_ = s.store.SetUserS3Test(r.Context(), u.ID, true, "")
	writeJSON(w, http.StatusOK, map[string]any{"result": true, "ok": true})
}

func (s *Server) userS3ClientFromConfig(cfg *domain.UserS3Backup) (*s3backup.Client, error) {
	secret, err := auth.Open(s.cfg.SealingKey, cfg.SecretKey)
	if err != nil {
		return nil, errors.New("stored S3 secret cannot be decrypted")
	}
	return s3backup.NewWithPolicy(cfg.Endpoint, cfg.Region, cfg.Bucket, cfg.Prefix,
		cfg.AccessKey, secret, cfg.PathStyle, cfg.SSE, s.cfg.UserS3AllowPrivate), nil
}

func (s *Server) s3ForUser(ctx context.Context, userID int64) (*s3backup.Client, string, error) {
	cfg, err := s.store.GetUserS3(ctx, userID)
	if err == nil && cfg.Enabled {
		client, err := s.userS3ClientFromConfig(cfg)
		if err != nil {
			return nil, "user", err
		}
		return client, "user", nil
	}
	if err != nil && domain.AsError(err).Status != http.StatusNotFound {
		return nil, "", err
	}
	if s.s3 != nil {
		return s.s3, "operator", nil
	}
	return nil, "", nil
}

func (s *Server) uploadRemote(ctx context.Context, client *s3backup.Client, userID int64, id, destination string, data []byte) error {
	release, err := s.store.LeaseBackupRemote(ctx, userID, id)
	if err != nil {
		return err
	}
	defer release()
	ctx, cancelUpload := context.WithTimeout(ctx, 15*time.Minute)
	defer cancelUpload()
	location := client.Location(userID, id)
	if err := s.store.SetBackupRemote(ctx, userID, id, destination, location, "S3 upload pending"); err != nil {
		return err
	}
	err = client.UploadBackup(ctx, userID, id, data)
	failure := ""
	if err != nil {
		failure = err.Error()
	}
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if recordErr := s.store.SetBackupRemote(finish, userID, id, destination, location, failure); recordErr != nil {
		return recordErr
	}
	return err
}

func (s *Server) backupClient(ctx context.Context, userID int64, id, destination string) (*s3backup.Client, error) {
	client, err := s.s3ForBackupDestination(ctx, userID, destination)
	if err != nil {
		return nil, err
	}
	if client == nil {
		return nil, errors.New("no remote destination")
	}
	if err := s.store.CheckBackupLocation(ctx, userID, id, destination, client.Location(userID, id)); err != nil {
		return nil, err
	}
	return client, nil
}

func (s *Server) s3ForBackupDestination(ctx context.Context, userID int64, destination string) (*s3backup.Client, error) {
	switch destination {
	case "operator":
		if s.s3 == nil {
			return nil, errors.New("operator S3 is not configured")
		}
		return s.s3, nil
	case "user":
		cfg, err := s.store.GetUserS3(ctx, userID)
		if err != nil {
			return nil, err
		}
		return s.userS3ClientFromConfig(cfg)
	default:
		return nil, nil
	}
}

func (s *Server) uploadBackupToS3(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireSessionUser(w, r)
	if !ok {
		return
	}
	id := pathParam(r, "id")
	if !backupIDRe.MatchString(id) {
		s.fail(w, r, domain.NotFound("backup not found"))
		return
	}
	b, err := s.store.GetBackup(r.Context(), u.ID, id)
	if err != nil || b.Status != "ready" {
		s.fail(w, r, domain.NotFound("backup not found"))
		return
	}
	client, destination, err := s.s3ForUser(r.Context(), u.ID)
	if err != nil {
		s.fail(w, r, domain.NewError(http.StatusBadGateway, "s3_unavailable", err.Error()))
		return
	}
	if client == nil {
		s.fail(w, r, domain.NewError(http.StatusConflict, "s3_not_configured", "no S3 backup destination is configured"))
		return
	}
	if s.blobs == nil {
		s.fail(w, r, domain.NotFound("backup not found"))
		return
	}
	f, _, err := s.blobs.Open(fmt.Sprintf("backups/%d/%s/backup.zip", u.ID, id))
	if err != nil {
		s.fail(w, r, domain.NotFound("backup not found"))
		return
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, s.cfg.ExportMaxBytes+1))
	if err != nil || int64(len(data)) > s.cfg.ExportMaxBytes {
		s.fail(w, r, domain.NewError(http.StatusRequestEntityTooLarge, "file_size_limit", "backup too large"))
		return
	}
	if err := s.uploadRemote(r.Context(), client, u.ID, id, destination, data); err != nil {
		s.fail(w, r, domain.NewError(http.StatusBadGateway, "s3_upload_failed", err.Error()))
		return
	}
	s.audit(r, "user.s3.upload", id, map[string]any{"destination": destination})
	writeJSON(w, http.StatusOK, map[string]any{"result": true, "destination": destination})
}

func (s *Server) deleteBackupFromS3(w http.ResponseWriter, r *http.Request) {
	u, ok := s.requireSessionUser(w, r)
	if !ok {
		return
	}
	id := pathParam(r, "id")
	if !backupIDRe.MatchString(id) {
		s.fail(w, r, domain.NotFound("backup not found"))
		return
	}
	b, err := s.store.GetBackup(r.Context(), u.ID, id)
	if err != nil {
		s.fail(w, r, domain.NotFound("backup not found"))
		return
	}
	release, err := s.store.LeaseBackupRemote(r.Context(), u.ID, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	defer release()
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Minute)
	defer cancel()
	destination := b.Destination
	client, err := s.backupClient(r.Context(), u.ID, id, destination)
	if err != nil {
		s.fail(w, r, domain.NewError(http.StatusBadGateway, "s3_unavailable", err.Error()))
		return
	}
	if client == nil {
		s.fail(w, r, domain.NewError(http.StatusConflict, "s3_not_configured", "no S3 backup destination is configured"))
		return
	}
	if err := client.DeleteBackup(ctx, u.ID, id); err != nil {
		s.fail(w, r, domain.NewError(http.StatusBadGateway, "s3_delete_failed", err.Error()))
		return
	}
	if err := s.store.ClearBackupRemote(r.Context(), u.ID, id, client.Location(u.ID, id)); err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": true})
}

package httpapi

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// StartBackgroundWorkers starts timers that should run once for the process.
// It is separated from New so tests and handlers never spawn workers.
func (s *Server) StartBackgroundWorkers(ctx context.Context) {
	go s.limiterCleanupLoop(ctx)
	go s.blobCleanupLoop(ctx)
	go s.backupMaintenanceLoop(ctx)
	if s.cfg.AutoBackup {
		go s.autoBackupLoop(ctx)
	}
}

// Interrupted jobs and failed deletes must recover even if automatic backups
// are disabled and nobody requests another backup.
func (s *Server) backupMaintenanceLoop(ctx context.Context) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		pending, err := s.store.BackupMaintenance(ctx)
		if err != nil {
			s.log.Error("backup maintenance", "error", err)
		} else {
			for _, b := range pending {
				if ctx.Err() != nil {
					return
				}
				if err := s.removeBackup(ctx, b.UserID, b.ID); err != nil {
					s.log.Error("retry backup cleanup", "backup_id", b.ID, "error", err)
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Server) limiterCleanupLoop(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			s.limiter.mu.Lock()
			for key, w := range s.limiter.windows {
				if now.Sub(w.start) > 2*time.Hour {
					delete(s.limiter.windows, key)
				}
			}
			s.limiter.mu.Unlock()
		}
	}
}

func (s *Server) autoBackupLoop(ctx context.Context) {
	s.autoBackupSweep(ctx)
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.autoBackupSweep(ctx)
		}
	}
}

func (s *Server) autoBackupSweep(ctx context.Context) {
	ids, err := s.store.ListUserIDs(ctx)
	if err != nil {
		s.log.Error("automatic backup: list users", "error", err)
		return
	}
	for _, id := range ids {
		user, err := s.store.GetUserByID(ctx, id)
		if err != nil {
			continue
		}
		latest, err := s.store.LatestBackup(ctx, id)
		if err == nil && latest.Status == "ready" && time.Since(latest.Created.Time) < s.cfg.BackupInterval {
			// Never let an empty/stale backup suppress a backup for a user who
			// now has bookmarks (for example, data imported after the last run).
			if latest.Items == 0 {
				if n, countErr := s.store.CountLiveRaindrops(ctx, id); countErr == nil && n > 0 {
					s.log.Info("automatic backup: refreshing empty backup", "user_id", id, "bookmarks", n)
				} else {
					continue
				}
			} else {
				continue
			}
		}
		b, err := s.createBackup(ctx, user)
		if err != nil {
			s.log.Error("automatic backup failed", "user_id", id, "error", err)
			continue
		}
		s.log.Info("automatic backup ready", "user_id", id, "backup_id", b.ID)
		if user.Email != "" {
			s.sendEmail(user.Email, "Your Boond backup is ready", "An automatic backup is ready in Settings → Backups.")
		}
	}
}

func (s *Server) pruneBackups(ctx context.Context, userID int64) {
	if s.cfg.BackupRetention < 1 {
		return
	}
	items, err := s.store.PrunableBackups(ctx, userID, s.cfg.BackupRetention)
	if err != nil {
		s.log.Error("list expired backups", "error", err)
		return
	}
	for _, b := range items {
		if err := s.removeBackup(ctx, userID, b.ID); err != nil {
			s.log.Error("backup cleanup pending", "backup_id", b.ID, "error", err)
		}
	}
}

func (s *Server) removeBackup(ctx context.Context, userID int64, id string) error {
	if s.blobs == nil {
		return errors.New("backup storage unavailable")
	}
	release, err := s.store.LeaseBackupRemote(ctx, userID, id)
	if err != nil {
		return err
	}
	defer release()
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	destination, err := s.store.MarkBackupDeleting(ctx, userID, id)
	if err != nil {
		return err
	}
	if destination != "" && destination != "local" {
		client, err := s.backupClient(ctx, userID, id, destination)
		if err != nil {
			return err
		}
		if err := client.DeleteBackup(ctx, userID, id); err != nil {
			return err
		}
		if err := s.store.ClearBackupRemote(ctx, userID, id, client.Location(userID, id)); err != nil {
			return err
		}
	}
	for _, ext := range []string{"html", "csv", "zip"} {
		if err := s.blobs.Delete(fmt.Sprintf("backups/%d/%s/backup.%s", userID, id, ext)); err != nil {
			return err
		}
	}
	return s.store.DeleteBackup(ctx, userID, id)
}

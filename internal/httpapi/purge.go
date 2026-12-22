package httpapi

import (
	"context"
	"time"

	"github.com/boond-dev/server/internal/store"
)

func (s *Server) cleanupPurges(ctx context.Context, files []store.PurgedFile) {
	if s.blobs == nil {
		return
	}
	var done []string
	for _, f := range files {
		if ctx.Err() != nil {
			return
		}
		if err := s.blobs.Delete(f.Key); err == nil {
			done = append(done, f.Key)
		} else {
			s.log.Error("file deletion deferred", "error", err)
		}
	}
	if len(done) > 0 {
		if err := s.store.CompletePurges(ctx, done); err != nil {
			s.log.Error("record file cleanup", "error", err)
		}
	}
}

func (s *Server) blobCleanupLoop(ctx context.Context) {
	if s.blobs == nil {
		return
	}
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		files, err := s.store.PendingPurges(ctx)
		if err != nil {
			s.log.Error("load pending file cleanup", "error", err)
		} else {
			s.cleanupPurges(ctx, files)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

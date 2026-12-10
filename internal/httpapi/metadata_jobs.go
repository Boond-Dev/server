package httpapi

import (
	"context"
	"time"
)

type metadataJob struct {
	userID int64
	id     int64
	link   string
}

// metadataPerUserQueue bounds how many enrichment jobs one account can have in
// flight, so a bulk client cannot turn the queue into an outbound-request storm.
const metadataPerUserQueue = 10

// scheduleMetadataEnrich queues a background fetch of the bookmark's page so the
// fields a client left empty (usually the description) get filled in. The official
// Raindrop server does the same on `pleaseParse`; without it a bookmark saved with
// only a title never gains a description.
func (s *Server) scheduleMetadataEnrich(userID, id int64, link string) {
	if link == "" {
		return
	}
	s.metadataOnce.Do(func() {
		for i := 0; i < 4; i++ {
			go s.metadataWorker()
		}
	})
	s.metadataMu.Lock()
	if s.metadataUsers[userID] >= metadataPerUserQueue {
		s.metadataMu.Unlock()
		s.log.Warn("per-user metadata queue full; skipping enrichment", "user_id", userID, "raindrop_id", id)
		return
	}
	s.metadataUsers[userID]++
	s.metadataMu.Unlock()
	select {
	case s.metadataJobs <- metadataJob{userID: userID, id: id, link: link}:
	default:
		s.metadataMu.Lock()
		s.metadataUsers[userID]--
		s.metadataMu.Unlock()
		s.log.Warn("metadata queue full; skipping enrichment", "user_id", userID, "raindrop_id", id)
	}
}

func (s *Server) metadataDone(userID int64) {
	s.metadataMu.Lock()
	if s.metadataUsers[userID] > 0 {
		s.metadataUsers[userID]--
	}
	s.metadataMu.Unlock()
}

func (s *Server) metadataWorker() {
	for job := range s.metadataJobs {
		func() {
			defer s.metadataDone(job.userID)
			defer func() {
				if r := recover(); r != nil {
					s.log.Error("metadata enrichment panicked", "raindrop_id", job.id, "panic", r)
				}
			}()
			s.enrichMetadata(job)
		}()
	}
}

func (s *Server) enrichMetadata(job metadataJob) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	meta := s.fetchPageMetadata(ctx, job.link)
	if meta.Title == "" && meta.Excerpt == "" && len(meta.Media) == 0 && meta.Type == "" {
		return
	}
	cover := ""
	if len(meta.Media) > 0 {
		cover = meta.Media[0].Link
	}
	changed, err := s.store.EnrichRaindropMetadata(ctx, job.userID, job.id,
		meta.Title, meta.Excerpt, cover, meta.Media, meta.Type)
	if err != nil {
		s.log.Warn("metadata enrichment failed", "raindrop_id", job.id, "error", err)
		return
	}
	if changed {
		_ = s.store.BumpUserLastAction(ctx, job.userID)
	}
}

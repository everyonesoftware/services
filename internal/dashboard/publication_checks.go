package dashboard

import (
	"context"
	"log"
	"time"

	"services/internal/groups"
)

const maxPendingPublicationChecks = 64

type publicationCheckKey struct {
	repository, run string
	attempt         int
}

type publicationCheckScheduler interface {
	SchedulePublication(context.Context, groups.ImagePublication, []groups.Container) error
}

// Configured-tag checks must not wait for a registry alias scan. Coalesce
// accepted receipts independently; the regular monitor covers any overflow.
func (s *Server) queuePublicationCheck(publication groups.ImagePublication) {
	scheduler, ok := s.updates.(publicationCheckScheduler)
	if !ok || s.source == nil && s.actionSource == nil {
		return
	}
	s.publicationChecksMu.Lock()
	defer s.publicationChecksMu.Unlock()
	if s.publicationChecksPending == nil {
		s.publicationChecksPending = make(map[publicationCheckKey]groups.ImagePublication)
	}
	if len(s.publicationChecksPending) < maxPendingPublicationChecks {
		key := publicationCheckKey{publication.Repository, publication.RunID, publication.RunAttempt}
		s.publicationChecksPending[key] = publication
	}
	if !s.publicationChecksActive {
		s.publicationChecksActive = true
		go s.refreshPublicationChecks(scheduler)
	}
}

func (s *Server) refreshPublicationChecks(scheduler publicationCheckScheduler) {
	for {
		s.publicationChecksMu.Lock()
		batch := s.publicationChecksPending
		s.publicationChecksPending = nil
		if len(batch) == 0 {
			s.publicationChecksActive = false
			s.publicationChecksMu.Unlock()
			return
		}
		s.publicationChecksMu.Unlock()

		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		containers, err := s.liveRegistryTagContainers(ctx)
		if err == nil {
			for _, publication := range batch {
				if ctx.Err() != nil {
					break
				}
				if err := scheduler.SchedulePublication(ctx, publication, containers); err != nil {
					log.Printf("could not schedule accepted publication's registry check: %v", err)
				}
			}
		}
		cancel()
	}
}

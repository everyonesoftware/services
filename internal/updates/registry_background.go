package updates

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"slices"
	"time"

	"services/internal/groups"
)

type backgroundKey struct {
	ref           imageReference
	publicationID int64
}

type backgroundCheck struct {
	backgroundKey
	store       *PublicationStore
	scheduledAt time.Time
}

// SchedulePublication prompts checks only for configured tags whose committed
// receipt is this exact event. A partially stale receipt cannot schedule its
// rejected tags. Queued work revalidates the event ID before reserving any tag.
// Any overflow is left due for the next inventory poll instead of growing the
// queue; the receipt has already invalidated obsolete observations.
func (c *Checker) SchedulePublication(ctx context.Context, p groups.ImagePublication, containers []groups.Container) error {
	if err := ValidatePublication(p); err != nil {
		return err
	}
	payload, err := canonicalPublicationPayload(p)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.publicationStore == nil {
		return errors.New("publication store unavailable")
	}
	tx, err := c.publicationStore.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now()
	seen := make(map[string]struct{})
	for _, container := range containers {
		ref, supported, _ := configuredTag(container)
		if !supported || ref.canonicalRepository() != p.Repository || !slices.Contains(p.Tags, ref.tag) {
			continue
		}
		if _, ok := seen[ref.key()]; ok {
			continue
		}
		seen[ref.key()] = struct{}{}
		var id int64
		err := tx.QueryRowContext(ctx, `SELECT t.event_id FROM publication_tags t
 JOIN publication_events e ON e.id=t.event_id WHERE t.repository=? AND t.tag=?
 AND e.run_id=? AND e.attempt=? AND e.payload=?`, p.Repository, ref.tag, p.RunID, p.RunAttempt, string(payload)).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		result, err := readRegistryCheck(ctx, tx, ref)
		if err != nil {
			return err
		}
		if result.checkedAt.IsZero() && !result.active {
			c.enqueueLocked(ref, id, now)
		}
	}
	return nil
}

func (c *Checker) enqueueLocked(ref imageReference, publicationID int64, scheduledAt time.Time) {
	key := backgroundKey{ref, publicationID}
	if _, exists := c.pending[key]; exists || c.registry == nil || len(c.queue) >= maxBackgroundRegistryQueue {
		return
	}
	c.pending[key] = struct{}{}
	c.queue = append(c.queue, backgroundCheck{key, c.publicationStore, scheduledAt})
	if c.workers < maxBackgroundRegistryWorkers {
		c.workers++
		go c.runBackground()
	}
}

func (c *Checker) runBackground() {
	for {
		c.mu.Lock()
		if len(c.queue) == 0 {
			c.workers--
			c.mu.Unlock()
			return
		}
		check := c.queue[0]
		c.queue[0] = backgroundCheck{}
		c.queue = c.queue[1:]
		c.mu.Unlock()
		c.runBackgroundCheck(check)
		c.mu.Lock()
		delete(c.pending, check.backgroundKey)
		c.mu.Unlock()
	}
}

func (c *Checker) runBackgroundCheck(check backgroundCheck) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	checks, err := c.reserve(ctx, []imageReference{check.ref}, &check.publicationID, check.store, check.scheduledAt)
	if err == nil {
		err = c.complete(ctx, checks[0])
	}
	if err != nil && !errors.Is(err, errCheckSuperseded) {
		log.Printf("update monitor could not check %s: %v", check.ref.key(), err)
	}
}

func (c *Checker) refresh(ref imageReference, publicationID int64) {
	c.mu.Lock()
	check := backgroundCheck{backgroundKey{ref, publicationID}, c.publicationStore, time.Now()}
	c.mu.Unlock()
	c.runBackgroundCheck(check)
}

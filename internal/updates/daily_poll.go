package updates

import (
	"context"
	"errors"
	"log"
	"sync"
	"time"

	"services/internal/groups"
)

// Run attempts discovery at startup if due, then once per interval. Manual
// checks don't change the schedule; inventory and registry failures don't retry
// early. Each sweep finishes before the next starts, with no catch-up queue.
func (c *Checker) Run(ctx context.Context, source ContainerSource, onPoll func(context.Context, []groups.Container)) {
	for ctx.Err() == nil {
		next := c.pollAt(ctx, source, onPoll, time.Now())
		timer := time.NewTimer(time.Until(next))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func (c *Checker) pollAt(ctx context.Context, source ContainerSource, onPoll func(context.Context, []groups.Container), now time.Time) time.Time {
	attemptedAt, claimed, err := c.claimPoll(ctx, now)
	if err != nil {
		log.Printf("update monitor could not record daily registry poll: %v", err)
		return now.Add(c.interval)
	}
	next := attemptedAt.Add(c.interval)
	if !claimed || ctx.Err() != nil {
		return next
	}

	readCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	var containers []groups.Container
	if live, ok := source.(interface {
		ContainersContext(context.Context) ([]groups.Container, error)
	}); ok {
		containers, err = live.ContainersContext(readCtx)
	} else {
		containers, err = source.Containers()
	}
	cancel()
	if err != nil {
		log.Printf("update monitor could not read Docker containers: %v", err)
		return next
	}

	var eligible []groups.Container
	refs := make(map[imageReference]struct{})
	for _, container := range containers {
		if ref, ok, _ := configuredTag(container); ok {
			eligible = append(eligible, container)
			refs[ref] = struct{}{}
		}
	}
	var wg sync.WaitGroup
	if len(eligible) != 0 && onPoll != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			onPoll(ctx, eligible)
		}()
	}
	jobs := make(chan imageReference)
	for range min(maxBackgroundRegistryWorkers, len(refs)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for ref := range jobs {
				if ctx.Err() != nil {
					return
				}
				c.pollTag(ctx, ref, now)
			}
		}()
	}
dispatch:
	for ref := range refs {
		select {
		case <-ctx.Done():
			break dispatch
		case jobs <- ref:
		}
	}
	close(jobs)
	wg.Wait()
	return next
}

func (c *Checker) pollTag(ctx context.Context, ref imageReference, scheduledAt time.Time) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	checks, err := c.reserve(ctx, []imageReference{ref}, nil, nil, scheduledAt)
	if err == nil {
		err = c.complete(ctx, checks[0])
	}
	if err != nil && !errors.Is(err, errCheckSuperseded) && !errors.Is(err, context.Canceled) {
		log.Printf("update monitor could not check %s: %v", ref.key(), err)
	}
}

func (c *Checker) claimPoll(ctx context.Context, now time.Time) (time.Time, bool, error) {
	c.mu.Lock()
	store := c.publicationStore
	if store == nil {
		defer c.mu.Unlock()
		if !c.lastPoll.IsZero() && now.Sub(c.lastPoll) < c.interval {
			return c.lastPoll, false, nil
		}
		c.lastPoll = now
		return now, true, nil
	}
	c.mu.Unlock()

	// Write the attempt before Docker or registry I/O, so a crash or failed
	// request cannot trigger repeated polls on restart. The conditional update
	// also gives competing processes using the same database one claimant.
	result, err := store.db.ExecContext(ctx, `UPDATE registry_poll SET attempted_at=? WHERE id=1 AND (attempted_at=0 OR attempted_at<=?)`, now.UnixNano(), now.Add(-c.interval).UnixNano())
	if err != nil {
		return time.Time{}, false, err
	}
	changed, err := result.RowsAffected()
	if err != nil || changed != 0 {
		return now, changed != 0, err
	}
	var last int64
	err = store.db.QueryRowContext(ctx, `SELECT attempted_at FROM registry_poll WHERE id=1`).Scan(&last)
	return time.Unix(0, last), false, err
}

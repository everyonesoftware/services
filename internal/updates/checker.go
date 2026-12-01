package updates

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"

	"services/internal/groups"
)

const maxBackgroundRegistryWorkers = 4
const maxBackgroundRegistryQueue = 64
const maxProjectReviewLookups = 4

const defaultPollInterval = 6 * time.Hour
const defaultFailureRetryInterval = 15 * time.Minute

var errCheckSuperseded = errors.New("registry check was superseded; retry to verify the current tag")

type Registry interface {
	ManifestDigest(context.Context, string) (string, error)
}

type ContainerSource interface {
	Containers() ([]groups.Container, error)
}

type cachedResult struct {
	publication   *groups.ImagePublication
	publicationID int64
	digest        string
	checkedAt     time.Time // The last registry completion, never a receipt time.
	generation    uint64
	active        bool
	token         []byte
}

type Checker struct {
	// Lock order is always checker.mu before store I/O. Stores never call checkers.
	publicationStore *PublicationStore
	registry         Registry
	interval         time.Duration
	retryInterval    time.Duration
	mu               sync.Mutex
	results          map[string]cachedResult
	pending          map[backgroundKey]struct{}
	queue            []backgroundCheck
	workers          int
	nextCheck        uint64
	reviewSlots      chan struct{}
}

func NewChecker(registry Registry, interval time.Duration) *Checker {
	return newChecker(registry, interval, defaultFailureRetryInterval)
}

func newChecker(registry Registry, interval, retryInterval time.Duration) *Checker {
	if interval <= 0 {
		interval = defaultPollInterval
	}
	if retryInterval <= 0 || retryInterval > interval {
		retryInterval = defaultFailureRetryInterval
		if retryInterval > interval {
			retryInterval = interval
		}
	}
	return &Checker{
		registry:      registry,
		interval:      interval,
		retryInterval: retryInterval,
		results:       make(map[string]cachedResult),
		pending:       make(map[backgroundKey]struct{}),
		reviewSlots:   make(chan struct{}, maxProjectReviewLookups),
	}
}

// SetPublicationStore enables durable notification reads and acceptance. The caller
// owns the store's lifetime and must close it after the checker has stopped.
func (c *Checker) SetPublicationStore(store *PublicationStore) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.publicationStore = store
	c.results = make(map[string]cachedResult)
}

// AcceptPublication validates and durably records provenance without registry I/O
// or deployment. Duplicate/stale receipts never refresh the original receipt time.
func (c *Checker) AcceptPublication(ctx context.Context, p groups.ImagePublication) (string, error) {
	if err := ValidatePublication(p); err != nil {
		return "", err
	}
	p = copyPublication(p)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.publicationStore == nil {
		return "", fmt.Errorf("publication store unavailable")
	}
	return c.publicationStore.accept(ctx, p)
}

// AcceptVerifiedPublication accepts a receipt authorized by the verified provider
// binding. Unmanaged calls should use AcceptPublication without this evidence.
func (c *Checker) AcceptVerifiedPublication(ctx context.Context, p groups.ImagePublication, binding PublicationBinding) (string, error) {
	return c.AcceptPublication(WithVerifiedPublicationBinding(ctx, binding), p)
}

type registryReader interface {
	bindingQuerier
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func (c *Checker) readResultLocked(ctx context.Context, q registryReader, ref imageReference) (cachedResult, error) {
	if q != nil {
		return readRegistryCheck(ctx, q, ref)
	}
	return c.results[ref.key()], nil
}

func configuredTag(container groups.Container) (imageReference, bool, error) {
	if container.Project == "" || container.State != "running" || container.MonitorStatus == "missing" {
		return imageReference{}, false, nil
	}
	ref, err := parseReference(container.Image)
	return ref, err == nil, err
}

func (c *Checker) annotate(ctx context.Context, q registryReader, now time.Time, container *groups.Container, ref imageReference, supported bool, refErr error, result cachedResult, readErr error) bool {
	container.UpdateAvailable = false
	container.UpdateRelation = ""
	container.UpdatePublication = nil
	container.CurrentDigest = ""
	container.ProposedDigest = ""
	container.UpdateStatus = "unavailable"
	container.UpdateError = ""
	container.UpdateCheckedAt = ""
	if refErr != nil {
		container.UpdateStatus = "unsupported"
		container.UpdateError = "Only public Docker Hub and GHCR tags can be checked; pinned digests do not move"
	}
	if !supported {
		return false
	}
	container.CurrentDigest = localRepositoryDigest(ref, container.RepoDigests)
	container.UpdateStatus = "checking"
	if container.CurrentDigest == "" {
		container.UpdateStatus = "unknown"
		container.UpdateError = "The running image has no matching repository digest"
	}
	if readErr != nil {
		log.Printf("update monitor could not read registry cache: %v", readErr)
		container.UpdateStatus = "error"
		container.UpdateError = "Registry check state is unavailable"
		return false
	}
	if result.checkedAt.IsZero() {
		return !result.active
	}
	if result.digest == "" {
		container.UpdateStatus = "error"
		container.UpdateError = "Registry check failed; authentication or registry availability may be required"
		return now.Sub(result.checkedAt) >= c.retryInterval
	}
	container.UpdateCheckedAt = result.checkedAt.UTC().Format(time.RFC3339)
	if now.Sub(result.checkedAt) >= c.interval {
		return true
	}
	if container.CurrentDigest == "" {
		return false
	}
	container.UpdateStatus = "current"
	if result.publication != nil {
		p := copyPublication(*result.publication)
		container.UpdatePublication = &p
	}
	if hasLocalDigest(ref, container.RepoDigests, result.digest) {
		container.CurrentDigest = result.digest
		return false
	}
	container.ProposedDigest = result.digest
	container.UpdateAvailable = true
	container.UpdateStatus = "available"
	container.UpdateRelation = "different"
	if q != nil {
		relation, err := versionRelation(ctx, q, ref, ghcrRepositoryDigests(ref, container.RepoDigests), result.digest)
		if err != nil {
			log.Printf("update monitor could not read publication history: %v", err)
		} else if relation == "rollback" {
			container.UpdateStatus = "rollback"
			container.UpdateAvailable = false
			container.UpdateRelation = ""
		} else {
			container.UpdateRelation = relation
		}
	}
	return false
}

// Apply attaches cached read-only update state and schedules stale registry checks.
func (c *Checker) Apply(containers []groups.Container) { c.apply(containers, true) }

// ApplyCached attaches read-only update state without starting registry I/O.
func (c *Checker) ApplyCached(containers []groups.Container) { c.apply(containers, false) }

func (c *Checker) apply(containers []groups.Container, schedule bool) {
	ctx := context.Background()
	now := time.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	var q registryReader
	var snapshotErr error
	if c.publicationStore != nil {
		var tx *sql.Tx
		tx, snapshotErr = c.publicationStore.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		if snapshotErr == nil {
			defer tx.Rollback()
			q = tx
		}
	}
	for index := range containers {
		container := &containers[index]
		ref, supported, refErr := configuredTag(*container)
		var result cachedResult
		readErr := snapshotErr
		if supported && readErr == nil {
			result, readErr = c.readResultLocked(ctx, q, ref)
		}
		if due := c.annotate(ctx, q, now, container, ref, supported, refErr, result, readErr); due && schedule {
			c.enqueueLocked(ref, result.publicationID, now)
		}
	}
}

// CheckNow reserves every distinct running Compose tag before the first lookup.
// It annotates containers only after validating every outcome together against
// one snapshot. The caller must consume this slice without a second cache read.
func (c *Checker) CheckNow(ctx context.Context, containers []groups.Container) error {
	return c.checkBatch(ctx, containers, c.completeSerial)
}

// CheckProjectReview uses bounded concurrent lookups for interactive reviews.
// It keeps the same reservation and final snapshot checks as CheckNow.
func (c *Checker) CheckProjectReview(ctx context.Context, containers []groups.Container) error {
	return c.checkBatch(ctx, containers, c.completeProjectReview)
}

func (c *Checker) checkBatch(ctx context.Context, containers []groups.Container, complete func(context.Context, []registryReservation) error) error {
	refs := make([]imageReference, 0)
	seen := make(map[string]struct{})
	for _, container := range containers {
		ref, supported, _ := configuredTag(container)
		if !supported {
			continue
		}
		if _, ok := seen[ref.key()]; ok {
			continue
		}
		seen[ref.key()] = struct{}{}
		refs = append(refs, ref)
	}
	reservations, err := c.reserve(ctx, refs, nil, nil, time.Time{})
	if err != nil {
		return err
	}
	if err := complete(ctx, reservations); err != nil {
		return err
	}
	return c.reviewSnapshot(ctx, containers, reservations)
}

func (c *Checker) completeSerial(ctx context.Context, reservations []registryReservation) error {
	var firstErr error
	for _, check := range reservations {
		// Do not spend an independent SQLite completion grace period on
		// reservations whose I/O never started after this batch was canceled.
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := c.complete(ctx, check); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (c *Checker) completeProjectReview(ctx context.Context, reservations []registryReservation) error {
	lookup, stopLookups := context.WithCancelCause(ctx)
	defer stopLookups(nil)
	// Caller cancellation still allows already-started checks to record a
	// failure. A storage failure stops both lookups and further writes.
	persist, stopWrites := context.WithCancel(context.WithoutCancel(ctx))
	defer stopWrites()
	storageFailed := func(err error) {
		stopLookups(err)
		stopWrites()
	}
	var workers sync.WaitGroup
	jobs := make(chan int)
	results := make([]error, len(reservations))
	for range min(maxProjectReviewLookups, len(reservations)) {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for i := range jobs {
				// Share capacity across concurrent review requests, not just tags
				// in this project. Keep it through the durable completion write.
				select {
				case c.reviewSlots <- struct{}{}:
				case <-lookup.Done():
					return
				}
				if lookup.Err() != nil {
					<-c.reviewSlots
					return
				}
				results[i] = c.completeWithPersistence(lookup, reservations[i], persist, storageFailed)
				<-c.reviewSlots
			}
		}()
	}
dispatch:
	for i := range reservations {
		select {
		case jobs <- i:
		case <-lookup.Done():
			break dispatch
		}
	}
	close(jobs)
	workers.Wait()
	if err := context.Cause(lookup); err != nil {
		return err
	}
	for _, err := range results {
		if err != nil {
			return err
		}
	}
	return nil
}

func (c *Checker) reviewSnapshot(ctx context.Context, containers []groups.Container, checks []registryReservation) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	var q registryReader
	if c.publicationStore != nil && len(checks) > 0 {
		tx, err := c.publicationStore.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		if err != nil {
			return err
		}
		defer tx.Rollback()
		q = tx
	}
	results := make(map[string]cachedResult, len(checks))
	for _, check := range checks {
		if check.store != c.publicationStore {
			return errCheckSuperseded
		}
		result, err := c.readResultLocked(ctx, q, check.ref)
		if err != nil {
			return err
		}
		if result.digest == "" || result.checkedAt.IsZero() || result.publicationID != check.publicationID || result.generation != check.generation || !bytes.Equal(result.token, check.token) {
			return errCheckSuperseded
		}
		results[check.ref.key()] = result
	}
	now := time.Now()
	for _, result := range results {
		if now.Sub(result.checkedAt) >= c.interval {
			return errCheckSuperseded
		}
	}
	for i := range containers {
		ref, supported, err := configuredTag(containers[i])
		c.annotate(ctx, q, now, &containers[i], ref, supported, err, results[ref.key()], nil)
	}
	return nil
}

func (c *Checker) Run(ctx context.Context, source ContainerSource, onPoll func(context.Context, []groups.Container)) {
	poll := func() {
		containers, err := source.Containers()
		if err != nil {
			log.Printf("update monitor could not read Docker containers: %v", err)
			return
		}
		c.Apply(containers)
		if onPoll != nil {
			go onPoll(ctx, containers)
		}
	}
	poll()
	ticker := time.NewTicker(c.retryInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			poll()
		}
	}
}

func (c *Checker) checkNow(ctx context.Context, image string) error {
	ref, err := parseReference(image)
	if err != nil {
		return err
	}
	checks, err := c.reserve(ctx, []imageReference{ref}, nil, nil, time.Time{})
	if err != nil {
		return err
	}
	return c.complete(ctx, checks[0])
}

type registryReservation struct {
	ref           imageReference
	store         *PublicationStore
	token         []byte
	publicationID int64
	generation    uint64
}

func (c *Checker) reserve(ctx context.Context, refs []imageReference, expected *int64, expectedStore *PublicationStore, scheduledAt time.Time) ([]registryReservation, error) {
	if len(refs) == 0 {
		return nil, nil
	}
	if c.registry == nil {
		return nil, errors.New("registry checker is unavailable")
	}
	if len(refs) > maxRegistryChecks {
		return nil, errors.New("too many tags for a single registry review")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	store := c.publicationStore
	if expected != nil && store != expectedStore {
		return nil, errCheckSuperseded
	}
	checks := make([]registryReservation, 0, len(refs))
	if store != nil {
		tx, err := store.beginRegistryWrite(ctx)
		if err != nil {
			return nil, err
		}
		defer tx.Rollback()
		for _, ref := range refs {
			token, receipt, err := reserveRegistryCheck(ctx, tx, ref, expected, scheduledAt)
			if err != nil {
				return nil, err
			}
			checks = append(checks, registryReservation{ref: ref, store: store, token: token, publicationID: receipt})
		}
		if err := trimRegistryChecks(ctx, tx); err != nil {
			return nil, err
		}
		if err := tx.Commit(); err != nil {
			return nil, err
		}
	} else {
		for _, ref := range refs {
			result := c.results[ref.key()]
			if expected != nil && (result.active || result.checkedAt.After(scheduledAt)) {
				return nil, errCheckSuperseded
			}
			c.nextCheck++
			c.results[ref.key()] = cachedResult{generation: c.nextCheck, active: true}
			checks = append(checks, registryReservation{ref: ref, generation: c.nextCheck})
		}
	}
	return checks, nil
}

func (c *Checker) complete(ctx context.Context, check registryReservation) error {
	return c.completeWithPersistence(ctx, check, context.WithoutCancel(ctx), nil)
}

func (c *Checker) completeWithPersistence(ctx context.Context, check registryReservation, persist context.Context, storageFailed func(error)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	digest, err := c.registry.ManifestDigest(ctx, check.ref.key())
	if err == nil {
		err = ctx.Err()
	}
	if err == nil && digest == "" {
		err = errors.New("registry returned an empty digest")
	}
	if err != nil {
		digest = ""
	}
	completedAt := time.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.publicationStore != check.store {
		return errCheckSuperseded
	}
	if check.store != nil {
		if err := persist.Err(); err != nil {
			return err
		}
		persistCtx, cancel := context.WithTimeout(persist, 5*time.Second)
		defer cancel()
		db := check.store.db
		if storageFailed != nil {
			db = check.store.reviewDB
		}
		committed, writeErr := finishRegistryCheck(persistCtx, db, check.ref, check.token, check.publicationID, digest, completedAt)
		if writeErr != nil {
			if storageFailed != nil {
				storageFailed(writeErr)
			}
			return writeErr
		}
		if !committed {
			return errCheckSuperseded
		}
	} else if c.results[check.ref.key()].generation == check.generation {
		c.results[check.ref.key()] = cachedResult{generation: check.generation, digest: digest, checkedAt: completedAt}
	} else {
		return errCheckSuperseded
	}
	return err
}

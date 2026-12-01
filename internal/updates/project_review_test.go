package updates

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"services/internal/groups"
)

func TestProjectReviewCancellationDoesNotStartWaitingLookups(t *testing.T) {
	store, err := OpenPublicationStore(filepath.Join(t.TempDir(), "publications.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	const size = maxProjectReviewLookups * 3
	started := make(chan string, size)
	checker := NewChecker(registryFunc(func(ctx context.Context, key string) (string, error) {
		started <- key
		<-ctx.Done()
		return "", ctx.Err()
	}), 0)
	checker.SetPublicationStore(store)
	var items []groups.Container
	for i := range size {
		items = append(items, groups.Container{Project: "demo", State: "running", Image: fmt.Sprintf("ghcr.io/acme/demo:tag%d", i)})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- checker.CheckProjectReview(ctx, items) }()
	for range maxProjectReviewLookups {
		select {
		case <-started:
		case <-ctx.Done():
			<-done
			t.Fatal("review never filled its lookup slots")
		}
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("review result: %v", err)
	}
	if len(started) != 0 {
		t.Fatalf("started %d extra registry lookups", len(started))
	}
	var completed int
	if err := store.db.QueryRow(`SELECT count(*) FROM registry_checks WHERE completed_at > 0`).Scan(&completed); err != nil || completed != maxProjectReviewLookups {
		t.Fatalf("got %d completed reservations, want only %d started: %v", completed, maxProjectReviewLookups, err)
	}
}

func TestProjectReviewRejectsParallelResultSupersededInSQLite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "publications.db")
	digest := publicationFixture().Digest
	items := publicationContainers()[:1]
	peer := items[0]
	peer.Image = "ghcr.io/acme/app:peer"
	items = append(items, peer)
	started, release := make(chan struct{}), make(chan struct{})
	older := NewChecker(registryFunc(func(ctx context.Context, key string) (string, error) {
		if key == PublicTagKey(items[0].Image) {
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
				return "", ctx.Err()
			}
		}
		return digest, nil
	}), 0)
	newer := NewChecker(registryFunc(func(context.Context, string) (string, error) { return digest, nil }), 0)
	for _, checker := range []*Checker{older, newer} {
		store, err := OpenPublicationStore(path)
		if err != nil {
			t.Fatal(err)
		}
		defer store.Close()
		checker.SetPublicationStore(store)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		defer close(done)
		done <- older.CheckProjectReview(ctx, items)
	}()
	defer func() { cancel(); <-done }()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("review never started")
	}
	err := newer.CheckNow(ctx, publicationContainers())
	close(release)
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, errCheckSuperseded) {
		t.Fatalf("superseded review result: %v", err)
	}
	for _, item := range items {
		if item.ProposedDigest != "" || item.UpdateAvailable {
			t.Fatalf("partial targets escaped: %+v", item)
		}
	}
}

func TestProjectReviewCancellationDoesNotStackSQLiteWriteTimeouts(t *testing.T) {
	path := filepath.Join(t.TempDir(), "publications.db")
	store, err := OpenPublicationStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	blocker, err := OpenPublicationStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Close()
	started := make(chan struct{}, maxProjectReviewLookups)
	checker := NewChecker(registryFunc(func(ctx context.Context, _ string) (string, error) {
		started <- struct{}{}
		<-ctx.Done()
		return "", ctx.Err()
	}), 0)
	checker.SetPublicationStore(store)
	var items [2][]groups.Container
	for i := range maxProjectReviewLookups {
		batch := i % len(items)
		items[batch] = append(items[batch], groups.Container{Project: "demo", State: "running", Image: fmt.Sprintf("ghcr.io/acme/demo:tag%d", i)})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	done := make(chan error, len(items))
	var remaining = len(items)
	defer func() {
		cancel()
		for range remaining {
			<-done
		}
	}()
	for _, batch := range items {
		go func() { done <- checker.CheckProjectReview(ctx, batch) }()
	}
	for range maxProjectReviewLookups {
		select {
		case <-started:
		case <-ctx.Done():
			t.Fatal("review never filled its lookup slots")
		}
	}
	// Cancel the review without releasing the other connection's write lock.
	tx, err := blocker.beginRegistryWrite(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	cancel()
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	for remaining > 0 {
		select {
		case err := <-done:
			remaining--
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("review result: %v", err)
			}
		case <-deadline.C:
			t.Fatal("storage contention stacked completion timeouts across canceled reviews")
		}
	}
}

func TestProjectReviewStopsLookupsWhenCompletionStorageFails(t *testing.T) {
	path := filepath.Join(t.TempDir(), "publications.db")
	store, err := OpenPublicationStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	blocker, err := OpenPublicationStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Close()
	const size = 2 * maxProjectReviewLookups
	started := make(chan struct{}, size)
	release := make(chan struct{})
	checker := NewChecker(registryFunc(func(ctx context.Context, _ string) (string, error) {
		started <- struct{}{}
		select {
		case <-release:
			return publicationFixture().Digest, nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}), 0)
	checker.SetPublicationStore(store)
	var items []groups.Container
	for i := range size {
		items = append(items, groups.Container{Project: "demo", State: "running", Image: fmt.Sprintf("ghcr.io/acme/demo:tag%d", i)})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	done := make(chan error, 1)
	go func() {
		defer close(done)
		done <- checker.CheckProjectReview(ctx, items)
	}()
	defer func() { cancel(); <-done }()
	for range maxProjectReviewLookups {
		select {
		case <-started:
		case <-ctx.Done():
			t.Fatal("review never filled its lookup slots")
		}
	}
	tx, err := blocker.beginRegistryWrite(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	close(release)
	select {
	case err := <-done:
		if err == nil || errors.Is(err, context.DeadlineExceeded) || len(started) != 0 {
			t.Fatalf("storage failure returned %v after %d extra lookups", err, len(started))
		}
	case <-time.After(3 * time.Second):
		t.Fatal("review did not promptly return the completion storage failure")
	}
}

package updates

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"services/internal/groups"
)

func TestReservationHidesOfferEvenWhenFinishFails(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "publications.db")
	store, err := OpenPublicationStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	observerStore, err := OpenPublicationStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer observerStore.Close()
	observer := NewChecker(nil, time.Hour)
	observer.SetPublicationStore(observerStore)
	started, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	checker := NewChecker(registryFunc(func(context.Context, string) (string, error) {
		if calls.Add(1) == 2 {
			close(started)
			<-release
		}
		return publicationFixture().Digest, nil
	}), time.Hour)
	checker.SetPublicationStore(store)
	items := publicationContainers()
	if err := checker.CheckNow(ctx, items); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`CREATE TRIGGER reject_finish BEFORE UPDATE OF completed_at ON registry_checks WHEN NEW.completed_at > 0 BEGIN SELECT RAISE(ABORT,'finish rejected'); END`); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- checker.CheckNow(ctx, publicationContainers()) }()
	<-started
	observer.ApplyCached(items)
	inFlight := items[0].UpdateAvailable || items[0].ProposedDigest != ""
	close(release)
	if err := <-done; err == nil {
		t.Fatal("finish unexpectedly succeeded")
	}
	observer.ApplyCached(items)
	if inFlight || items[0].UpdateAvailable || items[0].ProposedDigest != "" {
		t.Fatalf("old offer exposed: in-flight=%v after=%+v", inFlight, items[0])
	}
}

func TestMultiTagReviewRejectsSupersededEarlierTag(t *testing.T) {
	for _, durable := range []bool{false, true} {
		t.Run(fmt.Sprint(durable), func(t *testing.T) {
			ctx := context.Background()
			items := publicationContainers()[:1]
			other := items[0]
			other.Image = "ghcr.io/acme/app:other"
			items = append(items, other)
			otherStarted, otherRelease := make(chan struct{}), make(chan struct{})
			newerStarted, newerRelease := make(chan struct{}), make(chan struct{})
			var count atomic.Int32
			checker := NewChecker(registryFunc(func(_ context.Context, key string) (string, error) {
				if strings.HasSuffix(key, ":other") {
					close(otherStarted)
					<-otherRelease
				} else if count.Add(1) == 2 {
					close(newerStarted)
					<-newerRelease
				}
				return publicationFixture().Digest, nil
			}), time.Hour)
			if durable {
				checker.SetPublicationStore(openPublicationTestStore(t))
			}
			review, newer := make(chan error, 1), make(chan error, 1)
			go func() { review <- checker.CheckNow(ctx, items) }()
			<-otherStarted
			go func() { newer <- checker.CheckNow(ctx, publicationContainers()) }()
			<-newerStarted
			close(otherRelease)
			reviewErr := <-review
			close(newerRelease)
			if err := <-newer; err != nil {
				t.Fatal(err)
			}
			if reviewErr == nil {
				t.Fatal("multi-tag review succeeded after one tag was superseded")
			}
		})
	}
}

func TestMultiTagReviewHidesAllPreviousOffersBeforeFirstLookup(t *testing.T) {
	ctx := context.Background()
	old := publicationFixture().Digest
	current := "sha256:" + strings.Repeat("0", 64)
	release, started := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	checker := NewChecker(registryFunc(func(context.Context, string) (string, error) {
		number := calls.Add(1)
		if number == 3 {
			close(started)
			<-release
		}
		if number <= 2 {
			return old, nil
		}
		return current, nil
	}), time.Hour)
	checker.SetPublicationStore(openPublicationTestStore(t))
	items := publicationContainers()[:1]
	other := items[0]
	other.Image = "ghcr.io/acme/app:other"
	items = append(items, other)
	if err := checker.CheckNow(ctx, items); err != nil {
		t.Fatal(err)
	}
	if !items[0].UpdateAvailable || !items[1].UpdateAvailable {
		t.Fatal("review did not attach verified results")
	}
	review := append([]groups.Container(nil), items...)
	done := make(chan error, 1)
	go func() { done <- checker.CheckNow(ctx, review) }()
	<-started
	checker.ApplyCached(items)
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	for i, observed := range items {
		if observed.UpdateAvailable || observed.ProposedDigest != "" {
			t.Fatalf("tag %s kept its old offer: %+v", observed.Image, observed)
		}
		if review[i].UpdateStatus != "current" || review[i].UpdateAvailable {
			t.Fatalf("review did not attach current evidence: %+v", review[i])
		}
	}
}

func TestLegacyVersionClaimsCannotEstablishDowngrade(t *testing.T) {
	ctx := context.Background()
	old := publicationFixture()
	old.Version = "1.0.0"
	old.SourceRepositoryID = "1234"
	newer := old
	newer.Version = "2.0.0"
	newer.Digest = "sha256:" + strings.Repeat("b", 64)
	newer.RunID = "124"
	newer.RunURL = "https://github.com/acme/app/actions/runs/124"
	newer.PublishedAt = "2026-11-09T13:00:00Z"
	store := openPublicationTestStore(t)
	checker := NewChecker(&fakeRegistry{digest: old.Digest}, time.Hour)
	checker.SetPublicationStore(store)
	for _, p := range []groups.ImagePublication{old, newer} {
		if result, err := checker.AcceptPublication(ctx, p); result != "accepted" || err != nil {
			t.Fatalf("accept: %q %v", result, err)
		}
	}
	b, err := store.PublicationRepositoryBinding(ctx, old.Repository)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.ReconcilePublicationRepository(ctx, b, 1234, 5678, old.SourceRepository); err != nil {
		t.Fatal(err)
	}
	items := publicationContainers()[:1]
	items[0].RepoDigests = []string{old.Repository + "@" + newer.Digest}
	if err := checker.CheckNow(ctx, items); err != nil {
		t.Fatal(err)
	}
	checker.Apply(items)
	if items[0].UpdateRelation != "different" || !items[0].UpdateAvailable {
		t.Fatalf("legacy claims influenced rollback: %+v", items[0])
	}
}

func TestReceiptSchedulingAndRollbackUseOnlyTagsTheEventAdvanced(t *testing.T) {
	ctx := context.Background()
	old := publicationFixture()
	old.Version = "1.0.0"
	old.Tags = []string{"stable"}
	newest := old
	newest.Version = "2.0.0"
	newest.Digest = "sha256:" + strings.Repeat("b", 64)
	newest.RunID = "125"
	newest.RunURL = "https://github.com/acme/app/actions/runs/125"
	newest.PublishedAt = "2026-11-09T14:00:00Z"
	partial := old
	partial.Version = "3.0.0" // Would make the old stable digest ambiguous.
	partial.Tags = []string{"stable", "new-tag"}
	partial.RunID = "124"
	partial.RunURL = "https://github.com/acme/app/actions/runs/124"
	partial.PublishedAt = "2026-11-09T13:00:00Z"
	calls := make(chan string, 8)
	checker := NewChecker(registryFunc(func(_ context.Context, key string) (string, error) {
		calls <- key
		return old.Digest, nil
	}), time.Hour)
	checker.SetPublicationStore(openPublicationTestStore(t))
	b, err := checker.PublicationRepositoryBinding(ctx, old.Repository)
	if err != nil {
		t.Fatal(err)
	}
	if err := checker.ReconcilePublicationRepository(ctx, b, 12, 34, old.SourceRepository); err != nil {
		t.Fatal(err)
	}
	b, err = checker.PublicationRepositoryBinding(ctx, old.Repository)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []groups.ImagePublication{old, newest, partial} {
		if got, err := checker.AcceptVerifiedPublication(ctx, p, b); err != nil || got != "accepted" {
			t.Fatalf("receipt %s: %q %v", p.RunID, got, err)
		}
	}
	stable := publicationContainers()[0]
	stable.RepoDigests = []string{old.Repository + "@" + newest.Digest}
	advanced := stable
	advanced.Image = old.Repository + ":new-tag"
	unrelated := stable
	unrelated.Image = old.Repository + "-extra:new-tag"
	if err := checker.SchedulePublication(ctx, partial, []groups.Container{stable, advanced, unrelated}); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-calls:
		if got != advanced.Image {
			t.Fatalf("scheduled %q, want %q", got, advanced.Image)
		}
	case <-time.After(time.Second):
		t.Fatal("accepted tag was not scheduled")
	}
	// Drain workers so absence of an unexpected lookup is deterministic.
	deadline := time.Now().Add(time.Second)
	for {
		checker.mu.Lock()
		workers := checker.workers
		checker.mu.Unlock()
		if workers == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("scheduler did not drain")
		}
		time.Sleep(time.Millisecond)
	}
	select {
	case got := <-calls:
		t.Fatalf("unexpected receipt check %q", got)
	default:
	}
	items := []groups.Container{stable}
	if err := checker.CheckNow(ctx, items); err != nil {
		t.Fatal(err)
	}
	if got := items[0]; got.UpdateStatus != "rollback" || got.UpdateAvailable || got.ProposedDigest != old.Digest {
		t.Fatalf("rejected tag metadata influenced review: %+v", got)
	}
}

func TestBackgroundRegistryFanoutIsBounded(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	started := make(chan struct{}, 32)
	checker := NewChecker(registryFunc(func(context.Context, string) (string, error) {
		started <- struct{}{}
		<-release
		return publicationFixture().Digest, nil
	}), time.Hour)
	var items []groups.Container
	for i := range 32 {
		c := publicationContainers()[0]
		c.Image = fmt.Sprintf("ghcr.io/acme/app:tag-%d", i)
		items = append(items, c)
	}
	checker.Apply(items)
	for range 4 {
		select {
		case <-started:
		case <-time.After(time.Second):
			t.Fatal("no background progress")
		}
	}
	select {
	case <-started:
		t.Fatal("more than four concurrent background lookups")
	case <-time.After(25 * time.Millisecond):
	}
}

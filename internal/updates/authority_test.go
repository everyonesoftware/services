package updates

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"services/internal/groups"
)

func TestGamesReceiptIsOnlyHintAndRegistryMatchesRunningDigest(t *testing.T) {
	ctx := context.Background()
	older := publicationFixture()
	older.Repository = "ghcr.io/everyonesoftware/games"
	older.SourceRepository = "everyonesoftware/games"
	older.RunURL = "https://github.com/everyonesoftware/games/actions/runs/" + older.RunID
	older.Tags = []string{"latest"}
	running := "sha256:" + strings.Repeat("b", 64)
	registry := &signalingRegistry{digest: running, calls: make(chan string, 2)}
	checker := NewChecker(registry, time.Hour)
	checker.SetPublicationStore(openPublicationTestStore(t))
	if _, err := checker.AcceptPublication(ctx, older); err != nil {
		t.Fatal(err)
	}
	items := []groups.Container{{Project: "games", State: "running", Image: older.Repository + ":latest", RepoDigests: []string{older.Repository + "@" + running}}}
	checker.Apply(items)
	if got := items[0]; got.UpdateAvailable || got.ProposedDigest != "" || got.UpdateStatus != "checking" || got.UpdateCheckedAt != "" {
		t.Fatalf("receipt manufactured registry state: %+v", got)
	}
	select {
	case key := <-registry.calls:
		if key != items[0].Image {
			t.Fatalf("unexpected refresh %q", key)
		}
	case <-time.After(time.Second):
		t.Fatal("receipt did not schedule registry check")
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		checker.Apply(items)
		got := items[0]
		if got.UpdateAvailable || got.ProposedDigest != "" {
			t.Fatalf("older digest offered: %+v", got)
		}
		if got.UpdateStatus == "current" && got.UpdateCheckedAt != "" {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("expected fresh registry-confirmed current: %+v", items[0])
}

func TestAcceptedReceiptRefreshesOnlyItsExactTagDespiteFreshCache(t *testing.T) {
	ctx := context.Background()
	p := publicationFixture()
	p.Tags = []string{"stable"}
	current := "sha256:" + strings.Repeat("0", 64)
	calls := make(chan string, 8)
	checker := NewChecker(&signalingRegistry{digest: current, calls: calls}, time.Hour)
	checker.SetPublicationStore(openPublicationTestStore(t))
	items := publicationContainers()
	otherTag, otherRepo := items[0], items[0]
	otherTag.Image = p.Repository + ":next"
	otherRepo.Image = p.Repository + "-extra:stable"
	otherRepo.RepoDigests = []string{p.Repository + "-extra@" + current}
	items = append(items, otherTag, otherRepo)
	if err := checker.CheckNow(ctx, items); err != nil {
		t.Fatal(err)
	}
	for range items {
		<-calls
	}
	if result, err := checker.AcceptPublication(ctx, p); err != nil || result != "accepted" {
		t.Fatalf("accept = %q, %v", result, err)
	}
	checker.Apply(items)
	if items[0].UpdateStatus != "checking" || items[1].UpdateStatus != "current" || items[2].UpdateStatus != "current" {
		t.Fatalf("receipt did not invalidate just its tag: %+v", items)
	}
	select {
	case got := <-calls:
		if got != items[0].Image {
			t.Fatalf("unexpected refresh %q", got)
		}
	case <-time.After(time.Second):
		t.Fatal("accepted receipt did not refresh a previously fresh tag")
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		checker.Apply(items)
		if items[0].UpdateStatus == "current" {
			if result, err := checker.AcceptPublication(ctx, p); err != nil || result != "duplicate" {
				t.Fatalf("replay = %q, %v", result, err)
			}
			checker.Apply(items)
			if items[0].UpdateStatus != "current" || items[0].UpdateAvailable {
				t.Fatalf("duplicate receipt invalidated fresh observation: %+v", items[0])
			}
			select {
			case got := <-calls:
				t.Fatalf("unexpected extra refresh %q", got)
			default:
			}
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("accepted receipt's verified result did not become visible")
}

func TestCancelledRegistryLookupWithdrawsFreshOfferAcrossWorkers(t *testing.T) {
	var calls atomic.Int32
	cancelLookup := make(chan struct{})
	checker := NewChecker(registryFunc(func(ctx context.Context, _ string) (string, error) {
		if calls.Add(1) == 1 {
			return publicationFixture().Digest, nil
		}
		close(cancelLookup)
		<-ctx.Done()
		return "", ctx.Err()
	}), time.Hour)
	store := openPublicationTestStore(t)
	checker.SetPublicationStore(store)
	items := publicationContainers()
	if err := checker.CheckNow(context.Background(), items); err != nil {
		t.Fatal(err)
	}
	checker.Apply(items)
	if !items[0].UpdateAvailable {
		t.Fatal("missing verified offer fixture")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- checker.CheckNow(ctx, items) }()
	<-cancelLookup
	cancel()
	if err := <-done; err != context.Canceled {
		t.Fatalf("cancelled lookup reported %v", err)
	}
	peer := NewChecker(nil, 0)
	peer.SetPublicationStore(store)
	peer.Apply(items)
	if got := items[0]; got.UpdateStatus != "error" || got.UpdateAvailable || got.ProposedDigest != "" || got.UpdatePublication != nil {
		t.Fatalf("failed recheck left previously verified offer actionable: %+v", got)
	}
}

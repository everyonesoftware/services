package updates

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"services/internal/groups"
)

func publicationContainers() []groups.Container {
	return []groups.Container{{Project: "media", Image: "ghcr.io/acme/app:stable", State: "running", RepoDigests: []string{"ghcr.io/acme/app@sha256:" + strings.Repeat("0", 64)}}}
}
func TestCheckerPublicationPersistsHydratesAndCopies(t *testing.T) {
	path := filepath.Join(t.TempDir(), "publications.db")
	s, err := OpenPublicationStore(path)
	if err != nil {
		t.Fatal(err)
	}
	p := publicationFixture()
	registry := &signalingRegistry{digest: p.Digest, calls: make(chan string, 10)}
	c := NewChecker(registry, 0)
	c.SetPublicationStore(s)
	if got, err := c.AcceptPublication(context.Background(), p); err != nil || got != "accepted" {
		t.Fatalf("accept=%s %v", got, err)
	}
	p.Tags[0] = "mutated"
	items := publicationContainers()
	if err := c.CheckNow(context.Background(), items); err != nil {
		t.Fatal(err)
	}
	<-registry.calls
	c.Apply(items)
	if !items[0].UpdateAvailable || items[0].UpdatePublication == nil || items[0].ProposedDigest != p.Digest || items[0].UpdateCheckedAt == "" {
		t.Fatalf("registry-confirmed publication not applied: %+v", items[0])
	}
	items[0].UpdatePublication.Tags[0] = "output-mutated"
	items[0].UpdatePublication.Digest = "mutated"
	c.Apply(items)
	if items[0].UpdatePublication.Digest != p.Digest || items[0].UpdatePublication.Tags[0] == "output-mutated" {
		t.Fatal("publication aliases caller memory")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = OpenPublicationStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	c = NewChecker(registry, 0)
	c.SetPublicationStore(s)
	items = publicationContainers()
	c.Apply(items)
	if !items[0].UpdateAvailable || items[0].UpdatePublication == nil {
		t.Fatalf("restart hydration failed: %+v", items[0])
	}
	select {
	case image := <-registry.calls:
		t.Fatalf("fresh observation caused registry call: %s", image)
	case <-time.After(20 * time.Millisecond):
	}
}
func TestCheckerPublicationEligibilityAndTagMatching(t *testing.T) {
	s := openPublicationTestStore(t)
	p := publicationFixture()
	c := NewChecker(&fakeRegistry{digest: p.Digest}, 0)
	c.SetPublicationStore(s)
	if _, err := c.AcceptPublication(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	eligible := publicationContainers()[0]
	items := []groups.Container{eligible, eligible, eligible, eligible, eligible, eligible, eligible}
	items[1].Image = "ghcr.io/acme/app:other"
	items[2].State = "exited"
	items[3].Image = "ghcr.io/acme/other:stable"
	items[4].Image = p.Repository + "@" + p.Digest
	items[5].RepoDigests = nil
	items[6].Project = ""
	if err := c.CheckNow(context.Background(), []groups.Container{eligible}); err != nil {
		t.Fatal(err)
	}
	// Retain the saved evidence but stop unrelated background work in this fixture.
	c = NewChecker(nil, 0)
	c.SetPublicationStore(s)
	// Ensure stale caller-provided metadata is cleared on every path.
	for i := range items {
		v := p
		items[i].UpdatePublication = &v
	}
	c.Apply(items)
	if !items[0].UpdateAvailable || items[0].UpdatePublication == nil {
		t.Fatal("eligible tag missing")
	}
	for i := 1; i < len(items); i++ {
		if items[i].UpdateAvailable || items[i].UpdatePublication != nil {
			t.Fatalf("ineligible %d: %+v", i, items[i])
		}
	}
	items = publicationContainers()
	items[0].RepoDigests = []string{p.Repository + "@" + p.Digest}
	c.Apply(items)
	if items[0].UpdateAvailable || items[0].UpdateStatus != "current" {
		t.Fatalf("equal digest not current: %+v", items[0])
	}
}
func TestCheckerPublicationSharedStoreReadAndRegistryReconciliation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "publications.db")
	a, err := OpenPublicationStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := OpenPublicationStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	producer := NewChecker(nil, 0)
	producer.SetPublicationStore(a)
	registry := &fakeRegistry{digest: "sha256:" + strings.Repeat("c", 64)}
	reader := NewChecker(registry, 0)
	reader.SetPublicationStore(b)
	p := publicationFixture()
	if _, err := producer.AcceptPublication(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	items := publicationContainers()
	peer := NewChecker(nil, 0)
	peer.SetPublicationStore(b)
	peer.Apply(items)
	if items[0].UpdateAvailable || items[0].UpdatePublication != nil || items[0].UpdateStatus != "checking" {
		t.Fatalf("shared receipt treated as actionable: %+v", items[0])
	}
	if err := reader.CheckNow(context.Background(), items); err != nil {
		t.Fatal(err)
	}
	reader.Apply(items)
	if items[0].ProposedDigest != registry.digest || items[0].UpdatePublication != nil {
		t.Fatalf("obsolete metadata after reconciliation: %+v", items[0])
	}
	// Do not rehydrate the same event and undo explicit reconciliation.
	reader.Apply(items)
	if items[0].UpdatePublication != nil || items[0].ProposedDigest != registry.digest {
		t.Fatal("reconciliation undone")
	}
	p.RunID = "124"
	p.RunURL = "https://github.com/acme/app/actions/runs/124"
	p.PublishedAt = "2026-11-09T13:00:00Z"
	if _, err := producer.AcceptPublication(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	registry.digest = p.Digest
	if err := reader.CheckNow(context.Background(), items); err != nil {
		t.Fatal(err)
	}
	reader.Apply(items)
	if items[0].UpdatePublication == nil {
		t.Fatal("matching registry result lost publication provenance")
	}
}

type blockedPublicationRegistry struct {
	started chan struct{}
	release chan struct{}
	digest  string
}

func (r *blockedPublicationRegistry) ManifestDigest(context.Context, string) (string, error) {
	close(r.started)
	<-r.release
	return r.digest, nil
}
func TestCheckerInFlightRegistryCannotOverwritePublication(t *testing.T) {
	path := filepath.Join(t.TempDir(), "publications.db")
	a, err := OpenPublicationStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := OpenPublicationStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	registry := &blockedPublicationRegistry{started: make(chan struct{}), release: make(chan struct{}), digest: "sha256:obsolete"}
	c := NewChecker(registry, 0)
	c.SetPublicationStore(a)
	items := publicationContainers()
	done := make(chan error, 1)
	go func() { done <- c.CheckNow(context.Background(), items) }()
	<-registry.started
	producer := NewChecker(nil, 0)
	producer.SetPublicationStore(b)
	p := publicationFixture()
	if _, err := producer.AcceptPublication(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	close(registry.release)
	if err := <-done; !errors.Is(err, errCheckSuperseded) {
		t.Fatalf("superseded check must fail closed, got %v", err)
	}
	observer := NewChecker(nil, 0)
	observer.SetPublicationStore(a)
	observer.Apply(items)
	if items[0].UpdateAvailable || items[0].ProposedDigest != "" || items[0].UpdatePublication != nil || items[0].UpdateStatus != "checking" {
		t.Fatalf("old in-flight observation bypassed needed refresh: %+v", items[0])
	}
}
func TestCheckerAcceptRequiresDurableStore(t *testing.T) {
	c := NewChecker(nil, 0)
	if _, err := c.AcceptPublication(context.Background(), publicationFixture()); err == nil {
		t.Fatal("accepted notification without durability")
	}
}

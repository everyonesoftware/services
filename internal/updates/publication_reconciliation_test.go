package updates

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func TestRegistryReservationRejectsFutureSchemaOnOpenStore(t *testing.T) {
	s := openPublicationTestStore(t)
	ref, err := parseReference("ghcr.io/acme/app:stable")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec("PRAGMA user_version=99"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.startRegistryCheck(context.Background(), ref, nil); err == nil {
		t.Fatal("future schema accepted a registry reservation")
	}
	var n int
	if err := s.db.QueryRow("SELECT count(*) FROM registry_checks").Scan(&n); err != nil || n != 0 {
		t.Fatalf("future schema left %d registry checks: %v", n, err)
	}
}

func TestPublicationMatchingObservationRetainsProvenanceAcrossRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "publications.db")
	s, err := OpenPublicationStore(path)
	if err != nil {
		t.Fatal(err)
	}
	p := publicationFixture()
	c := NewChecker(&fakeRegistry{digest: p.Digest}, 0)
	c.SetPublicationStore(s)
	if _, err := c.AcceptPublication(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	if err := c.CheckNow(context.Background(), publicationContainers()); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = OpenPublicationStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	c = NewChecker(nil, 0)
	c.SetPublicationStore(s)
	items := publicationContainers()
	c.Apply(items)
	if items[0].UpdatePublication == nil || items[0].UpdateCheckedAt == "" || items[0].ProposedDigest != p.Digest {
		t.Fatalf("matching observation lost metadata: %+v", items[0])
	}
}

func TestPublicationObservationWriteFailureDoesNotReportCheckSuccess(t *testing.T) {
	s := openPublicationTestStore(t)
	c := NewChecker(&fakeRegistry{digest: "sha256:corrected"}, 0)
	c.SetPublicationStore(s)
	if _, err := c.AcceptPublication(context.Background(), publicationFixture()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`CREATE TRIGGER reject_observation BEFORE UPDATE OF completed_at ON registry_checks BEGIN SELECT RAISE(ABORT,'blocked'); END`); err != nil {
		t.Fatal(err)
	}
	if err := c.CheckNow(context.Background(), publicationContainers()); err == nil {
		t.Fatal("check reported success without durable observation")
	}
	items := publicationContainers()
	observer := NewChecker(nil, 0)
	observer.SetPublicationStore(s)
	observer.Apply(items)
	if items[0].UpdateAvailable || items[0].UpdatePublication != nil || items[0].UpdateCheckedAt != "" {
		t.Fatalf("failed durable observation applied in memory: %+v", items[0])
	}
}

func TestPublicationReceiptIsNotRegistryCheckTimestamp(t *testing.T) {
	s := openPublicationTestStore(t)
	c := NewChecker(nil, 0)
	c.SetPublicationStore(s)
	if _, err := c.AcceptPublication(context.Background(), publicationFixture()); err != nil {
		t.Fatal(err)
	}
	items := publicationContainers()
	c.Apply(items)
	if items[0].UpdateCheckedAt != "" {
		t.Fatalf("notification receipt masquerades as registry check: %q", items[0].UpdateCheckedAt)
	}
}

func TestPublicationReconciliationSurvivesRestartAndSharedReaders(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "publications.db")
	s, err := OpenPublicationStore(path)
	if err != nil {
		t.Fatal(err)
	}
	registry := &signalingRegistry{digest: "sha256:" + strings.Repeat("c", 64), calls: make(chan string, 10)}
	writer := NewChecker(registry, 0)
	writer.SetPublicationStore(s)
	p := publicationFixture()
	if _, err := writer.AcceptPublication(ctx, p); err != nil {
		t.Fatal(err)
	}
	sharedStore, err := OpenPublicationStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer sharedStore.Close()
	shared := NewChecker(nil, 0)
	shared.SetPublicationStore(sharedStore)
	items := publicationContainers()
	shared.Apply(items) // Read the receipt before reconciliation.
	if err := writer.CheckNow(ctx, items); err != nil {
		t.Fatal(err)
	}
	<-registry.calls
	shared.Apply(items)
	if items[0].ProposedDigest != registry.digest || items[0].UpdatePublication != nil {
		t.Errorf("shared reader reverted registry correction: %+v", items[0])
	}
	if err := sharedStore.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = OpenPublicationStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	reader := NewChecker(nil, 0)
	reader.SetPublicationStore(s)
	items = publicationContainers()
	reader.Apply(items)
	if items[0].ProposedDigest != registry.digest || items[0].UpdatePublication != nil {
		t.Fatalf("restart reverted registry correction: %+v", items[0])
	}
	if items[0].UpdateCheckedAt == "" {
		t.Fatal("persisted registry check timestamp missing")
	}
	p.RunID = "124"
	p.RunURL = "https://github.com/acme/app/actions/runs/124"
	p.PublishedAt = "2026-11-09T13:00:00Z"
	if _, err := reader.AcceptPublication(ctx, p); err != nil {
		t.Fatal(err)
	}
	reader.Apply(items)
	if items[0].UpdateAvailable || items[0].ProposedDigest != "" || items[0].UpdatePublication != nil || items[0].UpdateCheckedAt != "" || items[0].UpdateStatus != "checking" {
		t.Fatalf("new receipt should request another check, not replace the observation with an offer: %+v", items[0])
	}
}

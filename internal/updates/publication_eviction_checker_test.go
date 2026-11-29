package updates

import (
	"context"
	"strings"
	"testing"
)

func TestEvictionCannotReviveAnObservationOlderThanReceipt(t *testing.T) {
	ctx := context.Background()
	store := openPublicationTestStore(t)
	p := publicationFixture()
	writer := NewChecker(&fakeRegistry{digest: p.Digest}, 0)
	writer.SetPublicationStore(store)
	items := publicationContainers()
	if err := writer.CheckNow(ctx, items); err != nil {
		t.Fatal(err)
	}
	if result, err := writer.AcceptPublication(ctx, p); err != nil || result != "accepted" {
		t.Fatalf("receipt = %q %v", result, err)
	}
	if _, err := store.db.Exec("DELETE FROM publication_tags WHERE repository=? AND tag=?", p.Repository, "stable"); err != nil {
		t.Fatal(err)
	}
	reader := NewChecker(nil, 0)
	reader.SetPublicationStore(store)
	reader.Apply(items)
	if got := items[0]; got.UpdateAvailable || got.ProposedDigest != "" || got.UpdateStatus != "checking" {
		t.Fatalf("evicted receipt revived old registry evidence: %+v", got)
	}
}

func TestCheckerEvictedPublicationFallsBackToRegistry(t *testing.T) {
	store := openPublicationTestStore(t)
	publication := publicationFixture()
	registry := &fakeRegistry{digest: publication.Digest}
	checker := NewChecker(registry, 0)
	checker.SetPublicationStore(store)
	if _, err := checker.AcceptPublication(context.Background(), publication); err != nil {
		t.Fatal(err)
	}
	containers := publicationContainers()
	if err := checker.CheckNow(context.Background(), containers); err != nil {
		t.Fatal(err)
	}
	checker.Apply(containers)
	if containers[0].UpdatePublication == nil {
		t.Fatal("fixture publication was not hydrated")
	}
	// Exercise the same tag deletion used by rolling retention, including its FK cascade.
	if _, err := store.db.Exec("DELETE FROM publication_tags WHERE repository=? AND tag=?", publication.Repository, "stable"); err != nil {
		t.Fatal(err)
	}
	registry.digest = "sha256:" + strings.Repeat("e", 64)
	if err := checker.CheckNow(context.Background(), containers); err != nil {
		t.Fatal(err)
	}
	checker.Apply(containers)
	if containers[0].ProposedDigest != registry.digest || containers[0].UpdatePublication != nil || containers[0].UpdateCheckedAt == "" {
		t.Fatalf("evicted publication prevented registry fallback: %+v", containers[0])
	}
	if registry.calls != 2 {
		t.Fatalf("registry calls=%d want2", registry.calls)
	}
}

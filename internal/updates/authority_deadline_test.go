package updates

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"services/internal/groups"
)

type cancelFirstRegistry struct {
	cancel context.CancelFunc
	calls  int
}

func (r *cancelFirstRegistry) ManifestDigest(ctx context.Context, _ string) (string, error) {
	r.calls++
	r.cancel()
	return "", ctx.Err()
}

func TestCheckNowStopsRemainingReservationsOnCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	registry := &cancelFirstRegistry{cancel: cancel}
	checker := NewChecker(registry, 0)
	store, err := OpenPublicationStore(filepath.Join(t.TempDir(), "publications.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	checker.SetPublicationStore(store)
	containers := []groups.Container{
		{Project: "demo", State: "running", Image: "ghcr.io/acme/demo:first"},
		{Project: "demo", State: "running", Image: "ghcr.io/acme/demo:second"},
		{Project: "demo", State: "running", Image: "ghcr.io/acme/demo:third"},
	}
	if err := checker.CheckNow(ctx, containers); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled registry batch: %v", err)
	}
	if registry.calls != 1 {
		t.Fatalf("cancelled batch attempted %d registry calls, want 1", registry.calls)
	}
	var completed int
	if err := store.db.QueryRow(`SELECT count(*) FROM registry_checks WHERE completed_at > 0`).Scan(&completed); err != nil || completed != 1 {
		t.Fatalf("cancelled batch completed %d reservations, want only the first: %v", completed, err)
	}
}

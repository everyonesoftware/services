package updates

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"services/internal/groups"
)

type pollSourceFunc func() ([]groups.Container, error)

func (f pollSourceFunc) Containers() ([]groups.Container, error) { return f() }

type pollRegistryFunc func(context.Context, string) (string, error)

func (f pollRegistryFunc) ManifestDigest(ctx context.Context, ref string) (string, error) {
	return f(ctx, ref)
}

func TestRegistryPollDefaultIsDaily(t *testing.T) {
	c := NewChecker(nil, 0)
	if c.interval != 24*time.Hour || c.retryInterval != 24*time.Hour {
		t.Fatalf("automatic registry policy = %v (failure %v), want 24h for both", c.interval, c.retryInterval)
	}
}

func TestDailyPollStartupAndFreshEligibleTags(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var mu sync.Mutex
	var refs []string
	registry := pollRegistryFunc(func(_ context.Context, ref string) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		refs = append(refs, ref)
		if ref == "ghcr.io/test/app:latest" {
			return "", errors.New("registry unavailable")
		}
		return "sha256:test", nil
	})
	containers := []groups.Container{
		{Project: "app", State: "running", Image: "ghcr.io/test/app:latest"},
		{Project: "replica", State: "running", Image: "ghcr.io/test/app:latest"},
		{Project: "sidecar", State: "running", Image: "redis"},
		{Project: "stopped", State: "exited", Image: "ghcr.io/test/stopped:latest"},
		{Project: "missing", State: "running", MonitorStatus: "missing", Image: "ghcr.io/test/missing:latest"},
		{Project: "pinned", State: "running", Image: "ghcr.io/test/pinned@sha256:abc"},
		{Project: "custom", State: "running", Image: "registry.example/test/custom:latest"},
	}
	c := NewChecker(registry, 0)
	polled := make(chan []groups.Container, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		c.Run(ctx, pollSourceFunc(func() ([]groups.Container, error) { return slices.Clone(containers), nil }), func(_ context.Context, observed []groups.Container) {
			polled <- observed
		})
	}()
	select {
	case got := <-polled:
		if len(got) != 3 {
			t.Errorf("alias scan got %d eligible rows, want 3", len(got))
		}
	case <-time.After(3 * time.Second):
		t.Fatal("startup poll did not run")
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		observed := slices.Clone(containers)
		c.ApplyCached(observed)
		if observed[0].UpdateStatus == "error" && observed[2].UpdateCheckedAt != "" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("startup observations not recorded")
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	<-done
	mu.Lock()
	defer mu.Unlock()
	slices.Sort(refs)
	if want := []string{"docker.io/library/redis:latest", "ghcr.io/test/app:latest"}; !slices.Equal(refs, want) {
		t.Errorf("startup requested %v, want %v", refs, want)
	}
}

func TestDailyPollDoesNotRetryFailuresUntilNextDayAcrossRestart(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "publications.db")
	var reads int
	source := pollSourceFunc(func() ([]groups.Container, error) {
		reads++
		return nil, errors.New("Docker unavailable")
	})
	open := func() (*Checker, *PublicationStore) {
		t.Helper()
		store, err := OpenPublicationStore(path)
		if err != nil {
			t.Fatal(err)
		}
		checker := NewChecker(nil, 0)
		checker.SetPublicationStore(store)
		return checker, store
	}
	first, store := open()
	now := time.Now().UTC()
	tomorrow := now.Add(24 * time.Hour)
	if next := first.pollAt(ctx, source, nil, now); !next.Equal(tomorrow) || reads != 1 {
		t.Fatalf("first attempt: next = %v, reads = %d", next, reads)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	second, store := open()
	defer store.Close()
	if next := second.pollAt(ctx, source, nil, tomorrow.Add(-time.Nanosecond)); !next.Equal(tomorrow) || reads != 1 {
		t.Fatalf("early restart: next = %v, reads = %d", next, reads)
	}
	if next := second.pollAt(ctx, source, nil, tomorrow); !next.Equal(tomorrow.Add(24*time.Hour)) || reads != 2 {
		t.Fatalf("daily retry: next = %v, reads = %d", next, reads)
	}
}

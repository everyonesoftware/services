package operations

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"services/internal/groups"
)

func TestReviewedUpdateStopsBeforeComposeWhenReviewIsStale(t *testing.T) {
	const ref = "ghcr.io/acme/games:latest"
	digest := func(ch string) string { return "sha256:" + strings.Repeat(ch, 64) }
	for _, tc := range []struct {
		name, status, observed, message string
		wantError                       bool
	}{
		{"already current", "current", digest("a"), "Already current", false},
		{"running and tag changed", "current", digest("b"), "review again", true},
		{"tag changed", "available", digest("c"), "review again", true},
		{"rollback", "rollback", digest("a"), "review again", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "ops.db")
			s, err := Open(path)
			if err != nil {
				t.Fatal(err)
			}
			o, err := s.SubmitReviewedUpdate("games", "update project", "", "request", []UpdateTarget{{Service: "games", Reference: ref, Digest: digest("a")}})
			if err != nil {
				t.Fatal(err)
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			s, err = Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if _, err := s.Claim(); err != nil {
				t.Fatal(err)
			}
			source := &fixtureSource{members: []groups.Container{{ID: "games-1", Project: "games", Service: "games", Image: ref, State: "running"}}}
			up := &fixtureUpdater{}
			w := Executor{Store: s, Source: source, Checker: reviewedFixtureChecker{status: tc.status, digest: tc.observed}, Updater: up, Engine: NewEngine("", nil), Project: "services"}
			err = w.Execute(context.Background(), o.ID)
			if (err != nil) != tc.wantError || up.calls != 0 {
				t.Fatalf("result %v, Compose calls %d", err, up.calls)
			}
			got, err := s.Get(o.ID)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(got.Error+strings.Join(got.Messages, "\n"), tc.message) {
				t.Fatalf("Activity has no explanation: %+v", got)
			}
		})
	}
}

type reviewedFixtureChecker struct{ status, digest string }

func (c reviewedFixtureChecker) CheckNow(_ context.Context, items []groups.Container) error {
	for i := range items {
		items[i].UpdateStatus, items[i].UpdateAvailable = c.status, c.status == "available"
		if c.status == "current" {
			items[i].CurrentDigest = c.digest
		} else {
			items[i].ProposedDigest = c.digest
		}
	}
	return nil
}

func TestReviewedUpdateIdempotencyDoesNotSubstituteTarget(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "ops.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	targets := []UpdateTarget{{Service: "web", Reference: "ghcr.io/acme/app:latest", Digest: "sha256:" + strings.Repeat("a", 64)}}
	a, err := s.SubmitReviewedUpdate("games", "update project", "", "request", targets)
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.SubmitReviewedUpdate("games", "update project", "", "request", targets)
	if err != nil || b.ID != a.ID {
		t.Fatalf("idempotent retry = %v, %v", b, err)
	}
	if a.Action == "update project" {
		t.Fatal("legacy worker would accept the reviewed operation as a mutable-tag update")
	}
	targets[0].Digest = "sha256:" + strings.Repeat("b", 64)
	if _, err := s.SubmitReviewedUpdate("games", "update project", "", "request", targets); !errors.Is(err, ErrConflict) {
		t.Fatalf("substituted digest: %v", err)
	}
}

func TestWorkerRejectsPreUpgradeQueuedUpdateWithoutReviewedTarget(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "ops.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	o, err := s.Submit("games", "update project", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Claim(); err != nil {
		t.Fatal(err)
	}
	up := &fixtureUpdater{}
	check := &fixtureChecker{}
	w := Executor{Store: s, Source: &fixtureSource{}, Checker: check, Updater: up}
	if err := w.Execute(context.Background(), o.ID); err == nil || !strings.Contains(err.Error(), "no verified review") || check.called || up.calls != 0 {
		t.Fatalf("legacy job ran without approval: %v (registry=%t, Compose=%d)", err, check.called, up.calls)
	}
}

type replacedDuringRegistryCheck struct{ calls int }

func (s *replacedDuringRegistryCheck) Containers() ([]groups.Container, error) {
	s.calls++
	id := "old"
	if s.calls > 1 {
		id = "replacement"
	}
	return []groups.Container{{ID: id, Project: "games", Service: "games", Image: "ghcr.io/acme/games:latest", State: "running"}}, nil
}

func TestWorkerNoOpRequiresUnchangedLiveInventory(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "ops.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	digest := "sha256:" + strings.Repeat("a", 64)
	o, err := s.SubmitReviewedUpdate("games", "update project", "", "", []UpdateTarget{{Service: "games", Reference: "ghcr.io/acme/games:latest", Digest: digest}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Claim(); err != nil {
		t.Fatal(err)
	}
	source := &replacedDuringRegistryCheck{}
	up := &fixtureUpdater{}
	w := Executor{Store: s, Source: source, Checker: reviewedFixtureChecker{status: "current", digest: digest}, Updater: up}
	if err := w.Execute(context.Background(), o.ID); err == nil || !strings.Contains(err.Error(), "inventory changed") || up.calls != 0 {
		t.Fatalf("obsolete Docker inventory was accepted: %v (Compose=%d)", err, up.calls)
	}
}

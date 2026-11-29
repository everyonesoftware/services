package operations

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"services/internal/groups"
)

type deadlineReviewChecker struct {
	reviewedFixtureChecker
	deadline time.Time
}

func (c *deadlineReviewChecker) CheckNow(ctx context.Context, items []groups.Container) error {
	c.deadline, _ = ctx.Deadline()
	return c.reviewedFixtureChecker.CheckNow(ctx, items)
}

func TestWorkerRegistryPreflightDeadlineFitsReservationLease(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "ops.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	const ref = "ghcr.io/acme/games:latest"
	digest := "sha256:" + strings.Repeat("a", 64)
	o, err := s.SubmitReviewedUpdate("games", "update project", "", "", []UpdateTarget{{Service: "games", Reference: ref, Digest: digest}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Claim(); err != nil {
		t.Fatal(err)
	}
	check := &deadlineReviewChecker{reviewedFixtureChecker: reviewedFixtureChecker{status: "current", digest: digest}}
	source := &fixtureSource{members: []groups.Container{{ID: "games-1", Project: "games", Service: "games", Image: ref, State: "running"}}}
	w := Executor{Store: s, Source: source, Checker: check}
	if err := w.Execute(context.Background(), o.ID); err != nil {
		t.Fatal(err)
	}
	if check.deadline.IsZero() || time.Until(check.deadline) > 2*time.Minute {
		t.Fatalf("explicit registry preflight may outlive its reservation: %v", check.deadline)
	}
}

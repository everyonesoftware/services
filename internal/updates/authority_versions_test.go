package updates

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestRegistryMismatchUsesDigestBoundPublicationVersions(t *testing.T) {
	for _, tc := range []struct {
		name, target, running, channel, status, relation string
		conflicting                                      bool
	}{
		{"rollback", "v1.2.9", "1.2.10", "refs/heads/main", "rollback", "", false},
		{"newer", "1.10.0", "1.9.99", "refs/heads/main", "available", "newer", false},
		{"same-version-rebuild", "1.2.3", "1.2.3", "refs/heads/main", "available", "different", false},
		{"other-branch", "1.2.9", "1.2.10", "refs/heads/dev", "available", "different", false},
		{"version-unspecified", "", "1.2.10", "refs/heads/main", "available", "different", false},
		{"different-version-format", "2026.11.29-beta", "1.2.10", "refs/heads/main", "available", "different", false},
		{"ambiguous-version", "1.2.9", "1.2.10", "refs/heads/main", "available", "different", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			proposal := publicationFixture()
			proposal.Version = tc.target
			running := proposal
			running.Version = tc.running
			running.Digest = "sha256:" + strings.Repeat("b", 64)
			running.Ref = tc.channel
			running.RunID = "124"
			running.RunURL = "https://github.com/acme/app/actions/runs/124"
			running.PublishedAt = "2026-11-09T13:00:00Z"
			registry := &fakeRegistry{digest: running.Digest}
			checker := NewChecker(registry, time.Hour)
			checker.SetPublicationStore(openPublicationTestStore(t))
			original, err := checker.PublicationRepositoryBinding(ctx, proposal.Repository)
			if err != nil {
				t.Fatal(err)
			}
			if err := checker.ReconcilePublicationRepository(ctx, original, 12, 34, proposal.SourceRepository); err != nil {
				t.Fatal(err)
			}
			binding, err := checker.PublicationRepositoryBinding(ctx, proposal.Repository)
			if err != nil {
				t.Fatal(err)
			}
			for _, p := range []struct{ running bool }{{false}, {true}} {
				publication := proposal
				if p.running {
					publication = running
				}
				if got, err := checker.AcceptVerifiedPublication(ctx, publication, binding); err != nil || got != "accepted" {
					t.Fatalf("receipt = %q, %v", got, err)
				}
			}
			if tc.conflicting {
				conflicting := running
				conflicting.Version = "1.2.8"
				conflicting.RunID = "125"
				conflicting.RunURL = "https://github.com/acme/app/actions/runs/125"
				conflicting.PublishedAt = "2026-11-09T14:00:00Z"
				if got, err := checker.AcceptVerifiedPublication(ctx, conflicting, binding); err != nil || got != "accepted" {
					t.Fatalf("conflicting receipt = %q, %v", got, err)
				}
			}
			items := publicationContainers()
			items[0].RepoDigests = []string{running.Repository + "@" + running.Digest}
			if err := checker.CheckNow(ctx, items); err != nil {
				t.Fatal(err)
			}
			checker.Apply(items)
			if got := items[0]; got.UpdateStatus != "current" || got.UpdateAvailable {
				t.Fatalf("before tag move: %+v", got)
			}
			registry.digest = proposal.Digest
			if err := checker.CheckNow(ctx, items); err != nil {
				t.Fatal(err)
			}
			checker.Apply(items)
			got := items[0]
			wire := statusFields(t, got)
			relation, _ := wire["updateRelation"].(string)
			if got.UpdateStatus != tc.status || got.UpdateAvailable != (tc.status == "available") || got.ProposedDigest != proposal.Digest || relation != tc.relation {
				t.Fatalf("expected %s/%s with proposal: %+v (wire relation %q)", tc.status, tc.relation, got, relation)
			}
		})
	}
}

func TestRegistryMatchesAnyDigestFromConfiguredRepository(t *testing.T) {
	p := publicationFixture()
	checker := NewChecker(&fakeRegistry{digest: p.Digest}, time.Hour)
	items := publicationContainers()
	items[0].RepoDigests = append(items[0].RepoDigests, p.Repository+"@"+p.Digest)
	if err := checker.CheckNow(context.Background(), items); err != nil {
		t.Fatal(err)
	}
	checker.Apply(items)
	if got := items[0]; got.UpdateStatus != "current" || got.UpdateAvailable || got.CurrentDigest != p.Digest || got.ProposedDigest != "" {
		t.Fatalf("second matching digest ignored: %+v", got)
	}
}

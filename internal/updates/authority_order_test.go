package updates

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type registryFunc func(context.Context, string) (string, error)

func (r registryFunc) ManifestDigest(ctx context.Context, key string) (string, error) {
	return r(ctx, key)
}

func TestExplicitCheckCannotSucceedFromOldCacheWhileNewerCheckIsInFlight(t *testing.T) {
	for _, durable := range []bool{false, true} {
		name := "memory"
		if durable {
			name = "sqlite"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			items := publicationContainers()
			cached := publicationFixture().Digest
			current := "sha256:" + strings.Repeat("0", 64)
			firstStarted, firstRelease := make(chan struct{}), make(chan struct{})
			secondStarted, secondRelease := make(chan struct{}), make(chan struct{})
			var calls atomic.Int32
			checker := NewChecker(registryFunc(func(context.Context, string) (string, error) {
				switch calls.Add(1) {
				case 1:
					return cached, nil
				case 2:
					close(firstStarted)
					<-firstRelease
				case 3:
					close(secondStarted)
					<-secondRelease
				}
				return current, nil
			}), time.Hour)
			if durable {
				checker.SetPublicationStore(openPublicationTestStore(t))
			}
			if err := checker.CheckNow(ctx, items); err != nil {
				t.Fatal(err)
			}
			checker.Apply(items)
			if !items[0].UpdateAvailable || items[0].ProposedDigest != cached {
				t.Fatalf("missing stale cache fixture: %+v", items[0])
			}
			first, second := make(chan error, 1), make(chan error, 1)
			go func() { first <- checker.CheckNow(ctx, items) }()
			<-firstStarted
			go func() { second <- checker.CheckNow(ctx, items) }()
			<-secondStarted
			close(firstRelease)
			firstErr := <-first
			close(secondRelease)
			if err := <-second; err != nil {
				t.Fatalf("newer check failed: %v", err)
			}
			if firstErr == nil {
				t.Fatal("superseded check returned success while only an older cached offer was available")
			}
		})
	}
}

func TestBackgroundRegistryCheckDoesNotSupersedeExplicitCheck(t *testing.T) {
	for _, scope := range []string{"memory", "shared-sqlite"} {
		t.Run(scope, func(t *testing.T) {
			items := publicationContainers()
			ref, err := parseReference(items[0].Image)
			if err != nil {
				t.Fatal(err)
			}
			started, release := make(chan struct{}), make(chan struct{})
			var calls atomic.Int32
			registry := registryFunc(func(context.Context, string) (string, error) {
				if calls.Add(1) == 1 {
					close(started)
					<-release
					return "sha256:" + strings.Repeat("0", 64), nil
				}
				return publicationFixture().Digest, nil
			})
			explicit := NewChecker(registry, time.Hour)
			background := explicit
			if scope == "shared-sqlite" {
				background = NewChecker(registry, time.Hour)
				path := filepath.Join(t.TempDir(), "publications.db")
				for _, c := range []*Checker{explicit, background} {
					store, err := OpenPublicationStore(path)
					if err != nil {
						t.Fatal(err)
					}
					t.Cleanup(func() { store.Close() })
					c.SetPublicationStore(store)
				}
			}
			done := make(chan error, 1)
			go func() { done <- explicit.CheckNow(context.Background(), items) }()
			<-started
			background.refresh(ref, 0)
			close(release)
			if err := <-done; err != nil {
				t.Fatalf("background lookup invalidated explicit check: %v", err)
			}
			if got := calls.Load(); got != 1 {
				t.Fatalf("background lookup started during explicit check: %d calls", got)
			}
		})
	}
}

func TestRegistryObservationOrderFollowsRequestStart(t *testing.T) {
	for _, scope := range []string{"memory", "shared-untracked", "shared-tracked"} {
		for _, outcome := range []string{"late-success", "late-error", "new-error"} {
			t.Run(scope+"/"+outcome, func(t *testing.T) {
				ctx := context.Background()
				items := publicationContainers()
				old := "sha256:" + strings.Repeat("a", 64)
				current := "sha256:" + strings.Repeat("0", 64)
				started, release := make(chan struct{}), make(chan struct{})
				var calls atomic.Int32
				registry := registryFunc(func(context.Context, string) (string, error) {
					if calls.Add(1) == 1 {
						close(started)
						<-release
						if outcome == "late-error" {
							return "", errors.New("delayed failure")
						}
						return old, nil
					}
					if outcome == "new-error" {
						return "", errors.New("new failure")
					}
					return current, nil
				})
				older := NewChecker(registry, time.Hour)
				newer := older
				if scope != "memory" {
					newer = NewChecker(registry, time.Hour)
					path := filepath.Join(t.TempDir(), "publications.db")
					for _, c := range []*Checker{older, newer} {
						store, err := OpenPublicationStore(path)
						if err != nil {
							t.Fatal(err)
						}
						t.Cleanup(func() { store.Close() })
						c.SetPublicationStore(store)
					}
					if scope == "shared-tracked" {
						if _, err := older.AcceptPublication(ctx, publicationFixture()); err != nil {
							t.Fatal(err)
						}
					}
				}
				done := make(chan error, 1)
				go func() { done <- older.CheckNow(ctx, items) }()
				<-started
				newErr := newer.CheckNow(ctx, items)
				close(release)
				<-done
				if (newErr != nil) != (outcome == "new-error") {
					t.Fatalf("new check error=%v", newErr)
				}
				want := "current"
				if outcome == "new-error" {
					want = "error"
				}
				for _, c := range []*Checker{older, newer} {
					c.Apply(items)
					if got := items[0]; got.UpdateStatus != want || got.UpdateAvailable || got.ProposedDigest != "" {
						t.Fatalf("late completion replaced %s: %+v", want, got)
					}
				}
			})
		}
	}
}

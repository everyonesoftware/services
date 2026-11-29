package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"services/internal/groups"
	"services/internal/operations"
)

type workerPreflightInventory struct{}

func (workerPreflightInventory) Containers() ([]groups.Container, error) {
	return []groups.Container{{ID: "games", Project: "games", Service: "games", State: "running"}}, nil
}

func TestWorkerRegistryStoreFailureDoesNotInterruptQueue(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "publications.db"), 0700); err != nil {
		t.Fatal(err)
	}
	local, closeLocal := workerRegistryChecker(operations.Operation{Action: operations.ChangeImageAction}, dir)
	defer closeLocal()
	if local != nil {
		t.Fatal("an explicit local image change unexpectedly opened the publication database")
	}
	s, err := operations.Open(filepath.Join(dir, "operations.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	op, err := s.SubmitReviewedUpdate("games", "update project", "", "", []operations.UpdateTarget{{Service: "games", Reference: "ghcr.io/acme/games:latest", Digest: "sha256:" + strings.Repeat("a", 64)}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Claim(); err != nil {
		t.Fatal(err)
	}
	checker, cleanup := workerRegistryChecker(op, dir)
	defer cleanup()
	worker := operations.Executor{Store: s, Source: workerPreflightInventory{}, Checker: checker}
	if err := worker.Execute(context.Background(), op.ID); err == nil || !strings.Contains(err.Error(), "open worker registry and publication state") {
		t.Fatalf("registry storage failure = %v", err)
	}
	result, err := s.Get(op.ID)
	if err != nil || result.State != "error" || result.NeedsAttention {
		t.Fatalf("preflight failure paused the operation queue: %+v, %v", result, err)
	}
}

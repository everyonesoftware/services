package dashboard

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"services/internal/groups"
	"services/internal/operations"
	"services/internal/updates"
)

func fixtureReviewTargets(service string) []operations.UpdateTarget {
	return []operations.UpdateTarget{{Service: service, Reference: "ghcr.io/acme/app:latest", Digest: "sha256:" + strings.Repeat("b", 64)}}
}

func reviewedUpdateBody(service string) *bytes.Reader {
	body, _ := json.Marshal(map[string][]operations.UpdateTarget{"targets": fixtureReviewTargets(service)})
	return bytes.NewReader(body)
}

func TestProjectReviewClearsStaleOfferWithoutQueueing(t *testing.T) {
	const ref = "ghcr.io/acme/games:latest"
	running := "sha256:" + strings.Repeat("b", 64)
	older := "sha256:" + strings.Repeat("a", 64)
	source := &reconciliationSource{container: groups.Container{ID: "games-1", Project: "games", Service: "games", Name: "games-1", Image: ref, State: "running", RepoDigests: []string{"ghcr.io/acme/games@" + running}}}
	registry := &reconciliationRegistry{digest: older}
	checker := updates.NewChecker(registry, 0)
	if err := checker.CheckNow(context.Background(), []groups.Container{source.container}); err != nil {
		t.Fatal(err)
	}
	registry.digest = running
	s := NewWithUpdates(source, checker, 1)
	store, err := operations.Open(filepath.Join(t.TempDir(), "ops.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	s.SetDurableOperations(store, "services", nil)
	request := httptest.NewRequest(http.MethodPost, "http://localhost/api/projects/games/update-review", nil)
	request.Header.Set("Origin", "http://localhost")
	response := httptest.NewRecorder()
	s.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("review: %d %s", response.Code, response.Body.String())
	}
	var body struct{ Project groups.Project }
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Project.Containers) != 1 || body.Project.UpdateAvailable || body.Project.Containers[0].UpdateStatus != "current" {
		t.Fatalf("stale offer not cleared: %+v", body.Project)
	}
	if ops, err := store.List(); err != nil || len(ops) != 0 {
		t.Fatalf("read-only review queued operations: %+v, %v", ops, err)
	}
}

func TestProjectSubmissionRequiresReviewedDigests(t *testing.T) {
	store, err := operations.Open(filepath.Join(t.TempDir(), "ops.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	s := New(nil, 1)
	s.SetDurableOperations(store, "services", nil)
	request := httptest.NewRequest(http.MethodPost, "http://localhost/api/projects/games/update", nil)
	request.Header.Set("Origin", "http://localhost")
	response := httptest.NewRecorder()
	s.ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("accepted unreviewed update: %d %s", response.Code, response.Body.String())
	}
}

type reviewRegistryFunc func(context.Context, string) (string, error)

func (f reviewRegistryFunc) ManifestDigest(ctx context.Context, image string) (string, error) {
	return f(ctx, image)
}

func TestProjectReviewDoesNotBlessReplacedInventory(t *testing.T) {
	digest := "sha256:" + strings.Repeat("a", 64)
	source := &reconciliationSource{container: groups.Container{ID: "before", Project: "games", Service: "games", Name: "games-1", Image: "ghcr.io/acme/app:latest", State: "running", RepoDigests: []string{"ghcr.io/acme/app@" + digest}}}
	registry := reviewRegistryFunc(func(context.Context, string) (string, error) {
		source.replace("replacement", "sha256:"+strings.Repeat("b", 64))
		return digest, nil
	})
	s := NewWithUpdates(source, updates.NewChecker(registry, 0), 1)
	request := httptest.NewRequest(http.MethodPost, "http://localhost/api/projects/games/update-review", nil)
	request.Header.Set("Origin", "http://localhost")
	response := httptest.NewRecorder()
	s.ServeHTTP(response, request)
	if response.Code != http.StatusConflict {
		t.Fatalf("returned obsolete Docker inventory: %d %s", response.Code, response.Body.String())
	}
}

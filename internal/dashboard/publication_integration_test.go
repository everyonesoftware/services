package dashboard

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"services/internal/groups"
	"services/internal/operations"
	"services/internal/updates"
)

type publicationRegistry struct {
	ready   <-chan struct{}
	started chan string
}

func (r *publicationRegistry) ManifestDigest(ctx context.Context, image string) (string, error) {
	select {
	case r.started <- image:
	default:
	}
	select {
	case <-r.ready:
		return "sha256:" + strings.Repeat("d", 64), nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func TestPublicationNotificationPersistsButCannotOfferAnUnverifiedImage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "publications.db")
	ready := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(ready) })
	defer unblock()
	registry := &publicationRegistry{ready: ready, started: make(chan string, 1)}
	store, err := updates.OpenPublicationStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	checker := updates.NewChecker(registry, 0)
	checker.SetPublicationStore(store)
	source := &reconciliationSource{container: groups.Container{ID: "app-1", Name: "app", Project: "app", Service: "app", Image: "ghcr.io/acme/app:latest", State: "running", RepoDigests: []string{"ghcr.io/acme/app@sha256:" + strings.Repeat("d", 64)}}}
	updater := &fakeServiceUpdater{}
	server := NewWithActions(source, checker, updater, 1)
	journal, err := operations.Open(filepath.Join(t.TempDir(), "operations.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()
	server.SetDurableOperations(journal, "services", nil)
	if err = server.ConfigurePublicationNotifications(notificationToken, []string{"ghcr.io/acme/app"}, checker); err != nil {
		t.Fatal(err)
	}
	// Alias discovery may be occupied by a slow sweep. A receipt must still
	// schedule the exact configured tag without waiting for that sweep.
	server.registryTagSweep <- struct{}{}
	sweep := server.registryTagSweep
	defer func() { <-sweep }()
	body := publicationBody(t)
	for _, want := range []string{"accepted", "duplicate"} {
		response := publicationRequest(t, server, body, notificationToken)
		if response.Code != 200 || !strings.Contains(response.Body.String(), `"result":"`+want+`"`) {
			t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
		}
	}
	select {
	case image := <-registry.started:
		if image != "ghcr.io/acme/app:latest" {
			t.Fatalf("checked unexpected image %s", image)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("receipt did not prompt a registry check without an open dashboard")
	}
	reopened, err := updates.OpenPublicationStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	checker = updates.NewChecker(registry, 0)
	checker.SetPublicationStore(reopened)
	server = NewWithActions(source, checker, updater, 1)
	response := httptest.NewRecorder()
	server.ServeHTTP(response, httptest.NewRequest("GET", "http://localhost/api/projects", nil))
	var data struct {
		Projects []groups.Project `json:"projects"`
	}
	if err = json.Unmarshal(response.Body.Bytes(), &data); err != nil {
		t.Fatal(err)
	}
	if response.Code != 200 || len(data.Projects) != 1 || data.Projects[0].UpdateAvailable {
		t.Fatalf("status=%d projects=%+v", response.Code, data.Projects)
	}
	container := data.Projects[0].Containers[0]
	if container.ProposedDigest != "" || container.UpdateStatus != "checking" {
		t.Fatalf("unverified receipt advertised a target: %+v", container)
	}
	unblock()
	review := httptest.NewRequest("POST", "http://localhost/api/projects/app/update-review", nil)
	review.Header.Set("Origin", "http://localhost")
	response = httptest.NewRecorder()
	server.ServeHTTP(response, review)
	if response.Code != 200 || !strings.Contains(response.Body.String(), `"updateStatus":"current"`) || strings.Contains(response.Body.String(), `"updateAvailable":true`) {
		t.Fatalf("review after registry read: %d %s", response.Code, response.Body.String())
	}
	if len(updater.pulls) != 0 || len(updater.updates) != 0 {
		t.Fatalf("notification or review caused mutation: %v %v", updater.pulls, updater.updates)
	}
	queued, err := journal.List()
	if err != nil || len(queued) != 0 {
		t.Fatalf("notification changed operation queue: operations=%v err=%v", queued, err)
	}
}

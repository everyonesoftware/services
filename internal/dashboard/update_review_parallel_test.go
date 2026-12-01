package dashboard

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"services/internal/groups"
	"services/internal/updates"
)

func TestProjectReviewChecksDistinctTagsInParallelWithACap(t *testing.T) {
	const limit = 4
	current := "sha256:" + strings.Repeat("a", 64)
	proposed := "sha256:" + strings.Repeat("b", 64)
	var members []groups.Container
	for i, tag := range []string{"one", "two", "three", "four", "five", "six", "one"} {
		id := string(rune('a' + i))
		members = append(members, groups.Container{ID: id, Name: id, Project: "games", Service: id, State: "running", Image: "ghcr.io/acme/game:" + tag, RepoDigests: []string{"ghcr.io/acme/game@" + current}})
	}
	started := make(chan string, len(members))
	release := make(chan struct{})
	registry := reviewRegistryFunc(func(ctx context.Context, image string) (string, error) {
		started <- image
		select {
		case <-release:
			return proposed, nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	})
	s := NewWithUpdates(fakeSource{containers: members}, updates.NewChecker(registry, 0), 1)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	request := httptest.NewRequest(http.MethodPost, "http://localhost/api/projects/games/update-review", nil).WithContext(ctx)
	request.Header.Set("Origin", "http://localhost")
	response := httptest.NewRecorder()
	done := make(chan struct{})
	go func() { defer close(done); s.ServeHTTP(response, request) }()
	defer func() { cancel(); <-done }()
	seen := make(map[string]int)
	for len(seen) < limit {
		select {
		case image := <-started:
			seen[image]++
		case <-ctx.Done():
			t.Fatalf("only %d distinct lookups started while the registry was held; want %d", len(seen), limit)
		}
	}
	select {
	case image := <-started:
		t.Fatalf("started %s before any of %d lookups finished", image, limit)
	case <-done:
		t.Fatal("responded without verification")
	case <-time.After(25 * time.Millisecond):
	}
	close(release)
	<-done
	for len(started) > 0 {
		seen[<-started]++
	}
	var body struct{ Project groups.Project }
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil || response.Code != http.StatusOK || len(body.Project.Containers) != len(members) {
		t.Fatalf("review returned %d: %s (%v)", response.Code, response.Body, err)
	}
	if len(seen) != 6 || seen["ghcr.io/acme/game:one"] != 1 {
		t.Fatalf("unexpected lookups: %v", seen)
	}
	for _, container := range body.Project.Containers {
		if container.ProposedDigest != proposed || !container.UpdateAvailable {
			t.Fatalf("unverified result: %+v", container)
		}
	}
}

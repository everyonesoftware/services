package dashboard

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"services/internal/dockerapi"
	"services/internal/groups"
)

type registryTagsUpdateChecker struct{ fakeUpdateApplier }

func (registryTagsUpdateChecker) CheckNow(context.Context, []groups.Container) error { return nil }

type registryTagsSource struct{ fakeSource }

func (s registryTagsSource) Containers() ([]groups.Container, error) {
	return slices.Clone(s.containers), nil
}

type countedRegistryTagsSource struct {
	registryTagsSource
	reads int
}

func (s *countedRegistryTagsSource) Containers() ([]groups.Container, error) {
	s.reads++
	return s.registryTagsSource.Containers()
}

func TestCheckUpdatesSavesMatchingRegistryTagsAcrossProjects(t *testing.T) {
	sha := func(hex string) string { return "sha256:" + strings.Repeat(hex, 64) }
	fixture := func(id, project, repository, digest string) groups.Container {
		return groups.Container{ID: id, Name: id, Project: project, State: "running", Image: repository + ":latest", ImageID: sha("a"), RepoDigests: []string{repository + "@" + digest}}
	}
	alpha := fixture("alpha", "one", "ghcr.io/acme/alpha", sha("b"))
	replica := alpha
	replica.ID, replica.Name, replica.Project = "replica", "replica", "two"
	beta := fixture("beta", "two", "ghcr.io/acme/beta", sha("c"))
	private := fixture("private", "two", "ghcr.io/acme/private", sha("d"))
	hub := fixture("hub", "two", "docker.io/acme/hub", sha("e"))
	source := registryTagsSource{fakeSource{containers: []groups.Container{alpha, replica, beta, private, hub}}}
	s := NewWithUpdates(source, registryTagsUpdateChecker{}, 1)
	cache := filepath.Join(t.TempDir(), "registry-tags.json")
	if err := s.SetRegistryTagCache(cache); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	t.Cleanup(unblock)
	s.registryTagsLookup = func(_ context.Context, ref string, digests []string) ([]string, bool, error) {
		calls.Add(1)
		switch ref {
		case alpha.Image:
			close(started)
			<-release
			if len(digests) != 1 || digests[0] != sha("b") {
				t.Errorf("wrong digest for alpha: %v", digests)
			}
			return []string{"alpha-release"}, true, nil
		case beta.Image:
			return []string{"beta-release"}, false, nil
		case private.Image:
			return nil, false, errors.New("private registry")
		default:
			t.Errorf("unexpected lookup: %s", ref)
			return nil, false, errors.New("unexpected lookup")
		}
	}
	request := func(s *Server, method, path string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://localhost"+path, nil)
		r.Header.Set("Origin", "http://localhost")
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		return w
	}
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- request(s, http.MethodPost, "/api/updates/check") }()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("registry tags were not scheduled")
	}
	select {
	case w := <-done:
		if w.Code != http.StatusNoContent {
			t.Fatalf("optional tag lookup masked image checks: %d %s", w.Code, w.Body)
		}
	case <-time.After(time.Second):
		t.Fatal("optional tag lookup blocked image check response")
	}
	unblock()
	deadline := time.Now().Add(time.Second)
	for !strings.Contains(request(s, http.MethodGet, "/api/projects").Body.String(), "alpha-release") && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if got := calls.Load(); got != 3 {
		t.Fatalf("all-project check made %d lookups, want three distinct supported images", got)
	}
	if w := request(s, http.MethodGet, "/api/projects"); w.Code != 200 || strings.Count(w.Body.String(), "alpha-release") != 2 || strings.Count(w.Body.String(), "beta-release") != 1 {
		t.Fatalf("saved tags not attached to eligible inventory: %d %s", w.Code, w.Body)
	}
	// A new server restores observations without a registry call. A changed
	// repository digest must not inherit tags, even with the same image ID.
	source.containers[0].RepoDigests = []string{"ghcr.io/acme/alpha@" + sha("f")}
	reopened := New(source, 1)
	if err := reopened.SetRegistryTagCache(cache); err != nil {
		t.Fatal(err)
	}
	if w := request(reopened, http.MethodGet, "/api/projects"); w.Code != 200 || strings.Count(w.Body.String(), "alpha-release") != 1 || strings.Count(w.Body.String(), "beta-release") != 1 {
		t.Fatalf("reopened cache did not honor the current digest identity: %d %s", w.Code, w.Body)
	}
	reopened.registryTagsLookup = func(_ context.Context, ref string, _ []string) ([]string, bool, error) {
		if ref == beta.Image {
			t.Error("a fresh saved result should not be rescanned by the background poll")
		}
		if ref == private.Image {
			return nil, false, errors.New("private registry")
		}
		return []string{"new-alpha-release"}, true, nil
	}
	live := &countedRegistryTagsSource{registryTagsSource: source}
	reopened.SetActionSource(live)
	reopened.PollRegistryTags(t.Context(), source.containers)
	if live.reads != 1 {
		t.Fatalf("scheduled scan made %d extra inventory reads; want only the final live verification", live.reads)
	}
	if w := request(reopened, http.MethodGet, "/api/projects"); w.Code != 200 || strings.Count(w.Body.String(), "new-alpha-release") != 1 {
		t.Fatalf("background poll did not save tags for a changed image: %d %s", w.Code, w.Body)
	}
}

func TestRegistryTagsRefreshUsesRunningRepositoryDigest(t *testing.T) {
	imageID := "sha256:" + strings.Repeat("a", 64)
	manifest := "sha256:" + strings.Repeat("b", 64)
	c := groups.Container{ID: "abc", Image: "ghcr.io/acme/games:latest", ImageID: imageID, State: "running", RepoDigests: []string{"ghcr.io/acme/games@" + manifest}}
	s := New(fakeSource{containers: []groups.Container{c}}, 1)
	calls := 0
	lookup := func(_ context.Context, ref string, digests []string) ([]string, bool, error) {
		calls++
		if ref != c.Image || len(digests) != 1 || digests[0] != manifest {
			t.Fatalf("lookup = %q, %v; want configured reference and running repository manifest", ref, digests)
		}
		return []string{"1.2.3"}, true, nil
	}
	s.registryTagsLookup = lookup
	request := func(id, origin string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "http://localhost/api/containers/abc/registry-tags", strings.NewReader(`{"reference":"`+c.Image+`","runningImageId":"`+id+`"}`))
		r.Header.Set("Origin", origin)
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		return w
	}
	if w := request(imageID, "http://other.example"); w.Code != 403 {
		t.Fatalf("cross-origin: %d %s", w.Code, w.Body)
	}
	if w := request(manifest, "http://localhost"); w.Code != 409 {
		t.Fatalf("stale running image: %d %s", w.Code, w.Body)
	}
	if calls != 0 {
		t.Fatalf("rejected requests made %d lookups", calls)
	}
	w := request(imageID, "http://localhost")
	var got struct {
		Tags      []string `json:"tags"`
		Complete  bool     `json:"complete"`
		CheckedAt string   `json:"checkedAt"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || len(got.Tags) != 1 || got.Tags[0] != "1.2.3" || !got.Complete || got.CheckedAt == "" || calls != 1 {
		t.Fatalf("refresh: %d %s (calls=%d)", w.Code, w.Body, calls)
	}
}

func TestRegistryTagsPollPrioritizesUnattemptedImages(t *testing.T) {
	var containers []groups.Container
	for _, name := range []string{"first", "second", "third", "fourth"} {
		repository := "ghcr.io/acme/" + name
		containers = append(containers, groups.Container{
			ID: name, Image: repository + ":latest", State: "running",
			ImageID:     "sha256:" + strings.Repeat("a", 64),
			RepoDigests: []string{repository + "@sha256:" + strings.Repeat("b", 64)},
		})
	}
	s := New(fakeSource{containers: containers}, 1)
	for _, pair := range [][]groups.Container{containers[:2], containers[2:]} {
		ctx, cancel := context.WithCancel(t.Context())
		var scans atomic.Int32
		s.registryTagsLookup = func(_ context.Context, ref string, _ []string) ([]string, bool, error) {
			if ref != pair[0].Image && ref != pair[1].Image {
				t.Errorf("lookup %q, want one of %q and %q", ref, pair[0].Image, pair[1].Image)
			}
			if scans.Add(1) == 2 {
				cancel()
			}
			<-ctx.Done()
			return nil, false, ctx.Err()
		}
		s.PollRegistryTags(ctx, containers)
		cancel()
		if scans.Load() != 2 {
			t.Fatalf("scans = %d, want 2", scans.Load())
		}
	}
}

func TestRegistryTagsRefreshRevalidatesLiveInventoryAfterLookup(t *testing.T) {
	sha := func(hex string) string { return "sha256:" + strings.Repeat(hex, 64) }
	initial := groups.Container{ID: "abc", State: "running", Image: "ghcr.io/acme/games:latest", ImageID: sha("a"), RepoDigests: []string{"ghcr.io/acme/games@" + sha("b"), "ghcr.io/acme/games@" + sha("c")}}
	for _, tc := range []struct {
		name   string
		change func(*groups.Container)
		status int
	}{
		{"replacement ID", func(c *groups.Container) { c.ID = "replacement" }, 404},
		{"removed", func(c *groups.Container) { c.ID = "" }, 404},
		{"no longer running", func(c *groups.Container) { c.State = "exited" }, 409},
		{"configured reference", func(c *groups.Container) { c.Image = "ghcr.io/acme/games:stable" }, 409},
		{"running image", func(c *groups.Container) { c.ImageID = sha("d") }, 409},
		{"digest removed", func(c *groups.Container) { c.RepoDigests = c.RepoDigests[:1] }, 409},
		{"digest added", func(c *groups.Container) { c.RepoDigests = append(c.RepoDigests, "ghcr.io/acme/games@"+sha("e")) }, 409},
		{"digest replaced", func(c *groups.Container) {
			c.RepoDigests = []string{c.RepoDigests[0], "ghcr.io/acme/games@" + sha("e")}
		}, 409},
		{"same digest set", func(c *groups.Container) {
			c.RepoDigests = []string{c.RepoDigests[1], c.RepoDigests[0], c.RepoDigests[0], "ghcr.io/acme/other@" + sha("f")}
		}, 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			after := initial
			tc.change(&after)
			var changed atomic.Bool
			var reads atomic.Int32
			engine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Errorf("unexpected Docker write: %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusMethodNotAllowed)
					return
				}
				c := initial
				if changed.Load() {
					c = after
				}
				switch r.URL.Path {
				case "/version":
					_ = json.NewEncoder(w).Encode(map[string]string{"ApiVersion": "1.44"})
				case "/v1.44/containers/json":
					reads.Add(1)
					rows := []map[string]string{}
					if c.ID != "" {
						rows = append(rows, map[string]string{"Id": c.ID, "State": c.State, "Image": c.Image, "ImageID": c.ImageID})
					}
					_ = json.NewEncoder(w).Encode(rows)
				case "/v1.44/images/json":
					_ = json.NewEncoder(w).Encode([]map[string]any{{"Id": c.ImageID, "RepoDigests": c.RepoDigests}})
				case "/v1.44/containers/" + c.ID + "/json":
					_, _ = w.Write([]byte(`{}`))
				default:
					t.Errorf("unexpected Docker read: %s", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(engine.Close)
			s := New(fakeSource{}, 1)
			s.SetActionSource(dockerapi.New(engine.URL, engine.Client()))
			started, release := make(chan struct{}), make(chan struct{})
			s.registryTagsLookup = func(ctx context.Context, _ string, _ []string) ([]string, bool, error) {
				close(started)
				select {
				case <-release:
					return []string{"old-tag"}, true, nil
				case <-ctx.Done():
					return nil, false, ctx.Err()
				}
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			r := httptest.NewRequestWithContext(ctx, http.MethodPost, "http://localhost/api/containers/abc/registry-tags", strings.NewReader(`{"reference":"`+initial.Image+`","runningImageId":"`+initial.ImageID+`"}`))
			r.Header.Set("Origin", "http://localhost")
			done := make(chan *httptest.ResponseRecorder, 1)
			go func() {
				w := httptest.NewRecorder()
				s.ServeHTTP(w, r)
				done <- w
			}()
			select {
			case <-started:
			case w := <-done:
				t.Fatalf("request ended before lookup: %d %s", w.Code, w.Body)
			case <-ctx.Done():
				t.Fatal("registry lookup did not start")
			}
			changed.Store(true)
			close(release)
			select {
			case w := <-done:
				if w.Code != tc.status || (tc.status != 200 && strings.Contains(w.Body.String(), "old-tag")) {
					t.Fatalf("after inventory change: got %d %s; want %d", w.Code, w.Body, tc.status)
				}
				if got := reads.Load(); got != 2 {
					t.Fatalf("Docker inventory reads = %d; want one before and one after registry lookup", got)
				}
			case <-ctx.Done():
				t.Fatal("registry lookup did not finish")
			}
		})
	}
}

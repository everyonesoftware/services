package dashboard

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"services/internal/dockerapi"
	"services/internal/groups"
)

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

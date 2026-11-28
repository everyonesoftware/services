package operations

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"services/internal/composeupdate"
	"services/internal/groups"
)

type imageChangeRunner struct {
	run    func([]string) error
	output func([]string) ([]byte, error)
}

func (r imageChangeRunner) Run(_ context.Context, _ string, args []string) error { return r.run(args) }
func (r imageChangeRunner) RunInput(ctx context.Context, dir string, args []string, _ []byte) error {
	return r.Run(ctx, dir, args)
}
func (r imageChangeRunner) Output(_ context.Context, _ string, args []string) ([]byte, error) {
	return r.output(args)
}

func TestWorkerExecutesDurableImageChangeWithoutRegistryComparison(t *testing.T) {
	for _, tc := range []struct{ source, wantError, namespace string }{{"local", "", ""}, {"registry", "", ""}, {"local", "running image changed", ""}, {"local", "namespace consumer", "direct"}, {"local", "namespace consumer", "transitive"}, {"local", "namespace consumer", "pid"}, {"local", "namespace consumer", "ipc"}, {"local", "namespace inventory", "unavailable"}, {"local", "namespace", "dangling"}} {
		t.Run(strings.TrimSpace(tc.source+" "+tc.wantError+" "+tc.namespace), func(t *testing.T) {
			root := t.TempDir()
			config := filepath.Join(root, "compose.yaml")
			if err := os.WriteFile(config, []byte("services: {}"), 0600); err != nil {
				t.Fatal(err)
			}
			const ref = "example/web:current"
			oldImage := "sha256:" + strings.Repeat("a", 64)
			newImage := "sha256:" + strings.Repeat("b", 64)
			intent := ImageChange{Source: tc.source, Reference: ref, RunningImageID: oldImage}
			if tc.source == "local" {
				intent.LocalImageID = newImage
			}
			if tc.wantError == "running image changed" {
				intent.RunningImageID = "sha256:" + strings.Repeat("c", 64)
			}
			webID, otherID, hopID := strings.Repeat("1", 64), strings.Repeat("2", 64), strings.Repeat("3", 64)
			path := filepath.Join(root, "ops.db")
			store, err := Open(path)
			if err != nil {
				t.Fatal(err)
			}
			op, err := store.SubmitImageChange("alpha", webID, "review", intent)
			if err != nil {
				t.Fatal(err)
			}
			if err := store.Close(); err != nil {
				t.Fatal(err)
			}
			store, err = Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			if ready, err := store.Claim(); err != nil || ready == nil || ready.ID != op.ID {
				t.Fatalf("claim %v %v", ready, err)
			}
			var replaced, pulled atomic.Bool
			var commands []string
			docker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				id, image := webID, oldImage
				if replaced.Load() {
					id, image = "new", newImage
				}
				switch r.URL.Path {
				case "/containers/json":
					if r.Method != "GET" || r.URL.Query().Get("all") != "1" || r.URL.Query().Get("filters") != "" {
						t.Errorf("expected unfiltered daemon-wide inventory: %s %s", r.Method, r.URL)
					}
					if tc.namespace == "unavailable" {
						w.WriteHeader(http.StatusServiceUnavailable)
						return
					}
					rows := []map[string]string{{"Id": webID, "State": "running"}}
					if tc.namespace != "" {
						rows = append(rows, map[string]string{"Id": otherID, "State": "running"})
					}
					if tc.namespace == "transitive" {
						rows = append(rows, map[string]string{"Id": hopID, "State": "exited"})
					}
					json.NewEncoder(w).Encode(rows)
				case "/containers/" + otherID + "/json":
					donor := "web"
					if tc.namespace == "transitive" {
						donor = hopID
					} else if tc.namespace == "dangling" {
						donor = "missing"
					}
					modes := map[string]string{"NetworkMode": "container:" + donor}
					if tc.namespace == "pid" || tc.namespace == "ipc" {
						modes = map[string]string{"NetworkMode": "bridge"}
						if tc.namespace == "pid" {
							modes["PidMode"] = "container:" + donor
						} else {
							modes["IpcMode"] = "container:" + donor
						}
					}
					json.NewEncoder(w).Encode(map[string]any{"Id": otherID, "State": map[string]bool{"Running": true}, "HostConfig": modes})
				case "/containers/" + hopID + "/json":
					json.NewEncoder(w).Encode(map[string]any{"Id": hopID, "State": map[string]bool{"Running": false}, "HostConfig": map[string]string{"NetworkMode": "container:" + webID}, "Config": map[string]any{"Labels": map[string]string{"com.docker.compose.project": "another"}}})
				case "/containers/missing/json":
					http.NotFound(w, r)
				case "/containers/" + webID + "/json", "/containers/web/json":
					json.NewEncoder(w).Encode(map[string]any{"Id": id, "Image": image, "Name": "/web", "HostConfig": map[string]string{"NetworkMode": "bridge"}, "State": map[string]any{"Running": true}, "Config": map[string]any{"Labels": map[string]string{"com.docker.compose.project": "alpha", "com.docker.compose.service": "web"}}})
				case "/images/" + ref + "/json":
					if tc.source == "registry" && !pulled.Load() {
						t.Error("registry target resolved before forced pull")
					}
					json.NewEncoder(w).Encode(map[string]string{"Id": newImage})
				default:
					t.Errorf("unexpected Docker request %s", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer docker.Close()
			runner := imageChangeRunner{
				output: func(args []string) ([]byte, error) {
					if slices.Contains(args, "config") {
						return []byte(`{"services":{"web":{"image":"` + ref + `"}}}`), nil
					}
					id := webID
					if replaced.Load() {
						id = "new"
					}
					return []byte(`[{"ID":"` + id + `","Project":"alpha","Service":"web"}]`), nil
				},
				run: func(args []string) error {
					if slices.Contains(args, "pull") {
						commands = append(commands, "pull")
						pulled.Store(true)
					} else if slices.Contains(args, "up") {
						commands = append(commands, "up")
						record, err := store.Get(op.ID)
						if err != nil || record.Phase != "applying" || record.Plan == nil || record.ExpectedImages["web"] != newImage || len(record.Plan.Services) != 1 || record.Plan.Services[0].OldImage != oldImage {
							t.Fatalf("reviewed plan not durable before apply: %+v (%v)", record, err)
						}
						replaced.Store(true)
					} else {
						t.Fatalf("unexpected Compose command %v", args)
					}
					return nil
				},
			}
			source := &fixtureSource{members: []groups.Container{{ID: webID, Name: "web", Project: "alpha", Service: "web", State: "running", Image: ref, ComposeWorkingDir: root, ComposeConfigFiles: []string{config}}}}
			worker := Executor{Store: store, Source: source, Updater: composeupdate.NewWithRunner(root, root, "/var/run/docker.sock", runner), Engine: NewEngine(docker.URL, docker.Client()), Project: "services", Service: "services"}
			err = worker.Execute(context.Background(), op.ID)
			record, getErr := store.Get(op.ID)
			if getErr != nil || record.ImageChange == nil || *record.ImageChange != intent {
				t.Fatalf("durable intent lost: %+v (%v)", record, getErr)
			}
			if tc.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantError) || record.State != "error" || record.NeedsAttention || len(commands) != 0 {
					t.Fatalf("stale review executed: %v, %+v, %v", err, record, commands)
				}
				return
			}
			if err != nil || record.State != "complete" || record.ExpectedImages["web"] != newImage {
				t.Fatalf("worker execution: %v, %+v", err, record)
			}
			if err := worker.Execute(context.Background(), op.ID); err == nil {
				t.Fatal("image operation replayed")
			}
			want := []string{"up"}
			if tc.source == "registry" {
				want = []string{"pull", "up"}
			}
			if !slices.Equal(commands, want) {
				t.Fatalf("Compose commands = %v, want %v", commands, want)
			}
		})
	}
}

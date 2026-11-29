package composeupdate

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"services/internal/groups"
)

// The real Compose subprocess reads the frozen model; the Unix listener is an
// Engine protocol fixture, not a Docker daemon. Abort at create, before stop.
func TestComposeSnapshotRealParserAndCreateRequest(t *testing.T) {
	binary := os.Getenv("SERVICES_TEST_COMPOSE_BINARY")
	if binary == "" {
		t.Skip("set SERVICES_TEST_COMPOSE_BINARY to a standalone Compose v2 binary")
	}
	dir := t.TempDir()
	file := filepath.Join(dir, "compose.yaml")
	envFile := filepath.Join(dir, "values.env")
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(name, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(file, `services:
  web:
    container_name: reviewed-web
    image: example/web:current
    network_mode: host
    env_file: values.env
    environment:
      LITERAL: '$$VALUE'
    volumes:
      - ./state:/state
`)
	write(envFile, "VALUE=reviewed\n")
	const project = "snapshot-fixture"
	args := []string{"--project-name", project, "--project-directory", dir, "--file", file}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	runner := &binarySnapshotRunner{binary: binary}
	model, err := readComposeSnapshot(ctx, runner, dir, args)
	if err != nil {
		t.Fatal(err)
	}
	image := strings.Repeat("b", 64)
	original := groups.Container{Service: "web", Image: "example/web:current", ComposeConfigFiles: []string{file}, ComposeWorkingDir: dir, Name: "reviewed-web"}
	input, err := pinnedSnapshot(model, original, "sha256:"+image)
	if err != nil {
		t.Fatal(err)
	}
	digest := "sha256:" + strings.Repeat("c", 64)
	ref := ReviewedDigestReference(original.Image, digest)
	pull, err := reviewedPullSnapshot(model, map[string]string{"web": ref})
	if err != nil {
		t.Fatal(err)
	}
	// Changes now cannot affect either the name or the environment used at create.
	write(file, "services:\n  web:\n    container_name: wrong-web\n    image: example/web:current\n")
	write(envFile, "VALUE=wrong\n")
	write(filepath.Join(dir, ".env"), "COMPOSE_REMOVE_ORPHANS=1\nVALUE=also-wrong\n")

	socket := filepath.Join(dir, "engine.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	old := strings.Repeat("a", 64)
	var captured = make(chan bool, 1)
	var pulled = make(chan bool, 1)
	version := regexp.MustCompile(`^/v[0-9.]+`)
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch path := version.ReplaceAllString(r.URL.Path, ""); path {
		case "/_ping":
			w.Header().Set("API-Version", "1.48")
			fmt.Fprint(w, "OK")
		case "/version":
			fmt.Fprint(w, `{"Version":"28.0.0","ApiVersion":"1.48","Os":"linux","Arch":"amd64"}`)
		case "/info":
			fmt.Fprint(w, `{"OSType":"linux","Architecture":"x86_64"}`)
		case "/containers/json":
			json.NewEncoder(w).Encode([]any{map[string]any{"Id": old, "Names": []string{"/reviewed-web"}, "State": "running", "Labels": map[string]string{"com.docker.compose.project": project, "com.docker.compose.service": "web", "com.docker.compose.container-number": "1", "com.docker.compose.oneoff": "False"}}})
		case "/images/" + image + "/json", "/images/" + ref + "/json":
			fmt.Fprintf(w, `{"Id":"sha256:%s"}`, image)
		case "/images/example/web:current/json":
			fmt.Fprintf(w, `{"Id":"sha256:%s"}`, old)
		case "/images/create":
			query := r.URL.Query()
			// Engine's pull API carries a digest in the tag parameter, not
			// in fromImage.
			if r.Method != http.MethodPost || query.Get("fromImage") != "docker.io/example/web" || query.Get("tag") != digest {
				t.Errorf("unexpected reviewed pull: %s %v", r.Method, query)
			}
			pulled <- true
			fmt.Fprintln(w, `{"status":"Pulled synthetic manifest"}`)
		case "/containers/" + old + "/json":
			fmt.Fprintf(w, `{"Id":"%s","Config":{},"HostConfig":{},"State":{"Running":true}}`, old)
		case "/containers/create":
			var body struct {
				Image      string
				Env        []string
				Labels     map[string]string
				HostConfig struct {
					NetworkMode string
					Binds       []string
					Mounts      []struct{ Source, Target string }
				}
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode create request: %v", err)
			}
			if body.Image != image || r.URL.Query().Get("name") != old[:12]+"_reviewed-web" || body.HostConfig.NetworkMode != "host" {
				t.Errorf("unexpected image, name, or network: %q %q %q", body.Image, r.URL.Query().Get("name"), body.HostConfig.NetworkMode)
			}
			if got := slices.Sorted(slices.Values(body.Env)); !slices.Equal(got, []string{"LITERAL=$VALUE", "VALUE=reviewed"}) {
				t.Errorf("unexpected synthetic environment: %q", got)
			}
			if body.Labels["com.docker.compose.project.config_files"] != "-" || body.Labels[groups.PinnedComposeFilesLabel] != file || body.Labels[groups.PinnedComposeWorkingDirLabel] != dir || body.Labels[groups.PinnedComposeImageLabel] != original.Image {
				t.Errorf("unexpected Compose source metadata: %v", body.Labels)
			}
			mounts := body.HostConfig.Mounts
			binds := body.HostConfig.Binds
			if !(len(mounts) == 1 && mounts[0].Source == filepath.Join(dir, "state") && mounts[0].Target == "/state") &&
				!(len(binds) == 1 && strings.HasPrefix(binds[0], filepath.Join(dir, "state")+":/state:")) {
				t.Errorf("create did not preserve the resolved bind mount: binds %v, mounts %v", binds, mounts)
			}
			captured <- true
			w.WriteHeader(http.StatusConflict)
			fmt.Fprint(w, `{"message":"fixture refused create"}`)
		default:
			t.Errorf("unexpected Engine request: %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	})}
	t.Cleanup(func() { server.Close() })
	go server.Serve(listener)
	runner.socket = socket
	u := NewWithRunner(dir, dir, socket, runner)
	if err := u.runSnapshot(ctx, dir, args, pull, "pull", "--policy", "always", "web"); err != nil {
		t.Fatalf("private reviewed pull: %v", err)
	}
	select {
	case <-pulled:
	default:
		t.Fatal("Compose did not send the reviewed pull to the Engine")
	}
	err = u.runSnapshot(ctx, dir, args, input, "up", "-d", "--no-deps", "--force-recreate", "--pull", "never", "--no-build", "--wait", "--wait-timeout", "300", "--remove-orphans=false", "web")
	select {
	case <-captured:
		if err == nil {
			t.Fatal("expected fake Engine to reject create")
		}
	default:
		t.Fatalf("Compose never sent create: %v", err)
	}
}

type binarySnapshotRunner struct{ binary, socket string }

func (r *binarySnapshotRunner) command(ctx context.Context, dir string, args []string) *exec.Cmd {
	if r.socket != "" {
		args = append([]string{"--host", "unix://" + r.socket}, args...)
	}
	cmd := exec.CommandContext(ctx, r.binary, args...)
	cmd.Dir, cmd.Env = dir, composeEnvironment(nil)
	return cmd
}
func (r *binarySnapshotRunner) Output(ctx context.Context, dir string, args []string) ([]byte, error) {
	return r.command(ctx, dir, args).Output()
}
func (r *binarySnapshotRunner) Run(ctx context.Context, dir string, args []string) error {
	return fmt.Errorf("expected Compose through stdin")
}
func (r *binarySnapshotRunner) RunInput(ctx context.Context, dir string, args []string, input []byte) error {
	cmd := r.command(ctx, dir, args)
	cmd.Stdin = bytes.NewReader(input)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("fixture Compose command: %w: %s", err, output)
	}
	return nil
}

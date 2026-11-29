// Test-only Docker and registry boundaries; HTTP routes, auth, logs, checks and the durable queue are real.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"services/internal/auth"
	"services/internal/dashboard"
	"services/internal/dockerapi"
	"services/internal/groups"
	"services/internal/monitor"
	"services/internal/operations"
	"services/internal/updates"
)

const webImage = "ghcr.io/example/site:latest"
const dbImage = "ghcr.io/example/db:latest"

var running = "sha256:" + strings.Repeat("b", 64)
var proposed = "sha256:" + strings.Repeat("a", 64)

type source struct{}

func (source) Containers() ([]groups.Container, error) {
	return []groups.Container{
		{ID: "native-container", Name: "web", Project: "native-fixture", Service: "web", Image: webImage, State: "running", Health: "healthy", RepoDigests: []string{"ghcr.io/example/site@" + running}},
		{ID: "native-db", Name: "db", Project: "native-fixture", Service: "db", Image: dbImage, State: "running", Health: "healthy", RepoDigests: []string{"ghcr.io/example/db@" + running}},
	}, nil
}

func (source) Logs(_ context.Context, id string, _ dockerapi.LogOptions) ([]dockerapi.LogRecord, error) {
	if id != "native-container" {
		return nil, nil
	}
	return []dockerapi.LogRecord{{Timestamp: time.Now().Add(-time.Second).Truncate(time.Second), Stream: "stdout", Message: "native boundary evidence"}}, nil
}

type registry struct{}

func (registry) ManifestDigest(_ context.Context, ref string) (string, error) {
	switch ref {
	case webImage:
		return proposed, nil
	case dbImage:
		return running, nil
	default:
		return "", fmt.Errorf("unrecognized fixture reference %q", ref)
	}
}

func main() {
	directory, err := os.MkdirTemp(os.Getenv("TMPDIR"), "services-native-protocol-")
	if err != nil {
		log.Fatal(err)
	}
	defer os.RemoveAll(directory)
	store, err := auth.Open(filepath.Join(directory, "auth.db"))
	if err != nil {
		log.Fatal(err)
	}
	defer store.Close()
	if _, err = store.Bootstrap("native-test", "fixture-password-only"); err != nil {
		log.Fatal(err)
	}
	journal, err := operations.Open(filepath.Join(directory, "operations.db"))
	if err != nil {
		log.Fatal(err)
	}
	defer journal.Close()
	inventory := source{}
	m := monitor.New(inventory, nil)
	if err = m.Poll(context.Background()); err != nil {
		log.Fatal(err)
	}
	s := dashboard.NewWithUpdates(m, updates.NewChecker(registry{}, 0), 1)
	s.SetActionSource(inventory)
	s.SetLogSource(inventory)
	s.SetDurableOperations(journal, "services", nil)
	if err = s.ConfigureAuthentication(store, ""); err != nil {
		log.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		log.Fatal(err)
	}
	go func() { _, _ = io.Copy(io.Discard, os.Stdin); _ = listener.Close() }()
	fmt.Printf("READY http://%s\n", listener.Addr())
	if err = http.Serve(listener, s); err != nil && !errors.Is(err, net.ErrClosed) {
		log.Print(err)
	}
}

package operations

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestReviewedNamespaceScopeAllowsOnlyAuthorizedNetworkChain(t *testing.T) {
	id := func(x string) string { return strings.Repeat(x, 64) }
	for _, scenario := range []string{"authorized", "outside consumer", "PID consumer", "IPC consumer"} {
		t.Run(scenario, func(t *testing.T) {
			rows := []map[string]string{{"Id": id("a"), "State": "running"}, {"Id": id("b"), "State": "running"}, {"Id": id("c"), "State": "running"}}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/containers/json" {
					json.NewEncoder(w).Encode(rows)
					return
				}
				ref := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/containers/"), "/json")
				mode := map[string]string{"NetworkMode": "default"}
				if ref == id("b") {
					mode["NetworkMode"] = "container:" + id("a")
				}
				if ref == id("c") {
					mode["NetworkMode"] = "container:" + id("b")
					if scenario == "PID consumer" {
						mode["PidMode"] = "container:" + id("a")
					}
					if scenario == "IPC consumer" {
						mode["IpcMode"] = "container:" + id("a")
					}
				}
				json.NewEncoder(w).Encode(map[string]any{"Id": ref, "HostConfig": mode, "State": map[string]bool{"Running": true}})
			}))
			defer server.Close()
			engine := NewEngine(server.URL, server.Client())
			allowed := map[string]string{id("b"): id("a"), id("c"): id("b")}
			if scenario == "outside consumer" {
				delete(allowed, id("c"))
			}
			err := engine.checkNamespaceScope(context.Background(), id("a"), allowed)
			if (err == nil) != (scenario == "authorized") {
				t.Fatalf("namespace result: %v", err)
			}
		})
	}
}

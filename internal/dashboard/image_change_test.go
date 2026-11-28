package dashboard

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"services/internal/groups"
	"services/internal/operations"
)

func TestImageChangeQueuesReviewedSourceWithoutCurrentDigest(t *testing.T) {
	old := "sha256:" + strings.Repeat("a", 64)
	local := "sha256:" + strings.Repeat("b", 64)
	c := groups.Container{ID: "id", Name: "hermes-dan", Project: "hermesdan", Service: "hermes-dan", State: "running", Image: "nousresearch/hermes-agent:latest", ImageID: old, LocalImageID: local, ComposeWorkingDir: "/project", ComposeConfigFiles: []string{"/project/compose.yaml"}, UpdateStatus: "unknown"}
	store, err := operations.Open(filepath.Join(t.TempDir(), "operations.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	s := New(fakeSource{containers: []groups.Container{c}}, 1)
	s.SetDurableOperations(store, "services", nil)
	get := httptest.NewRecorder()
	s.ServeHTTP(get, httptest.NewRequest("GET", "http://localhost/api/projects", nil))
	if !strings.Contains(get.Body.String(), `"imageChangeAvailable":true`) {
		t.Fatalf("missing capability: %s", get.Body)
	}
	for _, tt := range []struct {
		source, ref, run, image, origin, key string
		status                               int
	}{
		{"local", c.Image, old, local, "http://evil.example", "1", 403},
		{"local", "other:latest", old, local, "http://localhost", "1", 409},
		{"registry", c.Image, local, "", "http://localhost", "1", 409},
		{"local", c.Image, old, old, "http://localhost", "1", 409},
		{"registry", c.Image, old, "", "http://localhost", "1", 202},
		{"registry", c.Image, old, "", "http://localhost", "1", 202},
		{"local", c.Image, old, local, "http://localhost", "1", 409},
		{"local", c.Image, old, local, "http://localhost", "2", 409},
	} {
		b, _ := json.Marshal(map[string]string{"source": tt.source, "reference": tt.ref, "runningImageId": tt.run, "localImageId": tt.image})
		r := httptest.NewRequest("POST", "http://localhost/api/containers/id/image-change", strings.NewReader(string(b)))
		r.Header.Set("Origin", tt.origin)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Idempotency-Key", tt.key)
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != tt.status {
			t.Fatalf("%+v: got %d: %s", tt, w.Code, w.Body)
		}
		if w.Code == http.StatusAccepted {
			var op operations.Operation
			if err := json.Unmarshal(w.Body.Bytes(), &op); err != nil || op.Action != "change image" || op.Target != "id" {
				t.Fatalf("invalid result %s", w.Body)
			}
		}
	}
	ops, err := store.List()
	if err != nil || len(ops) != 1 || ops[0].ImageChange == nil || ops[0].ImageChange.Source != "registry" {
		t.Fatalf("operations: %+v %v", ops, err)
	}
	if _, err := store.Claim(); err != nil {
		t.Fatal(err)
	}
	if err := store.Finish(ops[0].ID, nil, false); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", "http://localhost/api/containers/id/image-change", strings.NewReader(`{"source":"local","reference":"`+c.Image+`","runningImageId":"`+old+`","localImageId":"`+local+`"}`))
	r.Header.Set("Origin", "http://localhost")
	r.Header.Set("Idempotency-Key", "3")
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	var op operations.Operation
	if w.Code != 202 || json.Unmarshal(w.Body.Bytes(), &op) != nil || op.ImageChange == nil || op.ImageChange.LocalImageID != local {
		t.Fatalf("local: %d %s", w.Code, w.Body)
	}
}

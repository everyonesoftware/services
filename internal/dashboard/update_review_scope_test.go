package dashboard

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"

	"services/internal/dockerapi"
	"services/internal/updates"
)

func TestProjectReviewScopesBothLiveDockerReads(t *testing.T) {
	digest := "sha256:" + strings.Repeat("a", 64)
	var mu sync.Mutex
	var calls []string
	engine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/version":
			_, _ = w.Write([]byte(`{"ApiVersion":"1.47"}`))
		case "/v1.47/containers/json":
			calls = append(calls, "list")
			var filters map[string][]string
			if err := json.Unmarshal([]byte(r.URL.Query().Get("filters")), &filters); err != nil || !reflect.DeepEqual(filters, map[string][]string{"label": {"com.docker.compose.project=games"}}) || r.URL.Query().Get("all") != "1" {
				t.Errorf("unscoped container listing: %s", r.URL.RawQuery)
			}
			// Even if the Engine returns an unrelated row, it must not be inspected.
			_, _ = w.Write([]byte(`[{"Id":"game","Names":["/game"],"Image":"ghcr.io/acme/app:latest","ImageID":"game-image","State":"running","Labels":{"com.docker.compose.project":"games","com.docker.compose.service":"app"}},{"Id":"other","Labels":{"com.docker.compose.project":"other"}}]`))
		case "/v1.47/images/json":
			_ = json.NewEncoder(w).Encode([]map[string]any{{"Id": "game-image", "RepoDigests": []string{"ghcr.io/acme/app@" + digest}}})
		case "/v1.47/containers/game/json":
			calls = append(calls, "inspect game")
			_, _ = w.Write([]byte(`{"State":{"Status":"running"}}`))
		default:
			t.Errorf("unexpected Docker request: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer engine.Close()
	source := dockerapi.New(engine.URL, engine.Client())
	s := NewWithUpdates(source, updates.NewChecker(&reconciliationRegistry{digest: digest}, 0), 1)
	s.SetActionSource(source)
	request := httptest.NewRequest(http.MethodPost, "http://localhost/api/projects/games/update-review", nil)
	request.Header.Set("Origin", "http://localhost")
	response := httptest.NewRecorder()
	s.ServeHTTP(response, request)
	mu.Lock()
	defer mu.Unlock()
	if response.Code != http.StatusOK || !reflect.DeepEqual(calls, []string{"list", "inspect game", "list", "inspect game"}) {
		t.Fatalf("review returned %d with Docker requests %v: %s", response.Code, calls, response.Body)
	}
}

package dockerapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"services/internal/groups"
)

func TestPinnedComposeReplacementRemainsManageable(t *testing.T) {
	id := strings.Repeat("a", 64)
	const tag = "example/web:current"
	const config = `E:/Docker/shop/compose.yaml,E:/Docker/shop/override.yaml`
	const dir = `E:/Docker/shop`
	for _, actual := range []struct{ files, image, wantFiles, wantImage string }{
		{"-", id, config, tag},
		{config, id, config, id}, // only stdin replacements use the preserved labels
		{"-", "example/other:latest", "-", "example/other:latest"},
	} {
		t.Run(actual.files+" "+actual.wantImage, func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var data any
				switch r.URL.Path {
				case "/version":
					data = map[string]string{"ApiVersion": "1.48"}
				case "/v1.48/containers/json":
					data = []containerSummary{{ID: "web", Names: []string{"/web"}, Image: "sha256:" + id, ImageID: "sha256:" + id, Labels: map[string]string{
						composeProjectLabel: "shop", composeServiceLabel: "web", composeConfigFilesLabel: actual.files, composeWorkingDirLabel: "/projects/shop",
						groups.PinnedComposeFilesLabel: config, groups.PinnedComposeImageLabel: tag, groups.PinnedComposeWorkingDirLabel: dir,
					}}}
				case "/v1.48/images/json":
					data = []imageSummary{{ID: "sha256:" + id, RepoDigests: []string{"example/web@sha256:running"}}, {ID: "sha256:other", RepoTags: []string{tag}}}
				case "/v1.48/containers/web/json":
					data = map[string]any{"Config": map[string]string{"Image": actual.image}}
				default:
					t.Errorf("unexpected request %s", r.URL.Path)
					http.NotFound(w, r)
					return
				}
				json.NewEncoder(w).Encode(data)
			}))
			defer s.Close()
			containers, err := New(s.URL, s.Client()).Containers()
			if err != nil || len(containers) != 1 {
				t.Fatalf("inventory = %v (%v)", containers, err)
			}
			got := containers[0]
			if got.Image != actual.wantImage || got.ComposeConfigFilesLabel != actual.wantFiles || got.ImageID != "sha256:"+id {
				t.Fatalf("wrong configured reference, running identity or project files: %+v", got)
			}
			if actual.wantImage == tag && (got.ComposeWorkingDir != dir || got.LocalImageID != "sha256:other" || len(got.RepoDigests) != 1 || got.RepoDigests[0] != "example/web@sha256:running") {
				t.Fatalf("lost original working directory or confused running image and local tag: %+v", got)
			}
		})
	}
}

package updates

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestMatchingGHCRTagsChecksPagesAndCurrentManifestPointers(t *testing.T) {
	const image = "ghcr.io/acme/games:latest"
	const path = "/v2/acme/games/"
	running := "sha256:" + strings.Repeat("a", 64)
	moved := "sha256:" + strings.Repeat("b", 64)
	for _, tc := range []struct {
		name     string
		badTag   bool
		badLink  bool
		want     []string
		complete bool
	}{
		{name: "two pages with moved latest", want: []string{"1.0.0", "stable"}, complete: true},
		{name: "unverified manifest is partial", badTag: true, want: []string{"1.0.0"}},
		{name: "cross-repository link is not followed", badLink: true, want: []string{"1.0.0"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/token":
					if r.Method != http.MethodGet || r.URL.Query().Get("scope") != "repository:acme/games:pull" {
						t.Error("unexpected token request")
					}
					fmt.Fprint(w, `{"token":"fixture-anonymous-pull"}`)
				case r.URL.Path == path+"tags/list" && r.Method == http.MethodGet:
					if r.Header.Get("Authorization") == "" {
						w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer realm="http://%s/token",service="ghcr.io"`, r.Host))
						w.WriteHeader(401)
						return
					}
					if r.URL.Query().Get("last") == "latest" {
						fmt.Fprint(w, `{"name":"acme/games","tags":["stable"]}`)
						return
					}
					link := path + `tags/list?n=128&last=latest`
					if tc.badLink {
						link = `/v2/other/repo/tags/list?n=128&last=latest`
					}
					w.Header().Set("Link", `<`+link+`>; rel="next"`)
					fmt.Fprint(w, `{"name":"acme/games","tags":["1.0.0","latest"]}`)
				case strings.HasPrefix(r.URL.Path, path+"manifests/") && r.Method == http.MethodHead:
					if r.Header.Get("Authorization") != "Bearer fixture-anonymous-pull" {
						t.Error("manifest request did not reuse repository pull token")
					}
					switch strings.TrimPrefix(r.URL.Path, path+"manifests/") {
					case "latest":
						w.Header().Set("Docker-Content-Digest", moved)
					case "1.0.0":
						w.Header().Set("Docker-Content-Digest", running)
					case "stable":
						if tc.badTag {
							w.WriteHeader(429)
							return
						}
						w.Header().Set("Docker-Content-Digest", running)
					default:
						t.Errorf("unexpected tag: %s", r.URL.Path)
					}
				default:
					t.Errorf("unexpected registry request: %s %s", r.Method, r.URL.Path)
					w.WriteHeader(404)
				}
			}))
			defer s.Close()
			c := newRegistryClient(s.Client(), map[string]string{"ghcr.io": s.URL})
			got, complete, err := c.MatchingGHCRTags(context.Background(), image, []string{running})
			if err != nil || complete != tc.complete || !slices.Equal(got, tc.want) {
				t.Fatalf("got %v, complete=%v, err=%v; want %v, complete=%v", got, complete, err, tc.want, tc.complete)
			}
		})
	}
}

func TestGHCRTagListContinuesFullPageWithoutLink(t *testing.T) {
	tags := make([]string, 128)
	for i := range tags {
		tags[i] = fmt.Sprintf("tag-%03d", i)
	}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		page := tags
		if last := r.URL.Query().Get("last"); last != "" {
			if last != "tag-127" {
				t.Errorf("unexpected cursor: %q", last)
			}
			page = []string{"tag-128"}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"name": "acme/games", "tags": page})
	}))
	defer s.Close()
	c := newRegistryClient(s.Client(), nil)
	ref, err := parseReference("ghcr.io/acme/games:latest")
	if err != nil {
		t.Fatal(err)
	}
	got, _, complete, err := c.ghcrTags(context.Background(), ref, s.URL, s.URL+"/v2/acme/games/tags/list")
	if err != nil || !complete || len(got) != 129 || got[128] != "tag-128" {
		t.Fatalf("got %d tags, complete=%v, err=%v; want 129 tags and a complete list", len(got), complete, err)
	}
}

func TestGHCRRepositoryDigestsOnlyUsesExactRepository(t *testing.T) {
	digest := "sha256:" + strings.Repeat("a", 64)
	other := "sha256:" + strings.Repeat("b", 64)
	repository, got := GHCRRepositoryDigests("GHCR.IO/acme/games:latest", []string{
		"ghcr.io/acme/other@" + other, "ghcr.io/acme/games@sha256:invalid",
		"ghcr.io/acme/games@" + digest, "ghcr.io/acme/games@" + digest,
	})
	if repository != "ghcr.io/acme/games" || !slices.Equal(got, []string{digest}) {
		t.Fatalf("got %q %v; want the canonical repository and its unique valid digest", repository, got)
	}
}

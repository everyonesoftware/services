package dashboard

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRetiredPublisherRoutes(t *testing.T) {
	server, store := securedServer(t)
	_, token, err := store.CreateKey("old publisher", []string{"publications:write"}, []string{"ghcr.io/acme/app"}, "")
	if err != nil {
		t.Fatal(err)
	}
	cookie := adminSession(t, server)
	for _, route := range []struct{ method, path string }{
		{http.MethodPost, "/api/images/published"},
		{http.MethodPost, "/api/publishers/callback"},
		{http.MethodGet, "/api/publishers"},
		{http.MethodPost, "/api/publishers/github/start"},
		{http.MethodPut, "/api/publishers/tailnet"},
	} {
		for _, credentials := range []struct {
			bearer string
			cookie *http.Cookie
		}{{}, {bearer: token}, {bearer: strings.Repeat("x", 40)}, {cookie: cookie}} {
			request := httptest.NewRequest(route.method, "http://localhost"+route.path, strings.NewReader(`{}`))
			if credentials.bearer != "" {
				request.Header.Set("Authorization", "Bearer "+credentials.bearer)
			}
			if credentials.cookie != nil {
				request.AddCookie(credentials.cookie)
				request.Header.Set("Origin", "http://localhost")
			}
			response := httptest.NewRecorder()
			server.ServeHTTP(response, request)
			if response.Code != http.StatusNotFound {
				t.Errorf("%s %s returned %d, want 404", route.method, route.path, response.Code)
			}
		}
	}
	keys, err := store.ListKeys()
	if err != nil || len(keys) != 1 || keys[0].LastUsedAt != "" {
		t.Fatalf("retired routes modified stored key metadata: %v %v", keys, err)
	}
	newKey := map[string]any{"name": "new publisher", "scopes": []string{"publications:write"}, "repositories": []string{"ghcr.io/acme/app"}}
	if w := authRequest(server, http.MethodPost, "/api/auth/keys", newKey, cookie, ""); w.Code != http.StatusBadRequest {
		t.Fatalf("creating a publisher credential returned %d, want 400", w.Code)
	}
}

package dashboard

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"services/internal/auth"
)

func TestSessionLifetimeAcrossCredentialChanges(t *testing.T) {
	path := filepath.Join(t.TempDir(), "auth.db")
	store, err := auth.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	s := New(nil, 1)
	const setupToken = "test-bootstrap-token-that-is-at-least-32-bytes"
	if err := s.ConfigureAuthentication(store, setupToken); err != nil {
		t.Fatal(err)
	}

	const lifetime = 48 * time.Hour
	readTimes := func(cookie *http.Cookie) (created, expires int64) {
		t.Helper()
		hash := sha256.Sum256([]byte(cookie.Value))
		if err := db.QueryRow("SELECT last_used_at, expires_at FROM sessions WHERE token_hash=?", hash[:]).Scan(&created, &expires); err != nil {
			t.Fatal(err)
		}
		return created, expires
	}
	setExpiry := func(cookie *http.Cookie, expires int64) {
		t.Helper()
		hash := sha256.Sum256([]byte(cookie.Value))
		if _, err := db.Exec("UPDATE sessions SET expires_at=? WHERE token_hash=?", expires, hash[:]); err != nil {
			t.Fatal(err)
		}
	}
	issue := func(endpoint, password string, status int, setup bool) *http.Cookie {
		t.Helper()
		body := map[string]string{"username": "admin", "password": password}
		if setup {
			body["setupToken"] = setupToken
		}
		before := time.Now().Unix()
		w := authRequest(s, "POST", endpoint, body, nil, "")
		if w.Code != status {
			t.Fatalf("%s status = %d, want %d", endpoint, w.Code, status)
		}
		cookies := w.Result().Cookies()
		if len(cookies) != 1 || cookies[0].Value == "" {
			t.Fatalf("%s must issue one nonempty session cookie", endpoint)
		}
		cookie := cookies[0]
		created, expires := readTimes(cookie)
		if created < before || created > time.Now().Unix() || expires-created != int64(lifetime/time.Second) {
			t.Errorf("%s stored lifetime = %s, want %s from issuance", endpoint, time.Duration(expires-created)*time.Second, lifetime)
		}
		if cookie.Expires.Unix() != expires || cookie.MaxAge <= 0 || int64(cookie.MaxAge) > expires-created || int64(cookie.MaxAge) < expires-time.Now().Unix() {
			t.Errorf("%s cookie expires at %s (Max-Age=%ds), stored deadline is %s", endpoint, cookie.Expires, cookie.MaxAge, time.Unix(expires, 0))
		}
		if cookie.Name != sessionCookieName || cookie.Path != "/" || cookie.Domain != "" || !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode || cookie.Secure {
			t.Errorf("%s changed session cookie scope or security attributes for HTTP loopback", endpoint)
		}
		return cookie
	}
	checkAccess := func(cookie *http.Cookie, status int) {
		t.Helper()
		w := authRequest(s, "GET", "/api/auth/me", nil, cookie, "")
		if w.Code != status || w.Header().Get("Set-Cookie") != "" {
			t.Fatalf("session read status = %d, want %d with no cookie refresh", w.Code, status)
		}
		if status == http.StatusOK {
			var response struct{ User auth.User }
			if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || response.User.Role != "admin" || response.User.Username != "admin" || response.User.ID == "" {
				t.Fatal("session read did not resolve the administrator identity")
			}
		}
	}
	clear := func(method, endpoint string, body any, cookie *http.Cookie) {
		t.Helper()
		w := authRequest(s, method, endpoint, body, cookie, "")
		cookies := w.Result().Cookies()
		if w.Code != http.StatusNoContent || len(cookies) != 1 {
			t.Fatalf("%s status = %d, want 204 with one deletion cookie", endpoint, w.Code)
		}
		c := cookies[0]
		if c.Name != sessionCookieName || c.Value != "" || c.Path != "/" || c.Domain != "" || c.MaxAge != -1 || c.Expires.Unix() != 1 || !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || c.Secure {
			t.Errorf("%s changed the logout cookie contract", endpoint)
		}
	}

	const original = "a sufficiently long password"
	const replacement = "a replacement long password"
	legacy := issue("/api/auth/setup", original, http.StatusCreated, true)
	created, _ := readTimes(legacy)
	legacyExpiry := created + int64(12*time.Hour/time.Second)
	setExpiry(legacy, legacyExpiry)

	current := issue("/api/auth/login", original, http.StatusOK, false)
	_, currentExpiry := readTimes(current)
	checkAccess(legacy, http.StatusOK)
	checkAccess(current, http.StatusOK)
	if _, got := readTimes(legacy); got != legacyExpiry {
		t.Error("login or authenticated reads extended a previously issued 12-hour session")
	}
	if _, got := readTimes(current); got != currentExpiry {
		t.Error("authenticated read extended a new session")
	}
	setExpiry(legacy, time.Now().Unix())
	checkAccess(legacy, http.StatusUnauthorized)

	other := issue("/api/auth/login", original, http.StatusOK, false)
	clear("PUT", "/api/auth/password", map[string]string{"password": replacement}, current)
	checkAccess(current, http.StatusUnauthorized)
	checkAccess(other, http.StatusUnauthorized)
	if w := authRequest(s, "POST", "/api/auth/login", map[string]string{"username": "admin", "password": original}, nil, ""); w.Code != http.StatusUnauthorized || w.Header().Get("Set-Cookie") != "" {
		t.Fatal("old password must not issue a session")
	}
	fresh := issue("/api/auth/login", replacement, http.StatusOK, false)
	checkAccess(fresh, http.StatusOK)
	clear("POST", "/api/auth/logout", nil, fresh)
	checkAccess(fresh, http.StatusUnauthorized)
}

package main

import (
	"encoding/json"
	"golang.org/x/crypto/bcrypt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	bolt "go.etcd.io/bbolt"
)

func TestDashboardReadOnlyMetadata(t *testing.T) {
	db, err := bolt.Open(filepath.Join(t.TempDir(), "audit.db"), 0600, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, outcome := range []string{"ok", "denied"} {
		entry, err := recordStart(db, "reader", "list-catalog")
		if err != nil {
			t.Fatal(err)
		}
		entry.setVaultRequestID("aabbccdd-1234-1234-1234-123456789012")
		if err := recordFinish(db, entry, outcome); err != nil {
			t.Fatal(err)
		}
	}
	b := &broker{db: db, config: config{
		Roles: map[string]roleConfig{"reader": {Operations: []string{"list-catalog"},
			VaultAppRole: &appRoleConfig{SecretIDFile: "/private-secret-marker"}}},
		Operations: map[string]operation{"list-catalog": {VaultPath: "private-vault-path", Postgres: &postgresOperation{SQL: "private-sql"}}},
	}}
	handler := b.dashboard(testDashboardAuth(t, "http://localhost"))
	session := loginDashboard(t, handler)
	for _, tc := range []struct {
		method, url string
		status      int
	}{
		{"GET", "http://localhost/api/overview", 200},
		{"GET", "http://untrusted.example/api/overview", 403},
		{"POST", "http://localhost/api/overview", 405},
		{"POST", "http://localhost/v1/call", 404},
	} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(tc.method, tc.url, nil)
		req.AddCookie(session)
		handler.ServeHTTP(w, req)
		if w.Code != tc.status {
			t.Fatalf("%s %s returned %d", tc.method, tc.url, w.Code)
		}
		if tc.status != 200 {
			continue
		}
		var view dashboardSnapshot
		if err := json.Unmarshal(w.Body.Bytes(), &view); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(w.Body.String(), "private-") || len(view.Events) != 2 ||
			view.Events[0].Outcome != "denied" || view.Operations[0].Kind != "PostgreSQL" {
			t.Fatal("dashboard returned incorrect metadata")
		}
	}
}

const testAdminPassword = "a-unique-demo-password"

func testDashboardAuth(t *testing.T, origin string) *dashboardAuth {
	t.Helper()
	hash, err := bcrypt.GenerateFromPassword([]byte(testAdminPassword), 12)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "admin.hash")
	if err := os.WriteFile(file, hash, 0600); err != nil {
		t.Fatal(err)
	}
	auth, err := newDashboardAuth(&dashboardAuthConfig{Origin: origin, AdminUsername: "admin", AdminPasswordHashFile: file})
	if err != nil {
		t.Fatal(err)
	}
	return auth
}

func loginDashboard(t *testing.T, handler http.Handler) *http.Cookie {
	t.Helper()
	values := url.Values{"username": {"admin"}, "password": {testAdminPassword}}
	req := httptest.NewRequest("POST", "http://localhost/auth/login", strings.NewReader(values.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "http://localhost")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	cookies := w.Result().Cookies()
	if w.Code != 303 || len(cookies) != 1 || !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteLaxMode {
		t.Fatalf("unexpected login response status %d", w.Code)
	}
	return cookies[0]
}

func TestDashboardSessionBoundary(t *testing.T) {
	b := &broker{}
	auth := testDashboardAuth(t, "http://localhost")
	handler := b.dashboard(auth)
	check := func(method, path, origin string, session *http.Cookie, want int) {
		t.Helper()
		req := httptest.NewRequest(method, "http://localhost"+path, nil)
		req.Header.Set("Origin", origin)
		if session != nil {
			req.AddCookie(session)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s %s: got %d, want %d", method, path, w.Code, want)
		}
	}
	check("GET", "/", "", nil, 303)
	check("GET", "/api/overview", "", nil, 401)
	check("GET", "/login", "", nil, 200)
	check("POST", "/auth/login", "https://untrusted.example", nil, 403)
	cookie := loginDashboard(t, handler)
	check("GET", "/api/overview", "", cookie, 200)
	check("POST", "/auth/logout", "https://untrusted.example", cookie, 403)
	check("POST", "/auth/logout", "http://localhost", cookie, 303)
	check("GET", "/api/overview", "", cookie, 401)
	cookie = loginDashboard(t, handler)
	auth.sessions[cookie.Value] = time.Now().Add(-time.Second)
	check("GET", "/api/overview", "", cookie, 401)
}

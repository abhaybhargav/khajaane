package main

import (
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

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
	handler := b.dashboard()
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
		handler.ServeHTTP(w, httptest.NewRequest(tc.method, tc.url, nil))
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

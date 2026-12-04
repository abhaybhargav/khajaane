package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	bolt "go.etcd.io/bbolt"
)

func TestBrokerCredentialBoundary(t *testing.T) {
	const secret = "test-secret-&-never-return"
	var redirected, logins atomic.Int32
	var expired atomic.Bool
	trap := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		redirected.Add(1)
	}))
	defer trap.Close()
	vault := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/auth/approle/login" {
			var body map[string]string
			if r.Method != http.MethodPost || r.Header.Get("X-Vault-Token") != "" ||
				json.NewDecoder(r.Body).Decode(&body) != nil || body["role_id"] != "test-role-id" {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			issued := "test-vault-token"
			if expired.Load() {
				if body["secret_id"] != "rotated-secret-id" {
					w.WriteHeader(http.StatusForbidden)
					return
				}
				issued = "fresh-vault-token"
			} else if body["secret_id"] != "test-secret-id" {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			logins.Add(1)
			fmt.Fprintf(w, `{"auth":{"client_token":%q,"lease_duration":300}}`, issued)
			return
		}
		expectedToken := "test-vault-token"
		if expired.Load() {
			expectedToken = "fresh-vault-token"
		}
		if r.URL.Path != "/v1/secret/data/service" || r.Header.Get("X-Vault-Token") != expectedToken {
			http.Error(w, "invalid test request", 403)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"data": map[string]string{"token": secret}}})
	}))
	defer vault.Close()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+secret || r.Header.Get("X-Vault-Token") != "" {
			http.Error(w, "invalid authentication", 401)
			return
		}
		w.Header().Set("Set-Cookie", "auth="+secret)
		switch r.URL.Path {
		case "/ok":
			_ = json.NewEncoder(w).Encode(map[string]string{"name": "example", "private": secret})
		case "/echo":
			_ = json.NewEncoder(w).Encode(map[string]any{"name": []any{map[string]string{secret: "reflected key"}}})
		case "/redirect":
			http.Redirect(w, r, trap.URL, 302)
		default:
			http.Error(w, secret, 500)
		}
	}))
	defer upstream.Close()
	dir := t.TempDir()
	auth := testAppRole(t, dir)
	dbPath := filepath.Join(dir, "audit.db")
	db, err := bolt.Open(dbPath, 0600, nil)
	if err != nil {
		t.Fatal(err)
	}
	b := &broker{
		config:   config{VaultAddress: vault.URL, Operations: make(map[string]operation)},
		upstream: externalClient(), vault: externalClient(), db: db, slots: make(chan struct{}, 32),
	}
	for _, id := range []string{"ok", "echo", "redirect", "error", "restricted"} {
		b.config.Operations[id] = operation{Method: "GET", URL: upstream.URL + "/" + id, AuthHeader: "Authorization", AuthPrefix: "Bearer ", VaultPath: "secret/data/service", VaultField: "token", ResponseFields: []string{"name"}}
	}

	request := func(id string, status int, expected string) {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "http://broker/v1/call", strings.NewReader(fmt.Sprintf(`{"operation":%q}`, id)))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		b.serve(w, r, "tester", auth, map[string]bool{"ok": true, "echo": true, "redirect": true, "error": true})
		if w.Code != status || !strings.Contains(w.Body.String(), expected) ||
			strings.Contains(w.Body.String(), secret) || w.Header().Get("Set-Cookie") != "" {
			t.Errorf("unexpected response for %s: status %d", id, w.Code)
		}
	}
	var group sync.WaitGroup
	for range 12 {
		group.Go(func() { request("ok", 200, `"name":"example"`) })
	}
	group.Wait()
	request("echo", 502, "upstream response blocked")
	request("redirect", 502, "upstream rejected")
	request("error", 502, "upstream rejected")
	request("unknown", 404, "unknown operation")
	request("restricted", 403, "operation not permitted")
	if redirected.Load() != 0 {
		t.Fatal("followed upstream redirect")
	}
	if logins.Load() != 1 {
		t.Fatalf("concurrent calls caused %d AppRole logins", logins.Load())
	}
	if err := os.WriteFile(auth.config.SecretIDFile, []byte("rotated-secret-id"), 0600); err != nil {
		t.Fatal(err)
	}
	expired.Store(true)
	request("ok", 502, "credential unavailable")
	request("ok", 200, `"name":"example"`)
	if logins.Load() != 2 {
		t.Fatalf("expected fresh AppRole login after rotation")
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db, err = bolt.Open(dbPath, 0600, &bolt.Options{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.View(func(tx *bolt.Tx) error {
		bucket := tx.Bucket(auditBucket)
		if bucket.Stats().KeyN != 19 {
			t.Errorf("expected 19 audit entries, got %d", bucket.Stats().KeyN)
		}
		return bucket.ForEach(func(_, data []byte) error {
			if strings.Contains(string(data), secret) || strings.Contains(string(data), "test-vault-token") {
				t.Error("sensitive data persisted")
			}
			var entry auditEntry
			if err := json.Unmarshal(data, &entry); err != nil {
				return err
			}
			if entry.Finished == nil || entry.Outcome == "pending" {
				t.Error("audit entry did not finish")
			}
			return nil
		})
	}); err != nil {
		t.Fatal(err)
	}
}

func TestPostgresLeaseCleanup(t *testing.T) {
	const requestID = "aabbccdd-1234-1234-1234-123456789012"
	for _, tc := range []struct {
		name         string
		revokeStatus int
		outcome      string
	}{
		{"revoked", http.StatusNoContent, "vault_error"},
		{"cleanup_failed", http.StatusForbidden, "revoke_failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var revoked atomic.Int32
			vault := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1/auth/approle/login" {
					fmt.Fprint(w, `{"auth":{"client_token":"role-token","lease_duration":300}}`)
					return
				}
				if r.Header.Get("X-Vault-Token") != "role-token" {
					w.WriteHeader(http.StatusForbidden)
					return
				}
				switch {
				case r.Method == http.MethodGet && r.URL.Path == "/v1/database/creds/demo":
					// An unusable lease still needs revocation.
					fmt.Fprintf(w, `{"request_id":%q,"lease_id":"database/creds/demo/leased","lease_duration":0,"data":{"username":"ephemeral","password":"ephemeral-password"}}`, requestID)
				case r.Method == http.MethodPut && r.URL.Path == "/v1/sys/leases/revoke/database/creds/demo/leased":
					revoked.Add(1)
					w.WriteHeader(tc.revokeStatus)
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer vault.Close()
			auth := testAppRole(t, t.TempDir())
			b := &broker{config: config{VaultAddress: vault.URL}, vault: externalClient()}
			defer b.vault.CloseIdleConnections()
			var entry auditEntry
			out, status, outcome := b.invokePostgres(t.Context(), operation{
				VaultPath: "database/creds/demo",
				Postgres:  &postgresOperation{},
			}, nil, auth, &entry)
			if status != http.StatusBadGateway || outcome != tc.outcome ||
				revoked.Load() != 1 || entry.VaultRequestID != requestID || strings.Contains(out.Error, "ephemeral") {
				t.Fatalf("unexpected lease handling: status %d, outcome %s, revocations %d", status, outcome, revoked.Load())
			}
		})
	}
}

func testAppRole(t *testing.T, dir string) *appRoleAuth {
	t.Helper()
	cfg := appRoleConfig{RoleIDFile: filepath.Join(dir, "role-id"), SecretIDFile: filepath.Join(dir, "secret-id")}
	if err := os.WriteFile(cfg.RoleIDFile, []byte("test-role-id"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg.SecretIDFile, []byte("test-secret-id"), 0600); err != nil {
		t.Fatal(err)
	}
	return &appRoleAuth{config: cfg}
}

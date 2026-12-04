package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/oauth2"
)

func TestDashboardOIDC(t *testing.T) {
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	b64 := base64.RawURLEncoding.EncodeToString
	var provider *httptest.Server
	var mu sync.Mutex
	var compactToken, pkce string
	provider = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		var result any
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			result = map[string]any{
				"issuer": provider.URL, "authorization_endpoint": provider.URL + "/authorize",
				"token_endpoint": provider.URL + "/token", "jwks_uri": provider.URL + "/keys",
				"id_token_signing_alg_values_supported": []string{"EdDSA"},
			}
		case "/keys":
			result = map[string]any{"keys": []any{map[string]string{"kty": "OKP", "crv": "Ed25519", "alg": "EdDSA", "kid": "test", "x": b64(pub)}}}
		case "/token":
			user, secret, ok := r.BasicAuth()
			if err := r.ParseForm(); err != nil || !ok || user != "test-client" || secret != "test-client-secret" ||
				r.Form.Get("code") != "test-code" || r.Form.Get("redirect_uri") != "https://localhost/auth/oidc/callback" {
				w.WriteHeader(400)
				return
			}
			mu.Lock()
			defer mu.Unlock()
			if oauth2.S256ChallengeFromVerifier(r.Form.Get("code_verifier")) != pkce {
				w.WriteHeader(400)
				return
			}
			result = map[string]string{"access_token": "test-access", "token_type": "Bearer", "id_token": compactToken}
		default:
			w.WriteHeader(404)
			return
		}
		_ = json.NewEncoder(w).Encode(result)
	}))
	defer provider.Close()

	auth := testDashboardAuth(t, "https://localhost")
	path := filepath.Join(t.TempDir(), "client-secret")
	if err := os.WriteFile(path, []byte("test-client-secret"), 0600); err != nil {
		t.Fatal(err)
	}
	auth.oidc, err = newDashboardOIDC(&dashboardOIDCConfig{
		Issuer: provider.URL, ClientID: "test-client", ClientSecretFile: path, AllowedSubjects: []string{"operator-id"},
	}, "https://localhost/auth/oidc/callback")
	if err != nil {
		t.Fatal(err)
	}
	auth.oidc.client = provider.Client()
	handler := (&broker{}).dashboard(auth)

	for _, test := range []struct {
		name, subject string
		wrongNonce    bool
		status        int
	}{
		{"allowed", "operator-id", false, 303},
		{"unknown subject", "someone-else", false, 403},
		{"invalid nonce", "operator-id", true, 401},
	} {
		t.Run(test.name, func(t *testing.T) {
			start := httptest.NewRecorder()
			handler.ServeHTTP(start, httptest.NewRequest("GET", "https://localhost/auth/oidc/start", nil))
			if start.Code != 303 {
				t.Fatalf("unexpected start status: %d", start.Code)
			}
			cookie := start.Result().Cookies()[0]
			if !cookie.Secure || !strings.HasPrefix(cookie.Name, "__Host-") {
				t.Fatal("OIDC cookie lacks secure host scope")
			}
			authURL, err := url.Parse(start.Header().Get("Location"))
			if err != nil {
				t.Fatal(err)
			}
			query := authURL.Query()
			if query.Get("code_challenge_method") != "S256" || query.Get("nonce") == "" || query.Get("state") != cookie.Value {
				t.Fatal("authorization request is missing PKCE, nonce, or state")
			}
			nonce := query.Get("nonce")
			if test.wrongNonce {
				nonce = "incorrect"
			}
			claims, err := json.Marshal(map[string]any{
				"iss": provider.URL, "aud": "test-client", "sub": test.subject,
				"exp": time.Now().Add(time.Minute).Unix(), "iat": time.Now().Unix(), "nonce": nonce,
			})
			if err != nil {
				t.Fatal(err)
			}
			unsigned := b64([]byte(`{"alg":"EdDSA","kid":"test","typ":"JWT"}`)) + "." + b64(claims)
			mu.Lock()
			compactToken = unsigned + "." + b64(ed25519.Sign(key, []byte(unsigned)))
			pkce = query.Get("code_challenge")
			mu.Unlock()
			callback := func(state string) *httptest.ResponseRecorder {
				req := httptest.NewRequest("GET", "https://localhost/auth/oidc/callback?code=test-code&state="+url.QueryEscape(state), nil)
				req.AddCookie(cookie)
				response := httptest.NewRecorder()
				handler.ServeHTTP(response, req)
				return response
			}
			if response := callback("wrong-state"); response.Code != 401 {
				t.Fatal("mismatched state was accepted")
			}
			response := callback(query.Get("state"))
			if response.Code != test.status {
				t.Fatalf("callback status %d, want %d", response.Code, test.status)
			}
			if retry := callback(query.Get("state")); retry.Code != 401 {
				t.Fatal("callback replay was accepted")
			}
			if test.status == 303 {
				api := httptest.NewRequest("GET", "https://localhost/api/overview", nil)
				api.AddCookie(response.Result().Cookies()[1])
				out := httptest.NewRecorder()
				handler.ServeHTTP(out, api)
				if out.Code != 200 {
					t.Fatal("SSO session could not access API")
				}
			}
		})
	}
}

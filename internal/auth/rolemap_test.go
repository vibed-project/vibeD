package auth

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/vibed-project/vibeD/internal/config"
	"github.com/vibed-project/vibeD/pkg/api"
)

// The static API-key role map must only apply to a request that authenticated
// with that key. An identity from another provider whose ID happens to equal
// "apikey-<name>" must not inherit the key's configured role.

func TestRoleMap_AppliesToStaticKeyRequest(t *testing.T) {
	cfg := config.AuthConfig{
		Enabled: true, Mode: "apikey",
		APIKeys: []config.APIKeyConf{{Key: "admin-secret", Name: "ops", Role: "admin"}},
	}
	srv := newIdentityTestServer(t, cfg, newCountingUserStore())
	defer srv.Close()

	if code, role := getWithToken(t, srv.URL, "admin-secret"); code != http.StatusOK || role != "admin" {
		t.Fatalf("static admin key: got %d %q, want 200 admin", code, role)
	}
}

func TestRoleMap_NotAppliedToOAuthForwardedUser(t *testing.T) {
	// The proxy secret is configured as an API key whose name/role would map
	// "apikey-ops" -> admin if the role map were keyed by user ID alone, and
	// the store still holds the "apikey-ops" admin record an earlier
	// apikey-mode run provisioned. A forwarded "apikey-ops" must get neither:
	// the reserved namespace is refused outright, as OIDC refuses a subject
	// that collides with a non-OIDC account.
	cfg := config.AuthConfig{
		Enabled: true, Mode: "oauth",
		APIKeys:        []config.APIKeyConf{{Key: "proxy-secret", Name: "ops", Role: "admin"}},
		TrustedProxies: []string{"127.0.0.0/8", "::1/128"},
	}
	st := newCountingUserStore()
	st.users["apikey-ops"] = &api.User{ID: "apikey-ops", Name: "ops", Role: "admin", Status: "active", Provider: "local"}
	st.users["alice"] = &api.User{ID: "alice", Name: "alice", Role: "admin", Status: "active"}
	srv := newIdentityTestServer(t, cfg, st)
	defer srv.Close()

	forward := func(user string) (int, string) {
		req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/apps", nil)
		req.Header.Set("Authorization", "Bearer proxy-secret")
		req.Header.Set("X-Forwarded-User", user)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("request: %v", err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(body)
	}

	if code, role := forward("apikey-ops"); code != http.StatusUnauthorized || role == "admin" {
		t.Errorf("oauth identity apikey-ops: got %d %q, want 401 (reserved API-key namespace)", code, role)
	}
	// Control: an ordinary forwarded user still resolves to its stored role.
	if code, role := forward("alice"); code != http.StatusOK || role != "admin" {
		t.Errorf("oauth identity alice: got %d %q, want 200 admin", code, role)
	}
}

func TestRoleMap_NotAppliedToOIDCSubject(t *testing.T) {
	idp := newFakeOIDCProvider(t)
	defer idp.Close()

	cfg := config.AuthConfig{
		Enabled: true, Mode: "oidc",
		// A static key is still configured (e.g. left over from apikey mode);
		// server.go builds the role map from it in every mode.
		APIKeys: []config.APIKeyConf{{Key: "unused", Name: "ops", Role: "admin"}},
		OIDC:    config.OIDCConfig{Issuer: idp.URL, Audience: "vibed"},
	}
	srv := newIdentityTestServer(t, cfg, newCountingUserStore())
	defer srv.Close()

	// A token whose subject collides with the static key's user ID and that
	// carries no admin role claim.
	token := idp.sign(t, map[string]any{"sub": "apikey-ops", "aud": "vibed"})
	if code, role := getWithToken(t, srv.URL, token); code != http.StatusOK || role != "user" {
		t.Errorf("oidc subject apikey-ops: got %d %q, want 200 user (static key role must not apply)", code, role)
	}

	// Control: the IdP's own admin role still works.
	admin := idp.sign(t, map[string]any{
		"sub": "alice", "aud": "vibed",
		"realm_access": map[string]any{"roles": []string{"vibed-admin"}},
	})
	if code, role := getWithToken(t, srv.URL, admin); code != http.StatusOK || role != "admin" {
		t.Errorf("oidc admin: got %d %q, want 200 admin", code, role)
	}
}

// fakeOIDCProvider is a minimal OIDC issuer (discovery + JWKS) that signs
// RS256 ID tokens, so the real oidc verifier can be exercised end to end.
type fakeOIDCProvider struct {
	*httptest.Server
	key *rsa.PrivateKey
}

func newFakeOIDCProvider(t *testing.T) *fakeOIDCProvider {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa key: %v", err)
	}
	p := &fakeOIDCProvider{key: key}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                                p.URL,
			"jwks_uri":                              p.URL + "/jwks",
			"authorization_endpoint":                p.URL + "/auth",
			"token_endpoint":                        p.URL + "/token",
			"id_token_signing_alg_values_supported": []string{"RS256"},
		})
	})
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, _ *http.Request) {
		b64 := base64.RawURLEncoding.EncodeToString
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]any{{
			"kty": "RSA", "alg": "RS256", "use": "sig", "kid": "k1",
			"n": b64(key.N.Bytes()),
			"e": b64(big.NewInt(int64(key.E)).Bytes()),
		}}})
	})
	p.Server = httptest.NewServer(mux)
	return p
}

func (p *fakeOIDCProvider) sign(t *testing.T, claims map[string]any) string {
	t.Helper()
	claims["iss"] = p.URL
	claims["iat"] = time.Now().Unix()
	claims["exp"] = time.Now().Add(time.Hour).Unix()
	enc := func(v any) string {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		return base64.RawURLEncoding.EncodeToString(b)
	}
	signing := enc(map[string]string{"alg": "RS256", "kid": "k1", "typ": "JWT"}) + "." + enc(claims)
	sum := sha256.Sum256([]byte(signing))
	sig, err := rsa.SignPKCS1v15(rand.Reader, p.key, crypto.SHA256, sum[:])
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	return signing + "." + base64.RawURLEncoding.EncodeToString(sig)
}

// TestAPIKeyProvision_DoesNotBlockOnInflightAttempt: while one request is stuck
// in user-store I/O provisioning a key, other requests with the same key must
// authenticate without waiting for it, so a slow or failing store does not
// serialize every request that carries the key.
func TestAPIKeyProvision_DoesNotBlockOnInflightAttempt(t *testing.T) {
	st := &blockingGetUserStore{countingUserStore: newCountingUserStore(), entered: make(chan struct{}), release: make(chan struct{})}
	verifier := staticKeyVerifier(st)

	first := make(chan error, 1)
	go func() {
		_, err := verifier(context.Background(), "static-secret", httptest.NewRequest(http.MethodGet, "/api/apps", nil))
		first <- err
	}()
	<-st.entered // the first request is now inside provisioning, holding the attempt

	second := make(chan error, 1)
	go func() {
		_, err := verifier(context.Background(), "static-secret", httptest.NewRequest(http.MethodGet, "/api/apps", nil))
		second <- err
	}()
	select {
	case err := <-second:
		if err != nil {
			t.Fatalf("second request: %v", err)
		}
	case <-time.After(5 * time.Second):
		close(st.release)
		t.Fatal("second request blocked behind the in-flight provisioning attempt")
	}

	close(st.release)
	if err := <-first; err != nil {
		t.Fatalf("first request: %v", err)
	}
	if u := st.snapshot("apikey-svc"); u == nil {
		t.Error("the in-flight attempt should still provision the record")
	}
}

// blockingGetUserStore blocks the first GetUser call until release is closed.
type blockingGetUserStore struct {
	*countingUserStore
	entered chan struct{}
	release chan struct{}
	blocked bool
}

func (s *blockingGetUserStore) GetUser(ctx context.Context, id string) (*api.User, error) {
	s.mu.Lock()
	first := !s.blocked
	s.blocked = true
	s.mu.Unlock()
	if first {
		close(s.entered)
		<-s.release
	}
	return s.countingUserStore.GetUser(ctx, id)
}

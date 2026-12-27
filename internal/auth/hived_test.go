package auth

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"aidanwoods.dev/go-paseto"
	mcpauth "github.com/modelcontextprotocol/go-sdk/auth"

	"github.com/vibed-project/vibeD/internal/config"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

// keeper signs tokens as a hiveD Keeper does (hiveD internal/identity).
type keeper struct {
	hive string
	sk   paseto.V4AsymmetricSecretKey
}

func newKeeper(hive string) keeper {
	return keeper{hive: hive, sk: paseto.NewV4AsymmetricSecretKey()}
}

func (k keeper) pub() string { return k.sk.Public().ExportHex() }
func (k keeper) kid() string { return hivedKeyID(k.sk.Public()) }

// token signs claims over a valid run token's: set a value to nil to drop it.
func (k keeper) token(t *testing.T, over map[string]any) string {
	t.Helper()
	now := time.Now().UTC()
	c := map[string]any{
		"iss": HivedIssuer, "sub": "run-1", "aud": "vibed",
		"iat": now.Format(time.RFC3339), "nbf": now.Format(time.RFC3339),
		"exp": now.Add(time.Hour).Format(time.RFC3339), "jti": "j1",
		"use": "run", "hive": k.hive, "colony": "c1", "agent": "a1", "agentVersion": "v1",
		"run": "run-1", "attempt": 1,
	}
	for key, v := range over {
		if v == nil {
			delete(c, key)
		} else {
			c[key] = v
		}
	}
	footer := `{"kid":"` + k.kid() + `"}`
	if f, ok := over["_footer"].(string); ok {
		footer = f
		delete(c, "_footer")
	}
	raw, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	tok, err := paseto.NewTokenFromClaimsJSON(raw, []byte(footer))
	if err != nil {
		t.Fatal(err)
	}
	return tok.V4Sign(k.sk, nil)
}

func verifierFor(t *testing.T, cfg config.HivedAuthConfig) *HivedVerifier {
	t.Helper()
	v, err := NewHivedVerifier(t.Context(), cfg, nil, quiet)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func trust(keepers ...keeper) config.HivedAuthConfig {
	var cfg config.HivedAuthConfig
	for _, k := range keepers {
		cfg.Hives = append(cfg.Hives, config.HivedHive{Name: k.hive, Keys: []string{k.pub()}})
	}
	return cfg
}

func TestHivedVerifiesRunAndOperatorTokens(t *testing.T) {
	k := newKeeper("prod")
	v := verifierFor(t, trust(k))

	p, exp, err := v.Verify(k.token(t, map[string]any{"onBehalfOf": "u-7", "onBehalfOfIss": "https://idp.example"}))
	if err != nil {
		t.Fatal(err)
	}
	want := HivePrincipal{Hive: "prod", Use: "run", Subject: "run-1", Colony: "c1", Agent: "a1", AgentVersion: "v1",
		Run: "run-1", Attempt: 1, OnBehalfOf: "u-7", OnBehalfOfIss: "https://idp.example"}
	if p != want || p.UserID() != "hived:prod" || time.Until(exp) < 50*time.Minute {
		t.Fatalf("got %+v (%s), exp %s", p, p.UserID(), exp)
	}

	p, _, err = v.Verify(k.token(t, map[string]any{"use": "operator", "run": nil, "attempt": nil, "colony": nil, "allColonies": true}))
	if err != nil || p.Use != "operator" || !p.AllColonies {
		t.Fatalf("operator: %+v %v", p, err)
	}
}

func TestHivedRefuses(t *testing.T) {
	k := newKeeper("prod")
	other := newKeeper("dev")
	v := verifierFor(t, trust(k, other))
	stranger := newKeeper("prod") // the same hive name, a key nobody trusts
	now := time.Now().UTC()
	at := func(d time.Duration) string { return now.Add(d).Format(time.RFC3339) }

	for name, tok := range map[string]string{
		"not a PASETO":         "v4.public.bm90IGEgdG9rZW4",
		"another PASETO kind":  strings.Replace(k.token(t, nil), "v4.public.", "v4.local.", 1),
		"wrong audience":       k.token(t, map[string]any{"aud": "routed"}),
		"no audience":          k.token(t, map[string]any{"aud": nil}),
		"audience list":        k.token(t, map[string]any{"aud": []string{"vibed", "routed"}}),
		"wrong issuer":         k.token(t, map[string]any{"iss": "mindd"}),
		"no issuer":            k.token(t, map[string]any{"iss": nil}),
		"expired":              k.token(t, map[string]any{"nbf": at(-2 * time.Hour), "exp": at(-2 * time.Minute)}),
		"no expiry":            k.token(t, map[string]any{"exp": nil}),
		"not yet valid":        k.token(t, map[string]any{"nbf": at(5 * time.Minute)}),
		"no not-before":        k.token(t, map[string]any{"nbf": nil}),
		"unknown kid":          stranger.token(t, nil),
		"no kid":               k.token(t, map[string]any{"_footer": `{}`}),
		"forged kid":           stranger.token(t, map[string]any{"_footer": `{"kid":"` + k.kid() + `"}`}),
		"other hive's key":     other.token(t, map[string]any{"hive": "prod"}),
		"bootstrap token":      k.token(t, map[string]any{"use": "bootstrap"}),
		"unknown use":          k.token(t, map[string]any{"use": "admin"}),
		"run without a run":    k.token(t, map[string]any{"run": nil}),
		"run without attempt":  k.token(t, map[string]any{"attempt": nil}),
		"run for all colonies": k.token(t, map[string]any{"allColonies": true}),
		"run with a bad name":  k.token(t, map[string]any{"run": "run/../x"}),
		"operator with a run":  k.token(t, map[string]any{"use": "operator"}),
		"operator, no colony":  k.token(t, map[string]any{"use": "operator", "run": nil, "attempt": nil, "colony": nil}),
		"no subject":           k.token(t, map[string]any{"sub": nil}),
		"run token for 2 days": k.token(t, map[string]any{"exp": at(48 * time.Hour)}),
		"operator for 8 days": k.token(t, map[string]any{"use": "operator", "run": nil, "attempt": nil,
			"exp": at(8 * 24 * time.Hour)}),
		"too large": k.token(t, map[string]any{"agent": strings.Repeat("a", 9000)}),
	} {
		if p, _, err := v.Verify(tok); !errors.Is(err, ErrHivedToken) {
			t.Errorf("%s: accepted as %+v (err %v)", name, p, err)
		} else {
			t.Logf("%-22s %v", name, err)
		}
	}

	// A tampered payload breaks the signature.
	tok := k.token(t, nil)
	b := []byte(tok)
	b[len("v4.public.")+5] ^= 1
	if _, _, err := v.Verify(string(b)); err == nil {
		t.Error("tampered token accepted")
	}
}

func TestHivedAllowsClockSkew(t *testing.T) {
	k := newKeeper("prod")
	v := verifierFor(t, trust(k))
	now := time.Now().UTC()
	at := func(d time.Duration) string { return now.Add(d).Format(time.RFC3339) }
	if _, _, err := v.Verify(k.token(t, map[string]any{"nbf": at(-time.Hour), "exp": at(-30 * time.Second)})); err != nil {
		t.Errorf("expired 30s ago: %v", err)
	}
	if _, _, err := v.Verify(k.token(t, map[string]any{"nbf": at(30 * time.Second)})); err != nil {
		t.Errorf("valid in 30s: %v", err)
	}
}

func TestHivedAudienceIsConfigurable(t *testing.T) {
	k := newKeeper("prod")
	cfg := trust(k)
	cfg.Audience = "vibed-eu"
	v := verifierFor(t, cfg)
	if _, _, err := v.Verify(k.token(t, nil)); err == nil {
		t.Error("aud vibed accepted by a verifier for vibed-eu")
	}
	if _, _, err := v.Verify(k.token(t, map[string]any{"aud": "vibed-eu"})); err != nil {
		t.Error(err)
	}
}

func TestHivedConfigErrors(t *testing.T) {
	k := newKeeper("prod")
	for name, cfg := range map[string]config.HivedAuthConfig{
		"bad key":           {Hives: []config.HivedHive{{Name: "prod", Keys: []string{"zz"}}}},
		"same key twice":    {Hives: []config.HivedHive{{Name: "prod", Keys: []string{k.pub()}}, {Name: "dev", Keys: []string{k.pub()}}}},
		"invalid hive name": {Hives: []config.HivedHive{{Name: "a/b", Keys: []string{k.pub()}}}},
	} {
		if _, err := NewHivedVerifier(t.Context(), cfg, nil, quiet); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// keySet serves a hive's key set the way the Keeper does.
type keySet struct {
	keys  atomic.Value // []map[string]string
	fail  atomic.Bool
	reads atomic.Int32
}

func (s *keySet) set(ks ...keeper) {
	var out []map[string]string
	for _, k := range ks {
		out = append(out, map[string]string{"kid": k.kid(), "public_key_hex": k.pub()})
	}
	s.keys.Store(out)
}

func (s *keySet) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	s.reads.Add(1)
	if s.fail.Load() {
		http.Error(w, "down", http.StatusServiceUnavailable)
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"keys": s.keys.Load()})
}

func TestHivedReadsAndRotatesTheKeySet(t *testing.T) {
	old, next := newKeeper("prod"), newKeeper("prod")
	ks := &keySet{}
	ks.set(old)
	srv := httptest.NewServer(ks)
	defer srv.Close()

	v := verifierFor(t, config.HivedAuthConfig{Hives: []config.HivedHive{{Name: "prod", KeysURL: srv.URL, KeysRefresh: 20 * time.Millisecond}}})
	if _, _, err := v.Verify(old.token(t, nil)); err != nil {
		t.Fatalf("key from the key set: %v", err)
	}
	if _, _, err := v.Verify(next.token(t, nil)); err == nil {
		t.Fatal("a key not yet published is accepted")
	}

	// Rotation: the Keeper publishes the new key next to the old one, then
	// drops the old one.
	ks.set(next, old)
	waitFor(t, func() bool { _, _, err := v.Verify(next.token(t, nil)); return err == nil })
	ks.set(next)
	waitFor(t, func() bool { _, _, err := v.Verify(old.token(t, nil)); return err != nil })

	// A Keeper that can't be reached keeps the keys read last.
	ks.fail.Store(true)
	n := ks.reads.Load()
	waitFor(t, func() bool { return ks.reads.Load() > n+1 })
	if _, _, err := v.Verify(next.token(t, nil)); err != nil {
		t.Fatalf("keys dropped while the Keeper was down: %v", err)
	}
}

func TestHivedRefusesABadKeySet(t *testing.T) {
	k, other := newKeeper("prod"), newKeeper("dev")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		// A kid that is not the key's own.
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{"kid": other.kid(), "public_key_hex": k.pub()}}})
	}))
	defer srv.Close()
	v := verifierFor(t, config.HivedAuthConfig{Hives: []config.HivedHive{{Name: "prod", KeysURL: srv.URL}}})
	if _, _, err := v.Verify(k.token(t, nil)); err == nil {
		t.Error("a key from a key set with a wrong kid is accepted")
	}

	// A key set that publishes a key configured for another hive.
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{"public_key_hex": other.pub()}}})
	}))
	defer srv2.Close()
	v = verifierFor(t, config.HivedAuthConfig{Hives: []config.HivedHive{
		{Name: "dev", Keys: []string{other.pub()}}, {Name: "prod", KeysURL: srv2.URL},
	}})
	if _, _, err := v.Verify(other.token(t, map[string]any{"hive": "prod"})); err == nil {
		t.Error("dev's key signs for prod")
	}
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatal("condition not reached")
}

func TestWithHivedRoutesTokens(t *testing.T) {
	k := newKeeper("prod")
	v := verifierFor(t, trust(k))
	var baseCalls int
	base := func(_ context.Context, token string, _ *http.Request) (*mcpauth.TokenInfo, error) {
		baseCalls++
		switch token {
		case "alice-key":
			return &mcpauth.TokenInfo{UserID: "alice"}, nil
		case "evil-key":
			return &mcpauth.TokenInfo{UserID: "hived:prod"}, nil
		}
		return nil, mcpauth.ErrInvalidToken
	}
	vf := withHived(v.TokenVerifier(), base)
	req := httptest.NewRequest(http.MethodGet, "/v1/jobs", nil)

	info, err := vf(t.Context(), k.token(t, nil), req)
	if err != nil || info.UserID != "hived:prod" || baseCalls != 0 {
		t.Fatalf("keeper token: %+v %v (base called %d)", info, err, baseCalls)
	}
	if info, err := vf(t.Context(), "alice-key", req); err != nil || info.UserID != "alice" {
		t.Fatalf("api key: %+v %v", info, err)
	}
	if _, err := vf(t.Context(), "evil-key", req); err == nil {
		t.Fatal("another provider acts as a hive")
	}
	if _, err := vf(t.Context(), k.token(t, map[string]any{"aud": "mindd"}), req); err == nil {
		t.Fatal("a refused Keeper token falls through to the base verifier")
	}
}

// buildWith returns the auth chain of a server with an API key for alice and,
// when hives is set, Keeper tokens, in front of a handler that reports who
// called.
func buildWith(t *testing.T, hived config.HivedAuthConfig) http.Handler {
	t.Helper()
	cfg := config.AuthConfig{Enabled: true, Mode: "apikey", Hived: hived,
		APIKeys: []config.APIKeyConf{{Key: "alice-key", Name: "alice"}}}
	mw, _, err := Build(cfg, nil, quiet)
	if err != nil {
		t.Fatal(err)
	}
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, hive := HivePrincipalFromContext(r.Context())
		_, _ = io.WriteString(w, UserIDFromContext(r.Context())+" "+RoleFromContext(r.Context())+" "+p.Run+" "+map[bool]string{true: "hive", false: "user"}[hive])
	})
	return mw(RoleMiddleware(map[string]string{"apikey-alice": "admin"}, nil)(inner))
}

func do(h http.Handler, method, path, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestBuildConfinesKeeperTokensToJobs(t *testing.T) {
	k := newKeeper("prod")
	h := buildWith(t, trust(k))
	tok := k.token(t, nil)

	for _, path := range []string{"/v1/jobs", "/v1/jobs/hived-1", "/v1/jobs/hived-1/logs"} {
		if rec := do(h, http.MethodGet, path, tok); rec.Code != http.StatusOK || rec.Body.String() != "hived:prod user run-1 hive" {
			t.Errorf("GET %s: %d %q", path, rec.Code, rec.Body.String())
		}
	}
	if rec := do(h, http.MethodGet, "/v1/capabilities", tok); rec.Code != http.StatusOK {
		t.Errorf("capabilities: %d", rec.Code)
	}
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/v1/apps"}, {http.MethodPost, "/v1/apps"}, {http.MethodGet, "/api/users"},
		{http.MethodPost, "/mcp"}, {http.MethodGet, "/v1/jobsx"}, {http.MethodPost, "/v1/capabilities"},
	} {
		if rec := do(h, tc.method, tc.path, tok); rec.Code != http.StatusForbidden {
			t.Errorf("%s %s with a Keeper token: %d, want 403", tc.method, tc.path, rec.Code)
		}
	}
	// API keys work as before, next to Keeper tokens.
	if rec := do(h, http.MethodGet, "/v1/apps", "alice-key"); rec.Code != http.StatusOK || rec.Body.String() != "apikey-alice admin  user" {
		t.Errorf("api key: %d %q", rec.Code, rec.Body.String())
	}
	if rec := do(h, http.MethodGet, "/v1/jobs", k.token(t, map[string]any{"aud": "steward"})); rec.Code != http.StatusUnauthorized {
		t.Errorf("token for another service: %d, want 401", rec.Code)
	}
}

// Without auth.hived, nothing changes: a Keeper token is just an unknown
// bearer token, and the hived: prefix means nothing.
func TestBuildWithoutHivedIsUnchanged(t *testing.T) {
	k := newKeeper("prod")
	h := buildWith(t, config.HivedAuthConfig{})
	if rec := do(h, http.MethodGet, "/v1/jobs", k.token(t, nil)); rec.Code != http.StatusUnauthorized {
		t.Errorf("Keeper token without auth.hived: %d, want 401", rec.Code)
	}
	if rec := do(h, http.MethodGet, "/v1/apps", "alice-key"); rec.Code != http.StatusOK || rec.Body.String() != "apikey-alice admin  user" {
		t.Errorf("api key: %d %q", rec.Code, rec.Body.String())
	}
}

func TestHivedMode(t *testing.T) {
	k := newKeeper("prod")
	cfg := config.AuthConfig{Enabled: true, Mode: "hived", Hived: trust(k)}
	mw, _, err := Build(cfg, nil, quiet)
	if err != nil {
		t.Fatal(err)
	}
	h := mw(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	if rec := do(h, http.MethodGet, "/v1/jobs", k.token(t, nil)); rec.Code != http.StatusOK {
		t.Errorf("Keeper token: %d", rec.Code)
	}
	if rec := do(h, http.MethodGet, "/v1/jobs", "anything-else"); rec.Code != http.StatusUnauthorized {
		t.Errorf("other token: %d, want 401", rec.Code)
	}
	if _, _, err := Build(config.AuthConfig{Enabled: true, Mode: "hived"}, nil, quiet); err == nil {
		t.Error("mode hived without hives builds")
	}
}

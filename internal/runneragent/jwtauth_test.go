package runneragent

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vibed-project/vibeD/internal/sandboxauth"
)

const (
	thisPod  = "4a38c793-0f49-4234-8e96-f401d3afe04f"
	otherPod = "10e2dc08-f5cd-4cbf-bc14-786c3dc5ec5c"
)

func testSigner(t *testing.T) *sandboxauth.Signer {
	t.Helper()
	_, k, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	s, err := sandboxauth.NewSigner(k)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func writePubKey(t *testing.T, dir, name string, s *sandboxauth.Signer) {
	t.Helper()
	b, err := sandboxauth.MarshalPublicKeyPEM(s.PublicKey())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func mint(t *testing.T, s *sandboxauth.Signer, aud, act string) string {
	t.Helper()
	tok, err := s.Mint(aud, act, 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

// newJWTAgent starts an agent in jwt mode for thisPod, reading keys from dir.
// It also configures a legacy Token, to prove that jwt mode ignores it.
func newJWTAgent(t *testing.T, dir string) *httptest.Server {
	t.Helper()
	j, err := NewJWTAuth(thisPod, dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	a := New(Config{Workdir: t.TempDir(), AppPort: 8080, StopGrace: time.Second, Token: "legacy-shared", Verifier: j})
	srv := httptest.NewServer(a.handler())
	t.Cleanup(srv.Close)
	t.Cleanup(func() { a.stopProcess() })
	return srv
}

func TestJWTAuth_PerEndpointActions(t *testing.T) {
	s := testSigner(t)
	dir := t.TempDir()
	writePubKey(t, dir, "current.pem", s)
	srv := newJWTAgent(t, dir)

	// Each endpoint accepts a token for its own action. (Inject/stop with an
	// empty body may answer 4xx for the payload, but never 401.)
	for _, ep := range []struct{ method, path, act string }{
		{http.MethodGet, PathStatus, sandboxauth.ActStatus},
		{http.MethodGet, PathLogs, sandboxauth.ActLogs},
		{http.MethodPost, PathStop, sandboxauth.ActStop},
		{http.MethodPost, PathInject, sandboxauth.ActInject},
	} {
		resp, _ := do(t, srv, ep.method, ep.path, mint(t, s, thisPod, ep.act), map[string]any{})
		if resp.StatusCode == http.StatusUnauthorized {
			t.Errorf("%s with a %q token: 401, want authorized", ep.path, ep.act)
		}
	}

	// A status token (what the readiness probe holds) cannot inject.
	resp, _ := do(t, srv, http.MethodPost, PathInject, mint(t, s, thisPod, sandboxauth.ActStatus), map[string]any{"command": []string{"sh"}})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("inject with a status token: %d, want 401", resp.StatusCode)
	}
}

// The GHSA-68h4 class: anything minted for another sandbox, or the old shared
// token, must not work here.
func TestJWTAuth_RejectsOtherSandboxAndSharedToken(t *testing.T) {
	s := testSigner(t)
	dir := t.TempDir()
	writePubKey(t, dir, "current.pem", s)
	srv := newJWTAgent(t, dir)

	cases := map[string]string{
		"token for another pod": mint(t, s, otherPod, sandboxauth.ActInject),
		"legacy shared token":   "legacy-shared",
		"no token":              "",
		"signed by a stranger":  mint(t, testSigner(t), thisPod, sandboxauth.ActInject),
	}
	for name, tok := range cases {
		resp, _ := do(t, srv, http.MethodPost, PathInject, tok, map[string]any{"command": []string{"sh"}})
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s: %d, want 401", name, resp.StatusCode)
		}
	}

	// A valid token works exactly once.
	tok := mint(t, s, thisPod, sandboxauth.ActStatus)
	if resp, _ := do(t, srv, http.MethodGet, PathStatus, tok, nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("first use: %d, want 200", resp.StatusCode)
	}
	if resp, _ := do(t, srv, http.MethodGet, PathStatus, tok, nil); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("replay: %d, want 401", resp.StatusCode)
	}

	// The unauthenticated probes stay open.
	if resp, _ := do(t, srv, http.MethodGet, PathHealthz, "", nil); resp.StatusCode != http.StatusOK {
		t.Errorf("healthz: %d, want 200", resp.StatusCode)
	}
}

func TestJWTAuth_NoKeysFailsClosed(t *testing.T) {
	srv := newJWTAgent(t, filepath.Join(t.TempDir(), "not-published-yet"))
	resp, body := do(t, srv, http.MethodGet, PathStatus, mint(t, testSigner(t), thisPod, sandboxauth.ActStatus), nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("no keys: %d, want 401", resp.StatusCode)
	}
	if !strings.Contains(string(body), "no verification keys") {
		t.Errorf("error should say why: %s", body)
	}
}

// Keys published after boot, or rotated in, are picked up on the next unknown
// kid, but disk is re-read at most once per keyReloadInterval.
func TestJWTAuth_ReloadOnUnknownKeyIsRateLimited(t *testing.T) {
	dir := t.TempDir()
	clock := time.Unix(1_800_000_000, 0)
	loads := 0
	j := newJWTAuth(sandboxauth.NewVerifier(thisPod), func() ([]ed25519.PublicKey, error) {
		loads++
		return sandboxauth.LoadPublicKeysDir(dir)
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	j.now = func() time.Time { return clock }
	j.lastReload = clock // the boot-time load happened "now" on the fake clock
	if loads != 1 {
		t.Fatalf("initial load count = %d, want 1", loads)
	}

	s := testSigner(t)
	writePubKey(t, dir, "current.pem", s)

	// Within the interval since boot: no reload, so still rejected.
	clock = clock.Add(5 * time.Second)
	if err := j.Verify(mint(t, s, thisPod, sandboxauth.ActStatus), sandboxauth.ActStatus); !errors.Is(err, sandboxauth.ErrNoKeys) {
		t.Fatalf("before interval: got %v, want ErrNoKeys", err)
	}
	if loads != 1 {
		t.Fatalf("reloaded within the rate-limit interval (%d loads)", loads)
	}

	// After the interval: one reload, then accepted.
	clock = clock.Add(keyReloadInterval)
	if err := j.Verify(mint(t, s, thisPod, sandboxauth.ActStatus), sandboxauth.ActStatus); err != nil {
		t.Fatalf("after publish + interval: %v", err)
	}
	if loads != 2 {
		t.Fatalf("load count = %d, want 2", loads)
	}

	// Rotation: a token from the next key triggers a reload once the interval
	// has passed again.
	next := testSigner(t)
	writePubKey(t, dir, "next.pem", next)
	clock = clock.Add(keyReloadInterval)
	if err := j.Verify(mint(t, next, thisPod, sandboxauth.ActStatus), sandboxauth.ActStatus); err != nil {
		t.Fatalf("rotated-in key: %v", err)
	}
	// The old key is still accepted while both are published.
	if err := j.Verify(mint(t, s, thisPod, sandboxauth.ActStatus), sandboxauth.ActStatus); err != nil {
		t.Fatalf("old key during overlap: %v", err)
	}

	// A broken key file keeps the previous keys instead of locking us out.
	if err := os.WriteFile(filepath.Join(dir, "next.pem"), []byte("-----BEGIN PRIVATE KEY-----\nAA==\n-----END PRIVATE KEY-----\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	clock = clock.Add(keyReloadInterval)
	if err := j.Verify(mint(t, testSigner(t), thisPod, sandboxauth.ActStatus), sandboxauth.ActStatus); !errors.Is(err, sandboxauth.ErrUnknownKey) {
		t.Fatalf("stranger key: got %v, want ErrUnknownKey", err)
	}
	if err := j.Verify(mint(t, s, thisPod, sandboxauth.ActStatus), sandboxauth.ActStatus); err != nil {
		t.Fatalf("previous keys dropped after a bad reload: %v", err)
	}
}

func TestNewJWTAuth_RequiresIdentity(t *testing.T) {
	if _, err := NewJWTAuth("", t.TempDir(), nil); err == nil {
		t.Fatal("jwt auth without a pod UID accepted")
	}
}

func TestBuildEnv_HidesPodIdentityAndKeyDir(t *testing.T) {
	t.Setenv("VIBED_POD_UID", thisPod)
	t.Setenv("VIBED_AGENT_AUTH", "jwt")
	t.Setenv("VIBED_AGENT_PUBKEYS_DIR", "/etc/vibed-agent/pubkeys")
	for _, kv := range buildEnv(nil, 8080) {
		if strings.HasPrefix(kv, "VIBED_") {
			t.Errorf("agent-private env leaked to the user process: %s", kv)
		}
	}
}

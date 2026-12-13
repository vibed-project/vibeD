package auth

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/vibed-project/vibeD/internal/config"
	"github.com/vibed-project/vibeD/internal/tarball"
)

func TestIsCapabilitySourcePath(t *testing.T) {
	const hex32 = "0123456789abcdef0123456789abcdef"
	cases := []struct {
		path string
		want bool
	}{
		{"/internal/sources/shop.v3." + hex32 + ".tar.gz", true},
		{"/internal/sources/my-app.v12." + hex32 + ".tar.gz", true},
		{"/internal/sources/shop.v3.tar.gz", false},                                  // pre-v0.6.0 name-derived key
		{"/internal/sources/shop.tar.gz", false},                                     // name-only key
		{"/internal/sources/shop.v3." + hex32[:31] + ".tar.gz", false},               // too little entropy
		{"/internal/sources/shop.v3.0123456789ABCDEF0123456789ABCDEF.tar.gz", false}, // not the minted form
		{"/internal/sources/../v1/apps.v1." + hex32 + ".tar.gz", false},
		{"/internal/sources/a/b.v1." + hex32 + ".tar.gz", false},
		{"/internal/sources/shop.v3." + hex32 + ".tar.gz/x", false},
		{"/v1/shop.v3." + hex32 + ".tar.gz", false},
	}
	for _, c := range cases {
		if got := IsCapabilitySourcePath(c.path); got != c.want {
			t.Errorf("IsCapabilitySourcePath(%q) = %v, want %v", c.path, got, c.want)
		}
	}
}

// TestSourceBlob_AgentPullWithAuthEnabled: with auth on and the served tarball
// backend, the in-sandbox agent (which sends no vibeD credential) must still be
// able to pull a blob addressed by its capability key, while a guessable
// legacy key and the rest of the API stay behind authentication.
func TestSourceBlob_AgentPullWithAuthEnabled(t *testing.T) {
	const capKey = "shop.v1.0123456789abcdef0123456789abcdef"
	const legacyKey = "shop.v1"
	dir := t.TempDir()
	for _, k := range []string{capKey, legacyKey} {
		if err := os.WriteFile(filepath.Join(dir, k+".tar.gz"), []byte("blob"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	blob, err := tarball.NewBlobHandler(config.TarballConfig{Backend: "served", Served: config.ServedTarballConfig{BasePath: dir}})
	if err != nil || blob == nil {
		t.Fatalf("NewBlobHandler: %v", err)
	}
	mux := http.NewServeMux()
	mux.Handle(tarball.BlobPathPrefix, blob)
	mux.HandleFunc("/v1/apps", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })

	cfg := config.AuthConfig{Enabled: true, Mode: "apikey", APIKeys: []config.APIKeyConf{{Key: "k", Name: "svc"}}}
	mw, _, err := Build(cfg, nil, discardLogger())
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	srv := httptest.NewServer(SkipAuthPaths(mw)(mux))
	defer srv.Close()

	get := func(path string) int {
		resp, err := http.Get(srv.URL + path) // no Authorization header, like the agent
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if code := get(tarball.BlobPathPrefix + capKey + ".tar.gz"); code != http.StatusOK {
		t.Errorf("agent pull of capability blob: got %d, want 200", code)
	}
	if code := get(tarball.BlobPathPrefix + legacyKey + ".tar.gz"); code != http.StatusUnauthorized {
		t.Errorf("unauthenticated pull of legacy key: got %d, want 401", code)
	}
	if code := get("/v1/apps"); code != http.StatusUnauthorized {
		t.Errorf("unauthenticated /v1/apps: got %d, want 401", code)
	}
}

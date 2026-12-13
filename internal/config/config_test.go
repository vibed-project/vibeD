package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestIdentityCacheTTL_Default: the identity cache defaults to 30s — the
// suspension/role-change propagation bound documented on the field.
func TestIdentityCacheTTL_Default(t *testing.T) {
	if got := Default().Auth.IdentityCacheTTL; got != 30*time.Second {
		t.Errorf("Default().Auth.IdentityCacheTTL = %v, want 30s", got)
	}
}

// TestIdentityCacheTTL_Load: the knob parses duration strings from yaml, an
// explicit zero disables caching, and an absent field keeps the default.
func TestIdentityCacheTTL_Load(t *testing.T) {
	load := func(t *testing.T, yaml string) *Config {
		t.Helper()
		path := filepath.Join(t.TempDir(), "vibed.yaml")
		if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
			t.Fatalf("write config: %v", err)
		}
		cfg, err := Load(path)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		return cfg
	}

	cfg := load(t, "auth:\n  identityCacheTTL: 5s\n")
	if cfg.Auth.IdentityCacheTTL != 5*time.Second {
		t.Errorf("explicit 5s: got %v", cfg.Auth.IdentityCacheTTL)
	}

	cfg = load(t, "auth:\n  identityCacheTTL: 0s\n")
	if cfg.Auth.IdentityCacheTTL != 0 {
		t.Errorf("explicit 0s (caching disabled): got %v", cfg.Auth.IdentityCacheTTL)
	}

	cfg = load(t, "auth: {}\n")
	if cfg.Auth.IdentityCacheTTL != 30*time.Second {
		t.Errorf("absent field should keep the 30s default: got %v", cfg.Auth.IdentityCacheTTL)
	}
}

// LoadTarball (vibed-controller's view of the server config) reads only
// storage.tarball: sections the controller cannot satisfy, such as auth that
// needs a secret only the server has, must not make it fail.
func TestLoadTarball(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vibed.yaml")
	data := `
auth:
  enabled: true
  mode: apikey
storage:
  tarball:
    backend: s3
    s3:
      endpoint: http://seaweedfs:8333
      bucket: sources
`
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := LoadTarball(path)
	if err != nil {
		t.Fatalf("LoadTarball: %v", err)
	}
	if got.Backend != "s3" || got.S3.Bucket != "sources" || got.S3.Endpoint != "http://seaweedfs:8333" {
		t.Fatalf("tarball config = %+v", got)
	}
	if got.S3.PresignTTL != "15m" {
		t.Errorf("PresignTTL = %q, want the 15m default", got.S3.PresignTTL)
	}
	if _, err := LoadTarball(filepath.Join(t.TempDir(), "missing.yaml")); err == nil {
		t.Error("a missing file must be an error")
	}
}

func TestLoadJobs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vibed.yaml")
	data := []byte("jobs:\n  enabled: true\n  allowedImages: [\"ghcr.io/acme/\"]\n  requireDigest: true\n  maxActiveDeadline: \"30m\"\n  maxResources: {cpu: \"2\", memory: \"1Gi\"}\n")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	j := cfg.Jobs
	if !j.Enabled || j.AllowedImages[0] != "ghcr.io/acme/" || !j.RequireDigest || j.MaxActiveDeadline != 30*time.Minute {
		t.Fatalf("jobs %+v", j)
	}
	// Unset fields keep their defaults.
	if j.MaxActivePerOwner != 20 || j.DefaultResources.CPU != "500m" || j.MaxResources.Memory != "1Gi" || j.MaxLogBytes != 10<<20 {
		t.Fatalf("defaults %+v", j)
	}
}

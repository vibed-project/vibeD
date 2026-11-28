package runneragent

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// The token must be gone from disk once the agent has read it: the user
// process runs as the same uid and would otherwise just cat it.
func TestLoadTokenFile_ReadsAndDeletes(t *testing.T) {
	p := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(p, []byte("s3cret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := LoadTokenFile(p)
	if err != nil {
		t.Fatalf("LoadTokenFile: %v", err)
	}
	if got != "s3cret" {
		t.Errorf("token = %q, want s3cret (trimmed)", got)
	}
	if _, err := os.Stat(p); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("token file still present after load (stat err=%v)", err)
	}
}

func TestLoadTokenFile_MissingIsEmpty(t *testing.T) {
	got, err := LoadTokenFile(filepath.Join(t.TempDir(), "absent"))
	if err != nil || got != "" {
		t.Fatalf("got (%q, %v), want (\"\", nil)", got, err)
	}
}

// If the file can't be deleted (e.g. someone pointed the agent straight at a
// read-only Secret mount), the agent must refuse to start rather than run with
// the token left readable.
func TestLoadTokenFile_UndeletableFailsClosed(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory write permissions")
	}
	dir := t.TempDir()
	p := filepath.Join(dir, "token")
	if err := os.WriteFile(p, []byte("s3cret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })

	if _, err := LoadTokenFile(p); err == nil {
		t.Fatal("LoadTokenFile succeeded although the token file could not be removed")
	}
}

func TestStageTokenFile(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	dst := filepath.Join(dir, "dst")
	if err := os.WriteFile(src, []byte("s3cret"), 0o440); err != nil {
		t.Fatal(err)
	}
	if err := StageTokenFile(src, dst); err != nil {
		t.Fatalf("StageTokenFile: %v", err)
	}
	b, err := os.ReadFile(dst)
	if err != nil || string(b) != "s3cret" {
		t.Fatalf("staged = (%q, %v)", b, err)
	}
	if fi, _ := os.Stat(dst); fi.Mode().Perm() != 0o600 {
		t.Errorf("staged mode = %v, want 0600", fi.Mode().Perm())
	}

	// Optional Secret absent: no error, nothing staged.
	dst2 := filepath.Join(dir, "dst2")
	if err := StageTokenFile(filepath.Join(dir, "absent"), dst2); err != nil {
		t.Fatalf("missing src: %v", err)
	}
	if _, err := os.Stat(dst2); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("dst created for a missing src")
	}
}

func TestHardenProcess(t *testing.T) {
	// Runs in a subprocess-free way: marking the test binary non-dumpable is
	// harmless. On Linux this exercises the real prctl.
	if err := HardenProcess(); err != nil {
		t.Fatalf("HardenProcess: %v", err)
	}
}

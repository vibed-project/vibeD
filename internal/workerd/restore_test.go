package workerd

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// The loader is a sidecar sharing an emptyDir with `workerd serve --watch`.
// When only the loader container restarts, the scripts survive; the new
// loader must restore them (same ports, same config) instead of rendering an
// empty config that makes workerd drop every worker.
func TestNewRestoresAppsAfterLoaderRestart(t *testing.T) {
	dir := t.TempDir()
	l1, err := New(Options{BaseDir: dir, PortBase: 9100})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	pa, _ := l1.Put("alpha", "export default {}")
	pb, _ := l1.Put("beta", "export default {}")
	pc, _ := l1.Put("gamma", "export default {}")
	if err := l1.Remove("beta"); err != nil { // leaves a hole at beta's port
		t.Fatalf("Remove: %v", err)
	}
	cfgBefore, _ := os.ReadFile(l1.ConfigPath())

	// Loader container restarts: a fresh process over the same volume.
	l2, err := New(Options{BaseDir: dir, PortBase: 9100})
	if err != nil {
		t.Fatalf("New after restart: %v", err)
	}
	if got := l2.Port("alpha"); got != pa {
		t.Errorf("alpha port after restart = %d, want %d", got, pa)
	}
	if got := l2.Port("gamma"); got != pc {
		t.Errorf("gamma port after restart = %d, want %d", got, pc)
	}
	if got := l2.Port("beta"); got != 0 {
		t.Errorf("removed app restored on port %d", got)
	}
	cfgAfter, _ := os.ReadFile(l2.ConfigPath())
	if string(cfgAfter) != string(cfgBefore) {
		t.Errorf("config changed across restart:\nbefore:\n%s\nafter:\n%s", cfgBefore, cfgAfter)
	}
	// A new app fills the freed slot instead of colliding with a restored one.
	if got, _ := l2.Put("delta", "export default {}"); got != pb {
		t.Errorf("new app port = %d, want reused slot %d", got, pb)
	}
	// Redeploying a restored app keeps its port.
	if got, _ := l2.Put("gamma", "export default { v: 2 }"); got != pc {
		t.Errorf("redeployed gamma port = %d, want %d", got, pc)
	}
}

// Leftovers that can't be restored are orphans nothing will ever remove (only
// Remove deleted scripts before); they must be cleaned up on start so they
// don't fill the 256Mi emptyDir. Live (restorable) apps are kept.
func TestNewRemovesOrphanedScripts(t *testing.T) {
	dir := t.TempDir()
	l1, err := New(Options{BaseDir: dir, PortBase: 9100})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := l1.Put("live", "export default {}"); err != nil {
		t.Fatalf("Put: %v", err)
	}
	livePort := l1.Port("live")

	scripts := filepath.Join(dir, "scripts")
	write := func(rel, content string) {
		t.Helper()
		p := filepath.Join(scripts, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("noport/worker.js", "x")   // pre-upgrade loader / crash before port was recorded
	write("noscript/port", "9101\n") // crash mid-deploy
	write("badport/worker.js", "x")
	write("badport/port", "not-a-number")
	write("outofrange/worker.js", "x")
	write("outofrange/port", "80")
	write("dupa/worker.js", "x") // two dirs claiming one port
	write("dupa/port", strconv.Itoa(livePort+5))
	write("dupb/worker.js", "x")
	write("dupb/port", strconv.Itoa(livePort+5))
	write("stray-file", "x") // not a dir

	l2, err := New(Options{BaseDir: dir, PortBase: 9100})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if got := l2.Port("live"); got != livePort {
		t.Errorf("live app port = %d, want %d", got, livePort)
	}
	if _, err := os.Stat(filepath.Join(scripts, "live", scriptFile)); err != nil {
		t.Errorf("live app's script was deleted: %v", err)
	}
	entries, _ := os.ReadDir(scripts)
	for _, e := range entries {
		if e.Name() != "live" {
			t.Errorf("orphan %q survived restart", e.Name())
		}
	}
	cfg, _ := os.ReadFile(l2.ConfigPath())
	if strings.Contains(string(cfg), "noport") || strings.Contains(string(cfg), "dup") {
		t.Errorf("orphan rendered into config:\n%s", cfg)
	}
}

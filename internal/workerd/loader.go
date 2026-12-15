// Package workerd implements the fast-lane loader for Cloudflare workerd.
//
// One workerd process per StatefulSet replica holds many isolates; the loader
// (a sidecar to that process) owns the set of deployed scripts. On each deploy
// it writes the user's worker script to disk, re-renders workerd's config
// (config.capnp), and signals workerd to reload — no microVM, no container
// build. This is the "fast" lane from refactor.md §5.6, used for classifier
// rule 3 (worker.js / worker.ts / wrangler.toml).
//
// The rendered config and the reload on change (workerd serve --watch) were
// checked against workerd 2026-12-14. The unit tests don't run workerd, so
// check changes to renderConfig against a real binary.
package workerd

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// scriptFile is the fixed name each app's worker module is written under,
// inside its own per-app directory. workerd's esModule embed references it.
const scriptFile = "worker.js"

// portFile records the socket port assigned to an app, next to its script.
// New reads it back so a loader restart keeps every app on the port the
// controller already published as the app's route target.
const portFile = "port"

// maxPorts bounds the port range restore accepts (portBase .. portBase+maxPorts-1).
const maxPorts = 10000

// Loader owns the on-disk scripts and the rendered workerd config for one
// workerd replica. Safe for concurrent use.
type Loader struct {
	// baseDir holds <baseDir>/scripts/<app>/worker.js and <baseDir>/config.capnp.
	baseDir string
	// compatDate is workerd's compatibilityDate applied to every worker.
	compatDate string

	// portBase is the first port assigned to an app socket; each app gets
	// portBase + its slot. Caddy routes <label>.domain -> replica:port.
	portBase int

	// reload is invoked after every config change so workerd picks it up.
	// Injectable so tests don't need a real workerd process.
	reload func() error

	mu    sync.Mutex
	apps  map[string]int // app id -> assigned port
	ports map[int]string // assigned port -> app id (for slot reuse)
}

// Options configures a Loader. ScriptsBaseDir is required.
type Options struct {
	BaseDir    string
	CompatDate string
	PortBase   int
	// Reload is called after each config render. Nil = no-op (tests / dry runs).
	Reload func() error
}

// New constructs a Loader and ensures its scripts dir exists.
func New(opts Options) (*Loader, error) {
	if opts.BaseDir == "" {
		return nil, fmt.Errorf("workerd: BaseDir is required")
	}
	if opts.CompatDate == "" {
		opts.CompatDate = "2024-01-01"
	}
	if opts.PortBase == 0 {
		opts.PortBase = 9100
	}
	if err := os.MkdirAll(filepath.Join(opts.BaseDir, "scripts"), 0o755); err != nil {
		return nil, fmt.Errorf("workerd: create scripts dir: %w", err)
	}
	reload := opts.Reload
	if reload == nil {
		reload = func() error { return nil }
	}
	l := &Loader{
		baseDir:    opts.BaseDir,
		compatDate: opts.CompatDate,
		portBase:   opts.PortBase,
		reload:     reload,
		apps:       map[string]int{},
		ports:      map[int]string{},
	}
	// Rebuild the app set from disk before rendering. The loader is a sidecar
	// sharing an emptyDir with `workerd serve --watch`: if only the loader
	// container restarts, the scripts are still there and workerd is still
	// serving them. Rendering an empty config here would make workerd drop
	// every worker; restoring keeps them up and on the same ports.
	if err := l.restoreLocked(); err != nil {
		return nil, err
	}
	// Render the config so `workerd serve` has a valid file to start from
	// (empty on a fresh pod). No reload — on a fresh pod workerd isn't up yet,
	// and after a loader-only restart the restored config is what workerd
	// already runs (--watch picks up the rewrite anyway).
	if err := l.renderLocked(); err != nil {
		return nil, err
	}
	return l, nil
}

// restoreLocked loads every app found under <baseDir>/scripts that has a
// script and a valid recorded port. Anything else in scripts/ is an orphan
// nothing can reach any more (a partial write from a crashed deploy, a dir
// from a loader version that didn't record ports, two dirs claiming the same
// port) and is deleted so it can't fill the shared emptyDir. Caller owns l
// exclusively (New).
func (l *Loader) restoreLocked() error {
	scriptsDir := filepath.Join(l.baseDir, "scripts")
	entries, err := os.ReadDir(scriptsDir)
	if err != nil {
		return fmt.Errorf("workerd: read scripts dir: %w", err)
	}
	found := map[string]int{} // id -> recorded port
	claims := map[int]int{}   // port -> number of dirs recording it
	var orphans []string
	for _, e := range entries {
		if port, ok := l.restorable(scriptsDir, e); ok {
			found[e.Name()] = port
			claims[port]++
		} else {
			orphans = append(orphans, e.Name())
		}
	}
	for id, port := range found {
		// A port recorded twice can't be trusted for either app: drop both
		// and let the controller's resync redeploy whichever is still live.
		if claims[port] > 1 {
			orphans = append(orphans, id)
			continue
		}
		l.apps[id] = port
		l.ports[port] = id
	}
	for _, id := range orphans {
		if err := os.RemoveAll(filepath.Join(scriptsDir, id)); err != nil {
			return fmt.Errorf("workerd: remove orphaned script %s: %w", id, err)
		}
	}
	return nil
}

// restorable reports whether scripts dir entry e is a complete app and
// returns its recorded port.
func (l *Loader) restorable(scriptsDir string, e os.DirEntry) (int, bool) {
	id := e.Name()
	if !e.IsDir() || !validID(id) {
		return 0, false
	}
	if fi, err := os.Stat(filepath.Join(scriptsDir, id, scriptFile)); err != nil || !fi.Mode().IsRegular() {
		return 0, false
	}
	raw, err := os.ReadFile(filepath.Join(scriptsDir, id, portFile))
	if err != nil {
		return 0, false
	}
	port, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || port < l.portBase || port >= l.portBase+maxPorts {
		return 0, false
	}
	return port, true
}

// Put writes (or replaces) the worker script for app id, re-renders the
// config, reloads workerd, and returns the port the app's socket listens on.
// Idempotent: re-Putting the same id keeps its port.
func (l *Loader) Put(id, script string) (int, error) {
	if id == "" {
		return 0, fmt.Errorf("workerd: app id is empty")
	}
	if !validID(id) {
		return 0, fmt.Errorf("workerd: invalid app id %q", id)
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	dir := filepath.Join(l.baseDir, "scripts", id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return 0, fmt.Errorf("workerd: mkdir %s: %w", dir, err)
	}
	if err := os.WriteFile(filepath.Join(dir, scriptFile), []byte(script), 0o644); err != nil {
		return 0, fmt.Errorf("workerd: write script: %w", err)
	}

	port, ok := l.apps[id]
	if !ok {
		port = l.assignPortLocked(id)
		// Record the port so a loader restart restores the app on it (see
		// restoreLocked). Written after the script so a crash in between
		// leaves a dir restore treats as an orphan, never a half app.
		if err := writeFileAtomic(filepath.Join(dir, portFile), []byte(strconv.Itoa(port)+"\n")); err != nil {
			delete(l.apps, id)
			delete(l.ports, port)
			return 0, fmt.Errorf("workerd: record port: %w", err)
		}
	}

	if err := l.renderLocked(); err != nil {
		return 0, err
	}
	if err := l.reload(); err != nil {
		return 0, fmt.Errorf("workerd: reload: %w", err)
	}
	return port, nil
}

// Remove deletes the app's script and socket, re-renders, and reloads. A
// missing app is not an error.
func (l *Loader) Remove(id string) error {
	// id reaches os.RemoveAll below via filepath.Join, so reject any value that
	// could escape baseDir/scripts (path separators or "..") before touching
	// the filesystem — the id arrives straight from the request path.
	if !validID(id) {
		return fmt.Errorf("workerd: invalid app id %q", id)
	}
	l.mu.Lock()
	defer l.mu.Unlock()

	if port, ok := l.apps[id]; ok {
		delete(l.apps, id)
		delete(l.ports, port)
	}
	if err := os.RemoveAll(filepath.Join(l.baseDir, "scripts", id)); err != nil {
		return fmt.Errorf("workerd: remove script: %w", err)
	}
	if err := l.renderLocked(); err != nil {
		return err
	}
	return l.reload()
}

// Port returns the assigned port for id, or 0 if not deployed.
func (l *Loader) Port(id string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.apps[id]
}

// ConfigPath is where the rendered config.capnp lives (workerd's -c arg).
func (l *Loader) ConfigPath() string {
	return filepath.Join(l.baseDir, "config.capnp")
}

// assignPortLocked picks the lowest free slot so removed apps' ports get
// reused — keeps the port range compact. Caller holds l.mu.
func (l *Loader) assignPortLocked(id string) int {
	for slot := 0; ; slot++ {
		port := l.portBase + slot
		if _, taken := l.ports[port]; !taken {
			l.apps[id] = port
			l.ports[port] = id
			return port
		}
	}
}

// renderLocked writes config.capnp from the current app set. Caller holds l.mu.
func (l *Loader) renderLocked() error {
	ids := make([]string, 0, len(l.apps))
	for id := range l.apps {
		ids = append(ids, id)
	}
	sort.Strings(ids) // deterministic output

	cfg := renderConfig(ids, l.apps, l.compatDate)
	if err := writeFileAtomic(l.ConfigPath(), []byte(cfg)); err != nil {
		return fmt.Errorf("workerd: write config: %w", err)
	}
	return nil
}

// writeFileAtomic writes data to path via a temp file and rename, so readers
// (workerd --watch, a restarting loader) never see a partial file.
func writeFileAtomic(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// renderConfig produces the config.capnp text for the given apps. Each app is
// a Worker service with an esModule loaded from its script file, bound to its
// own HTTP socket on the assigned port. Routing by hostname is handled
// upstream by vibed-router/Caddy, so each app just needs a reachable port.
//
// The idle service is always there: without any socket workerd exits, so a
// replica without apps would crash-loop and its pod never become Ready.
func renderConfig(ids []string, ports map[string]int, compatDate string) string {
	var b strings.Builder
	b.WriteString(`using Workerd = import "/workerd/workerd.capnp";` + "\n\n")

	// Workers are defined inline rather than as named constants: Cap'n Proto
	// rejects constant names with underscores or dashes, which app ids have.
	b.WriteString("const config :Workerd.Config = (\n")
	b.WriteString("  services = [\n")
	fmt.Fprintf(&b, "    (name = \"idle\", worker = (modules = [(name = \"idle.js\", esModule = %q)], compatibilityDate = %q)),\n",
		"export default { fetch() { return new Response(null, { status: 204 }) } }", compatDate)
	for _, id := range ids {
		fmt.Fprintf(&b, "    (name = %q, worker = (modules = [(name = %q, esModule = embed %q)], compatibilityDate = %q)),\n",
			svcName(id), scriptFile, filepath.Join("scripts", id, scriptFile), compatDate)
	}
	b.WriteString("  ],\n")
	b.WriteString("  sockets = [\n")
	b.WriteString("    (name = \"idle\", address = \"127.0.0.1:0\", http = (), service = \"idle\"),\n")
	for _, id := range ids {
		fmt.Fprintf(&b, "    (name = %q, address = \"*:%d\", http = (), service = %q),\n",
			"sock_"+goIdent(id), ports[id], svcName(id))
	}
	b.WriteString("  ],\n")
	b.WriteString(");\n")
	return b.String()
}

func svcName(id string) string { return "app_" + goIdent(id) }

// goIdent maps an app id to alphanumerics and underscores for service and
// socket names.
func goIdent(id string) string {
	out := make([]rune, 0, len(id))
	for _, r := range id {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			out = append(out, r)
		} else {
			out = append(out, '_')
		}
	}
	return string(out)
}

func validID(id string) bool {
	if id == "" || strings.Contains(id, "/") || strings.Contains(id, "..") {
		return false
	}
	return true
}

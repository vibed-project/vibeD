package authzen

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vibed-project/vibeD/internal/authz"
	"github.com/vibed-project/vibeD/internal/config"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

// fakePDP answers AuthZEN requests with decide and records them.
type fakePDP struct {
	decide func(Evaluation) Decision
	calls  atomic.Int32
	mu     sync.Mutex
	last   map[string]any
	auth   string
	paths  []string
}

func (f *fakePDP) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.calls.Add(1)
	body, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	f.auth = r.Header.Get("Authorization")
	f.paths = append(f.paths, r.URL.Path)
	_ = json.Unmarshal(body, &f.last)
	f.mu.Unlock()
	switch r.URL.Path {
	case evaluationPath:
		var ev Evaluation
		_ = json.Unmarshal(body, &ev)
		_ = json.NewEncoder(w).Encode(f.decide(ev))
	case evaluationsPath:
		var b struct {
			Evaluations []Evaluation `json:"evaluations"`
		}
		_ = json.Unmarshal(body, &b)
		out := struct {
			Evaluations []Decision `json:"evaluations"`
		}{}
		for _, ev := range b.Evaluations {
			out.Evaluations = append(out.Evaluations, f.decide(ev))
		}
		_ = json.NewEncoder(w).Encode(out)
	default:
		http.NotFound(w, r)
	}
}

func yes() *bool { v := true; return &v }
func no() *bool  { v := false; return &v }

// policy denies alice's deploys and everything on app "secret".
func policy(ev Evaluation) Decision {
	if ev.Subject.ID == "alice" && ev.Action.Name == "app.deploy" {
		return Decision{Decision: no(), Context: map[string]any{"reason_user": "deploys are frozen"}}
	}
	if ev.Resource.ID == "secret" {
		return Decision{Decision: no()}
	}
	return Decision{Decision: yes()}
}

func newPDP(t *testing.T, h http.Handler, mut ...func(*config.PDPConfig)) (*PDP, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	cfg := config.PDPConfig{URL: srv.URL + "/", Timeout: 200 * time.Millisecond, Token: "pdp-secret"}
	for _, m := range mut {
		m(&cfg)
	}
	p, err := New(cfg, quiet)
	if err != nil {
		t.Fatal(err)
	}
	return p, srv
}

func req(subject string, action authz.Action, id string) authz.Request {
	return authz.Request{Subject: subject, Role: "user", Action: action,
		Resource: authz.Resource{Kind: "app", ID: id, Owner: subject, Namespace: "vibed-apps"}}
}

func TestPDPDecides(t *testing.T) {
	f := &fakePDP{decide: policy}
	p, _ := newPDP(t, f)
	ctx := context.Background()

	if err := p.Authorize(ctx, req("alice", authz.ActionAppGet, "shop")); err != nil {
		t.Fatalf("allowed read: %v", err)
	}
	err := p.Authorize(ctx, req("alice", authz.ActionAppDeploy, "shop"))
	if !authz.IsDenied(err) || !strings.Contains(err.Error(), "deploys are frozen") {
		t.Fatalf("denied deploy: %v, want a denial with the PDP's reason", err)
	}
	if err := p.Authorize(ctx, req("bob", authz.ActionJobCreate, "secret")); !authz.IsDenied(err) {
		t.Fatalf("job.create on secret: %v", err)
	}

	// The request on the wire is AuthZEN's.
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.auth != "Bearer pdp-secret" {
		t.Errorf("Authorization %q", f.auth)
	}
	want := map[string]any{
		"subject":  map[string]any{"type": "user", "id": "bob", "properties": map[string]any{"role": "user"}},
		"action":   map[string]any{"name": "job.create"},
		"resource": map[string]any{"type": "app", "id": "secret", "properties": map[string]any{"owner": "bob", "namespace": "vibed-apps"}},
		"context":  map[string]any{"service": "vibed"},
	}
	got, _ := json.Marshal(f.last)
	exp, _ := json.Marshal(want)
	if string(got) != string(exp) {
		t.Errorf("request\n got %s\nwant %s", got, exp)
	}
	for _, path := range f.paths {
		if path != evaluationPath {
			t.Errorf("path %q", path)
		}
	}
}

// Other actions are the built-in rule's: the PDP isn't asked.
func TestPDPOnlyDecidesAppAndJobActions(t *testing.T) {
	f := &fakePDP{decide: func(Evaluation) Decision { return Decision{Decision: no()} }}
	p, _ := newPDP(t, f)
	for _, a := range []authz.Action{authz.ActionUserManage, authz.ActionAuditRead} {
		if err := p.Authorize(context.Background(), req("alice", a, "")); err != nil {
			t.Errorf("%s: %v", a, err)
		}
	}
	if f.calls.Load() != 0 {
		t.Errorf("PDP asked %d times", f.calls.Load())
	}
}

func TestPDPFailsClosed(t *testing.T) {
	ctx := context.Background()
	check := func(name string, p *PDP) {
		t.Helper()
		err := p.Authorize(ctx, req("alice", authz.ActionAppGet, "shop"))
		if !authz.IsDenied(err) || !strings.Contains(err.Error(), "did not answer") {
			t.Errorf("%s: %v, want a fail-closed denial", name, err)
		}
		if errs := p.AuthorizeBatch(ctx, []authz.Request{req("alice", authz.ActionAppGet, "a"), req("alice", authz.ActionAppGet, "b")}); !authz.IsDenied(errs[0]) || !authz.IsDenied(errs[1]) {
			t.Errorf("%s batch: %v", name, errs)
		}
	}

	down, srv := newPDP(t, &fakePDP{decide: policy})
	srv.Close()
	check("PDP down", down)

	slow, _ := newPDP(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(2 * time.Second):
		case <-r.Context().Done():
		}
	}))
	start := time.Now()
	check("PDP too slow", slow)
	if time.Since(start) > 1500*time.Millisecond {
		t.Errorf("waited %s for a 200ms timeout", time.Since(start))
	}

	for name, h := range map[string]http.HandlerFunc{
		"status 500":  func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "boom", 500) },
		"not JSON":    func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "<html>") },
		"no decision": func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{"evaluations":[{},{}]}`) },
		"short batch": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, `{"evaluations":[{"decision":true}]}`)
		},
		"string verdict": func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{"decision":"true"}`) },
	} {
		p, _ := newPDP(t, h)
		check(name, p)
	}
}

func TestPDPBatch(t *testing.T) {
	f := &fakePDP{decide: policy}
	p, _ := newPDP(t, f)
	errs := p.AuthorizeBatch(context.Background(), []authz.Request{
		req("bob", authz.ActionAppGet, "a"),
		req("bob", authz.ActionAppGet, "secret"),
		req("bob", authz.ActionUserManage, ""), // not the PDP's
		req("bob", authz.ActionAppGet, "c"),
	})
	if len(errs) != 4 || errs[0] != nil || !authz.IsDenied(errs[1]) || errs[2] != nil || errs[3] != nil {
		t.Fatalf("batch = %v", errs)
	}
	if f.calls.Load() != 1 || f.paths[0] != evaluationsPath {
		t.Fatalf("%d calls %v, want one batch evaluation", f.calls.Load(), f.paths)
	}
	if n := len(f.last["evaluations"].([]any)); n != 3 {
		t.Errorf("%d evaluations sent, want 3", n)
	}
}

func TestPDPCache(t *testing.T) {
	f := &fakePDP{decide: policy}
	p, _ := newPDP(t, f, func(c *config.PDPConfig) { c.CacheTTL = time.Minute })
	now := time.Now()
	p.now = func() time.Time { return now }
	ctx := context.Background()
	r := req("alice", authz.ActionAppDeploy, "shop")
	for range 3 {
		if err := p.Authorize(ctx, r); !authz.IsDenied(err) || !strings.Contains(err.Error(), "frozen") {
			t.Fatalf("cached denial: %v", err)
		}
	}
	if f.calls.Load() != 1 {
		t.Fatalf("%d PDP calls, want 1", f.calls.Load())
	}
	// The key is the whole request: another resource is asked.
	_ = p.Authorize(ctx, req("alice", authz.ActionAppDeploy, "other"))
	if f.calls.Load() != 2 {
		t.Fatalf("%d PDP calls, want 2", f.calls.Load())
	}
	// A batch uses the cache too.
	_ = p.AuthorizeBatch(ctx, []authz.Request{r})
	if f.calls.Load() != 2 {
		t.Fatalf("batch skipped the cache: %d calls", f.calls.Load())
	}
	// After the TTL the PDP is asked again: a revocation takes at most that.
	now = now.Add(2 * time.Minute)
	_ = p.Authorize(ctx, r)
	if f.calls.Load() != 3 {
		t.Fatalf("%d PDP calls after the TTL, want 3", f.calls.Load())
	}

	// Failures are not cached.
	var fail atomic.Bool
	fail.Store(true)
	g := &fakePDP{decide: policy}
	q, _ := newPDP(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail.Load() {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		g.ServeHTTP(w, r)
	}), func(c *config.PDPConfig) { c.CacheTTL = time.Minute })
	if err := q.Authorize(ctx, req("bob", authz.ActionAppGet, "a")); !authz.IsDenied(err) {
		t.Fatal("down PDP allowed")
	}
	fail.Store(false)
	if err := q.Authorize(ctx, req("bob", authz.ActionAppGet, "a")); err != nil {
		t.Fatalf("a failure was cached: %v", err)
	}
}

func TestPDPCacheIsBounded(t *testing.T) {
	f := &fakePDP{decide: policy}
	p, _ := newPDP(t, f, func(c *config.PDPConfig) { c.CacheTTL = time.Minute; c.CacheSize = 2 })
	for _, id := range []string{"a", "b", "c", "d"} {
		_ = p.Authorize(context.Background(), req("bob", authz.ActionAppGet, id))
	}
	if n := len(p.cache); n > 2 {
		t.Fatalf("cache holds %d, bound 2", n)
	}
}

func TestPDPIsANarrower(t *testing.T) {
	p, _ := newPDP(t, &fakePDP{decide: policy})
	if authz.Replaces(p) {
		t.Fatal("the PDP replaces the built-in checks")
	}
	if _, err := New(config.PDPConfig{}, quiet); err == nil {
		t.Fatal("New without a URL")
	}
}

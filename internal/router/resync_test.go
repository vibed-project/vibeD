package router

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/vibed-project/vibeD/internal/controller"
	vibedv1 "github.com/vibed-project/vibeD/pkg/vibedapi/v1alpha1"
)

// routedApp is a Ready app with a URL and RouteTarget, i.e. one that must
// have a route.
func routedApp(name, target string) *vibedv1.VibedApp {
	app := readyApp(name)
	app.Status = vibedv1.VibedAppStatus{
		Phase:       vibedv1.PhaseReady,
		URL:         "https://" + controller.AppLabel(app) + ".vibed.example.com",
		RouteTarget: target,
	}
	return app
}

func routeID(namespace, name string) string {
	return RoutePrefix + labelFromKey(namespace, name)
}

// newFakeClient builds a fake client holding apps with their status intact.
func newFakeClient(t *testing.T, apps ...*vibedv1.VibedApp) client.Client {
	t.Helper()
	s := newScheme(t)
	b := fake.NewClientBuilder().WithScheme(s).WithStatusSubresource(&vibedv1.VibedApp{})
	for _, a := range apps {
		b = b.WithObjects(a.DeepCopy())
	}
	c := b.Build()
	for _, a := range apps {
		live := &vibedv1.VibedApp{}
		if err := c.Get(context.Background(), types.NamespacedName{Name: a.Name, Namespace: a.Namespace}, live); err != nil {
			t.Fatalf("get %s: %v", a.Name, err)
		}
		live.Status = a.Status
		if err := c.Status().Update(context.Background(), live); err != nil {
			t.Fatalf("seed status %s: %v", a.Name, err)
		}
	}
	return c
}

func newResyncer(t *testing.T, fc *fakeCaddy, c client.Client) *Resyncer {
	t.Helper()
	srv := httptest.NewServer(fc.handler())
	t.Cleanup(srv.Close)
	return &Resyncer{Reconciler: &Reconciler{
		Client:  c,
		Scheme:  c.Scheme(),
		Caddy:   NewCaddyClient(srv.URL),
		AppPort: 8080,
	}}
}

func (f *fakeCaddy) snapshot() map[string]json.RawMessage {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make(map[string]json.RawMessage, len(f.routes))
	for k, v := range f.routes {
		out[k] = v
	}
	return out
}

func (f *fakeCaddy) wipe() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.routes = map[string]json.RawMessage{}
}

// Caddy starts with an empty route list and no --resume, so a restart drops
// every route. Nothing about the VibedApps changes, so the event-driven
// reconciler never fires again; the resync pass must put the routes back.
func TestResyncRestoresRoutesAfterCaddyRestart(t *testing.T) {
	a := routedApp("alpha", "alpha.vibed-apps.svc.cluster.local:8080")
	b := routedApp("beta", "beta.vibed-apps.svc.cluster.local:8080")
	pending := readyApp("pending") // no status: must stay unrouted
	fc := newFakeCaddy()
	rs := newResyncer(t, fc, newFakeClient(t, a, b, pending))
	ctx := context.Background()

	if err := rs.Resync(ctx); err != nil {
		t.Fatalf("Resync: %v", err)
	}
	fc.wipe() // Caddy restarted
	if err := rs.Resync(ctx); err != nil {
		t.Fatalf("Resync after restart: %v", err)
	}

	routes, err := rs.Reconciler.Caddy.ListRoutes(ctx)
	if err != nil {
		t.Fatalf("ListRoutes: %v", err)
	}
	got := map[string]Route{}
	for _, r := range routes {
		got[r.ID] = r
	}
	for _, app := range []*vibedv1.VibedApp{a, b} {
		id := routeID(app.Namespace, app.Name)
		want := Route{ID: id, Host: controller.AppLabel(app) + ".vibed.example.com", Upstream: app.Status.RouteTarget}
		if got[id] != want {
			t.Errorf("route %s = %+v, want %+v", id, got[id], want)
		}
	}
	if _, ok := got[routeID("default", "pending")]; ok {
		t.Error("non-Ready app must not get a route")
	}
	if len(got) != 2 {
		t.Errorf("routes = %v, want exactly 2", got)
	}
}

// A pass over a table that already matches must not write to Caddy: every
// admin write makes Caddy reload its config.
func TestResyncIsNoOpWhenInSync(t *testing.T) {
	fc := newFakeCaddy()
	rs := newResyncer(t, fc, newFakeClient(t, routedApp("alpha", "a:8080"), routedApp("beta", "b:8080")))
	ctx := context.Background()
	if err := rs.Resync(ctx); err != nil {
		t.Fatalf("Resync: %v", err)
	}
	fc.mu.Lock()
	writes := fc.patchHits + fc.postHits + fc.deleteHit
	fc.mu.Unlock()

	if err := rs.Resync(ctx); err != nil {
		t.Fatalf("Resync: %v", err)
	}
	fc.mu.Lock()
	defer fc.mu.Unlock()
	if after := fc.patchHits + fc.postHits + fc.deleteHit; after != writes {
		t.Errorf("in-sync pass wrote to Caddy: %d writes before, %d after", writes, after)
	}
}

// A route that drifted (e.g. hand-edited, or an update the router missed)
// is replaced with the desired upstream.
func TestResyncFixesDriftedRoute(t *testing.T) {
	app := routedApp("alpha", "alpha.svc:8080")
	id := routeID(app.Namespace, app.Name)
	fc := newFakeCaddy()
	stale, _ := routeJSON(Route{ID: id, Host: controller.AppLabel(app) + ".vibed.example.com", Upstream: "10.9.9.9:8080"})
	fc.routes[id] = stale
	rs := newResyncer(t, fc, newFakeClient(t, app))

	if err := rs.Resync(context.Background()); err != nil {
		t.Fatalf("Resync: %v", err)
	}
	routes, _ := rs.Reconciler.Caddy.ListRoutes(context.Background())
	if len(routes) != 1 || routes[0].Upstream != "alpha.svc:8080" {
		t.Errorf("routes = %+v, want one route to alpha.svc:8080", routes)
	}
}

// Pruning: routes of deleted apps and of apps that must not be routed go;
// routes vibeD doesn't own (foreign @id, or the prefix with the wrong shape)
// stay.
func TestResyncPrunesOnlyOwnedOrphans(t *testing.T) {
	live := routedApp("alpha", "alpha.svc:8080")
	stopped := readyApp("stopped")
	stopped.Status = vibedv1.VibedAppStatus{Phase: vibedv1.PhaseSuspended, URL: "https://x.vibed.example.com", RouteTarget: "s:8080"}

	deletedID := routeID("default", "deleted-while-router-was-down")
	stoppedID := routeID(stopped.Namespace, stopped.Name)
	foreign := map[string]bool{
		"manual-admin-route":         true,
		RoutePrefix + "custom":       true, // prefix but not a 12-char app label
		RoutePrefix + "ABCDEFGHIJKL": true,
	}

	fc := newFakeCaddy()
	for _, id := range []string{deletedID, stoppedID} {
		body, _ := routeJSON(Route{ID: id, Host: "h.example.com", Upstream: "u:1"})
		fc.routes[id] = body
	}
	for id := range foreign {
		fc.routes[id] = json.RawMessage(`{"@id":"` + id + `"}`)
	}
	rs := newResyncer(t, fc, newFakeClient(t, live, stopped))

	if err := rs.Resync(context.Background()); err != nil {
		t.Fatalf("Resync: %v", err)
	}
	got := fc.snapshot()
	if _, ok := got[deletedID]; ok {
		t.Error("route of a deleted app should be pruned")
	}
	if _, ok := got[stoppedID]; ok {
		t.Error("route of a suspended app should be dropped")
	}
	if _, ok := got[routeID(live.Namespace, live.Name)]; !ok {
		t.Error("live app's route missing")
	}
	for id := range foreign {
		if _, ok := got[id]; !ok {
			t.Errorf("foreign route %q was deleted; resync must only prune vibeD-owned ids", id)
		}
	}
}

// A replica whose cache lags must not prune a route another replica just
// created for an app it hasn't seen yet: prunes are confirmed uncached.
func TestResyncPruneConfirmsAgainstAPIServer(t *testing.T) {
	fresh := routedApp("fresh", "fresh.svc:8080")
	id := routeID(fresh.Namespace, fresh.Name)
	fc := newFakeCaddy()
	body, _ := routeJSON(Route{ID: id, Host: "h.example.com", Upstream: "fresh.svc:8080"})
	fc.routes[id] = body

	rs := newResyncer(t, fc, newFakeClient(t)) // stale cache: no apps
	rs.APIReader = newFakeClient(t, fresh)     // API server has the app

	if err := rs.Resync(context.Background()); err != nil {
		t.Fatalf("Resync: %v", err)
	}
	if _, ok := fc.snapshot()[id]; !ok {
		t.Error("route pruned although the API server still has its app")
	}
}

func TestResyncSurfacesCaddyListError(t *testing.T) {
	rs := &Resyncer{Reconciler: &Reconciler{
		Client: newFakeClient(t),
		Caddy:  NewCaddyClient("http://127.0.0.1:1"), // nothing listens
	}}
	if err := rs.Resync(context.Background()); err == nil {
		t.Error("expected an error when Caddy is unreachable")
	}
}

// Start runs a pass right away and keeps going on the ticker until the
// context ends.
func TestResyncerStartLoops(t *testing.T) {
	fc := newFakeCaddy()
	rs := newResyncer(t, fc, newFakeClient(t, routedApp("alpha", "a:8080")))
	rs.Interval = 10 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- rs.Start(ctx) }()

	id := routeID("default", "alpha")
	waitFor := func(what string, cond func() bool) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for !cond() {
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for %s", what)
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	waitFor("initial pass", func() bool { _, ok := fc.snapshot()[id]; return ok })
	fc.wipe()
	waitFor("route restored by a later tick", func() bool { _, ok := fc.snapshot()[id]; return ok })

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Start returned %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Start did not return after cancel")
	}
}

func TestOwnedRouteID(t *testing.T) {
	stub := &vibedv1.VibedApp{ObjectMeta: metav1.ObjectMeta{Namespace: "ns", Name: "n"}}
	for id, want := range map[string]bool{
		RoutePrefix + controller.AppLabel(stub): true,
		RoutePrefix + "0123456789uv":            true,
		RoutePrefix + "0123456789uw":            false, // w is outside base32hex
		RoutePrefix + "0123456789U0":            false,
		RoutePrefix + "short":                   false,
		RoutePrefix + "0123456789abc":           false,
		"vibed-app/0123456789ab":                false,
		"other":                                 false,
		"":                                      false,
	} {
		if got := OwnedRouteID(id); got != want {
			t.Errorf("OwnedRouteID(%q) = %v, want %v", id, got, want)
		}
	}
}

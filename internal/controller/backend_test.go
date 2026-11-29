package controller

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	vibedv1 "github.com/vibed-project/vibeD/pkg/vibedapi/v1alpha1"
)

// fakeBackend records which calls reached it so tests can prove an app was
// served by a plugin backend and not by the Reconciler's built-in fields.
type fakeBackend struct {
	mu        sync.Mutex
	calls     []string
	targets   []string
	finalized int
	finalErr  error
}

func (f *fakeBackend) rec(call string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call)
}

func (f *fakeBackend) called(call string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.calls {
		if c == call {
			return true
		}
	}
	return false
}

func (f *fakeBackend) EnsureClaim(_ context.Context, app *vibedv1.VibedApp) (bool, string, string, error) {
	f.rec("claim")
	return true, "fake-" + app.Name, "10.9.9.9", nil
}
func (f *fakeBackend) ReleaseClaim(context.Context, *vibedv1.VibedApp) error {
	f.rec("release")
	return nil
}
func (f *fakeBackend) IsReady(_ context.Context, target string) (bool, error) {
	f.rec("probe")
	f.mu.Lock()
	f.targets = append(f.targets, target)
	f.mu.Unlock()
	return true, nil
}
func (f *fakeBackend) Inject(context.Context, string, *vibedv1.VibedApp) (bool, error) {
	f.rec("inject")
	return true, nil
}
func (f *fakeBackend) EnsureService(_ context.Context, app *vibedv1.VibedApp) (string, error) {
	f.rec("service")
	return "fake-svc-" + app.Name + ":8080", nil
}

// targetingBackend also implements AgentTargeter.
type targetingBackend struct{ fakeBackend }

func (t *targetingBackend) AgentTarget(app *vibedv1.VibedApp) string {
	return "agent." + app.Name + ".tunnel:443"
}

// finalizingBackend also implements BackendFinalizerHook.
type finalizingBackend struct{ fakeBackend }

func (f *finalizingBackend) Finalize(context.Context, *vibedv1.VibedApp) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.finalized++
	return f.finalErr
}

// panicClaimer fails the test if the built-in path is used when a plugin
// backend should have served the app.
type panicClaimer struct{ t *testing.T }

func (p panicClaimer) EnsureClaim(context.Context, *vibedv1.VibedApp) (bool, string, string, error) {
	p.t.Fatal("built-in Claimer used; want plugin backend")
	return false, "", "", nil
}
func (p panicClaimer) ReleaseClaim(context.Context, *vibedv1.VibedApp) error {
	p.t.Fatal("built-in ReleaseClaim used; want plugin backend")
	return nil
}

func driveToReady(t *testing.T, r *Reconciler, app *vibedv1.VibedApp) *vibedv1.VibedApp {
	t.Helper()
	var got *vibedv1.VibedApp
	for i := 0; i < 6; i++ {
		got, _ = runOnce(t, r, app)
		if got.Status.Phase == vibedv1.PhaseReady {
			return got
		}
	}
	t.Fatalf("app did not reach Ready; phase=%q conditions=%+v", got.Status.Phase, got.Status.Conditions)
	return nil
}

func TestBackendDefaultIsAgentSandbox(t *testing.T) {
	app := validApp("default-backend")
	r := newReconciler(t, app)
	got := driveToReady(t, r, app)
	if got.Status.Backend != BackendAgentSandbox {
		t.Errorf("status.backend = %q, want %q", got.Status.Backend, BackendAgentSandbox)
	}
}

func TestBackendLaneMappingServesPlugin(t *testing.T) {
	app := validApp("mapped")
	fb := &fakeBackend{}
	r := newReconciler(t, app, func(r *Reconciler) {
		r.Claimer = panicClaimer{t}
		r.Backends = map[string]Backend{"fake": fb}
		r.LaneBackends = map[vibedv1.Lane]string{vibedv1.LaneGeneral: "fake"}
	})
	got := driveToReady(t, r, app)
	if got.Status.Backend != "fake" {
		t.Errorf("status.backend = %q, want fake", got.Status.Backend)
	}
	for _, c := range []string{"claim", "probe", "inject", "service"} {
		if !fb.called(c) {
			t.Errorf("plugin backend never got %q; calls=%v", c, fb.calls)
		}
	}
	if got.Status.RouteTarget != "fake-svc-mapped:8080" {
		t.Errorf("routeTarget = %q, want the plugin's service target", got.Status.RouteTarget)
	}
	// Default agent target is podIP:9000.
	if len(fb.targets) == 0 || fb.targets[0] != "10.9.9.9:9000" {
		t.Errorf("probe targets = %v, want 10.9.9.9:9000", fb.targets)
	}
}

func TestBackendOtherLaneUnaffected(t *testing.T) {
	app := validApp("fast-static")
	app.Spec.Runtime = vibedv1.Runtime{Lane: vibedv1.LaneFast, Template: "static-nginx"}
	r := newReconciler(t, app, func(r *Reconciler) {
		r.Backends = map[string]Backend{"fake": &fakeBackend{}}
		r.LaneBackends = map[vibedv1.Lane]string{vibedv1.LaneGeneral: "fake"}
	})
	got := driveToReady(t, r, app)
	if got.Status.Backend != BackendAgentSandbox {
		t.Errorf("fast lane app status.backend = %q, want %q", got.Status.Backend, BackendAgentSandbox)
	}
}

func TestBackendAnnotationOverride(t *testing.T) {
	app := validApp("canary")
	app.Annotations = map[string]string{AnnotationRuntimeBackend: "fake"}
	fb := &fakeBackend{}
	r := newReconciler(t, app, func(r *Reconciler) {
		r.Claimer = panicClaimer{t}
		r.Backends = map[string]Backend{"fake": fb}
	})
	got := driveToReady(t, r, app)
	if got.Status.Backend != "fake" {
		t.Errorf("status.backend = %q, want fake (from annotation)", got.Status.Backend)
	}
}

func TestBackendRecordedChoiceIsSticky(t *testing.T) {
	// An app already recorded on the built-in keeps it after the operator maps
	// the lane to a plugin.
	app := validApp("sticky")
	app.Status = vibedv1.VibedAppStatus{Phase: vibedv1.PhaseClaiming, Backend: BackendAgentSandbox}
	fb := &fakeBackend{}
	r := newReconciler(t, app, func(r *Reconciler) {
		r.Backends = map[string]Backend{"fake": fb}
		r.LaneBackends = map[vibedv1.Lane]string{vibedv1.LaneGeneral: "fake"}
	})
	got := driveToReady(t, r, app)
	if got.Status.Backend != BackendAgentSandbox {
		t.Errorf("status.backend = %q, want it to stay %q", got.Status.Backend, BackendAgentSandbox)
	}
	if len(fb.calls) > 0 {
		t.Errorf("plugin backend was called for an app recorded on the built-in: %v", fb.calls)
	}
}

func TestBackendUnavailableIsNotTerminal(t *testing.T) {
	app := validApp("missing")
	app.Annotations = map[string]string{AnnotationRuntimeBackend: "nope"}
	r := newReconciler(t, app)
	got, res := runOnce(t, r, app)
	if got.Status.Phase == vibedv1.PhaseFailed {
		t.Fatal("unknown backend must not fail the app terminally")
	}
	if res.RequeueAfter == 0 {
		t.Error("want a requeue so the app recovers once the backend is registered")
	}
	var found bool
	for _, c := range got.Status.Conditions {
		if c.Type == ConditionReady && c.Reason == ReasonBackendUnavailable {
			found = true
			if !strings.Contains(c.Message, `"nope"`) {
				t.Errorf("condition message %q should name the backend", c.Message)
			}
		}
	}
	if !found {
		t.Errorf("want Ready condition with reason %s; got %+v", ReasonBackendUnavailable, got.Status.Conditions)
	}
	if got.Status.Backend != "" {
		t.Errorf("status.backend = %q, want empty until the backend resolves", got.Status.Backend)
	}
}

func TestBackendAgentTargeter(t *testing.T) {
	app := validApp("tunneled")
	tb := &targetingBackend{}
	r := newReconciler(t, app, func(r *Reconciler) {
		r.Backends = map[string]Backend{"tun": tb}
		r.LaneBackends = map[vibedv1.Lane]string{vibedv1.LaneGeneral: "tun"}
	})
	driveToReady(t, r, app)
	if len(tb.targets) == 0 || tb.targets[0] != "agent.tunneled.tunnel:443" {
		t.Errorf("probe targets = %v, want the AgentTargeter address", tb.targets)
	}
}

func TestBackendSuspendUsesPlugin(t *testing.T) {
	app := validApp("sleepy")
	fb := &fakeBackend{}
	r := newReconciler(t, app, func(r *Reconciler) {
		r.Claimer = panicClaimer{t}
		r.Backends = map[string]Backend{"fake": fb}
		r.LaneBackends = map[vibedv1.Lane]string{vibedv1.LaneGeneral: "fake"}
	})
	driveToReady(t, r, app)

	live := &vibedv1.VibedApp{}
	key := types.NamespacedName{Name: app.Name, Namespace: app.Namespace}
	if err := r.Get(context.Background(), key, live); err != nil {
		t.Fatal(err)
	}
	live.Spec.Suspended = true
	if err := r.Update(context.Background(), live); err != nil {
		t.Fatal(err)
	}
	got, _ := runOnce(t, r, app)
	if got.Status.Phase != vibedv1.PhaseSuspended {
		t.Fatalf("phase = %q, want Suspended", got.Status.Phase)
	}
	if !fb.called("release") {
		t.Error("suspend did not release compute through the plugin backend")
	}
}

func TestBackendFinalizerHook(t *testing.T) {
	app := validApp("cleanup")
	fb := &finalizingBackend{}
	r := newReconciler(t, app, func(r *Reconciler) {
		r.Backends = map[string]Backend{"fin": fb}
		r.LaneBackends = map[vibedv1.Lane]string{vibedv1.LaneGeneral: "fin"}
	})
	got, _ := runOnce(t, r, app)
	if !controllerutil.ContainsFinalizer(got, BackendFinalizer) {
		t.Fatalf("want finalizer %q on an app served by a finalizing backend; got %v", BackendFinalizer, got.Finalizers)
	}
	if got.Status.Backend != "fin" {
		t.Fatalf("status.backend = %q, want fin (finalizer Update must not drop it)", got.Status.Backend)
	}

	// Delete: the hook fails first, so the app must stay.
	fb.finalErr = errors.New("actor still shutting down")
	if err := r.Delete(context.Background(), got); err != nil {
		t.Fatal(err)
	}
	key := reconcile.Request{NamespacedName: types.NamespacedName{Name: app.Name, Namespace: app.Namespace}}
	if _, err := r.Reconcile(context.Background(), key); err == nil {
		t.Fatal("want an error (and retry) while Finalize fails")
	}
	still := &vibedv1.VibedApp{}
	if err := r.Get(context.Background(), key.NamespacedName, still); err != nil {
		t.Fatalf("app vanished while its backend resources were not released: %v", err)
	}

	// Then it succeeds and the app goes away.
	fb.finalErr = nil
	if _, err := r.Reconcile(context.Background(), key); err != nil {
		t.Fatalf("reconcile after successful finalize: %v", err)
	}
	if err := r.Get(context.Background(), key.NamespacedName, &vibedv1.VibedApp{}); err == nil {
		t.Error("app still present after its backend finalized")
	}
	if fb.finalized != 2 {
		t.Errorf("Finalize called %d times, want 2", fb.finalized)
	}
}

func TestBuiltinBackendGetsNoFinalizer(t *testing.T) {
	app := validApp("plain")
	r := newReconciler(t, app)
	got, _ := runOnce(t, r, app)
	if controllerutil.ContainsFinalizer(got, BackendFinalizer) {
		t.Error("built-in backend apps must not get the plugin finalizer")
	}
}

func TestWorkerdRecordsBackend(t *testing.T) {
	app := validApp("worker")
	app.Spec.Runtime = vibedv1.Runtime{Lane: vibedv1.LaneFast, Template: WorkerdTemplate}
	r := newReconciler(t, app, func(r *Reconciler) {
		r.FastLane = stubFastLane{target: "workerd-0:9300"}
	})
	got, _ := runOnce(t, r, app)
	if got.Status.Backend != BackendWorkerd {
		t.Errorf("status.backend = %q, want %q", got.Status.Backend, BackendWorkerd)
	}
}

type stubFastLane struct{ target string }

func (s stubFastLane) Deploy(context.Context, *vibedv1.VibedApp) (string, error) {
	return s.target, nil
}
func (stubFastLane) Remove(context.Context, *vibedv1.VibedApp) error { return nil }

func TestParseLaneBackends(t *testing.T) {
	avail := map[string]Backend{"fake": &fakeBackend{}}
	got, err := ParseLaneBackends([]string{"general=fake", "fast=agent-sandbox"}, avail)
	if err != nil {
		t.Fatal(err)
	}
	if got[vibedv1.LaneGeneral] != "fake" || got[vibedv1.LaneFast] != BackendAgentSandbox {
		t.Errorf("got %v", got)
	}
	for _, bad := range [][]string{
		{"general"},         // no '='
		{"=fake"},           // no lane
		{"turbo=fake"},      // unknown lane
		{"general=missing"}, // not registered
		{"general=fake", "general=agent-sandbox"}, // mapped twice
	} {
		if _, err := ParseLaneBackends(bad, avail); err == nil {
			t.Errorf("ParseLaneBackends(%v): want error", bad)
		}
	}
}

func TestRegisterBackendRejectsBadNames(t *testing.T) {
	f := func(BackendDeps) (Backend, error) { return &fakeBackend{}, nil }
	for _, name := range []string{"", BackendAgentSandbox, BackendWorkerd, "a=b", "a/b"} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("RegisterBackend(%q): want panic", name)
				}
			}()
			RegisterBackend(name, f)
		}()
	}
}

func TestBuildBackendsRegistered(t *testing.T) {
	name := "test-built-" + metav1.Now().Format("150405.000000")
	RegisterBackend(name, func(d BackendDeps) (Backend, error) {
		if d.PoolNamespace != "pools" {
			t.Errorf("deps.PoolNamespace = %q", d.PoolNamespace)
		}
		return &fakeBackend{}, nil
	})
	t.Cleanup(func() {
		backendMu.Lock()
		delete(backendFactories, name)
		backendMu.Unlock()
	})
	got, err := BuildBackends(BackendDeps{PoolNamespace: "pools"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := got[name]; !ok {
		t.Errorf("BuildBackends missing %q: %v", name, keys(got))
	}
}

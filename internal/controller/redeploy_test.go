package controller

import (
	"context"
	"sync"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	vibedv1 "github.com/vibed-project/vibeD/pkg/vibedapi/v1alpha1"
)

// recordingInjector records the tarball ref of every inject and reports the
// user process running.
type recordingInjector struct {
	mu      sync.Mutex
	sources []string
}

func (ri *recordingInjector) Inject(_ context.Context, _ string, app *vibedv1.VibedApp) (bool, error) {
	ri.mu.Lock()
	defer ri.mu.Unlock()
	ri.sources = append(ri.sources, app.Spec.Source.TarballRef)
	return true, nil
}

func (ri *recordingInjector) got() []string {
	ri.mu.Lock()
	defer ri.mu.Unlock()
	return append([]string(nil), ri.sources...)
}

// genApp is validApp at generation 1, as the API server creates it (the fake
// client does not manage generation).
func genApp(app *vibedv1.VibedApp) *vibedv1.VibedApp {
	app.Generation = 1
	return app
}

// updateSpec applies mutate to the live object's spec and bumps generation,
// standing in for the API server.
func updateSpec(t *testing.T, r *Reconciler, app *vibedv1.VibedApp, mutate func(*vibedv1.VibedApp)) *vibedv1.VibedApp {
	t.Helper()
	live := &vibedv1.VibedApp{}
	key := types.NamespacedName{Name: app.Name, Namespace: app.Namespace}
	if err := r.Get(context.Background(), key, live); err != nil {
		t.Fatal(err)
	}
	before := live.Generation
	mutate(live)
	live.Generation = before + 1
	if err := r.Update(context.Background(), live); err != nil {
		t.Fatal(err)
	}
	if err := r.Get(context.Background(), key, live); err != nil {
		t.Fatal(err)
	}
	if live.Generation <= before {
		t.Fatalf("spec update did not bump generation (%d -> %d)", before, live.Generation)
	}
	return live
}

// TestReadyReinjectsOnRedeploy is the regression test for redeploys that were
// accepted but never delivered: a Ready app whose spec moved on (a new
// tarball for the next version, same pod) must be re-injected with the new
// source and come back Ready at the new generation.
func TestReadyReinjectsOnRedeploy(t *testing.T) {
	app := genApp(validApp("redeploy-ready"))
	inj := &recordingInjector{}
	r := newReconciler(t, app, func(r *Reconciler) { r.Injector = inj })

	got := reconcileUntil(t, r, app, "Ready at v1", func(a *vibedv1.VibedApp) bool {
		return a.Status.Phase == vibedv1.PhaseReady
	})
	if got.Status.ObservedGeneration != got.Generation {
		t.Fatalf("ObservedGeneration=%d want %d once Ready", got.Status.ObservedGeneration, got.Generation)
	}

	live := updateSpec(t, r, app, func(a *vibedv1.VibedApp) {
		a.Spec.Source.TarballRef = "s3://bucket/redeploy-ready-v2.tar.gz"
	})

	got, res := runOnce(t, r, app)
	if got.Status.Phase != vibedv1.PhaseStarting {
		t.Fatalf("phase=%q want Starting after a redeploy", got.Status.Phase)
	}
	if res.RequeueAfter == 0 {
		t.Error("expected a requeue to drive the re-inject")
	}

	got = reconcileUntil(t, r, app, "Ready at v2", func(a *vibedv1.VibedApp) bool {
		return a.Status.Phase == vibedv1.PhaseReady
	})
	if got.Status.ObservedGeneration != live.Generation {
		t.Errorf("ObservedGeneration=%d want %d after the redeploy", got.Status.ObservedGeneration, live.Generation)
	}
	src := inj.got()
	if len(src) != 2 || src[1] != "s3://bucket/redeploy-ready-v2.tar.gz" {
		t.Fatalf("injects=%v, want v1 then v2", src)
	}

	// Steady again: no third inject.
	if got, _ = runOnce(t, r, app); got.Status.Phase != vibedv1.PhaseReady {
		t.Fatalf("phase=%q want Ready", got.Status.Phase)
	}
	if n := len(inj.got()); n != 2 {
		t.Errorf("steady-state reconcile injected again (%d injects)", n)
	}
}

// TestReadyAdoptsUnrecordedGeneration: an app made Ready by a controller that
// did not record ObservedGeneration must not be restarted on upgrade; it
// adopts its current generation and stays Ready.
func TestReadyAdoptsUnrecordedGeneration(t *testing.T) {
	app := genApp(validApp("adopt"))
	app.Status = vibedv1.VibedAppStatus{
		Phase:      vibedv1.PhaseReady,
		URL:        "https://adopt.test.example.com",
		SandboxRef: "sb-1",
		PodIP:      "10.0.0.30",
	}
	inj := &recordingInjector{}
	r := newReconciler(t, app, func(r *Reconciler) {
		r.Injector = inj
		r.Claimer = stubClaimer{sandboxRef: "sb-1", podIP: "10.0.0.30"}
	})

	got, res := runOnce(t, r, app)
	if got.Status.Phase != vibedv1.PhaseReady {
		t.Fatalf("phase=%q want Ready", got.Status.Phase)
	}
	if res.RequeueAfter != 0 {
		t.Errorf("adoption should not requeue, got %v", res.RequeueAfter)
	}
	if got.Status.ObservedGeneration != got.Generation || got.Generation == 0 {
		t.Errorf("ObservedGeneration=%d want adopted generation %d", got.Status.ObservedGeneration, got.Generation)
	}
	if n := len(inj.got()); n != 0 {
		t.Errorf("adoption injected %d times, want 0", n)
	}
}

// TestFailedRetriesOnSpecChange: a failure is terminal only until the spec
// changes. A redeploy onto a template that now exists starts over.
func TestFailedRetriesOnSpecChange(t *testing.T) {
	app := genApp(validApp("retry"))
	app.Status.Phase = vibedv1.PhaseClaiming
	r := newReconciler(t, app, func(r *Reconciler) { r.Claimer = missingTemplateClaimer{} })

	got, _ := runOnce(t, r, app)
	if got.Status.Phase != vibedv1.PhaseFailed {
		t.Fatalf("phase=%q want Failed", got.Status.Phase)
	}
	// Unchanged spec: stays Failed.
	if got, _ = runOnce(t, r, app); got.Status.Phase != vibedv1.PhaseFailed {
		t.Fatalf("phase=%q want Failed without a spec change", got.Status.Phase)
	}

	updateSpec(t, r, app, func(a *vibedv1.VibedApp) { a.Spec.Runtime.Template = "python-3" })
	r.Claimer = DummyClaimer{}

	got, _ = runOnce(t, r, app)
	if got.Status.Phase != vibedv1.PhasePending {
		t.Fatalf("phase=%q want Pending after a spec change", got.Status.Phase)
	}
	got = reconcileUntil(t, r, app, "Ready after retry", func(a *vibedv1.VibedApp) bool {
		return a.Status.Phase == vibedv1.PhaseReady
	})
	if !hasConditionWithReason(got, ConditionReady, metav1.ConditionTrue, ReasonRunning) {
		t.Errorf("expected Ready=True/Running, got %+v", got.Status.Conditions)
	}
}

// TestFailedValidationRetriesOnFix: an invalid spec fixed by the user goes
// through the machine again instead of staying Failed.
func TestFailedValidationRetriesOnFix(t *testing.T) {
	app := genApp(validApp("fixme"))
	app.Spec.Source = vibedv1.Source{}
	r := newReconciler(t, app)

	if got, _ := runOnce(t, r, app); got.Status.Phase != vibedv1.PhaseFailed {
		t.Fatalf("phase=%q want Failed", got.Status.Phase)
	}
	updateSpec(t, r, app, func(a *vibedv1.VibedApp) {
		a.Spec.Source = vibedv1.Source{TarballRef: "s3://bucket/fixme.tar.gz"}
	})
	got := reconcileUntil(t, r, app, "Ready after fix", func(a *vibedv1.VibedApp) bool {
		return a.Status.Phase == vibedv1.PhaseReady
	})
	if got.Status.ObservedGeneration != got.Generation {
		t.Errorf("ObservedGeneration=%d want %d", got.Status.ObservedGeneration, got.Generation)
	}
}

// TestFastLaneRedeploysOnSpecChange: the workerd lane had the same gap; a
// Ready worker whose spec moved on is deployed again.
func TestFastLaneRedeploysOnSpecChange(t *testing.T) {
	app := genApp(workerdApp("worker-redeploy"))
	fl := &fakeFastLane{target: "vibed-workerd-0.vibed-workerd.vibed-system.svc:9137"}
	r := newReconciler(t, app, func(r *Reconciler) { r.FastLane = fl })

	got, _ := runOnce(t, r, app)
	if got.Status.Phase != vibedv1.PhaseReady || fl.deploys != 1 {
		t.Fatalf("phase=%q deploys=%d, want Ready after 1 deploy", got.Status.Phase, fl.deploys)
	}
	if _, _ = runOnce(t, r, app); fl.deploys != 1 {
		t.Fatalf("steady state redeployed (deploys=%d)", fl.deploys)
	}

	live := updateSpec(t, r, app, func(a *vibedv1.VibedApp) {
		a.Spec.Source.TarballRef = "s3://bucket/worker-redeploy-v2.tar.gz"
	})
	got, _ = runOnce(t, r, app)
	if fl.deploys != 2 {
		t.Errorf("deploys=%d want 2 after a spec change", fl.deploys)
	}
	if got.Status.Phase != vibedv1.PhaseReady || got.Status.ObservedGeneration != live.Generation {
		t.Errorf("phase=%q ObservedGeneration=%d, want Ready at %d", got.Status.Phase, got.Status.ObservedGeneration, live.Generation)
	}
}

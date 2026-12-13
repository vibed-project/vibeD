package controller

import (
	"context"
	"errors"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	vibedv1 "github.com/vibed-project/vibeD/pkg/vibedapi/v1alpha1"
)

// fakeFastLane records deploys and returns a fixed target (or an error).
type fakeFastLane struct {
	target  string
	err     error
	deploys int
	removes int
}

func (f *fakeFastLane) Deploy(_ context.Context, _ *vibedv1.VibedApp) (string, error) {
	f.deploys++
	return f.target, f.err
}

func (f *fakeFastLane) Remove(_ context.Context, _ *vibedv1.VibedApp) error {
	f.removes++
	return nil
}

func workerdApp(name string) *vibedv1.VibedApp {
	return &vibedv1.VibedApp{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default", UID: types.UID("uid-" + name)},
		Spec: vibedv1.VibedAppSpec{
			Owner:   "alice@example.com",
			Source:  vibedv1.Source{TarballRef: "s3://bucket/" + name + ".tar.gz"},
			Runtime: vibedv1.Runtime{Lane: vibedv1.LaneFast, Template: "workerd"},
		},
	}
}

func TestFastLaneDeployReachesReady(t *testing.T) {
	app := workerdApp("worker-app")
	fl := &fakeFastLane{target: "vibed-workerd-1.vibed-workerd.vibed-system.svc:9137"}
	r := newReconciler(t, app, func(r *Reconciler) { r.FastLane = fl })

	got, res := runOnce(t, r, app)

	if got.Status.Phase != vibedv1.PhaseReady {
		t.Fatalf("phase = %q, want Ready", got.Status.Phase)
	}
	if fl.deploys != 1 {
		t.Errorf("deploys = %d, want 1", fl.deploys)
	}
	// RouteTarget carries the full host:port for fast-lane routing; there's
	// no Sandbox pod, so PodIP stays empty.
	if got.Status.RouteTarget != fl.target {
		t.Errorf("RouteTarget = %q, want %q", got.Status.RouteTarget, fl.target)
	}
	if got.Status.PodIP != "" {
		t.Errorf("PodIP = %q, want empty for fast lane", got.Status.PodIP)
	}
	if got.Status.URL == "" {
		t.Error("expected a URL once Ready")
	}
	if got.Status.LastDeployedAt == nil {
		t.Error("expected LastDeployedAt set")
	}
	if res.RequeueAfter != 0 {
		t.Errorf("Ready fast-lane app should not requeue, got %v", res.RequeueAfter)
	}
}

func TestFastLaneDeployErrorRequeues(t *testing.T) {
	app := workerdApp("flaky")
	fl := &fakeFastLane{err: errors.New("loader unreachable")}
	r := newReconciler(t, app, func(r *Reconciler) { r.FastLane = fl })

	got, res := runOnce(t, r, app)

	if got.Status.Phase == vibedv1.PhaseReady {
		t.Error("should not be Ready when the loader deploy fails")
	}
	if res.RequeueAfter == 0 {
		t.Error("expected requeue after a fast-lane deploy failure")
	}
	if !hasConditionWithReason(got, ConditionReady, metav1.ConditionFalse, ReasonClaimFailed) {
		t.Errorf("expected Ready=False on deploy failure, conditions=%+v", got.Status.Conditions)
	}
}

func TestFastLaneSteadyStateIsNoOp(t *testing.T) {
	app := workerdApp("steady")
	app.Status.Phase = vibedv1.PhaseReady
	app.Status.URL = "https://x.vibed.example.com"
	app.Status.PodIP = "vibed-workerd-0.svc:9100"
	fl := &fakeFastLane{target: "should-not-be-called"}
	r := newReconciler(t, app, func(r *Reconciler) { r.FastLane = fl })

	_, _ = runOnce(t, r, app)
	if fl.deploys != 0 {
		t.Errorf("Ready fast-lane app should not redeploy, deploys=%d", fl.deploys)
	}
}

// A workerd app on a reconciler without a fast lane configured fails clearly
// via the DummyFastLaneDeployer rather than nil-panicking.
func TestFastLaneUnconfiguredFailsCleanly(t *testing.T) {
	app := workerdApp("no-fastlane")
	r := newReconciler(t, app) // no FastLane override → DummyFastLaneDeployer

	got, res := runOnce(t, r, app)
	if got.Status.Phase == vibedv1.PhaseReady {
		t.Error("should not be Ready without a configured fast lane")
	}
	if res.RequeueAfter == 0 {
		t.Error("expected requeue")
	}
}

// The worker lives outside Kubernetes, so deleting a fast-lane app must unload
// it from the shared workerd runtime before the CR goes away — otherwise the
// deleted app keeps serving.
func TestFastLaneDeleteUnloadsWorker(t *testing.T) {
	app := workerdApp("doomed")
	fl := &fakeFastLane{target: "vibed-workerd-0.vibed-workerd.vibed-system.svc:9137"}
	r := newReconciler(t, app, func(r *Reconciler) { r.FastLane = fl })

	got, _ := runOnce(t, r, app)
	if !controllerutil.ContainsFinalizer(got, FastLaneFinalizer) {
		t.Fatalf("fast-lane app has no %s finalizer after first reconcile", FastLaneFinalizer)
	}

	ctx := context.Background()
	if err := r.Delete(ctx, got); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: types.NamespacedName{Name: app.Name, Namespace: app.Namespace}}); err != nil {
		t.Fatalf("reconcile on delete: %v", err)
	}
	if fl.removes != 1 {
		t.Errorf("FastLane.Remove calls = %d, want 1", fl.removes)
	}
	gone := &vibedv1.VibedApp{}
	if err := r.Get(ctx, types.NamespacedName{Name: app.Name, Namespace: app.Namespace}, gone); !apierrors.IsNotFound(err) {
		t.Errorf("app still present after finalizing (err=%v, finalizers=%v)", err, gone.Finalizers)
	}
}

// checkingFastLane is a fakeFastLane that also implements FastLaneChecker,
// like the real workerd-backed deployer.
type checkingFastLane struct {
	fakeFastLane
	loadedTarget string
	loaded       bool
	checkErr     error
	checks       int
}

func (f *checkingFastLane) Loaded(_ context.Context, _ *vibedv1.VibedApp) (string, bool, error) {
	f.checks++
	return f.loadedTarget, f.loaded, f.checkErr
}

func readyWorkerdApp(name, target string) *vibedv1.VibedApp {
	app := workerdApp(name)
	app.Status.Phase = vibedv1.PhaseReady
	app.Status.URL = "https://x.vibed.example.com"
	app.Status.RouteTarget = target
	return app
}

// A replaced loader pod comes back with an empty scripts volume while the
// VibedApp still says Ready. The periodic check must notice and redeploy.
func TestFastLaneReadyAppRedeployedWhenWorkerGone(t *testing.T) {
	const target = "vibed-workerd-0.vibed-workerd.vibed-system.svc:9100"
	app := readyWorkerdApp("lost", target)
	fl := &checkingFastLane{fakeFastLane: fakeFastLane{target: target}, loaded: false}
	r := newReconciler(t, app, func(r *Reconciler) { r.FastLane = fl; r.FastLaneResync = 42 * time.Second })

	got, res := runOnce(t, r, app)
	if fl.checks != 1 || fl.deploys != 1 {
		t.Fatalf("checks=%d deploys=%d, want 1 and 1", fl.checks, fl.deploys)
	}
	if got.Status.Phase != vibedv1.PhaseReady || got.Status.RouteTarget != target {
		t.Errorf("status = %s / %q, want Ready / %q", got.Status.Phase, got.Status.RouteTarget, target)
	}
	if res.RequeueAfter != 42*time.Second {
		t.Errorf("RequeueAfter = %v, want the resync interval", res.RequeueAfter)
	}
}

// The redeploy may land on a different port (the loader assigns the lowest
// free slot); a loaded worker at a different target also triggers it so the
// route target gets refreshed.
func TestFastLaneReadyAppRedeployedWhenTargetMoved(t *testing.T) {
	app := readyWorkerdApp("moved", "w-0:9100")
	fl := &checkingFastLane{fakeFastLane: fakeFastLane{target: "w-0:9103"}, loaded: true, loadedTarget: "w-0:9103"}
	r := newReconciler(t, app, func(r *Reconciler) { r.FastLane = fl })

	got, _ := runOnce(t, r, app)
	if fl.deploys != 1 {
		t.Errorf("deploys = %d, want 1", fl.deploys)
	}
	if got.Status.RouteTarget != "w-0:9103" {
		t.Errorf("RouteTarget = %q, want w-0:9103", got.Status.RouteTarget)
	}
}

// While the worker is loaded where the status says, the check is all that
// happens, and the next one is scheduled.
func TestFastLaneReadyAppLoadedIsCheckedNotRedeployed(t *testing.T) {
	app := readyWorkerdApp("fine", "w-1:9100")
	fl := &checkingFastLane{loaded: true, loadedTarget: "w-1:9100"}
	r := newReconciler(t, app, func(r *Reconciler) { r.FastLane = fl })

	_, res := runOnce(t, r, app)
	if fl.checks != 1 || fl.deploys != 0 {
		t.Errorf("checks=%d deploys=%d, want 1 and 0", fl.checks, fl.deploys)
	}
	if res.RequeueAfter != DefaultFastLaneResync {
		t.Errorf("RequeueAfter = %v, want %v", res.RequeueAfter, DefaultFastLaneResync)
	}
}

// A failed check (loader briefly unreachable) is not proof the worker is
// gone: keep Ready, don't redeploy, try again next interval.
func TestFastLaneReadyAppCheckErrorRetriesLater(t *testing.T) {
	app := readyWorkerdApp("blip", "w-2:9100")
	fl := &checkingFastLane{checkErr: errors.New("connection refused")}
	r := newReconciler(t, app, func(r *Reconciler) { r.FastLane = fl })

	got, res := runOnce(t, r, app)
	if fl.deploys != 0 {
		t.Errorf("deploys = %d, want 0 on a failed check", fl.deploys)
	}
	if got.Status.Phase != vibedv1.PhaseReady {
		t.Errorf("phase = %s, want Ready", got.Status.Phase)
	}
	if res.RequeueAfter != DefaultFastLaneResync {
		t.Errorf("RequeueAfter = %v, want %v", res.RequeueAfter, DefaultFastLaneResync)
	}
}

// evictingFastLane is a checkingFastLane that also implements
// FastLaneEvictor, like the real workerd-backed deployer.
type evictingFastLane struct {
	checkingFastLane
	evicted []string
}

func (f *evictingFastLane) RemoveStale(_ context.Context, _ *vibedv1.VibedApp, target string) error {
	f.evicted = append(f.evicted, target)
	return nil
}

// After the replica count changes, the app's new shard doesn't have it and the
// resync redeploys it there. The copy on the former replica must go, but only
// on a later pass, once the worker is confirmed loaded at the new target.
func TestFastLaneMovedWorkerRemovedFromFormerTarget(t *testing.T) {
	const oldTarget, newTarget = "w-0:9100", "w-2:9100"
	app := readyWorkerdApp("resharded", oldTarget)
	fl := &evictingFastLane{checkingFastLane: checkingFastLane{fakeFastLane: fakeFastLane{target: newTarget}, loaded: false}}
	r := newReconciler(t, app, func(r *Reconciler) { r.FastLane = fl; r.FastLaneResync = time.Nanosecond })

	got, _ := runOnce(t, r, app)
	if fl.deploys != 1 || got.Status.RouteTarget != newTarget {
		t.Fatalf("deploys=%d RouteTarget=%q, want 1 and %q", fl.deploys, got.Status.RouteTarget, newTarget)
	}
	if len(fl.evicted) != 0 {
		t.Fatalf("former target removed in the redeploying pass (router may not have switched yet): %v", fl.evicted)
	}

	// Next resync: the new replica serves the app.
	fl.loaded, fl.loadedTarget = true, newTarget
	got, _ = runOnce(t, r, app)
	if len(fl.evicted) != 1 || fl.evicted[0] != oldTarget {
		t.Fatalf("evicted = %v, want [%s]", fl.evicted, oldTarget)
	}
	if fl.deploys != 1 || fl.removes != 0 || got.Status.Phase != vibedv1.PhaseReady || got.Status.RouteTarget != newTarget {
		t.Errorf("app must stay served on its new target: deploys=%d removes=%d phase=%s RouteTarget=%q",
			fl.deploys, fl.removes, got.Status.Phase, got.Status.RouteTarget)
	}

	runOnce(t, r, app)
	if len(fl.evicted) != 1 {
		t.Errorf("former target removed again: %v", fl.evicted)
	}
}

// Within the grace (one resync interval) the former copy stays, so traffic
// the router still sends there is served.
func TestFastLaneMovedWorkerKeptDuringGrace(t *testing.T) {
	app := readyWorkerdApp("resharded", "w-0:9100")
	fl := &evictingFastLane{checkingFastLane: checkingFastLane{fakeFastLane: fakeFastLane{target: "w-2:9100"}, loaded: false}}
	r := newReconciler(t, app, func(r *Reconciler) { r.FastLane = fl })

	runOnce(t, r, app)
	fl.loaded, fl.loadedTarget = true, "w-2:9100"
	runOnce(t, r, app)
	if len(fl.evicted) != 0 {
		t.Errorf("former target removed before the grace passed: %v", fl.evicted)
	}
}

// Deleting an app also unloads a copy still pending on its former target.
func TestFastLaneDeleteRemovesFormerTarget(t *testing.T) {
	app := readyWorkerdApp("resharded", "w-0:9100")
	fl := &evictingFastLane{checkingFastLane: checkingFastLane{fakeFastLane: fakeFastLane{target: "w-2:9100"}, loaded: false}}
	r := newReconciler(t, app, func(r *Reconciler) { r.FastLane = fl })

	got, _ := runOnce(t, r, app)
	ctx := context.Background()
	if err := r.Delete(ctx, got); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: types.NamespacedName{Name: app.Name, Namespace: app.Namespace}}); err != nil {
		t.Fatalf("reconcile on delete: %v", err)
	}
	if fl.removes != 1 || len(fl.evicted) != 1 || fl.evicted[0] != "w-0:9100" {
		t.Errorf("removes=%d evicted=%v, want 1 and [w-0:9100]", fl.removes, fl.evicted)
	}
}

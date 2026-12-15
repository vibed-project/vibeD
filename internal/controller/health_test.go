package controller

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	vibedv1 "github.com/vibed-project/vibeD/pkg/vibedapi/v1alpha1"
)

// healthBackend is a plugin backend that reports health.
type healthBackend struct {
	fakeBackend
	health func(ctx context.Context, app *vibedv1.VibedApp) (AppHealth, error)
}

func (h *healthBackend) Health(ctx context.Context, app *vibedv1.VibedApp) (AppHealth, error) {
	return h.health(ctx, app)
}

func pluginApp(name string) *vibedv1.VibedApp {
	app := workerdApp(name)
	app.Spec.Runtime = vibedv1.Runtime{Lane: vibedv1.LaneGeneral, Template: "node-24"}
	return app
}

// readyPluginApp is Ready on backend "plug", as reconcile leaves it.
func readyPluginApp(name string, conds ...metav1.Condition) *vibedv1.VibedApp {
	app := pluginApp(name)
	now := metav1.NewTime(time.Now().Truncate(time.Second))
	app.Status = vibedv1.VibedAppStatus{
		Phase: vibedv1.PhaseReady, Backend: "plug", SandboxRef: "fake-" + name, PodIP: "10.9.9.9",
		LastDeployedAt: &now, Conditions: conds,
	}
	return app
}

func healthReconciler(t *testing.T, app *vibedv1.VibedApp, b Backend) *Reconciler {
	t.Helper()
	return newReconciler(t, app, func(r *Reconciler) {
		r.Backends = map[string]Backend{"plug": b}
		r.LaneBackends = map[vibedv1.Lane]string{vibedv1.LaneGeneral: "plug"}
		r.Health = NewHealthMonitor(HealthConfig{})
	})
}

func appKey(app *vibedv1.VibedApp) types.NamespacedName {
	return types.NamespacedName{Namespace: app.Namespace, Name: app.Name}
}

// checkNow runs one check of app regardless of its schedule and reports
// whether it woke the reconciler.
func checkNow(t *testing.T, r *Reconciler, app *vibedv1.VibedApp) bool {
	t.Helper()
	m := r.Health
	m.mu.Lock()
	e := m.entries[appKey(app)]
	m.mu.Unlock()
	if e == nil {
		t.Fatal("app is not tracked")
	}
	m.check(context.Background(), r, dueCheck{key: appKey(app), entry: e})
	select {
	case <-m.events:
		return true
	default:
		return false
	}
}

func available(app *vibedv1.VibedApp) *metav1.Condition {
	return meta.FindStatusCondition(app.Status.Conditions, ConditionAvailable)
}

func TestHealthFlipsAndRecoversWithDamping(t *testing.T) {
	var down bool
	b := &healthBackend{health: func(context.Context, *vibedv1.VibedApp) (AppHealth, error) {
		if down {
			return AppHealth{Reason: "ControlPlaneDown", Message: "postgres is gone"}, nil
		}
		return AppHealth{OK: true}, nil
	}}
	app := readyPluginApp("a")
	r := healthReconciler(t, app, b)
	got, _ := runOnce(t, r, app)
	if c := available(got); c == nil || c.Status != metav1.ConditionTrue {
		t.Fatalf("Available = %+v, want True for an app not checked yet", c)
	}

	// Two failures and a success, twice: never three in a row.
	for _, down = range []bool{true, true, false, true, true, false} {
		if checkNow(t, r, app) {
			t.Fatal("reconciler woken without three failures in a row")
		}
	}
	down = true
	for i, want := range []bool{false, false, true} {
		if woken := checkNow(t, r, app); woken != want {
			t.Fatalf("failure %d: woken = %v, want %v", i+1, woken, want)
		}
	}
	got, _ = runOnce(t, r, app)
	c := available(got)
	if c.Status != metav1.ConditionFalse || c.Reason != "ControlPlaneDown" || c.Message != "postgres is gone" {
		t.Fatalf("Available = %+v, want False with the backend's cause", c)
	}
	if got.Status.Phase != vibedv1.PhaseReady || !meta.IsStatusConditionTrue(got.Status.Conditions, ConditionReady) && meta.FindStatusCondition(got.Status.Conditions, ConditionReady) != nil {
		t.Errorf("phase %s and Ready condition must not change", got.Status.Phase)
	}
	if checkNow(t, r, app) {
		t.Error("woken again although the condition is up to date")
	}

	down = false
	if checkNow(t, r, app) {
		t.Fatal("recovered after one success, want two")
	}
	if !checkNow(t, r, app) {
		t.Fatal("not recovered after two successes")
	}
	got, _ = runOnce(t, r, app)
	if c := available(got); c.Status != metav1.ConditionTrue || c.Reason != ReasonHealthy {
		t.Errorf("Available = %+v, want True again", c)
	}
}

// A wake-up whose reconcile never happened is repeated by the next check.
func TestHealthRepeatsLostWakeup(t *testing.T) {
	b := &healthBackend{health: func(context.Context, *vibedv1.VibedApp) (AppHealth, error) {
		return AppHealth{}, errors.New("boom")
	}}
	app := readyPluginApp("a")
	r := healthReconciler(t, app, b)
	runOnce(t, r, app)
	checkNow(t, r, app)
	checkNow(t, r, app)
	if !checkNow(t, r, app) || !checkNow(t, r, app) {
		t.Fatal("want a wake-up after every check while the condition is out of date")
	}
	got, _ := runOnce(t, r, app)
	if c := available(got); c.Reason != ReasonHealthCheckFailed || c.Message != "boom" {
		t.Errorf("Available = %+v, want the error as the cause", c)
	}
}

func TestHealthContinuesFromStoredCondition(t *testing.T) {
	b := &healthBackend{health: func(context.Context, *vibedv1.VibedApp) (AppHealth, error) { return AppHealth{OK: true}, nil }}
	app := readyPluginApp("a", metav1.Condition{Type: ConditionAvailable, Status: metav1.ConditionFalse, Reason: "Down", Message: "m", LastTransitionTime: metav1.Now()})
	r := healthReconciler(t, app, b)
	got, _ := runOnce(t, r, app)
	if c := available(got); c.Status != metav1.ConditionFalse || c.Reason != "Down" {
		t.Fatalf("Available = %+v, a controller restart must not clear it", c)
	}
	if checkNow(t, r, app) || !checkNow(t, r, app) {
		t.Error("want recovery after exactly two successes")
	}
}

// Leaving Ready drops the condition; coming back starts from a clean slate,
// and a check started before that no longer counts.
func TestHealthResetsOnRedeploy(t *testing.T) {
	b := &healthBackend{health: func(context.Context, *vibedv1.VibedApp) (AppHealth, error) { return AppHealth{Reason: "Down"}, nil }}
	app := readyPluginApp("a", metav1.Condition{Type: ConditionAvailable, Status: metav1.ConditionFalse, Reason: "Down", Message: "m", LastTransitionTime: metav1.Now()})
	app.Status.ObservedGeneration, app.Generation = 1, 2
	r := healthReconciler(t, app, b)

	got, _ := runOnce(t, r, app)
	if got.Status.Phase != vibedv1.PhaseStarting || available(got) != nil {
		t.Fatalf("phase %s, Available %+v; want Starting without the condition", got.Status.Phase, available(got))
	}
	got, _ = runOnce(t, r, app)
	if c := available(got); got.Status.Phase != vibedv1.PhaseReady || c == nil || c.Status != metav1.ConditionTrue {
		t.Fatalf("phase %s, Available %+v; want Ready and available", got.Status.Phase, c)
	}
	stale := dueCheck{key: appKey(app), entry: &healthEntry{backend: "plug"}}
	if r.Health.record(stale, AppHealth{Reason: "Down"}) {
		t.Error("a check from before the redeploy was counted")
	}
}

func TestHealthOnlyForBackendsThatReportIt(t *testing.T) {
	old := metav1.Condition{Type: ConditionAvailable, Status: metav1.ConditionFalse, Reason: "Down", Message: "m", LastTransitionTime: metav1.Now()}

	app := readyPluginApp("plain", old)
	r := healthReconciler(t, app, &fakeBackend{})
	if got, _ := runOnce(t, r, app); available(got) != nil {
		t.Error("backend without Health: want no Available condition")
	}
	if len(r.Health.entries) != 0 {
		t.Error("backend without Health: app is tracked")
	}

	// Turning the feature off must not leave an app unavailable for good.
	app = readyPluginApp("off", old)
	r = healthReconciler(t, app, &healthBackend{})
	r.Health = nil
	if got, _ := runOnce(t, r, app); available(got) != nil {
		t.Error("checks disabled: want the old condition removed")
	}
}

func TestHealthFastLane(t *testing.T) {
	for name, tc := range map[string]struct {
		fl         checkingFastLane
		ok         bool
		wantReason string
	}{
		"loaded":             {checkingFastLane{loaded: true, loadedTarget: "w-0:9100"}, true, ""},
		"moved":              {checkingFastLane{loaded: true, loadedTarget: "w-1:9100"}, true, ""},
		"not loaded":         {checkingFastLane{}, false, ReasonWorkerNotLoaded},
		"loader unreachable": {checkingFastLane{checkErr: errors.New("refused")}, false, ReasonLoaderUnreachable},
	} {
		h := fastLaneHealth(context.Background(), &tc.fl, readyWorkerdApp("w", "w-0:9100"))
		if h.OK != tc.ok || h.Reason != tc.wantReason {
			t.Errorf("%s: got %+v, want ok=%v reason=%q", name, h, tc.ok, tc.wantReason)
		}
	}

	// The resync in the reconciler and the monitor together: an unreachable
	// loader keeps the app Ready and marks it unavailable.
	app := readyWorkerdApp("w", "w-0:9100")
	fl := &checkingFastLane{checkErr: errors.New("refused")}
	r := newReconciler(t, app, func(r *Reconciler) { r.FastLane = fl; r.Health = NewHealthMonitor(HealthConfig{}) })
	runOnce(t, r, app)
	for range 3 {
		checkNow(t, r, app)
	}
	got, _ := runOnce(t, r, app)
	if c := available(got); got.Status.Phase != vibedv1.PhaseReady || c == nil || c.Reason != ReasonLoaderUnreachable {
		t.Errorf("phase %s, Available %+v; want Ready and LoaderUnreachable", got.Status.Phase, c)
	}
	if fl.deploys != 0 {
		t.Error("an unreachable loader must not trigger a redeploy")
	}
}

func TestHealthCleansBackendReason(t *testing.T) {
	for _, reason := range []string{"", "has spaces", "ünicode", strings.Repeat("x", 200)} {
		if h := cleanHealth(AppHealth{Reason: reason}); h.Reason != ReasonHealthCheckFailed || h.Message == "" {
			t.Errorf("reason %q became %+v, want %s and a message", reason, h, ReasonHealthCheckFailed)
		}
	}
	if h := cleanHealth(AppHealth{Reason: "SuspendStuck", Message: strings.Repeat("é", 2000)}); h.Reason != "SuspendStuck" || len(h.Message) > maxHealthMessage {
		t.Errorf("got reason %q and a %d byte message", h.Reason, len(h.Message))
	}
}

// The running monitor: checks are bounded, time out, and never hold up
// Reconcile even when the backend hangs for every app.
func TestHealthMonitorRunWithHangingBackend(t *testing.T) {
	var running, peak, calls atomic.Int32
	b := &healthBackend{health: func(ctx context.Context, _ *vibedv1.VibedApp) (AppHealth, error) {
		calls.Add(1)
		n := running.Add(1)
		defer running.Add(-1)
		for p := peak.Load(); n > p && !peak.CompareAndSwap(p, n); p = peak.Load() {
		}
		<-ctx.Done()
		return AppHealth{}, ctx.Err()
	}}
	app := readyPluginApp("a0")
	r := healthReconciler(t, app, b)
	r.Health = NewHealthMonitor(HealthConfig{
		Interval: 10 * time.Millisecond, SuspectInterval: 5 * time.Millisecond, UnavailableInterval: 10 * time.Millisecond,
		Timeout: 20 * time.Millisecond, Concurrency: 4,
	})
	for i := range 40 {
		if i > 0 {
			a := readyPluginApp(fmt.Sprintf("a%d", i))
			status := a.Status
			if err := r.Create(context.Background(), a); err != nil {
				t.Fatal(err)
			}
			a.Status = status
			if err := r.Status().Update(context.Background(), a); err != nil {
				t.Fatal(err)
			}
			runOnce(t, r, a)
		} else {
			runOnce(t, r, app)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = r.Health.run(ctx, r) }()

	select {
	case ev := <-r.Health.events:
		hung := &vibedv1.VibedApp{ObjectMeta: metav1.ObjectMeta{Name: ev.Object.GetName(), Namespace: ev.Object.GetNamespace()}}
		start := time.Now()
		got, _ := runOnce(t, r, hung)
		if c := available(got); c == nil || c.Status != metav1.ConditionFalse || c.Reason != ReasonHealthCheckFailed {
			t.Errorf("Available = %+v, want False after timeouts", c)
		}
		if d := time.Since(start); d > time.Second {
			t.Errorf("reconcile took %v while the backend hangs", d)
		}
	case <-time.After(20 * time.Second):
		t.Fatalf("no app became unavailable after %d checks", calls.Load())
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("monitor did not stop")
	}
	if p := peak.Load(); p > 4 {
		t.Errorf("%d checks ran at once, want at most 4", p)
	}
}

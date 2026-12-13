package controller

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/vibed-project/vibeD/internal/templatevalidate"
	vibedv1 "github.com/vibed-project/vibeD/pkg/vibedapi/v1alpha1"
)

// runOnce reconciles once and returns the fresh object + result. The fake
// client is configured with a status subresource so Status().Update behaves
// like the real apiserver.
func runOnce(t *testing.T, r *Reconciler, app *vibedv1.VibedApp) (*vibedv1.VibedApp, reconcile.Result) {
	t.Helper()
	res, err := r.Reconcile(context.Background(), reconcile.Request{
		NamespacedName: types.NamespacedName{Name: app.Name, Namespace: app.Namespace},
	})
	if err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	got := &vibedv1.VibedApp{}
	if err := r.Get(context.Background(), types.NamespacedName{Name: app.Name, Namespace: app.Namespace}, got); err != nil {
		t.Fatalf("get after reconcile: %v", err)
	}
	return got, res
}

func newScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	s := runtime.NewScheme()
	if err := vibedv1.AddToScheme(s); err != nil {
		t.Fatalf("scheme: %v", err)
	}
	return s
}

func newReconciler(t *testing.T, app *vibedv1.VibedApp, overrides ...func(*Reconciler)) *Reconciler {
	t.Helper()
	s := newScheme(t)
	// Snapshot the desired initial status before the fake client strips it
	// off (Create on a status-subresource type drops .status silently).
	wantStatus := app.Status.DeepCopy()
	app.Status = vibedv1.VibedAppStatus{}

	c := fake.NewClientBuilder().
		WithScheme(s).
		WithObjects(app).
		WithStatusSubresource(&vibedv1.VibedApp{}).
		Build()

	// Re-apply the requested status via Status().Update if the test seeded
	// any (e.g. starting mid-state-machine).
	if wantStatus != nil && wantStatus.Phase != "" {
		live := &vibedv1.VibedApp{}
		if err := c.Get(context.Background(), types.NamespacedName{Name: app.Name, Namespace: app.Namespace}, live); err != nil {
			t.Fatalf("seed get: %v", err)
		}
		live.Status = *wantStatus
		if err := c.Status().Update(context.Background(), live); err != nil {
			t.Fatalf("seed status: %v", err)
		}
	}

	r := &Reconciler{
		Client:  c,
		Scheme:  s,
		Claimer: DummyClaimer{},
		Probe:   DummyAgentProbe{},
		Router:  DeterministicRouter{Domain: "test.example.com"},
	}
	for _, o := range overrides {
		o(r)
	}
	return r
}

func validApp(name string) *vibedv1.VibedApp {
	return &vibedv1.VibedApp{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default", UID: types.UID(name + "-uid-12345678")},
		Spec: vibedv1.VibedAppSpec{
			Owner:   "alice@example.com",
			Source:  vibedv1.Source{TarballRef: "s3://bucket/" + name + ".tar.gz"},
			Runtime: vibedv1.Runtime{Lane: vibedv1.LaneGeneral, Template: "node-24"},
		},
	}
}

// TestHappyPath walks a fresh VibedApp through Pending → Claiming → Starting
// → Ready in successive reconciles and asserts the recorded artifacts (URL,
// SandboxRef, LastDeployedAt, Ready condition) along the way.
func TestHappyPath(t *testing.T) {
	app := validApp("hello")
	r := newReconciler(t, app)

	// Reconcile 1: "" → Claiming.
	got, _ := runOnce(t, r, app)
	if got.Status.Phase != vibedv1.PhaseClaiming {
		t.Fatalf("after first reconcile, phase=%q want Claiming", got.Status.Phase)
	}

	// Reconcile 2: Claiming → Starting; SandboxRef + PodIP populated.
	got, _ = runOnce(t, r, app)
	if got.Status.Phase != vibedv1.PhaseStarting {
		t.Fatalf("after second reconcile, phase=%q want Starting", got.Status.Phase)
	}
	if got.Status.SandboxRef == "" {
		t.Error("expected SandboxRef to be populated after Claiming")
	}
	if got.Status.PodIP == "" {
		t.Error("expected PodIP to be populated after Claiming")
	}

	// Reconcile 3: Starting → Ready; URL + LastDeployedAt populated.
	got, _ = runOnce(t, r, app)
	if got.Status.Phase != vibedv1.PhaseReady {
		t.Fatalf("after third reconcile, phase=%q want Ready", got.Status.Phase)
	}
	if got.Status.URL == "" {
		t.Error("expected URL to be set when Ready")
	}
	if got.Status.LastDeployedAt == nil {
		t.Error("expected LastDeployedAt to be set when Ready")
	}
	if !hasCondition(got, ConditionReady, metav1.ConditionTrue) {
		t.Errorf("expected Ready=True condition, got %+v", got.Status.Conditions)
	}

	// Reconcile 4: Ready → Ready (no-op).
	before := got.Status.DeepCopy()
	got, res := runOnce(t, r, app)
	if got.Status.Phase != vibedv1.PhaseReady {
		t.Errorf("steady-state Ready reconcile flipped phase to %q", got.Status.Phase)
	}
	if res.RequeueAfter != 0 {
		t.Errorf("steady-state should not requeue, got RequeueAfter=%v", res.RequeueAfter)
	}
	if !statusEqual(before, &got.Status) {
		t.Errorf("steady-state reconcile mutated status")
	}
}

// stubClaimer returns a fixed bound result, for exercising the Ready-phase
// pod-recreation detector without the DummyClaimer's hardcoded IP.
type stubClaimer struct {
	sandboxRef string
	podIP      string
}

func (c stubClaimer) EnsureClaim(context.Context, *vibedv1.VibedApp) (bool, string, string, error) {
	return true, c.sandboxRef, c.podIP, nil
}

func (stubClaimer) ReleaseClaim(context.Context, *vibedv1.VibedApp) error { return nil }

// TestReadyReinjectsOnPodRecreation: a Ready app whose bound claim now reports
// a different pod IP (the Sandbox pod was recreated) drops back to Starting so
// the controller re-probes + re-injects into the fresh, empty workspace. The
// per-app Service already follows the new pod, so the route is untouched.
func TestReadyReinjectsOnPodRecreation(t *testing.T) {
	app := validApp("recreated")
	app.Status = vibedv1.VibedAppStatus{
		Phase:       vibedv1.PhaseReady,
		URL:         "https://x.test.example.com",
		SandboxRef:  "sb-old",
		PodIP:       "10.0.0.10", // stale: pod has since been replaced
		RouteTarget: "vibed-app-x.vibed-apps.svc.cluster.local:8080",
	}
	r := newReconciler(t, app, func(r *Reconciler) {
		r.Claimer = stubClaimer{sandboxRef: "sb-old", podIP: "10.0.0.20"}
	})

	got, res := runOnce(t, r, app)
	if got.Status.Phase != vibedv1.PhaseStarting {
		t.Fatalf("phase=%q want Starting (re-inject) after pod IP change", got.Status.Phase)
	}
	if got.Status.PodIP != "10.0.0.20" {
		t.Errorf("PodIP=%q want updated 10.0.0.20", got.Status.PodIP)
	}
	if res.RequeueAfter == 0 {
		t.Error("expected a requeue to drive the re-inject")
	}
}

// TestReadyReinjectsOnNewSandboxRefWithoutPodIP: a backend without pod IPs
// (out-of-tree, e.g. Substrate) moving the app to a new sandbox re-injects;
// an unchanged ref is a no-op.
func TestReadyReinjectsOnNewSandboxRefWithoutPodIP(t *testing.T) {
	for _, tc := range []struct {
		newRef string
		want   vibedv1.Phase
	}{{"vibed-apps/x-bbbbbbbbbb", vibedv1.PhaseStarting}, {"vibed-apps/x-aaaaaaaaaa", vibedv1.PhaseReady}} {
		app := validApp("ipless")
		app.Status = vibedv1.VibedAppStatus{
			Phase:       vibedv1.PhaseReady,
			URL:         "https://z.test.example.com",
			SandboxRef:  "vibed-apps/x-aaaaaaaaaa",
			RouteTarget: "ingress:8080",
		}
		r := newReconciler(t, app, func(r *Reconciler) { r.Claimer = stubClaimer{sandboxRef: tc.newRef} })
		got, _ := runOnce(t, r, app)
		if got.Status.Phase != tc.want || (tc.want == vibedv1.PhaseStarting && got.Status.SandboxRef != tc.newRef) {
			t.Errorf("ref %s: phase=%q ref=%q, want %q", tc.newRef, got.Status.Phase, got.Status.SandboxRef, tc.want)
		}
	}
}

// TestReadyStaysWhenPodIPUnchanged: a Ready app whose pod IP hasn't changed is
// a true no-op (no spurious re-inject on every claim-watch wake-up).
func TestReadyStaysWhenPodIPUnchanged(t *testing.T) {
	app := validApp("stable")
	app.Status = vibedv1.VibedAppStatus{
		Phase:       vibedv1.PhaseReady,
		URL:         "https://y.test.example.com",
		SandboxRef:  "sb-1",
		PodIP:       "10.0.0.30",
		RouteTarget: "vibed-app-y.vibed-apps.svc.cluster.local:8080",
	}
	r := newReconciler(t, app, func(r *Reconciler) {
		r.Claimer = stubClaimer{sandboxRef: "sb-1", podIP: "10.0.0.30"}
	})

	got, res := runOnce(t, r, app)
	if got.Status.Phase != vibedv1.PhaseReady {
		t.Errorf("phase=%q want Ready (no change)", got.Status.Phase)
	}
	if res.RequeueAfter != 0 {
		t.Errorf("no requeue expected when pod IP unchanged, got %v", res.RequeueAfter)
	}
}

// denyGate fails every template, for the BYO validation hard-gate test.
type denyGate struct{ reason string }

func (g denyGate) Check(context.Context, string) (GateDecision, string) { return GateDeny, g.reason }

// waitGate reports every template as not yet validated.
type waitGate struct{ reason string }

func (g waitGate) Check(context.Context, string) (GateDecision, string) { return GateWait, g.reason }

// recordingGate allows every template and records the names it was asked about.
type recordingGate struct{ got *[]string }

func (g recordingGate) Check(_ context.Context, template string) (GateDecision, string) {
	*g.got = append(*g.got, template)
	return GateAllow, ""
}

// TestClaimingGatesCanonicalTemplate: validation results are keyed by pool
// name, so an app that still says static-nginx is checked as "static".
func TestClaimingGatesCanonicalTemplate(t *testing.T) {
	app := validApp("legacy-static")
	app.Spec.Runtime = vibedv1.Runtime{Lane: vibedv1.LaneFast, Template: "static-nginx"}
	app.Status.Phase = vibedv1.PhaseClaiming
	var asked []string
	r := newReconciler(t, app, func(r *Reconciler) { r.Gate = recordingGate{got: &asked} })

	runOnce(t, r, app)
	if len(asked) != 1 || asked[0] != "static" {
		t.Errorf("gate asked about %v, want [static]", asked)
	}
}

// TestClaimingWaitsWhileTemplateValidationPending: a slot whose validity
// isn't known yet (fresh install, pool not Ready) must hold the app in
// Claiming and requeue — never fail it (#189).
func TestClaimingWaitsWhileTemplateValidationPending(t *testing.T) {
	app := validApp("early")
	app.Status.Phase = vibedv1.PhaseClaiming
	r := newReconciler(t, app, func(r *Reconciler) {
		r.Gate = waitGate{reason: "no Ready warm-pool pod for this slot yet"}
	})

	got, res := runOnce(t, r, app)
	if got.Status.Phase != vibedv1.PhaseClaiming {
		t.Fatalf("phase=%q want Claiming (pending validation must not fail the app)", got.Status.Phase)
	}
	if !hasConditionWithReason(got, ConditionReady, metav1.ConditionFalse, ReasonTemplateValidationPending) {
		t.Errorf("expected Ready=False/TemplateValidationPending, got %+v", got.Status.Conditions)
	}
	if res.RequeueAfter <= 0 {
		t.Errorf("pending validation must requeue, got %v", res.RequeueAfter)
	}
}

// TestClaimingBlockedByInvalidTemplate: a slot whose image failed BYO
// validation hard-gates the claim — the app goes Failed with TemplateInvalid
// rather than claiming a sandbox of a broken image.
func TestClaimingBlockedByInvalidTemplate(t *testing.T) {
	app := validApp("badimg")
	app.Status.Phase = vibedv1.PhaseClaiming
	r := newReconciler(t, app, func(r *Reconciler) {
		r.Gate = denyGate{reason: "expected language \"node\" but image declares \"python\""}
	})

	got, res := runOnce(t, r, app)
	if got.Status.Phase != vibedv1.PhaseFailed {
		t.Fatalf("phase=%q want Failed", got.Status.Phase)
	}
	if !hasConditionWithReason(got, ConditionReady, metav1.ConditionFalse, ReasonTemplateInvalid) {
		t.Errorf("expected Ready=False/TemplateInvalid, got %+v", got.Status.Conditions)
	}
	if res.RequeueAfter != 0 {
		t.Errorf("terminal Failed should not requeue, got %v", res.RequeueAfter)
	}
}

// TestClaimingBlockedByStrictGateOnImageDrift exercises the strict-mode gate
// in the full reconcile path: when the validator's recorded ImageID for a
// slot diverges from the live warm-pool pod's ImageID (a mutable-tag content
// swap between validator runs), the gate must hold the claim — Claiming with
// a TemplateValidationPending condition mentioning the drift, requeued until
// the new pod is re-validated, never terminal. Catches regressions in
// CurrentImageID() lookup or the strict-mode branch ordering.
func TestClaimingHeldByStrictGateOnImageDrift(t *testing.T) {
	const (
		appNS       = "default"    // app namespace = where the VibedApp lives
		poolNS      = "vibed-apps" // where SandboxTemplate + warm pods + validation CM live
		validatedID = "docker-pullable://repo/node@sha256:aaaa"
		driftedID   = "docker-pullable://repo/node@sha256:bbbb"
	)

	app := validApp("driftapp")
	app.Namespace = appNS
	app.Status.Phase = vibedv1.PhaseClaiming

	// Scheme + client need to know about Pods/ConfigMaps for the gate's
	// templatevalidate lookups; newReconciler's helper only adds VibedApp.
	s := newScheme(t)
	if err := corev1.AddToScheme(s); err != nil {
		t.Fatalf("scheme: %v", err)
	}
	warmPod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name: "node-24-pool-0", Namespace: poolNS,
			Labels: map[string]string{"vibed.dev/template": "node-24"},
		},
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning,
			PodIP: "10.0.0.7",
			Conditions: []corev1.PodCondition{
				{Type: corev1.PodReady, Status: corev1.ConditionTrue},
			},
			ContainerStatuses: []corev1.ContainerStatus{{ImageID: driftedID}},
		},
	}
	c := fake.NewClientBuilder().WithScheme(s).
		WithObjects(app, warmPod).
		WithStatusSubresource(&vibedv1.VibedApp{}).Build()
	live := &vibedv1.VibedApp{}
	if err := c.Get(context.Background(), types.NamespacedName{Name: app.Name, Namespace: appNS}, live); err != nil {
		t.Fatalf("seed get: %v", err)
	}
	live.Status = app.Status
	if err := c.Status().Update(context.Background(), live); err != nil {
		t.Fatalf("seed status: %v", err)
	}

	// Persist the validator's most recent (valid, validatedID) result.
	v := &templatevalidate.Validator{Client: c, Namespace: poolNS}
	if err := v.Persist(context.Background(), []templatevalidate.Result{
		{Template: "node-24", Valid: true, ImageID: validatedID},
	}); err != nil {
		t.Fatalf("persist: %v", err)
	}

	r := &Reconciler{
		Client:  c,
		Scheme:  s,
		Claimer: DummyClaimer{},
		Probe:   DummyAgentProbe{},
		Router:  DeterministicRouter{Domain: "test.example.com"},
		Gate:    &ConfigMapTemplateGate{Client: c, Namespace: poolNS, Strict: true},
	}

	got, res := runOnce(t, r, app)
	if got.Status.Phase != vibedv1.PhaseClaiming {
		t.Fatalf("phase=%q want Claiming (strict gate must hold, not fail, on ImageID drift)", got.Status.Phase)
	}
	if !hasConditionWithReason(got, ConditionReady, metav1.ConditionFalse, ReasonTemplateValidationPending) {
		t.Errorf("expected Ready=False/TemplateValidationPending, got %+v", got.Status.Conditions)
	}
	// The condition's message must mention what happened so an operator can
	// triage without diving into validator logs.
	cond := findCondition(got, ConditionReady)
	if cond == nil || !strings.Contains(strings.ToLower(cond.Message), "image has changed") {
		t.Errorf("condition message %q does not mention the drift", condMessage(cond))
	}
	if res.RequeueAfter <= 0 {
		t.Errorf("held claim must requeue until re-validated, got %v", res.RequeueAfter)
	}
}

func findCondition(app *vibedv1.VibedApp, t string) *metav1.Condition {
	for i := range app.Status.Conditions {
		if app.Status.Conditions[i].Type == t {
			return &app.Status.Conditions[i]
		}
	}
	return nil
}

func condMessage(c *metav1.Condition) string {
	if c == nil {
		return "<nil>"
	}
	return c.Message
}

// missingTemplateClaimer reports the slot has no warm pool.
type missingTemplateClaimer struct{}

func (missingTemplateClaimer) EnsureClaim(context.Context, *vibedv1.VibedApp) (bool, string, string, error) {
	return false, "", "", ErrTemplateNotFound
}

func (missingTemplateClaimer) ReleaseClaim(context.Context, *vibedv1.VibedApp) error { return nil }

// TestClaimingFailsWhenTemplateMissing: a deploy routed to a slot with no
// SandboxTemplate fails fast (Failed/TemplateMissing) instead of retrying
// Claiming forever.
func TestClaimingFailsWhenTemplateMissing(t *testing.T) {
	app := validApp("nopool")
	app.Status.Phase = vibedv1.PhaseClaiming
	r := newReconciler(t, app, func(r *Reconciler) { r.Claimer = missingTemplateClaimer{} })

	got, res := runOnce(t, r, app)
	if got.Status.Phase != vibedv1.PhaseFailed {
		t.Fatalf("phase=%q want Failed", got.Status.Phase)
	}
	if !hasConditionWithReason(got, ConditionReady, metav1.ConditionFalse, ReasonTemplateMissing) {
		t.Errorf("expected Ready=False/TemplateMissing, got %+v", got.Status.Conditions)
	}
	if res.RequeueAfter != 0 {
		t.Errorf("terminal Failed should not requeue, got %v", res.RequeueAfter)
	}
}

// rejectingClaimer is a backend that can never run the app as specified.
type rejectingClaimer struct{}

func (rejectingClaimer) EnsureClaim(context.Context, *vibedv1.VibedApp) (bool, string, string, error) {
	return false, "", "", fmt.Errorf("per-app egress is not supported by this backend: %w", ErrClaimRejected)
}

func (rejectingClaimer) ReleaseClaim(context.Context, *vibedv1.VibedApp) error { return nil }

// TestClaimRejectedFailsTerminally: a backend error wrapping ErrClaimRejected
// fails the app with its message instead of requeueing forever.
func TestClaimRejectedFailsTerminally(t *testing.T) {
	app := validApp("rejected")
	app.Status.Phase = vibedv1.PhaseClaiming
	r := newReconciler(t, app, func(r *Reconciler) { r.Claimer = rejectingClaimer{} })

	got, res := runOnce(t, r, app)
	if got.Status.Phase != vibedv1.PhaseFailed || res.RequeueAfter != 0 {
		t.Fatalf("phase=%q requeue=%v, want Failed without requeue", got.Status.Phase, res.RequeueAfter)
	}
	c := meta.FindStatusCondition(got.Status.Conditions, ConditionReady)
	if c == nil || c.Reason != ReasonClaimRejected || !strings.Contains(c.Message, "egress is not supported") {
		t.Fatalf("Ready condition = %+v", c)
	}
}

func TestMissingSourceFails(t *testing.T) {
	app := validApp("no-source")
	app.Spec.Source = vibedv1.Source{} // neither tarball nor git
	r := newReconciler(t, app)

	got, _ := runOnce(t, r, app)
	if got.Status.Phase != vibedv1.PhaseFailed {
		t.Fatalf("phase=%q want Failed", got.Status.Phase)
	}
	if !hasConditionWithReason(got, ConditionSourceValid, metav1.ConditionFalse, ReasonSourceMissing) {
		t.Errorf("expected SourceValid=False/SourceMissing, got %+v", got.Status.Conditions)
	}
}

func TestAmbiguousSourceFails(t *testing.T) {
	app := validApp("dual-source")
	app.Spec.Source.GitRef = "https://github.com/example/repo@abc"
	r := newReconciler(t, app)

	got, _ := runOnce(t, r, app)
	if got.Status.Phase != vibedv1.PhaseFailed {
		t.Fatalf("phase=%q want Failed", got.Status.Phase)
	}
	if !hasConditionWithReason(got, ConditionSourceValid, metav1.ConditionFalse, ReasonSourceAmbiguous) {
		t.Errorf("expected SourceValid=False/SourceAmbiguous, got %+v", got.Status.Conditions)
	}
}

func TestClaimErrorRequeues(t *testing.T) {
	app := validApp("flaky-claim")
	// Skip past Pending → Claiming so the failing branch executes.
	app.Status.Phase = vibedv1.PhaseClaiming
	r := newReconciler(t, app, func(r *Reconciler) {
		r.Claimer = failingClaimer{err: errors.New("pool empty")}
	})

	got, res := runOnce(t, r, app)
	if got.Status.Phase != vibedv1.PhaseClaiming {
		t.Errorf("phase should stay Claiming on transient error, got %q", got.Status.Phase)
	}
	if res.RequeueAfter == 0 {
		t.Error("expected RequeueAfter to be set on claim failure")
	}
	if !hasConditionWithReason(got, ConditionReady, metav1.ConditionFalse, ReasonClaimFailed) {
		t.Errorf("expected Ready=False/ClaimFailed, got %+v", got.Status.Conditions)
	}
}

// TestClaimPendingStaysInClaiming asserts that bound=false (claim created
// but agent-sandbox hasn't bound a pod yet) is a normal first-class
// outcome: phase stays Claiming, no SandboxRef gets written prematurely,
// the reconciler requeues. This is the path the real Claimer takes most
// of the time during a deploy.
func TestClaimPendingStaysInClaiming(t *testing.T) {
	app := validApp("still-claiming")
	app.Status.Phase = vibedv1.PhaseClaiming
	r := newReconciler(t, app, func(r *Reconciler) {
		r.Claimer = pendingClaimer{}
	})

	got, res := runOnce(t, r, app)
	if got.Status.Phase != vibedv1.PhaseClaiming {
		t.Errorf("phase should stay Claiming while claim is unbound, got %q", got.Status.Phase)
	}
	if got.Status.SandboxRef != "" {
		t.Errorf("SandboxRef should remain empty on unbound claim, got %q", got.Status.SandboxRef)
	}
	if got.Status.PodIP != "" {
		t.Errorf("PodIP should remain empty on unbound claim, got %q", got.Status.PodIP)
	}
	if res.RequeueAfter == 0 {
		t.Error("expected RequeueAfter while waiting on warm pool binding")
	}
}

func TestAgentNotReadyRequeues(t *testing.T) {
	app := validApp("agent-pending")
	app.Status.Phase = vibedv1.PhaseStarting
	app.Status.SandboxRef = "sb-xyz"
	app.Status.PodIP = "10.0.0.42"
	r := newReconciler(t, app, func(r *Reconciler) {
		r.Probe = staticProbe{ready: false}
	})

	got, res := runOnce(t, r, app)
	if got.Status.Phase != vibedv1.PhaseStarting {
		t.Errorf("phase should stay Starting while agent reports not-ready, got %q", got.Status.Phase)
	}
	if res.RequeueAfter == 0 {
		t.Error("expected RequeueAfter while waiting on agent")
	}
}

// --- helpers ---

func hasCondition(app *vibedv1.VibedApp, condType string, status metav1.ConditionStatus) bool {
	for _, c := range app.Status.Conditions {
		if c.Type == condType && c.Status == status {
			return true
		}
	}
	return false
}

func hasConditionWithReason(app *vibedv1.VibedApp, condType string, status metav1.ConditionStatus, reason string) bool {
	for _, c := range app.Status.Conditions {
		if c.Type == condType && c.Status == status && c.Reason == reason {
			return true
		}
	}
	return false
}

type failingClaimer struct{ err error }

func (f failingClaimer) EnsureClaim(_ context.Context, _ *vibedv1.VibedApp) (bool, string, string, error) {
	return false, "", "", f.err
}

func (failingClaimer) ReleaseClaim(context.Context, *vibedv1.VibedApp) error { return nil }

// pendingClaimer mimics agent-sandbox not having bound a pod yet: returns
// no error, but bound=false. The reconciler should stay in Claiming and
// requeue without writing a sandboxRef.
type pendingClaimer struct{}

func (pendingClaimer) EnsureClaim(_ context.Context, _ *vibedv1.VibedApp) (bool, string, string, error) {
	return false, "", "", nil
}

func (pendingClaimer) ReleaseClaim(context.Context, *vibedv1.VibedApp) error { return nil }

type staticProbe struct {
	ready bool
	err   error
}

func (s staticProbe) IsReady(_ context.Context, _ string) (bool, error) { return s.ready, s.err }

// quiet linter — silence unused if helpers drift.
var _ = client.IgnoreNotFound

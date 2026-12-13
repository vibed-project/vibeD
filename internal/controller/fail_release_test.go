package controller

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	vibedv1 "github.com/vibed-project/vibeD/pkg/vibedapi/v1alpha1"
)

// releaseCountingClaimer returns a fixed EnsureClaim result and counts
// ReleaseClaim calls; releaseErr makes the release fail.
type releaseCountingClaimer struct {
	ensureErr  error
	releaseErr error
	releases   *int
}

func (c releaseCountingClaimer) EnsureClaim(context.Context, *vibedv1.VibedApp) (bool, string, string, error) {
	return false, "", "", c.ensureErr
}

func (c releaseCountingClaimer) ReleaseClaim(context.Context, *vibedv1.VibedApp) error {
	*c.releases++
	return c.releaseErr
}

// claimHoldingStatus is the status of an app that already owns a claim.
func claimHoldingStatus(phase vibedv1.Phase) vibedv1.VibedAppStatus {
	return vibedv1.VibedAppStatus{
		Phase:       phase,
		PodIP:       "10.0.0.7",
		SandboxRef:  "sandbox-x",
		RouteTarget: "x-svc.default.svc:8080",
	}
}

func assertFailedAndReleased(t *testing.T, got *vibedv1.VibedApp, releases int, reason string) {
	t.Helper()
	if got.Status.Phase != vibedv1.PhaseFailed {
		t.Fatalf("phase = %q, want Failed", got.Status.Phase)
	}
	if releases != 1 {
		t.Errorf("ReleaseClaim calls = %d, want 1", releases)
	}
	if got.Status.PodIP != "" || got.Status.SandboxRef != "" || got.Status.RouteTarget != "" {
		t.Errorf("pod/route status not cleared: podIP=%q ref=%q route=%q",
			got.Status.PodIP, got.Status.SandboxRef, got.Status.RouteTarget)
	}
	if !hasConditionWithReason(got, ConditionReady, metav1.ConditionFalse, reason) {
		t.Errorf("expected Ready=False/%s, got %+v", reason, got.Status.Conditions)
	}
}

// Every transition to Failed releases the app's SandboxClaim: Failed is
// terminal, so a claim kept past it pins a warm-pool pod indefinitely.

func TestFailedOnInvalidSpecReleasesClaim(t *testing.T) {
	app := validApp("spec-broke")
	app.Spec.Source = vibedv1.Source{} // spec edited to invalid under a Ready app
	app.Status = claimHoldingStatus(vibedv1.PhaseReady)
	releases := 0
	r := newReconciler(t, app, func(r *Reconciler) { r.Claimer = releaseCountingClaimer{releases: &releases} })

	got, res := runOnce(t, r, app)
	assertFailedAndReleased(t, got, releases, ReasonSourceMissing)
	if res.RequeueAfter != 0 {
		t.Errorf("terminal Failed should not requeue, got %v", res.RequeueAfter)
	}
}

func TestFailedOnGateDenyReleasesClaim(t *testing.T) {
	app := validApp("gate-deny")
	app.Status = claimHoldingStatus(vibedv1.PhaseClaiming)
	releases := 0
	r := newReconciler(t, app, func(r *Reconciler) {
		r.Claimer = releaseCountingClaimer{releases: &releases}
		r.Gate = denyGate{reason: "image declares the wrong language"}
	})

	got, _ := runOnce(t, r, app)
	assertFailedAndReleased(t, got, releases, ReasonTemplateInvalid)
}

func TestFailedOnTemplateMissingReleasesClaim(t *testing.T) {
	app := validApp("tmpl-gone")
	app.Status = claimHoldingStatus(vibedv1.PhaseClaiming)
	releases := 0
	r := newReconciler(t, app, func(r *Reconciler) {
		r.Claimer = releaseCountingClaimer{ensureErr: ErrTemplateNotFound, releases: &releases}
	})

	got, _ := runOnce(t, r, app)
	assertFailedAndReleased(t, got, releases, ReasonTemplateMissing)
}

func TestFailedOnClaimRejectedReleasesClaim(t *testing.T) {
	app := validApp("rejected-release")
	app.Status = claimHoldingStatus(vibedv1.PhaseClaiming)
	releases := 0
	r := newReconciler(t, app, func(r *Reconciler) {
		r.Claimer = releaseCountingClaimer{ensureErr: fmt.Errorf("nope: %w", ErrClaimRejected), releases: &releases}
	})

	got, _ := runOnce(t, r, app)
	assertFailedAndReleased(t, got, releases, ReasonClaimRejected)
}

// TestFailedOnInvalidSpecRemovesFastLaneWorker: the fast lane's compute is
// the workerd worker, released the same way.
func TestFailedOnInvalidSpecRemovesFastLaneWorker(t *testing.T) {
	app := workerdApp("worker-broke")
	app.Spec.Source = vibedv1.Source{}
	app.Status = vibedv1.VibedAppStatus{Phase: vibedv1.PhaseReady, RouteTarget: "workerd:9137"}
	fl := &fakeFastLane{}
	r := newReconciler(t, app, func(r *Reconciler) { r.FastLane = fl })

	got, _ := runOnce(t, r, app)
	if got.Status.Phase != vibedv1.PhaseFailed {
		t.Fatalf("phase = %q, want Failed", got.Status.Phase)
	}
	if fl.removes != 1 {
		t.Errorf("FastLane.Remove calls = %d, want 1", fl.removes)
	}
	if got.Status.RouteTarget != "" {
		t.Errorf("RouteTarget = %q, want cleared", got.Status.RouteTarget)
	}
}

// TestFailedReleaseErrorRetries: if the claim can't be released the app is
// not parked in (terminal) Failed yet; the pass is retried so the claim is
// not stranded.
func TestFailedReleaseErrorRetries(t *testing.T) {
	app := validApp("release-flaky")
	app.Status = claimHoldingStatus(vibedv1.PhaseClaiming)
	releases := 0
	r := newReconciler(t, app, func(r *Reconciler) {
		r.Claimer = releaseCountingClaimer{
			ensureErr:  ErrTemplateNotFound,
			releaseErr: errors.New("apiserver unavailable"),
			releases:   &releases,
		}
	})

	got, res := runOnce(t, r, app)
	if got.Status.Phase == vibedv1.PhaseFailed {
		t.Fatal("app parked in Failed although its claim was not released")
	}
	if res.RequeueAfter <= 0 {
		t.Errorf("release failure must requeue, got %v", res.RequeueAfter)
	}
	c := meta.FindStatusCondition(got.Status.Conditions, ConditionReady)
	if c == nil || c.Reason != ReasonTemplateMissing || !strings.Contains(c.Message, "releasing compute: apiserver unavailable") {
		t.Errorf("Ready condition = %+v", c)
	}
}

// TestAlreadyFailedDoesNotReleaseAgain: re-failing an app that is already
// Failed (it released on the way in) makes no further release calls.
func TestAlreadyFailedDoesNotReleaseAgain(t *testing.T) {
	app := validApp("still-broken")
	app.Spec.Source = vibedv1.Source{}
	app.Status = vibedv1.VibedAppStatus{Phase: vibedv1.PhaseFailed}
	releases := 0
	r := newReconciler(t, app, func(r *Reconciler) { r.Claimer = releaseCountingClaimer{releases: &releases} })

	got, _ := runOnce(t, r, app)
	if got.Status.Phase != vibedv1.PhaseFailed {
		t.Fatalf("phase = %q, want Failed", got.Status.Phase)
	}
	if releases != 0 {
		t.Errorf("ReleaseClaim calls = %d, want 0", releases)
	}
}

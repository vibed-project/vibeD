// Package controller implements the VibedApp reconciler.
//
// The reconciler owns the state machine from refactor.md §5.3:
//
//	Pending → Claiming → Starting → Ready
//	                              ↘ Suspended (after idle TTL, milestone F2)
//	                              ↘ Failed
//
// Milestone B1 lands the skeleton: spec validation, phase transitions,
// condition management, and Status patching. The real side-effects —
// creating SandboxClaim CRs, talking to vibed-agent's /ready, writing routes
// to vibed-router — are abstracted behind the Claimer and AgentProbe
// interfaces so later milestones can fill them in without touching the
// reconcile loop. Default implementations are stubs that return immediately.
package controller

import (
	"context"
	"crypto/sha256"
	"encoding/base32"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/controller-runtime/pkg/source"

	"github.com/vibed-project/vibeD/internal/meter"
	vibedv1 "github.com/vibed-project/vibeD/pkg/vibedapi/v1alpha1"
)

// Condition types written into VibedAppStatus.Conditions. Defined with the API
// types so controller and API consumers cannot drift; aliased here for the
// controller's existing call sites.
const (
	// ConditionReady is the headline condition: True once the app is
	// serving traffic, False otherwise.
	ConditionReady = vibedv1.ConditionReady

	// ConditionSourceValid is True when the spec's Source resolves to
	// exactly one of TarballRef or GitRef. Provides the user-visible reason
	// when validation fails.
	ConditionSourceValid = vibedv1.ConditionSourceValid
)

// Reason strings used in conditions. Keep short and machine-readable.
const (
	ReasonClaiming         = "Claiming"
	ReasonStarting         = "Starting"
	ReasonInjecting        = "Injecting"
	ReasonRunning          = "Running"
	ReasonSourceMissing    = "SourceMissing"
	ReasonSourceAmbiguous  = "SourceAmbiguous"
	ReasonClaimFailed      = "ClaimFailed"
	ReasonAgentUnreachable = "AgentUnreachable"
	ReasonInjectFailed     = "InjectFailed"
	ReasonServiceFailed    = "ServiceFailed"
	ReasonTemplateInvalid  = "TemplateInvalid"
	// ReasonTemplateValidationPending: the claim waits because the template's
	// image validity isn't known yet (see GateWait). Transient.
	ReasonTemplateValidationPending = "TemplateValidationPending"
	ReasonTemplateMissing           = "TemplateMissing"
	ReasonClaimRejected             = "ClaimRejected"
	ReasonSuspended                 = "Suspended"
)

// Claimer obtains a Sandbox for a VibedApp by creating (or reading) a
// SandboxClaim against the configured warm pool. EnsureClaim is the only
// method and is expected to be idempotent: calling it repeatedly for the
// same app returns the same claim and surfaces the current binding state.
//
// The bound==false return value is a normal first-class outcome — it means
// agent-sandbox hasn't bound a pod yet, not that anything went wrong. The
// reconciler requeues and tries again. err is reserved for real failures
// (transient API errors, etc.).
type Claimer interface {
	EnsureClaim(ctx context.Context, app *vibedv1.VibedApp) (bound bool, sandboxRef string, podIP string, err error)
	// ReleaseClaim deletes the app's SandboxClaim, returning its bound pod to
	// the warm pool. Used to suspend an app (free its compute). Idempotent: a
	// missing claim is not an error.
	ReleaseClaim(ctx context.Context, app *vibedv1.VibedApp) error
}

// AgentProbe checks whether vibed-agent at target ("host:port") has
// finished preparing the workspace and reports the user process is
// listening. Milestone C3 swaps in the real HTTP probe; the default
// DummyAgentProbe always returns ready=true.
type AgentProbe interface {
	IsReady(ctx context.Context, target string) (ready bool, err error)
}

// Injector pushes the user's source into a bound sandbox's vibed-agent
// (refactor.md §5.3 step 2): once the agent at target ("host:port") is
// healthy, the controller POSTs the source tarball URL so the agent pulls
// it into /workspace and starts the user process. Returns running=true once
// the process is up. The default DummyInjector reports running without a
// real agent (tests / no-op); the real HTTPInjector lives in inject.go.
//
// The app passed to Inject is a copy whose spec.source.tarballRef has already
// been resolved to a fetch URL (Reconciler.Sources), so implementations send
// it as-is and never see the durable stored reference.
type Injector interface {
	Inject(ctx context.Context, target string, app *vibedv1.VibedApp) (running bool, err error)
}

// FastLaneDeployer deploys a workerd fast-lane app: it pushes the worker
// script to the loader (no warm-pool claim, no microVM) and returns the
// in-cluster target ("host:port") the worker is reachable at. Remove tears
// it back down. The default DummyFastLaneDeployer errors, since the fast
// lane must be explicitly wired (cmd/vibed-controller supplies the real
// workerd-backed implementation). Like Injector, Deploy receives a copy of
// the app whose tarballRef is already a fetch URL.
type FastLaneDeployer interface {
	Deploy(ctx context.Context, app *vibedv1.VibedApp) (target string, err error)
	Remove(ctx context.Context, app *vibedv1.VibedApp) error
}

// FastLaneChecker is optionally implemented by a FastLaneDeployer whose
// workers can vanish underneath a Ready app (the workerd loader keeps them on
// a pod-local volume, so a replaced pod starts empty). Loaded reports whether
// the app's worker is currently loaded and the target it is reachable at.
// When the deployer implements it, Ready fast-lane apps are re-checked every
// FastLaneResync and redeployed if the worker is gone or moved.
type FastLaneChecker interface {
	Loaded(ctx context.Context, app *vibedv1.VibedApp) (target string, loaded bool, err error)
}

// FastLaneEvictor is optionally implemented by a FastLaneDeployer whose
// workers can be left behind on a runtime instance the app no longer lives
// on: the workerd loader shards apps by hash(app id) % replicas, so changing
// the replica count moves an app to another replica while the old one keeps
// serving (and, after a loader restart, restoring) its copy. RemoveStale
// unloads the app from the instance behind a former route target; it must be
// a no-op when that instance is where the app lives now.
type FastLaneEvictor interface {
	RemoveStale(ctx context.Context, app *vibedv1.VibedApp, target string) error
}

// DefaultFastLaneResync is how often a Ready fast-lane app is checked
// against its loader when Reconciler.FastLaneResync is unset.
const DefaultFastLaneResync = 60 * time.Second

// Router returns the externally resolvable URL for a Ready app. The
// default DeterministicRouter computes it from a stable hash of
// namespace/name with no side effects — vibed-router is the separate
// component that observes VibedApp.status.url and reconciles the actual
// Caddy route, so the controller's job here is to publish what the URL
// *will be*, not to make it routable.
type Router interface {
	Publish(ctx context.Context, app *vibedv1.VibedApp, sandboxRef string) (url string, err error)
}

// Reconciler reconciles VibedApp resources.
type Reconciler struct {
	client.Client
	Scheme *runtime.Scheme

	Claimer  Claimer
	Probe    AgentProbe
	Injector Injector
	Services ServiceManager
	Router   Router
	FastLane FastLaneDeployer
	// FastLaneResync is how often Ready fast-lane apps are re-checked against
	// the loader (only when FastLane implements FastLaneChecker). Defaults to
	// DefaultFastLaneResync.
	FastLaneResync time.Duration

	// Sources turns the durable spec.source.tarballRef into a fetch URL each
	// time the source is handed to an agent or the fast lane (for the s3
	// backend: a freshly pre-signed GET). Nil hands references out unchanged
	// (tests); vibed-controller always wires one.
	Sources SourceResolver

	// Gate hard-gates claims on bring-your-own base-image validation; the
	// default allows everything (no validation wired).
	Gate TemplateGate

	// Backends holds plugin runtime backends by name (see backend.go). The
	// built-in BackendAgentSandbox is always available and is served by the
	// Claimer/Probe/Injector/Services fields above; it must not appear here.
	Backends map[string]Backend

	// LaneBackends maps a lane to the backend that serves new apps on it.
	// Lanes not listed use BackendAgentSandbox.
	LaneBackends map[vibedv1.Lane]string

	// RequeueDelay is how often to re-check transitional phases when no
	// external signal triggers a reconcile. Defaults to 2s.
	RequeueDelay time.Duration

	// InjectGrace is how long the reconcile pass that launches an inject
	// waits for it to finish inline before going async (Injecting condition +
	// requeue). Fast injects complete within the window and keep the old
	// synchronous path's single-pass Starting→Ready hop; slow ones release
	// the worker after the grace elapses. Defaults to defaultInjectGrace.
	InjectGrace time.Duration

	// injects tracks in-flight asynchronous source injections (see
	// asyncinject.go). Lazily constructed by applyDefaults; SetupWithManager
	// binds its goroutine lifecycle to the manager so in-flight injects abort
	// on shutdown.
	injects *asyncInjector

	// Meter, when set, records app lifecycle usage events on Ready/stopped
	// transitions (a ready→stopped pair bounds a billable runtime interval).
	// nil disables lifecycle metering.
	Meter meter.Sink

	// Health, when set, keeps checking Ready apps whose backend can report
	// health and maintains their Available condition (see health.go). nil
	// turns the checks off.
	Health *HealthMonitor
	// AgentStatus, when set, lets Health check apps on the built-in
	// agent-sandbox backend through vibed-agent's /status.
	AgentStatus AgentStatusReader

	// staleWorkers holds, per fast-lane app (types.NamespacedName), the
	// staleWorker a redeploy left on its former route target, until
	// FastLaneEvictor removes it (see evictStaleWorker). In memory only: a
	// controller restart in the grace window leaves that one copy running.
	staleWorkers sync.Map
}

// staleWorker is a former fast-lane route target still holding the app's
// worker, and the earliest time it may be removed.
type staleWorker struct {
	target    string
	notBefore time.Time
}

// maxConcurrentReconciles is the controller's worker count. Injection runs
// asynchronously (see asyncinject.go), so workers are never parked on the
// slow /inject HTTP call; a small pool still helps when many apps progress at
// once (claim churn, probe fan-out) without overwhelming the API server or
// warm pools. Tune up if deploy latency degrades under churn.
const maxConcurrentReconciles = 4

// SetupWithManager registers the reconciler with the manager. The
// SandboxClaim watch ensures status changes on the claim
// (agent-sandbox binding a pod, the pod becoming Ready) wake the
// VibedApp reconciler immediately instead of relying on RequeueAfter
// polling. The mapping is name-based: SandboxClaim and its owning
// VibedApp share namespace/name by convention (see SandboxClaimer).
func (r *Reconciler) SetupWithManager(mgr ctrl.Manager) error {
	r.applyDefaults()

	// Bind the async-inject tracker to the manager's lifecycle: launched
	// injects derive their contexts from the manager context (NOT a reconcile
	// context, which is cancelled the moment Reconcile returns), so they
	// survive across reconcile passes but abort promptly on shutdown.
	if err := mgr.Add(manager.RunnableFunc(r.injects.run)); err != nil {
		return err
	}
	if r.injects.completed == nil {
		r.injects.completed = make(chan event.GenericEvent, 256)
	}

	claimGVKType := &unstructured.Unstructured{}
	claimGVKType.SetGroupVersionKind(SandboxClaimGVK)

	b := ctrl.NewControllerManagedBy(mgr)
	if r.Health != nil {
		RegisterAppHealthMetrics()
		if err := mgr.Add(manager.RunnableFunc(func(ctx context.Context) error { return r.Health.run(ctx, r) })); err != nil {
			return err
		}
		b = b.WatchesRawSource(source.Channel(r.Health.events, &handler.EnqueueRequestForObject{}))
	}
	return b.
		// GenerationChangedPredicate drops the reconciles triggered by our own
		// Status().Update writes (status is a subresource, so it does not bump
		// metadata.generation): the SandboxClaim watch and RequeueAfter already
		// cover status-driven progression, so those extra passes are pure churn.
		For(&vibedv1.VibedApp{}, builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		Watches(
			claimGVKType,
			handler.EnqueueRequestsFromMapFunc(claimToVibedApp),
		).
		// A small worker pool keeps unrelated apps progressing concurrently;
		// slow /inject calls no longer park workers at all (asyncinject.go).
		// A finished background inject reconciles its app at once.
		WatchesRawSource(source.Channel(r.injects.completed, &handler.EnqueueRequestForObject{})).
		WithOptions(controller.Options{MaxConcurrentReconciles: maxConcurrentReconciles}).
		Named("vibedapp").
		Complete(r)
}

// claimToVibedApp maps a SandboxClaim event to the same-name VibedApp
// in the same namespace. SandboxClaimer enforces this naming on creation.
func claimToVibedApp(_ context.Context, obj client.Object) []reconcile.Request {
	return []reconcile.Request{
		{NamespacedName: types.NamespacedName{
			Name:      obj.GetName(),
			Namespace: obj.GetNamespace(),
		}},
	}
}

// applyDefaults lazily fills in stub Claimer/Probe/Router and a non-zero
// RequeueDelay so unit tests that construct Reconciler directly (bypassing
// SetupWithManager) still behave correctly.
func (r *Reconciler) applyDefaults() {
	if r.Claimer == nil {
		r.Claimer = DummyClaimer{}
	}
	if r.Probe == nil {
		r.Probe = DummyAgentProbe{}
	}
	if r.Injector == nil {
		r.Injector = DummyInjector{}
	}
	if r.Services == nil {
		r.Services = DummyServiceManager{}
	}
	if r.Router == nil {
		r.Router = DeterministicRouter{Domain: "vibed.example.com"}
	}
	if r.FastLane == nil {
		r.FastLane = DummyFastLaneDeployer{}
	}
	if r.Gate == nil {
		r.Gate = AllowAllTemplateGate{}
	}
	if r.RequeueDelay == 0 {
		r.RequeueDelay = 2 * time.Second
	}
	if r.FastLaneResync <= 0 {
		r.FastLaneResync = DefaultFastLaneResync
	}
	if r.InjectGrace == 0 {
		r.InjectGrace = defaultInjectGrace
	}
	if r.injects == nil {
		// Closure (not r.Injector directly) so the tracker follows a test's
		// later Injector override.
		r.injects = newAsyncInjector(func(ctx context.Context, target string, app *vibedv1.VibedApp) (bool, error) {
			_, b, err := r.backendFor(app)
			if err != nil {
				return false, err
			}
			// Resolved per attempt, so a re-inject long after the upload
			// (pod replacement, resume, rollback) gets a fresh URL.
			src, err := r.withFetchURL(ctx, app)
			if err != nil {
				return false, err
			}
			return b.Inject(ctx, target, src)
		})
	}
}

// maxRequeueDelay caps the exponential backoff for transitional-phase requeues.
const maxRequeueDelay = 60 * time.Second

// transitionalRequeueAfter returns a capped exponential backoff for re-checking
// an app that's still working toward Ready. It starts at RequeueDelay and
// doubles for every RequeueDelay of elapsed not-Ready time, so a brief
// transition re-checks promptly while an app wedged in Claiming (warm pool
// exhausted) or Starting (slow agent) backs off toward maxRequeueDelay instead
// of hot-polling every RequeueDelay forever (#70). The SandboxClaim watch still
// delivers the real Claiming->Ready wakeup, so a longer safety-net requeue does
// not slow genuine progress.
func (r *Reconciler) transitionalRequeueAfter(app *vibedv1.VibedApp) time.Duration {
	base := r.RequeueDelay
	if base <= 0 {
		base = 2 * time.Second
	}
	d := base
	for periods := int(notReadyFor(app, time.Now()) / base); periods > 0 && d < maxRequeueDelay; periods-- {
		d *= 2
	}
	if d > maxRequeueDelay {
		d = maxRequeueDelay
	}
	return d
}

// notReadyFor reports how long app's Ready condition has been non-True (0 when
// it has no Ready condition yet or is currently Ready). setCondition only bumps
// LastTransitionTime when the status flips, so this measures continuous
// not-Ready time across the transitional phases, which is the right "how long
// stuck" signal for backoff.
func notReadyFor(app *vibedv1.VibedApp, now time.Time) time.Duration {
	for _, c := range app.Status.Conditions {
		if c.Type != ConditionReady {
			continue
		}
		if c.Status == metav1.ConditionTrue || c.LastTransitionTime.IsZero() {
			return 0
		}
		if d := now.Sub(c.LastTransitionTime.Time); d > 0 {
			return d
		}
		return 0
	}
	return 0
}

// Reconcile drives the state machine forward by one step.
func (r *Reconciler) Reconcile(ctx context.Context, req reconcile.Request) (reconcile.Result, error) {
	r.applyDefaults()
	logger := log.FromContext(ctx).WithValues("vibedapp", req.NamespacedName)

	var app vibedv1.VibedApp
	if err := r.Get(ctx, req.NamespacedName, &app); err != nil {
		// Either deleted or transient API error — ignore-not-found and let
		// controller-runtime retry the latter with backoff.
		if apierrors.IsNotFound(err) {
			r.Health.forget(req.NamespacedName)
		}
		return reconcile.Result{}, client.IgnoreNotFound(err)
	}

	// Don't reconcile objects that have been deleted; the controller does
	// no finalizer-protected cleanup in B1 (the only K8s side-effect is the
	// Sandbox CR, which agent-sandbox cleans up via ownerRefs when wired in
	// milestone C).
	if app.DeletionTimestamp != nil {
		// Drop (and cancel) any in-flight inject; its result has no app to
		// drive anymore.
		r.injects.forget(app.UID)
		r.Health.forget(req.NamespacedName)
		if res, err := r.finalizeBackend(ctx, &app); err != nil || !res.IsZero() {
			return res, err
		}
		return r.finalizeFastLane(ctx, &app)
	}

	// Snapshot status so we only patch if something changed.
	before := app.Status.DeepCopy()

	// Backoff for any transitional-phase requeue below, derived from how long
	// the app has already been non-Ready (see transitionalRequeueAfter).
	requeueAfter := r.transitionalRequeueAfter(&app)

	// Validation gate. Failure here is terminal until the user updates spec.
	if err := validateSpec(&app.Spec); err != nil {
		setCondition(&app, ConditionSourceValid, metav1.ConditionFalse, reasonFromErr(err), err.Error())
		// The spec may have turned invalid under an app that already holds
		// compute; release it through the app's backend if one resolves (an
		// unresolvable backend has nothing this controller could release).
		var backend Backend
		if !isWorkerdFastLane(&app) {
			_, backend, _ = r.backendFor(&app)
		}
		return r.fail(ctx, &app, before, backend, reasonFromErr(err), "spec is invalid")
	}
	setCondition(&app, ConditionSourceValid, metav1.ConditionTrue, "Valid", "")

	// Resolve the runtime backend once and record it, so a later change to
	// the lane mapping never moves a running app. The workerd fast lane is
	// not a Backend; it only records its name.
	var backend Backend
	if isWorkerdFastLane(&app) {
		app.Status.Backend = BackendWorkerd
	} else {
		name, b, err := r.backendFor(&app)
		if err != nil {
			// Not terminal: the operator can fix the controller's backends.
			setCondition(&app, ConditionReady, metav1.ConditionFalse, ReasonBackendUnavailable, err.Error())
			logger.Info("runtime backend unavailable; will retry", "backend", name)
			if perr := r.patchStatusIfChanged(ctx, &app, before); perr != nil {
				return reconcile.Result{}, perr
			}
			return reconcile.Result{RequeueAfter: requeueAfter}, nil
		}
		if _, hook := b.(BackendFinalizerHook); hook && name != BackendAgentSandbox &&
			!controllerutil.ContainsFinalizer(&app, BackendFinalizer) {
			// Before touching status: Update returns the stored object and
			// would overwrite in-memory status changes.
			controllerutil.AddFinalizer(&app, BackendFinalizer)
			if err := r.Update(ctx, &app); err != nil {
				return reconcile.Result{}, client.IgnoreNotFound(err)
			}
		}
		app.Status.Backend = name
		backend = b
	}

	// Suspend/restore intent. spec.suspended is the declarative desired state:
	// when set, the backing compute is released and the app parked in
	// Suspended; clearing it re-enters the normal claim/deploy machine. Handled
	// before the lane split because both lanes can be suspended.
	if handled, res, err := r.reconcileSuspension(ctx, &app, before, backend); handled {
		return res, err
	}

	// Fast lane (workerd): there's no warm-pool claim or agent — the loader
	// injects the worker script directly — so the whole lifecycle collapses
	// into one deploy step handled separately from the general-lane state
	// machine below.
	if isWorkerdFastLane(&app) {
		// The worker lives outside Kubernetes (a script on the loader's disk),
		// so nothing cascades on delete: hold the CR with a finalizer until
		// the worker is unloaded, or a deleted app keeps serving.
		if r.FastLane != nil && !controllerutil.ContainsFinalizer(&app, FastLaneFinalizer) {
			controllerutil.AddFinalizer(&app, FastLaneFinalizer)
			if err := r.Update(ctx, &app); err != nil {
				return reconcile.Result{}, client.IgnoreNotFound(err)
			}
			// Update returned the stored object; re-apply in-memory status.
			app.Status.Backend = BackendWorkerd
		}
		return r.reconcileFastLane(ctx, &app, before)
	}

	// Phase transitions. Each case is a single hop; we requeue rather than
	// loop here so each step is observable in status before the next runs.
	switch app.Status.Phase {
	case "", vibedv1.PhasePending:
		app.Status.Phase = vibedv1.PhaseClaiming
		setCondition(&app, ConditionReady, metav1.ConditionFalse, ReasonClaiming, "waiting on warm pool")
		return r.finish(ctx, &app, before, true)

	case vibedv1.PhaseClaiming:
		// Gate on BYO base-image validation. A recorded failure (wrong
		// language / missing runtime / no agent) is terminal — the user must
		// fix the image or the operator the slot config. A slot whose
		// validity isn't known yet (pool not Ready, awaiting re-validation)
		// holds the app in Claiming and retries; it must never fail the app.
		// The gate keys on the pool name, so check the canonical template
		// (an app may still say the deprecated static-nginx).
		switch decision, reason := r.Gate.Check(ctx, vibedv1.CanonicalTemplate(app.Spec.Runtime.Template)); decision {
		case GateDeny:
			logger.Info("blocking claim: template image invalid", "template", app.Spec.Runtime.Template, "reason", reason)
			return r.fail(ctx, &app, before, backend, ReasonTemplateInvalid,
				fmt.Sprintf("template %q image failed validation: %s", app.Spec.Runtime.Template, reason))
		case GateWait:
			setCondition(&app, ConditionReady, metav1.ConditionFalse, ReasonTemplateValidationPending,
				fmt.Sprintf("template %q is waiting on image validation: %s", app.Spec.Runtime.Template, reason))
			logger.Info("holding claim: template validation pending", "template", app.Spec.Runtime.Template, "reason", reason)
			if perr := r.patchStatusIfChanged(ctx, &app, before); perr != nil {
				return reconcile.Result{}, perr
			}
			return reconcile.Result{RequeueAfter: requeueAfter}, nil
		}
		bound, sandboxRef, podIP, err := backend.EnsureClaim(ctx, &app)
		if errors.Is(err, ErrTemplateNotFound) {
			// No warm pool backs this slot — terminal, don't retry forever.
			logger.Info("no warm pool for template; failing", "template", app.Spec.Runtime.Template)
			return r.fail(ctx, &app, before, backend, ReasonTemplateMissing, err.Error())
		}
		if errors.Is(err, ErrClaimRejected) {
			// The backend can never run this spec — terminal until it changes.
			logger.Info("runtime backend rejected the app; failing", "error", err)
			return r.fail(ctx, &app, before, backend, ReasonClaimRejected, err.Error())
		}
		if err != nil {
			setCondition(&app, ConditionReady, metav1.ConditionFalse, ReasonClaimFailed, err.Error())
			logger.Info("claim failed; will retry", "error", err)
			if perr := r.patchStatusIfChanged(ctx, &app, before); perr != nil {
				return reconcile.Result{}, perr
			}
			return reconcile.Result{RequeueAfter: requeueAfter}, nil
		}
		if !bound {
			// SandboxClaim exists but agent-sandbox hasn't bound a pod yet.
			// Stay in Claiming; the Watches() on SandboxClaim wakes us when
			// it does, and the periodic requeue is a backstop.
			setCondition(&app, ConditionReady, metav1.ConditionFalse, ReasonClaiming, "waiting on warm pool")
			if perr := r.patchStatusIfChanged(ctx, &app, before); perr != nil {
				return reconcile.Result{}, perr
			}
			return reconcile.Result{RequeueAfter: requeueAfter}, nil
		}
		app.Status.SandboxRef = sandboxRef
		app.Status.PodIP = podIP
		app.Status.Phase = vibedv1.PhaseStarting
		setCondition(&app, ConditionReady, metav1.ConditionFalse, ReasonStarting, "waiting for agent")
		return r.finish(ctx, &app, before, true)

	case vibedv1.PhaseStarting:
		target := agentTarget(backend, &app)
		if target == "" {
			// Should not happen — Claiming → Starting only on bound claim.
			// Drop back to Claiming and let the next loop figure it out.
			// Phase regression: any in-flight inject targets a pod we no
			// longer know about, so drop it.
			r.injects.forget(app.UID)
			app.Status.Phase = vibedv1.PhaseClaiming
			return r.finish(ctx, &app, before, true)
		}
		ready, err := backend.IsReady(ctx, target)
		if err != nil {
			setCondition(&app, ConditionReady, metav1.ConditionFalse, ReasonAgentUnreachable, err.Error())
			if perr := r.patchStatusIfChanged(ctx, &app, before); perr != nil {
				return reconcile.Result{}, perr
			}
			return reconcile.Result{RequeueAfter: requeueAfter}, nil
		}
		if !ready {
			// Agent reachable but user process not yet listening — requeue
			// without rewriting status (nothing changed).
			return reconcile.Result{RequeueAfter: requeueAfter}, nil
		}
		// Agent is up — inject the user's source (refactor.md §5.3 step 2).
		// The agent pulls the tarball from spec.source.tarballRef and starts
		// the user process. Idempotent: re-injecting on a requeue replaces
		// the running process.
		//
		// The agent's /inject is synchronous server-side (up to 60s), so the
		// call runs in a tracked goroutine (asyncinject.go) instead of parking
		// this worker; a completed attempt surfaces exactly the transitions
		// the old synchronous call did, below.
		state, injected := r.injects.step(app.UID, injectToken(&app, target), target, &app, r.InjectGrace)
		if state == injectInflight {
			setCondition(&app, ConditionReady, metav1.ConditionFalse, ReasonInjecting, "injecting source into sandbox")
			if perr := r.patchStatusIfChanged(ctx, &app, before); perr != nil {
				return reconcile.Result{}, perr
			}
			return reconcile.Result{RequeueAfter: requeueAfter}, nil
		}
		if injected.err != nil {
			setCondition(&app, ConditionReady, metav1.ConditionFalse, ReasonInjectFailed, injected.err.Error())
			if perr := r.patchStatusIfChanged(ctx, &app, before); perr != nil {
				return reconcile.Result{}, perr
			}
			return reconcile.Result{RequeueAfter: requeueAfter}, nil
		}
		if !injected.running {
			setCondition(&app, ConditionReady, metav1.ConditionFalse, ReasonStarting, "user process starting")
			if perr := r.patchStatusIfChanged(ctx, &app, before); perr != nil {
				return reconcile.Result{}, perr
			}
			return reconcile.Result{RequeueAfter: requeueAfter}, nil
		}
		// Publish a stable upstream for the router: a per-app Service that
		// re-selects the bound pod across restarts, so the route doesn't go
		// stale when the Sandbox pod's IP changes.
		routeTarget, err := backend.EnsureService(ctx, &app)
		if err != nil {
			setCondition(&app, ConditionReady, metav1.ConditionFalse, ReasonServiceFailed, err.Error())
			if perr := r.patchStatusIfChanged(ctx, &app, before); perr != nil {
				return reconcile.Result{}, perr
			}
			return reconcile.Result{RequeueAfter: requeueAfter}, nil
		}
		app.Status.RouteTarget = routeTarget
		url, err := r.Router.Publish(ctx, &app, app.Status.SandboxRef)
		if err != nil {
			setCondition(&app, ConditionReady, metav1.ConditionFalse, "RouterFailed", err.Error())
			if perr := r.patchStatusIfChanged(ctx, &app, before); perr != nil {
				return reconcile.Result{}, perr
			}
			return reconcile.Result{RequeueAfter: requeueAfter}, nil
		}
		app.Status.URL = url
		app.Status.Phase = vibedv1.PhaseReady
		now := metav1.Now()
		app.Status.LastDeployedAt = &now
		// The inject just consumed was keyed on this generation (injectToken),
		// so this is the spec now running.
		app.Status.ObservedGeneration = app.Generation
		setCondition(&app, ConditionReady, metav1.ConditionTrue, ReasonRunning, "user process listening")
		return r.finish(ctx, &app, before, false)

	case vibedv1.PhaseReady:
		// Detect Sandbox pod recreation. The SandboxClaim watch wakes us when
		// agent-sandbox rebinds a replacement pod (new IP, fresh empty
		// workspace). The per-app Service already follows the new pod, so
		// routing stays valid — but the workspace lost the injected source, so
		// the user process won't be listening. Drop back to Starting to
		// re-probe + re-inject; the unchanged route serves again once it's up.
		bound, sandboxRef, podIP, err := backend.EnsureClaim(ctx, &app)
		// A backend without pod IPs (an out-of-tree one) signals a new
		// sandbox for the app by a new sandboxRef instead.
		replaced := podIP != "" && podIP != app.Status.PodIP ||
			podIP == "" && sandboxRef != "" && app.Status.SandboxRef != "" && sandboxRef != app.Status.SandboxRef
		if err == nil && bound && replaced {
			logger.Info("sandbox replaced; re-injecting", "oldPodIP", app.Status.PodIP, "newPodIP", podIP, "oldSandboxRef", app.Status.SandboxRef, "newSandboxRef", sandboxRef)
			app.Status.PodIP = podIP
			app.Status.SandboxRef = sandboxRef
			app.Status.Phase = vibedv1.PhaseStarting
			setCondition(&app, ConditionReady, metav1.ConditionFalse, ReasonStarting, "sandbox replaced; re-injecting source")
			return r.finish(ctx, &app, before, true)
		}
		// Detect a redeploy or rollback: the API rewrote spec (a new
		// spec.source.tarballRef per version), bumping generation. Same pod,
		// so drop back to Starting and re-inject; the agent replaces the
		// running process.
		if redeployed(&app) {
			logger.Info("spec changed; re-injecting", "observedGeneration", app.Status.ObservedGeneration, "generation", app.Generation)
			app.Status.Phase = vibedv1.PhaseStarting
			setCondition(&app, ConditionReady, metav1.ConditionFalse, ReasonStarting, "spec changed; re-injecting source")
			return r.finish(ctx, &app, before, true)
		}
		return r.finish(ctx, &app, before, false)

	case vibedv1.PhaseFailed:
		// Terminal until the spec changes: a redeploy after a failure (say a
		// template that had no warm pool) starts over. Failures recorded by a
		// controller that did not track generation carry 0 and stay put.
		if app.Status.ObservedGeneration != 0 && app.Generation != app.Status.ObservedGeneration {
			logger.Info("spec changed after failure; retrying", "generation", app.Generation)
			r.injects.forget(app.UID)
			app.Status.Phase = vibedv1.PhasePending
			return r.finish(ctx, &app, before, true)
		}
		return reconcile.Result{}, nil

	case vibedv1.PhaseSuspended:
		// Steady state until spec.suspended is cleared (reconcileSuspension);
		// the restore re-injects the then-current spec.
		return reconcile.Result{}, nil
	}

	logger.Info("unknown phase; treating as Pending", "phase", app.Status.Phase)
	app.Status.Phase = vibedv1.PhasePending
	return r.finish(ctx, &app, before, true)
}

// reconcileSuspension drives the declarative spec.suspended toggle. It returns
// handled=true (and the reconcile result) when it owns this pass:
//   - suspended and not yet Suspended → release the backing compute (the
//     SandboxClaim, or the workerd worker), clear the pod/route status, and
//     park in Suspended.
//   - suspended and already Suspended → steady state, nothing to do.
//   - not suspended but currently Suspended → flip to Claiming so the normal
//     machine re-claims a pod and re-injects source (restore).
//
// When the app is neither suspended nor currently Suspended it returns
// handled=false and the caller continues normal reconciliation.
//
// backend is the app's resolved Backend, nil for the workerd fast lane.
func (r *Reconciler) reconcileSuspension(ctx context.Context, app *vibedv1.VibedApp, before *vibedv1.VibedAppStatus, backend Backend) (bool, reconcile.Result, error) {
	logger := log.FromContext(ctx)
	requeueAfter := r.transitionalRequeueAfter(app)

	if app.Spec.Suspended {
		if app.Status.Phase == vibedv1.PhaseSuspended {
			return true, reconcile.Result{}, nil // already parked
		}
		if relErr := r.releaseCompute(ctx, app, backend); relErr != nil {
			setCondition(app, ConditionReady, metav1.ConditionFalse, ReasonSuspended, "releasing compute: "+relErr.Error())
			if perr := r.patchStatusIfChanged(ctx, app, before); perr != nil {
				return true, reconcile.Result{}, perr
			}
			return true, reconcile.Result{RequeueAfter: requeueAfter}, nil
		}
		// The compute is gone; an in-flight inject (if any) targets a released
		// pod and must not resurface after restore.
		r.injects.forget(app.UID)
		app.Status.PodIP = ""
		app.Status.SandboxRef = ""
		app.Status.RouteTarget = ""
		app.Status.Phase = vibedv1.PhaseSuspended
		setCondition(app, ConditionReady, metav1.ConditionFalse, ReasonSuspended, "app suspended; compute released")
		logger.Info("suspended app; released compute")
		res, err := r.finish(ctx, app, before, false)
		return true, res, err
	}

	// Not suspended. If we're parked in Suspended, restore by re-entering the
	// claim machine; otherwise let normal reconciliation proceed.
	if app.Status.Phase == vibedv1.PhaseSuspended {
		app.Status.Phase = vibedv1.PhaseClaiming
		setCondition(app, ConditionReady, metav1.ConditionFalse, ReasonClaiming, "restoring; re-claiming warm pool")
		logger.Info("restoring suspended app; re-claiming")
		res, err := r.finish(ctx, app, before, true)
		return true, res, err
	}

	return false, reconcile.Result{}, nil
}

// releaseCompute releases what backs app: the workerd worker on the fast
// lane, the warm-pool SandboxClaim (via backend) otherwise. Idempotent; a nil
// backend (unresolvable) or an unwired fast lane has nothing to release.
func (r *Reconciler) releaseCompute(ctx context.Context, app *vibedv1.VibedApp, backend Backend) error {
	if isWorkerdFastLane(app) {
		if r.FastLane == nil {
			return nil
		}
		return r.FastLane.Remove(ctx, app)
	}
	if backend == nil {
		return nil
	}
	return backend.ReleaseClaim(ctx, app)
}

// fail parks app in Failed with Ready=False/reason. Failed is terminal until
// the spec changes, so the app's compute is released first: an app can own a
// SandboxClaim before it fails (the claim is created on the first Claiming
// pass, the gate or template check can fail a later one), and a claim kept by
// an app that will never run pins a warm-pool pod. The pod/route status is
// cleared to match, as on suspend.
//
// If the release fails the app is not parked yet: the condition records the
// failure and the pass is retried, so the claim cannot be stranded behind a
// terminal phase. An app that already was Failed released on the way in.
func (r *Reconciler) fail(ctx context.Context, app *vibedv1.VibedApp, before *vibedv1.VibedAppStatus, backend Backend, reason, msg string) (reconcile.Result, error) {
	if before.Phase != vibedv1.PhaseFailed {
		if err := r.releaseCompute(ctx, app, backend); err != nil {
			setCondition(app, ConditionReady, metav1.ConditionFalse, reason, msg+"; releasing compute: "+err.Error())
			log.FromContext(ctx).Info("failing app; compute release failed, will retry", "error", err)
			if perr := r.patchStatusIfChanged(ctx, app, before); perr != nil {
				return reconcile.Result{}, perr
			}
			return reconcile.Result{RequeueAfter: r.transitionalRequeueAfter(app)}, nil
		}
	}
	// Any in-flight inject targets the released pod.
	r.injects.forget(app.UID)
	app.Status.PodIP = ""
	app.Status.SandboxRef = ""
	app.Status.RouteTarget = ""
	setCondition(app, ConditionReady, metav1.ConditionFalse, reason, msg)
	app.Status.Phase = vibedv1.PhaseFailed
	app.Status.ObservedGeneration = app.Generation
	return r.finish(ctx, app, before, false)
}

// WorkerdTemplate is the template name the classifier emits for fast-lane
// worker scripts (worker.js / wrangler.toml). Kept in sync with
// internal/classifier.TemplateWorkerd.
const WorkerdTemplate = "workerd"

// isWorkerdFastLane reports whether the app takes the workerd fast lane
// (not the static fast lane, which still runs on a Sandbox pod).
func isWorkerdFastLane(app *vibedv1.VibedApp) bool {
	return app.Spec.Runtime.Lane == vibedv1.LaneFast && app.Spec.Runtime.Template == WorkerdTemplate
}

// reconcileFastLane drives a workerd app to Ready in a single step: push the
// script to the loader, record the returned target, publish the route. There's
// no Claiming/Starting — workerd is always running, so a successful deploy is
// immediately Ready.
// FastLaneFinalizer holds a fast-lane VibedApp's deletion until its worker has
// been unloaded from the shared workerd runtime.
const FastLaneFinalizer = "vibed.dev/fastlane-worker"

// finalizeFastLane unloads a deleted fast-lane app's worker and then releases
// the finalizer. Apps without the finalizer (general lane, or pre-upgrade fast
// lane apps) are left to Kubernetes. A Remove failure is returned so
// controller-runtime retries with backoff; the CR stays visible (Terminating)
// meanwhile, which is the honest state — the worker is still loaded.
func (r *Reconciler) finalizeFastLane(ctx context.Context, app *vibedv1.VibedApp) (reconcile.Result, error) {
	if !controllerutil.ContainsFinalizer(app, FastLaneFinalizer) {
		return reconcile.Result{}, nil
	}
	if r.FastLane != nil {
		if err := r.FastLane.Remove(ctx, app); err != nil {
			return reconcile.Result{}, fmt.Errorf("unload fast-lane worker for deleted app: %w", err)
		}
		if err := r.evictStaleWorker(ctx, app, true); err != nil {
			return reconcile.Result{}, err
		}
	}
	controllerutil.RemoveFinalizer(app, FastLaneFinalizer)
	if err := r.Update(ctx, app); err != nil {
		return reconcile.Result{}, client.IgnoreNotFound(err)
	}
	return reconcile.Result{}, nil
}

// finalizeBackend lets a plugin backend release what it created for a deleted
// app (BackendFinalizerHook), then drops BackendFinalizer. A zero result and
// nil error mean "nothing to do here, continue". If the backend is no longer
// registered the app stays Terminating, which is the honest state: its
// resources may still exist.
func (r *Reconciler) finalizeBackend(ctx context.Context, app *vibedv1.VibedApp) (reconcile.Result, error) {
	if !controllerutil.ContainsFinalizer(app, BackendFinalizer) {
		return reconcile.Result{}, nil
	}
	name, b, err := r.backendFor(app)
	if err != nil {
		return reconcile.Result{}, fmt.Errorf("finalize app on runtime backend %q: %w", name, err)
	}
	if hook, ok := b.(BackendFinalizerHook); ok {
		if err := hook.Finalize(ctx, app); err != nil {
			return reconcile.Result{}, fmt.Errorf("finalize app on runtime backend %q: %w", name, err)
		}
	}
	controllerutil.RemoveFinalizer(app, BackendFinalizer)
	if err := r.Update(ctx, app); err != nil {
		return reconcile.Result{}, client.IgnoreNotFound(err)
	}
	return reconcile.Result{}, nil
}

func (r *Reconciler) reconcileFastLane(ctx context.Context, app *vibedv1.VibedApp, before *vibedv1.VibedAppStatus) (reconcile.Result, error) {
	requeueAfter := r.transitionalRequeueAfter(app)
	// Steady state: nothing to do once Ready unless the spec moved on (a
	// redeploy or rollback) or the worker is no longer loaded. The loader
	// Deploy below is idempotent and replaces the running worker, so a
	// redeploy just re-runs it.
	if app.Status.Phase == vibedv1.PhaseReady {
		if redeployed(app) {
			log.FromContext(ctx).Info("spec changed; redeploying worker", "observedGeneration", app.Status.ObservedGeneration, "generation", app.Generation)
		} else if gone, res, err := r.fastLaneWorkerGone(ctx, app, before); !gone {
			return res, err
		}
	}

	src, err := r.withFetchURL(ctx, app)
	var target string
	if err == nil {
		target, err = r.FastLane.Deploy(ctx, src)
	}
	if err != nil {
		app.Status.Phase = vibedv1.PhaseClaiming
		setCondition(app, ConditionReady, metav1.ConditionFalse, ReasonClaimFailed, err.Error())
		if perr := r.patchStatusIfChanged(ctx, app, before); perr != nil {
			return reconcile.Result{}, perr
		}
		return reconcile.Result{RequeueAfter: requeueAfter}, nil
	}

	url, err := r.Router.Publish(ctx, app, target)
	if err != nil {
		setCondition(app, ConditionReady, metav1.ConditionFalse, "RouterFailed", err.Error())
		if perr := r.patchStatusIfChanged(ctx, app, before); perr != nil {
			return reconcile.Result{}, perr
		}
		return reconcile.Result{RequeueAfter: requeueAfter}, nil
	}

	// RouteTarget carries the routable upstream. For the fast lane it's the
	// workerd replica's host:port (the loader's assigned socket); there's no
	// Sandbox pod, so PodIP stays empty.
	prevTarget := app.Status.RouteTarget
	app.Status.RouteTarget = target
	app.Status.URL = url
	app.Status.Phase = vibedv1.PhaseReady
	now := metav1.Now()
	app.Status.LastDeployedAt = &now
	app.Status.ObservedGeneration = app.Generation
	setCondition(app, ConditionReady, metav1.ConditionTrue, ReasonRunning, "worker deployed")
	res, err := r.fastLaneSteady(ctx, app, before)
	if err == nil && prevTarget != "" && prevTarget != target {
		r.noteStaleWorker(app, prevTarget)
	}
	return res, err
}

// noteStaleWorker remembers that app's worker may still be loaded at its
// former route target. It is not removed here: the router moves traffic only
// once it observes the new status.routeTarget, so the old worker keeps serving
// until then. evictStaleWorker removes it on a later resync pass, at least one
// FastLaneResync from now.
func (r *Reconciler) noteStaleWorker(app *vibedv1.VibedApp, target string) {
	if _, ok := r.FastLane.(FastLaneEvictor); !ok {
		return
	}
	key := types.NamespacedName{Namespace: app.Namespace, Name: app.Name}
	r.staleWorkers.Store(key, staleWorker{target: target, notBefore: time.Now().Add(r.FastLaneResync)})
}

// evictStaleWorker removes the worker a redeploy left on app's former route
// target once its grace has passed. force skips the grace (the app is being
// deleted, so nothing routes to it any more). A failed removal is kept for the
// next pass and returned.
func (r *Reconciler) evictStaleWorker(ctx context.Context, app *vibedv1.VibedApp, force bool) error {
	evictor, ok := r.FastLane.(FastLaneEvictor)
	if !ok {
		return nil
	}
	key := types.NamespacedName{Namespace: app.Namespace, Name: app.Name}
	v, ok := r.staleWorkers.Load(key)
	if !ok {
		return nil
	}
	stale := v.(staleWorker)
	if !force && time.Now().Before(stale.notBefore) {
		return nil
	}
	if err := evictor.RemoveStale(ctx, app, stale.target); err != nil {
		return fmt.Errorf("remove fast-lane worker from former target %s: %w", stale.target, err)
	}
	r.staleWorkers.CompareAndDelete(key, v)
	log.FromContext(ctx).Info("removed fast-lane worker from former target", "target", stale.target)
	return nil
}

// fastLaneCheckTimeout bounds the loader check below, which runs on a
// reconcile worker: an unreachable loader must not hold up other apps.
const fastLaneCheckTimeout = 5 * time.Second

// fastLaneWorkerGone checks a Ready fast-lane app against its loader. The
// worker lives outside Kubernetes on a pod-local volume: when the loader's
// pod is replaced (eviction, node drain, chart upgrade) it comes back empty
// while the VibedApp still says Ready, and no watch event fires. gone=true
// means the worker is missing or reachable elsewhere and the caller should
// redeploy; otherwise res/err are the reconcile result to return. A failed
// check (loader unreachable) is not treated as gone: the next resync retries,
// rather than flapping the app on a transient error.
func (r *Reconciler) fastLaneWorkerGone(ctx context.Context, app *vibedv1.VibedApp, before *vibedv1.VibedAppStatus) (gone bool, res reconcile.Result, err error) {
	checker, ok := r.FastLane.(FastLaneChecker)
	if !ok {
		res, err = r.finish(ctx, app, before, false)
		return false, res, err
	}
	cctx, cancel := context.WithTimeout(ctx, fastLaneCheckTimeout)
	target, loaded, cerr := checker.Loaded(cctx, app)
	cancel()
	switch {
	case cerr != nil:
		log.FromContext(ctx).Error(cerr, "fast-lane worker check failed; retrying at next resync")
	case !loaded:
		log.FromContext(ctx).Info("fast-lane worker no longer loaded (loader restarted?); redeploying")
		return true, reconcile.Result{}, nil
	case target != app.Status.RouteTarget:
		log.FromContext(ctx).Info("fast-lane worker moved; redeploying to refresh route target", "was", app.Status.RouteTarget, "now", target)
		return true, reconcile.Result{}, nil
	default:
		// The worker is loaded where status.routeTarget points, so a copy a
		// redeploy left on a former target can go.
		if eerr := r.evictStaleWorker(ctx, app, false); eerr != nil {
			log.FromContext(ctx).Error(eerr, "retrying at next resync")
		}
	}
	res, err = r.fastLaneSteady(ctx, app, before)
	return false, res, err
}

// fastLaneSteady persists a Ready fast-lane app's status and, when the
// deployer can be checked (FastLaneChecker), schedules the next check.
func (r *Reconciler) fastLaneSteady(ctx context.Context, app *vibedv1.VibedApp, before *vibedv1.VibedAppStatus) (reconcile.Result, error) {
	res, err := r.finish(ctx, app, before, false)
	if err != nil {
		return res, err
	}
	if _, ok := r.FastLane.(FastLaneChecker); ok {
		res.RequeueAfter = r.FastLaneResync
	}
	return res, nil
}

// finish patches the status if anything changed and decides whether to
// requeue. requeue=true means we're mid-state-machine and a follow-up
// reconcile is needed even if nothing external pings us.
func (r *Reconciler) finish(ctx context.Context, app *vibedv1.VibedApp, before *vibedv1.VibedAppStatus, requeue bool) (reconcile.Result, error) {
	requeueAfter := r.transitionalRequeueAfter(app)
	if err := r.patchStatusIfChanged(ctx, app, before); err != nil {
		return reconcile.Result{}, err
	}
	if requeue {
		return reconcile.Result{RequeueAfter: requeueAfter}, nil
	}
	return reconcile.Result{}, nil
}

func (r *Reconciler) patchStatusIfChanged(ctx context.Context, app *vibedv1.VibedApp, before *vibedv1.VibedAppStatus) error {
	r.syncAvailability(app, before)
	if statusEqual(before, &app.Status) {
		return nil
	}
	// Build the patch by re-fetching the latest object and updating its
	// status subresource. Using Status().Update keeps us safe against
	// spec-side changes racing with reconciles.
	if err := r.Status().Update(ctx, app); err != nil {
		return err
	}
	// Every persisted status change funnels through here, so this is the single
	// place to observe a phase transition exactly once.
	r.emitLifecycle(ctx, app, before.Phase, app.Status.Phase)
	return nil
}

// emitLifecycle records a usage event when an app crosses the Ready boundary:
// entering Ready starts a billable runtime interval, leaving Ready ends it.
// Transitions that don't cross Ready (e.g. Pending→Claiming) emit nothing.
func (r *Reconciler) emitLifecycle(ctx context.Context, app *vibedv1.VibedApp, old, current vibedv1.Phase) {
	if r.Meter == nil || old == current {
		return
	}
	var kind string
	switch {
	case current == vibedv1.PhaseReady:
		kind = "app.ready"
	case old == vibedv1.PhaseReady:
		kind = "app.stopped"
	default:
		return
	}
	r.Meter.Record(ctx, meter.Event{
		Kind:      kind,
		Tenant:    app.Labels[vibedv1.LabelTenant],
		Owner:     app.Spec.Owner,
		App:       app.Name,
		Namespace: app.Namespace,
	})
}

// statusEqual is a cheap "did anything I care about change?" check. We
// can't reflect.DeepEqual because conditions carry timestamps that we
// rewrite even when nothing else moved; instead compare the load-bearing
// fields explicitly.
func statusEqual(a, b *vibedv1.VibedAppStatus) bool {
	if a == nil || b == nil {
		return a == b
	}
	if a.Phase != b.Phase || a.URL != b.URL || a.Backend != b.Backend || a.SandboxRef != b.SandboxRef ||
		a.PodIP != b.PodIP || a.RouteTarget != b.RouteTarget ||
		a.SnapshotRef != b.SnapshotRef || a.ObservedGeneration != b.ObservedGeneration ||
		!timePtrEqual(a.LastDeployedAt, b.LastDeployedAt) {
		return false
	}
	if len(a.Conditions) != len(b.Conditions) {
		return false
	}
	for i := range a.Conditions {
		if a.Conditions[i].Type != b.Conditions[i].Type ||
			a.Conditions[i].Status != b.Conditions[i].Status ||
			a.Conditions[i].Reason != b.Conditions[i].Reason ||
			a.Conditions[i].Message != b.Conditions[i].Message {
			return false
		}
	}
	return true
}

// redeployed reports whether a Ready app's spec has moved past the generation
// it was deployed at, and so needs its source re-delivered. An app made Ready
// by a controller that did not record ObservedGeneration (0) adopts its
// current generation instead: re-injecting every such app on upgrade would
// restart them all for nothing. Its caller persists the adoption via finish.
func redeployed(app *vibedv1.VibedApp) bool {
	if app.Status.ObservedGeneration == 0 {
		app.Status.ObservedGeneration = app.Generation
		return false
	}
	return app.Generation != app.Status.ObservedGeneration
}

func timePtrEqual(a, b *metav1.Time) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Equal(b)
}

// validateSpec is the gate that decides whether a VibedApp can be reconciled
// at all. Failure here flips the app into Failed and surfaces SourceValid=False.
func validateSpec(spec *vibedv1.VibedAppSpec) error {
	hasTarball := spec.Source.TarballRef != ""
	hasGit := spec.Source.GitRef != ""
	switch {
	case !hasTarball && !hasGit:
		return errors.New("spec.source must set tarballRef or gitRef")
	case hasTarball && hasGit:
		return errors.New("spec.source must set exactly one of tarballRef or gitRef")
	}
	if spec.Runtime.Lane == "" {
		return errors.New("spec.runtime.lane is required")
	}
	return nil
}

func reasonFromErr(err error) string {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "exactly one"):
		return ReasonSourceAmbiguous
	default:
		return ReasonSourceMissing
	}
}

// setCondition merges a condition entry by type. New entries get
// LastTransitionTime=now; existing entries only update LastTransitionTime if
// the Status flipped.
func setCondition(app *vibedv1.VibedApp, condType string, status metav1.ConditionStatus, reason, message string) {
	now := metav1.Now()
	for i, c := range app.Status.Conditions {
		if c.Type != condType {
			continue
		}
		if c.Status != status {
			app.Status.Conditions[i].LastTransitionTime = now
		}
		app.Status.Conditions[i].Status = status
		app.Status.Conditions[i].Reason = reason
		app.Status.Conditions[i].Message = message
		return
	}
	app.Status.Conditions = append(app.Status.Conditions, metav1.Condition{
		Type:               condType,
		Status:             status,
		Reason:             reason,
		Message:            message,
		LastTransitionTime: now,
	})
}

// ---- Default stub implementations (replaced in later milestones) ----

// DummyClaimer immediately returns a fake bound claim. Used in tests and as
// a stand-in until the real SandboxClaim-backed implementation is wired in
// vibed-controller main.
type DummyClaimer struct{}

func (DummyClaimer) EnsureClaim(_ context.Context, app *vibedv1.VibedApp) (bool, string, string, error) {
	return true, fmt.Sprintf("dummy-sandbox-%s", app.UID), "10.0.0.1", nil
}

func (DummyClaimer) ReleaseClaim(_ context.Context, _ *vibedv1.VibedApp) error { return nil }

// DummyAgentProbe always reports ready. The real HTTP probe lives in
// internal/controller/probe.go.
type DummyAgentProbe struct{}

func (DummyAgentProbe) IsReady(_ context.Context, _ string) (bool, error) { return true, nil }

// DummyInjector reports the user process as running without talking to a real
// agent. The real HTTP injector lives in internal/controller/inject.go.
type DummyInjector struct{}

func (DummyInjector) Inject(_ context.Context, _ string, _ *vibedv1.VibedApp) (bool, error) {
	return true, nil
}

// DummyFastLaneDeployer errors on use — the fast lane must be wired
// explicitly (cmd/vibed-controller supplies the workerd-backed impl). This
// default exists so a Reconciler constructed without one doesn't nil-panic;
// a workerd VibedApp simply fails to deploy with a clear message.
type DummyFastLaneDeployer struct{}

func (DummyFastLaneDeployer) Deploy(_ context.Context, _ *vibedv1.VibedApp) (string, error) {
	return "", errors.New("fast lane (workerd) is not configured on this controller")
}

func (DummyFastLaneDeployer) Remove(_ context.Context, _ *vibedv1.VibedApp) error { return nil }

// DeterministicRouter computes the user-facing URL for a VibedApp from a
// stable hash of namespace/name, with no side effects. The actual Caddy
// route is set up out-of-band by vibed-router watching VibedApp status —
// keeping this side-effect-free means the controller's reconcile stays
// fast (no waiting on Caddy admin API) and the same app always gets the
// same URL across restarts.
//
// Label shape: 12 lowercase alphanumeric characters, matching the
// refactor.md §5.5 Caddyfile regex `^[a-z0-9]{12}$`. The collision
// probability across 36^12 values is negligible at any plausible app count.
type DeterministicRouter struct {
	Domain string
	// Scheme is the URL scheme for published app URLs; defaults to "https".
	// Dev sets "http" because the dev Caddy serves plain HTTP.
	Scheme string
	// Port, when non-empty, is appended to the host (e.g. "18080"). Dev uses
	// it to point at a port-forwarded/NodePort Caddy; prod leaves it empty so
	// URLs are scheme-default (443/80).
	Port string
}

func (d DeterministicRouter) Publish(_ context.Context, app *vibedv1.VibedApp, _ string) (string, error) {
	domain := d.Domain
	if domain == "" {
		domain = "vibed.example.com"
	}
	scheme := d.Scheme
	if scheme == "" {
		scheme = "https"
	}
	host := AppLabel(app) + "." + domain
	if d.Port != "" {
		host += ":" + d.Port
	}
	return fmt.Sprintf("%s://%s", scheme, host), nil
}

// AppLabel is the 12-char DNS label vibed-router uses to identify the app
// in the Caddy route table. Exposed so the router can derive the same
// label from a VibedApp it observes — both sides must agree.
func AppLabel(app *vibedv1.VibedApp) string {
	sum := sha256.Sum256([]byte(app.Namespace + "/" + app.Name))
	// base32 hex (no padding) → 64-bit prefix → 13 chars, trim to 12.
	enc := base32.HexEncoding.WithPadding(base32.NoPadding).EncodeToString(sum[:8])
	return strings.ToLower(enc[:12])
}

package controller

// Health checks for Ready apps. Reconcile only asks a backend whether an app
// works on the way to Ready; this file keeps asking afterwards. The result is
// the Available condition: the phase stays Ready ("deployed"), Available says
// whether the app is serving now.
//
// Checks run in HealthMonitor, outside the reconcile workers, so a slow or
// dead backend never holds up deploys. The monitor only keeps verdicts in
// memory and wakes the reconciler when one changes; syncAvailability is the
// single place that writes the condition.

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/log"
	ctrlmetrics "sigs.k8s.io/controller-runtime/pkg/metrics"

	vibedv1 "github.com/vibed-project/vibeD/pkg/vibedapi/v1alpha1"
)

// ConditionAvailable is aliased here like the other condition types.
const ConditionAvailable = vibedv1.ConditionAvailable

// Reasons used on the Available condition. Backends add their own.
const (
	ReasonHealthy           = "Healthy"
	ReasonHealthCheckFailed = "HealthCheckFailed"
	ReasonLoaderUnreachable = "LoaderUnreachable"
	ReasonWorkerNotLoaded   = "WorkerNotLoaded"
)

// AppHealth is a backend's answer to "is this Ready app serving?".
type AppHealth struct {
	OK bool
	// Reason is a short CamelCase cause when OK is false, such as
	// "ControlPlaneDown". Empty or malformed reasons become HealthCheckFailed.
	Reason string
	// Message explains the cause to the app's owner.
	Message string
}

// HealthReporter is an optional Backend capability: the controller calls
// Health regularly for every Ready app on the backend and reports the app as
// unavailable after several failures in a row. An error counts as a failure.
//
// Health must honour ctx, answer from local state or one bounded call, and
// must not send traffic that would wake an idle app. A backend whose apps
// share a control plane should detect its outage once and answer every app
// from that. It is called concurrently.
type HealthReporter interface {
	Health(ctx context.Context, app *vibedv1.VibedApp) (AppHealth, error)
}

// HealthConfig tunes HealthMonitor. Zero fields take the default.
type HealthConfig struct {
	Interval            time.Duration // between checks of an available app
	SuspectInterval     time.Duration // after a failure, until the verdict is clear
	UnavailableInterval time.Duration // between checks of an unavailable app
	FailureThreshold    int           // failures in a row before an app is unavailable
	SuccessThreshold    int           // successes in a row before it is available again
	Timeout             time.Duration // per check
	Concurrency         int           // checks running at once
}

// DefaultHealthConfig returns the defaults.
func DefaultHealthConfig() HealthConfig {
	return HealthConfig{
		Interval:            30 * time.Second,
		SuspectInterval:     5 * time.Second,
		UnavailableInterval: 10 * time.Second,
		FailureThreshold:    3,
		SuccessThreshold:    2,
		Timeout:             2 * time.Second,
		Concurrency:         16,
	}
}

// Validate rejects values the monitor can't run with.
func (c HealthConfig) Validate() error {
	if c.Interval <= 0 || c.SuspectInterval <= 0 || c.UnavailableInterval <= 0 || c.Timeout <= 0 {
		return errors.New("app health intervals and timeout must be > 0")
	}
	if c.FailureThreshold < 1 || c.SuccessThreshold < 1 || c.Concurrency < 1 {
		return errors.New("app health thresholds and concurrency must be at least 1")
	}
	return nil
}

var (
	healthChecksTotal = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "vibed_app_health_checks_total",
		Help: "Health checks of Ready apps, by runtime backend and result (ok, failed).",
	}, []string{"backend", "result"})
	appsUnavailable = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "vibed_apps_unavailable",
		Help: "Ready apps currently reported unavailable, by runtime backend and reason.",
	}, []string{"backend", "reason"})
	healthMetricsOnce sync.Once
)

// RegisterAppHealthMetrics registers the app health metrics.
func RegisterAppHealthMetrics() {
	healthMetricsOnce.Do(func() { ctrlmetrics.Registry.MustRegister(healthChecksTotal, appsUnavailable) })
}

// healthEntry is the tracked health of one Ready app. A redeploy replaces the
// entry, so the result of a check started before it is discarded.
type healthEntry struct {
	backend  string
	next     time.Time
	inflight bool

	// Consecutive results. failReason is the reason failures counts.
	failures, successes int
	failReason          string
	failReasonCount     int

	// The published verdict.
	unavailable     bool
	reason, message string
}

// HealthMonitor checks Ready apps in the background and keeps a damped verdict
// per app. Apps are added and removed by the reconciler, which sees every
// Ready app when the controller starts and on every change after that.
type HealthMonitor struct {
	cfg HealthConfig

	// events wakes the reconciler for an app whose condition is out of date.
	events chan event.GenericEvent

	mu      sync.Mutex
	entries map[types.NamespacedName]*healthEntry
	flips   map[healthFlip][]string
}

// healthFlip groups verdict changes for logging: an outage of a whole backend
// is one log line, not one per app.
type healthFlip struct {
	backend, reason string
	unavailable     bool
}

// NewHealthMonitor returns a monitor; zero fields of cfg take the default.
func NewHealthMonitor(cfg HealthConfig) *HealthMonitor {
	def := DefaultHealthConfig()
	setDur := func(v *time.Duration, d time.Duration) {
		if *v == 0 {
			*v = d
		}
	}
	setInt := func(v *int, d int) {
		if *v == 0 {
			*v = d
		}
	}
	setDur(&cfg.Interval, def.Interval)
	setDur(&cfg.SuspectInterval, def.SuspectInterval)
	setDur(&cfg.UnavailableInterval, def.UnavailableInterval)
	setDur(&cfg.Timeout, def.Timeout)
	setInt(&cfg.FailureThreshold, def.FailureThreshold)
	setInt(&cfg.SuccessThreshold, def.SuccessThreshold)
	setInt(&cfg.Concurrency, def.Concurrency)
	return &HealthMonitor{
		cfg:     cfg,
		events:  make(chan event.GenericEvent, 256),
		entries: map[types.NamespacedName]*healthEntry{},
		flips:   map[healthFlip][]string{},
	}
}

// track returns the verdict to publish for a Ready app, starting to check it
// if it isn't checked yet. fresh means the app was just (re)deployed: what was
// known about it no longer applies, and it starts out available because the
// deploy just proved it serves. Otherwise an app new to this process (the
// controller restarted) continues from its stored condition.
func (m *HealthMonitor) track(key types.NamespacedName, app *vibedv1.VibedApp, backend string, fresh bool) (unavailable bool, reason, message string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e := m.entries[key]
	if e == nil || fresh || e.backend != backend {
		m.dropLocked(key)
		e = &healthEntry{backend: backend}
		within := m.cfg.Interval
		if c := meta.FindStatusCondition(app.Status.Conditions, ConditionAvailable); !fresh && c != nil && c.Status == metav1.ConditionFalse {
			e.unavailable, e.reason, e.message = true, c.Reason, c.Message
			appsUnavailable.WithLabelValues(backend, e.reason).Inc()
			within = m.cfg.UnavailableInterval
		}
		// Spread the first check over the interval, or a controller restart
		// would check every app at the same moment, then and ever after.
		h := fnv.New64a()
		_, _ = h.Write([]byte(app.UID))
		e.next = time.Now().Add(time.Duration(h.Sum64() % uint64(within)))
		m.entries[key] = e
	}
	return e.unavailable, e.reason, e.message
}

// forget stops checking an app. Safe on a nil monitor.
func (m *HealthMonitor) forget(key types.NamespacedName) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.dropLocked(key)
}

func (m *HealthMonitor) dropLocked(key types.NamespacedName) {
	if e := m.entries[key]; e != nil {
		if e.unavailable {
			appsUnavailable.WithLabelValues(e.backend, e.reason).Dec()
		}
		delete(m.entries, key)
	}
}

type dueCheck struct {
	key   types.NamespacedName
	entry *healthEntry
	next  time.Time
}

// takeDue returns the apps to check now, longest overdue first, and marks them
// in flight so a check that outlasts its interval isn't started twice.
func (m *HealthMonitor) takeDue(now time.Time) []dueCheck {
	m.mu.Lock()
	defer m.mu.Unlock()
	var due []dueCheck
	for key, e := range m.entries {
		if !e.inflight && !now.Before(e.next) {
			e.inflight = true
			due = append(due, dueCheck{key, e, e.next})
		}
	}
	sort.Slice(due, func(i, j int) bool { return due[i].next.Before(due[j].next) })
	return due
}

// run checks apps until ctx ends. The manager starts it on the leader only.
func (m *HealthMonitor) run(ctx context.Context, r *Reconciler) error {
	tick := time.NewTicker(min(time.Second, m.cfg.SuspectInterval))
	defer tick.Stop()
	sem := make(chan struct{}, m.cfg.Concurrency)
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
		for _, d := range m.takeDue(time.Now()) {
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				return nil
			}
			go func() {
				defer func() { <-sem }()
				m.check(ctx, r, d)
			}()
		}
		m.logFlips(ctx)
	}
}

// check runs one health check and records the result.
func (m *HealthMonitor) check(ctx context.Context, r *Reconciler, d dueCheck) {
	var app vibedv1.VibedApp
	if err := r.Get(ctx, d.key, &app); err != nil {
		if apierrors.IsNotFound(err) {
			m.forget(d.key)
			return
		}
		m.postpone(d)
		return
	}
	_, probe := r.healthCheckFor(&app)
	if probe == nil || app.Status.Phase != vibedv1.PhaseReady || app.DeletionTimestamp != nil {
		// Usually the cache hasn't caught up with the reconcile that made the
		// app Ready. If the app really left Ready, the reconciler forgets it.
		m.postpone(d)
		return
	}
	cctx, cancel := context.WithTimeout(ctx, m.cfg.Timeout)
	health, err := probe(cctx, &app)
	cancel()
	if ctx.Err() != nil {
		return // shutting down; says nothing about the app
	}
	if err != nil {
		health = AppHealth{Reason: ReasonHealthCheckFailed, Message: err.Error()}
	}
	if !m.record(d, health) {
		return
	}
	// Compare with the stored condition rather than poking only on a flip, so
	// a wake-up that got lost is repeated after the next check.
	unavailable, reason, ok := m.verdict(d)
	if !ok {
		return
	}
	stored := meta.FindStatusCondition(app.Status.Conditions, ConditionAvailable)
	if stored == nil || (stored.Status == metav1.ConditionFalse) != unavailable || (unavailable && stored.Reason != reason) {
		select {
		case m.events <- event.GenericEvent{Object: &app}:
		case <-ctx.Done():
		}
	}
}

func (m *HealthMonitor) verdict(d dueCheck) (unavailable bool, reason string, ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.entries[d.key] != d.entry {
		return false, "", false
	}
	return d.entry.unavailable, d.entry.reason, true
}

// postpone reschedules a check that could not be carried out.
func (m *HealthMonitor) postpone(d dueCheck) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d.entry.inflight = false
	d.entry.next = time.Now().Add(m.cfg.SuspectInterval)
}

// record counts one result and updates the verdict once enough results in a
// row agree. It returns false if the app was redeployed or left Ready while
// the check ran, which makes the result meaningless.
func (m *HealthMonitor) record(d dueCheck, h AppHealth) bool {
	h = cleanHealth(h)
	m.mu.Lock()
	defer m.mu.Unlock()
	e := d.entry
	if m.entries[d.key] != e {
		return false
	}
	e.inflight = false

	if h.OK {
		healthChecksTotal.WithLabelValues(e.backend, "ok").Inc()
		e.failures, e.failReason, e.failReasonCount = 0, "", 0
		e.successes++
		if e.unavailable && e.successes >= m.cfg.SuccessThreshold {
			appsUnavailable.WithLabelValues(e.backend, e.reason).Dec()
			m.noteFlipLocked(healthFlip{e.backend, e.reason, false}, d.key)
			e.unavailable, e.reason, e.message = false, "", ""
		}
	} else {
		healthChecksTotal.WithLabelValues(e.backend, "failed").Inc()
		e.successes = 0
		e.failures++
		if h.Reason != e.failReason {
			e.failReason, e.failReasonCount = h.Reason, 0
		}
		e.failReasonCount++
		switch {
		case !e.unavailable && e.failures >= m.cfg.FailureThreshold:
			appsUnavailable.WithLabelValues(e.backend, h.Reason).Inc()
			m.noteFlipLocked(healthFlip{e.backend, h.Reason, true}, d.key)
			e.unavailable, e.reason, e.message = true, h.Reason, h.Message
		case e.unavailable && h.Reason != e.reason && e.failReasonCount >= m.cfg.FailureThreshold:
			// Still down, for a different cause: damped like a flip.
			appsUnavailable.WithLabelValues(e.backend, e.reason).Dec()
			appsUnavailable.WithLabelValues(e.backend, h.Reason).Inc()
			e.reason, e.message = h.Reason, h.Message
		}
	}

	wait := m.cfg.Interval
	switch {
	case e.unavailable:
		wait = m.cfg.UnavailableInterval
	case !h.OK:
		wait = m.cfg.SuspectInterval
	}
	e.next = time.Now().Add(wait)
	return true
}

func (m *HealthMonitor) noteFlipLocked(f healthFlip, key types.NamespacedName) {
	m.flips[f] = append(m.flips[f], key.String())
}

// logFlips writes one line per backend and reason for the verdicts that
// changed since the last call.
func (m *HealthMonitor) logFlips(ctx context.Context) {
	m.mu.Lock()
	flips := m.flips
	m.flips = map[healthFlip][]string{}
	m.mu.Unlock()
	for f, apps := range flips {
		msg := "apps available again"
		if f.unavailable {
			msg = "apps unavailable"
		}
		log.FromContext(ctx).Info(msg, "backend", f.backend, "reason", f.reason, "count", len(apps), "examples", apps[:min(len(apps), 5)])
	}
}

// conditionReason is the pattern the Kubernetes API enforces for a
// condition's reason. A backend's bad reason must not fail the status write.
var conditionReason = regexp.MustCompile(`^[A-Za-z]([A-Za-z0-9_,:]*[A-Za-z0-9_])?$`)

const maxHealthMessage = 1024

func cleanHealth(h AppHealth) AppHealth {
	if h.OK {
		return h
	}
	if len(h.Reason) > 128 || !conditionReason.MatchString(h.Reason) {
		h.Reason = ReasonHealthCheckFailed
	}
	if h.Message == "" {
		h.Message = "the app's runtime reports that it is not serving"
	}
	if len(h.Message) > maxHealthMessage {
		h.Message = strings.ToValidUTF8(h.Message[:maxHealthMessage], "")
	}
	return h
}

// healthCheckFor returns the name of app's backend and how to check the app,
// or a nil check if its backend can't report health.
func (r *Reconciler) healthCheckFor(app *vibedv1.VibedApp) (string, func(context.Context, *vibedv1.VibedApp) (AppHealth, error)) {
	if isWorkerdFastLane(app) {
		c, ok := r.FastLane.(FastLaneChecker)
		if !ok {
			return BackendWorkerd, nil
		}
		return BackendWorkerd, func(ctx context.Context, app *vibedv1.VibedApp) (AppHealth, error) {
			return fastLaneHealth(ctx, c, app), nil
		}
	}
	name, b, err := r.backendFor(app)
	if err != nil {
		return name, nil
	}
	if _, ok := b.(builtinBackend); ok {
		if r.AgentStatus == nil {
			return name, nil
		}
		return name, r.sandboxHealth
	}
	h, ok := b.(HealthReporter)
	if !ok {
		return name, nil
	}
	return name, h.Health
}

// fastLaneHealth maps the loader's answer to health. A missing worker is also
// redeployed by fastLaneWorkerGone at the next resync; until then the app is
// honestly not serving. A worker loaded at another target is not a failure:
// the former target keeps serving until the route has moved.
func fastLaneHealth(ctx context.Context, c FastLaneChecker, app *vibedv1.VibedApp) AppHealth {
	_, loaded, err := c.Loaded(ctx, app)
	switch {
	case err != nil:
		return AppHealth{Reason: ReasonLoaderUnreachable, Message: fmt.Sprintf("the workerd runtime does not answer: %v", err)}
	case !loaded:
		return AppHealth{Reason: ReasonWorkerNotLoaded, Message: "the worker is not loaded; it is redeployed automatically"}
	}
	return AppHealth{OK: true}
}

// syncAvailability puts the monitor's verdict on app's Available condition.
// Every status write passes through it. The condition exists only while the
// app is Ready on a backend that can report health; anywhere else its absence
// means "not known", and the phase says the rest.
func (r *Reconciler) syncAvailability(app *vibedv1.VibedApp, before *vibedv1.VibedAppStatus) {
	key := types.NamespacedName{Namespace: app.Namespace, Name: app.Name}
	if r.Health == nil || app.Status.Phase != vibedv1.PhaseReady {
		r.Health.forget(key)
		meta.RemoveStatusCondition(&app.Status.Conditions, ConditionAvailable)
		return
	}
	backend, probe := r.healthCheckFor(app)
	if probe == nil {
		r.Health.forget(key)
		meta.RemoveStatusCondition(&app.Status.Conditions, ConditionAvailable)
		return
	}
	fresh := before.Phase != vibedv1.PhaseReady || !timePtrEqual(before.LastDeployedAt, app.Status.LastDeployedAt)
	if unavailable, reason, message := r.Health.track(key, app, backend, fresh); unavailable {
		setCondition(app, ConditionAvailable, metav1.ConditionFalse, reason, message)
	} else {
		setCondition(app, ConditionAvailable, metav1.ConditionTrue, ReasonHealthy, "health checks pass")
	}
}

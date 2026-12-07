package controller

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"

	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/vibed-project/vibeD/internal/sandboxauth"
	vibedv1 "github.com/vibed-project/vibeD/pkg/vibedapi/v1alpha1"
)

// A lane is the user-facing isolation class (fast, general); a backend is how
// the controller delivers it. The classifier and the public API only ever see
// lanes. The controller maps each lane to a backend (BackendAgentSandbox by
// default) and records the choice in status.backend, so changing the mapping
// later only affects new apps.
//
// The workerd fast lane is not a Backend: it has no claim/inject cycle and is
// handled by FastLaneDeployer. Its apps record BackendWorkerd for visibility.

const (
	// BackendAgentSandbox is the built-in backend: SandboxClaims against
	// kubernetes-sigs/agent-sandbox warm pools, vibed-agent inject, and a
	// per-app Service. It is served by the Reconciler's own Claimer, Probe,
	// Injector and Services fields.
	BackendAgentSandbox = "agent-sandbox"

	// BackendWorkerd is recorded in status.backend for workerd fast-lane apps.
	BackendWorkerd = "workerd"

	// AnnotationRuntimeBackend lets an operator pin a single app to a backend
	// (for example to canary a plugin backend). The deploy API never sets
	// annotations from user input, so only someone with write access to
	// VibedApp objects can set it. It is read once, before status.backend is
	// recorded; changing it afterwards has no effect.
	AnnotationRuntimeBackend = "vibed.dev/runtime-backend"

	// ReasonBackendUnavailable is set when the app's backend is not
	// registered on this controller.
	ReasonBackendUnavailable = "BackendUnavailable"

	// BackendFinalizer holds a deleted app until a plugin backend that
	// implements BackendFinalizerHook has released what it created.
	BackendFinalizer = "vibed.dev/runtime-backend"
)

// Backend delivers a lane for apps that run in a sandbox with vibed-agent:
// claim compute, probe the agent, inject the source, and publish a stable
// route target. It is the same set of narrow interfaces the Reconciler has
// always used; a plugin implements all four.
type Backend interface {
	Claimer
	AgentProbe
	Injector
	ServiceManager
}

// AgentTargeter is an optional Backend capability: the "host:port" where the
// controller reaches vibed-agent's control API. Without it the controller uses
// status.podIP + ":9000".
type AgentTargeter interface {
	AgentTarget(app *vibedv1.VibedApp) string
}

// BackendFinalizerHook is an optional Backend capability for backends whose
// resources are not garbage-collected by Kubernetes owner references. When a
// plugin backend implements it, the controller adds BackendFinalizer to the
// app and calls Finalize on deletion until it returns nil.
type BackendFinalizerHook interface {
	Finalize(ctx context.Context, app *vibedv1.VibedApp) error
}

// BackendDeps is what a backend factory receives. It is deliberately small;
// a backend that needs more (its own API clients, config) builds it itself.
type BackendDeps struct {
	// Client is the controller manager's client (cache-backed reads).
	Client client.Client
	// PoolNamespace is where vibeD's templates and warm pools live.
	PoolNamespace string

	// AgentAuth lets a backend authenticate to vibed-agent in sandboxes
	// that have no pod UID. Nil when the controller has no agent signing
	// key (legacy shared-token mode).
	AgentAuth *BackendAgentAuth
}

// BackendAgentAuth is a backend's handle on per-sandbox agent tokens. Each
// backend gets its own, bound to its name: it can only mint for audiences
// sandboxauth.BackendAudience(<its name>, id), never for a pod UID, a workerd
// pod or another backend's sandboxes.
type BackendAgentAuth struct {
	backend string
	mint    func(aud, act string) (string, error)
	// PublicKeysPEM are the controller's agent public keys (current and,
	// during rotation, next), for the sandbox's VIBED_AGENT_PUBKEYS.
	PublicKeysPEM []byte
}

// NewBackendAgentAuth binds mint to backend. Used by the controller
// bootstrap; tests may call it directly.
func NewBackendAgentAuth(backend string, mint func(aud, act string) (string, error), publicKeysPEM []byte) *BackendAgentAuth {
	return &BackendAgentAuth{backend: backend, mint: mint, PublicKeysPEM: publicKeysPEM}
}

// Audience is the value to set as the sandbox agent's VIBED_POD_UID.
func (a *BackendAgentAuth) Audience(id string) string {
	return sandboxauth.BackendAudience(a.backend, id)
}

// Mint returns a token for act (sandboxauth.ActInject, ...) on the sandbox
// whose agent was started with VIBED_POD_UID = Audience(id).
func (a *BackendAgentAuth) Mint(id, act string) (string, error) {
	if id == "" {
		return "", errors.New("controller: backend agent token needs a sandbox id")
	}
	return a.mint(a.Audience(id), act)
}

// BackendFactory builds a backend at controller startup.
type BackendFactory func(BackendDeps) (Backend, error)

var (
	backendMu        sync.Mutex
	backendFactories = map[string]BackendFactory{}
)

// RegisterBackend registers a runtime backend factory under name. Call it from
// an init() in an out-of-tree module that a controller distribution imports
// (see pkg/plugin.RegisterRuntimeBackend). It panics on an empty, reserved or
// duplicate name, since that is a build-time wiring mistake.
func RegisterBackend(name string, f BackendFactory) {
	if err := validateBackendName(name); err != nil {
		panic(err)
	}
	if f == nil {
		panic(fmt.Sprintf("controller: nil factory for runtime backend %q", name))
	}
	backendMu.Lock()
	defer backendMu.Unlock()
	if _, dup := backendFactories[name]; dup {
		panic(fmt.Sprintf("controller: runtime backend %q registered twice", name))
	}
	backendFactories[name] = f
}

func validateBackendName(name string) error {
	switch {
	case name == "":
		return errors.New("controller: runtime backend name must not be empty")
	case name == BackendAgentSandbox || name == BackendWorkerd:
		return fmt.Errorf("controller: runtime backend name %q is reserved for a built-in", name)
	case strings.ContainsAny(name, " =,/"):
		return fmt.Errorf("controller: runtime backend name %q must not contain spaces, '=', ',' or '/'", name)
	}
	return nil
}

// RegisteredBackends returns the names of all registered plugin backends,
// sorted.
func RegisteredBackends() []string {
	backendMu.Lock()
	defer backendMu.Unlock()
	names := make([]string, 0, len(backendFactories))
	for n := range backendFactories {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// BuildBackends constructs every registered plugin backend.
func BuildBackends(deps BackendDeps) (map[string]Backend, error) {
	backendMu.Lock()
	factories := make(map[string]BackendFactory, len(backendFactories))
	for n, f := range backendFactories {
		factories[n] = f
	}
	backendMu.Unlock()

	out := make(map[string]Backend, len(factories))
	for n, f := range factories {
		d := deps
		if deps.AgentAuth != nil {
			// Rebind to this backend's name so it can't mint for others.
			d.AgentAuth = NewBackendAgentAuth(n, deps.AgentAuth.mint, deps.AgentAuth.PublicKeysPEM)
		}
		b, err := f(d)
		if err != nil {
			return nil, fmt.Errorf("build runtime backend %q: %w", n, err)
		}
		if b == nil {
			return nil, fmt.Errorf("build runtime backend %q: factory returned nil", n)
		}
		out[n] = b
	}
	return out, nil
}

// ParseLaneBackends parses --lane-backend values of the form "lane=backend"
// and checks every lane and backend exists, so a typo fails the controller at
// startup instead of failing apps one by one. The workerd fast lane is not
// mappable (it is not a Backend); mapping "fast" affects the pod-based fast
// lane templates such as static-nginx.
func ParseLaneBackends(values []string, available map[string]Backend) (map[vibedv1.Lane]string, error) {
	out := map[vibedv1.Lane]string{}
	for _, v := range values {
		lane, name, ok := strings.Cut(strings.TrimSpace(v), "=")
		if !ok || lane == "" || name == "" {
			return nil, fmt.Errorf("--lane-backend %q: want lane=backend", v)
		}
		l := vibedv1.Lane(lane)
		if l != vibedv1.LaneFast && l != vibedv1.LaneGeneral {
			return nil, fmt.Errorf("--lane-backend %q: unknown lane %q (want %q or %q)", v, lane, vibedv1.LaneFast, vibedv1.LaneGeneral)
		}
		if name != BackendAgentSandbox {
			if _, ok := available[name]; !ok {
				return nil, fmt.Errorf("--lane-backend %q: runtime backend %q is not registered in this controller build (registered: %v)", v, name, keys(available))
			}
		}
		if prev, dup := out[l]; dup && prev != name {
			return nil, fmt.Errorf("--lane-backend: lane %q mapped twice (%q and %q)", lane, prev, name)
		}
		out[l] = name
	}
	return out, nil
}

func keys(m map[string]Backend) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// errBackendUnavailable marks an app whose backend is not on this controller.
var errBackendUnavailable = errors.New("runtime backend unavailable")

// backendFor resolves which backend serves app: status.backend if already
// recorded, else the operator annotation, else the lane mapping, else the
// built-in. It returns the name to record and the backend to use.
func (r *Reconciler) backendFor(app *vibedv1.VibedApp) (string, Backend, error) {
	name := app.Status.Backend
	if name == "" {
		name = app.Annotations[AnnotationRuntimeBackend]
	}
	if name == "" {
		name = r.LaneBackends[app.Spec.Runtime.Lane]
	}
	if name == "" {
		name = BackendAgentSandbox
	}
	if name == BackendAgentSandbox {
		return name, builtinBackend{r}, nil
	}
	if b, ok := r.Backends[name]; ok {
		return name, b, nil
	}
	return name, nil, fmt.Errorf("%w: %q is not registered on this controller", errBackendUnavailable, name)
}

// agentTarget is where the controller reaches vibed-agent for app.
func agentTarget(b Backend, app *vibedv1.VibedApp) string {
	if t, ok := b.(AgentTargeter); ok {
		return t.AgentTarget(app)
	}
	if app.Status.PodIP == "" {
		return ""
	}
	// vibed-agent's control API listens on :9000 inside the pod
	// (see templates/*/Dockerfile VIBED_AGENT_CONTROL_ADDR).
	return app.Status.PodIP + ":9000"
}

// builtinBackend serves BackendAgentSandbox from the Reconciler's own fields.
// It reads them on every call (not once at construction), so tests and
// callers that swap r.Injector etc. after setup keep working.
type builtinBackend struct{ r *Reconciler }

func (b builtinBackend) EnsureClaim(ctx context.Context, app *vibedv1.VibedApp) (bool, string, string, error) {
	return b.r.Claimer.EnsureClaim(ctx, app)
}

func (b builtinBackend) ReleaseClaim(ctx context.Context, app *vibedv1.VibedApp) error {
	return b.r.Claimer.ReleaseClaim(ctx, app)
}

func (b builtinBackend) IsReady(ctx context.Context, target string) (bool, error) {
	return b.r.Probe.IsReady(ctx, target)
}

func (b builtinBackend) Inject(ctx context.Context, target string, app *vibedv1.VibedApp) (bool, error) {
	return b.r.Injector.Inject(ctx, target, app)
}

func (b builtinBackend) EnsureService(ctx context.Context, app *vibedv1.VibedApp) (string, error) {
	return b.r.Services.EnsureService(ctx, app)
}

package controller

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"

	"github.com/prometheus/client_golang/prometheus"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	ctrlmetrics "sigs.k8s.io/controller-runtime/pkg/metrics"

	"github.com/vibed-project/vibeD/internal/sandboxauth"
	vibedv1 "github.com/vibed-project/vibeD/pkg/vibedapi/v1alpha1"
)

const (
	// AgentAuthAnnotation is set by the chart on jwt warm-pool pods, for
	// people and tooling. The controller does NOT decide on it: agent-sandbox
	// propagates the template's current annotations onto pods it recreates
	// from an older Sandbox spec, so a legacy agent can carry it.
	AgentAuthAnnotation = "vibed.dev/agent-auth"
	// AgentAuthJWTv1 is the annotation value for internal/sandboxauth tokens.
	AgentAuthJWTv1 = "jwt-v1"

	// AgentAuthEnv is the agent's mode switch. Its value in the pod SPEC is
	// what the agent actually runs with, and a pod spec can't change after
	// creation or be touched by the workload, so this is what the controller
	// decides on.
	AgentAuthEnv = "VIBED_AGENT_AUTH"

	// PodIPIndex is the field index on the cached Pods that maps an agent
	// target back to its pod. Register it with IndexPodIP.
	PodIPIndex = "status.podIP"

	sandboxOwnerKind = "Sandbox"
)

// ErrAgentPodUnknown means the controller could not tie a target address to
// exactly one live sandbox pod, so it sends nothing.
var ErrAgentPodUnknown = errors.New("agent target does not resolve to exactly one live sandbox pod")

var legacyAuthTotal = prometheus.NewCounterVec(prometheus.CounterOpts{
	Name: "vibed_agent_auth_legacy_total",
	Help: "Control-API calls the controller authenticated with the shared legacy agent token, by caller. Once it stops increasing, no pre-jwt sandbox pods remain and the legacy Secret can be removed.",
}, []string{"caller"})

var legacyMetricOnce sync.Once

// RegisterAgentAuthMetrics registers vibed_agent_auth_legacy_total.
func RegisterAgentAuthMetrics() {
	legacyMetricOnce.Do(func() { ctrlmetrics.Registry.MustRegister(legacyAuthTotal) })
}

// AgentCredentials returns the bearer value for one control-API call to the
// agent at target ("ip:port") serving app, authorizing act.
type AgentCredentials interface {
	BearerFor(ctx context.Context, app *vibedv1.VibedApp, target, act string) (string, error)
}

// StaticAgentToken is the legacy credential: the same shared token for every
// sandbox. Empty means "send no Authorization header".
type StaticAgentToken string

// BearerFor implements AgentCredentials.
func (s StaticAgentToken) BearerFor(context.Context, *vibedv1.VibedApp, string, string) (string, error) {
	return string(s), nil
}

// PerSandboxCredentials mints a token bound to the target pod's UID and the
// action for pods whose agent runs in jwt mode (AgentAuthEnv=jwt in the pod
// spec), and uses the shared legacy token only for pods whose agent doesn't
// (created from a pre-upgrade template).
//
// It never sends the legacy token to a jwt pod — not even after a 401 — since
// that would hand the fleet secret to a sandbox. And it never sends anything
// to an address it can't tie to exactly one live pod of the app's sandbox.
type PerSandboxCredentials struct {
	// Pods reads Pods with the PodIPIndex field index (the manager cache).
	Pods client.Reader
	// Signer mints per-sandbox tokens. Nil means jwt pods can't be served.
	Signer *sandboxauth.Signer
	// Legacy is the shared token for pre-jwt pods. Empty disables legacy:
	// such pods are then refused instead of called unauthenticated.
	Legacy string
	// Caller labels the legacy metric (e.g. "inject").
	Caller string
}

// BearerFor implements AgentCredentials.
func (p *PerSandboxCredentials) BearerFor(ctx context.Context, app *vibedv1.VibedApp, target, act string) (string, error) {
	pod, err := p.podFor(ctx, app, target)
	if err != nil {
		return "", err
	}
	if PodAgentUsesJWT(pod) {
		if p.Signer == nil {
			return "", fmt.Errorf("pod %s/%s expects per-sandbox tokens but the controller has no --agent-signing-key", pod.Namespace, pod.Name)
		}
		return p.Signer.Mint(string(pod.UID), act, sandboxauth.MaxTTL)
	}
	if p.Legacy == "" {
		return "", fmt.Errorf("pod %s/%s predates per-sandbox tokens and no legacy --agent-token is configured", pod.Namespace, pod.Name)
	}
	legacyAuthTotal.WithLabelValues(p.Caller).Inc()
	return p.Legacy, nil
}

func (p *PerSandboxCredentials) podFor(ctx context.Context, app *vibedv1.VibedApp, target string) (*corev1.Pod, error) {
	host, _, err := net.SplitHostPort(target)
	if err != nil {
		host = target
	}
	if host == "" {
		return nil, fmt.Errorf("%w: empty target", ErrAgentPodUnknown)
	}
	var pods corev1.PodList
	if err := p.Pods.List(ctx, &pods, client.InNamespace(app.Namespace), client.MatchingFields{PodIPIndex: host}); err != nil {
		return nil, fmt.Errorf("looking up the pod at %s: %w", host, err)
	}
	var match *corev1.Pod
	for i := range pods.Items {
		pod := &pods.Items[i]
		if pod.DeletionTimestamp != nil || pod.Status.Phase != corev1.PodRunning || pod.Status.PodIP != host {
			continue
		}
		if app.Status.SandboxRef != "" && !ownedBySandbox(pod, app.Status.SandboxRef) {
			continue
		}
		if match != nil {
			return nil, fmt.Errorf("%w: several pods at %s", ErrAgentPodUnknown, host)
		}
		match = pod
	}
	if match == nil {
		return nil, fmt.Errorf("%w: none at %s for sandbox %q (cache not synced yet?)", ErrAgentPodUnknown, host, app.Status.SandboxRef)
	}
	return match, nil
}

// PodAgentUsesJWT reports whether the pod's agent was started with
// VIBED_AGENT_AUTH=jwt, read from the immutable pod spec.
func PodAgentUsesJWT(pod *corev1.Pod) bool {
	for _, c := range pod.Spec.Containers {
		for _, e := range c.Env {
			if e.Name == AgentAuthEnv && e.Value == "jwt" && e.ValueFrom == nil {
				return true
			}
		}
	}
	return false
}

func ownedBySandbox(pod *corev1.Pod, sandbox string) bool {
	for _, o := range pod.OwnerReferences {
		if o.Kind == sandboxOwnerKind && o.Name == sandbox {
			return true
		}
	}
	return false
}

// PodIPIndexFunc is the indexer for PodIPIndex.
func PodIPIndexFunc(obj client.Object) []string {
	pod, ok := obj.(*corev1.Pod)
	if !ok || pod.Status.PodIP == "" {
		return nil
	}
	return []string{pod.Status.PodIP}
}

// IndexPodIP registers PodIPIndex on the manager's field indexer.
func IndexPodIP(ctx context.Context, idx client.FieldIndexer) error {
	return idx.IndexField(ctx, &corev1.Pod{}, PodIPIndex, PodIPIndexFunc)
}

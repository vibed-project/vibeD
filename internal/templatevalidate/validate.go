// Package templatevalidate validates the base images backing vibeD's warm
// pools — the core of the bring-your-own base-image feature. For each template
// slot it reads a running warm-pool pod's GET /info and asserts the image (a)
// embeds a working vibed-agent, (b) declares the language vibeD routes to that
// slot, and (c) actually has that language runtime (the runtime probe passed).
//
// Results are written to a ConfigMap the controller's claim path reads, so a
// misconfigured BYO image fails deploys fast with a clear reason instead of
// silently breaking apps.
package templatevalidate

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/vibed-project/vibeD/internal/runneragent"
)

// ConfigMapName is the ConfigMap (in the apps namespace) where validation
// results are stored, keyed by template slot → JSON Result.
const ConfigMapName = "vibed-template-validation"

// TemplateLabelKey is the label warmpools.yaml stamps on every warm-pool pod
// with its slot name. readyPod selects on it, and the controller manager's
// scoped informer cache (controller.ManagerCacheOptions) relies on the same
// key to bound which Pods it caches.
const TemplateLabelKey = "vibed.dev/template"

// SandboxTemplateGVK identifies the agent-sandbox SandboxTemplate.
var SandboxTemplateGVK = schema.GroupVersionKind{
	Group:   "extensions.agents.x-k8s.io",
	Version: "v1beta1",
	Kind:    "SandboxTemplate",
}

// slotLanguage is the language vibeD's classifier routes to each built-in
// slot. A BYO image registered for a slot must declare (and actually have)
// this language. Slots not listed here (custom names) skip the language-match
// assertion — the agent + runtime-probe checks still apply.
var slotLanguage = map[string]string{
	"static":      "static",
	"node-24":     "node",
	"python-313":  "python",
	"go-123":      "go",
	"base-al2023": "base",
	// Deprecated name of "static", for a pool an operator still runs under it.
	"static-nginx": "static",
}

// ExpectedLanguage returns the language a slot must serve, and whether the slot
// is a known built-in (false → no language assertion).
func ExpectedLanguage(slot string) (string, bool) {
	l, ok := slotLanguage[slot]
	return l, ok
}

// Result is the validation outcome for one template slot.
type Result struct {
	Template string `json:"template"`
	// Image is the spec.image string from the SandboxTemplate (often a
	// mutable tag like "ghcr.io/.../vibed-runner-node:0.3.1"). Kept for
	// diagnostics and the `vibed validate-images` report.
	Image string `json:"image"`
	// ImageID is the resolved image identity from the warm pod's container
	// status (e.g. "docker-pullable://ghcr.io/.../vibed-runner-node@sha256:…").
	// This is what the gate compares against the live pod's current ImageID
	// to detect a mutable-tag content swap between validator runs.
	ImageID  string `json:"imageID,omitempty"`
	Language string `json:"language,omitempty"` // language the agent reported
	Valid    bool   `json:"valid"`
	// Pending marks a slot that could not be checked yet because no warm-pool
	// pod is Ready (fresh install, pool rolling). It is "not yet known", not a
	// failure: the gate lets the claim wait instead of failing the app, and the
	// validator re-checks as soon as a pool pod becomes Ready.
	Pending   bool   `json:"pending,omitempty"`
	Reason    string `json:"reason,omitempty"`
	CheckedAt string `json:"checkedAt"`
}

// InfoProbe fetches GET /info from a warm pod's control API at target
// ("podIP:9000"). The controller wires the HTTP implementation; tests fake it.
type InfoProbe interface {
	Info(ctx context.Context, target string) (*runneragent.InfoResponse, error)
}

// Validator validates every SandboxTemplate in a namespace against the
// bring-your-own contract.
type Validator struct {
	Client    client.Client
	Namespace string
	Probe     InfoProbe
	AppPort   int // agent control port; defaults to 9000
	Now       func() time.Time
}

// evaluate is the pure validation decision for one slot. Factored out so the
// language-match + runtime-probe logic is unit-tested without a cluster.
//
//   - probeErr != nil           → invalid (agent unreachable / no /info)
//   - expected known & mismatch → invalid (wrong-language image)
//   - !RuntimeProbeOK            → invalid (runtime missing)
//   - no VIBED_RUNTIME_PROBE     → invalid (image doesn't meet the contract)
func evaluate(slot, image, imageID string, info *runneragent.InfoResponse, probeErr error, now time.Time) Result {
	r := Result{Template: slot, Image: image, ImageID: imageID, CheckedAt: now.UTC().Format(time.RFC3339)}
	if probeErr != nil {
		r.Reason = fmt.Sprintf("agent /info unreachable (image may not embed vibed-agent or failed to start): %v", probeErr)
		return r
	}
	r.Language = info.Language
	if info.AgentContract != runneragent.AgentContract {
		r.Reason = fmt.Sprintf("agent contract %q does not match vibeD's %q", info.AgentContract, runneragent.AgentContract)
		return r
	}
	if want, known := ExpectedLanguage(slot); known && info.Language != want {
		r.Reason = fmt.Sprintf("expected language %q for slot %q but image declares %q", want, slot, info.Language)
		return r
	}
	if info.RuntimeProbe == "" {
		r.Reason = "image declares no VIBED_RUNTIME_PROBE (cannot prove the language runtime is present)"
		return r
	}
	if !info.RuntimeProbeOK {
		r.Reason = fmt.Sprintf("runtime probe %q failed: %s", info.RuntimeProbe, info.RuntimeProbeOutput)
		return r
	}
	r.Valid = true
	return r
}

// ValidateAll validates every SandboxTemplate in the namespace and returns one
// Result per slot. It does not create pods: it reads a Ready warm-pool pod per
// slot (the exact image the pool runs). A slot with no Ready pod is Pending,
// not invalid: on a fresh install the first pass runs before any pool pod is
// Ready. A broken image shows up as a slot that stays Pending, which the
// reason spells out.
func (v *Validator) ValidateAll(ctx context.Context) ([]Result, error) {
	if v.Now == nil {
		v.Now = time.Now
	}
	port := v.AppPort
	if port == 0 {
		port = 9000
	}

	tmpls := &unstructured.UnstructuredList{}
	tmpls.SetGroupVersionKind(SandboxTemplateGVK)
	if err := v.Client.List(ctx, tmpls, client.InNamespace(v.Namespace)); err != nil {
		return nil, fmt.Errorf("list SandboxTemplates: %w", err)
	}

	results := make([]Result, 0, len(tmpls.Items))
	for i := range tmpls.Items {
		t := &tmpls.Items[i]
		slot := t.GetName()
		image := firstContainerImage(t.Object)

		pods := v.readyPods(ctx, slot)
		if len(pods) == 0 {
			results = append(results, Result{
				Template:  slot,
				Image:     image,
				CheckedAt: v.Now().UTC().Format(time.RFC3339),
				Pending:   true,
				Reason:    "no Ready warm-pool pod for this slot yet (if this persists, the image may be failing to start — check the pool pods)",
			})
			continue
		}
		results = append(results, v.validateSlot(ctx, slot, image, port, pods))
	}
	return results, nil
}

// AgentStartGrace is how long after a warm-pool pod turned Ready an
// unreachable agent counts as "still starting" rather than as a broken image.
// Pool pods have no readiness probe, so Kubernetes marks them Ready as soon as
// the container starts, before the agent listens on its control port.
const AgentStartGrace = 60 * time.Second

// readyPodInfo is a Running, Ready warm-pool pod the validator can probe.
type readyPodInfo struct {
	IP, ImageID string
	ReadySince  time.Time
}

// validateSlot probes the slot's Ready pods until one answers and evaluates
// that answer. When none answers, the slot is Pending while any of them is
// within AgentStartGrace of turning Ready (the agent may still be starting),
// and invalid only once they have all been Ready for longer than that.
func (v *Validator) validateSlot(ctx context.Context, slot, image string, port int, pods []readyPodInfo) Result {
	var lastErr error
	newest := time.Time{}
	for _, p := range pods {
		info, err := v.Probe.Info(ctx, fmt.Sprintf("%s:%d", p.IP, port))
		if err == nil {
			return evaluate(slot, image, p.ImageID, info, nil, v.Now())
		}
		lastErr = err
		if p.ReadySince.After(newest) {
			newest = p.ReadySince
		}
	}
	if !newest.IsZero() && v.Now().Sub(newest) < AgentStartGrace {
		return Result{
			Template:  slot,
			Image:     image,
			CheckedAt: v.Now().UTC().Format(time.RFC3339),
			Pending:   true,
			Reason:    fmt.Sprintf("warm-pool agent not answering yet (pod Ready for less than %s): %v", AgentStartGrace, lastErr),
		}
	}
	return evaluate(slot, image, pods[0].ImageID, nil, lastErr, v.Now())
}

// readyPods lists the slot's Running, Ready warm-pool pods (newest Ready
// first is not guaranteed). Warm pods carry the vibed.dev/template label (set
// by warmpools.yaml).
func (v *Validator) readyPods(ctx context.Context, slot string) []readyPodInfo {
	pods := &corev1.PodList{}
	if err := v.Client.List(ctx, pods,
		client.InNamespace(v.Namespace),
		client.MatchingLabels{TemplateLabelKey: slot},
	); err != nil {
		return nil
	}
	var out []readyPodInfo
	for i := range pods.Items {
		p := &pods.Items[i]
		if p.Status.Phase != corev1.PodRunning || p.Status.PodIP == "" || p.DeletionTimestamp != nil {
			continue
		}
		since, ok := readySince(p)
		if !ok {
			continue
		}
		out = append(out, readyPodInfo{IP: p.Status.PodIP, ImageID: firstContainerImageID(p), ReadySince: since})
	}
	return out
}

// readyPod returns the first Ready warm-pool pod for the slot: its IP and
// resolved container ImageID. ImageID is what the gate compares against the
// live pod's identity to detect a mutable-tag content swap.
func (v *Validator) readyPod(ctx context.Context, slot string) (podIP, imageID string, ok bool) {
	pods := v.readyPods(ctx, slot)
	if len(pods) == 0 {
		return "", "", false
	}
	return pods[0].IP, pods[0].ImageID, true
}

// readySince returns when the pod's Ready condition last turned True.
func readySince(p *corev1.Pod) (time.Time, bool) {
	for _, c := range p.Status.Conditions {
		if c.Type == corev1.PodReady {
			return c.LastTransitionTime.Time, c.Status == corev1.ConditionTrue
		}
	}
	return time.Time{}, false
}

// podReady reports whether the pod's Ready condition is True.
func podReady(p *corev1.Pod) bool {
	for _, c := range p.Status.Conditions {
		if c.Type == corev1.PodReady {
			return c.Status == corev1.ConditionTrue
		}
	}
	return false
}

// WarmPodBecameReady reports whether an informer event shows a warm-pool pod
// (one carrying TemplateLabelKey) that is now Ready and was not before: an add
// of a Ready pod (old == nil), or an update from not-Ready to Ready. The
// controller uses it to re-validate as soon as a pool can be probed instead of
// waiting for the next timer pass. Non-Pod objects return false.
func WarmPodBecameReady(oldObj, newObj any) bool {
	n, ok := newObj.(*corev1.Pod)
	if !ok || n.Labels[TemplateLabelKey] == "" || n.DeletionTimestamp != nil || !podReady(n) {
		return false
	}
	if oldObj == nil {
		return true
	}
	o, ok := oldObj.(*corev1.Pod)
	return !ok || !podReady(o)
}

// firstContainerImageID returns the kubelet-resolved imageID of the first
// container in the pod's status, or "" when not reported yet. The string is
// typically "docker-pullable://repo@sha256:…" or "sha256:…" depending on the
// container runtime.
func firstContainerImageID(p *corev1.Pod) string {
	if len(p.Status.ContainerStatuses) == 0 {
		return ""
	}
	return p.Status.ContainerStatuses[0].ImageID
}

// CurrentImageID returns the resolved imageID the warm-pool pod for slot is
// currently running, or ("", false) when no Ready pod exists yet. The gate
// calls this at claim-time (strict mode) to verify the live pod still runs
// the image content the validator approved.
func CurrentImageID(ctx context.Context, c client.Client, namespace, slot string) (string, bool) {
	v := &Validator{Client: c, Namespace: namespace}
	_, imageID, ok := v.readyPod(ctx, slot)
	return imageID, ok
}

// firstContainerImage digs spec.podTemplate.spec.containers[0].image out of an
// unstructured SandboxTemplate.
func firstContainerImage(obj map[string]any) string {
	containers, found, err := unstructured.NestedSlice(obj, "spec", "podTemplate", "spec", "containers")
	if err != nil || !found || len(containers) == 0 {
		return ""
	}
	c, ok := containers[0].(map[string]any)
	if !ok {
		return ""
	}
	img, _ := c["image"].(string)
	return img
}

// Persist writes the results to the validation ConfigMap (created if absent).
func (v *Validator) Persist(ctx context.Context, results []Result) error {
	data := make(map[string]string, len(results))
	for _, r := range results {
		b, err := json.Marshal(r)
		if err != nil {
			return err
		}
		data[r.Template] = string(b)
	}
	cm := &corev1.ConfigMap{}
	key := client.ObjectKey{Namespace: v.Namespace, Name: ConfigMapName}
	err := v.Client.Get(ctx, key, cm)
	if err != nil {
		cm = &corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{Name: ConfigMapName, Namespace: v.Namespace},
			Data:       data,
		}
		return v.Client.Create(ctx, cm)
	}
	cm.Data = data
	return v.Client.Update(ctx, cm)
}

// LoadAll reads every slot's validation result from the ConfigMap (for the
// `vibed validate-images` status report). Returns an empty slice when the
// ConfigMap exists but is empty; an error only when it can't be read.
func LoadAll(ctx context.Context, c client.Client, namespace string) ([]Result, error) {
	cm := &corev1.ConfigMap{}
	if err := c.Get(ctx, client.ObjectKey{Namespace: namespace, Name: ConfigMapName}, cm); err != nil {
		return nil, err
	}
	out := make([]Result, 0, len(cm.Data))
	for _, raw := range cm.Data {
		var r Result
		if json.Unmarshal([]byte(raw), &r) == nil {
			out = append(out, r)
		}
	}
	return out, nil
}

// LoadResult reads one slot's validation result from the ConfigMap. found is
// false when the slot hasn't been validated yet (treated as "not yet known").
func LoadResult(ctx context.Context, c client.Client, namespace, slot string) (Result, bool, error) {
	cm := &corev1.ConfigMap{}
	if err := c.Get(ctx, client.ObjectKey{Namespace: namespace, Name: ConfigMapName}, cm); err != nil {
		return Result{}, false, err
	}
	raw, ok := cm.Data[slot]
	if !ok {
		return Result{}, false, nil
	}
	var r Result
	if err := json.Unmarshal([]byte(raw), &r); err != nil {
		return Result{}, false, err
	}
	return r, true, nil
}

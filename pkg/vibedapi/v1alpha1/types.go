// Package v1alpha1 contains the VibedApp custom resource API.
//
// VibedApp is vibeD's single CRD; everything else reuses agent-sandbox CRDs
// (Sandbox, SandboxTemplate, SandboxClaim, SandboxWarmPool). The CRD shape is
// fixed by refactor.md §3 — keep this file and crds/vibedapp_crd.yaml in
// lockstep via `make manifests`.
package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Lane is the runtime track a VibedApp is scheduled on.
//
// +kubebuilder:validation:Enum=fast;general
type Lane string

const (
	// LaneFast is workerd + static nginx: V8 isolates / static serving for
	// trusted-language workloads (Spin/WASM is planned, not yet shipped).
	LaneFast Lane = "fast"
	// LaneGeneral is Kata+Firecracker microVM isolation for arbitrary code.
	LaneGeneral Lane = "general"
)

// Phase is the high-level VibedApp lifecycle state.
//
// +kubebuilder:validation:Enum=Pending;Claiming;Starting;Ready;Suspended;Failed
type Phase string

const (
	PhasePending   Phase = "Pending"
	PhaseClaiming  Phase = "Claiming"
	PhaseStarting  Phase = "Starting"
	PhaseReady     Phase = "Ready"
	PhaseSuspended Phase = "Suspended"
	PhaseFailed    Phase = "Failed"
)

// Condition types written into VibedAppStatus.Conditions. They live with the
// API types (not the controller) because API consumers read them too — the
// HTTP layer surfaces the Ready condition's reason/message as the failure
// explanation for deploys that never produce a pod, and therefore no logs.
const (
	// ConditionReady is the headline condition: True once the app is
	// serving traffic, False otherwise.
	ConditionReady = "Ready"

	// ConditionSourceValid is True when the spec's Source resolves to
	// exactly one of TarballRef or GitRef.
	ConditionSourceValid = "SourceValid"
)

// EnvVar is a single environment variable passed to the user process.
type EnvVar struct {
	Name  string `json:"name"`
	Value string `json:"value,omitempty"`
}

// Source describes where the app's source tree comes from. Exactly one of
// TarballRef or GitRef is expected; the controller rejects specs that set
// both or neither.
type Source struct {
	// TarballRef is an S3 URL to the gzipped tarball of the app source.
	TarballRef string `json:"tarballRef,omitempty"`

	// GitRef is an optional git URL + commit used instead of a tarball.
	GitRef string `json:"gitRef,omitempty"`
}

// Egress is the per-app outbound network policy. The egress proxy default-
// denies; only hosts listed here (plus vibeD's system hosts, e.g. the source
// store) are reachable. Empty AllowedHosts means the app can reach no external
// hosts at all.
type Egress struct {
	// AllowedHosts are the destination hostnames the app may reach, e.g.
	// "api.openai.com". A leading "*." wildcard matches one or more leading
	// labels ("*.example.com" matches "a.example.com"). Matched on the CONNECT
	// host / HTTP Host by the egress proxy.
	AllowedHosts []string `json:"allowedHosts,omitempty"`
}

// Runtime selects the lane and template, plus per-deploy runtime overrides.
type Runtime struct {
	// Lane is the runtime track; the classifier picks this and the user
	// override is rare.
	Lane Lane `json:"lane"`

	// Template names the prebaked template (e.g. node-24, python-313,
	// static-nginx). Empty falls back to the classifier's default for the
	// lane.
	Template string `json:"template,omitempty"`

	// Entrypoint overrides the autodetected start command in vibed-agent.
	Entrypoint string `json:"entrypoint,omitempty"`

	// Env are environment variables exposed to the user process.
	Env []EnvVar `json:"env,omitempty"`
}

// Resources mirrors the CPU/memory subset of corev1.ResourceRequirements that
// VibedApp exposes. Strings carry K8s quantity syntax ("500m", "256Mi") and
// are passed through verbatim.
type Resources struct {
	// +kubebuilder:default="500m"
	CPU string `json:"cpu,omitempty"`

	// +kubebuilder:default="256Mi"
	Memory string `json:"memory,omitempty"`
}

// VibedAppSpec is the desired state of a VibedApp.
type VibedAppSpec struct {
	// Owner is the authenticated user identity (email or OIDC subject) that
	// created the app. Used for AuthZ and per-user quota.
	Owner string `json:"owner"`

	// Source points to the app's code.
	Source Source `json:"source"`

	// Runtime selects the lane and template.
	Runtime Runtime `json:"runtime"`

	// Egress is the per-app outbound allow-list enforced by the egress proxy.
	Egress Egress `json:"egress,omitempty"`

	// Resources caps CPU/memory for the user process.
	Resources Resources `json:"resources,omitempty"`

	// TTL is the idle TTL before suspend-to-snapshot. Accepts Go duration
	// syntax ("30m", "1h"); validated by the controller.
	//
	// +kubebuilder:default="30m"
	TTL string `json:"ttl,omitempty"`

	// Suspended is the desired-state toggle for suspend/restore. When true the
	// controller releases the app's warm-pool pod and parks it in the Suspended
	// phase; setting it back to false re-claims a pod and re-injects source.
	// In-memory state is not preserved (release & re-materialize).
	Suspended bool `json:"suspended,omitempty"`
}

// VibedAppStatus is the observed state of a VibedApp.
type VibedAppStatus struct {
	// Phase is the coarse-grained lifecycle state.
	Phase Phase `json:"phase,omitempty"`

	// URL is the publicly resolvable URL of the running app, set once the
	// router has wired a route. Empty in Pending/Claiming/Starting.
	URL string `json:"url,omitempty"`

	// Backend is the runtime backend that delivers this app's lane (for
	// example "agent-sandbox", "workerd", or a plugin backend). Set on the
	// first reconcile and never changed afterwards, so a later change to the
	// controller's lane→backend mapping only affects new apps.
	Backend string `json:"backend,omitempty"`

	// SandboxRef references the sandbox backing this app (an agent-sandbox
	// Sandbox CR for the built-in backend; backend-defined otherwise).
	SandboxRef string `json:"sandboxRef,omitempty"`

	// PodIP is the in-cluster IP of the bound Sandbox pod, populated once a
	// SandboxClaim has been bound. The controller uses this to reach
	// vibed-agent's control API (port 9000) and to inject source. Cleared on
	// Suspended. NOTE: a raw pod IP goes stale when the Sandbox pod is
	// recreated, so it is NOT the routing target — see RouteTarget.
	PodIP string `json:"podIP,omitempty"`

	// RouteTarget is the stable upstream ("host:port") vibed-router proxies
	// to. For general-lane apps it's the cluster-DNS name of the per-app
	// Service (which re-selects the bound pod across restarts, so it survives
	// pod-IP churn); for the workerd fast lane it's the worker's host:port.
	// Empty until Ready. The router falls back to PodIP when this is unset.
	RouteTarget string `json:"routeTarget,omitempty"`

	// LastDeployedAt is when the app last transitioned to Ready.
	LastDeployedAt *metav1.Time `json:"lastDeployedAt,omitempty"`

	// ObservedGeneration is the metadata.generation whose spec is currently
	// deployed. A Ready app whose generation has moved past it (a redeploy
	// or rollback rewrote spec.source) is re-injected. Zero means unknown:
	// the app went Ready under a controller that did not record it.
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// SnapshotRef is the S3 URL of the latest Firecracker snapshot. Empty
	// when no snapshot has been taken yet; populated on first suspend and
	// used to fast-path redeploys via snapshot-restore.
	SnapshotRef string `json:"snapshotRef,omitempty"`

	// Conditions reports detailed status using the standard metav1.Condition
	// shape, so consumers can match on Type/Status/Reason.
	//
	// +listType=map
	// +listMapKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// VibedApp is a user-deployed application.
//
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=vapp
// +kubebuilder:printcolumn:name=Phase,type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name=URL,type=string,JSONPath=`.status.url`
// +kubebuilder:printcolumn:name=Runtime,type=string,JSONPath=`.spec.runtime.template`
// +kubebuilder:printcolumn:name=Age,type=date,JSONPath=`.metadata.creationTimestamp`
type VibedApp struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   VibedAppSpec   `json:"spec"`
	Status VibedAppStatus `json:"status,omitempty"`
}

// VibedAppList is a list of VibedApp.
//
// +kubebuilder:object:root=true
type VibedAppList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`

	Items []VibedApp `json:"items"`
}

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
	// LaneFast is workerd + static sites: V8 isolates / static serving for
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

	// ConditionAvailable says whether a Ready app is serving right now, from
	// regular health checks. False means deployed but not serving, with the
	// cause in reason and message. It exists only while the app is Ready and
	// its runtime backend can report health.
	ConditionAvailable = "Available"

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
	// TarballRef references the gzipped tarball of the app source: an
	// s3://<bucket>/<key> reference (s3 backend; vibed-controller pre-signs a
	// GET URL from it at inject time) or an in-cluster served URL.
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

	// Credentials are secrets the egress gateway adds to the app's requests
	// to specific hosts, so the app itself never holds them. Alpha: requires
	// the Envoy egress engine with egressControl.credentials.enabled. A host
	// listed here is TLS-terminated by the gateway for this app only (with a
	// certificate from the cluster's egress CA, which sandboxes trust); other
	// hosts stay blind tunnels.
	//
	// +listType=map
	// +listMapKey=name
	// +kubebuilder:validation:MaxItems=32
	Credentials []EgressCredential `json:"credentials,omitempty"`
}

// EgressCredential is one secret the gateway injects into requests to Host.
type EgressCredential struct {
	// Name identifies the credential within the app (audit logs, placeholder).
	//
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`
	Name string `json:"name"`

	// Host is the exact destination hostname (no wildcard, no port). It must
	// also be in AllowedHosts. Only HTTPS on port 443 is inspected.
	//
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([a-z0-9.-]{0,251}[a-z0-9])?$`
	Host string `json:"host"`

	// Header is the request header the gateway sets, e.g. "Authorization".
	//
	// +kubebuilder:validation:Pattern=`^[A-Za-z0-9-]{1,64}$`
	Header string `json:"header"`

	// Format is the header value with "{{value}}" where the secret goes,
	// e.g. "Bearer {{value}}". Empty means the bare secret.
	//
	// +kubebuilder:validation:MaxLength=256
	Format string `json:"format,omitempty"`

	// ValueFrom references the secret through vibeD's secret schemes, e.g.
	// "openbao:kv/data/apps/foo#openai". Only references the operator allows
	// (egressControl.credentials.allowedRefs) are accepted.
	//
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=512
	ValueFrom string `json:"valueFrom"`

	// PlaceholderEnv, if set, is an environment variable the app gets with an
	// opaque placeholder instead of the secret, for client libraries that
	// insist on an API key being present.
	//
	// +kubebuilder:validation:Pattern=`^[A-Z_][A-Z0-9_]{0,63}$`
	PlaceholderEnv string `json:"placeholderEnv,omitempty"`
}

// Runtime selects the lane and template, plus per-deploy runtime overrides.
type Runtime struct {
	// Lane is the runtime track; the classifier picks this and the user
	// override is rare.
	Lane Lane `json:"lane"`

	// Template names the prebaked template (e.g. node-24, python-313,
	// static). Empty falls back to the classifier's default for the lane.
	// The deprecated name static-nginx is accepted as an alias for static.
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
// +kubebuilder:printcolumn:name=Available,type=string,JSONPath=`.status.conditions[?(@.type=="Available")].status`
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

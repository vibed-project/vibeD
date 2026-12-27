# Threat model

> v0.1.3. Review this document when a trust boundary changes; ADRs referenced
> throughout carry the detailed contracts.

## What routeD is trusted with

routeD decides which model tier serves a request. It never holds provider
credentials and never calls model providers (ADR-0001); the blast radius of
a fully compromised routeD is therefore **misrouting**: sending a request to
a cheaper / non-sovereign / lower-quality tier, failing to BLOCK, or denial
of service. That is serious (sovereignty violations are the point of the
product) but bounded: provider keys, billing and response content live in
the gateway.

Assets, most valuable first:

1. **Routing integrity**: the guarantee that hard constraints (data class,
   jurisdiction, CLOUD Act exposure, risk caps) are enforced before any
   optimisation (ADR-0003).
2. **Request content**: prompts pass through routeD in both ingress modes.
   They must never be persisted or logged (invariant; enforced by review,
   the feedback-journal test asserts no request content lands on disk).
3. **Routing configuration**: the four CRDs and the compiled snapshot.
4. **The decision record**: headers / spans / journal used for audit.

## Trust boundaries and threats

### 1. Caller -> router (untrusted)

Threats: header spoofing to reach a forbidden tier, prompt injection to
influence classification, oversized / malformed bodies, path smuggling.

Mitigations: `X-Routed-*` request headers are untrusted and can only
tighten a decision; policy override requires `overridable: true`
(ADR-0007). Inbound `x-routed-*` is stripped before anything is forwarded
in both modes (tested inline, ext_proc and e2e). Bodies are size-capped
before parsing; unparseable bodies fail closed (400, nothing forwarded).
Paths are normalised and dot-segment / encoded-separator smuggling is
rejected; only the `/v1` surface is forwarded by default. Classification
influences findings, but a classifier can only ever tighten what the
heuristics find (risk = max(model, heuristics), ADR-0016), and a degraded
classifier triggers the policy fallback, never a permissive guess
(ADR-0006).

Optional: the forwarding path can require a hiveD Run token (ADR-0028),
verified offline against the Keeper's public keys. It cuts off callers with
no Run, names the hive, Colony and Run in each decision, and keeps the token
from the gateway. Residual: tokens are bearer secrets valid until `exp`
(there is no per-token revocation; remove the signing key to revoke), the
policy hint headers `X-Routed-Tenant` / `X-Routed-Agent` are still chosen by
the caller, and ext_proc mode does not verify tokens (authenticate at Envoy).

Optional: a central PDP (OpenID AuthZEN, ADR-0030) can remove model tiers per
Run, Colony or person. It only narrows, so a compromised or misconfigured PDP
cannot route a request to a tier the policy excluded; it can deny service.
No answer, an error or a malformed answer denies every tier (fail closed), and
the PDP only ever sees identifiers from the verified token plus tier names,
never prompts. Residual: with the PDP on, its availability is the router's
availability, and cached answers delay a revocation by the cache TTL.

Optional: with SPIFFE configured (ADR-0029) the listener is mTLS, and the
decision API and the forwarded model API need an allowed SPIFFE ID, taken
from a verified certificate or JWT-SVID and never from a header. Residual:
the allowlist is static, a compromised allowed workload is trusted until it
is removed, probes and metrics stay open on the same port, and ext_proc mode
is not covered.

Residual: a caller who can freely rephrase prompts can steer the *task*
classification (e.g. phrase everything as "chat"); policies must not treat
task labels as a security boundary. Data classes with header/PII detection
plus hard constraints are the security boundary.

### 2. Router -> gateway

Threats: routeD's rewrite being ignored; response tampering.

Mitigations: the gateway is the enforcement point by design; integration
guides require honouring the rewritten `model` and failing closed
(`failure_mode_allow: false`). Upstream responses cannot spoof decision
headers (`X-Routed-*` from upstream is stripped; tested). routeD does not
inspect responses; response integrity is the gateway/TLS story.

Residual: a malicious gateway defeats routing entirely. The gateway is
inside the trust base; choose and secure it accordingly.

### 3. Operator -> API server / router (control plane)

Threats: malicious or malformed CRDs; snapshot tampering in distribution;
a compromised operator writing arbitrary cluster state.

Mitigations: one pure compiler validates everything (ADR-0008); the
admission webhook rejects bad CRDs with attributed diagnostics, fail-open
by default so it cannot lock out remediation (ADR-0015). Snapshots are
content-hashed; the router logs the hash on every swap and each decision
records `snapshotHash` for audit. Operator RBAC is minimal (read CRDs,
write status, one ConfigMap, one Lease); the router has **no** Kubernetes
API access at all (ADR-0014). gRPC snapshot distribution is plain TCP by
default, with mutual TLS opt-in (ADR-0021).

Residual / gaps: anyone with CRD write access controls routing; that is the
intended administrative boundary - protect it with Kubernetes RBAC. The
snapshot gRPC stream serves plain TCP by default; enable mutual TLS with
`--snapshot-tls-dir` on both sides (ADR-0021), or restrict the operator's
9090 to router pods with a NetworkPolicy.

### 4. Model artifacts (supply chain)

Threats: a swapped classifier or learned-router model silently loosening
routing; registry compromise; cache poisoning.

Mitigations: every remote artifact is digest-pinned and verified before
use, cache hits re-verify, mismatches never enter the cache (ADR-0016).
`oci://` pulls verify the manifest against the pinned digest and the layer
against the manifest (ADR-0019), and with `ROUTED_ARTIFACT_COSIGN_PUB`
set, every `oci://` artifact must additionally carry a valid cosign
signature by the configured key, checked before any bytes are fetched
(ADR-0022; fail closed). Private registries authenticate with a Docker
config file (`ROUTED_REGISTRY_AUTH_FILE`, ADR-0023): credentials only travel
over HTTPS, are never forwarded on redirects or logged, and grant access
without adding trust. A configured model that fails to load
stops startup rather than degrading silently. Structurally, models can
only tighten decisions: classifier risk is floored by the heuristics, and
learned-router predictions only refine `predictedQuality` inside the
engine after hard constraints.

Residual: digest pinning authenticates *content*, not *choice*: whoever
writes the RouterProfile chooses the model. That is again the CRD-write
administrative boundary.

### 5. Release artifacts

Threats: tampered images / chart; dependency compromise.

Mitigations: images are cosign-signed (keyless, CI identity) with CycloneDX
SBOMs; `cargo deny` gates advisories and licenses in CI; the toolchain and
runtime images are digest-pinned Debian releases in lockstep (ADR-0002,
ADR-0019). Builds are reproducible from a tag in CI only.

### 6. Telemetry, feedback and the learning loop

Threats: prompt leakage through logs / spans / journal; feedback poisoning
to degrade future routing; disk exhaustion.

Mitigations: prompts are never logged; the optional prompt hash is salted
and off by default. The decision journal carries closed-vocabulary labels
only (tested). Feedback never changes routing online (ADR-0018); poisoned
feedback can only degrade a *future, offline-trained* model, which ships
through the same review-and-pin pipeline as any artifact and still cannot
loosen hard constraints. Journal writes are bounded and drop-not-block, and optional rotation
(ADR-0025) bounds the journal's disk use.
Client-controlled strings are length-capped before reaching logs or spans.

Residual: feedback is unauthenticated by default, beyond the platform's
ingress controls; an `Authenticator` composed in at build time can require
caller identity on `/v1/decide` and `/v1/feedback` (ADR-0020). Rate limiting
and end-user auth are the gateway's job (ADR-0001).
Journal files grow unbounded on the emptyDir; rotate or ship them.

### 7. Denial of service

Body caps before parsing, classification behind a bounded semaphore with
strict timeouts, streaming idle watchdogs, bounded decision-header size,
and fail-closed readiness. routeD inherits the platform's L4/L7 protections
for volumetric attacks.

## Known gaps (tracked, post-v0.1.0)

None open. The webhook `failurePolicy: Fail` guidance is in
`docs/operations.md`, and private OCI registries are supported (ADR-0023).
New gaps are added here when they are found.

---
sidebar_position: 4
title: Operations
---

# Operations

Running routeD in production: what gets deployed, how configuration reaches the
routers, what to watch, and how to verify what you are running.

The security model behind these mechanics, including what a compromised
component can and cannot do, is in the [threat model](./threat-model.md).

## Deployment shape

The Helm chart installs one or two Deployments plus the CRDs.

| Component | Purpose | Scaling |
|-----------|---------|---------|
| `routed` (router) | Serves the chosen ingress mode, the decision and feedback APIs, health and metrics. Holds the snapshot in an atomic pointer and hot-swaps it. | Stateless, scale horizontally |
| `routed-operator` | Watches the four CRDs, compiles them into a snapshot, serves it to routers, writes status, optionally serves the admission webhook. | Every replica compiles and serves independently; writes are leader-gated |

Ports and endpoints:

| Component | Port | Serves |
|-----------|------|--------|
| Router | 8080 (`--http-addr`) | Inline ingress (inline mode), `POST /v1/decide`, `POST /v1/feedback`, `/healthz`, `/readyz`, `/metrics` |
| Router | 9002 (`--extproc-addr`) | Envoy `ext_proc` gRPC service, ext_proc mode only |
| Operator | 8080 | Prometheus metrics |
| Operator | 8081 | Liveness and readiness probes |
| Operator | 9090 | `SnapshotService` gRPC stream |
| Operator | 9443 | Validating admission webhook, when enabled |

The chart's defaults are conservative: `runAsNonRoot` as uid 65532, a read-only
root filesystem, all capabilities dropped, the `RuntimeDefault` seccomp
profile, a liveness probe on `/healthz` and a readiness probe on `/readyz`, and
a 75 second termination grace period so in-flight streams can finish.

The router never talks to the Kubernetes API in any distribution mode, so the
chart creates **no** RBAC for it. The operator's `ClusterRole` covers only what
it needs: read the four `routed.io` kinds, update their status subresources,
and manage the fallback snapshot ConfigMap and the leader-election Lease.

### Install

```sh
helm install routed oci://ghcr.io/vibed-project/charts/routed --version 0.1.9 \
  --namespace ai-platform --create-namespace \
  --set mode=extproc \
  --set image.tag=v0.1.9 \
  --set operator.enabled=true \
  --set operator.webhook.enabled=true
```

Helm installs the CRDs on first install only. Upgrade them explicitly with
`kubectl apply -f config/crd/` before upgrading the chart.

Values worth knowing:

| Value | Default | Meaning |
|-------|---------|---------|
| `mode` | `inline` | `inline` or `extproc` |
| `upstream` | `""` | Gateway URL, inline mode only |
| `operator.enabled` | `false` | Run the operator and take snapshots from it |
| `operator.distribution` | `grpc` | `grpc` stream, or `configmap` file mount |
| `operator.watchNamespace` | `""` (all) | Restrict the operator to one namespace |
| `operator.leaderElect` | `true` | Required for more than one operator replica |
| `operator.webhook.enabled` | `false` | Serve the validating admission webhook |
| `operator.webhook.failurePolicy` | `Ignore` | `Fail` for hard admission gating |
| `operator.podDisruptionBudget.enabled` | `false` | PodDisruptionBudget for the operator (`minAvailable` or `maxUnavailable`); needs `replicaCount >= 2` with `minAvailable: 1` |
| `operator.affinity`, `operator.topologySpreadConstraints`, `operator.nodeSelector`, `operator.tolerations` | empty | Scheduling for the operator pods |
| `routing.enabled` | `false` | Operator-less mode: mount routing YAML as a ConfigMap |
| `feedback.enabled` | `false` | Persist the decision journal and feedback for offline training |
| `feedback.rotate.maxBytes` / `maxAgeSeconds` / `keep` | `0` / `0` / `5` | Journal rotation by size and age, rotated files kept per stream; `0` disables a trigger (ADR-0025) |
| `otlpEndpoint` | `""` | OTLP gRPC endpoint for trace export |
| `extraContainers`, `extraVolumes` | `[]` | Sidecars and volumes appended to the router pod |
| `extraVolumeMounts` | `[]` | Volume mounts for the router container, for volumes from `extraVolumes` |

## Configuration flow

```text
CRDs  ->  operator: relist all four kinds, compile once  ->  content-hashed Snapshot
                                                                      |
                              gRPC SnapshotService.Watch (primary)  ---+---> router (hot swap)
                              ConfigMap written by the leader       ---+---> router (file mount)
```

Every operator replica watches the four kinds, relists on any change and runs
the same pure compiler that `routedctl validate` and the router's file source
run. Compilation is deterministic, so replicas independently produce
byte-identical snapshots and can serve watchers with no coordination between
them. Adding a replica improves read availability immediately.

Leader election gates only the two write paths: status on the custom resources
(`status.conditions`, plus `compiledHash` on `RoutingPolicy`) and the fallback
ConfigMap. It does not gate gRPC serving, so losing the lease never interrupts
snapshot delivery. Design and rationale:
[ADR-0014](./adr/0014-operator-reconciliation-and-distribution.md).

The router picks its snapshot source in a fixed precedence:

| Flag | Source |
|------|--------|
| `--snapshot-addr` | Operator gRPC stream (primary) |
| `--snapshot-path` | Compiled snapshot JSON file, the operator's ConfigMap fallback mounted as a volume |
| `--resources` | Local resource files compiled by the router itself, for standalone or operator-less installs |

If none is set the router never becomes ready. Both distribution paths carry
the same compiled document, so they cannot disagree with each other or with
`routedctl explain` on the same objects.

### Watching a rollout

- `kubectl get routingpolicy -n ai-platform` prints a `Ready` column for each
  policy, alongside its priority and objective mode.
- `kubectl get routingpolicy <name> -n ai-platform -o jsonpath='{.status.compiledHash}'`
  gives the snapshot hash that policy last compiled into.
- The router logs `snapshot loaded` with the hash on every swap.
- Every decision carries `snapshotHash`, and `routed_snapshot_age_seconds`
  tracks how stale the loaded snapshot is.

Matching hashes across `routedctl validate`, the policy status and a live
decision is the quickest way to confirm that what you reviewed is what is
serving.

### Trying a change before it ships

`routedctl simulate` replays a JSONL file of requests against a set of
resources offline, using the same pipeline as `routedctl explain`, and prints
outcome, tier, cost and block summaries:

```sh
routedctl simulate --policy resources.yaml --requests traffic.jsonl
```

Each line is either a bare OpenAI-format request or
`{"request": ..., "path": ..., "headers": {...}}`. No cluster is involved, so a
policy change can be evaluated against real traffic shapes before it is
applied.

### Mutual TLS for the snapshot stream

Plain TCP is the default, on the assumption that a NetworkPolicy fences the
operator's port to router pods. Where the network is not a boundary, or the
snapshot source is remote, enable mutual TLS symmetrically:

```sh
routed-operator --snapshot-tls-dir /etc/routed/tls          # requires CA-signed client certs
routed          --snapshot-tls-dir /etc/routed/tls \
                --snapshot-tls-domain routed-operator.ai-platform.svc
```

Each directory holds `tls.crt`, `tls.key` and `ca.crt`, which is a Kubernetes
TLS secret plus the peer CA, so cert-manager output mounts directly.
There is no self-signed fallback: no directory means no TLS.
See [ADR-0021](./adr/0021-snapshot-distribution-mtls.md).

Rotation needs no restart (ADR-0026). The operator re-reads its directory for
new connections, at most every 5 seconds, and the router re-reads its own on
every reconnect, so a cert-manager renewal or a new CA applies once the
kubelet has updated the mounted Secret (typically within a minute). A
rotation that cannot be loaded, such as a key that does not match the
certificate, is logged and the previous certificates stay in use. Established
streams keep their TLS session; restart the operator to cut off a router
whose CA you no longer trust.

## Admission validation

With `operator.webhook.enabled=true`, the operator serves `POST /validate` over
TLS and validates `CREATE` and `UPDATE` of the four kinds by running the same
compiler as the reconciler over current cluster state with the incoming object
substituted. A write is denied only by error diagnostics attributed to the
incoming object, so a pre-existing error elsewhere never blocks an unrelated
edit; warnings attributed to the object come back as admission warnings.
Deletions are allowed unexamined.

The webhook never mutates objects, which keeps `sideEffects: None` honest.

`failurePolicy` defaults to `Ignore`, deliberately: the operator's status
conditions are the authoritative asynchronous safety net, and a webhook outage
must not lock anyone out of editing the very resources that would fix it. Set
`operator.webhook.failurePolicy=Fail` for hard gating, accepting that a webhook
outage becomes a CRD write outage.

### Running with `failurePolicy: Fail`

Choose `Fail` when an invalid routing resource must never be stored, for
example when a change pipeline treats a successful `kubectl apply` as proof
the configuration compiles. Keep `Ignore` when routing changes are part of
incident response, since that is exactly when a webhook outage hurts most.

What `Fail` changes, and what it does not:

- The API server rejects a write when it cannot get an answer from the
  webhook: no ready operator endpoint, a TLS error, or no response within the
  5 second `timeoutSeconds`.
- It does not make the webhook itself stricter. When the operator cannot
  list cluster state it still admits the write and logs a warning, and the
  status conditions catch a bad object afterwards.
- The blast radius is the four routed.io kinds, on `CREATE` and `UPDATE`
  only. Other cluster objects are unaffected, and `DELETE` of routed
  resources keeps working during an outage.
- Routing is unaffected. Routers keep serving their last snapshot; only
  configuration changes stop.

Before switching, make an outage unlikely and short:

1. Run at least two operator replicas (`operator.replicaCount=2`). Every
   replica serves the webhook, and only leader-gated status writes depend on
   the Lease, so a second replica is a full standby for admission.
2. Turn on the operator's PodDisruptionBudget so node drains cannot take all
   replicas down at once, and
3. spread the replicas across nodes so one node failure does not remove
   both:

   ```yaml
   operator:
     replicaCount: 2
     webhook:
       enabled: true
       failurePolicy: Fail
     podDisruptionBudget:
       enabled: true
       minAvailable: 1        # or maxUnavailable: 1, not both
     topologySpreadConstraints:
       - maxSkew: 1
         topologyKey: kubernetes.io/hostname
         whenUnsatisfiable: DoNotSchedule
         labelSelector:
           matchLabels:
             app.kubernetes.io/name: routed-operator
             app.kubernetes.io/instance: routed   # your release name
   ```

   The chart refuses a budget that would block every drain (for example
   `minAvailable: 1` with one replica) and one that sets both
   `minAvailable` and `maxUnavailable`. `operator.affinity`,
   `operator.nodeSelector` and `operator.tolerations` are available too.
4. Order installs. An operator pod turns ready only after its first
   compile, so resources applied in the same step as the operator are
   denied until then. Wait for `kubectl rollout status deploy/routed-operator`
   (or use sync waves in Argo CD) before applying routing resources.
5. Alert on operator availability, not only on routing metrics: a webhook
   outage under `Fail` shows up as failed `kubectl apply` and stalled GitOps
   syncs, not as routing errors.

Break glass. If the webhook is down and a routing change cannot wait, switch
the configuration back to fail-open:

```bash
kubectl patch validatingwebhookconfiguration routed-operator --type=json \
  -p '[{"op":"replace","path":"/webhooks/0/failurePolicy","value":"Ignore"}]'
```

The configuration is named after the operator (`<release>-operator`). This
needs write access to `validatingwebhookconfigurations`, which should be
limited to cluster administrators. The next `helm upgrade` restores the
configured value, so fix the operator, then upgrade to return to `Fail`.

The chart generates a self-signed certificate on first install, stores it in a
`kubernetes.io/tls` Secret and reuses it on upgrade so the `caBundle` and the
served certificate cannot drift apart. To rotate, delete the Secret and
upgrade, or replace it with cert-manager-managed material, since the operator
only reads files. The operator picks up the new certificate without a restart
once the kubelet has updated the mounted Secret (ADR-0026). Until then the
API server already trusts the new CA while the old certificate is served, so
with `failurePolicy: Fail` writes are rejected for up to about a minute:
rotate when no routing change is due. Details in
[ADR-0015](./adr/0015-admission-validation.md).

## Telemetry

### Metrics

Prometheus text format on `/metrics`, with no request-derived labels, so
cardinality is bounded by configuration.

| Metric | Labels | Meaning |
|--------|--------|---------|
| `routed_decisions_total` | `outcome`, `policy`, `tier`, `data_class`, `mode` (`inline`, `extproc`, `decide`, `dry-run`) | Decisions taken |
| `routed_decision_latency_seconds` | histogram | Decision latency |
| `routed_estimated_cost_eur_total` | `name` (tier) | Estimated spend routed to each tier |
| `routed_estimated_savings_eur_total` | | Estimated savings against the most expensive surviving candidate |
| `routed_classifier_latency_seconds` | `name` (classifier), histogram | Classification latency |
| `routed_classifier_errors_total` | `classifier`, `kind` | Classifier errors and timeouts |
| `routed_blocked_total` | `name` (reason) | Blocks by reason |
| `routed_snapshot_age_seconds` | | Seconds since the current snapshot was loaded |
| `routed_upstream_requests_total` | `status` | Inline-mode forwarding results |
| `routed_hint_ignored_total` | `name` (kind) | Ignored or rejected `X-Routed-*` hints |
| `routed_requests_rejected_total` | `name` (reason, for example `not-ready`, `malformed`) | Requests rejected before a decision was made |

Counter families appear in a scrape once they have their first observation.
The operator exposes its own metrics on its metrics port:
`routed_operator_reconciles_total`, `routed_operator_compile_errors` (compile
errors in the most recent reconcile) and `routed_operator_is_leader`.
`examples/observability/grafana-dashboard.json` is an importable dashboard over
these series.

Two of them are worth alerting on: a rising `routed_classifier_errors_total`
means decisions are falling back rather than being reasoned, and a
`routed_snapshot_age_seconds` older than your last configuration change means
that change has not reached the routers.

### Traces and logs

Setting `--otlp-endpoint` or `OTEL_EXPORTER_OTLP_ENDPOINT` exports a
`routed.decision` span per decision over OTLP gRPC, carrying every decision
field including the compact candidate list. Inbound W3C `traceparent` is
honoured and propagated upstream. Logs are JSON, one line per decision at
`info` with the same fields, and `RUST_LOG` controls verbosity.

Prompts are never logged or attached to spans. `--log-prompt-hashes` with
`ROUTED_PROMPT_HASH_SALT` records a salted SHA-256 of the classified text for
correlation, and is off by default. Schema:
[ADR-0013](./adr/0013-telemetry-schema.md).

Latency budgets and how to run the gates are in
[performance](./performance.md).

## The feedback loop

Feedback is optional, local and offline. It never changes routing while the
router is running.

```text
router --feedback-dir  ->  decisions.jsonl + feedback.jsonl  ->  trainer  ->  model.onnx
                                                                                  |
                                                                                  v
                                        RouterProfile.spec.learnedRouter.uri (digest-pinned)
```

1. **Collect.** `--feedback-dir` (Helm: `feedback.enabled=true`, default
   `/var/lib/routed/feedback` on an emptyDir) appends two JSONL streams through
   a bounded channel and a writer task. The request path never blocks on disk;
   when the channel is full, records are dropped and counted.
   - `decisions.jsonl`: one record per decision. Closed-vocabulary labels and
     routing facts only, never request content.
   - `feedback.jsonl`: one record per accepted `POST /v1/feedback`, joined to
     decisions on `decisionId`.
2. **Rotate and ship.** By default the files grow until something removes
   them, and on the chart's emptyDir that ends in an eviction. Turn on
   rotation (ADR-0025) and run a shipper as a sidecar, which is what
   `extraContainers` and `extraVolumes` are for:

   ```yaml
   feedback:
     enabled: true
     rotate:
       maxBytes: 67108864     # 64 MiB per file
       maxAgeSeconds: 86400   # and at least daily
       keep: 5                # decisions.jsonl.1 .. .5
   ```

   Flags: `--feedback-rotate-bytes`, `--feedback-rotate-secs`,
   `--feedback-keep`. Rotation renames the active file to `<name>.1`, shifts
   older files up and deletes the oldest, so disk use per stream stays near
   `(keep + 1) * maxBytes`. A record is never split across files, and a
   failed rotation keeps appending rather than dropping records. A shipper
   must follow renames (Vector and Fluent Bit do by default); a reader that
   only tracks a byte offset can lose lines at each rotation. Size `keep`
   for the shipper's worst-case delay, because the router deletes rotated
   files past it.
3. **Train.** Export the snapshot the decisions were made against, then run the
   offline trainer from `trainer/` (Python 3.12 with `uv`; numpy and onnx):

   ```sh
   routedctl validate resources.yaml --emit-snapshot snapshot.json
   uv run routed-train \
     --decisions feedback/decisions.jsonl* \
     --feedback feedback/feedback.jsonl* \
     --snapshot snapshot.json \
     --out out/
   ```

4. **Deploy.** Hash and publish `out/model.onnx`, set
   `RouterProfile.spec.learnedRouter.uri` to the digest-pinned URI, and enable
   it per policy with `learnedRouter.enabled` and `minConfidence`. A router
   built with the `onnx` feature loads it at startup.

A trained model can only refine `predictedQuality`. Poisoned feedback can
therefore degrade a future, offline-trained model, and that model still cannot
loosen a hard constraint. Feedback is unauthenticated by default; see
[Access to the decision APIs](#access-to-the-decision-apis). Contract:
[ADR-0018](./adr/0018-feedback-records-and-learned-router.md).

## Model artifacts

Classifier, embedder, learned-router and detector artifacts (models and
tokenizers) are referenced by URI from `RouterProfile` and resolved into a
content-addressed cache:

| Scheme | Trust |
|--------|-------|
| `https://...@sha256:<hex>` | Digest pin mandatory; fetched bytes must match |
| `oci://<registry>/<repo>@sha256:<manifest digest>` | Manifest verified against the pin, then the layer against the manifest. Tags are rejected |
| `file:///...` | Loaded as-is; an optional `@sha256:` suffix is verified when present |

Cache hits re-verify the digest, downloads are written to a temp file and
renamed into place only after verification, and a mismatch never enters the
cache. `routedctl models pull <uri>` pre-warms the same cache the router uses.
The cache directory comes from `ROUTED_MODEL_CACHE`, defaulting to
`~/.cache/routed/models` (or `/var/cache/routed/models` when `HOME` is unset). Because the chart runs the router with a read-only
root filesystem, an install that fetches remote artifacts needs a writable
volume with `ROUTED_MODEL_CACHE` pointing at it.

Set `ROUTED_ARTIFACT_COSIGN_PUB` to the path of a cosign public key (an ECDSA
P-256 `cosign.pub` in PEM form) to additionally require
a valid signature on every `oci://` artifact, checked before any artifact bytes
are fetched. It fails closed in both directions: a missing signature manifest
is a verification failure rather than a fallback to pin-only trust, and an
unreadable key makes every `oci://` fetch fail rather than silently skipping
verification. Scope is `oci://` only, since `https://` and `file://` have no
standardised signature channel. See
[ADR-0022](./adr/0022-cosign-artifact-verification.md) and
[ADR-0016](./adr/0016-artifact-resolution-and-onnx-contract.md).

### Private registries

Set `ROUTED_REGISTRY_AUTH_FILE` to a Docker config JSON file to pull `oci://`
artifacts from private repositories. It is the format `docker login` and
`podman login` write, and the `.dockerconfigjson` key of a
`kubernetes.io/dockerconfigjson` Secret, so an image pull secret works as is:

```bash
kubectl -n routed-system create secret docker-registry routed-model-registry \
  --docker-server=ghcr.io --docker-username=<user> --docker-password=<token>
```

```yaml
extraEnv:
  - name: ROUTED_MODEL_CACHE
    value: /var/cache/routed/models
  - name: ROUTED_REGISTRY_AUTH_FILE
    value: /var/run/routed-registry/.dockerconfigjson
extraVolumes:
  - name: model-cache
    emptyDir: {}
  - name: registry-auth
    secret:
      secretName: routed-model-registry
extraVolumeMounts:
  - name: model-cache
    mountPath: /var/cache/routed/models
  - name: registry-auth
    mountPath: /var/run/routed-registry
    readOnly: true
```

How it behaves:

- Credentials are looked up by the registry host of the `oci://` URI,
  including the port. A host without an entry is pulled anonymously, so
  public artifacts keep working.
- Entries need `auth` (base64 `user:password`) or `username` and `password`.
  Credential helpers (`credsStore`, `credHelpers`) are never run, and entries
  with only `identitytoken` or `registrytoken` are rejected with a
  diagnostic. For registries with short-lived tokens (ECR), keep the Secret
  refreshed with a controller, as for image pull secrets.
- The file is read on every pull, so a rotated Secret applies to the next
  pull without a restart.
- It fails closed: when the variable is set but the file is missing or not
  valid JSON, every `oci://` pull fails instead of falling back to anonymous
  access.
- Credentials only travel over HTTPS (loopback registries excepted), are not
  forwarded on redirects, and never appear in logs or errors. They decide
  whether a pull is allowed, not whether an artifact is trusted: the digest
  pin and cosign verification apply unchanged.

Give the credentials pull-only access to the model repositories: anyone who
can read the router's Secrets or exec into its pod can read them.
`routedctl models pull` honours the same variable, for example
`ROUTED_REGISTRY_AUTH_FILE=~/.docker/config.json` when the login stored
inline credentials. See
[ADR-0023](./adr/0023-oci-registry-credentials.md).

## Supply chain

Releases are built only in CI, from a tag, by
`.github/workflows/release.yml`.

| Artifact | Where | Verification |
|----------|-------|--------------|
| `routed`, `routed-operator` images | `ghcr.io/vibed-project/*`, multi-arch | cosign keyless signatures using the GitHub OIDC workflow identity |
| Helm chart | `oci://ghcr.io/vibed-project/charts/routed` | Chart version equals the release version |
| SBOMs | Attached to the GitHub release | CycloneDX, one per binary, generated by `cargo cyclonedx` (`make sbom`) |
| Release files | GitHub release | `SHA256SUMS` |

Verify an image before rolling it out:

```sh
cosign verify \
  --certificate-identity-regexp '^https://github.com/vibed-project/routeD/' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  ghcr.io/vibed-project/routed:v0.1.9
```

Verify downloaded release files (chart package and SBOMs) against the
release's `SHA256SUMS`:

```sh
gh release download v0.1.9 -R vibed-project/routeD --dir routed-v0.1.9
cd routed-v0.1.9 && sha256sum -c SHA256SUMS
```

`SHA256SUMS` itself is not signed, so it detects corrupted or mismatched
downloads; the cosign signature on the images is the authenticity check.

`cargo deny` gates advisories and licenses in CI, and the toolchain and runtime
images are digest-pinned Debian releases kept in lockstep. Local builds are
marked `-dev` and are never signed. Release process and rationale:
[ADR-0019](./adr/0019-supply-chain-and-release.md).

Signing authenticates *what* you are running. It does not authenticate
*choices*: whoever can write a `RouterProfile` chooses which model is pinned,
and whoever can write a `RoutingPolicy` controls routing. That is the intended
administrative boundary, and Kubernetes RBAC is what protects it.

## Access to the decision APIs

`POST /v1/decide` and `POST /v1/feedback` are cluster-internal APIs. By default
they are unauthenticated, on the assumption that a NetworkPolicy or service
mesh fences them. For deployments that need caller identity, the inline ingress
crate exposes an `Authenticator` seam whose default is allow-all; an
implementation is composed in at build time and enforced on both endpoints
before any body is read, returning the standard OpenAI error envelope on
denial. `/healthz`, `/readyz` and `/metrics` stay open for probes and scrapers.

End-user traffic is not authenticated here by design: those credentials belong
to the gateway behind the router, as do rate limiting and quotas. The one
exception is opt-in: in a hiveD stack the forwarding path can require a Run
token ([below](#run-tokens-on-the-forwarding-path)). See
[ADR-0020](./adr/0020-decision-api-authentication-seam.md) and
[ADR-0001](./adr/0001-decision-layer-not-gateway.md).

## Run tokens on the forwarding path

In a hiveD stack, routeD can require that every model call carries a Run
(ADR-0028). It is off by default: a standalone router needs none of this and
behaves as before.

Give the router the Keeper's public keys, either by URL or from a file:

| Flag | Environment | Meaning |
|------|-------------|---------|
| `--run-token-keys-url` | `ROUTED_RUN_TOKEN_KEYS_URL` | The Keeper's `https://<keeper>/.well-known/hived-keys.json` |
| `--ca-file` | `ROUTED_CA_FILE` | PEM bundle of the private CA that signs the Keeper's or the PDP's certificate (see below) |
| `--run-token-keys-file` | `ROUTED_RUN_TOKEN_KEYS_FILE` | One hex public key per line (hiveD's `HIVED_TRUSTED_KEYS_FILE` format), or a copy of `hived-keys.json`; re-read on the refresh interval, so a mounted `ConfigMap` rotates without a restart |
| `--run-token-hive` | `ROUTED_RUN_TOKEN_HIVE` | Accept tokens of this hive only (recommended) |
| `--run-token-keys-refresh-secs` | `ROUTED_RUN_TOKEN_KEYS_REFRESH_SECS` | Refresh interval, default 300; 0 disables it |
| `--upstream-authorization-file` | `ROUTED_UPSTREAM_AUTHORIZATION_FILE` | The key routeD sends the gateway as `Authorization: Bearer <key>` |

With the Helm chart, set them through `extraEnv` (and `extraVolumes` for a
key file). Either key source turns the check on, and the router refuses to
start if the keys cannot be read.

What changes:

- A request without a valid token gets `401` with the OpenAI error envelope.
  The token must be a Keeper-signed PASETO v4.public Run token with
  `iss: hived-keeper`, `use: run`, `aud: routed`, a valid `exp` and `nbf`
  (60 seconds of skew), and a key the router trusts. Refusals appear in
  `routed_requests_rejected_total{name="unauthenticated"}` and as one `warn`
  log line with the reason class, never the token.
- Each decision names the caller: `caller` in the decision JSON, the
  decision journal and the span (`routed.caller.hive`, `.colony`, `.run`,
  `.attempt`, `.agent`), and `hive`, `colony`, `run`, `attempt` on the
  `routed.decision` log line. These are not metric labels.
- The caller's `Authorization` header is not forwarded: it is routeD's
  credential. If the gateway needs a key, set `--upstream-authorization-file`.
- `/healthz`, `/readyz`, `/metrics`, `/v1/decide` and `/v1/feedback` are
  unchanged.
- Inline mode only. `--mode extproc` refuses to start with a key source set;
  authenticate at Envoy there.

Rotation: the Keeper publishes the old key until its tokens expire. A token
that names an unknown key makes the router fetch early (at most every 15
seconds), so a new key is picked up without waiting for the interval. A
failed refresh keeps the previous keys. There is no per-token revocation; to
cut access early, remove the signing key from the Keeper's key set.
Tokens are bearer secrets, so put TLS in front of the router for any hop that
leaves a host.

## A central PDP (OpenID AuthZEN)

Optional, off by default, and it needs the Run-token options above
(ADR-0030). When an organisation runs a policy decision point, routeD can ask
it which model tiers a Run, Colony or person may use. The PDP can only remove
tiers from what the RoutingPolicy already allows; it can never add one.

| Flag | Environment | Meaning |
|------|-------------|---------|
| `--pdp-url` | `ROUTED_PDP_URL` | Base URL; routeD calls `<url>/access/v1/evaluations`. Setting it turns the option on |
| `--pdp-timeout-ms` | `ROUTED_PDP_TIMEOUT_MS` | Longest wait, default 500 |
| `--pdp-cache-secs` | `ROUTED_PDP_CACHE_SECS` | How long an answer is reused, default 0 (off) |
| `--pdp-credential-file` | `ROUTED_PDP_CREDENTIAL_FILE` | Bearer credential routeD presents to the PDP |

For each forwarded request routeD sends one AuthZEN batch evaluation: the
subject is the verified Run (hive, Colony, Run, attempt, agent, and the person
in `onBehalfOf`), the action is `use`, and there is one `model_tier` resource
per tier the matched policy could pick. Prompt content and tokens are never
sent. A tier answered `false` is eliminated (`pdp.denied`); if nothing is left
the request gets the `403` policy-block envelope with the PDP's reason.

Failing closed: no answer within the timeout, an error, or a malformed answer
denies every tier, so a PDP outage stops model traffic. Size the timeout and
the cache for that. A cached answer is reused for the TTL, so a revocation
applies within that time. The decision, journal, span and
`routed.decision` log line record the result (`pdp`, `pdp_reason`). `/v1/decide`
and pass-through requests do not consult the PDP.

### A Keeper or PDP behind a private CA

By default the key-set client (`--run-token-keys-url`) and the PDP client
(`--pdp-url`) trust the public Mozilla roots built into the binary, and nothing
else: `SSL_CERT_FILE` and the system trust store are not read. When the Keeper
or the PDP has a certificate from a company CA or a service mesh, pass that CA
as a PEM bundle with `--ca-file` (`ROUTED_CA_FILE`, ADR-0031).

The bundle replaces the built-in roots for these two clients, it does not add
to them. That keeps a private CA from widening trust to the public web, and it
means both services must chain to a CA in the bundle: put every CA you need in
one file. Mount the file with the chart's `extraVolumeMounts`. It is read once
at startup; a missing file, a file without a certificate, or `--ca-file`
without `--run-token-keys-url` or `--pdp-url` stops the router from starting.
A server that does not chain to the bundle is unreachable, so the key set keeps
its last good keys and the PDP denies every tier (fail closed, as before). The
flag does not affect the snapshot client (`ROUTED_SNAPSHOT_TLS_DIR`), the
upstream gateway, remote classifiers or artifact downloads.

## SPIFFE workload identity

On platforms that run SPIRE or another SPIFFE implementation, routeD can
serve over mTLS with its X.509-SVID and authorize callers by SPIFFE ID
(ADR-0029). It is off by default: a router without these settings serves
plain HTTP exactly as before.

| Flag | Environment | Meaning |
|------|-------------|---------|
| `--spiffe-socket` | `ROUTED_SPIFFE_SOCKET` | Workload API socket, `unix:///run/spiffe/sockets/agent.sock` or a path |
| `--spiffe-trust-domain` | `ROUTED_SPIFFE_TRUST_DOMAIN` | The trust domain, for example `example.org` |
| `--spiffe-allowed-ids` | `ROUTED_SPIFFE_ALLOWED_IDS` | Comma separated exact SPIFFE IDs allowed to call, all in the trust domain, for example `spiffe://example.org/hived/acme/keeper` |
| `--spiffe-ready-timeout-secs` | `ROUTED_SPIFFE_READY_TIMEOUT_SECS` | How long startup waits for the first SVID (default 30) |

With the Helm chart, set them through `extraEnv`, mount the agent's socket
directory (the SPIFFE CSI driver, or a `hostPath`) with `extraVolumes` and
`extraVolumeMounts`, and set `probeScheme: HTTPS`, because the port then
speaks TLS. Register routeD with the agent as
`spiffe://<trust-domain>/routed/<instance>`.

What changes:

- The inline listener serves TLS with the X.509-SVID. A client certificate is
  optional at the handshake, but one that is presented must chain to the trust
  domain's bundle; expired and foreign certificates are refused.
- `/v1/decide` and `/v1/feedback` need an allowed identity: a client
  certificate, or a JWT-SVID with audience `routed` as `Authorization: Bearer`.
  The forwarded model API needs the client certificate. There `Authorization`
  is the gateway's (or a Run token's, see above), so the SVID identifies the
  hop and the Run token says for whom. A caller without an identity gets `401`,
  one that is not on the allowlist `403`. `/healthz`, `/readyz` and `/metrics`
  stay open.
- Each decision records `spiffeId` (JSON, journal, span
  `routed.caller.spiffe_id`, log field `spiffe_id`).
- The SVID, the bundle and the JWT keys rotate as the agent pushes them; no
  restart. If the agent goes away the router keeps the last good material and
  retries. An SVID that expires meanwhile is refused by every peer. At startup
  the router fails if no SVID arrives or the allowlist is empty.
- Inline mode only: `--mode extproc` refuses to start with SPIFFE set.

## Operational checklist

| Check | Why |
|-------|-----|
| The gateway is configured to fail closed | `failure_mode_allow: false` for ext_proc, and a hook that raises rather than falling through for decision-API integrations. Otherwise routeD being unreachable silently disables routing |
| The gateway honours the rewritten `model` | It is the enforcement point; a gateway that ignores the rewrite defeats routing entirely |
| A NetworkPolicy fences the operator's gRPC port, or mTLS is on | The snapshot stream is plain TCP by default |
| The feedback journal is rotated (`feedback.rotate.*`) and shipped | Without rotation it grows until the emptyDir evicts the pod |
| Snapshot hashes match across validate, status and live decisions | Confirms the reviewed configuration is the serving one |
| CRD write access is treated as production access | Anyone with it controls routing |
| With webhook `failurePolicy: Fail`: two or more operator replicas, `operator.podDisruptionBudget.enabled` and a spread across nodes | A single operator pod makes every drain a routing-configuration outage |

## Related reading

- [Threat model](./threat-model.md): trust boundaries, residual risks and
  tracked gaps.
- [Architecture](./architecture.md): component and distribution diagrams.
- [Gateway integrations](./integration/README.md): required gateway
  configuration per product.
- [Performance](./performance.md): latency budgets and how they are gated.

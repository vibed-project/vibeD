---
sidebar_position: 3
---

# App Lifecycle

vibeD owns one CRD, `vibedapps.vibed.dev` (`VibedApp`, short name `vapp`, API group `vibed.dev/v1alpha1`). It's the source of truth for a deployed app; the control plane reconciles it. Everything else reuses agent-sandbox's `Sandbox` / `SandboxTemplate` / `SandboxClaim` / `SandboxWarmPool`.

## The `VibedApp` resource

```yaml
apiVersion: vibed.dev/v1alpha1
kind: VibedApp
metadata:
  name: my-app
  namespace: vibed-apps
spec:
  owner: alice@example.com          # authenticated identity (email or OIDC subject)
  source:
    tarballRef: s3://.../my-app.tar.gz   # exactly one of tarballRef / gitRef
    # gitRef: https://github.com/acme/my-app@<commit>
  runtime:
    lane: general                   # fast | general (classifier-chosen)
    template: node-24               # classifier-chosen; override allowed
    entrypoint: ""                  # optional start-command override; else autodetected
    env: []                         # [{ name, value }] passed to the user process
  egress:
    allowedHosts:                   # per-app outbound allow-list (default-deny)
      - api.openai.com
      - "*.internal.example.com"
  resources:
    cpu: "500m"                     # default 500m
    memory: "256Mi"                 # default 256Mi
  ttl: "30m"                        # idle TTL before suspend (default 30m; auto-suspend planned)
  suspended: false                  # declarative suspend/resume toggle
status:
  phase: Ready
  url: https://6fcr8uffk2pd.example.com
  sandboxRef: static-h7kzp          # the bound agent-sandbox Sandbox
  podIP: 10.244.0.42                # bound pod IP (for probe/inject, not routing)
  routeTarget: vibed-app-6fcr8uffk2pd.vibed-apps.svc.cluster.local:8080
  lastDeployedAt: 2026-05-22T10:47:23Z
  snapshotRef: ""                   # S3 URL of latest Firecracker snapshot (planned)
  conditions: [...]                 # Ready, Available, SourceValid (metav1.Condition)
```

The app's public URL is derived from a stable 12-character label hashed from `namespace/name`, so the same app always gets the same subdomain.

## Spec fields

| Field | Type | Notes |
|---|---|---|
| `owner` | string | Authenticated user identity (email or OIDC subject). Used for AuthZ and per-user quota. Required. |
| `source.tarballRef` | string | S3 URL of the gzipped source tarball. |
| `source.gitRef` | string | Git URL + commit, used instead of a tarball. |
| `runtime.lane` | `fast` \| `general` | Runtime track. The classifier picks this; user override is rare. |
| `runtime.template` | string | Prebaked template (e.g. `node-24`, `python-313`, `static`). Empty falls back to the classifier default for the lane. `static-nginx` is a deprecated alias for `static`. |
| `runtime.entrypoint` | string | Overrides the autodetected start command in `vibed-agent`. |
| `runtime.env` | `[]{name,value}` | Environment variables exposed to the user process. |
| `egress.allowedHosts` | `[]string` | Destination hostnames the app may reach. A leading `*.` matches one or more leading labels (`*.example.com` matches `a.example.com`). Empty means the app can reach **no** external hosts. |
| `resources.cpu` | string | K8s quantity, passed through verbatim. Default `500m`. |
| `resources.memory` | string | K8s quantity, passed through verbatim. Default `256Mi`. |
| `ttl` | string | Idle TTL before suspend-to-snapshot, Go duration syntax (`30m`, `1h`). Default `30m`. |
| `suspended` | bool | Declarative suspend/resume toggle (see [Suspend & resume](#suspend--resume)). |

`source` must set **exactly one** of `tarballRef` or `gitRef`; the controller rejects a spec that sets both or neither and surfaces the reason on the `SourceValid` condition.

## Egress

The per-app egress policy is default-deny. Only the hosts in `spec.egress.allowedHosts`, plus vibeD's own system hosts (e.g. the source store), are reachable. Matching is on the CONNECT host / HTTP `Host` at the [egress authorizer](architecture.md) that fronts the per-connection Squid forward proxy. An empty list means the app has no external egress at all.

## Phases

```
Pending → Claiming → Starting → Ready ⇄ Suspended
                              ↘ Failed
```

`status.phase` is the coarse-grained lifecycle state (`+kubebuilder:validation:Enum=Pending;Claiming;Starting;Ready;Suspended;Failed`).

| Phase | Meaning |
|---|---|
| **Pending** | The CR exists; the controller hasn't started work. |
| **Claiming** | A `SandboxClaim` was created; waiting for agent-sandbox to bind an idle warm sandbox. |
| **Starting** | A sandbox is bound. The controller probes `vibed-agent` (`:9000`), then POSTs the source URL to inject + start the user process. An app that has served before (a redeploy, or a replaced sandbox) keeps its route in this phase, so it stays reachable. |
| **Ready** | The user process is listening: `vibed-agent` answers the inject only once the process accepts connections on its port (or after 30 seconds, if it never does). A per-app `Service` exists, `routeTarget` + `url` are set, and vibed-router has programmed the Caddy route. |
| **Suspended** | Compute released. The `SandboxClaim` is deleted, `podIP`/`routeTarget` are cleared, and the pod is returned to the warm pool. |
| **Failed** | Validation failed, or the app can't be claimed as specified. `conditions` carry the reason. Terminal until the spec changes (a redeploy), so on the way in the controller releases the app's compute like a suspend does: the `SandboxClaim` (or fast-lane worker) is deleted and `podIP`/`sandboxRef`/`routeTarget` are cleared, returning the pod to the warm pool. |

The `/v1` HTTP API returns the raw phase. The MCP tools, the `status` field of the dashboard's `artifact.status_changed` events, and the dashboard show a simpler status derived from it: `Pending`/`Claiming` → `pending`, `Starting` → `deploying`, `Ready` → `running` (or `unavailable`, see [Availability](#availability)), `Suspended` → `suspended`, `Failed` → `failed` (see [Status values](../mcp-tools/get-artifact-status.md#status-values)). A suspended app keeps its `url`, but nothing serves there until it is resumed.

## Status fields

| Field | Set when | Notes |
|---|---|---|
| `phase` | always | One of the phases above. |
| `url` | Ready | Public URL of the running app. Empty in Pending/Claiming/Starting. |
| `sandboxRef` | Claiming onward | Name of the bound agent-sandbox `Sandbox`. |
| `podIP` | bound onward | In-cluster IP of the bound Sandbox pod. Used to reach `vibed-agent` (`:9000`) and inject source. Cleared on Suspended. **Not** the routing target. |
| `routeTarget` | Ready | Stable upstream (`host:port`) vibed-router proxies to. See [Routing target](#routing-target). |
| `lastDeployedAt` | Ready | Timestamp of the last transition to Ready. |
| `snapshotRef` | on first suspend | S3 URL of the latest Firecracker snapshot; used to fast-path redeploys via snapshot-restore. Planned. |
| `conditions` | always | Standard `metav1.Condition` list, keyed by `type`. |

### Conditions

vibeD reports three condition types on `status.conditions`, using the standard `metav1.Condition` shape so consumers can match on `Type`/`Status`/`Reason`:

| Type | `True` means | Common reasons on `False` |
|---|---|---|
| **SourceValid** | `spec.source` resolves to exactly one of `tarballRef` / `gitRef`. | `SourceMissing`, `SourceAmbiguous` |
| **Ready** | The app is deployed: its source is injected and its process came up. | `Claiming`, `Starting`, `TemplateValidationPending`, `TemplateInvalid`, `TemplateMissing`, `ClaimFailed`, `AgentUnreachable`, `InjectFailed`, `ServiceFailed`, `RouterFailed`, `Suspended` |
| **Available** | The app is serving right now. Only present while the phase is `Ready` and the app's runtime can report health. | `LoaderUnreachable`, `WorkerNotLoaded`, `ProcessExited`, `ProcessFailed`, `NotListening`, `NoProcess`, `AgentUnreachable`, `HealthCheckFailed`, or a runtime backend's own reason |

### Availability

`Ready` says the app was deployed successfully. An app can stop serving after that, for example because its runtime went down. The controller therefore keeps checking `Ready` apps and records the result in the `Available` condition.

While an app is not available:

- its phase stays `Ready` and its route stays in place, so it serves again as soon as the cause is gone;
- the MCP tools, the dashboard and the `artifact.status_changed` event show the status `unavailable` with the cause;
- the HTTP API returns `"available": false`, with the cause in `reason` and `message`.

The controller only reports the state; it doesn't restart anything. What to do depends on the cause:

- **The runtime is down** (for example `LoaderUnreachable` or `AgentUnreachable`): wait. Redeploying doesn't help, because the cause is the platform, not the app's code.
- **The app's process exited or failed** (`ProcessExited`, `ProcessFailed`): deploy the app again, which starts the process anew. Check the app's logs for why it stopped.

| Runtime | Checked |
|---|---|
| workerd fast lane | Yes: whether the loader answers and has the app's worker. |
| [Runtime backend](../extending/runtime-backends.md) plugins | If the backend implements `RuntimeBackendHealthReporter`. |
| Sandboxes on the built-in `agent-sandbox` backend (Node, Python, Go, static, ...) | Off by default; turn on with `controller.appHealth.builtin`. Then: whether the app's process runs and accepts connections on its port, from the sandbox's vibed-agent. While off, these apps have no `Available` condition and show `running` while `Ready`. |

An available app is checked every 30 seconds, and every 5 seconds after a failed check. Three failures in a row make it unavailable, two successes in a row make it available again, so a single lost check changes nothing. With the defaults, an outage shows after about 10 to 45 seconds. Change the timing or turn the checks off with the Helm values under [`controller.appHealth`](../configuration/config-reference.md#helm-values-topology).

The controller exports `vibed_app_health_checks_total{backend,result}` and `vibed_apps_unavailable{backend,reason}`.

## Suspend & resume

`spec.suspended` is the declarative toggle the controller reconciles. Suspend is **release & re-materialize**: setting `spec.suspended=true` (or `POST /v1/apps/{app_id}/suspend`) deletes the `SandboxClaim` (returning the pod to the warm pool), parks the app in `Suspended`, and clears `podIP`/`routeTarget`. Clearing it (`POST /v1/apps/{app_id}/resume`) re-enters the normal `Claiming → Starting → Ready` machine, re-claiming a pod and re-injecting from the stored source.

In-memory and on-disk state is **not** preserved, which is appropriate for stateless web apps. Real Firecracker memory snapshots via `status.snapshotRef`, and automatic idle-TTL suspend driven by `spec.ttl`, remain future work.

## Routing target

`status.podIP` is the bound pod's IP; the controller uses it to probe and inject, but it is **not** the routing target because pod IPs change on restart. vibed-router proxies to `status.routeTarget` instead:

- **general lane**: the cluster-DNS name of a per-app `Service` that re-selects the bound pod across restarts, so it survives pod-IP churn.
- **fast lane (workerd)**: the worker's `host:port`.

When a sandbox pod is recreated, the `Service` follows it and the controller re-injects source, so the app self-heals without a route change. The router falls back to `podIP` when `routeTarget` is unset.

## HTTP endpoints

The `/v1` API drives the lifecycle above:

| Method | Path | Effect |
|---|---|---|
| `POST` | `/v1/deploy` | Classify source, create the `VibedApp`, drive it to Ready. |
| `GET` | `/v1/apps` | List the caller's apps. |
| `GET` | `/v1/apps/{app_id}` | Fetch one app (spec + status). |
| `DELETE` | `/v1/apps/{app_id}` | Delete the app and its sandbox. |
| `GET` | `/v1/apps/{app_id}/logs` | SSE live log stream. |
| `POST` | `/v1/apps/{app_id}/redeploy` | Re-inject the latest source into a fresh sandbox. |
| `POST` | `/v1/apps/{app_id}/suspend` | Set `spec.suspended=true`. |
| `POST` | `/v1/apps/{app_id}/resume` | Set `spec.suspended=false`. |

## Implemented vs. planned

Implemented: the deploy → `Ready` path, `GET`/`DELETE` of apps, `POST /v1/apps/{app_id}/redeploy`, `GET /v1/apps/{app_id}/logs` (SSE live log streaming), and `POST /v1/apps/{app_id}/suspend` + `.../resume`. Still design targets: real snapshot-restore (`status.snapshotRef`) and automatic idle-TTL suspend driven by `spec.ttl`.

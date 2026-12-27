---
sidebar_position: 4
---

# Control Plane

vibeD's control plane is a set of small, stateless Go binaries that turn a `VibedApp` CR into a running, routable app. It owns exactly one CRD, [`VibedApp`](app-lifecycle.md), and reuses [agent-sandbox](https://github.com/kubernetes-sigs/agent-sandbox)'s `Sandbox`, `SandboxTemplate`, `SandboxClaim`, and `SandboxWarmPool` for the data plane.

Durable state lives in the Kubernetes API (the `VibedApp` CRs are the source of truth) plus the source-blob store; the binaries below hold no state of their own and are safe to restart or scale.

## The six binaries

| Binary | Package | Responsibility |
|---|---|---|
| **vibed** | `cmd/vibed` | Control plane. Stateless HTTP server: authN/Z, multipart source upload, the classifier, `VibedApp` CR creation, plus the React dashboard and the MCP server. |
| **vibed-controller** | `cmd/vibed-controller` | The `VibedApp` reconciler / state machine. Claims a warm sandbox, probes the agent, injects source, creates the per-app Service, publishes the URL. |
| **vibed-router** | `cmd/vibed-router` | Watches `VibedApp` status and programs **Caddy** routes via its admin API, and re-asserts the whole route table on a timer (see [Self-healing](#self-healing)). Read-only on the K8s side; idempotent and safe to run N replicas. |
| **vibed-agent** | `cmd/vibed-agent` | In-sandbox PID-1 agent baked into every template image. Exposes vibeD's control API; pulls the source tarball into `/workspace`, starts and supervises the user process. |
| **vibed-egress-authz** | `cmd/vibed-egress-authz` | Per-connection egress authorizer for the Squid forward proxy. Maps a source pod IP to the owning `VibedApp`'s allow-list and returns allow/deny. Default-deny. |
| **vibed-workerd-loader** | `cmd/vibed-workerd-loader` | Fast-lane workerd sidecar. Receives a deploy from the controller, fetches the tarball, writes the worker module, re-renders `config.capnp`, and reloads workerd. Restores its workers from the shared volume when it restarts. |

### Metrics & health ports

Ports are the built-in defaults; each flag/env var below overrides it.

| Binary | Metrics | Health / readiness | Service API |
|---|---|---|---|
| **vibed** | `/metrics` on the HTTP server (`:8080`, `server.httpAddr`) | `/healthz`, `/readyz` on the same address | HTTP `/v1` + MCP + dashboard on `:8080` |
| **vibed-controller** | `:8081` (`--metrics-bind-address`) | `:8082` (`--health-probe-bind-address`); `healthz`, `readyz` | none (watches the API server) |
| **vibed-router** | `:8083` (`--metrics-bind-address`) | `:8084` (`--health-probe-bind-address`); `healthz`, `readyz` | Caddy admin at `--caddy-admin` (default `http://localhost:2019`) |
| **vibed-agent** | none | `GET /healthz` on the control API | Control API on `:9000` (`VIBED_AGENT_CONTROL_ADDR`); user app on `:8080` (`VIBED_AGENT_APP_PORT`) |
| **vibed-egress-authz** | `--metrics-bind-address` (default `0` = disabled) | none | `GET /authz` on `:8090` (`--addr`) |
| **vibed-workerd-loader** | none | none | Control API on `:9200` (`--listen`) |

:::note
`vibed` serves `/healthz`, `/readyz`, and `/metrics` on its main HTTP listener rather than a separate port; the auth middleware skips these paths. The controller and router use controller-runtime's split metrics/probe servers, so they get dedicated ports. The agent, egress authorizer, and workerd loader are single-purpose HTTP services with no separate metrics server by default.
:::

## The reconcile loop

`vibed-controller` is a controller-runtime reconciler. It watches `VibedApp` and, via a cross-resource watch, `SandboxClaim`, so a status change on the claim (agent-sandbox binding a pod, the pod becoming ready) wakes the owning `VibedApp` immediately instead of relying on polling. The `SandboxClaim` and its `VibedApp` share namespace/name by convention, which is how the watch maps one to the other.

Each `Reconcile` performs a **single hop** of the state machine and then either requeues (for transitional phases) or returns and waits for the next event. This keeps every step observable in `status` before the next one runs. Run the controller as a Deployment with `--leader-elect` for HA; replicas stand by without competing reconciles.

Two side branches run before the main phase switch:

- **Spec validation**: `spec.source` must set exactly one of `tarballRef` or `gitRef`, and `spec.runtime.lane` is required. A validation failure sets `SourceValid=False` and moves the app to `Failed` until the user fixes the spec.
- **Suspend/restore**: `spec.suspended` is the declarative toggle. Setting it releases the backing compute (the `SandboxClaim`, or the workerd worker) and parks the app in `Suspended`; clearing it re-enters the claim machine.

The **workerd fast lane** collapses the whole lifecycle into one step: there is no warm-pool claim or agent, so the loader deploys the script directly and a successful deploy is immediately `Ready`. While `Ready`, the controller checks the worker is still loaded every `--workerd-resync-interval` and redeploys it if not (see [Self-healing](#self-healing)). The state machine below describes the **general lane** (and the static fast lane, which still runs on a sandbox pod).

## Self-healing

Caddy's routes and the workerd workers live outside Kubernetes, so a restart of either loses state that no `VibedApp` change would ever restore. Both are re-asserted from the `VibedApp`s:

- **Caddy routes.** Caddy boots from a config with an empty route list. `vibed-router` runs a resync pass at startup and then every `--resync-interval` (Helm `router.resyncInterval`, default `30s`). Each pass reads Caddy's route table once and compares it with what the `VibedApp`s call for: missing or changed routes are written, routes of apps that shouldn't be served are dropped, and routes whose `VibedApp` no longer exists are pruned. Pruning only touches routes whose `@id` has vibeD's exact shape (`vibed-app-` plus the 12-character app label), so routes added to Caddy by other means are left alone, and it re-checks the app list against the API server first so a replica with a lagging cache can't remove a fresh route. A pass with nothing to fix makes no writes to Caddy. After a Caddy restart, apps return within one interval.
- **workerd loader restart.** The loader records each app's port next to its script on the volume it shares with workerd. When only the loader container restarts, it rebuilds its app set from that volume and renders the same config, so workerd keeps serving and every app keeps its port. Leftovers it can't restore (a deploy that crashed half-way, or two apps recording the same port) are deleted at startup so they don't fill the volume; scripts of loaded apps are never removed.
- **workerd pod replaced.** A new pod (eviction, node drain, chart upgrade) starts with an empty volume. The controller asks the app's loader replica whether a `Ready` fast-lane app's worker is still loaded every `--workerd-resync-interval` (Helm `workerd.resyncInterval`, default `60s`) and redeploys it from its source if it's missing or on a different port. A failed check (loader unreachable) leaves the app `Ready` and is retried at the next interval; if the loader stays unreachable, the app is reported as [unavailable](app-lifecycle.md#availability); if the redeploy itself fails the app leaves `Ready` as for any failed deploy.
- **workerd replica count changed.** Apps are sharded across loader replicas by `hash(app name) % replicas`, so changing `workerd.replicas` (the controller's `--workerd-replicas`) moves some apps to another replica. The resync check finds such an app missing on its new replica and redeploys it there, which updates `status.routeTarget`; the old replica keeps its copy for now, so traffic the router still sends there is served. On a later resync pass (at least one `--workerd-resync-interval` later), once the worker is confirmed loaded on the new replica, the controller removes the copy from the old one, which also removes its script so a loader restart can't bring it back. Deleting the app in the meantime removes both copies. The controller tracks these leftovers in memory: if it restarts inside that window, the old copy stays until that loader's pod is replaced. A replica removed by scaling down takes its copies with it.

## State machine

```text
Pending ──▶ Claiming ──▶ Starting ──▶ Ready
              │             │           │
              ▼             ▼           │ (sandbox pod replaced)
            Failed        Failed        └──▶ Starting
              ▲             ▲
              └─────────────┴──── (any) ──▶ Failed

Ready/Claiming/Starting ──(spec.suspended)──▶ Suspended ──(clear)──▶ Claiming
```

| Phase | Meaning |
|---|---|
| `Pending` | Freshly created (or unknown phase). The reconciler immediately advances it to `Claiming`. |
| `Claiming` | Waiting on a warm sandbox. A `SandboxClaim` exists; agent-sandbox has not yet bound a pod. |
| `Starting` | A pod is bound. The controller probes the agent, injects source, creates the per-app Service, and publishes the route. |
| `Ready` | The user process is listening and the route is live. `status.url` is set. |
| `Suspended` | Backing compute released via `spec.suspended`. `podIP`, `sandboxRef`, and `routeTarget` are cleared. |
| `Failed` | Terminal for this spec generation: invalid spec, no warm pool for the template, or a template image that failed validation. |

### Key transitions

1. **`Pending` → `Claiming`.** Set `Ready=False` with reason `Claiming` and requeue.

2. **`Claiming` → `Starting`.** The controller checks base-image validation (`Gate.Check`): a recorded failure fails the app with `TemplateInvalid`, and a slot whose validity is not known yet either proceeds (default) or, in strict mode, keeps the app in `Claiming` with `TemplateValidationPending` until the slot is validated. It then calls `Claimer.EnsureClaim`, which creates or reads the app's `SandboxClaim` against the warm pool. `EnsureClaim` is idempotent and returns `bound`:
   - `bound == false` is a normal outcome: the claim exists but no pod is bound yet. Stay in `Claiming`; the `SandboxClaim` watch wakes the loop when a pod binds, with a periodic requeue as a backstop.
   - `bound == true` records `status.sandboxRef` and `status.podIP` and advances to `Starting`.

3. **`Starting` → `Ready`.** Reached the bound pod's IP:
   - **Probe the agent** at `podIP:9000` via `AgentProbe.IsReady`. Unreachable → `AgentUnreachable`; reachable-but-not-listening → requeue.
   - **Inject source** via `Injector.Inject`: the controller POSTs the source URL to `vibed-agent`, which pulls the tarball into `/workspace` and starts the user process. The agent answers only once the process accepts connections on its port (it waits up to 30 seconds, and stops waiting early if the process exits), so `Ready` means the app is listening. Idempotent: re-injecting on a requeue replaces the running process.
   - **Create the per-app Service** via `Services.EnsureService`, which returns a stable upstream (`RouteTarget`). The Service re-selects the bound pod across restarts, so the route survives pod-IP churn.
   - **Publish the route** via `Router.Publish`, which computes the app's URL from a stable hash of `namespace/name` (no side effects). Set `status.url`, `status.lastDeployedAt`, `Ready=True` (`Running`), and move to `Ready`. `vibed-router` observes the `Ready` status out-of-band and programs the actual Caddy route. An app that has served before (`status.lastDeployedAt` is set) keeps its route while it is back in `Starting` for a redeploy or a replaced sandbox, so it stays reachable; only a first deploy or a suspend has no route.

4. **`Ready` → `Starting` (self-heal).** On every `Ready` reconcile the controller re-checks the claim. If agent-sandbox rebound a **replacement pod** (new `podIP`), the fresh workspace lost the injected source, so the app drops back to `Starting` to re-probe and re-inject. The per-app Service already follows the new pod, so the route stays valid and the app self-heals.

5. **Suspend / restore.** `spec.suspended=true` releases compute (`ReleaseClaim`, or `FastLane.Remove` for workerd), clears the pod/route status, and parks in `Suspended`. Clearing it flips back to `Claiming` to re-claim and re-inject; in-memory state is not preserved.

## Conditions

The reconciler writes two condition types into `status.conditions`:

- **`Ready`**: the headline condition. `True` once the app serves traffic, `False` otherwise, with a reason describing where in the machine it is.
- **`SourceValid`**: `True` when `spec.source` resolves to exactly one of `tarballRef` / `gitRef`; the user-visible reason when spec validation fails.

Main condition reasons:

| Reason | Condition | When |
|---|---|---|
| `Claiming` | `Ready=False` | Waiting on the warm pool to bind a pod. |
| `Starting` | `Ready=False` | Agent up; injecting source / user process starting. |
| `Running` | `Ready=True` | User process listening; route published. |
| `SourceMissing` | `SourceValid=False` | Neither `tarballRef` nor `gitRef` set. |
| `SourceAmbiguous` | `SourceValid=False` | Both `tarballRef` and `gitRef` set. |
| `TemplateValidationPending` | `Ready=False` | Strict mode only: the template's image is not validated yet (or changed since); the app waits in `Claiming` and is never failed for it. |
| `ClaimFailed` | `Ready=False` | Transient error creating/reading the `SandboxClaim` (retried). |
| `TemplateMissing` | `Ready=False` (→ `Failed`) | No warm pool backs the template; terminal. |
| `TemplateInvalid` | `Ready=False` (→ `Failed`) | The template's base image failed validation; terminal. |
| `ClaimRejected` | `Ready=False` (→ `Failed`) | The runtime backend can't run this spec, or the API server refused the `SandboxClaim` as invalid; terminal until the spec changes. |
| `AgentUnreachable` | `Ready=False` | The agent control API at `podIP:9000` could not be reached. |
| `InjectFailed` | `Ready=False` | The agent rejected or failed the source injection. |
| `ServiceFailed` | `Ready=False` | Creating the per-app Service failed. |
| `RouterFailed` | `Ready=False` | Publishing the route (URL) failed. |
| `Suspended` | `Ready=False` | App suspended; compute released. |
| `Healthy` | `Available=True` | Health checks of the `Ready` app pass (see [Availability](app-lifecycle.md#availability)). |
| `LoaderUnreachable` | `Available=False` | Fast lane: the app's workerd loader does not answer. |
| `WorkerNotLoaded` | `Available=False` | Fast lane: the loader lost the worker; it is redeployed at the next resync. |
| `ProcessExited` | `Available=False` | Sandbox: the app's process exited with code 0. A redeploy starts it again. |
| `ProcessFailed` | `Available=False` | Sandbox: the app's process exited with an error or was killed. A redeploy starts it again. |
| `NotListening` | `Available=False` | Sandbox: the process runs but doesn't accept connections on the app port. |
| `NoProcess` | `Available=False` | Sandbox: no app process runs in the pod. |
| `AgentUnreachable` | `Available=False` | Sandbox: the pod's vibed-agent doesn't answer. |
| `HealthCheckFailed` | `Available=False` | A runtime backend's health check failed without a reason of its own. |

## See also

- [Architecture](architecture.md): control plane vs. data plane and the deploy flow.
- [App Lifecycle](app-lifecycle.md): the `VibedApp` resource and its `spec`/`status` fields.
- [Lanes & Templates](lanes-and-templates.md): how the classifier picks a lane and template.
- [Configuration Reference](../configuration/config-reference.md): the controller and router flags wired from Helm values.

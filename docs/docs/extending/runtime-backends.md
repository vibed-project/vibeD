---
sidebar_position: 4
---

# Runtime backends

A **lane** is what users and agents get: `fast` (static sites, workers) or `general` (arbitrary code in a microVM). The classifier picks the lane from the uploaded source, and the API only ever talks about lanes.

A **runtime backend** is how the controller delivers a lane. The built-in backend, `agent-sandbox`, claims a pod from a [kubernetes-sigs/agent-sandbox](https://github.com/kubernetes-sigs/agent-sandbox) warm pool, injects the source through `vibed-agent`, and puts a per-app Service in front of it. A runtime backend plugin replaces that for one or both lanes. Users don't notice: same API, same MCP tools, same URLs.

The workerd fast lane (`worker.js` apps) is not a backend and can't be replaced; it records `workerd` in `status.backend` for visibility.

## The interface

A backend implements four methods, the same narrow interfaces the controller has always used:

```go
type RuntimeBackend interface {
    // Claim compute for app. bound=false means "not yet", not an error: the
    // controller requeues. podIP is where vibed-agent is reachable (see
    // AgentTargeter below to override).
    EnsureClaim(ctx context.Context, app *vibedv1.VibedApp) (bound bool, sandboxRef, podIP string, err error)
    // Release the app's compute (suspend). Idempotent.
    ReleaseClaim(ctx context.Context, app *vibedv1.VibedApp) error

    // Is vibed-agent at target ready?
    IsReady(ctx context.Context, target string) (bool, error)
    // Push the app's source into vibed-agent at target and start it.
    Inject(ctx context.Context, target string, app *vibedv1.VibedApp) (running bool, err error)

    // Return the stable "host:port" vibed-router should proxy to.
    EnsureService(ctx context.Context, app *vibedv1.VibedApp) (target string, err error)
}
```

Three optional capabilities are detected by type assertion:

| Interface | Method | When to implement |
|---|---|---|
| `plugin.RuntimeBackendAgentTargeter` | `AgentTarget(app) string` | vibed-agent is not reachable at `status.podIP:9000` (for example behind a tunnel). |
| `plugin.RuntimeBackendFinalizer` | `Finalize(ctx, app) error` | Your backend creates resources that Kubernetes owner references don't clean up. The controller adds the `vibed.dev/runtime-backend` finalizer and calls `Finalize` on deletion until it returns `nil`. |
| `plugin.RuntimeBackendHealthReporter` | `Health(ctx, app) (RuntimeBackendAppHealth, error)` | You can tell whether a `Ready` app is serving. See [Reporting health](#reporting-health). |

The factory receives `plugin.RuntimeBackendDeps`: the controller manager's `Client`, the `PoolNamespace`, and `AgentAuth` (below). Anything else (your own API clients, credentials, config) the backend builds itself.

## Reporting health

Without `RuntimeBackendHealthReporter`, an app on your backend reads `running` for as long as it is `Ready`, even if your platform is down. With it, the controller calls `Health` regularly for every `Ready` app and shows the app as [unavailable](../concepts/app-lifecycle.md#availability) when it keeps failing:

```go
func (b *Backend) Health(ctx context.Context, app *vibedv1.VibedApp) (plugin.RuntimeBackendAppHealth, error) {
    if err := b.controlPlaneErr(); err != nil { // cached, shared by all apps
        return plugin.RuntimeBackendAppHealth{Reason: "ControlPlaneDown", Message: err.Error()}, nil
    }
    return plugin.RuntimeBackendAppHealth{OK: true}, nil
}
```

- **The controller does the damping.** Report what you see now: an app only flips after three failures in a row and recovers after two successes. A returned error counts as a failure with the reason `HealthCheckFailed`.
- **`Reason`** is a short CamelCase word that clients can match on. **`Message`** is shown to the app's owner, so don't put credentials in it.
- **Answer quickly.** Use local state or one bounded call, and honour `ctx`: each check has 2 seconds by default, and all backends share 16 concurrent checks. If your apps depend on one control plane, detect its outage once and answer every app from that.
- **Don't wake idle apps.** An app your backend has put to sleep and can start on demand is healthy.
- `Health` is called concurrently, and only on the controller replica that is the leader.

## Talking to vibed-agent

Run `vibed-agent` in your sandboxes (the vibeD runner images include it) and reach it with `pkg/agentclient`:

```go
c := agentclient.New(func(ctx context.Context) (net.Conn, error) {
    return myTunnel.Dial(ctx, sandbox, agentclient.AgentPort)
}, token)
req := agentclient.ForApp(app)   // the command and env the built-in backend uses
req.SourceURL = app.Spec.Source.TarballRef // or req.Files / req.BinaryFiles inline
status, err := c.Inject(ctx, req) // answers once the app listens (or after 30 s)
```

In the `app` your backend's `Inject` receives, `spec.source.tarballRef` is already a fetch URL. With the `s3` source backend the controller pre-signs it just before each call, and the stored object keeps the durable `s3://` reference. Send that URL right away and don't cache it, because it expires after `presignTTL`.

`agentclient.NewHTTP(url, token)` is the same for an agent at a plain address. Inline `Files` (text) and `BinaryFiles` (any bytes, base64 in JSON) suit sandboxes that can't reach the source store; keep them to a few MB.

### Per-sandbox agent tokens

`vibed-agent` only accepts tokens minted for its own sandbox and for the one action being called. `RuntimeBackendDeps.AgentAuth` is your backend's handle on that. It's nil when the controller has no agent signing key, and in that case don't start sandboxes with an open control API.

1. Pick a stable, unique `id` per sandbox (including the app UID, so a re-created app is a new sandbox).
2. Start the agent with `VIBED_AGENT_AUTH=jwt`, `VIBED_POD_UID=<AgentAuth.Audience(id)>` and `VIBED_AGENT_PUBKEYS=<AgentAuth.PublicKeysPEM>` (public keys only; the agent refuses private keys).
3. Call the agent with `AgentAuth.Mint(id, plugin.AgentActInject)` (or `AgentActStatus`, `AgentActLogs`, `AgentActStop`).

The handle only mints for audiences under `backend/<your backend name>/`. It can't produce a token for an agent-sandbox pod, a workerd app, or another backend's sandboxes.

## Refusing an app

If your backend can never run an app as specified (an unsupported feature, a template it has no image for), wrap `plugin.ErrRuntimeBackendRejected` into the `EnsureClaim` error:

```go
return false, "", "", fmt.Errorf("per-app egress isn't supported on this lane: %w", plugin.ErrRuntimeBackendRejected)
```

The app goes to `Failed` with reason `ClaimRejected` and your message, instead of being retried forever. It's tried again once its spec changes. Any other error is retried with backoff.

## Moving an app to a new sandbox

The controller re-injects a `Ready` app when its sandbox changes. For a backend that reports a `podIP`, a new IP signals that. A backend without pod IPs returns a new `sandboxRef` from `EnsureClaim` instead, for example a fresh sandbox for a new runner image. vibed-router keeps the app's route while it's re-injected, so traffic can stay on the old sandbox until the new one is ready.

## Register it

```go
package mybackend

import "github.com/vibed-project/vibeD/pkg/plugin"

func init() {
    plugin.RegisterRuntimeBackend("mybackend", func(d plugin.RuntimeBackendDeps) (plugin.RuntimeBackend, error) {
        return newBackend(d.Client)
    })
}
```

`agent-sandbox` and `workerd` are reserved names. A duplicate or reserved name panics at startup, since it is a build mistake.

## Build a controller with it

Runtime backends live in the **controller**, not the API server. `pkg/controllerapp.Main` is the same bootstrap `cmd/vibed-controller` uses:

```go
package main

import (
    _ "example.org/vibed-mybackend" // registers "mybackend"
    "github.com/vibed-project/vibeD/pkg/controllerapp"
)

func main() { controllerapp.Main() }
```

Build it into an image and point the chart at it:

```yaml
controller:
  image:
    repository: registry.example.org/vibed-controller-mybackend
    tag: v0.8.0
  laneBackends:
    general: mybackend
```

`laneBackends` becomes `--lane-backend=general=mybackend`. The controller refuses to start if a lane is unknown or the backend isn't compiled in.

## Which backend serves an app

The controller decides once per app and records the answer in `status.backend`:

1. `status.backend`, if already set. It never changes for the life of the app.
2. The `vibed.dev/runtime-backend` annotation on the VibedApp, for canarying one app. The deploy API never copies annotations from user input, so only someone with write access to VibedApp objects can set it.
3. `--lane-backend` for the app's lane.
4. `agent-sandbox`.

So changing `laneBackends` only affects **new** apps. Existing apps stay where they are until they are deleted and redeployed.

If an app's backend isn't registered on the running controller (for example after rolling back to an image without the plugin), the app is **not** failed. Its Ready condition shows reason `BackendUnavailable` and the controller retries with backoff until the backend is back.

```bash
kubectl get vibedapps -A -o custom-columns=NAME:.metadata.name,BACKEND:.status.backend,PHASE:.status.phase
```

## Limits

- Plugin backends don't get event-driven wakeups yet. The built-in backend watches SandboxClaims, while plugin backends rely on the controller's requeue backoff (2 s, doubling up to 60 s) while an app is claiming or starting.
- Base-image validation (`templateValidation`) checks agent-sandbox warm-pool slots. With `templateValidation.strict: true`, a plugin backend's templates need a valid recorded result too; until they have one, its apps wait in `Claiming` with `TemplateValidationPending`.

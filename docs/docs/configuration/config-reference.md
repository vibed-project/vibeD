---
sidebar_position: 1
---

# Configuration Reference

There are two layers of configuration:

1. **Application config** (`vibed.yaml`): runtime settings for the `vibed` server. In Kubernetes this is rendered into a ConfigMap by the Helm chart and mounted at `/etc/vibed/vibed.yaml`.
2. **Helm values**: cluster topology: namespaces, RuntimeClass, NetworkPolicy, the controller/router/caddy components, and the warm pools.

You normally set everything through Helm values; the chart renders the app config for you.

Config is loaded from a file, then **`VIBED_`-prefixed environment variables override individual keys**, then the result is validated. A missing config file is not an error; the server starts on defaults. Every field maps to a key defined in `internal/config/config.go`; the tables below are grouped by top-level section in that struct.

## Application config (`vibed.yaml`)

```yaml
organization:
  name: ""                     # display name, e.g. "Acme Corp"

server:
  transport: "stdio"           # stdio | http | both
  httpAddr: ":8080"
  baseURL: ""                  # public URL for share-link generation
  logFormat: "text"            # text | json
  logLevel: "info"             # debug | info | warn | error
  rateLimit:                   # covers /api, /mcp, and /v1 (incl. the deploy path)
    enabled: false
    requestsPerSecond: 10      # steady-state per client (reads)
    burst: 20
    writeRequestsPerSecond: 1  # stricter budget for deploy/create/update/delete
    writeBurst: 5

auth:
  enabled: false               # enable before exposing the API
  devInsecure: false           # required to run auth-disabled on a non-loopback bind
  mode: "apikey"               # apikey | oauth | oidc | hived
  identityCacheTTL: "30s"      # cap on how long a resolved identity is cached (0 disables)
  apiKeys: []                  # see auth section below
  # oidc: { issuer, audience, usernameClaim, roleClaim, adminRole, ... }
  # tls:  { enabled, certFile, keyFile, autoTLS }
  # options: {}                # extra keys read by out-of-tree auth providers
  # hived:                     # hiveD Keeper tokens, next to mode (see authentication)
  #   audience: "vibed"
  #   hives: [{ name, keys: [hex], keysURL, keysRefresh: 5m }]
  # spiffe:                    # SPIFFE workload identity (see authentication)
  #   trustDomain: ""          # empty: off
  #   workloadAPIAddr: ""      # default $SPIFFE_ENDPOINT_SOCKET
  #   mtls: { addr: ":8443", allowedIDs: [] }
  #   jwt:  { audience: "", allowed: [{ id, role }] }

authz:
  pdp:                         # central PDP over AuthZEN; narrows, fails closed
    url: ""                    # empty: off
    timeout: "1s"
    cacheTTL: "0s"
    cacheSize: 10000
    token: ""                  # value, env:NAME or file:/path

deployment:
  preferredTarget: "auto"      # auto | kubernetes
  namespace: "default"
  appsNamespace: "vibed-apps"  # where /v1 creates VibedApps + warm pools live
  readyTimeout: "10m"          # how long a deploy waits for Ready before failing

storage:
  backend: "local"             # local | github | gitlab
  local:  { basePath: "/data/vibed/artifacts" }
  tarball:                     # source-blob store for /v1/deploy
    backend: "served"          # served (DEV only) | s3 (PRODUCTION)
    served:
      basePath: "/data/vibed/sources"
      publicBaseURL: ""        # empty -> in-cluster Service DNS
    s3:
      endpoint: ""             # empty for AWS; set for an S3-compatible store
      bucket: ""
      region: ""
      presignTTL: "15m"

registry:
  enabled: false
  url: ""
  insecure: false

store:
  backend: "sqlite"            # sqlite | memory | configmap
  sqlite:    { path: "/data/vibed.db" }
  configmap: { name: "vibed-artifacts", namespace: "vibed-system" }
  # options: {}                # settings for out-of-tree store backends

kubernetes:
  kubeconfig: ""               # empty -> in-cluster / KUBECONFIG env
  context: ""

limits:
  maxTotalFileSize: 52428800   # 50 MiB
  maxFileCount: 500
  maxLogLines: 10000
  maxConcurrentLogStreamsPerUser: 10   # <=0 -> safe default (not unlimited)
  maxConcurrentLogStreamsGlobal: 100   # cap across all users; <=0 -> safe default

quotas:
  enabled: false
  maxAppsPerOwner: 0           # 0 = unlimited
  maxAppsPerDepartment: 0      # 0 = unlimited
  perDepartment: {}            # override the department ceiling by name

audit:
  failClosed: false            # reject a mutating action if its audit write fails

gc:
  enabled: true
  interval: "1h"
  maxAge: "24h"
  dryRun: false

tracing:
  enabled: false
  endpoint: ""                 # OTLP gRPC endpoint; empty -> stdout
  sampleRate: 1.0
```

:::info `served` vs `s3`
`served` keeps the source tarball on vibeD's PVC and serves it over the in-cluster Service URL (**dev only**). Once a restrictive sandbox NetworkPolicy is in place (production), sandboxes have no cluster DNS or cluster-internal egress, so the agent can only pull from a **pre-signed `s3` URL**. Use `s3` (AWS S3 or any S3-compatible service) in production.
:::

## `organization`

| Key    | Type   | Default | Description                                        |
| ------ | ------ | ------- | -------------------------------------------------- |
| `name` | string | `""`    | Organization display name, surfaced in the dashboard. |

## `server`

| Key                            | Type    | Default   | Description                                                                      |
| ------------------------------ | ------- | --------- | -------------------------------------------------------------------------------- |
| `transport`                    | string  | `stdio`   | `stdio`, `http`, or `both`. Validated; any other value fails startup.           |
| `httpAddr`                     | string  | `:8080`   | Listen address for the HTTP transport (`/v1` API, dashboard, streamable MCP).    |
| `baseURL`                      | string  | `""`      | Public-facing base URL used to generate share links, e.g. `http://localhost:8080`. |
| `logFormat`                    | string  | `text`    | `text` or `json`.                                                                |
| `logLevel`                     | string  | `info`    | `debug`, `info`, `warn`, or `error`.                                             |
| `rateLimit.enabled`            | bool    | `false`   | Enable per-client HTTP rate limiting. Covers `/api`, `/mcp`, and `/v1` (including the deploy path). Off on a network transport logs a startup warning. |
| `rateLimit.requestsPerSecond`  | float   | `10`      | Steady-state rate per client for reads.                                          |
| `rateLimit.burst`              | int     | `20`      | Max burst size per client for reads.                                             |
| `rateLimit.writeRequestsPerSecond` | float | `1`     | Stricter steady-state rate for mutating verbs (deploy/create/update/delete), so one user can't flood the expensive deploy path. `<=0` → safe default. |
| `rateLimit.writeBurst`         | int     | `5`       | Max burst for mutating verbs. `<=0` → safe default.                              |

## `auth`

Governs authentication and TLS termination. When `enabled` is `false` the API is open (every request is treated as admin), so enable it before exposing vibeD. To guard against that being exposed by accident, vibeD **refuses to start** with auth disabled on a non-loopback bind unless `devInsecure: true` is set. See [Authentication](authentication.md) for a full walkthrough.

| Key       | Type              | Default | Description                                                                             |
| --------- | ----------------- | ------- | --------------------------------------------------------------------------------------- |
| `enabled` | bool              | `false` | Turn authentication on.                                                                  |
| `devInsecure` | bool          | `false` | Acknowledge running with auth disabled on a non-loopback bind. Required to start in that config (otherwise vibeD refuses); intended for local dev or a network-isolated in-cluster listener. The Helm chart's no-auth path sets it automatically. |
| `mode`    | string            | `""`    | `apikey`, `oauth`, or `oidc`. Out-of-tree providers may register additional modes.      |
| `identityCacheTTL` | duration | `30s` | Caps how long a resolved user identity (role, status, department) is cached before the user store is re-consulted. This is the propagation bound for account changes: a suspension or role edit takes effect within at most this TTL on a warm cache. `0` (or negative) disables caching, so such changes take effect immediately (as before this key existed), at the cost of an extra per-request user-store lookup. Since v0.6.0. |
| `apiKeys` | list              | `[]`    | Configured API keys (see below). At least one is required when `mode` is `apikey`/`oauth`/empty. |
| `oidc`    | object            | none       | OIDC settings (see below).                                                              |
| `tls`     | object            | none       | TLS termination (see below).                                                            |
| `options` | map[string]string | `{}`    | Generic bag read by out-of-tree auth providers; core modes ignore it, so a new mode needs no schema change. |

### `auth.apiKeys[]`

| Key          | Type   | Default  | Description                                                              |
| ------------ | ------ | -------- | ----------------------------------------------------------------------- |
| `key`        | string | none        | Token value, or `env:VAR_NAME` to read it from the environment.         |
| `name`       | string | none        | Human-readable name; used as the caller's `UserID`.                     |
| `scopes`     | list   | `[]`     | Allowed scopes; empty means all.                                        |
| `role`       | string | `user`   | `admin` or `user`.                                                      |
| `department` | string | `""`     | Auto-assign the user to this department on first use.                   |
| `storage`    | object | none        | Optional per-user storage override (`github` or `gitlab`, see [Storage](storage.md)). |

### `auth.oidc`

| Key               | Type   | Default                | Description                                                          |
| ----------------- | ------ | ---------------------- | ------------------------------------------------------------------- |
| `issuer`          | string | `""`                   | OIDC issuer URL. Required when `mode` is `oidc`.                     |
| `audience`        | string | `""`                   | Expected `aud` claim. Required when `mode` is `oidc` (blocks cross-app token reuse). |
| `usernameClaim`   | string | `preferred_username`   | JWT claim for the username.                                         |
| `emailClaim`      | string | `email`                | JWT claim for the email.                                            |
| `roleClaim`       | string | `realm_access.roles`   | JWT claim path for roles.                                           |
| `adminRole`       | string | `vibed-admin`          | Role value that maps to a vibeD admin.                              |
| `departmentClaim` | string | `""`                   | JWT claim carrying the department name.                            |
| `scopes`          | list   | `["openid","profile"]` | Scopes to advertise.                                               |

### `auth.tls`

| Key        | Type   | Default | Description                                                                 |
| ---------- | ------ | ------- | --------------------------------------------------------------------------- |
| `enabled`  | bool   | `false` | Terminate TLS in `vibed`.                                                    |
| `certFile` | string | `""`    | Path to the TLS certificate.                                                |
| `keyFile`  | string | `""`    | Path to the TLS private key.                                                |
| `autoTLS`  | bool   | `false` | Generate a self-signed cert for dev. When `enabled`, either `certFile`+`keyFile` or `autoTLS` is required. |

## `deployment`

| Key               | Type     | Default      | Description                                                                                   |
| ----------------- | -------- | ------------ | --------------------------------------------------------------------------------------------- |
| `preferredTarget` | string   | `auto`       | `auto` or `kubernetes`.                                                                        |
| `namespace`       | string   | `default`    | Default working namespace for the control plane.                                              |
| `appsNamespace`   | string   | `vibed-apps` | Namespace where `/v1` creates `VibedApp` CRs. Must match where the warm pools live; agent-sandbox requires a `SandboxClaim` co-located with its `SandboxTemplate`. |
| `readyTimeout`    | duration | `10m`        | How long deployers wait for a workload to become `Ready` before failing the deploy.           |

## `storage`

The file-tree artifact store used by the legacy MCP build path. Distinct from `storage.tarball`, which is the source-blob store for the `/v1/deploy` path. See [Storage](storage.md).

| Key       | Type   | Default | Description                                                          |
| --------- | ------ | ------- | ------------------------------------------------------------------- |
| `backend` | string | `local` | `local`, `github`, or `gitlab`. Validated at startup.               |
| `local`   | object | none       | `basePath` (default `/data/vibed/artifacts`).                       |
| `github`  | object | none       | `owner`, `repo`, `branch` (default `main`), `tokenFile`. `owner` and `repo` are required when `backend` is `github`. |
| `gitlab`  | object | none       | `url` (default `https://gitlab.com`), `projectID`, `branch` (default `main`), `token`. `projectID` is required when `backend` is `gitlab`. |
| `tarball` | object | none       | Source-blob store for `/v1/deploy` (see below).                     |

Tokens in `github.tokenFile` / `gitlab.token` support `env:VAR` and `file:PATH` indirection.

### `storage.tarball`

Selects how `/v1/deploy` persists the uploaded source tarball so `vibed-agent` can pull it.

| Key       | Type   | Default  | Description                                                     |
| --------- | ------ | -------- | -------------------------------------------------------------- |
| `backend` | string | `served` | `served` (no extra infra) or `s3`.                             |
| `served`  | object | none        | `basePath` (default `/data/vibed/sources`; should be a PVC), `publicBaseURL` (in-cluster base the agent dials; the store appends `/internal/sources/<id>.tar.gz`). |
| `s3`      | object | none        | `endpoint` (empty for AWS, set for any S3-compatible service), `bucket`, `region` (default `us-east-1`), `usePathStyle` (default `true` when `endpoint` is set), `accessKey`, `secretKey`, `presignTTL` (validity of each GET URL the controller signs when it hands the source out, default `15m`; the stored reference is `s3://<bucket>/<key>` and never expires). |

## `registry`

Optional OCI image registry used by paths that reference images.

| Key        | Type   | Default | Description                                                              |
| ---------- | ------ | ------- | ----------------------------------------------------------------------- |
| `enabled`  | bool   | `false` | Enable registry integration. When `true`, `url` is required.            |
| `url`      | string | `""`    | Registry base URL.                                                      |
| `insecure` | bool   | `false` | Use HTTP instead of HTTPS. See [Registry](registry.md).                 |

## `store`

The state store for control-plane objects (the control plane is stateless; all durable state lives here).

| Key         | Type              | Default  | Description                                                                                  |
| ----------- | ----------------- | -------- | ------------------------------------------------------------------------------------------- |
| `backend`   | string            | `sqlite` | `sqlite` (default, recommended; scales per-row), `memory`, or `configmap`. Validated at startup. |
| `sqlite`    | object            | none        | `path` (default `/data/vibed.db`). Required when `backend` is `sqlite`.                      |
| `configmap` | object            | none        | `name` (default `vibed-artifacts`), `namespace` (default `vibed-system`). Small/dev deployments only; all artifacts share one ConfigMap, bounded by etcd's ~1MB object ceiling; use `sqlite` at scale. |
| `options`   | map[string]string | `{}`     | Passed verbatim to the backend factory. Core backends ignore it; an out-of-tree backend reads its own settings (DSN, pool size, …) from here, so adding a backend needs no schema change. See [Store backends](../extending/store-backends.md). |

## `kubernetes`

| Key          | Type   | Default | Description                                                                  |
| ------------ | ------ | ------- | ---------------------------------------------------------------------------- |
| `kubeconfig` | string | `""`    | Path to a kubeconfig. Empty uses in-cluster config; the `KUBECONFIG` env var fills this when set and the key is empty. |
| `context`    | string | `""`    | Kubeconfig context to select.                                                |

## `limits`

Guards on MCP tool inputs and log streaming.

| Key                              | Type | Default    | Description                                                                       |
| -------------------------------- | ---- | ---------- | -------------------------------------------------------------------------------- |
| `maxTotalFileSize`               | int  | `52428800` | Max total source size per deploy/update, in bytes (50 MiB).                       |
| `maxFileCount`                   | int  | `500`      | Max number of files per deploy/update.                                           |
| `maxLogLines`                    | int  | `10000`    | Max log lines returned per request.                                              |
| `maxConcurrentLogStreamsPerUser` | int  | `10`       | Max simultaneous `/v1/logs` SSE streams per authenticated user. `<=0` falls back to a safe default (not unlimited). |
| `maxConcurrentLogStreamsGlobal`  | int  | `100`      | Max simultaneous `/v1/logs` SSE streams across **all** users, so many users can't collectively exhaust controller memory. `<=0` → safe default. |

## `quotas`

Caps how many concurrent apps an owner or department may hold. Disabled by default; a new deploy is hard-gated when it would exceed either ceiling. Counts are over live `VibedApp`s (by the `vibed.dev/owner` and `vibed.dev/department` labels); redeploys of an existing app do not count. See [Quotas](quotas.md).

| Key                    | Type          | Default | Description                                                     |
| ---------------------- | ------------- | ------- | --------------------------------------------------------------- |
| `enabled`              | bool          | `false` | Enforce quotas.                                                 |
| `maxAppsPerOwner`      | int           | `0`     | Per-user ceiling. `0` = unlimited.                             |
| `maxAppsPerDepartment` | int           | `0`     | Per-department aggregate ceiling. `0` = unlimited.            |
| `perDepartment`        | map[string]int | `{}`    | Override the department ceiling by department name.           |

## `audit`

| Key          | Type | Default | Description                                                                                     |
| ------------ | ---- | ------- | ---------------------------------------------------------------------------------------------- |
| `failClosed` | bool | `false` | When `true`, a mutating action (deploy/delete/rollback/suspend) whose audit write cannot be persisted is rejected, preferring availability loss over an untraceable change. The default fails open so dev clusters and the default install don't block deploys; production values flip this to `true`. See [Audit log](audit-log.md). |

## `gc`

The resource garbage collector. It keys off `VibedApp` custom resources; live-path resources are owner-referenced and cascade-deleted by Kubernetes, so the GC's sole job is a backstop: reaping a `SandboxClaim` whose owning `VibedApp` is gone but whose owner-ref cascade did not fire (past `maxAge`), releasing the stranded warm-pool pod.

| Key            | Type     | Default | Description                                                       |
| -------------- | -------- | ------- | ---------------------------------------------------------------- |
| `enabled`      | bool     | `true`  | Enable garbage collection.                                       |
| `interval`     | duration | `1h`    | GC cycle interval. Must be a valid Go duration when `enabled`.   |
| `maxAge`       | duration | `24h`   | Age threshold for orphaned resources. Must be a valid duration.  |
| `dryRun`       | bool     | `false` | Log candidates without deleting.                                 |

## `jobs`

[Jobs](../concepts/jobs.md): container images run to completion once
(`/v1/jobs`). Off by default. In Helm these come from the top-level `jobs`
values, and `runtimeClass` from `runtime.defaultClass`.

| Key | Type | Default | Description |
| --- | --- | --- | --- |
| `enabled` | bool | `false` | Serve `/v1/jobs`. vibed-controller needs `--jobs` too. |
| `allowedImages` | list | `[]` | Image reference prefixes a job may run. End each with `/`. Empty refuses every image. |
| `requireDigest` | bool | `false` | Refuse references not pinned by `@sha256:`. The chart's default is `true`. |
| `allowedServices` | list | `[]` | In-cluster Services a job may ask to reach, as `namespace/service:port`. Empty refuses every one. vibed-controller checks the same list (`--job-allowed-service`). |
| `egress` | string | `""` | How job Pods' egress is limited, reported by `/v1/capabilities`: `allowlist`, `public` or `open` (also when empty). It enforces nothing. The chart sets it from `networkPolicy` and `egressControl`. |
| `maxActivePerOwner` | int | `20` | Jobs of one owner that have not finished. |
| `maxActiveDeadline` | duration | `24h` | Longest a job may run; also the deadline of a job that sets none. `0` = no cap. |
| `defaultResources` | `{cpu, memory}` | `500m`, `256Mi` | A job's CPU and memory when it sets none. |
| `maxResources` | `{cpu, memory}` | `4`, `8Gi` | The most a job may ask for. |
| `runtimeClass` | string | `""` | The RuntimeClass vibed-controller runs job Pods with; `/v1/capabilities` reports isolation from it. |
| `maxLogBytes` | int | `10485760` | The most one `/v1/jobs/{id}/logs` response returns. |

## `tracing`

OpenTelemetry distributed tracing.

| Key          | Type   | Default | Description                                                        |
| ------------ | ------ | ------- | ------------------------------------------------------------------ |
| `enabled`    | bool   | `false` | Enable tracing.                                                    |
| `endpoint`   | string | `""`    | OTLP gRPC endpoint (e.g. `http://jaeger:4317`). Empty exports to stdout. |
| `sampleRate` | float  | `1.0`   | Sampling rate, `0.0`–`1.0`.                                        |

## Environment overrides

`VIBED_`-prefixed environment variables override the matching config key after the file is parsed, so you can inject secrets and per-environment settings without editing `vibed.yaml`. Only the keys below have overrides.

| Environment variable                 | Overrides                            |
| ------------------------------------ | ------------------------------------ |
| `VIBED_ORGANIZATION_NAME`            | `organization.name`                  |
| `VIBED_SERVER_TRANSPORT`             | `server.transport`                   |
| `VIBED_SERVER_HTTP_ADDR`             | `server.httpAddr`                    |
| `VIBED_SERVER_BASE_URL`              | `server.baseURL`                     |
| `VIBED_LOG_FORMAT`                   | `server.logFormat`                   |
| `VIBED_LOG_LEVEL`                    | `server.logLevel`                    |
| `VIBED_RATE_LIMIT_ENABLED`           | `server.rateLimit.enabled`           |
| `VIBED_RATE_LIMIT_RPS`               | `server.rateLimit.requestsPerSecond` |
| `VIBED_RATE_LIMIT_BURST`             | `server.rateLimit.burst`             |
| `VIBED_AUTH_ENABLED`                 | `auth.enabled`                       |
| `VIBED_AUTH_MODE`                    | `auth.mode`                          |
| `VIBED_AUTH_API_KEY`                 | appends a key and enables `apikey` auth |
| `VIBED_AUTH_OIDC_ISSUER`             | `auth.oidc.issuer`                   |
| `VIBED_AUTH_OIDC_AUDIENCE`           | `auth.oidc.audience`                 |
| `VIBED_AUTH_OIDC_ADMIN_ROLE`         | `auth.oidc.adminRole`                |
| `VIBED_TLS_ENABLED`                  | `auth.tls.enabled`                   |
| `VIBED_TLS_CERT_FILE`                | `auth.tls.certFile`                  |
| `VIBED_TLS_KEY_FILE`                 | `auth.tls.keyFile`                   |
| `VIBED_TLS_AUTO`                     | `auth.tls.autoTLS`                   |
| `VIBED_DEPLOYMENT_PREFERRED_TARGET`  | `deployment.preferredTarget`         |
| `VIBED_DEPLOYMENT_NAMESPACE`         | `deployment.namespace`               |
| `VIBED_STORAGE_BACKEND`              | `storage.backend`                    |
| `VIBED_STORAGE_LOCAL_BASE_PATH`      | `storage.local.basePath`             |
| `VIBED_STORAGE_GITHUB_OWNER`         | `storage.github.owner`               |
| `VIBED_STORAGE_GITHUB_REPO`          | `storage.github.repo`                |
| `VIBED_REGISTRY_ENABLED`             | `registry.enabled`                   |
| `VIBED_REGISTRY_URL`                 | `registry.url`                       |
| `VIBED_STORE_BACKEND`                | `store.backend`                      |
| `VIBED_STORE_SQLITE_PATH`            | `store.sqlite.path`                  |
| `KUBECONFIG`                         | `kubernetes.kubeconfig` (only if unset) |
| `VIBED_LIMITS_MAX_TOTAL_FILE_SIZE`   | `limits.maxTotalFileSize`            |
| `VIBED_LIMITS_MAX_FILE_COUNT`        | `limits.maxFileCount`                |
| `VIBED_LIMITS_MAX_LOG_LINES`         | `limits.maxLogLines`                 |
| `VIBED_GC_ENABLED`                   | `gc.enabled`                         |
| `VIBED_GC_INTERVAL`                  | `gc.interval`                        |
| `VIBED_GC_MAX_AGE`                   | `gc.maxAge`                          |
| `VIBED_GC_DRY_RUN`                   | `gc.dryRun`                          |
| `VIBED_TRACING_ENABLED`             | `tracing.enabled`                    |
| `VIBED_TRACING_ENDPOINT`             | `tracing.endpoint`                   |
| `VIBED_TRACING_SAMPLE_RATE`          | `tracing.sampleRate`                 |
| `OTEL_EXPORTER_OTLP_ENDPOINT`        | `tracing.endpoint` (and enables tracing) |

`KUBECONFIG` selects the cluster when running outside it, and only applies when `kubernetes.kubeconfig` is empty.

## Helm values (topology)

```yaml
namespaces:
  apps: vibed-apps             # VibedApps + claims + templates + warm pools (one namespace)

runtime:
  defaultClass: kata-qemu      # kata-qemu (dev / no nested virt) | kata-fc (KVM)
  installRuntimeClass: false   # let Helm own the RuntimeClass
  nodeSelector: {}             # e.g. { vibed.dev/sandbox-node: "true" }
  sandboxNetworkPolicy: Managed  # Managed (agent-sandbox owns it) | Unmanaged (vibeD owns it)

networkPolicy:
  enabled: false               # vibeD-owned sandbox NetworkPolicy (prod: pair with Unmanaged)

controller:
  domain: vibed.example.com    # DNS suffix for app URLs
  urlScheme: https             # http in dev
  urlPort: ""                  # optional port appended to app URLs; empty in dev (kind bridges host:80 → Caddy)
  appHealth:                   # keep checking Ready apps; report those not serving as "unavailable"
    enabled: true
    interval: 30s              # between checks of an available app
    suspectInterval: 5s        # after a failed check, until the result is clear
    unavailableInterval: 10s   # between checks of an unavailable app
    failureThreshold: 3        # failures in a row before an app is unavailable
    successThreshold: 2        # successes in a row before it is available again
    timeout: 2s                # per check
    concurrency: 16            # checks running at once
    builtin: false             # also check sandbox apps (process running, port open)

router:
  enabled: true
  resyncInterval: 30s          # re-assert all Caddy routes (and prune deleted apps') this often
caddy:
  enabled: true
  tls:
    dns01: { enabled: false, provider: cloudflare, tokenSecret: "" }  # wildcard TLS in prod

workerd:                       # fast-lane V8 isolates
  enabled: false
  replicas: 3
  image:
    repository: ghcr.io/vibed-project/workerd
    tag: ""                    # empty = the chart's version
  resyncInterval: 60s          # controller re-checks Ready workers and redeploys lost ones this often

warmPools:                     # one SandboxTemplate + SandboxWarmPool per template
  node-24:      { enabled: true, lane: general, image: "...", replicas: 50 }
  python-313:   { enabled: true, lane: general, image: "...", replicas: 50 }
  go-123:       { enabled: true, lane: general, image: "...", replicas: 20 }
  base-al2023:  { enabled: true, lane: general, image: "...", replicas: 30 }
  static:       { enabled: true, lane: fast,    image: "...", replicas: 30 }
```

See `deploy/helm/vibed/values.yaml` for the fully-documented defaults and `values-kind.yaml` for the dev overlay. The controller takes flags (`--vibed-domain`, `--app-url-scheme`, `--app-url-port`, `--pool-namespace`, `--workerd-resync-interval`) and the router takes `--resync-interval`, which the chart wires from the values above. See [Self-healing](../concepts/control-plane.md#self-healing) for what the two resync intervals do.

## Extending the config

Several sections carry an `options` map (or an equivalent seam) so an **out-of-tree Go module** can plug in a provider without changing this schema:

- `auth.options` / `auth.mode`: register a custom authentication mode. See [Auth providers](../extending/auth-providers.md).
- `store.options` / `store.backend`: register a custom state-store backend that reads its own DSN and tuning from `options`. See [Store backends](../extending/store-backends.md).

Feature availability is governed by an editions/feature-flag seam whose default enables **all** features; integrators building their own module can supply a different resolver. See [Secrets and features](../extending/secrets-and-features.md).

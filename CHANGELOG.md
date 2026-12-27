# Changelog

All notable changes to vibeD are recorded here. The format loosely follows
[Keep a Changelog](https://keepachangelog.com/); each release is also a signed
git tag, and the Helm chart's `appVersion` tracks the release.

## Unreleased

### New

- **Demo: an identity chapter.** `demo/demo.sh up identity` runs a Run's Cell
  as a vibeD job with the Keeper's own token, shows routeD refusing a model
  call without a Run token, and StewarD in shared mode giving a profile only
  to a token for StewarD. It needs vibeD 0.9.0 (jobs, Keeper tokens). See
  [Try the stack](https://vibed.run/docs/getting-started/try-the-stack#identity-across-the-stack).

## v0.9.0 — 2026-12-27

This release is about identity and authorization across the stack
(ADR-0003). vibeD accepts tokens a hiveD Keeper signed, can serve its API to
SPIFFE workloads over mTLS, and can ask a central policy decision point over
AuthZEN, which can only narrow what the built-in checks allow. Jobs
(`VibedJob`) run a container image to completion; hiveD's vibeD Executor runs
its Cells as jobs. vibeD now reports apps that stopped serving as
`unavailable`, the workerd fast lane works with a real workerd and has a
published image, and a demo takes one agent run through all five projects.
The new server features are off by default, except the app health checks.

### Upgrading from v0.8

1. **Jobs need their CRD.** `helm upgrade` does not update the chart's
   `crds/`, so before turning on `jobs.enabled` on an upgraded install,
   apply it: `kubectl apply --server-side -f
   deploy/helm/vibed/crds/vibed.dev_vibedjobs.yaml`. With jobs off nothing
   changes, and vibed-controller starts without the CRD.
2. **New status value:** an app that is `Ready` but stopped serving now
   reports `unavailable`. Clients that match an exact list of status values
   (MCP tools, `artifact.status_changed` events) should add it.
3. **workerd image:** if you set only `workerd.image.repository`, also set
   `workerd.image.tag`. Its default changed from `dev` to the chart's
   version.

### New

- **ADR-0003, identity and authorization across the stack** (accepted, docs
  only): one rule for all five projects. Issuers decide, services enforce, and
  services verify tokens offline. A central PDP and SPIFFE are options, each
  behind one seam per project. The features below are vibeD's part.
- **hiveD Keeper tokens** (`auth.hived`, off by default): vibeD verifies
  PASETO v4.public tokens a hiveD Keeper signed, offline, with audience
  `vibed`, next to any auth mode or alone (`mode: hived`). Jobs a Run creates
  are owned by `hived:<hive>` and labelled with its Colony, Run and attempt
  from the token. A run token sees only its Run's jobs, an operator token
  those of its Colony or hive, and a Keeper token can't use anything but the
  jobs API. Keys are configured or read from the Keeper's key set.
- **SPIFFE workload identity for the API server** (`auth.spiffe`, off by
  default): an mTLS listener that serves the API with the server's
  X.509-SVID to the listed SPIFFE IDs only, and JWT-SVIDs as bearer tokens,
  whose SPIFFE ID becomes the user ID. SVIDs and bundles come from the SPIFFE
  Workload API and rotate without a restart. The chart mounts the socket into
  the API server only, through the SPIFFE CSI driver: sandboxes get no SVID.
- **A central PDP for access decisions** (`authz.pdp`, off by default): vibeD
  asks a policy decision point through the OpenID AuthZEN Authorization API
  about the app.* and job.* actions, lists in one batch evaluation. The PDP
  only narrows: the owner and admin checks still apply, and it can deny what
  they allow but never allow what they deny. No answer within the timeout is
  a denial; decisions can be cached for `cacheTTL`; every decision is logged
  and counted. Out-of-tree authorizers can opt into the same narrowing
  (`Narrows()`); without it they replace the built-in checks as before.
- **Health checks for sandbox apps** (off by default): with
  `controller.appHealth.builtin`, apps on the built-in sandbox backend (Node,
  Python, Go, static, ...) also show `unavailable` when their process exited
  (`ProcessExited`, `ProcessFailed`), runs without accepting connections
  (`NotListening`), or the sandbox doesn't answer (`AgentUnreachable`). The
  controller asks each sandbox's vibed-agent with a token for that sandbox
  and the status action only. It doesn't restart the process: a redeploy
  does. The MCP tool description now tells agents to redeploy when the
  process stopped, and to wait otherwise.
- **App health checks**: vibeD keeps checking apps after they are `Ready` and
  reports one that stopped serving as `unavailable`, with the cause, instead
  of `running`. It covers the workerd fast lane and runtime backend plugins
  that implement the new `plugin.RuntimeBackendHealthReporter`; sandboxes on
  the built-in backend are not checked yet. The phase stays `Ready` and the
  route is kept, so the app serves again without a redeploy. The result is a
  new `Available` condition on the `VibedApp` (and a `kubectl get` column),
  `available` in the HTTP API, and the metrics
  `vibed_app_health_checks_total` and `vibed_apps_unavailable`.
  **Clients that match an exact list of status values should add
  `unavailable`** (MCP tools, `artifact.status_changed` events). On by
  default; tune or disable it with `controller.appHealth`.
- **Jobs** (`VibedJob`, ADR-0002): run a container image to completion once,
  in its own Pod under the general lane's RuntimeClass, with no inbound
  traffic. `/v1/jobs` creates a job by a client-chosen name (the same spec
  again returns it), lists by label selector, gets its phase and exit code
  (including a kill for memory), stops it with SIGTERM and then SIGKILL while
  keeping its logs, deletes it, and streams its logs, which stay readable
  after it exits. Off by default: enable with `jobs.enabled`, list the image
  prefixes that may run in `jobs.allowedImages`, and on an upgraded install
  apply `deploy/helm/vibed/crds/vibed.dev_vibedjobs.yaml` first.
  vibed-controller gains `--jobs`, `--job-runtime-class`,
  `--job-node-selector` and `--job-tolerations`; the authorizer seam gains
  `job.get`, `job.create`, `job.stop` and `job.delete`.
- **Secret environment for jobs**: `secret_env` in `POST /v1/jobs` passes
  values that are kept in a Kubernetes Secret owned by the job, and never in
  the job's spec or a response. With jobs on, the chart lets the API server
  create (not read) Secrets in the namespaces jobs run in.
- **Egress for jobs**: `egress.allowed_hosts` in `POST /v1/jobs` lets a job
  reach external hosts through the egress proxy, and `egress.allowed_services`
  lets it connect to in-cluster Services that the operator lists in
  `jobs.allowedServices`, through a NetworkPolicy for that job. Before, a job
  with egress control on reached nothing but cluster DNS. `/v1/capabilities`
  reports as `jobs.egress` how strictly job traffic is limited.
- `GET /v1/capabilities`: which optional features this installation serves.
- **Stack demo** (`demo/`): `./demo.sh up all` takes one agent run through
  vibeD, routeD, mindD, hiveD and StewarD, from released images; `./demo.sh up
  <project>` runs one project's chapter on its own. See
  [Try the stack](https://vibed.run/docs/getting-started/try-the-stack).
- **Identity end-to-end test** (`testbed/auth-e2e/`): checks ADR-0003 across
  vibeD, hiveD, routeD, mindD and StewarD with an OIDC provider, a central
  AuthZEN PDP and SPIRE, on Podman or Docker, and nightly in CI
  (`.github/workflows/auth-e2e.yaml`). See
  [Identity end-to-end test](https://vibed.run/docs/development/auth-e2e).
- **workerd image**: releases now publish `ghcr.io/vibed-project/workerd`
  (amd64 and arm64, signed), and the chart uses it at its own version. Before,
  the default `workerd.image` did not exist and you had to build one. If you
  set only `workerd.image.repository`, also set `workerd.image.tag`: its
  default changed from `dev` to the chart's version.

### Fixed

- **workerd fast lane works with a real workerd.** Four defects kept worker
  apps (`worker.js`) from ever serving on a Helm install: the loader had no
  writable `/tmp`, so every deploy failed; the generated config used names
  workerd rejects; workerd exited while a replica had no apps; and the loader
  was unreachable while its pod wasn't Ready, so a replaced pod never got its
  workers back.

### Changed

- The stack demo runs the releases of this round (mindD v0.4.0, StewarD
  0.3.0, routeD v0.1.9, hiveD v0.5.0, vibeD 0.9.0). The local stack's
  `--prebuilt` pins the same releases and now also takes `steward`.
- In the demo, hiveD's Keeper sends the report-writer's StewarD key as a
  per-Tool credential (hiveD v0.5.0); the StewarD proxy only bridges to
  StewarD's loopback listener and reads no key.
- CI: the upgrade E2E also starts from v0.8.0, next to v0.7.0, and the
  cluster E2E maps only port 80 on the kind node, so a taken port 443 on a
  runner no longer fails it.
- Dependency updates: the AWS SDK, `golang.org/x/crypto` 0.62.0, workerd,
  the base-al2023 image, the web dashboard's build tools (vite, TypeScript)
  and the GitHub Actions. New dependencies for the features above:
  `aidanwoods.dev/go-paseto` and `github.com/spiffe/go-spiffe/v2`. The
  Kubernetes libraries stay at 0.37 until controller-runtime supports 0.38.

## v0.8.0 — 2026-12-13

Apps can now call third-party APIs without ever holding the API key: the
egress gateway injects declared credentials on the way out (alpha, off by
default). Static sites move from nginx to Caddy, the chart gains optional
Gateway API routes, and the `s3` source backend works with any
S3-compatible store and no longer loses an app's source after 15 minutes.
Many fixes make apps survive restarts, redeploys and fresh installs, and
tighten auth and the HTTP API.

### Upgrading from v0.7

1. **Static template renamed.** Move Helm overrides from
   `warmPools.static-nginx` to `warmPools.static`; the chart refuses to
   render the old key. Running apps keep their sandboxes, and apps or deploy
   requests that name `static-nginx` keep working (deprecated alias).
2. **`s3` source backend only:** vibed-controller now signs source URLs, so
   it needs the S3 settings and credentials too. The chart mounts the config
   into the controller for you. If you supplied credentials outside the
   config file, give them to both pods with
   `config.storage.tarball.s3.credentialsSecret` or the service-account
   annotations (`serviceAccount.annotations`,
   `controller.serviceAccount.annotations`) for IRSA or workload identity.
   Apps deployed earlier keep working, no migration needed.
3. **Status values:** a suspended app now reports `suspended` (it said
   `running`). Clients that match an exact list of status values should add
   it.
4. **Deploy inputs the server ignored are now errors:** `deploy_artifact`
   with `language`, `target`, `port` or `secret_refs`, and `update_artifact`
   with `secret_refs`. App names longer than 63 characters are refused, as
   the API docs already said. An upload with a root `spin.toml` gets a `400`.
5. **Chart guards:** `caddy.replicaCount` above 1 now fails the render (it
   never worked), and `config.gc.enabled: false` and
   `templateValidation.enabled: false` now take effect; check that you
   didn't set them by accident.
6. **Behind Envoy Gateway** (or another Gateway with a default request
   timeout) set `gateway.timeouts.request: 0s`, or MCP sessions and the
   dashboard's event stream are cut after 15 s.

### New

- **Egress credential injection (alpha, off by default).** An app declares
  `egress.credentials` (deploy API, MCP `deploy_artifact`) naming a host, a
  header and a secret reference; the Envoy egress gateway adds the secret to
  that header and the sandbox only ever sees a placeholder. It needs
  `egressControl.engine: envoy` and `egressControl.credentials.enabled`.
  References must match an operator `allowedRefs` prefix and a registered
  secret scheme; a missing secret fails closed (`403`); every use is audited
  without the value. Underneath: the gateway gets its config over xDS from
  `vibed-egress-authz`, and TLS is terminated only for the hosts an app
  declared credentials for, with leaves from a new egress CA that every
  warm-pool sandbox trusts. See "Egress control".
- Helm: optional Gateway API routes (`gateway.enabled`, off by default).
  An `HTTPRoute` sends the vibeD UI, API and MCP endpoint to the vibeD
  Service; with `gateway.apps.enabled` the app hosts `*.<controller.domain>`
  go to Caddy (a `TLSRoute` passthrough when Caddy terminates DNS-01 TLS,
  otherwise an `HTTPRoute` to Caddy :80). `gateway.create` can create a
  Gateway for small installs. Works with any conformant implementation; the
  docs recommend Envoy Gateway and replace the ingress-nginx examples, since
  that controller was retired in March 2026. The `Ingress` is unchanged and
  can run next to the routes during a migration.
- Static sites are served by Caddy instead of nginx, and the template is
  renamed from `static-nginx` to `static` (image
  `ghcr.io/vibed-project/vibed-template-static`, Caddy pinned to a release).
  vibeD already runs Caddy as its router, so this drops nginx from the
  stack; it is a simplification, not a security fix. Serving is the same
  (port 8080, `index.html` index, single-page-app fallback to `/index.html`),
  plus gzip. Directory redirects are now `308` with a relative `Location`
  (nginx sent `301` with an absolute URL carrying the pod's port).
  `vibed-template-static-nginx` gets no new tags. Metrics labelled by
  template report new static deploys as `static`. See "Lanes & Templates".
- The `s3` source backend works with any S3-compatible service, not just
  AWS (tested against SeaweedFS and VersityGW in CI): the region defaults to
  `us-east-1`, checksums are only sent where the S3 API requires them,
  uploads are plain signed `PUT`s, and the new `usePathStyle` option
  overrides addressing. Credentials come from the standard AWS SDK chain
  (environment, shared files, IRSA/web identity, ECS/EC2 roles; static keys
  still win), and the chart can load them from `credentialsSecret`. MinIO is
  gone from the docs and tests (its images are no longer pullable); the
  production guide suggests SeaweedFS, Garage or Ceph RGW in-cluster.
- Runtime backend plugins get the seams an out-of-tree backend needs:
  per-sandbox agent tokens (`RuntimeBackendDeps.AgentAuth`, and
  `VIBED_AGENT_PUBKEYS` for agents without a key mount), `pkg/agentclient`
  (custom dialer, `ForApp`), `plugin.ErrRuntimeBackendRejected` to fail an
  app instead of retrying, inline `binaryFiles` on `/inject`, and re-inject
  when a backend moves an app to a new `sandboxRef`. See "Runtime backends".
- Helm: `egressControl.debug` controls the Squid egress helper's
  per-connection debug log, now off by default (it was always on).
- Local stack (`testbed/stack`, `make stack-up`): StewarD joins the stack
  and the demo. It is built from a StewarD checkout next to vibeD, runs in
  local mode on port 8805, and a new `demo-steward` step shows a narrow
  grant over MCP, a refused read, a suggestion that waits for the user and
  a verified ledger; the demo's results page has a StewarD section. The
  hiveD step now shows the Run's (empty) event log and reads the Run over
  the Keeper's HTTP/JSON API. `--prebuilt` pins mindD and hiveD v0.3.0, and
  `--prebuilt routed,mindd,hived` (a comma list, as documented) works; it
  used to fail with "unknown project". New docs page: Getting started, Try
  the whole stack.

### Fixed

- **Source references no longer expire (`s3` backend).** vibeD used to
  store the pre-signed GET URL (valid for `presignTTL`, default 15 min) as
  `spec.source.tarballRef` and in the version history, so a re-inject, pod
  replacement, resume or rollback after that failed. Apps now store
  `s3://<bucket>/<key>`, and vibed-controller signs a fresh URL each time it
  hands the source out (new `--source-config` flag; the chart sets it).
  Stored pre-signed URLs of earlier apps are re-signed.
- **Apps survive Caddy and workerd restarts.** vibed-router re-checks
  Caddy's routes at startup and every `router.resyncInterval` (30 s),
  restoring missing routes and dropping those of deleted apps; it used to
  leave every app at 404 after a Caddy restart. The workerd loader restores
  its workers after a container restart, and the controller re-checks Ready
  fast-lane apps every `workerd.resyncInterval` (60 s) and redeploys a
  worker that a replaced pod lost.
- **Fresh installs no longer fail the first apps.** A warm-pool template
  that can't be checked yet (no Ready pod, or an agent still starting, up to
  60 s) is now pending instead of invalid, so apps deployed right after an
  install or a pool roll no longer go `Failed / TemplateInvalid`. Validation
  re-runs as soon as a pool pod becomes Ready. With
  `--template-validation-strict` such apps wait in `Claiming` (condition
  `TemplateValidationPending`) instead of failing.
- Redeploys no longer take an app offline: vibed-router used to drop an
  app's route as soon as it left Ready, so it was unreachable for the whole
  re-inject. An app that has served before keeps its route while Starting.
- An app is marked Ready only once it listens: vibed-agent now answers
  `/inject` after the new process accepts connections on its port (up to
  30 s; `/status` reports `listening`). Before, the first requests after
  Ready could hit a closed port.
- The controller reconciles an app as soon as its background inject
  finishes, instead of on its next requeue (which backs off to a minute).
- Apps whose owner is an email or OIDC subject, or whose name is long, no
  longer retry in `Claiming` forever: SandboxClaim labels are sanitized, and
  a claim the API server rejects fails the app (`ClaimRejected`). An app that
  fails now releases its SandboxClaim (or fast-lane worker) instead of
  pinning a warm-pool pod, and the GC waits for and counts its claim
  deletes correctly.
- Fast lane: after the workerd replica count changes, the controller now
  removes an app's worker from the replica it no longer shards to, once it
  is confirmed loaded on its new replica. The old copy used to keep running.
- MCP and dashboard status: a suspended app reports `suspended` in
  `get_artifact_status`, `list_artifacts`, `artifact.status_changed` events
  and the dashboard (which also shows `Claiming` as `pending`, matching the
  server). `list_artifacts` applies `offset`/`limit` as documented, returns
  the full match count in `total` and rejects negative values.
- HTTP API: an unparsable, zero or negative share-link `expires_in` is an
  error (MCP used to create a link that never expired); a very large
  share-link `limit` no longer panics; a deploy source just over 50 MB gets
  `413 payload_too_large` instead of `400`. The rate limiter no longer has a
  data race.
- Dashboard event stream (`/api/events`): at most 10 streams per user
  (`429`) next to the global 100 (`503`), the global cap can no longer be
  overshot by concurrent connects, and a client that stops reading is
  dropped after 10 s instead of holding its slot.
- With auth enabled and the default `served` tarball backend, the in-sandbox
  agent can pull its source again: a blob addressed by its unguessable key
  is served without a bearer token, like an S3 pre-signed URL (it failed
  with 401).
- Deploying an app with a root `spin.toml` fails at once with a `400`
  ("Spin apps (spin.toml) are not supported"); no Spin template ever
  shipped, so such apps used to fail later with a less clear reason.
  Classifier rule 4 is retired; the other rule numbers are unchanged.
- MCP tool descriptions and docs now say what they do: `deploy_artifact`
  no longer says a `Dockerfile` customises the build (no image is built per
  deploy), and `list_versions` / `rollback_artifact` describe a version as
  its stored source (`storage_ref`) rather than an "image reference"
  (`image_ref` stays, always empty, for compatibility).
- Helm: `config.gc.enabled: false` and `templateValidation.enabled: false`
  now take effect (the chart rendered `true`), and `caddy.replicaCount`
  above 1 is refused: each Caddy replica keeps its own route table, so
  replicas served only some apps.

### Security

- A static API key's `role` now applies only to requests authenticated with
  that key, not to any identity (OIDC subject, forwarded user) whose ID
  happens to be `apikey-<name>`; `oauth` mode rejects forwarded user IDs
  starting with `apikey-` (401). User and department management and
  `GET /v1/audit` go through a registered authorizer (`user.manage`,
  `audit.read`); without one they stay admin-only. API-key auto-provisioning
  no longer makes concurrent requests wait on user-store I/O.
- Egress hardening: the egress authz, Squid and the default sandbox
  NetworkPolicy now also deny Alibaba Cloud's metadata endpoint
  (`100.100.100.200`, in CGNAT space rather than link-local), and an IPv4
  metadata or loopback address reached through an IPv6 address that embeds
  it (NAT64 `64:ff9b::/96` and `64:ff9b:1::/48`, IPv4-compatible `::/96`,
  6to4 `2002::/16`). The strict classifier used for untrusted dials also
  denies CGNAT `100.64.0.0/10`, `198.18.0.0/15` and `240.0.0.0/4`, and Squid
  denies CGNAT space in the production (S3 source) posture.
- Releases are signed with Sigstore cosign (keyless): every image (the
  multi-arch index and each platform image, by digest), the Helm chart in
  GHCR, and a new `SHA256SUMS` over the release assets
  (`SHA256SUMS.sigstore.json`). See the production guide, "Verifying
  signatures".
- The base-al2023 runner template checks the tini binary it downloads
  against a pinned sha256 per architecture.
- Built with Go 1.27; dependency updates fix the reachable advisories
  GO-2026-6603, -6610, -6611, -6612, -6617 and -7051 (`golang.org/x/net`)
  and GO-2026-6865 (`klauspost/compress`). CI now runs govulncheck and a
  gofmt/vet lint, pins every action by SHA, and a release only publishes
  from a tagged commit on `main` whose tag matches the chart version.

## v0.7.0 — 2026-11-29

Per-sandbox agent tokens become the default, closing the class of bug behind
GHSA-68h4-xcp6-5j3v: nothing a sandbox can read authorizes anything against
another sandbox. Also new: pluggable runtime backends, an Envoy egress engine,
OpenShell presets for the MCP tools, the controller keeping its CRD current,
and a fix for redeploys that never reached running apps.

### Upgrading from v0.6

1. `helm upgrade` as usual. The CRD needs no manual step any more: the new
   controller brings `vibedapps.vibed.dev` up to its schema when it starts.
2. The chart generates the agent signing key on first upgrade and keeps it
   (or set `agentAuth.signingKey.existingSecret`). New warm-pool pods use
   per-sandbox tokens.
3. Pods that already exist keep the shared token, because agent-sandbox does
   not roll running pods. Recycle the idle warm pods (delete them; the pool
   refills), and delete and redeploy apps you want moved over now. Running
   apps keep working on the shared token meanwhile
   (`agentAuth.legacyToken: true`).
4. Once `vibed_agent_auth_legacy_total` stops increasing, set
   `agentAuth.legacyToken: false`.
5. Bring-your-own runner images need a v0.7 `vibed-agent`, or keep
   `agentAuth.mode: legacy` for them.

See [Agent control-API authentication](docs/docs/concepts/sandbox-isolation.md)
for the details and key rotation.

### Security
- **Per-sandbox agent tokens (default)**: the shared control-API token is
  replaced by short-lived Ed25519 tokens. The controller mints one per call,
  bound to the target pod's UID and the action. Sandboxes hold only the public
  key, so nothing a sandbox can read authorizes anything against another one.
  This closes the class behind GHSA-68h4-xcp6-5j3v rather than one more path.
  The workerd loaders use the same scheme, keyed by replica.
- The controller resolves an agent's IP to exactly one live pod of the app's
  sandbox before calling it, and sends nothing otherwise.
- New NetworkPolicy (`agentAuth.networkPolicy`, default on): only the
  controller reaches the agent's `:9000`. With `networkPolicy.enabled` the
  production sandbox policy now applies the same rule; before, any pod in the
  release namespace could reach `:9000`.
- The template validator's `/info` probe no longer sends a token.

### Changed
- `agentAuth.mode: jwt` is the default. New warm-pool pods drop the
  `stage-agent-token` init container and the token Secret, and mount the
  `vibed-agent-pubkeys` ConfigMap instead.
- Upgrades: pods created before the upgrade keep getting the shared token
  (`agentAuth.legacyToken: true`), counted by `vibed_agent_auth_legacy_total`.
  Set it to false once the counter stops increasing. Bring-your-own runner
  images need a v0.7 `vibed-agent` for jwt mode, or `agentAuth.mode: legacy`.
- New values: `agentAuth.signingKey`, `agentAuth.nextSigningKey`
  (rotation), `agentAuth.networkPolicy`, `workerd.agentAuth`.
- New controller flags: `--agent-signing-key`, `--agent-signing-key-next`,
  `--workerd-auth`. New agent env: `VIBED_AGENT_AUTH`, `VIBED_POD_UID`,
  `VIBED_AGENT_PUBKEYS_DIR`.

### Added
- **Pluggable runtime backends** (#139): a backend is how the controller
  delivers a lane. The built-in agent-sandbox backend stays the default;
  `controller.laneBackends` (flag `--lane-backend=<lane>=<name>`) maps a lane
  to a backend compiled into the controller via `plugin.RegisterRuntimeBackend`,
  and the operator-only `vibed.dev/runtime-backend` annotation canaries one
  app. An app records its backend in the new `status.backend` and keeps it.
  The controller bootstrap moved to `pkg/controllerapp.Main()` so out-of-tree
  builds can import it. See Extending → Runtime backends.
- **Envoy egress engine** (#146): `egressControl.engine: envoy` runs an Envoy
  gateway instead of Squid (still the default), with the same proxy contract
  and allow-lists. `vibed-egress-authz` answers Envoy's ext_authz check and
  pins the connection to one vetted IP, so a DNS rebind between check and
  connect cannot redirect it. Fails closed.
- **OpenShell presets** (#136): least-privilege policies (read-only, deployer,
  admin) in `examples/openshell/` for agents that call the vibeD MCP tools from
  an OpenShell sandbox without seeing the API key. See How-Tos.
- **The controller upgrades vibeD's CRDs**: Helm installs `crds/` on first
  install and never upgrades it, so every release that added a status field
  needed a manual `kubectl apply`, and without it the field was silently
  dropped. At startup the controller now updates the installed
  `vibedapps.vibed.dev` to the schema it was built with. It only updates an
  existing CRD, never creates one, and its new RBAC rule is get/update on that
  one name. Opt out with `controller.upgradeCRDs=false` (flag
  `--upgrade-crds=false`) if CRDs are managed out of band.

### Fixed
- **Redeploys did not reach running apps**: redeploying or rolling back a Ready
  app returned success and recorded the new version, but the controller never
  re-injected it, so the app kept serving the previous code. Ready apps (both
  lanes) now track the generation they deployed (`status.observedGeneration`)
  and are re-injected when the spec moves past it. The deploy call also waits
  for the new version instead of returning on the previous version's Ready. A
  Failed app now retries after a spec change instead of staying Failed.
  The VibedApp CRD gains `status.observedGeneration`; the controller adds it
  to the installed CRD itself (see below). Apps that were Ready before the
  upgrade are not restarted.
- **Squid crash-looped on newer hosts** (#138): with a very high open-files
  limit (Ubuntu 26.04 runners) Squid sized its tables from it and died at
  startup, then refused every restart over a stale PID file. The chart caps
  `max_filedescriptors` at 65536 and drops the PID file.

## v0.6.1 — 2026-11-28

A security patch: it completes three of the v0.6.0 fixes that were partial, and
closes two authorization gaps and a fast-lane cleanup gap.

### Security
- **Control-API token still reachable by user code (critical, completes
  the v0.6.0 fix)**: v0.6.0 stopped passing the agent's `VIBED_*` environment to
  the user process, but the user process runs as the same uid as the agent. It
  could still read the token from `/proc/$PPID/environ` (the agent), or from
  `/proc/1/environ` (tini, which was started with the token in its env). The
  token is now delivered as a file: an init container (`vibed-agent
  stage-token`) copies it from the Secret into a pod-private in-memory
  emptyDir. The agent reads that file once and deletes it before serving. The
  Secret is never mounted into the runtime container. The agent also marks
  itself non-dumpable (`PR_SET_DUMPABLE=0`), which makes its `/proc` entries
  root-owned and unreadable to the workload. `VIBED_AGENT_TOKEN` in the
  environment still works for bring-your-own setups, but logs a warning.
- **Caddy admin API reachable cluster-wide on default installs (high, completes
  the v0.6.0 fix)**: the NetworkPolicy that restricts `:2019` to vibed-router
  was rendered only with `networkPolicy.enabled`. It is now on by default
  (`caddy.adminNetworkPolicy: true`). It needs a CNI that enforces
  NetworkPolicy.
- **Share links for a deleted app could resurface (high, completes the v0.6.0
  fix)**: deleting an app revokes its links best-effort, and rows are keyed by
  app name. A link minted before the current app of that name existed now never
  resolves, and it no longer appears in the new owner's list (along with the old
  creator's identity).
- **Ownerless apps claimable by name**: an app with no recorded owner could be
  redeployed by any authenticated user. The redeploy ownership check is now
  strict, matching `GET`. Admins can still redeploy such apps.
- **Rollback and share-link management bypassed the authorization seam**:
  `Rollback` and the share-link create/list/revoke calls only asked the
  Authorizer for `app.get`. They now also check `app.rollback` and `app.share`,
  so a read-only grant can no longer change what an app serves or mint public
  links.
- **Deleted fast-lane apps kept serving**: the workerd worker lives outside
  Kubernetes, so nothing removed it on delete. Fast-lane apps now carry a
  `vibed.dev/fastlane-worker` finalizer that unloads the worker before the CR
  goes away. vibed-router also drops an app's route as soon as its deletion
  starts.
- Dependencies: `go-jose/v4` 4.1.6, `kin-openapi` 0.149.0, `klauspost/compress`
  1.18.7, OpenTelemetry 1.47.0, plus npm lockfile fixes in `web/` and `docs/`.
  `docs/` overrides `tinypool` to `>=2.1.2`.

### Changed
- `values-production.yaml` no longer pins the server image to `v0.4.2`, a tag
  three releases old and in a format the pipeline doesn't publish. Every image
  now defaults to the chart's `appVersion`. Release builds now also publish the
  `vibed-egress-authz` and `vibed-egress-proxy` images that the production
  values' `egressControl` needs.
- `agentAuth.require` now defaults to `true`, so the agent's control API fails
  closed if no token is configured. With `agentAuth.autoGenerate` (the default)
  a token is always present. If you manage the Secret yourself, create it in both
  namespaces, or set `agentAuth.require=false`.
- Warm-pool pods gain a `stage-agent-token` init container and two volumes. A
  bring-your-own runner image must have `vibed-agent` on its `PATH`, as it
  already does for the entrypoint.

## v0.6.0 — 2026-08-16

A platform performance pass and the consolidation of the API onto `/v1`. It
trims per-request work across the hot paths — auth, controller, deploy, router,
egress, and the state stores — and firms up a stable, observable `/v1` surface
with pagination and deploy-latency metrics.

**Breaking**: now that the `/v1` deploy path fully covers the artifact
lifecycle, the legacy orchestrator and its `/api/artifacts*` REST surface are
removed, along with a few legacy-only capabilities; ~4k lines of legacy code
(the orchestrator plus the deployer, environment, and source-storage packages)
are deleted. The migration guide (`docs/docs/migrating-to-v0.6.md`) maps every
removed route and MCP tool to its `/v1` equivalent.

### Security
This release closes eight reported vulnerabilities (2 critical, 6 high).

- **App takeover via deploy-by-name (critical)**: `POST /v1/deploy` with a name
  another user already owns silently redeployed *their* app — replacing its
  source and serving attacker code on the victim's URL. A redeploy now requires
  the caller to own the app (or be an admin), and the authorization request
  carries the app's real owner instead of describing every request as
  self-owned, which had blinded ownership-aware authorizers to the attempt.
- **Control-API token leaked into user code (critical)**: the in-sandbox agent
  copied its whole environment — including `VIBED_AGENT_TOKEN`, the bearer for
  its own control API — into the untrusted user process. Since that token is
  issued per template rather than per app, a deployed app could call `/inject`
  on itself and on other reachable sandboxes: cross-sandbox code execution. The
  agent's own `VIBED_`-prefixed variables are now stripped; a deploy's explicit
  env is applied afterwards, so intentional overrides still work.
- **Stale runner images (high)**: the chart's warm-pool defaults were pinned by
  hand to `0.4.4` and had lagged two releases, shipping sandbox agents that
  predate the v0.5.1 fetch/extract hardening. Image refs may now be untagged
  and the chart appends its own `appVersion`, so runners can never silently
  drift from the release again.
- **Source blobs are no longer guessable (high)**: a version's source key was
  derived purely from the app name and version (`shop.v1`), and the blob
  endpoint authenticates callers but cannot authorize them per app — the
  in-sandbox agent fetches with one shared token, so there is no per-user
  identity to check. Any authenticated client could therefore guess another
  user's key and download their source. Keys now carry 128 bits of entropy
  (`shop.v1.<32 hex>`), making the reference a capability: holding it is the
  authorization. Directory listing was already blocked, so keys cannot be
  enumerated.

  **Upgrade note**: sources uploaded *before* this release keep their old
  guessable keys. Each app's next deploy mints a fresh random key, but the
  previous blob stays on disk until version retention (20 deploys) evicts it.
  To close the window immediately, delete the legacy `<name>.v<N>.tar.gz`
  objects from the blob store after upgrading — this forfeits rollback to those
  specific versions, which is usually the right trade.

- **Share links outliving their app (high)**: links resolve their target by app
  *name* at request time and were not revoked on delete, so a link kept working
  and re-bound to whatever app next took that name — publishing another user's
  app to everyone holding the old URL. Deleting an app now revokes its links.
- **Caddy admin API reachable cluster-wide (high)**: Caddy's `:2019` management
  API — which can repoint any app's hostname at an arbitrary upstream — is
  published on a Service and was reachable by any pod, including user
  sandboxes. A NetworkPolicy now restricts it to vibed-router (with
  `networkPolicy.enabled`), leaving the HTTP/HTTPS data plane open.
- **Over-broad server ClusterRole (high)**: it granted cluster-wide `get`/`list`
  on **all Secrets**, plus write verbs on Deployments and Jobs, none of which
  any code path used (the Deployment target and Job builder were removed in
  v0.6.0 and v0.4.1). All three grants are gone.
- **CI publish token exposed to pull-request code (high)**: both `ci.yaml` and
  `runner-images.yaml` granted `packages: write` at workflow level, so jobs
  building and testing PR-submitted code — including `docker build`, which runs
  arbitrary `RUN` steps — held a token that could push to GHCR. The permission
  is now scoped to the publish jobs, which never run on a pull request.

### Added
- **Deploy failures explain themselves**: `GET /v1/apps/{id}` now returns
  `reason` and `message` from the app's Ready condition, the MCP
  `deploy_artifact` result carries the same on a `failed` status, and
  `get_artifact_status` fills `error`. A deploy that fails before it gets a pod
  (e.g. no warm pool for the required template) produces **no logs at all**, so
  previously an agent saw a bare "failed", found no logs, and retried a
  permanent failure indefinitely. The dashboard shows the explanation next to
  the failed app's status badge.
- **`/v1/apps` pagination**: `GET /v1/apps` accepts optional `?limit=` and
  `?offset=` and returns `{items, total}`; with no params it returns all apps
  unchanged (`total` is the post-authorization-filter count).
- **Deploy-latency metric**: a Prometheus histogram
  `vibed_deploy_duration_seconds`, recorded on the live (`/v1`) deploy path with
  `{status, target}` labels (`target` = template name; buckets 1/2/5/10/30/60s).
- **SSE lifecycle events for live deploys**: `/v1` deploys now publish
  `artifact.status_changed` / `artifact.deleted` onto the dashboard event bus,
  so the UI no longer has to poll for status.
- **`auth.identityCacheTTL`** (Go duration, default `30s`, `0` disables): caps
  how long a resolved user identity (role / status / department) is cached.
- **`/v1` share links**: `POST /v1/apps/{id}/share-links` (create) and
  `GET /v1/apps/{id}/share-links` (list) move public share-link management onto
  the `/v1` surface. The public resolve (`GET /api/share/{token}`) and revoke
  (`DELETE /api/share-links/{token}`) routes are unchanged.
- **Additive extension points**: optional `authz.ListScoper` and
  `authz.BatchAuthorizer` interfaces (the `Authorizer` seam itself is unchanged)
  and a streaming `policy.Input.SourceOpener` accessor (the `Source []byte`
  field is retained).

### Changed
- **JS and Python deploy out of the box on Kind**: the dev overlay
  (`values-kind.yaml`) now enables the `node-24` and `python-313` warm pools
  alongside `static-nginx`, and `make install-vibed` builds and loads their
  runner images. Previously only static apps worked; a Node or Python deploy
  failed with `TemplateMissing` until you ran `make enable-node-pool`. The
  general lane needs no Kata/nested virt here (`runtime.defaultClass` is empty,
  so its pods schedule normally). `go-123` and `base-al2023` stay opt-in.
- **Dashboard navigation moved to a top bar**, replacing the left sidebar; the
  shell now carries the org, theme toggle and profile menu inline.
- **Static API keys are resolved once at startup** (`file:` / `env:` secrets):
  rotating a key file or env var now requires a restart, rather than being
  re-read on every request.
- **Request identity is resolved once per request**, bounded by
  `auth.identityCacheTTL`: per-request user-store queries drop from 2–5 to ~1,
  and a suspension or role change propagates within the TTL on a warm cache
  (`0` = immediate, as before).
- **MCP lifecycle tools now act on live apps**: `list_versions`,
  `rollback_artifact`, `get_artifact_logs`, and the share-link tools operate on
  warm-pool (live) apps.
- **SQLite state store**: the connection pool is now bounded and per-connection
  pragmas (including `busy_timeout`) are applied via the DSN, so they take on
  every pooled connection.
- **Controller**: the informer cache is scoped to vibeD-managed objects,
  injection runs asynchronously so reconcile workers are never parked, and
  readiness is detected via a watch instead of polling every 250ms.
- **Deploy path**: streams the source end-to-end at constant memory when no
  policy gate is registered, and in-sandbox source adoption is now a rename
  rather than a copy.
- **Router** skips Caddy updates when no routing-relevant field changed.
- **Egress authz** uses an indexed pod-IP lookup for the per-request check.
- **Garbage collection is now a `VibedApp`-CR-keyed `SandboxClaim`-orphan
  backstop only.** Live resources are owner-referenced to their `VibedApp` and
  cascade-deleted by Kubernetes, so in the normal case there is nothing to
  collect. The GC only reaps a `SandboxClaim` whose owning `VibedApp` is gone
  and whose owner-ref cascade did not fire, once the claim is older than
  `gc.maxAge` — releasing the stranded warm-pool pod back to the pool.
  `gc.enabled`, `gc.interval`, `gc.maxAge`, and `gc.dryRun` are unchanged.

### Removed
- **The legacy orchestrator and its `/api/artifacts*` REST surface.** The
  artifact lifecycle now lives entirely under `/v1/apps`; the migration guide
  (`docs/docs/migrating-to-v0.6.md`) maps every removed route to its `/v1`
  equivalent. Still current: `/api/share/`, `/api/events` (SSE), and the admin
  `/api/users`, `/api/departments`, `/api/whoami` routes.
- **`/api/targets` and the `list_deployment_targets` MCP tool.** The
  deployment-target/backend model they exposed is superseded by lanes and
  templates.
- **User-grant sharing**: the `share_artifact` / `unshare_artifact` MCP tools and
  the `/api/artifacts/{id}/share` and `/api/artifacts/{id}/unshare` endpoints.
  Public share links (create/list on `/v1/apps/{id}/share-links`) replace it.

### Fixed
- **Deploy request bodies are bounded before parsing**: `POST /v1/deploy` now
  wraps the body in `http.MaxBytesReader` and answers 413. Multipart parsing
  spools any part over 8 MB to a temp file with no total cap, and the 50 MB
  tarball limit was enforced only *after* the whole body had been written to
  disk — so an oversized request could fill the node's disk.
- **Runner-agent client no longer leaks sockets**: it built a fresh
  `http.Transport` per call while every call site constructs a client per call
  (readiness probe, source injection, warm-pool validation). Each connection
  was parked in a private pool with no `IdleConnTimeout` (zero = never expire)
  that nothing could drain, leaking sockets and reader goroutines for the
  controller's lifetime. One shared transport now serves all clients, so
  keep-alives work as intended.
- **In-sandbox agent can no longer deadlock its control API**: the wait after
  SIGKILL is now bounded. `cmd.Wait()` returns only once the log-pipe copy sees
  EOF, which needs every write end closed — including one inherited by a
  descendant that escaped the process group. The unbounded wait held the
  agent's mutex forever and wedged inject/status/logs/stop.
- **MCP tools were broken for warm-pool apps**: `list_versions`,
  `rollback_artifact`, `get_artifact_logs`, and the share-link tools only saw
  legacy-orchestrator artifacts and missed live apps.
- **Live deploys emitted no SSE events**, so the dashboard could only track
  their status by polling.
- **Runner agent**: caller context deadlines now govern agent calls (no
  truncated timeouts), and response bodies are drained so connections are
  reused rather than discarded.
- **SQLite per-connection pragmas** were previously applied to only one pooled
  connection; they now apply to every connection via the DSN.
- **API-key user provisioning** retries until it durably succeeds, instead of
  failing to persist and leaving the API-key user missing.
- **Event bridge** reconciles its state on reconnect and publishes display
  status, so status is not lost across a dropped connection.
- **Source classifier** no longer misclassifies uploads because of macOS archive
  cruft (`__MACOSX/` entries and `._*` AppleDouble files).

## v0.5.2 — 2026-07-19

A hardening and team-visibility release. It closes the entire sev-labeled issue
backlog — performance, correctness, and security fixes across the deploy path,
controller, quota, rate limiting, and the state stores — adds a pluggable
authorizer for team-scoped app visibility and SCIM-ready public routes, and
rolls up the security patch that was staged as v0.5.1 (never tagged).

### Added
- **Authorizer seam + team visibility**: a per-action `RegisterAuthorizer` seam
  and an authorizer-scoped app List, so a viewer can see the team's apps rather
  than only their own; plus an authenticated HTTP-route seam. (#113, #21)
- **SCIM-ready public HTTP routes** and OIDC provisioning hardening toward SAML
  parity. (#116, #17)
- **Rate limiting now covers `/v1/*`** (including the deploy path) with a
  separate, stricter per-client budget for mutating verbs
  (`rateLimit.writeRequestsPerSecond` / `rateLimit.writeBurst`); it also warns at
  startup when disabled on a network transport. (#50)
- **Global log-stream cap** `limits.maxConcurrentLogStreamsGlobal` alongside the
  per-user cap. (#81)
- **List pagination** (`?limit=&offset=`) for the users, departments, and
  share-link APIs. (#80)

### Changed
- Helm chart `version` / `appVersion` → **0.5.2**.
- Auth-disabled mode treats every request as admin, so vibeD now **refuses to
  start with auth disabled on a non-loopback bind** unless `auth.devInsecure:
  true` is set (the chart's no-auth path sets it automatically). (#55)
- `limits.maxConcurrentLogStreamsPerUser` `<=0` now falls back to a safe default
  instead of meaning unlimited. (#81)
- Quota counts against the exact `spec.owner`, not a lossy sanitized label, so
  colliding identities no longer share a quota bucket. (#66)

### Fixed
- **HTTP 502 on warm-pool adoption**: the per-app Service selected the
  `agents.x-k8s.io/claim-uid` label that agent-sandbox v0.5 filters off the
  adopted pod; it now selects `sandbox-name-hash`. (#42)
- **Dashboard login form** never appeared behind an HTTP/2 gateway (blank
  `Response.statusText`); the client now branches on the numeric 401. (#41)
- Quota List-then-Create overshoot under concurrent deploys, closed with an
  in-process reservation ledger. (#75)
- The app List and the log-stream pod lookup no longer scan the whole namespace
  (owner-label pre-filter + a `status.podIP` field selector). (#74, #77)

### Performance
- O(1) circular log ring buffer, replacing an O(capacity)-per-line shift. (#79)
- Bounded-sample rate-limiter eviction, replacing an O(n) scan under the write
  lock. (#62)
- Controller uses capped exponential backoff for transitional requeues instead
  of a flat 2s hot-poll. (#70)
- GC paginates its list sweeps and deletes with bounded concurrency. (#76)
- Deploy hot path hashes the source during the read pass (one fewer full pass
  over the up-to-50MB tarball). (#73)
- SQLite: `created_at` and partial `api_key_hash` indexes, plus an indexed
  `shared_with` join table replacing a `LIKE` full-table scan. (#80)
- ConfigMap store: lock-free reads and optimistic-concurrency writes (no
  process-wide lock held across API I/O), plus a pre-write size guard that fails
  with an actionable error instead of bricking at etcd's ~1MB ceiling. (#71, #72)

### Security
- Rolls up the **v0.5.1 security patch**: dependency bumps closing all
  critical/high advisories (`golang.org/x/crypto`, `x/net`, the npm docs chain,
  …), CodeQL-flagged hardening (bounded audit allocation, workerd path
  containment, source-fetch fail-closed), and least-privilege GitHub Actions
  permissions. (#110)
- The no-auth startup guard (#55) and stricter deploy-path rate limiting (#50)
  reduce accidental exposure of an unauthenticated control plane.

### Docs
- Config reference documents `rateLimit.writeRequestsPerSecond` / `writeBurst`,
  `limits.maxConcurrentLogStreamsGlobal`, and `auth.devInsecure`; corrects the
  per-user log-stream `<=0` semantics; and notes the ConfigMap backend's ~1MB
  scale bound (use `sqlite` at scale).
- Authentication guide documents the no-auth non-loopback-bind guard.

## v0.5.0 — 2026-07-09

The `/v1` app data plane reaches parity with the dashboard — version history &
rollback, live logs, deploy/MCP metrics, and public share links — alongside
source-fetch hardening and an install-docs overhaul.

### Added
- **Version history & rollback** for `/v1` apps: every deploy snapshots its
  source under a monotonic version; `GET /v1/apps/{id}/versions` lists the
  history and `POST /v1/apps/{id}/rollback` redeploys a prior version (retained
  up to a fixed cap). (#99)
- **Live log streaming** on `/v1`: `GET /v1/apps/{id}/logs` returns a snapshot
  by default and streams with `?follow=true`; the dashboard tails it. (#98)
- **Deploy & MCP metrics**: Prometheus `deploys_total`, `artifacts_active`, and
  `tool_calls_total`, powering the dashboard's Deploy Success Rate, Active
  Artifacts, and MCP Tool Usage panels. (#97)
- **Public share links** for `/v1` apps: password-optional, revocable links that
  resolve to an app's URL. (#100)
- **Warm-pool make targets** `enable-go-pool` and `enable-base-pool` for the
  `go-123` / `base-al2023` templates. (#96)

### Security
- **Source-fetch hardening** in the runner agent: an SSRF dial guard (blocks
  link-local / loopback / cloud-metadata addresses, including the IPv6 IMDS) and
  decompression-bomb caps that count bytes *written* against a shared budget, so
  PAX sparse-file entries can't slip past. (#94)

### Changed
- Helm chart gains a `warmPoolsEnabled` master switch so a first `helm install`
  succeeds before the agent-sandbox **extensions** CRDs are present — set it
  `false`, then flip it on `helm upgrade`. Chart `version`/`appVersion` → 0.5.0.
  (#95)
- The dashboard profile menu now auto-closes on mouse-leave. (#96)

### Docs
- Installation guide split into a dev path (`make dev`, no S3) and a production
  path, with agent-sandbox core-vs-extensions + version guidance and the
  CRD-ordering fix; **Local Development** moved first in the nav. (#95)
- Goose MCP extension setup; a **manual test runbook** (runtimes × configs); and
  the `/v1` versions/rollback endpoints plus log `?follow` documented in the
  HTTP API reference. (#96, #101)

### Upgrading
- **Backward-compatible.** The public Go surface (`pkg/api`, `pkg/plugin`,
  `pkg/server`) is unchanged and the new `/v1` endpoints are additive — no code
  or config migration. A `helm upgrade` picks up the 0.5.0 images.
- Installing onto a cluster **without** the agent-sandbox extensions CRDs? Use
  `--set warmPoolsEnabled=false`, then enable pools once the CRDs are present.

## v0.4.5 — 2026-07-07
- Config validator now consults the plugin registry (#92): out-of-tree store
  backends / auth modes registered via `pkg/plugin` validate correctly,
  completing the plugin extension surface.
- Documentation website refresh (#93).

## v0.4.4 — 2026-07-06 (security release)
- Egress SSRF / DNS-rebind hardening (metadata endpoint blocked by resolved IP;
  IPv6 NetworkPolicy ranges); static-API-key suspension enforcement via a
  canonical user ID; fail-closed artifact ownership when auth is enabled; plus a
  batch of smaller security and performance fixes.
  (#46, #57, #60, #59, #48, #63, #49, #54, #58, #53, #65, #64, #68, #69, #67, #78)
- **Note:** #48 changes the static-key ownership identity to `apikey-<name>` —
  see `docs/configuration/authentication.md` before upgrading.

_Earlier releases (v0.4.3 and before) are recorded in their git tags._

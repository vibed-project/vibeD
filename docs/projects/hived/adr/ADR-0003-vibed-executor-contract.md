# ADR-0003: vibeD executor contract

## Status
Draft. The Cell contract below is built by the `local-docker` Executor since
M1 (v0.3.0), and by the vibeD Executor since M2 (hiveD v0.5.0). The vibeD
Executor runs each Cell as a vibeD job (VibedJob, vibeD's ADR-0002), which
vibeD added after v0.8.0 to meet the needs listed under "What hiveD needs
from vibeD"; vibeD v0.9.0 is the first vibeD release with them. Rewritten in
M2 twice: first to list what vibeD lacked, then, once vibeD had it, to
describe the Executor as built ("The vibeD Executor (M2)"). The first version of this ADR, written in M0 before anything was
built, described a Cell layout (`/drone`, `/app`, `/run.json`) and environment
variables that M1 replaced; see "Update: what M1 changed" at the end.

## Context

hiveD stays independent of vibeD through the `Executor` interface
(`internal/executor`, `docs/PROJECT.md` section 7), but vibeD is meant to be
the default, best-supported Executor: it provisions a Cell as a Kata and
Firecracker microVM (general lane) or a fast-start sandbox (fast lane).

M1 built the Cell contract against `local-docker`. Before a vibeD Executor can
be written, two things have to be pinned down: what any Executor must provide
for that contract, and which of it vibeD provides. A survey of vibeD v0.7.0
(its `api/openapi.yaml` and controller) found that vibeD runs long-lived HTTP
apps built from source, and that the gaps are larger than the "run to
completion and report the exit" this ADR's earlier roadmap note named:

- It deploys a source tarball or a Git ref, not a prebuilt image, and its
  entrypoint is one string run with `sh -c`.
- It has no run-to-completion kind. The in-pod agent records a process's exit
  code, but nothing reads it, and the API has no exit or OOM field.
- Every Ready app gets an inbound route and URL.
- Logs come from a live pod only, and the app's own stdout goes to the
  agent's 500-line in-memory buffer rather than the container's log.
- Labels are set by vibeD (owner, department, tenant); a client can neither
  set nor select by them.
- `spec.resources` and `spec.ttl` exist in the CRD but no code reads them;
  limits come from Helm values per template.
- Egress control, when an operator turns it on, is an HTTP(S) hostname
  allowlist on ports 80 and 443 through a proxy, and cluster-internal
  addresses are always blocked, so a Cell could not reach the Keeper or
  mindD in the same cluster.
- There is no way to pass a secret into a workload's environment or files.

What vibeD does have and the Executor would use: an OpenAPI 3.0.3 REST API
with bearer tokens, upsert by a client-chosen name, a status endpoint with
phases (Pending, Claiming, Starting, Ready, Suspended, Failed), followed logs
over SSE, the lane override, and warm pools.

## Decision

### The Cell contract, for every Executor

This is what the Keeper asks of an Executor today, as built in M1. A vibeD
Executor must meet it unchanged.

- **One Cell per Run attempt.** `Provision` is keyed by colony, Run, Run UID
  and attempt. It starts at most one Cell per key: a second call returns the
  existing handle with `ErrAlreadyExists`. Leftovers of an interrupted
  `Provision` are replaced.
- **The image carries the Drone.** `CellSpec.Image` is the AgentVersion's
  `spec.runtime.image`, or the Keeper's default (`HIVED_DRONE_IMAGE`), and it
  contains `hived-drone` and whatever the agent needs. `CellSpec.Command`
  overrides the image's entrypoint and arguments when set. Nothing is copied
  into the Cell at start.
- **Bootstrap through the environment, then over RPC.** The Cell's
  environment is the AgentVersion's `spec.runtime.env` plus five variables:
  `HIVED_KEEPER_URL`, `HIVED_BOOTSTRAP_TOKEN`, `HIVED_COLONY`, `HIVED_RUN`
  and `HIVED_ATTEMPT`. The Drone calls `DroneService.Bootstrap` with the
  bootstrap token and receives the Run, the AgentVersion, its identity and
  memory tokens, and the Model Gateway and Tool Broker URLs (ADR-0002,
  ADR-0008). The bootstrap token lives at most 15 minutes and works once per
  attempt. It must never be logged or put in an error.
- **Success comes from the Drone, not the exit.** A Run succeeds or fails
  through `DroneService.Finish`. `Status` reports only whether a Cell is
  incomplete, running or exited, with the exit code and whether it ran out
  of memory. A Cell that exits without `Finish`, or that no longer exists, is
  a lost attempt: the Scheduler starts the next attempt in a new Cell, which
  resumes from the last checkpoint (ADR-0008).
- **Stop and kill.** `Signal` asks for a stop (SIGTERM) or a kill, without
  waiting and without removing the Cell. The Scheduler stops the Cell of a
  lost attempt and keeps it.
- **Logs until `Destroy`.** `Logs` returns the Cell's stdout and stderr, and
  can follow them. They stay readable after the Cell exits, until `Destroy`,
  so `hived logs` can show every attempt of a Run for
  `HIVED_CELL_RETENTION` after it ends.
- **List for orphans.** `List` returns every Cell the Executor manages for
  its hive, with the key it was provisioned with, so that a restarted Keeper
  can find Cells it no longer tracks and destroy them.
- **Network.** A Cell is deny-by-default. It reaches the control plane it was
  configured with (the Keeper's Cell URL and mindD) and nothing else,
  including its host. `CellSpec.EgressAllow` names further destinations; an
  Executor that cannot enforce them refuses the spec. Nothing reaches into a
  Cell: it needs no inbound route. Enforcement is the Executor's, never the
  Drone's (ADR-0001).
- **Resources.** `CellSpec.Resources` limits CPU, memory and process count. A
  zero field means the Executor's default, never unlimited.
- **Refuse, do not ignore.** A spec the Executor cannot meet, in whole or in
  part, is refused with `ErrUnsupported`, and the Run fails with the reason.
  `Capabilities` reports the Executor's name and the network isolation it
  enforces.

### What hiveD needs from vibeD

Each item is written so that it can be lifted into a vibeD feature request.
Filing them in vibeD, and when, is the maintainers' decision.

| # | Need | Why hiveD needs it | vibeD v0.7.0 |
|---|---|---|---|
| V1 | A run-to-completion workload kind: started once, never restarted, never suspended for idleness, kept after it exits until deleted. | A Cell runs one Run attempt and ends. A restart would start a second Drone on the same attempt. | No such kind: apps are long-lived services. |
| V2 | Its exit reported in status: exited or running, the exit code, and whether it was killed for memory. | The Scheduler tells a lost attempt from a running one by it. | Recorded by the in-pod agent, not read; no field in the API. |
| V3 | Deploy from a prebuilt OCI image by reference, digest pinned, with an argv list. | The Drone and the agent ship as an image (`spec.runtime.image`). | Source tarball or Git ref only; entrypoint is a `sh -c` string. |
| V4 | No inbound route for a workload that asks for none. | Nothing calls into a Cell; a route is attack surface. | Every Ready app gets a route and URL. |
| V5 | stdout and stderr of the workload's process, readable and followable while it runs and after it exits, until it is deleted. | `hived logs` and debugging a failed attempt. | Live pod only; the app's stdout stays in the agent's in-memory buffer. |
| V6 | Stop (SIGTERM) and kill, as client calls, without deleting the workload. | Cancel, time limits and lost attempts stop a Cell first and remove it later. | Suspend releases the pod; no client signal. |
| V7 | Client labels at create, and list filtered by them. | `List` finds a hive's Cells after a Keeper restart; names alone do not carry the Run, attempt and UID. | System labels only; list by page. |
| V8 | Create by a client-chosen name that does not change an existing workload of that name: it returns it, or a conflict. | `Provision` starts at most one Cell per attempt, even when retried. | Upsert: an existing name is updated as a new version. |
| V9 | Per-workload CPU, memory and process-count limits, applied. | `CellSpec.Resources`; an agent must not starve its neighbours. | Per template in Helm values; the CRD's `resources` is not read; no process limit. |
| V10 | Egress deny-by-default with an allowlist that can name in-cluster services (the Keeper, mindD) and external hosts, not limited to HTTP on 80 and 443. | A Cell talks to the Keeper and to mindD, over HTTP on their own ports, and to nothing else by default. | Off by default; hostname allowlist through an HTTP(S) proxy on 80 and 443; cluster-internal addresses always blocked. |
| V11 | A secret passed by reference into the workload's environment or a file, never stored in the workload's spec. | The bootstrap token must not sit in a CRD or the API's records. | Not available; egress credentials inject a header only. |
| V12 | A way to discover which of these the server supports, such as a version or capabilities endpoint. | The Executor fails closed at startup (below). | Version only, through the build. |

V1, V2, V3, V7, V8 and V11 are needed for any vibeD Executor at all. V4, V5,
V6, V9 and V10 are needed for it to be more than a development Executor;
without V10 it is not a security boundary, as `local-docker` on Podman is not.

vibeD's jobs, since vibeD v0.9.0, meet all twelve: a VibedJob runs one
Pod with `restartPolicy: Never` and no Service or route (V1, V4), reports
`phase`, `exit_code` and `oom_killed` (V2), runs an image reference with
`command` and `args` (V3), keeps its logs after exit until it is deleted
(V5), stops through `POST /v1/jobs/{id}/stop` (V6), takes labels and lists by
selector (V7), is created idempotently by name with a 409 for a different
spec (V8), takes `resources.cpu` and `resources.memory` (V9), takes
`egress.allowed_services` and `egress.allowed_hosts` (V10) and `secret_env`
(V11), and is described by `GET /v1/capabilities` (V12). Two needs are met
only in part: V6 has no separate kill (below), and V9 has no process-count
limit.

### The vibeD Executor (M2)

`HIVED_EXECUTOR=vibed` runs Cells through `internal/executor/vibed`.

- **Client.** The client is generated by oapi-codegen (`make vibed-client`)
  from a vendored copy of vibeD's `api/openapi.yaml` in `third_party/vibed/`,
  pinned to a vibeD commit and checked against a checksum. Nothing imports a
  vibeD module (ADR-0001's import boundary).
- **Fail closed.** At startup the Executor reads `/v1/capabilities` and
  refuses to start unless jobs are enabled and the features `jobs`,
  `jobs.egress`, `jobs.exit-code`, `jobs.labels`, `jobs.logs-after-exit`,
  `jobs.secret-env` and `jobs.stop` are all there, naming the missing ones.
  It also refuses a vibeD whose job egress is not an allowlist (its
  `networkPolicy` and `egressControl` off), with no setting to accept it:
  unlike `local-docker` on Podman, there is no development case that needs
  it. So `Capabilities` always reports `control-plane-only`. Jobs that run
  without a microVM (no RuntimeClass configured in vibeD) are accepted with a
  warning, because the network boundary holds either way.
- **One job per attempt.** The job name is `hived-` and 24 hex characters of
  a hash of the hive, colony, Run, Run UID and attempt, so a retried
  `Provision` names the same job. vibeD answers a repeated create with 200,
  or 409 when the spec differs (a retry with a new bootstrap token does not
  count, because secret values are not part of the spec); both are
  `ErrAlreadyExists`. The labels `hived.dev/managed`, `hived.dev/hive`,
  `hived.dev/colony`, `hived.dev/run`, `hived.dev/run-uid` and
  `hived.dev/attempt` carry the key, for `List`. A label value is at most 63
  characters, so a name longer than that is refused with `ErrUnsupported`.
  A job of another hive is treated as not there.
- **The bootstrap token by reference.** `HIVED_BOOTSTRAP_TOKEN` goes in
  `secret_env`, which vibeD keeps in a Secret owned by the job and deleted
  with it; the rest of the environment goes in `env`. The token is never in
  the job's spec, and is removed from every error the Executor returns.
- **Network.** Each job's `egress.allowed_services` names the Keeper's and
  mindD's Services, which the Keeper derives from `HIVED_CELL_KEEPER_URL`
  and `HIVED_MIND_ENDPOINT` (each must name a Service as
  `service.namespace`). The vibeD operator must list both in
  `jobs.allowedServices`. The external hosts a Policy granted
  (`CellSpec.EgressAllow`, ADR-0009 "Update: egress") are sent as
  `allowed_hosts`, which vibeD's egress proxy enforces over HTTP(S); none are
  sent otherwise.
- **Lanes.** `Run.spec.executorHint`, else
  `AgentVersion.spec.runtime.executor`, becomes `CellSpec.Lane`. The Drone
  is a Linux binary in a container image, so it needs vibeD's general lane.
  The fast lane runs JavaScript and WebAssembly on workerd and cannot run
  it: `fast` is refused with `ErrUnsupported` rather than quietly moved to
  the general lane, and so is any lane vibeD does not have. `general` or no
  hint runs the job. `local-docker` ignores the lane.
- **Stop and kill.** vibeD has one way to end a job: SIGTERM, then SIGKILL
  after the job's stop grace period, fixed at create
  (`HIVED_VIBED_STOP_GRACE`, default 10s, at most 5m). Both signals use it,
  so a kill can take that long. A job that vibeD ended and whose process then
  exited 0 is reported with exit code 143, so a stopped Cell never looks as
  if it succeeded.
- **Timers.** No `active_deadline` is sent, so a job gets vibeD's
  `jobs.maxActiveDeadline` (24h by default). The Run's own time limit is
  enforced by the Drone and the Keeper (ADR-0008); an operator running Runs
  longer than vibeD's limit must raise it, or those Runs lose their Cell and
  retry.
- **Status.** `Pending` and `Running` are running: a job whose Pod never
  starts is caught by the Scheduler's bootstrap timeout. `Succeeded` and
  `Failed` are exited, with vibeD's exit code, or -1 when the container never
  ran. A job that is gone is `ErrNotFound`, a lost attempt.
- **Logs.** `Logs` reads `/v1/jobs/{id}/logs` (SSE) and turns the events back
  into lines. Before the container starts vibeD answers 409; the Executor
  returns an empty log, or with `Follow` waits until the container starts
  or the job ends.
- **Resources.** `MilliCPU` and `MemoryBytes` become `resources.cpu` and
  `resources.memory`; zero takes vibeD's `jobs.defaultResources`. A process
  limit is refused with `ErrUnsupported`; the Pod's is the kubelet's
  `podPidsLimit`, which the cluster operator sets.
- **Warm pools.** Jobs are not pooled: every Cell is a new Pod. The image,
  the environment and the bootstrap token are always the Cell's own.
- **Tests.** The Executor contract (`internal/executor/executortest`) runs
  in `make test` against an in-memory vibeD, and against a real vibeD on Kind
  with `make test-vibed` (`scripts/vibed-cluster.sh`), which also checks that
  a Cell gets its token and reaches the allowed Service but not the
  Kubernetes API or the internet. The `vibeD` CI workflow runs it on the
  pinned vibeD commit.

## The `local-docker` Executor (M1)

The `Executor` interface lives in `internal/executor`. It adds `List` to the
methods in `docs/PROJECT.md` section 7, so that a restarted Keeper can find
and remove orphaned Cells.

`local-docker` talks to the Docker Engine API over a unix socket:

- **Network.** One internal network per Cell, joined only by the Cell and the
  configured control plane containers. This keeps Cells apart from each
  other, from other containers and from the outside world. It does not by
  itself keep a Cell away from the engine host, because an internal bridge
  normally has a host address. Docker Engine 28 added the `isolated` gateway
  mode, which gives the host none. The Executor checks the engine version and
  every network it creates, and fails closed.
- **Podman.** We found no equivalent option: in testing, a Cell on an
  internal Podman network reached a service on the engine host. Podman, and
  Docker before 28, are accepted only with an explicit allow-host-access
  setting, which is off by default and reported through `Capabilities`.
- **Podman bridge names.** With netavark 1.17.2 we reproduced this: after an
  internal network is removed, a settings file that turns forwarding off for
  its bridge name stays in `/run/sysctl.d/`, and the next ordinary network
  that reuses the name has no outbound access. The Executor therefore gives
  every Cell network its own bridge name and verifies it before anything joins.
  One inert file per Cell stays on the engine host until it restarts.
- **No egress allowlist.** A spec asking for one is rejected, not ignored.
- **Images** must already be present, are started by image ID, and may not
  declare volumes, which would bypass the read-only root filesystem.
- **Bootstrap token.** There is no secret store to resolve a reference from,
  so the token travels in the Cell's environment. This departs from the
  by-reference rule for the vibeD Executor, for this development Executor
  only. It relies on the token being short-lived (at most 15 minutes) and
  single-use, which `DroneService.Bootstrap` enforces per attempt.
- **Limits.** Replacing a control plane container leaves running Cells unable
  to reach the new one. Each Cell uses one network, so the engine's address
  pools bound how many can exist. One process per hive is supported.

## Consequences

- The vibeD Executor needs a vibeD with jobs, vibeD v0.9.0 or later.
  `third_party/vibed/` pins the vibeD commit its client is generated from. `local-docker` stays the development Executor, and it is
  not a security boundary on Podman or on Docker before 28.
- The table above is the interface between the two projects: a change to the
  Cell contract that adds a need adds a row, and is a coordinated cross-repo
  change.
- `Run.spec.executorHint` and `AgentVersion.spec.runtime.executor` are
  consumed as lane hints. The proto needed no change for it.
- Because egress enforcement lives entirely in the Executor, an Executor that
  does not implement it is explicitly not a security boundary. This must be
  documented wherever such an Executor is used beyond local development.

## Alternatives considered

- **Push-based status (the Executor calls back into the Keeper on a state
  change) instead of polling.** Deferred, not rejected: push is lower latency
  but adds a callback endpoint the Keeper must expose and secure. Polling can
  later be supplemented by push without changing `Status`.
- **Bundling secrets into a file in the Cell, or into its spec.** Rejected: a
  spec is exactly the kind of record likely to end up in logs, caches or
  debugging output. By-reference injection keeps secret material out of
  anything that is not the secret store.
- **Running the Drone as a long-lived vibeD app.** Rejected: the Drone would
  need an HTTP port it does not serve, a route nothing calls, and a way to
  tell vibeD it is done; and vibeD's idle handling could suspend a Run
  mid-step. A run-to-completion kind is the honest shape.
- **Building the Cell from source in vibeD.** Rejected: an AgentVersion
  pins an image, which is what makes it immutable and reproducible.

## Update: what M1 changed

The first version of this ADR described a Cell layout of `/drone` (the Drone
binary), `/app` (the agent bundle) and `/run.json` (the frozen Run spec), and
the environment variables `HIVED_RUN_ID`, `HIVED_KEEPER_ADDR`,
`HIVED_IDENTITY_TOKEN_REF`, `HIVED_MODEL_GATEWAY_ADDR`,
`HIVED_TOOL_BROKER_ADDR` and `HIVED_MIND_ADDR`. M1 built neither: the Drone
and the agent ship in one image, the Cell gets the five variables above, and
everything else comes from `DroneService.Bootstrap`, so nothing about a Run
is written into the Cell where a log or a cache could keep it.

## Update: Keeper tokens instead of an API key (vibeD ADR-0003)

vibeD now verifies tokens the Keeper signs (vibeD `auth.hived`, audience
`vibed`), so the Executor can do without a vibeD API key that sees every
app. With `HIVED_VIBED_AUTH=keeper` it creates each Cell's job with a Run
token for that Run and attempt, minted per request, and vibeD owns the job
as the hive and labels it from the token, labels a client cannot set. Every
other call (capabilities, status, logs, stop, delete, list) uses an operator
token for all of the hive's Colonies, because a Cell handle is opaque and
does not name its Run, and because the orphan scan after a restart must see
every Colony. Both are minted for 5 minutes and neither reaches the Cell.
`HIVED_VIBED_AUTH=token`, the default, keeps the static token.


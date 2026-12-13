# ADR-0003: vibeD executor contract

## Status
Draft. Contract only. No code ships against this ADR in M0; the vibeD
Executor implementation is targeted for M2. This ADR exists now so the M0
proto (`Run.spec.executorHint`) doesn't need a breaking change later.

## Context

hiveD stays independent of vibeD through the `Executor` interface (see
`docs/PROJECT.md` §7), but vibeD is the default, best-supported Executor,
the one that provisions a Cell as a Kata + Firecracker microVM (general
lane) or a fast-start sandbox (fast lane). Pinning down what the vibeD
Executor actually hands to a Cell, and what it expects back, needs to
happen before M2's implementation so the Drone (M1) and the vibeD
Executor (M2) are built against the same assumptions from the start.

## Decision

- **Artifact layout delivered into the Cell:**
  - `/drone`: the `hived-drone` binary.
  - `/app`: the agent bundle, containing rendered instructions, tool
    manifests, and (for `runtime.loop: custom`) the user's entrypoint
    code/package.
  - `/run.json`: the frozen Run spec plus the resolved AgentVersion
    snapshot plus a *reference* to the identity token (never the raw
    signing material; see below).
- **Lane hint, not a lane guarantee.** `Run.spec.executorHint` (and the
  AgentVersion's `runtime.lane` hint) map to vibeD's classifier hint
  (`fast` → workerd/static lane, `general` → Kata + Firecracker), but the
  Keeper may override the hint based on policy, and the Executor may
  reject a hint it cannot satisfy. Callers must not assume the hint is
  binding.
- **Env / secret injection.** Secrets are injected **by reference**
  (a `Credential` name the Executor resolves at Cell start against its
  own secret store), never written into `/run.json` in the clear.
  Environment variable naming: `HIVED_RUN_ID`, `HIVED_KEEPER_ADDR`,
  `HIVED_IDENTITY_TOKEN_REF`, `HIVED_MODEL_GATEWAY_ADDR`,
  `HIVED_TOOL_BROKER_ADDR`, `HIVED_MIND_ADDR`. The Drone reads these to
  bootstrap; user code never sees them directly (it talks to the Drone's
  local IPC endpoint instead, per `docs/PROJECT.md` §8).
- **Log and status retrieval.** The Executor exposes `Logs` (streaming)
  and `Status` (poll) per the `Executor` interface in §7. The Keeper polls
  `Status` for terminal-state detection; it does not require the
  Executor to push status changes in M2's first cut, though push (e.g.
  webhook) is not precluded later. A Cell's logs must stay readable after
  it exits, until `Destroy`: the Scheduler stops the Cell of a lost
  attempt and keeps it until the Run is finished (and for the Keeper's
  `HIVED_CELL_RETENTION` after that), so `RunService.Logs` can show every
  attempt. An Executor that cannot keep a stopped Cell must keep its
  logs some other way until `Destroy`.
- **Egress policy.** The Cell is **deny-by-default**. The allowlist the
  Executor enforces is derived from the effective Colony + AgentVersion
  `spec.tools` policy, resolved by the Keeper and passed to `Provision`.
  Enforcement is entirely the Executor's/vibeD's responsibility, **never
  the Drone's** (restates the Keeper/Drone split from ADR-0001; the Drone
  has no egress-enforcement code path, by construction).
- **Timeout semantics.** Three distinct timers: Run-level wall clock
  (`AgentVersion.spec.limits`), per-step timeout (Drone-local), and Cell
  idle timeout (Executor-local, protects against a wedged Drone). Any of
  the three firing kills the Cell and marks `Run.status.phase = Failed`
  or `TimedOut` with a message identifying which timer fired.
- **Warm pool expectations.** The Executor may reuse a warm Cell shell
  (network setup, base filesystem) across Runs for latency, but the
  identity token, `/run.json`, and `/app` must always be freshly injected
  per Run. Nothing Run-specific may be warm-pooled.

## The `local-docker` Executor (M1)

The `Executor` interface lives in `internal/executor`. It adds `List` to the
methods in `docs/PROJECT.md` §7, so that a restarted Keeper can find and
remove orphaned Cells. `Provision` starts at most one Cell per Run attempt.
`Status` reports only whether a Cell is incomplete, running or exited: Run
success comes from `DroneService.Finish`, never from an exit code.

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
  by-reference rule above for this development Executor only. It relies on
  the token being short-lived (at most 15 minutes) and single-use, which
  `DroneService.Bootstrap` enforces per attempt.
- **Limits.** Replacing a control plane container leaves running Cells unable
  to reach the new one. Each Cell uses one network, so the engine's address
  pools bound how many can exist. One process per hive is supported.

## Consequences

- `Run.spec.executor_hint` must exist as a proto field in M0 even though
  no Executor consumes it yet, so M2 doesn't require a `Run` schema
  break.
- Because egress enforcement lives entirely in the Executor, a
  `local-docker` or `process` Executor (M1) that doesn't implement egress
  control is explicitly **not** a security boundary. This must be
  documented wherever those Executors are used for anything beyond local
  dev.
- The env-var contract above becomes the first thing M1's Drone
  bootstrap code and M2's vibeD Executor `Provision` implementation both
  have to agree on; changing it later is a coordinated cross-repo change.

## Alternatives considered

- **Push-based status (Executor calls back into the Keeper on state
  change) instead of poll.** Deferred, not rejected: push is lower
  latency but adds a callback endpoint the Keeper must expose and secure
  before any Executor is even implemented. Polling is simpler to get
  right first; push can be added as an optimization without changing the
  `Executor` interface's `Status` semantics.
- **Bundling secrets directly into `/run.json`.** Rejected: a `run.json`
  is exactly the kind of artifact likely to end up in logs, warm-pool
  caches, or debugging output; by-reference injection keeps raw secret
  material out of anything that isn't the Executor's own secret store.

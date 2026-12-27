---
sidebar_position: 3
title: Architecture
---

# Architecture

import Architecture from './img/architecture.svg';

## System context

<div className="stack-diagram-scroll">
  <Architecture
    className="stack-diagram"
    role="img"
    aria-label="hiveD architecture: the hived CLI, the Keeper and its components, a Cell with its Drone, and the connections to vibeD, mindD, routeD, StewarD, MCP servers, Postgres and model providers"
  />
</div>

An operator drives the Keeper with the `hived` CLI and an operator token:
`apply` and `run` write resources through the API server, and `watch`,
`events` and `logs --follow` stream back. When a Run is created and an
[executor is configured](./quickstart.md#running-cells), the Scheduler asks the Executor for a Cell. That is
`local-docker`, a container on Docker or Podman, or, since v0.5.0, `vibed`,
which runs the Cell as a vibeD job, in a Kata microVM where vibeD has one; it
needs vibeD v0.9.0 or later. The Executor puts a short-lived
bootstrap token into the Cell. The Drone trades it at `DroneService` for the
Run's manifest, its run token and a scoped mindD token, then runs the agent
loop: model calls go to the Model Gateway, tool calls to the Tool Broker, and
both carry the run token. Only the Keeper holds the provider key and contacts
MCP servers. The Drone keeps its checkpoint and transcript in mindD, so a new
Cell can resume a Run. The Scheduler and the Tool Broker append Events to the
Run's log, and the Keeper keeps resources, Events, tool call records and token
usage in Postgres.

Dotted edges are not wired in hiveD but work over standard APIs: the Model
Gateway's provider can be any OpenAI-compatible endpoint, so routeD can sit in
front of an LLM gateway, and StewarD accepts hiveD run tokens for agents a
user has bound to their profile, though nothing in a Cell sends one to it.
Since v0.5.0 the Tool Broker can send it one as a
[Tool credential](./resources.md#tool-credentials). Policy and approvals
(ADR-0009) are enforced in the Keeper since v0.4.0.

The diagram shows v0.5.0. v0.1.0 implemented only the API server and the
Postgres-backed resource store, and accepted any token. The Drone and Tool
Broker wire contracts are defined in `proto/hived/v1alpha1` so that building them does not require a
breaking API change. The Model Gateway has no proto contract: it is plain
OpenAI-compatible HTTP.

v0.2.0 adds the `Executor` interface, the `local-docker` Executor, a
Scheduler, `DroneService`, the [Model Gateway](#model-gateway) and the
[Tool Broker](#tool-broker).
v0.3.0 adds the [Drone](#the-drone), so an agent runs end to end. See
[How a Run is scheduled](#how-a-run-is-scheduled). v0.4.0 adds Policies and
approval gates, and v0.5.0 the vibeD Executor, egress granted by Policy and
the [token contract](./authentication.md).

## The Keeper / Drone split

hiveD is two binaries with one hard line between them.

| | Keeper (`hived-keeper`) | Drone (`hived-drone`) |
|---|---|---|
| Where it runs | Control plane, alongside Postgres | Inside every Cell |
| Owns | Resources, scheduling, identity, policy, budgets, audit | The agent loop, checkpoints, tool and model calls |
| Never does | Executes agent logic | Makes a policy decision |
| Status | Implemented, with the Scheduler since v0.2.0 | Implemented since v0.3.0 |

The reason for the split is that agent code is untrusted. It is arbitrary
user code, often driven by model output, running in a sandbox. If the
component that decides "may this tool be called" also runs that code, then
compromising the code compromises the decision. So the decision lives in a
different process, on a different machine, reachable only over an
authenticated API.

The split is structural, not a runtime check. It is enforced by which binary
the code lives in. A Drone has no code path that evaluates a policy, and the
Keeper has no code path that runs an agent step, so there is nothing to
bypass. See ADR-0001.

## Invariants

These hold across the codebase and should hold across any contribution.

- **Never make policy decisions in the Drone.**
- **Never execute agent logic in the Keeper.**
- **AgentVersion specs are immutable after creation.** Re-applying an
  identical spec is a no-op success. Applying a different spec to an existing
  version is rejected.
- **Events are append-only.** No update, no delete. `EventService` has
  `Append`, `List` and `Watch`, and deliberately no `Apply` and no `Get`.
- **The module stays self-contained.** hiveD imports no sibling
  `github.com/vibed-project/*` module, which includes mindD. Enforced in CI by
  `scripts/check-import-boundary.sh` (`make boundary`).

## Resource model

Every kind except `Event` follows `metadata` / `spec` / `status` conventions
with Kubernetes-like semantics, and no Kubernetes dependency. The Keeper
exposes `Apply`, `Get`, `List` and `Watch` uniformly across all of them.

```text
Colony (hive-scoped)
  |
  +-- Agent                      spec: description
  |     |                        status.current -> an AgentVersion name
  |     +-- AgentVersion         the immutable definition
  |
  +-- Tool                       MCP | BUILTIN | AGENT
  |
  +-- Run                        spec.agentRef -> Agent, spec.version
        |
        +-- Event                append-only, per (colony, run), ordered by seq
```

| Kind | Scope | Mutability |
|---|---|---|
| Colony | Hive | Mutable |
| Agent | Colony | Mutable |
| AgentVersion | Colony | Spec immutable |
| Tool | Colony | Mutable |
| Run | Colony | Only `spec.cancel` mutable, and it cannot be cleared (since v0.2.0); status written by the Scheduler |
| Event | Colony + Run | Append-only |

Relationships are by name. In v0.1.0 they were **not** validated: writes did
not check that the referenced Colony or Agent exists, so a typo created an
orphaned resource. Since v0.2.0 they are: a missing
Colony, Agent or Run is rejected with `FailedPrecondition`. Field-level
detail is in the [resource reference](./resources.md).

## How a Run is scheduled

This is new in v0.2.0, and only happens when the Keeper
has an [executor configured](./quickstart.md#running-cells).

| Phase | What moves it on |
|---|---|
| `PENDING` | The Scheduler picks the AgentVersion, records attempt 1 and creates its Cell. |
| `SCHEDULING` | The Drone calls `Bootstrap`. |
| `RUNNING` | The Drone sends `Heartbeat` and then `Finish`, which ends the Run as `SUCCEEDED` or `FAILED`. |

**Picking the AgentVersion.** `spec.version` on the Run matches a version's
`spec.version`, or its resource name. Without it, the Scheduler takes the
Agent's `status.current`, or the Agent's only version. It does not choose
between several. The choice is recorded in `status.agentVersionRef`.

**Lost Cells.** An attempt is lost when its Cell exits or disappears without
`Finish`, when the Drone has not bootstrapped within 2 minutes, or when it
sends no heartbeat for 1 minute. The Run gets a new attempt, up to 3, and
then fails. If the Executor cannot report on a Cell, that alone loses nothing.

**No two Cells.** The new attempt is recorded first, which locks the old
Cell's tokens out. Its Cell is created only once the Executor has confirmed
that every earlier Cell has stopped. v0.2.0 removes a lost Cell at once. Since
v0.3.0 it is stopped and kept, with its logs for `hived logs`, until the Run
is finished, and for `HIVED_CELL_RETENTION` after that.

**One winner.** Every status write is conditional on the version it was
computed from. If a Drone finishes just as the Scheduler decides its Cell is
lost, exactly one of the two is recorded.

**Cancel and time limits.** A Run with no Drone yet is cancelled at once. A
running Drone gets `CONTROL_SIGNAL_CANCEL` and 30 seconds to exit; a result
it reports first stands. `limits.timeout` counts wall clock time from the
first `Bootstrap`, across all attempts.

**Restarts.** The Scheduler keeps nothing a restart needs. Cells keep running
while the Keeper is down, and the heartbeat and bootstrap timeouts start over
when it returns. A Drone must retry calls that fail while the Keeper is away.

**One replica.** Run one Keeper per hive. Each pass reads every Run, which is
adequate for development and not for large histories.

## Model Gateway

New in v0.2.0. A Drone calls its model at
`POST <modelGatewayUrl>/chat/completions`, with its Run token, as it would call
OpenAI's API. Responses are not streamed. The provider's key stays in the
Keeper (ADR-0006).

**What is allowed.** Only the AgentVersion's `model.name`, only while the
token's attempt is running, and only listed request fields: messages, function
tools, tool choice, sampling settings, output limits, `stop`,
`response_format` and `reasoning_effort`. `model.params` override the Drone's
values. Images must be inline `data:` URLs. Replies sent back as history may
keep provider extras such as `reasoning`; those are removed.

**Budget.** `limits.maxTokens` counts every call of the Run. One call runs at a
time, and each reply is capped at what is left, so a Run can pass its budget
only by the input of its last call. A Drone's own token counts are ignored.

| Status | Code | Meaning |
|---|---|---|
| 403 | `run_token_budget_exhausted` | The budget is spent. Retrying cannot help. |
| 403 | `model_not_allowed` | Not the AgentVersion's model. |
| 403 | `attempt_not_current` or `run_cancelled` | This Drone should stop. |
| 429 | `call_in_progress` | The Run already has a call running. |
| 429 | from the provider | Rate limited by the provider; `Retry-After` is passed on. |
| 400 | `invalid_request` | A field or value that is not allowed; the message names it. |
| 502 | `provider_unavailable` | The provider failed. The Keeper's log says why. |

## Tool Broker

New in v0.2.0. A Drone lists and calls its tools through
`ToolBrokerService` on the Keeper, with its Run token, at
`RunManifest.toolBrokerUrl`. Only the Keeper contacts a tool server (ADR-0007).

**What is allowed.** A Run may call the tools its AgentVersion declares and no
others. A `ToolRef` names an MCP Tool, and `config.tools` lists the tools of
that server to allow, separated by commas. The model sees `<tool>__<name>`.
The Keeper contacts only servers inside a URL in `HIVED_TOOL_ENDPOINTS`, so an
operator cannot point a Tool at an address the Keeper can reach but should not.

**A call is sent at most once.** The Broker records a call before it sends it.
A repeat of a finished call gets the recorded answer. If the connection breaks
after the call was sent, or the Keeper stops, or the time runs out, the call
may have run, and the Broker says so: the outcome is unknown, and the call is
not sent again. A server that answers with a tool error is a normal answer.

| Result | Meaning |
|---|---|
| `isError` with `error: outcome_unknown` | Sent, no answer. It may have run. It will not be sent again. |
| `isError` with `error: tool_unreachable` | Never sent: the server could not be reached. |
| `isError` with `error: tool_rejected` | The server answered the call with a protocol error. |
| `isError` with `error: input_required` | The tool asked for input, which is not supported. |
| `replayed: true` | Served from the record, not sent. |
| `PermissionDenied` | The tool is not declared by the AgentVersion. |
| `Unavailable` | The same call is still running, or a tool server could not be listed. Ask again. |
| `FailedPrecondition` | Not the Run's current attempt, the Run is cancelled, or the server is not allowed. |

Records hold tool arguments and results and are deleted after
`HIVED_TOOL_CALL_RETENTION`.

**Child Runs.** Since v0.3.0, the Keeper serves `spawn_run`, `wait_run` and `AGENT` Tools
itself. An `AGENT` Tool starts a child Run of its Agent; `spawn_run` does the
same for any Agent an `AGENT` Tool of the AgentVersion names. A child is named
from (Run, step, call id), so repeating the call never starts a second one. A
Run may start 8 children, and a child may start none. `wait_run` returns the
child's phase and, when it has ended, its result; it answers within 20 seconds
and is repeated until `done` is true. A Run may wait only on its own children.
A child is not stopped when its parent is. Children carry `parentRunRef` and
the label `hived.io/parent-run`. To offer them, declare `BUILTIN` and `AGENT`
Tools in the AgentVersion; see [Tool](./resources.md#tool).

## The Drone

New in v0.3.0. `hived-drone` is the runtime inside a Cell (ADR-0008).
It reads its Run from the Keeper with the bootstrap token, then loops: ask the
model through the Model Gateway, run the tool calls through the Tool Broker,
add the results to the transcript, ask again. A reply with no tool calls is the Run's output, and
the Drone reports it with `Finish`.

It keeps no state of its own. The whole transcript is one checkpoint in mindD,
saved after every model reply and every round of tool results, and every message
is also appended to the Run's episodic memory. The reply is saved before its
tools run, so a Cell that dies during a tool is replaced by one that finds the
calls with no answer and repeats them with the same ids; the Broker answers a
call it already ran from its record. A Cell that was replaced but is still
running cannot overwrite the checkpoint, and stops.

A Keeper without mindD sends a manifest with no memory. The Drone then keeps
nothing: the Run runs to its end, but a replacement Cell starts it again from
the beginning, asks the model afresh and may run its tools a second time.

The Drone repeats a `wait_run` call while the child is not done, so the model
does not spend steps on polling. It retries every Keeper call while the Keeper
is away. On cancel, or when it finds it has been replaced, it exits without
`Finish`. It stops a Run that reaches `limits.max_steps` (100 if unset) or
`limits.timeout`. It makes no policy decisions.

The image is `ghcr.io/vibed-project/hived-drone`, built from `Dockerfile.drone`.

## Policy

New in v0.4.0. Policies (ADR-0009) are evaluated only in the
Keeper, at the points every request already passes through:

- The **Scheduler** resolves the Policies that govern a Run when it first
  schedules it: its Colony's, its AgentVersion's and, for a child, its
  parent's. It stores a copy in `status.policy` and fails the Run if a Policy
  denies its model, a limit is over a ceiling, or a named Policy is missing.
- The **Tool Broker** leaves denied tools out of the list a Run gets and
  refuses a call to one, and caps child Runs at the Policies' `maxChildren`.
- The **Model Gateway** refuses a denied model and enforces the effective
  `maxTokens`.
- **Bootstrap** gives the Drone the effective `maxSteps` and `timeout`, which
  it already enforces. The Drone itself decides nothing.

Every check reads the copy stored with the Run, so a Policy changed later
reaches only Runs scheduled after the change. Each refusal is a
`PolicyDenied` Event. See [Policy](./resources.md#policy).

**Approval gates.** A call an approval rule matches is held by the Tool
Broker: recorded with its arguments, not sent, and an Approval is created.
The Broker answers the Drone that the call is pending; the Drone asks again
with the same call id, as it would retry any call, and the Run is
`WAITING_FOR_APPROVAL`. An operator decides with `hived approve`. On approval
the Broker sends the held call at the next ask; on denial or expiry it answers
with an error the model sees. The Scheduler expires Approvals past their
deadline and those of a Run that ends. Nothing waits in an open request, so a
lost Cell or a restarted Keeper changes nothing: the next ask finds the call
where it was. See [Approval gates](./resources.md#approval-gates).

## How the store works

`internal/store` is one generic implementation shared by every kind, not one
table per kind.

**Shared tables.** All spec/status kinds live in a single `resources` table
keyed by `UNIQUE (kind, colony, name)`, with `spec` and `status` held as
`jsonb`. The store never interprets their contents beyond structural
comparison; the `api` package owns protobuf marshalling. Events live in a
separate append-only `events` table with `UNIQUE (colony, run, seq)`.

**Generation versus resource version.** `generation` increments only when the
spec changes, so a status-only write leaves it alone and
`status.observedGeneration` is meaningful once controllers exist.
`resourceVersion` increments on every write and is both the watch cursor and
the optimistic-concurrency token.

**Optimistic concurrency.** `Apply` takes an optional `ifResourceVersion`. If
it is set and does not match the stored value, the write is rejected with
`CodeAborted`. Since v0.2.0, `0` means the resource
must not exist yet, and any other value never creates it; an identical
re-apply of an existing AgentVersion succeeds whatever the value. Status writes
inside the Keeper have no unconditional form: each names the version it was
computed from, so a writer working from old data is refused instead of
overwriting a newer status. `Apply` sets status only when it creates a
resource.

**No-op applies stay no-ops.** Only a real change to spec, labels or
annotations advances `resourceVersion`. Re-applying an identical manifest does
not wake every watcher, which otherwise turns a controller that reconciles on
its own watch into a self-sustaining loop.

**A transactional resource_version counter.** `resourceVersion` comes from a
single-row counter updated inside the writing transaction, not from a Postgres
sequence. Sequences are deliberately non-transactional: `nextval()` takes
effect immediately and never rolls back, so version order need not match
commit order. Writer A could take version 878 and commit slowly while writer B
takes 879 and commits first; a watcher polling in between would deliver 879,
advance its cursor past 878, and lose that row permanently. With a counter,
`UPDATE ... RETURNING` holds the row lock until commit, so a transaction
cannot obtain version N+1 until the holder of N has committed. The trade-off
is that all version allocation serializes on one row, which is sub-millisecond
and far above what a control plane needs.

**Event sequencing.** `seq` is assigned under a transaction-scoped advisory
lock keyed on `(colony, run)`, so concurrent appends to the same Run do not
collide on the unique constraint. Appends to different Runs never contend.

**Pagination.** `List` uses an opaque keyset page token over `(colony, name)`,
because name is unique only per `(kind, colony)`. Page size is clamped to
1000.

**Watch is polling.** The Postgres watch implementation polls at 250ms and
emits a `BOOKMARK` every 30 seconds so an idle watcher can still checkpoint
its cursor. Postgres `LISTEN`/`NOTIFY` is a planned replacement behind the
same since-cursor contract; callers will not need to change. There are real
rough edges today: `Watch` ignores `labelSelector` (`List` honours it), holds
a pool connection while delivering, and swallows query errors while continuing
to emit bookmarks, so a watcher cannot distinguish "idle" from "database
down".

**List then Watch.** A `List` response carries
`listMeta.resourceVersion`, the highest version observed in that response. A
client that then calls `Watch(sinceResourceVersion = that value)` sees every
subsequent change exactly once, with no gap and no duplicate.

## API surface

The Keeper serves connect-go on one port, which gives gRPC, gRPC-Web and
HTTP/JSON from the same handlers. `proto/hived/v1alpha1` is the source of
truth and `gen/` is generated and checked in; CI fails on drift, and nothing
under `gen/` is ever hand-edited.

One server interceptor covers every service: it authenticates, authorizes,
recovers panics as `CodeInternal`, logs, and records the
`hived_keeper_rpc_total` metric. v0.1.0 accepted any token. Since v0.2.0
the Keeper verifies PASETO tokens, and every RPC
needs an explicit authorization rule (`internal/api/authz.go`), which also
confines Cell tokens to their own Run (ADR-0002). Colony scoping is a second,
separate check in `internal/api/scope.go`: a colony-bound principal is
confined to its Colony, and an unscoped one, such as a hive-wide operator,
must name a colony explicitly. `/healthz`, `/readyz` and the public key set
at `/.well-known/hived-keys.json` are on the API port without
authentication; `/metrics` is on a separate port so scraping never shares a
listener with application traffic.

## Relationship to vibeD, mindD, routeD and StewarD

hiveD, vibeD and mindD are three repositories with hard API contracts, not one
system in three directories.

- **vibeD** provisions Cells. It is the default Executor and the best-supported
  one, but it reaches hiveD only through the `Executor` interface
  (`Capabilities`, `Provision`, `Status`, `Signal`, `Logs`, `Destroy`).
  ADR-0003 fixes the Cell contract every Executor meets: one Cell per Run
  attempt, an image that carries the Drone, five `HIVED_*` environment
  variables the Drone bootstraps from, success reported by the Drone and not
  by the exit code, logs kept until the Cell is destroyed, and
  deny-by-default egress enforced by the Executor and never by the Drone. It
  also lists what hiveD needs from vibeD (V1 to V12), such as a
  run-to-completion workload that reports its exit, deploys from an image,
  and takes secrets by reference. vibeD's jobs, since vibeD v0.9.0,
  have all of them, and hiveD's vibeD Executor (since v0.5.0) uses them: one job
  per attempt, the bootstrap token as a job secret, and egress only to the
  Keeper's and mindD's Services and to the external hosts a Policy grants.
- **mindD** holds durable memory: `kv` for working state and checkpoints,
  `episodic` for the transcript and tool-call log, `semantic` for retrieval,
  `artifact` for large outputs, `lease` for coordination between sibling Runs.
  ADR-0004 records the mapping. mindD scopes tokens by tenant (the Colony)
  and predeclared namespaces; since v0.5.0, the Keeper also confines each
  Run's token to its own `run/<uid>/` keys and transcript session with
  mindD's `key_prefixes` claim. A mindD that enforces it, mindD v0.4.0 or
  later, keeps sibling Runs out of each other's memory. Against mindD v0.3.0
  the prefix is only a naming convention, and a leaked Run token can reach
  sibling Runs' memory within the same Colony.

Two more projects of the stack fit around hiveD without code in this
repository:

- **routeD** decides which model serves a request and hands it to an LLM
  gateway. The Model Gateway calls any OpenAI-compatible endpoint
  (`HIVED_MODEL_BASE_URL`), so it can point at a gateway with routeD in front.
  Nothing in hiveD is specific to routeD.
- **StewarD** keeps a user's profile for agents. A shared StewarD can trust a
  hive's public key and accept its run tokens for agents a user has bound
  (StewarD ADR-0015). hiveD does not send the run token anywhere but the
  Keeper yet, so an agent cannot use this today.

**hiveD never imports a sibling module directly.** Integration goes through an
interface that hiveD defines plus a generated or hand-written client, so
hiveD's security posture does not implicitly depend on a sibling repository's
internals. `scripts/check-import-boundary.sh` enforces this in CI. This also
means hiveD's dependency surface toward vibeD and mindD is something hiveD
controls, rather than whatever those repos happen to expose.

Neither integration shipped in v0.1.0, which also contained no Executor.
Since v0.2.0, the Keeper can give Drones access to mindD through a client generated
from mindD's vendored API. mindD separates Colonies when configured to, but
**not the Runs within a Colony** (ADR-0004). The vibeD integration is not
built.

## Repository layout

```text
cmd/keeper/            hived-keeper binary: serve | migrate | key | token | version
cmd/hived/             hived CLI (Cobra)
cmd/drone/             hived-drone binary, the runtime inside a Cell
internal/store/        Postgres resource store: apply/get/list/watch, migrations
internal/api/          Keeper API handlers (connect-go), one file per kind
internal/identity/     PASETO issuance and verification
internal/scheduler/    drives Runs: Cells, attempts, cancel, timeouts
internal/executor/     Executor interface, contract tests, fake, local-docker and vibed
internal/runs/         Run status reads and version-conditional writes
internal/events/       the Events the Keeper appends
internal/gateway/      Model Gateway: request checks, budget, providers
internal/broker/       Tool Broker: allowlist, call records, MCP client
internal/drone/        the Drone: agent loop, checkpoint and resume
internal/memory/       mindD client, a Run's memory layout and token grant
internal/config/       env-driven Keeper config
internal/obs/          slog + Prometheus wiring
internal/version/      ldflags-injected build info
proto/hived/v1alpha1/  resource + service definitions, source of truth
gen/                   generated Go code from proto/, never hand-edited
third_party/mindd/     mindD's kv and episodic protos, vendored unmodified
scripts/               import boundary check, containerized toolchain wrappers
deploy/compose/        local dev docker-compose stack
examples/hello-agent/  the smallest complete Agent
docs/adr/              architecture decision records
```

## Architecture decision records

Nine ADRs exist, all in Draft status, which means the contracts they describe
may still change.

| # | Title |
|---|---|
| 0001 | Scope and principles |
| 0002 | Identity and capability tokens (PASETO v4.public, Keeper as sole issuer) |
| 0003 | vibeD executor contract |
| 0004 | mindD memory usage |
| 0005 | Event schema |
| 0006 | Model Gateway |
| 0007 | Tool Broker |
| 0008 | Drone loop, checkpoint and resume |
| 0009 | Policy language v1 (contract only, M2) |

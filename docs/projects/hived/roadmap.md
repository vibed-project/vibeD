---
sidebar_position: 6
title: Roadmap and known limitations
---

# Roadmap and known limitations

hiveD is pre-1.0 and pre-alpha. The API surface under `proto/hived/v1alpha1`
may still change between minor versions, and all ADRs are Draft.

Work is organized into milestones. M0 (foundations) is complete and shipped as
v0.1.0. M1 (first colony) is complete: a Run executes end to end and survives
losing its Cell. v0.2.0 shipped the first M1 work packages and
[v0.3.0 the rest](#m1-shipped-in-v030). M2 is [in progress](#m2-in-progress):
its Policy engine and approval gates shipped in v0.4.0, and the vibeD
Executor, egress and hiveD's part of the stack's identity design in v0.5.0.

## M0: shipped in v0.1.0

| Area | What landed |
|---|---|
| Governance | LICENSE, DCO, NOTICE, CONTRIBUTING, SECURITY, `docs/PROJECT.md`, ADR-0001 through ADR-0004 (all Draft) |
| Proto | Colony, Agent, AgentVersion, Run and Event definitions with typed `Apply`/`Get`/`List`/`Watch` services, generated via buf and connect-go, `gen/` checked in |
| Store | Postgres-backed resource store: shared `resources` and `events` tables, optimistic concurrency via `resourceVersion`, `generation` bumped only on spec change, AgentVersion immutability enforced, plus an in-memory implementation for tests. Watch is polling. |
| Keeper | `hived-keeper` with `serve`, `migrate` and `version`; the resource API for all five kinds |
| CLI | `hived` with `apply -f`, `get`, `watch`, `events`, `run` and `version` |
| Dev loop | `deploy/compose` Keeper plus Postgres; v0.1.0 had only a mindD placeholder behind the `mind` profile |
| CI | build, race, import boundary, proto drift, lint, store integration, and main-only container jobs |
| Release | Tag-triggered releases: multi-arch image, cross-platform binaries, `checksums.txt` |

## M1 contracts: shipped in v0.1.0

These shipped in v0.1.0, ahead of the implementations that will use them.
All are additive proto changes, so building the rest does not require a
breaking API change.

- The **`Tool` resource**: `ToolService` with `Apply`/`Get`/`List`/`Watch`, and
  types MCP, BUILTIN and AGENT. `hived apply`, `get` and `watch` understand
  the kind.
- The **Drone contract**: `DroneService` with `Bootstrap`, `Heartbeat` and
  `Finish`, plus `RunManifest`, `MemoryConfig`, `ToolDescriptor` and
  `ControlSignal`.
- The **Tool Broker contract**: `ToolBrokerService` with `ListRunTools` and
  `CallTool`, including the `(run, step, callId)` idempotency and `replayed`
  semantics that make a tool call survive a Cell restart.
- `RunService.Logs`, which returns `CodeUnimplemented` until the Executor
  exists.
- **Run scheduler fields**: `RunPhase.TIMED_OUT`, `RunSpec.cancel`,
  `RunStatus.attempt`, `RunStatus.observedGeneration`,
  `RunStatus.lastHeartbeatAt`.
- **ADR-0005** (Draft): the Event `type` vocabulary and the Keeper/Drone
  emitter split.

## M1: shipped in v0.2.0

See the `[0.2.0]` section of `CHANGELOG.md`, including what to change when
upgrading from v0.1.0.

- **Executor interface and `local-docker`.** Each Cell is a hardened
  container on its own internal network. Podman and Docker older than 28 are
  refused unless you allow Cells to reach the engine host.
- **Scheduler and `DroneService`.** Off unless an executor is configured.
  Cells are created, lost ones replaced up to a limit, and cancel and time
  limits enforced. See
  [How a Run is scheduled](./architecture.md#how-a-run-is-scheduled).
- **Real authentication.** PASETO v4.public tokens, default-deny
  authorization and operator token issuance. The Keeper no longer starts
  without a signing key unless insecure dev auth is switched on. Operator
  tokens last at most 7 days, and requests are limited to 4 MiB (1 MiB for
  Drones).
- **Model Gateway.** An OpenAI-compatible endpoint for Drones that keeps
  provider keys in the Keeper, allows only the AgentVersion's model and
  enforces `limits.maxTokens`, with a `fake` provider. `limits.maxCost` is now
  refused.
- **Tool Broker.** Drones list and call the MCP tools their AgentVersion
  allows, through the Keeper, which contacts only servers listed in
  `HIVED_TOOL_ENDPOINTS`. A call is never sent twice. `spawn_run`, `wait_run`
  and `AGENT` Tools are not served in v0.2.0; they are in v0.3.0.
- **mindD access for Drones.** A client generated from mindD's vendored `kv`
  and `episodic` API, per-Colony tokens handed out at `Bootstrap`, and a
  pinned mindD service in the compose `mind` profile. Runs of one Colony are
  not isolated from each other.
- **Colony scoping is enforced.** `List` and `Watch` no longer return every
  Colony's resources when no colony is given. A colony-bound principal is
  confined to its own Colony (`PermissionDenied` otherwise); an unscoped
  principal, such as a hive-wide operator, must name a colony (`InvalidArgument`
  otherwise). `hived get <colony-scoped kind>` now requires `--colony`.
- **Writes validate their references.** A missing Colony, Agent or Run is
  `FailedPrecondition`.
- **Names are validated.** Colony names and `metadata.name` must be DNS-1123
  subdomains, or the write is `InvalidArgument`.
- **A Run's spec is frozen** once it is created, except `spec.cancel`, which
  cannot be cleared once set.

## M1: shipped in v0.3.0

See the `[0.3.0]` section of `CHANGELOG.md`, including what to change when
upgrading from v0.2.0.

- **The Drone, `hived-drone`** (ADR-0008). The runtime inside a Cell: it runs
  the default agent loop against the Model Gateway and the Tool Broker, saves
  a checkpoint to mindD after every model reply, and resumes from it in a
  replacement Cell without asking the model again or running a tool twice. It
  stops a Run at `limits.maxSteps` (100 if unset). Its image is
  `ghcr.io/vibed-project/hived-drone`, and the Linux release archives carry
  the binary. See [The Drone](./architecture.md#the-drone).
- **A compose overlay that runs Cells.** `deploy/compose/cells.yaml` turns the
  Scheduler on with the Drone, the `fake` model and mindD, so an agent runs
  end to end on one machine. See [Running Cells](./quickstart.md#running-cells).
- **Child Runs.** The Tool Broker serves `spawn_run`, `wait_run` and `AGENT`
  Tools. A Run starts child Runs of the Agents its AgentVersion names, up to
  8, one level deep, and waits for their results. See
  [Child Runs](./architecture.md#tool-broker) and the
  [Tool resource](./resources.md#tool).
- **`hived logs <run> [--follow]`.** Prints every attempt's Cell output, oldest
  first. The Scheduler keeps the stopped Cell of a lost attempt until the Run
  is finished, and `HIVED_CELL_RETENTION` keeps them longer. See the
  [CLI reference](./cli.md#hived-logs).
- **Signed releases.** The Keeper and Drone images and `checksums.txt` are signed with Sigstore
  cosign, keyless. See [Install the CLI](./quickstart.md#install-the-cli).
- **`examples/hello-agent`.** The smallest complete Agent: a Run that calls a
  real MCP tool, on the `fake` model or on Ollama, with its MCP server and
  image.
- **M1's acceptance test.** `make test-acceptance` (Docker only, also a CI
  job) runs hello-agent on the compose stack with real Cells, kills Cells at
  several points of a Run and checks that it resumes from its checkpoint
  without running a tool twice. It also restarts the Keeper mid-run, cancels,
  times out, and has a Run start and wait for a child through an `AGENT` Tool.
- **The `fake` model's script** may be keyed by model name, delay a reply
  (`delay_ms`) and quote the latest tool result (`{{tool.<path>}}`).
- **Contributors:** the toolchain scripts and the Makefile run on podman or
  docker (`HIVED_CONTAINER_ENGINE`). See `CONTRIBUTING.md`.

## M1: done

Every work package in M1's scope shipped, the last of them in v0.3.0.

**Definition of done for M1:** kill the Cell mid-run and the Run resumes from
its last checkpoint in a new Cell. Met: the acceptance test
(`make test-acceptance`) checks it in CI.

## M2: done

M2 has two parts. The first, the Policy engine and approval gates, shipped in
v0.4.0; see the `[0.4.0]` section of `CHANGELOG.md`, including what to change
when upgrading from v0.3.x. The second, the vibeD Executor with egress
granted by Policy and hiveD's part of the stack's identity design, shipped in
v0.5.0; see the `[0.5.0]` section, including what to change when upgrading
from v0.4.x. Every work package in M2's scope has now shipped.

The next milestone is not chosen yet. Until it is, the list below stays out
of scope.

Shipped in v0.3.0: the `Policy` resource
([ADR-0009](https://github.com/vibed-project/hiveD/blob/main/docs/adr/ADR-0009-policy-language.md)).
`hived apply`, `get` and `watch` handle it, and the Keeper validates it, but
nothing enforces it there. `Colony.spec.modelAllowlist` is deprecated in its
favour.

Shipped in v0.4.0: **enforcement of tools, models and limits.** The
Scheduler copies a Run's Policies into it when it is scheduled, and the Tool
Broker, the Model Gateway and the Drone's limits follow that copy. Each
refusal is a `PolicyDenied` Event. `Tool.spec.riskClass` is a closed set. See
[Policy](./resources.md#enforcement).

Shipped in v0.4.0: **approval gates.** A tool call an approval rule
matches is held, not sent, until an operator decides it with `hived approve`
or its deadline passes. The Run is `WAITING_FOR_APPROVAL` meanwhile, and the
decision is recorded as `ApprovalRequested` and `ApprovalDecided` Events. See
[Approval gates](./resources.md#approval-gates).

The acceptance test (`make test-acceptance`, also a CI job) checks the Policy
work end to end since v0.4.0: a Policy denies a tool and a model, and the Run
sees neither; a held call waits in `WAITING_FOR_APPROVAL` and `hived approve`
sends it once, or `--deny` sends nothing and tells the model why; killing the
Cell or restarting the Keeper while a call waits loses nothing and sends it at
most once; and every refusal and decision is an Event.

Shipped in v0.5.0: **the vibeD Executor and lane hints.**
`HIVED_EXECUTOR=vibed` runs each Cell as a vibeD job, under the contract of
ADR-0003: one job per attempt, the bootstrap token as a job secret, egress
only to the Keeper's and mindD's Services, and a Keeper that refuses to start
against a vibeD without these. `Run.spec.executorHint` and
`AgentVersion.spec.runtime.executor` choose the lane; vibeD's fast lane
cannot run a Drone, so `fast` fails the Run. It needs vibeD v0.9.0 or later,
the first vibeD release with jobs. The Executor
contract runs against a real vibeD on Kind with `make test-vibed`, and in CI
(the `vibeD` workflow) on changes to the Executor, on `main` and weekly. See
[Running Cells in vibeD](./quickstart.md#running-cells-in-vibed).

Shipped in v0.5.0: **egress granted by Policy.** An AgentVersion
lists the external hosts it needs in `spec.runtime.egress`, and a Policy's new
`egress` section allows or denies them. Unlike tools, egress is denied unless a
Policy allows it. A Run asking for a host that is not granted fails at
scheduling with a `PolicyDenied` Event; granted hosts reach the vibeD
Executor, which sends them to vibeD's egress proxy. `local-docker` cannot
enforce them, so such a Run fails there. See [Egress](./resources.md#egress).

Shipped in v0.5.0: **token audiences.** Every token the Keeper
issues names the one service it is for in `aud`, and the Keeper refuses a
token for another. This is the first part of the stack-wide identity design
(vibeD ADR-0003); the parts below build on it. Tokens without `aud`, from
an older Keeper, are still accepted by the Keeper until they expire. The
token contract other services verify against is on
[Authentication](./authentication.md).

Shipped in v0.5.0: **on whose behalf.** A Run that acts for a
person carries `onBehalfOf` and `onBehalfOfIss` in its tokens, taken from
the signed-in person who creates it or from `Agent.spec.onBehalfOf`, and
fixed when the Run is created. See
[On whose behalf](./authentication.md#on-whose-behalf).

Shipped in v0.5.0: **Run-confined mindD tokens.** Each Run's mindD
token is confined to its own keys and transcript session with mindD's
`key_prefixes` claim, which makes Runs of one Colony unable to read each
other's memory. It needs mindD v0.4.0 or later; v0.3.0 ignores the claim.

Shipped in v0.5.0: **Tool credentials.** A Tool's `spec.credential`
makes the Tool Broker send its server a Run token for the Tool's own
audience, a Run token for a service the Keeper's configuration allows for
that server, or a named secret. Cells never hold them. See
[Tool credentials](./resources.md#tool-credentials).

Shipped in v0.5.0: **operator sign-in with OIDC.** With
`HIVED_OIDC_ISSUER` set, people sign in with `hived login` through the
deployment's identity provider, get a Colony from a claim, and are recorded
by `(iss, sub)` in the Runs they create and the Approvals they decide.
Operator tokens stay for automation. See
[People and automation](./authentication.md#people-and-automation-at-the-keeper).

Shipped in v0.5.0, as an option: **SPIFFE workload identity.** The
Keeper takes an SVID from the SPIFFE Workload API, and calls the tool
servers, model providers and vibeD that the configuration lists over mTLS
with it. Cells get none. See
[SPIFFE workload identity](./authentication.md#spiffe-workload-identity).

Shipped in v0.5.0, as an option: **a central PDP.** Tool and model
decisions go through one AuthZEN-shaped seam, and a configured PDP can deny
or hold what the Policies allow, never more; an unreachable PDP denies. See
[A central PDP](./authentication.md#a-central-pdp).

Shipped in v0.5.0: **the vibeD Executor without an API key.** With
`HIVED_VIBED_AUTH=keeper` it presents the Keeper's own tokens to vibeD. See
[Keeper tokens at vibeD](./authentication.md#keeper-tokens-at-vibed).

Shipped in v0.5.0: **Run tokens for routeD.** With
`HIVED_MODEL_AUTH=routed` the Model Gateway authenticates each model call to
routeD as its Run. See [Run tokens at routeD](./authentication.md#run-tokens-at-routed).

Shipped in v0.5.0: **Cells and a mindD with SPIFFE.** Cells use
mindD's token-only port and check its SVID. See
[mindD with SPIFFE](./authentication.md#mindd-with-spiffe).

## Explicitly out of scope until a later milestone

These are not "coming soon". They are deliberately deferred, and a change that
seems to require one of them should be flagged rather than built.

| Deferred | Note |
|---|---|
| Sessions as a resource | `Run.spec.sessionRef` is stored as a string with nothing behind it. |
| The Keeper's MCP surface | Driving hiveD from a coding agent. |
| The Python SDK (`hived-py`) | |
| The Helm chart | Compose is the only supported deployment today. |
| Streaming responses in the Model Gateway | |
| A bidirectional Drone control stream | Heartbeat polling is the contract. |
| Postgres `LISTEN`/`NOTIFY` for Watch | The poller is sufficient for the Scheduler. |
| OpenTelemetry export | `internal/obs` wires slog and Prometheus only, and exists as the seam a tracer provider hangs on. |
| The run inspector UI | |
| OpenAPI publication | |

## Known limitations in v0.5.0

**Policies cover tools, models, limits, approvals and egress only.** Memory
scopes, data classes, a call's arguments and spending in money are not Policy
rules yet (a Policy caps tokens, not cost). A Run keeps the Policies it was
first scheduled with; changing a Policy affects only Runs scheduled after.

**Any operator of a Colony may decide its Approvals.** There is no separate
approver role, and nothing notifies anyone that a call waits: list them with
`hived get approvals`.

**A waiting Run keeps its Cell.** A call held for approval keeps the Run's
Cell running until the decision, and the Run's time limit keeps counting.

**Egress needs the vibeD Executor.** `local-docker` cannot enforce it, so a
Run granted any external host fails there. Through vibeD, egress goes over
its egress proxy, HTTP(S) only.

**The vibeD Executor needs vibeD v0.9.0 or later** and runs only vibeD's
general lane: `executorHint: fast` fails the Run. vibeD ends a job after its
`jobs.maxActiveDeadline` (24h by default), so a longer Run loses its Cell and
resumes from its last checkpoint.

**Runs of one Colony share memory with mindD v0.3.0.** Run-confined mindD
tokens keep Runs out of each other's memory only with mindD v0.4.0 or later.
`deploy/compose` still pins mindD v0.3.0.

**Without mindD, a Run keeps no memory.** A Keeper with no `HIVED_MIND_*`
setting runs Runs without a checkpoint or transcript, so a Cell that replaces
a lost one starts the Run over, and its tool calls can run again.

**One OIDC issuer per Keeper.** People of one deployment sign in through one
identity provider.

The limitations of v0.4.0 and v0.3.0 below apply too, except where this page
says they are fixed in v0.5.0 or v0.4.0.

## Known limitations in v0.4.0

**Policies cover tools, models, limits and approvals only.** Egress, memory
scopes, data classes, a call's arguments and spending in money are not Policy
rules yet (a Policy caps tokens, not cost). Egress rules came in v0.5.0.
A Run keeps the Policies it was first scheduled with; changing a Policy
affects only Runs scheduled after.

**Any operator of a Colony may decide its Approvals.** There is no separate
approver role, and nothing notifies anyone that a call waits: list them with
`hived get approvals`.

**A waiting Run keeps its Cell.** A call held for approval keeps the Run's
Cell running until the decision, and the Run's time limit keeps counting.

**A Keeper without mindD loses every Cell** in v0.4.x and older: the Drone
exits before its first step. Fixed in v0.5.0.

The limitations of v0.3.0 below apply too, except where this page says they
are fixed in v0.4.0.

## Known limitations in v0.3.0

**The Drone appends no Events.** The Drone-emitted types of ADR-0005, such as
`RunStarted` and `ModelCalled`, are not written yet, so `hived events` shows
only what the Keeper records. The transcript is in mindD's episodic memory.

**A child Run is not stopped with its parent.** Cancelling a parent, or a
parent that ends, leaves its children running until they finish or time out.

**`hived logs` needs the Cells.** Once a Cell is removed, after the Run ends
and `HIVED_CELL_RETENTION` has passed, its output is gone. `RunService.Logs`
refuses `since` for now.

**Policy is stored, not evaluated** in v0.3.x. A `Policy` can be applied and
is validated, but changes nothing a Run can do, `Tool.spec.riskClass` is not
enforced, and `hived approve` exits non-zero by design. Fixed in v0.4.0.

**A timed-out Run usually ends `FAILED`** ("ran past its time limit"), not
`TIMED_OUT`: the Drone and the Keeper both enforce the limit, and the Drone
usually notices first (ADR-0008).

**A model call can be repeated.** If a Cell is lost after the model answered
and before the checkpoint was saved, the next attempt asks again, and pays
again. `io.outputSchema` is not enforced.

**One Keeper replica.** The token budget and the child Run cap assume it.

**About 30 Cells per Docker host.** Each Cell has its own network, kept as
long as the Cell, and Docker's default address pools hold about 30. See
`deploy/compose/README.md`.

The limitations of v0.2.0 below apply too, except where this page says they
are fixed in v0.3.0.

## Known limitations in v0.2.0

**No agent runs end to end in v0.2.0.** The Drone is not part of it, so a
Cell has nothing to run the agent with, and without an executor configured a
Run stays `PENDING`. Fixed in v0.3.0; see [above](#m1-shipped-in-v030).
`hived approve` exits non-zero by design, and so does `hived logs` in v0.2.0.

**`Watch` ignores `labelSelector`** (`List` honours it), holds a pool
connection while delivering, and swallows query errors while continuing to
emit bookmarks. A watcher cannot distinguish "idle" from "database down".

**`hived watch` ignores `--output`** and does not reconnect after a Keeper
restart.

**All ADRs are Draft.** The contracts they describe may still change.

## Known limitations in v0.1.0

Read these before running anything that matters against a v0.1.0 Keeper. The
limitations above also apply to it.

**`List` is not tenant-scoped when `options.colony` is empty.** It returns
every Colony's resources. Authentication is a deliberate no-op stub in this
milestone (`internal/identity`), so there is no privilege boundary to cross
today, but `Principal.Colony` is not read anywhere: enabling real auth will
not close this by itself. Do not expose a v0.1.0 Keeper to untrusted callers.
Treat it as single-tenant. See `SECURITY.md`. Fixed in v0.2.0, see
[above](#m1-shipped-in-v020).

**v0.1.0 has no Scheduler or Executor**, so a Run is created and stays `PENDING`.

**Writes do not check that the referenced Colony or Agent exists**, so a typo
creates an orphaned resource. Fixed in v0.2.0.

## Security posture

A v0.1.0 Keeper accepts any bearer token, including none, and returns a fixed
dev principal. v0.2.0 verifies tokens and denies by default, but does not
terminate TLS and has no per-token revocation. With
`HIVED_INSECURE_DEV_AUTH=true`, which the compose dev stack sets, it accepts
every request. hiveD does not sandbox anything itself; that is the Executor's
job. v0.1.0 ships no Executor; v0.2.0 can run Cells with `local-docker`.
ADR-0004 records a further accepted gap in the mindD integration in v0.2.0:
mindD scopes tokens by a flat tenant claim plus admin-predeclared namespace
globs, so a compromised Run token can reach sibling Runs' memory within the
same Colony. The
`run/<runID>/` key prefix organizes data; it is not a boundary.

Report vulnerabilities privately through GitHub's security advisory form on
the repository, not as a public issue. See `SECURITY.md`.

## Where things are decided

Milestone scope lives in `CLAUDE.md`, the design brief in `docs/PROJECT.md`,
and cross-cutting contracts in `docs/adr/`. A decision that establishes or
alters a contract another component depends on gets an ADR, not just a code
comment.

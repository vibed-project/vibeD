---
sidebar_position: 4
title: Resource reference
---

# Resource reference

Six resource kinds exist: `Colony`, `Agent`, `AgentVersion`, `Run`, `Tool`
and, since v0.3.0, `Policy`, plus the append-only `Event`. All are defined in
`proto/hived/v1alpha1`, which is the source of truth.

**Field names.** The proto uses `snake_case`; the JSON and YAML wire form uses
`lowerCamelCase`. Write `displayName`, `agentRef`, `maxConcurrentRuns` in a
manifest, not `display_name`. Unknown fields are rejected.

**Enums** are written as their full proto name, for example
`type: TOOL_TYPE_MCP`. **Durations** use the protobuf JSON form, for example
`timeout: 300s`. **Money** fields are decimal strings such as `"12.50"`, never
floats, to avoid drift in budget accounting.

## ObjectMeta

Every kind except `Event` embeds `metadata`. `Event` does not: it is not a
reconciled resource, it is a fact that happened.

| Field | Type | Meaning |
|---|---|---|
| `name` | string | Unique within `(kind, colony)`. Immutable after creation. Must be a DNS-1123 subdomain (see [Names](#names)). |
| `colony` | string | The owning Colony. Required for colony-scoped kinds, and the Colony must exist; empty for `Colony` itself, which is hive-scoped. |
| `uid` | string | Server-assigned, stable across renames. Renames are not supported today; the field exists for forward compatibility. |
| `generation` | int64 | Increments **only** when the spec changes. A status-only write leaves it alone, which is what makes `status.observedGeneration` meaningful. |
| `resourceVersion` | int64 | Increments on **every** write, spec or status. This is the watch cursor and the optimistic-concurrency token. |
| `labels` | map | Free-form key/value. `List` filters on them; `Watch` currently does not. |
| `annotations` | map | Free-form key/value, not used for selection. |
| `createdAt` | timestamp | Server-assigned. |
| `updatedAt` | timestamp | Server-assigned. |
| `deletedAt` | timestamp | Set on soft delete. A `Watch` stream emits `DELETED` when this transitions from unset to set. No API sets it today: there is no delete operation on any service. |

`uid`, `generation`, `resourceVersion` and the timestamps are server-owned.
Setting them in a manifest does not do anything useful.

### Names

Since v0.2.0, Colony names and `metadata.name` must be
DNS-1123 subdomains: lowercase alphanumerics, `-` and `.`, starting and ending
with an alphanumeric, at most 253 characters. Anything else is rejected with
`InvalidArgument`. Resources created under v0.1.0 with names outside this rule
can still be read, but can't be re-applied until they are renamed.

### Condition

A shared status building block used by most kinds.

| Field | Type |
|---|---|
| `type` | string |
| `status` | string |
| `reason` | string |
| `message` | string |
| `lastTransitionTime` | timestamp |
| `observedGeneration` | int64 |

Nothing wrote conditions in v0.1.0. Since v0.2.0 the Keeper records
conditions on the Runs it schedules; other kinds have none.

## Colony

Hive-scoped. The tenant and isolation boundary. It owns agents, policies,
quotas, tool registrations and a memory scope root.

`spec`:

| Field | Type | Meaning |
|---|---|---|
| `displayName` | string | Human-readable name. |
| `quotas` | Quotas | See below. Stored, not enforced. |
| `policies` | []string | Names of [Policy](#policy) resources in this Colony that govern its Runs. A name may refer to a Policy that does not exist yet. Since v0.3.0, each name must be a valid name and appear once. Stored, not evaluated yet. |
| `memoryRoot` | string | The mindD path root this Colony's Runs are scoped under. See ADR-0004 for the interim mapping onto mindD's flat tenant claim. |
| `executorAllowlist` | []string | Executors Runs here may use. Stored, not enforced. |
| `modelAllowlist` | []string | **Deprecated** since v0.3.0 and never enforced. Use a [Policy](#policy)'s `models` rules instead. It will be removed before v1. |

`spec.quotas`:

| Field | Type | Meaning |
|---|---|---|
| `maxConcurrentRuns` | int64 | |
| `maxRunsPerHour` | int64 | |
| `tokenBudget` | int64 | |
| `costBudget` | string | Decimal string, for example `"12.50"`. |

`status`: `conditions`, `observedGeneration`.

```yaml
apiVersion: hived/v1alpha1
kind: Colony
metadata:
  name: acme
spec:
  displayName: Acme Corp
  memoryRoot: colony/acme
  quotas:
    maxConcurrentRuns: 4
    costBudget: "25.00"
```

## Agent

Colony-scoped. The mutable envelope around a versioned definition. The real
spec lives on `AgentVersion`.

`spec`:

| Field | Type | Meaning |
|---|---|---|
| `description` | string | |
| `onBehalfOf` | Person | Since v0.5.0. Binds the Agent to one person: a Run of it that no signed-in person creates [acts for them](./authentication.md#on-whose-behalf). Only a hive-wide operator may set or change it, or a signed-in person to themselves; any operator of the Colony may remove it or re-apply it unchanged. `PermissionDenied` otherwise. |

Everything else is on the version.

`Person` is a human as identified across the stack by their OIDC identity:
`issuer` (the `iss` URL, `https`, or `http` on a loopback host) and
`subject` (the `sub`, 1 to 255 printable characters, never an email address).
Both are required, exactly as the identity provider issues them.

`status`:

| Field | Type | Meaning |
|---|---|---|
| `current` | string | Name of the active AgentVersion. There is no controller to set this, so it has to be written explicitly. |
| `versions` | []string | Known version names. |
| `conditions` | []Condition | |

## AgentVersion

Colony-scoped, and **the immutable one**. `Apply` is create-or-identical-noop:
re-applying an identical spec succeeds and changes nothing, applying a
different spec to an existing `(colony, name)` is rejected as immutable. To
change an agent, create a new version.

`spec`:

| Field | Type | Meaning |
|---|---|---|
| `agent` | string | Name of the owning Agent. Must name an existing Agent in the same Colony (since v0.2.0). |
| `version` | string | Version label, for example `v1`. |
| `instructions` | string | The system prompt. |
| `model` | ModelSpec | |
| `tools` | []ToolRef | References to Tool resources. |
| `memory` | MemorySpec | |
| `policies` | []string | Names of [Policy](#policy) resources in the same Colony. Since v0.3.0, each must exist when the AgentVersion is applied, because an AgentVersion cannot change later, or the apply fails with `FailedPrecondition`. Stored, not evaluated yet. |
| `runtime` | RuntimeSpec | |
| `limits` | LimitsSpec | |
| `io` | IOSpec | |

`spec.model` (ModelSpec):

| Field | Type |
|---|---|
| `provider` | string |
| `name` | string |
| `params` | map |

`spec.tools[]` (ToolRef):

| Field | Type | Meaning |
|---|---|---|
| `name` | string | The Tool resource's name. |
| `version` | string | |
| `config` | map | Per-tool options. For an MCP Tool, `tools` lists the tools of that server the AgentVersion allows, separated by commas. Nothing is allowed without it. The model sees them as `<name>__<tool>`. |

`spec.memory` (MemorySpec):

| Field | Type | Meaning |
|---|---|---|
| `root` | string | Memory path root. |
| `blocks` | []string | mindD blocks this version uses: `kv`, `episodic`, `semantic`, `artifact`, `lease`. |

`spec.runtime` (RuntimeSpec):

| Field | Type | Meaning |
|---|---|---|
| `executor` | string | A **hint**, not a binding assignment: the Executor lane, which a Run's `executorHint` overrides. See ADR-0003. |
| `image` | string | |
| `env` | map | |
| `egress` | []string | Since v0.5.0. External hosts the agent needs, each a lower-case host name such as `api.example.com` or a wildcard such as `*.example.com`, without a port or scheme; at most 64. A Cell reaches none of them unless a [Policy](#egress) allows it, and only with an Executor that enforces egress: the vibeD Executor, through vibeD's egress proxy over HTTP(S). With `local-docker` a Run that is granted any fails. |

`spec.limits` (LimitsSpec):

| Field | Type | Meaning |
|---|---|---|
| `maxSteps` | int64 | Model replies a Run may take, over all attempts. Enforced by the [Drone](./architecture.md#the-drone) since v0.3.0; `0` or unset means 100. |
| `maxTokens` | int64 | Total model tokens for a Run, over all attempts. Enforced by the [Model Gateway](./architecture.md#model-gateway) since v0.2.0. `0` means no limit. |
| `maxCost` | string | Decimal string. Refused since v0.2.0: there is no price table to enforce it with. |
| `timeout` | duration | Run wall clock, for example `300s`. |

`spec.io` (IOSpec):

| Field | Type | Meaning |
|---|---|---|
| `inputSchema` | string | JSON Schema, stored as a string. |
| `outputSchema` | string | JSON Schema, stored as a string. |

`status`: `conditions`.

None of `model`, `tools`, `memory`, `runtime`, `limits` or `io` was acted on
in v0.1.0. They are stored faithfully so that the Scheduler, Drone and Tool
Broker can read them without a schema change. Since v0.2.0 the Scheduler uses
`runtime` and `limits.timeout`, the Model Gateway uses `model` and
`limits.maxTokens`, and the Tool Broker uses `tools`.

## Run

Colony-scoped. One running instance of an Agent, a "Worker" in prose.

`RunService.Apply` always persists a new Run in `RUN_PHASE_PENDING` at
`attempt` 0. Since v0.2.0, `spec.cancel` is the only
spec field that can change after that: applying any other spec change is
rejected with `FailedPrecondition`, so create a new Run instead. Labels and
annotations can still change, and re-applying never resets the status.
Cancellation is permanent: once `cancel` is set, applying a manifest without
`cancel: true` is rejected with `FailedPrecondition`, so re-applying an older
file cannot withdraw it by accident. The Scheduler owns every later transition and is the only writer of
`status`; the Drone reports through `DroneService`. Without an executor
configured, and always in v0.1.0, a Run stays `PENDING`. See
[How a Run is scheduled](./architecture.md#how-a-run-is-scheduled).

`spec`:

| Field | Type | Meaning |
|---|---|---|
| `agentRef` | string | Agent to run. Must name an existing Agent in the same Colony (since v0.2.0). |
| `version` | string | AgentVersion to pin, by its `spec.version` or resource name. Checked when the Run is scheduled, not when it is applied. |
| `input` | struct | Arbitrary JSON object passed to the Run. |
| `sessionRef` | string | Session grouping. Session is not a resource yet. |
| `parentRunRef` | string | Set when a Run was spawned by another Run. Since v0.3.0 the Tool Broker sets it on child Runs, together with the label `hived.io/parent-run`. |
| `executorHint` | string | The Executor lane the Run asks for, over its AgentVersion's `spec.runtime.executor` (ADR-0003). The vibeD Executor (since v0.5.0) runs `general` or no hint and fails the Run for `fast` or any other lane; `local-docker` ignores it. |
| `cancel` | bool | Desired state, Kubernetes style: setting it asks the Scheduler to stop the Run and move it to `RUN_PHASE_CANCELLED`. It has no effect on a terminal Run. Once set it cannot be cleared (since v0.2.0). |

`status`:

| Field | Type | Meaning |
|---|---|---|
| `phase` | RunPhase | See below. |
| `cellRef` | string | The Cell this attempt runs in. |
| `executor` | string | Which Executor provisioned it. |
| `identity` | string | Opaque reference to the Run's issued token. Not populated. See ADR-0002. |
| `startedAt` / `finishedAt` | timestamp | |
| `steps` | int64 | |
| `tokens` | TokenUsage | `input`, `output`, `total`. |
| `cost` | string | Decimal string. |
| `checkpoint` | string | Last checkpoint reference. |
| `result` | struct | Terminal result. |
| `message` | string | Human-readable status detail. |
| `conditions` | []Condition | |
| `attempt` | int32 | Counts Cell incarnations. 0 until the first Cell is provisioned, incremented each time the Scheduler re-provisions after a lost Cell. Drone reports carry the attempt they belong to, so a stale Cell cannot overwrite its successor's status. |
| `observedGeneration` | int64 | |
| `lastHeartbeatAt` | timestamp | |
| `agentVersionRef` | string | Resource name of the AgentVersion every attempt executes (since v0.2.0). |
| `bootstrappedAttempt` | int32 | Latest attempt whose Drone bootstrapped (since v0.2.0). |
| `onBehalfOf` | Person | Since v0.5.0. The person the Run acts for, set once by the Keeper when the Run is created: the signed-in person who created it, else the Agent's `spec.onBehalfOf`, else unset (nobody). A child Run gets its parent's. Never taken from the request, and never changed afterwards. Every token of every attempt carries it. |
| `policy` | EffectivePolicy | Since v0.4.0. A copy of every [Policy](#policy) that governs the Run, made when it was first scheduled: each entry has the Policy's `name`, `generation`, `spec` and `source` (`colony`, `agent-version` or `parent`). |

`RunPhase`:

| Value | Meaning |
|---|---|
| `RUN_PHASE_UNSPECIFIED` | Zero value. |
| `RUN_PHASE_PENDING` | Created, not yet picked up. Every Run in v0.1.0, and every Run without an executor configured. |
| `RUN_PHASE_SCHEDULING` | The provisioning window: Cell requested, Drone not yet bootstrapped. |
| `RUN_PHASE_RUNNING` | |
| `RUN_PHASE_WAITING_FOR_APPROVAL` | Since v0.4.0. Running, with a tool call held for an [Approval](#approval-gates). The Cell keeps running and the time limit keeps counting. |
| `RUN_PHASE_PAUSED` | |
| `RUN_PHASE_SUCCEEDED` | Terminal. |
| `RUN_PHASE_FAILED` | Terminal. |
| `RUN_PHASE_CANCELLED` | Terminal. |
| `RUN_PHASE_TIMED_OUT` | Terminal. The Keeper stopped the Run because `AgentVersion.spec.limits.timeout` elapsed. |

## Tool

Colony-scoped registration of something an Agent may call. An AgentVersion
references Tools by name in `spec.tools`.

The design point: the Tool Broker resolves those references and is the only
component that ever contacts `spec.endpoint`. The Drone never sees a Tool's
endpoint or credentials. Since v0.2.0 the Broker serves `TOOL_TYPE_MCP`
Tools. Since v0.3.0 it also serves `TOOL_TYPE_BUILTIN` Tools for
`spawn_run` and `wait_run`, and `TOOL_TYPE_AGENT` Tools; in v0.2.0 they are
stored and not served.

`spec`:

| Field | Type | Meaning |
|---|---|---|
| `type` | ToolType | See below. |
| `description` | string | |
| `endpoint` | string | MCP server URL, for `TOOL_TYPE_MCP`. The Keeper contacts it only if it is inside a URL in `HIVED_TOOL_ENDPOINTS`. |
| `builtin` | string | Names the broker-internal implementation, for `TOOL_TYPE_BUILTIN`. |
| `agentRef` | string | Agent to spawn, for `TOOL_TYPE_AGENT`. For that type it must name an existing Agent in the same Colony (since v0.2.0). |
| `riskClass` | string | `read`, `write`, `destructive` or `external-money`, matched by [Policy](#policy) rules. Since v0.4.0, any other value is refused with `InvalidArgument`, and a Tool without one counts as `destructive`. |
| `credential` | ToolCredential | Since v0.5.0. What the Tool Broker attaches to every request to the server, for `TOOL_TYPE_MCP` only: `runToken` or `secret`. See [Tool credentials](#tool-credentials). Unset, the Broker sends none, as before. |

`ToolType`:

| Value | Meaning |
|---|---|
| `TOOL_TYPE_UNSPECIFIED` | Zero value. |
| `TOOL_TYPE_MCP` | A Model Context Protocol server reached at `spec.endpoint`. |
| `TOOL_TYPE_BUILTIN` | Implemented inside the Tool Broker, for example `spawn_run` or `wait_run`. `spec.endpoint` is empty. |
| `TOOL_TYPE_AGENT` | Calling the tool spawns a child Run of `spec.agentRef`. |

`status`: `conditions`, `observedGeneration`.

### Tool credentials

Since v0.5.0. A Tool's server can know which Run is calling,
and for whom, without trusting its network. The Broker attaches the
credential to every request of a listing or a call, and the Cell never sees
it: not in its environment, its manifest, the tool list, the Run's Events,
the call records or the Keeper's log.

| `credential` | Sends |
|---|---|
| `runToken: {}` | `Authorization: Bearer <Run token>`, minted for each request for the Tool's own audience, `tool:<colony>/<tool>`, and valid for 5 minutes. It names the Run, its attempt, its Agent and version, and [on whose behalf](./authentication.md#on-whose-behalf) it runs. Any server that verifies Keeper tokens can check it with the Keeper's [key set](./authentication.md#keys); it is useless at every other service. |
| `runToken: {audience: steward}` | The same, for one of the services of the token contract: `routed`, `vibed`, `steward` or `mindd`. The Keeper's tool credentials file must allow that audience for the Tool's endpoint, so that a Colony's operators cannot have a token for mindD or StewarD sent to a server of their choosing. |
| `secret: <name>` | A secret from the Keeper's tool credentials file, for servers that do not verify Keeper tokens. The Tool only names it; the value, the header it goes in and the servers and Colonies that may get it are the Keeper's configuration. |

A credential the Keeper's configuration does not allow for the Tool's
endpoint fails the listing or the call with `FailedPrecondition`, before
anything is sent or recorded, and the Keeper's log says why.

The tool credentials file, named by `HIVED_TOOL_CREDENTIALS_FILE`, is YAML
or JSON and holds no secret values itself:

```yaml
audiences:
  - audience: steward                 # routed, vibed, steward or mindd
    endpoints: ["http://steward:7474/mcp"]
secrets:
  - name: search-key                  # what a Tool's credential.secret names
    file: /run/secrets/search.key     # one line: the value
    endpoints: ["https://search.example.com/mcp"]
    colonies: [acme]                  # optional; every Colony when absent
    header: X-Api-Key                 # optional; Authorization by default
    scheme: ""                        # optional; Bearer for Authorization, none otherwise
```

Endpoints match as in `HIVED_TOOL_ENDPOINTS`. The Keeper reads the file and
every secret at startup and refuses to start if one is invalid, so a change
needs a restart. Credentials travel over the URL the Tool names: use `https`
for any server beyond one host.

```yaml
apiVersion: hived/v1alpha1
kind: Tool
metadata: { name: profile, colony: acme }
spec:
  type: TOOL_TYPE_MCP
  endpoint: http://steward:7474/mcp
  riskClass: read
  credential:
    runToken: { audience: steward }
```

### Child Runs

Since v0.3.0. The model calls a `BUILTIN` or `AGENT` Tool by the
name of the Tool resource, so the name may not contain `.`: the model accepts
only letters, digits, `_` and `-`, and resource names allow no `_`.
Reference it in the AgentVersion's `spec.tools` by name; it needs no `config`.

- An `AGENT` Tool takes `{input}` and starts a child Run of its Agent.
- A `BUILTIN` Tool with `builtin: spawn_run` takes `{agent, input}` and starts
  a child Run of any Agent that an `AGENT` Tool of the same AgentVersion
  names. Without such an `AGENT` Tool it is not offered.
- A `BUILTIN` Tool with `builtin: wait_run` takes `{run, timeout_seconds}` and
  returns the child's `phase`, and once it has ended `done: true` with its
  `result`. It answers within 20 seconds; ask again while `done` is false.

A Run may start 8 children, and a child is offered none of these tools. See
[Child Runs](./architecture.md#tool-broker) for how a repeated call is
handled.

```yaml
apiVersion: hived/v1alpha1
kind: Tool
metadata:
  name: summarizer
  colony: acme
spec:
  type: TOOL_TYPE_AGENT
  agentRef: summarizer
  description: summarize a document
---
apiVersion: hived/v1alpha1
kind: Tool
metadata:
  name: spawn-run
  colony: acme
spec:
  type: TOOL_TYPE_BUILTIN
  builtin: spawn_run
---
apiVersion: hived/v1alpha1
kind: Tool
metadata:
  name: wait-run
  colony: acme
spec:
  type: TOOL_TYPE_BUILTIN
  builtin: wait_run
```

```yaml
apiVersion: hived/v1alpha1
kind: Tool
metadata:
  name: docs-search
  colony: acme
spec:
  type: TOOL_TYPE_MCP
  description: search the internal docs corpus
  endpoint: https://mcp.internal.example/docs
  riskClass: read
```

## Policy

New in v0.3.0. Colony-scoped rules that a Colony or an
AgentVersion names in `spec.policies`. [ADR-0009](https://github.com/vibed-project/hiveD/blob/main/docs/adr/ADR-0009-policy-language.md)
defines the language.

**What is enforced.** In v0.3.x a Policy is stored and validated but changes
nothing a Run can do. Since v0.4.0 the Keeper enforces the
`tools`, `models`, `limits` and `approvals` sections (see
[Enforcement](#enforcement) and [Approval gates](#approval-gates) below). Since
v0.5.0 it also enforces `egress` (see [Egress](#egress)).

`spec` has up to five sections, each optional. An empty spec restricts
nothing.

| Field | Type | Meaning |
|---|---|---|
| `tools.allow` | []ToolMatcher | If set, a Run is offered only the tools these match. |
| `tools.deny` | []ToolMatcher | Tools a Run is never offered. Deny wins over allow. |
| `models.allow` | []ModelMatcher | If set, a Run may use only the models these match. |
| `models.deny` | []ModelMatcher | Models a Run may never use. |
| `approvals` | []ApprovalRule | Tool calls that wait for a person to approve or deny them. |
| `limits` | PolicyLimits | Ceilings on the AgentVersion's limits. |
| `egress.allow` | []string | External hosts a Run's Cells may reach, of those its AgentVersion asks for in `spec.runtime.egress`. A host name or a `*.example.com` wildcard. Since v0.5.0. |
| `egress.deny` | []string | Hosts a Run's Cells may never reach. Deny wins. |

ToolMatcher sets exactly one of `tool` and `riskClass`:

| Field | Type | Meaning |
|---|---|---|
| `tool` | string | Names a Tool resource in the same Colony. The Tool need not exist yet. |
| `serverTools` | []string | Narrows `tool` to some of an MCP server's tools. Empty means all of them. Only with `tool`. |
| `riskClass` | string | `read`, `write`, `destructive` or `external-money`. A Tool without a risk class counts as `destructive`. |

ModelMatcher: `provider` (required) and `name` (optional; empty means every
model of that provider). Both are exact.

ApprovalRule has the ToolMatcher fields plus `timeout`: how long a call waits
for a decision before it is denied as expired. Unset means `3600s` (one
hour); at most `86400s` (24 hours).

PolicyLimits: `maxSteps`, `maxTokens`, `timeout` and `maxChildren`. Each is a
ceiling; `0` or unset means none.

### Enforcement

Since v0.4.0.

**Which Policies apply.** A Run is governed by its Colony's Policies and its
AgentVersion's together, and a child Run also by its parent's, so starting a
child never escapes a rule. No Policy anywhere means no restriction beyond the
AgentVersion itself.

**How they combine.** Adding a Policy can only restrict. A tool or model is
allowed when no Policy denies it and every Policy with an `allow` list matches
it. Each limit is the lowest any Policy sets.

**When.** The Scheduler copies the Policies into the Run's
`status.policy` when it first schedules the Run. Every later check uses that
copy: a Policy changed afterwards reaches only Runs scheduled after the
change. To stop a Run now, cancel it. A Run scheduled while a Policy it names
is missing fails; a missing Policy never means "no rules".

| Where | What happens |
|---|---|
| AgentVersion apply | Refused with `FailedPrecondition` if a Policy that exists then denies its model or sets a ceiling below one of its limits. A convenience: scheduling is the check that counts. |
| Scheduling | The Run fails if a Policy denies its model, a limit is over a ceiling, an egress host is not granted (since v0.5.0), a named Policy is missing, or a child's parent Run is gone. Each declared tool a Policy takes away is recorded once as a `PolicyDenied` Event. |
| Tool list | The Tool Broker leaves out every tool the Run's Policies deny. `spawn_run` goes too when no allowed `AGENT` Tool is left. |
| Tool call | A call to a denied tool is refused with `PermissionDenied` and a `PolicyDenied` Event, and nothing is sent. |
| Model Gateway | A call to a denied model is refused (`model_not_allowed`), with a `PolicyDenied` Event. |
| Limits | A limit the AgentVersion leaves unset gets the ceiling: the Drone gets the effective `maxSteps` and `timeout` at Bootstrap, the Gateway enforces the effective `maxTokens`, and the Scheduler the effective `timeout`. |
| Child Runs | A Run may start the lower of 8 and `maxChildren` children. |
| Approvals | A call an approval rule matches waits for a person. See [Approval gates](#approval-gates). |

**Risk classes.** A rule matching `riskClass: destructive` also matches every
Tool without a risk class, so forgetting to classify a Tool never makes it
less guarded.

### Egress

Since v0.5.0. Unlike tools and models, **egress is denied unless
a Policy allows it**: an AgentVersion that asks for a host in
`spec.runtime.egress` does not get it just by asking. Each host it asks for is
granted only when:

- at least one of the Run's Policies has an `egress.allow` entry that covers
  it,
- every Policy with an `egress.allow` list covers it, and
- no `egress.deny` entry overlaps it.

`*.example.com` covers `api.example.com`, `a.b.example.com` and
`*.cdn.example.com`, but not `example.com`. A deny that overlaps a wildcard the
AgentVersion asks for refuses the whole wildcard: denying `admin.example.com`
refuses a request for `*.example.com`, so ask for the hosts you need by name.

The check is made when the Run is scheduled, against the Policies copied into
it, and a Run with a host that is not granted fails with a `PolicyDenied`
Event (`what: egress`, the host as `subject`). Its `policy` is empty when no
Policy allows egress at all. At AgentVersion apply, only a host that an
existing Policy refuses is an error; that no Policy allows a host yet is not,
since one may be added to the Colony before a Run. The granted hosts are given
to the Executor, which enforces them. See
[Running Cells in vibeD](./quickstart.md#running-cells-in-vibed).

### Validation and an example

The Keeper refuses with `InvalidArgument`: a matcher with both or neither of
`tool` and `riskClass`, an unknown risk class, `serverTools` without `tool`,
a model matcher without `provider`, a negative limit, a timeout that is
not positive or, for an approval, over 24 hours, and an egress host that is
not a lower-case host name or a `*.` wildcard over at least two labels (so not
`*.com`), has a port or scheme, or is listed twice. Unknown fields are refused
as for every kind, so a misspelt rule never silently allows something.

`status`: `conditions`, `observedGeneration`.

```yaml
apiVersion: hived/v1alpha1
kind: Policy
metadata:
  name: careful
  colony: acme
spec:
  tools:
    allow:
      - riskClass: read
      - tool: docs-search
    deny:
      - tool: shell
  models:
    allow:
      - provider: ollama
      - provider: openai
        name: gpt-5-mini
  approvals:
    - riskClass: destructive
      timeout: 3600s
    - tool: payments
      serverTools: [refund]
  limits:
    maxSteps: 50
    maxTokens: 200000
    timeout: 1800s
    maxChildren: 4
  egress:
    allow:
      - api.github.com
      - "*.githubusercontent.com"
```

### Approval gates

Since v0.4.0.

A tool call that any Policy's `approvals` rule matches is held: the Tool
Broker records it, with the arguments that would be sent, and does not send
it. It creates an [Approval](#approval) for it, appends an `ApprovalRequested`
Event, and the Run's phase becomes `RUN_PHASE_WAITING_FOR_APPROVAL`. The
shortest `timeout` of the matching rules sets the deadline.

- The Drone gets an answer that says the call is pending, and asks again with
  the same call id until it is not. It decides nothing.
- `hived approve <approval>` lets the call be sent, once, the next time the Run
  asks. What is sent is exactly what was held.
- `hived approve <approval> --deny --reason "..."` answers the model with an
  `approval_denied` error that carries the reason. Nothing is sent.
- No decision by the deadline is a deny: the model gets `approval_expired`.
- The Run's time limit keeps counting while it waits, and it keeps its Cell.
  A Cell lost while waiting is replaced, and the new one finds the call still
  held. A Run that ends, by time limit, cancel or failure, expires its open
  Approvals.
- The Run returns to `RUN_PHASE_RUNNING` once nothing is held.
- Only an operator token for the Run's Colony, or for all Colonies, can decide.
  No Run token can, so a Run cannot approve its own call or another Run's.

A rule matching `riskClass: destructive` also matches Tools without a risk
class, including built-in ones such as `wait_run`. Classify those as `read`
so a rule meant for risky tools does not hold them.

## Event

Append-only and per Run. No `metadata`, no spec/status split, no update, no
delete. Since v0.2.0, `Append` requires the Run to exist.

| Field | Type | Meaning |
|---|---|---|
| `colony` | string | |
| `run` | string | |
| `seq` | int64 | Monotonic per `(colony, run)`, assigned by the store on `Append`. This ordering is authoritative. |
| `type` | string | See the vocabulary below. |
| `ts` | timestamp | Informational, and may be skewed between Keeper and Drone clocks. A caller-supplied value is preserved. |
| `payload` | struct | A summary, never a transcript. |
| `resourceVersion` | int64 | Shares the same sequence space as resources' watch cursor, so a single cursor orders both. |

### Event type vocabulary

ADR-0005 fixes a closed vocabulary of UpperCamelCase names and splits it by
emitter. **Nothing emits any of these in v0.1.0**, because neither emitter
exists there. Since v0.2.0 the Keeper emits its types when it has an executor
configured. The Drone does not append its types yet. The vocabulary is fixed in advance so that `hived events`, a future
run inspector and any SIEM export can key off `type` without churn.

Keeper-emitted, written by the Scheduler and the Tool Broker:

| Type | When |
|---|---|
| `RunScheduled` | PENDING to SCHEDULING; AgentVersion resolved, policy passed. Names the person the Run acts for, if any (`on_behalf_of`, `on_behalf_of_iss`, since v0.5.0) |
| `CellProvisioned` | Executor returned a Cell handle |
| `CellLost` | Cell exited or vanished without `Finish`, or heartbeats stopped |
| `RunTimedOut` | `limits.timeout` elapsed |
| `RunCancelled` | `spec.cancel` honoured |
| `ToolCalled` | A Tool Broker call returned, was repeated or was denied. The Broker writes it, not the Drone. |
| `ApprovalRequested` | Since v0.4.0. A Policy holds a tool call for a person. The payload names the `approval`, `tool`, `risk_class`, `policy` and `deadline`. |
| `ApprovalDecided` | Since v0.4.0. An Approval was decided: `decision` is `approved`, `denied` or `expired`, with `decided_by` and `reason`. Since v0.5.0, a signed-in person also adds `decided_by_iss`, their issuer. |
| `PolicyDenied` | Since v0.4.0. A Policy refused a tool, a model or a limit, or (since v0.5.0) an egress host. The payload names `what` (`tool`, `model`, `limit` or `egress`), the `subject` (a tool by the name the model calls it, such as `files__write`; a model as `provider/name`; a host), the `policy` (empty when no Policy allows egress) and its `reason`. Written by the Scheduler, the Tool Broker and the Model Gateway. Since v0.5.0, a denial by a [central PDP](./authentication.md#a-central-pdp) names it as `policy: pdp:<name>`. |

Drone-emitted, authenticated with the Run token:

| Type | When |
|---|---|
| `RunStarted` | First step of attempt 1 |
| `RunResumed` | First step of attempt > 1, after loading the checkpoint |
| `ModelCalled` | A Model Gateway call returned |
| `RunCheckpointed` | Checkpoint written |
| `RunFinished` | `Finish` accepted |

Payloads carry identifiers and counts, never prompt text, tool arguments or
tool results. Those belong in mindD's episodic block, which keeps the Postgres
event log small and free of user data by default. `ApprovalRequested` names
the held call but not its arguments; the [Approval](#approval) holds them.

## Approval

New in v0.4.0. A tool call that a Policy holds for a person
(see [Approval gates](#approval-gates)). The Tool Broker creates it and an
operator decides it with `hived approve`. It is a record, not a resource: it
cannot be applied or watched, and it is deleted with its tool call record
after `HIVED_TOOL_CALL_RETENTION`, because it holds the call's arguments. One
still pending is kept.

`ApprovalService` has `Get`, `List` (filtered by `run` and `state`, oldest
first) and `Decide`. All three take operator tokens only, within their Colony.

| Field | Meaning |
|---|---|
| `name` | Identifies the Approval in its Colony, such as `ap-019b3c2e4f1a07c9e2d`. |
| `colony`, `run`, `attempt`, `step`, `callId` | The held call. |
| `tool` | The name the model called, as in `ToolCalled`. |
| `riskClass` | The Tool's risk class as the Policy saw it: `destructive` for one without. |
| `policy` | The Policy whose rule holds the call, or `pdp:<name>` when a [central PDP](./authentication.md#a-central-pdp) asked for the Approval (since v0.5.0). |
| `arguments` | What will be sent if it is approved, exactly. |
| `state` | `APPROVAL_STATE_PENDING`, `_APPROVED`, `_DENIED` or `_EXPIRED`. Only a pending one changes, once. |
| `requestedAt`, `deadline` | When it was held, and when it expires undecided. |
| `decidedBy`, `decidedAt`, `reason` | Who decided (the operator token's subject, a signed-in person's OIDC subject, or `hived-keeper` for an expiry), when and why. |
| `decidedByIss` | Since v0.5.0. The OIDC issuer of a signed-in person who decided; empty for an operator token or an expiry. |

`Decide` takes `APPROVAL_STATE_APPROVED` or `APPROVAL_STATE_DENIED`, and a
`reason` of at most 1024 bytes. It answers `FailedPrecondition` for an
Approval that is already decided differently, has expired or whose Run has
ended; the same decision again returns it unchanged.

## List and Watch

`ListOptions`, accepted by both `List` and `Watch`:

| Field | Type | Meaning |
|---|---|---|
| `colony` | string | Scopes the list. Ignored for `Colony`, which is hive-scoped. For every other kind see [Colony scoping](#colony-scoping-and-errors): since v0.2.0 it is never "all colonies". |
| `labelSelector` | map | Exact-match label filter. Honoured by `List`, **ignored by `Watch`**. |
| `pageSize` | int32 | Clamped to a maximum of 1000. |
| `pageToken` | string | Opaque keyset cursor. A malformed token is reported as `InvalidArgument`. |

`ListMeta`, returned by every `List`:

| Field | Type | Meaning |
|---|---|---|
| `nextPageToken` | string | Empty when the page is the last one. |
| `resourceVersion` | int64 | The highest `resourceVersion` observed in this response. |

### The List then Watch handoff

This is the contract that lets a client build a complete, gap-free view.

1. `List` the kind you care about. Page through until `nextPageToken` is
   empty. Keep `listMeta.resourceVersion`.
2. `Watch(sinceResourceVersion = listMeta.resourceVersion)`.
3. Every change after the List arrives on the stream exactly once. Nothing is
   missed and nothing is double-processed.
4. While idle, the stream emits `BOOKMARK` events every 30 seconds. They carry
   no object, only a newer `resourceVersion`, so a watcher can advance its
   saved cursor without a real change.

`WatchEventType` is `ADDED`, `MODIFIED`, `DELETED` or `BOOKMARK`, mirroring
Kubernetes' watch semantics.

The handoff depends on `resourceVersion` order matching commit order, which is
why the store allocates it from a transactional counter rather than a
sequence. See [Architecture](./architecture.md#how-the-store-works).

## Colony scoping and errors

New in v0.2.0. In v0.1.0, a `List` or `Watch` with an
empty `colony` returned every Colony's resources, and writes did not check
their references. Since v0.2.0 every Agent, AgentVersion, Run, Tool and Event
read and write resolves its colony through one check
(`internal/api/scope.go`) based on the caller's principal:

- A principal bound to a Colony defaults to its own Colony when none is given
  and gets `PermissionDenied` for any other. Colony `Get` and `Apply` are
  limited to its own Colony, and Colony `List` and `Watch` return only that
  Colony.
- An unscoped principal (a hive-wide operator, or every request under
  insecure dev auth) must name a colony explicitly. An empty colony is
  `InvalidArgument`.
- A request with no principal is `Unauthenticated`.

The error codes a client can key off:

| Code | When |
|---|---|
| `InvalidArgument` | Empty colony from an unscoped principal; a name that is not a DNS-1123 subdomain; a missing object; a malformed page token. |
| `PermissionDenied` | A colony-bound principal named a different Colony. |
| `FailedPrecondition` | A write references something that does not exist: the Colony (for Agent, AgentVersion, Run and Tool), the Agent (`AgentVersion.spec.agent`, `Run.spec.agentRef`, `Tool.spec.agentRef` for `TOOL_TYPE_AGENT`), or the Run (Event `Append`). Also returned when a different spec is applied to an existing AgentVersion, or when an apply changes anything but `spec.cancel` on an existing Run, or clears `spec.cancel`. |
| `Aborted` | `ifResourceVersion` did not match the stored `resourceVersion`, including `0` for a resource that already exists. Also returned if a Run keeps changing while an apply without `ifResourceVersion` is retried. |
| `NotFound` | `Get` of an object that does not exist. |
| `Unauthenticated` | No principal on the request. |

Because Agent writes require the Colony and AgentVersion and Run writes
require the Agent, apply a Colony before its Agents and an Agent before its
versions and Runs.

## Kinds that do not exist yet

`docs/PROJECT.md` describes several more resources. None of them is
implemented, and none has a proto message:

`Session`, `ModelBinding`, `Executor`, `Credential`.
(`Policy` exists since v0.3.0. An Approval exists since v0.4.0, as a record
rather than a resource: see [Approval](#approval).)

`Run.spec.sessionRef` references a kind that has no resource behind it yet.
It is stored as a string.

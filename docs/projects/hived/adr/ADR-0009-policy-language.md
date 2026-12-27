# ADR-0009: Policy language v1

## Status
Draft. M2 builds it in steps. The `Policy` resource shipped in v0.3.0
(stored and validated). Enforcement of tools, models and limits, and approval
gates, shipped in v0.4.0. Egress rules shipped in v0.5.0 (see
"Update: egress"). See the update at the end for how the Drone's wait was
built.

## Context

An AgentVersion says what an agent wants: a model, tools, limits. Nothing yet
says what a Colony allows. `ColonySpec.policies`, `AgentVersionSpec.policies`,
`ColonySpec.model_allowlist` and `ToolSpec.risk_class` are stored and read by
nothing, and `hived approve` is a stub.

The rules need a home that is not the Drone. A Cell runs untrusted code, so a
check made there can be skipped (ADR-0001). Every request that matters already
passes through the Keeper: the Scheduler starts each attempt, the Tool Broker
makes every tool call (ADR-0007), and the Model Gateway makes every model call
(ADR-0006). Policy is evaluated at those points and nowhere else.

The first version has to be small enough to reason about. The rules people ask
for first are which tools and models an agent may use, which tool calls need a
person to agree first, and upper bounds on limits. Egress, data classes, cost
and conditions on a call's arguments come later.

## Decision

### The resource

`Policy` is a colony-scoped kind, applied like the others. A `spec` has up to
four sections, each optional:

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
```

- **Tool matchers** name a Tool resource (`tool`), optionally narrowed to some
  of an MCP server's tools (`serverTools`), or a risk class (`riskClass`). A
  matcher with both `tool` and `riskClass` is refused at apply.
- **Model matchers** name a `provider` and optionally a model `name`, both
  exact.
- **Approval rules** use tool matchers and add a `timeout` (default one hour,
  at most 24 hours). Durations use the protobuf JSON form, as in every
  manifest: `3600s`, not `1h`.
- **Limits** are ceilings on the AgentVersion's `limits` and on how many child
  Runs a Run may start.

Unknown fields are refused, as they are for every kind, so a misspelt rule
never silently allows something.

### Risk classes

`Tool.spec.riskClass` becomes a closed set: `read`, `write`, `destructive` and
`external-money`. Applying a Tool with any other value is refused. A Tool
without a risk class is treated as `destructive` by every rule that matches on
risk class, so forgetting to classify a tool never makes it less guarded.

### Which Policies apply

A Run is governed by the Policies its Colony lists and the Policies its
AgentVersion lists, together. A child Run started with `spawn_run` is also
governed by its parent's, so starting a child never escapes a rule.

An AgentVersion that names a Policy that does not exist is refused, because
AgentVersions cannot be changed later. A Colony may name one that does not
exist yet, since a Policy can only be created inside an existing Colony. A
Run scheduled while any named Policy is missing fails: a missing Policy never
means "no rules".

Policies combine so that adding one can only restrict:

- **Tools.** A tool is allowed when no Policy denies it and every Policy that
  has an `allow` list matches it. A Policy without `allow` allows everything it
  does not deny.
- **Models.** The same rule, for the AgentVersion's model.
- **Approvals.** A call needs approval if any Policy's rule matches it. The
  shortest matching timeout applies.
- **Limits.** Each ceiling is the lowest any Policy sets. An AgentVersion that
  leaves a limit unset gets the ceiling.

No Policy at all means no restrictions beyond the AgentVersion itself, which
is today's behaviour.

### When the decision is made

The effective policy is resolved once, when the Scheduler starts the Run's
first attempt, and stored with the Run. Every later attempt uses the stored
copy. A Policy changed later affects Runs scheduled after the change, not a
Run already going; to stop one, cancel it.

Policy is checked at these points, all in the Keeper:

| Where | What happens |
|---|---|
| AgentVersion `Apply` | Refused if its model is denied or a limit is over a ceiling, by the Policies known then. A convenience: the check at scheduling is the one that counts. |
| Scheduling | The effective policy is resolved and stored. A denied model or a limit over a ceiling fails the Run. |
| `ListRunTools` | Denied tools are not offered. |
| `CallTool` | A denied tool is refused again (defence in depth). A call that needs approval waits, below. |
| Model Gateway | A model the stored policy denies is refused. |
| `spawn_run` | `maxChildren` is the lower of the Broker's own cap and the policy's. |

Each refusal appends a `PolicyDenied` Event naming what was refused and the
Policy that refused it. ADR-0005 gains this type when it is built.

### Approval gates

A tool call that needs approval is recorded by the Broker as usual and is not
sent. An `Approval` is created for it, keyed by the Run and the model's call
id, with the tool, its risk class, the arguments that would be sent, the
attempt and step, and a deadline. An `ApprovalRequested` Event is appended and
the Run's phase becomes `WAITING_FOR_APPROVAL`.

- **The Drone only waits.** The Broker answers the call with an object that
  says `done: false`, and the Drone asks again, as it already does for
  `wait_run`. It cannot tell an approval from any other wait and decides
  nothing. A Cell that is lost while waiting resumes and asks about the same
  call.
- **The approver sees what will be sent.** The arguments are fixed in the call
  record before the Approval exists, so what is approved is exactly what is
  sent, once.
- **Approve** sends the call at the next ask and returns its answer. **Deny**
  answers the model with an error object carrying the reason, and nothing is
  sent. **No decision by the deadline** is a deny with the reason `expired`.
  Each appends `ApprovalDecided` with the decision and who made it.
- **Who may decide.** An operator token for the Run's Colony, or one for all
  Colonies. A Run token cannot, so no Run can approve its own call or another
  Run's. Roles within a Colony, such as an approver role, come with colony
  RBAC later.
- **The clock keeps running.** The Run's `limits.timeout` counts the time spent
  waiting. A Run that reaches it ends as it does today, and its open Approvals
  expire.
- The Run returns to `RUNNING` once it has no open Approval.

### What v1 leaves out

Egress rules (they need an Executor that enforces them, ADR-0003; added in M2
once the vibeD Executor did, see "Update: egress"), memory data classes, cost caps, per-Session budgets, conditions on a call's arguments, time
windows, and a general rule language. `ColonySpec.model_allowlist`, which
nothing ever enforced, is superseded by `models` rules and is deprecated
since v0.3.0.
`ColonySpec.executor_allowlist` stays until there is a second Executor to
choose from.

## Consequences

- Governance moves from documentation to enforcement, and stays entirely in
  the Keeper. The Drone gains no decision: waiting for approval reuses the
  wait it already has.
- Closing the risk class set is a breaking change for Tools applied with other
  values. They exist only as unenforced metadata today.
- Snapshotting the policy at scheduling makes a Run's rules predictable and
  its decisions reproducible from its record, at the cost that tightening a
  Policy does not reach Runs already going.
- A waiting Run keeps its Cell. That costs a Cell per waiting Run, which is
  acceptable while approval timeouts are hours, not days. Stopping the Cell
  while waiting and resuming it on a decision is possible later, because the
  Run already resumes from its checkpoint.
- One more resource kind, a new Run phase, an `Approval` record and
  `ApprovalService`, and three Event types, all additive.

## Alternatives considered

- **OPA/Rego or CEL from the start.** More expressive, but a general language
  makes "what does this Colony allow?" hard to answer by reading, and adds a
  dependency to the core. Typed YAML covers v1's rules; an extension point for
  a policy engine can come later without changing these semantics.
- **Re-evaluate on every call.** A tightened Policy would reach running Runs
  at once, but a Run's behaviour could change between steps and between
  attempts, and its decisions would depend on when they were made. Cancel is
  the tool for stopping a Run now.
- **Hold the `CallTool` request open until a decision.** Simpler for the
  Drone, but approvals take minutes or hours, longer than any request should
  stay open or a Cell should be trusted to stay up. Answering at once and
  letting the Drone ask again survives a lost Cell and a Keeper restart.
- **Pause the Run's clock while waiting.** Would stop an agent from timing out
  because nobody answered, but would also let a Run hold a Cell without bound.
  The approval timeout, which is shorter, is the bound that is meant.
- **Most permissive combination.** Letting a more specific Policy (the
  AgentVersion's) widen a broader one (the Colony's) would make every new
  Policy a possible hole. Only restricting makes each one safe to add.

## Update: how a held call is answered

Approval gates were built as decided above, with one change to how the Drone
is told to wait. A `done: false` object alone made the Drone ask again only
for a tool marked repeatable, and with a new call id each time, which is right
for `wait_run` and wrong for a held call. Instead `CallToolResponse` gained
`pending`: when it is true the call has no answer yet and nothing was sent,
and the Drone asks again with the same call id until it is false. The content
still says `done: false`, with the Approval's name and deadline. The Drone
still cannot tell an approval from any other wait and decides nothing.

An Approval is a record kept with the call it holds, not a resource: it is
created by the Broker, decided through `ApprovalService` (`Get`, `List`,
`Decide`), and purged with the call record. `RUN_PHASE_WAITING_FOR_APPROVAL`
is a Run with a Drone working on it, like `RUNNING`, for every check that asks
whether a Run may act.

## Update: egress

Added in M2 with the vibeD Executor, which can enforce it (ADR-0003). Since
v0.5.0.

- **What is asked for.** `AgentVersion.spec.runtime.egress` lists the external
  hosts the agent needs: lower-case host names such as `api.example.com`, or
  wildcards such as `*.example.com` over at least two labels, without a port
  or scheme, at most 64. It is part of the immutable AgentVersion.
- **What a Policy says.** A fifth section, `egress`, with `allow` and `deny`
  lists in the same form.
- **Denied unless allowed.** Unlike tools and models, egress is not granted by
  the absence of rules. A host is granted only when at least one Policy's
  `egress.allow` covers it, every Policy with an `egress.allow` list covers
  it, and no `egress.deny` entry overlaps it. So adding a Policy still only
  restricts, except that the first `allow` is what opens egress at all. The
  reason: an AgentVersion is written by whoever registers an agent, and
  network access out of a Cell is the largest thing a Run can be given. It
  should need a Colony's or an AgentVersion's Policy to say so, not only the
  agent's own declaration.
- **Matching.** `*.example.com` covers `api.example.com`, deeper names and
  narrower wildcards, but not `example.com`. A deny that overlaps a requested
  wildcard refuses the whole wildcard, because an Executor cannot grant a
  wildcard with a hole in it.
- **When.** At scheduling, against the stored copy of the Policies, like the
  model and limits checks: a host that is not granted fails the Run with a
  `PolicyDenied` Event, `what: egress`, the host as its subject, and an empty
  `policy` when no Policy allows egress. The Scheduler checks again before
  each Cell is provisioned, against the same copy. At AgentVersion apply only
  a host an existing Policy refuses is an error.
- **Enforcement** is the Executor's (ADR-0003): the granted hosts are
  `CellSpec.EgressAllow`. The vibeD Executor sends them as the job's
  `allowed_hosts`, which vibeD's egress proxy enforces over HTTP(S).
  `local-docker` cannot, so a Run granted any fails with `ErrUnsupported`
  rather than running with more or less than it was granted.

## Update: the decision seam and a central PDP (hiveD#76)

Following vibeD ADR-0003 (C.9 to C.11), the run-time decisions (offering a
tool, calling a tool and its approval rules, calling a model) go through one
interface, `internal/authz.Authorizer`, whose request has the shape of the
OpenID AuthZEN Authorization API: a subject (the Run), an action
(`tool.list`, `tool.call`, `model.call`), a resource (the tool or model) and
a context. Its default implementation, `Local`, evaluates the Run's stored
effective policy with the functions above and makes no network call, so a
hive without a PDP decides exactly as before.

With `HIVED_PDP_URL` set, `Narrowed` asks a central PDP about whatever
`Local` allows, with the evaluation endpoint for one decision and the batch
endpoint for a listing. The PDP can deny, or hold a call for an Approval
with `approval_required` in its answer's context, but it is never asked
about what a Policy denies, so it cannot widen anything. No answer within
the timeout, or an answer that is not a JSON decision, is a denial. A
decision may be cached for a configured time, which bounds how long a
revocation at the PDP takes. Denials and holds are Events naming
`pdp:<name>`; every decision is logged.

Not routed to the PDP: the checks made when a Run is scheduled or an
AgentVersion applied (a PDP sees every use anyway), the numeric limits
(ceilings do not fit a yes or no), and the labels in mindD tokens, which
vibeD ADR-0003 leaves as something the Keeper "may" ask a PDP for.


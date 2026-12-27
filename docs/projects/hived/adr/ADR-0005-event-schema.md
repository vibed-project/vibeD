# ADR-0005: Event schema

## Status
Draft

## Context

`Event` (proto/hived/v1alpha1/event.proto) is an append-only, per-Run fact
with a free-form `type` string and a `payload` Struct. M0 defined the
envelope but no vocabulary, because nothing emitted events yet. M1 adds
two emitters with different trust levels: the Keeper (Scheduler) and the
Drone (running inside a Cell). `hived events`, the future run inspector,
and any SIEM export all key off `type`, so the vocabulary needs to be
fixed before the first emitter ships, and the split of who may emit what
needs to be explicit.

## Decision

`Event.type` is a closed vocabulary of UpperCamelCase names. Adding a name
is an additive change recorded here; renaming or removing one is a new
ADR.

**Keeper-emitted** (the Scheduler and the Tool Broker are the only writers;
carries the Keeper's view of the Run):

| type | when | payload |
|---|---|---|
| `RunScheduled` | PENDING → SCHEDULING; AgentVersion resolved, policy passed | `agent_version`, `executor`; `on_behalf_of` and `on_behalf_of_iss` when the Run acts for a person |
| `CellProvisioned` | Executor returned a Cell handle | `cell_ref`, `attempt` |
| `CellLost` | Cell exited or vanished without `Finish`, or heartbeats stopped | `cell_ref`, `attempt`, `reason` |
| `RunTimedOut` | limits.timeout elapsed | `attempt`, `step` |
| `RunCancelled` | spec.cancel honoured | `attempt`, `step` |
| `ToolCalled` | a Tool Broker call returned, was repeated, or was denied (ADR-0007) | `attempt`, `step`, `call_id`, `tool`, `outcome`, `is_error`, `replayed`, `latency_ms` |
| `PolicyDenied` | a Policy refused a tool, a model or a limit (ADR-0009) | `attempt`, `what`, `subject`, `policy`, `reason` |
| `ApprovalRequested` | a Policy holds a tool call for a person (ADR-0009) | `attempt`, `step`, `call_id`, `approval`, `tool`, `risk_class`, `policy`, `deadline` |
| `ApprovalDecided` | an Approval was approved, denied or expired | `attempt`, `call_id`, `approval`, `decision`, `decided_by`, `reason`; `decided_by_iss` for a person |

**Drone-emitted** (authenticated with the Run token; the Keeper's
interceptor rejects any Event whose `colony`/`run` differ from the token's
claims, so a Drone can only write its own Run's log):

| type | when | payload |
|---|---|---|
| `RunStarted` | first step of attempt 1 | `attempt` |
| `RunResumed` | first step of attempt > 1, after loading the checkpoint | `attempt`, `from_step`, `checkpoint_ref` |
| `ModelCalled` | a Model Gateway call returned | `step`, `model`, `tokens{input,output,total}`, `latency_ms` |
| `RunCheckpointed` | checkpoint written | `step`, `checkpoint_ref` |
| `RunFinished` | `Finish` accepted | `phase`, `step`, `tokens` |

Rules:

- A Run token may append only while its attempt is the Run's current one and
  running. `RunFinished` is accepted only after `Finish` was.
- The Scheduler writes an Event after the status change it describes, not in
  the same transaction. A crash in between loses the Event, so the Run status
  is authoritative. A Run that fails has no Event of its own: its status
  message says why, and a final `CellLost` precedes it when attempts ran out.
- Payloads are summaries, never transcripts. Prompt text, tool arguments
  and tool results live in mindD's episodic block (ADR-0004); Events carry
  identifiers and counts so the Postgres event log stays small and free
  of user data by default.
- Every payload includes `attempt` where a Cell is involved, so a
  consumer can reconstruct the incarnation timeline without joining
  against Run status history.
- `seq` ordering per Run is authoritative; `ts` is informational and may
  be skewed between Keeper and Drone clocks.

## Consequences

- `internal/events` (M1) exposes one typed constructor per name above so
  the string never appears at an emit site.
- `hived events` renders `type` and a one-line summary of the payload;
  unknown types render raw, so a newer Keeper does not break an older CLI.
- Policy and approval events arrived with the Policy engine in M2 as
  additive updates to this ADR (see the updates below).

## Alternatives considered

- **Typed Event messages per kind (oneof).** Rejected for now: the
  vocabulary is still moving and a proto change per new event type is
  friction the run inspector does not need. Revisit if consumers want
  compile-time payload shapes.
- **Full transcripts in Event payloads.** Rejected: duplicates mindD's
  episodic block, grows Postgres unboundedly, and puts user content in the
  audit log by default. Consumers that need content read episodic with a
  scoped token.

## Update: ToolCalled is written by the Keeper

When the Tool Broker was built (ADR-0007), `ToolCalled` moved from the
Drone-emitted list to the Keeper-emitted one, so that a Cell cannot invent or
hide tool calls, and it gained `attempt` and `outcome`. `outcome` is
`completed` (the tool answered, perhaps with an error of its own), `failed` (the
call was not sent, or the server answered with a protocol error), `unknown` (it
may have run) or `denied`. A Run token may no longer append it.

## Update: PolicyDenied

With Policy enforcement (ADR-0009), the Keeper writes `PolicyDenied` when a
Policy refuses something: the Scheduler for a denied model or a limit over a
ceiling (the Run then fails) and, once per Run, for each declared tool a
Policy takes away; the Tool Broker for a call to a denied tool; the Model
Gateway for a call to a denied model. `what` is `tool`, `model` or `limit`,
or `egress` (since v0.5.0) when the Scheduler fails a Run for a host no Policy
grants, `subject` names what was refused, and `policy` and `reason` say which
Policy and why; `policy` is empty when no Policy allows egress at all. Arguments are not in it. `attempt` is 0 when the Run was refused
before its first attempt. A Run token may not append it.

## Update: ApprovalRequested and ApprovalDecided

With approval gates (ADR-0009), the Tool Broker appends `ApprovalRequested`
when a Policy holds a tool call, and `ApprovalDecided` is appended when the
Approval is decided: by an operator through `ApprovalService.Decide`
(`decided_by` is the operator token's subject, or a signed-in person's OIDC
subject with `decided_by_iss` their issuer, hiveD#74), or by the Keeper when the
deadline passes or the Run ends (`decided_by` is `hived-keeper`, `decision` is
`expired`). The held call's arguments are not in either payload; the
Approval holds them and is purged with the call record. A Run token may not
append either type.

## Update: decisions by a central PDP (hiveD#76)

With a central PDP configured (ADR-0009, "Update: the decision seam"), a
`PolicyDenied` or `ApprovalRequested` it causes has `policy` set to
`pdp:<name>`. A Policy's name is a DNS-1123 name and cannot contain a colon,
so a reader tells the two apart without a new field. Allowed decisions are
logged, not appended: `ToolCalled` already records every call that goes
ahead.

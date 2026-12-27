# ADR-0007: Tool Broker

## Status
Draft. Implemented in `internal/broker` (M1): MCP tools, the built-in
`spawn_run` and `wait_run`, and the `AGENT` Tool type. Per-Tool credentials
(hiveD#72) shipped in v0.5.0: see "Update: credentials".

## Context

A Run's tools do things in the world: write a file, send a message, change a
record. If a Cell contacted tool servers itself, it would need a route to them
and their credentials, and nothing outside the Cell could say which tools an
agent may use. The Keeper therefore makes every tool call for the Cell.

A tool call differs from a model call in one way that decides the design: it
may have an effect. Calling a model twice costs money. Calling a tool twice
may send two emails. Neither MCP nor HTTP gives a caller a way to ask a server
"did you already do this?". The MCP revision 2026-07-28 has no idempotency key
or deduplication rule for `tools/call`, so the caller cannot ask the server
either.

## Decision

- **Where it is served.** `ToolBrokerService` on the Keeper's API port, through
  the connect interceptor. Only a Run token may call it, for its own Run and
  attempt. The Broker also checks that the attempt is the Run's current one,
  bootstrapped and running, and that `spec.cancel` is unset.
- **What a Run may call.** The tools its frozen AgentVersion declares. A
  `ToolRef` names a Tool resource of type `MCP`, and `config.tools` lists the
  tools of that server the AgentVersion allows, separated by commas. The model
  sees them as `<tool>__<server tool>`. Nothing is allowed by default: a tool
  the server offers but the list omits is neither offered nor callable. A name
  that is not on the list is denied before any server is contacted.
- **Which servers may be contacted.** Only those inside a URL listed in
  `HIVED_TOOL_ENDPOINTS`. A Colony's operators register Tools, but the Keeper
  makes the request and hands the answer to a Cell, so without this list an
  operator could point a Tool at anything the Keeper can reach. An empty list
  allows none. Redirects are not followed.
- **Tool lists come from the server, and are not trusted.** `ListRunTools` asks
  the server and keeps only the allowed tools. A description is cut to 2 KiB, a
  schema over 16 KiB or not describing an object is dropped, and a server
  that cannot be reached makes the call fail with `Unavailable`, which a Drone
  can repeat. The manifest does not list tools: `Bootstrap` succeeds once per
  attempt and must not depend on a tool server being up.
- **A call is sent at most once.** The Broker writes a record keyed by
  (Run, step, call id) before it contacts the server. Then:
  - a repeat of a finished call returns the recorded answer, marked
    `replayed`, without contacting the server, also from a later attempt;
  - a repeat of a call that is running gets `Unavailable` and may ask again;
  - a repeat of a call that was recorded but has no answer, because the Keeper
    stopped, or the connection broke after the call was sent, or it ran out of
    time, is answered with an **unknown outcome**: the call may or may not have
    run, and it is not sent again;
  - the same key with another tool or other arguments is refused.
  This is at-most-once, not exactly-once. A call that failed before it was
  sent, or that the server answered with an error, is also recorded, so a
  repeat of it is not sent either. The model may decide to call again; that is
  a new call with a new id.
- **The client never resends.** The MCP client is built so that nothing in it
  sends a `tools/call` twice: the SDK's multi round-trip middleware is
  disabled and a server that asks for input gets a tool error, the client
  declares no capabilities and does not use Tasks, no OAuth handler is set,
  stream reconnects are off, redirects are not followed and connections are
  not reused. Tests with a server that executes a call and then drops the
  connection check that the server receives exactly one call, against the
  2026-07-28 protocol and the older initialize handshake. Annotations such as
  `idempotentHint` never enable a retry.
- **A failed connection is not an answer.** The SDK reports a request that
  failed in transit as a JSON-RPC error with code -32005. The Broker treats
  that as an unknown outcome, not as the server refusing the call.
- **The call outlives the request.** It is not cancelled when the Cell hangs
  up, so its answer is kept for the repeat. It is bounded by
  `HIVED_TOOL_CALL_TIMEOUT` (default 60 s), after which the outcome is unknown.
- **Answers are bounded.** An answer over 256 KiB is dropped and replaced by an
  error. The call ran.
- **Records hold tool content,** so they are kept apart from Events and
  deleted after `HIVED_TOOL_CALL_RETENTION` (default 30 days). A repeat after
  that is a new call. In practice a Cell repeats only the step it resumes
  from.
- **Events.** The Broker writes `ToolCalled` (ADR-0005), for every call that
  returns or is denied, not the Drone. A Cell cannot invent or hide tool calls
  in the log. The payload has identifiers, the outcome and the time taken,
  never arguments or results.

## Consequences

- An agent whose tool call has an unknown outcome has to check the effect
  another way. The message says so.
- A tool server that is down at the moment of a call makes that call id fail
  for good. The model's next call has a new id.
- The Keeper sends the request, so Cells need no route to tool servers, and no
  tool credentials are in a Cell. Until hiveD#72 the Broker sent none either:
  a tool server had to accept the Keeper without a credential, and its
  network had to allow only the Keeper. A Tool without `spec.credential`
  still gets none.
- Every call opens a new MCP session. That costs round trips and keeps no state
  between calls.
- One Keeper replica is assumed: the check for a call that is running is in
  memory.
- A child Run is not stopped when its parent ends. Cancelling a parent leaves
  its children running until they finish or time out.
- No per-tool risk class. A `BUILTIN` Tool whose `spec.builtin` is neither
  `spawn_run` nor `wait_run` is left out of the list and denied.

## Update: credentials (hiveD#72)

A Tool's `spec.credential` chooses what the Broker attaches to every request
to its server, following the stack-wide vibeD ADR-0003 (decision 8):

- `runToken`: a Run token of the calling Run (ADR-0002), minted for each
  request with a 5 minute lifetime, for the Tool's own audience
  `tool:<colony>/<tool>` or for one service audience (`routed`, `vibed`,
  `steward`, `mindd`). It carries `onBehalfOf` when the Run has it, so a
  server such as StewarD knows whose data to return. The attempt is the
  Run's stored current one, never a field of the request.
- `secret`: a named secret from the Keeper's tool credentials file
  (`HIVED_TOOL_CREDENTIALS_FILE`), with the header and scheme the file gives.

The file is the Keeper operator's, like `HIVED_TOOL_ENDPOINTS`, and decides
where each credential may go: a service audience and a secret are each
allowed for listed endpoints only, and a secret optionally for listed
Colonies only. A Colony's operators therefore cannot send a secret to, or
have a token for mindD or StewarD minted for, a server they control. The
Tool's own audience needs no entry: such a token is good only at that Tool.

The check is made before a call is recorded, so a refused call is not
"started" and can go through once the configuration allows it. The
credential is set on each HTTP request of the operation, redirects are not
followed, and its value is in no Event, call record, log line or answer to
the Cell. The Keeper's own audience, `hived`, is never sent to a tool server.

## Starting and waiting for child Runs

Some tools are served by the Keeper itself. They go through the same record as
an MCP call, so a Run's tool calls are all kept, replayed and listed as
`ToolCalled` Events the same way.

- **What a Run may start.** An `AGENT` Tool names an Agent in `spec.agentRef`.
  The model calls it by the name of the Tool, with `{input}`, and a child Run
  of that Agent is created. A `BUILTIN` Tool with `spec.builtin: spawn_run` is
  the general form: it takes `{agent, input}`, and the Agent must be named by
  an `AGENT` Tool of the same AgentVersion, or the call is denied. Without any
  `AGENT` Tool, `spawn_run` is not offered.
- **The child's name comes from the call.** It is the parent's name and a hash
  of (parent UID, step, call id). So a call that is repeated, or that ran
  before the Keeper stopped and could not save its answer, finds the child it
  already made. For these tools a record that is still "started" is run again,
  not reported as unknown, because running it again cannot start a second
  child. This is what separates them from a tool server's call.
- **Limits.** A child sets `parent_run_ref` and the label
  `hived.io/parent-run`. The tree is one level deep: a Run that has a parent is
  offered none of these tools. A Run may start at most 8 children in all
  (`broker.Config.MaxChildren`). The count and the create are one step under a
  lock, so concurrent spawns cannot pass the cap, which assumes one Keeper
  replica. Starting past the cap, or an Agent that does not exist, is a tool
  error the model sees.
- **`wait_run`.** It takes `{run, timeout_seconds}` and returns the child's
  phase, and once the child has ended, `done: true` with its result and
  message. It waits at most 20 seconds, whatever the caller asks, and answers
  `done: false` after that. The Drone asks again while it heartbeats, under a
  new call id each time, so a recorded "still running" is never served as the
  final answer. A Run may wait only on its own children; any other name,
  including one that does not exist, gets the same `not_your_child` tool error,
  so a Run cannot find out which others exist. A wait that is cut off by the
  Cell hanging up records nothing and runs again when repeated.
- **What is left to the Drone.** It decides when to start children and how to
  use their results. The Keeper only starts, bounds and reports.

## Alternatives considered

- **Retry when the connection breaks.** Rejected: the work may be done.
- **Retry tools marked idempotent.** Rejected: the mark comes from the server
  being called, and a server may be wrong or hostile.
- **Exactly-once through a key sent to the server.** Not possible without a
  rule every server follows. MCP has none.
- **Let the Cell call tool servers.** Rejected: it would hold their
  credentials and routes, and nothing could enforce the allowlist.
- **List all of a server's tools.** Rejected: a server that adds a tool later
  would add it to every agent that uses the server.

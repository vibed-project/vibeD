# ADR-0006: Model Gateway

## Status
Draft. Implemented in `internal/gateway` (M1).

## Context

A Drone needs a model. If it called a provider itself, the provider's
credential would have to be inside the Cell, where agent code can read it, and
nothing outside the Cell could enforce which model is used or how much is
spent. A Cell also has no route to the internet.

Agent code speaks the OpenAI chat completions API through many libraries, so
that is the interface worth offering. It is plain HTTP and JSON, not one of the
Keeper's connect services.

## Decision

- **One endpoint:** `POST /v1/chat/completions` on the Keeper's API port,
  non-streaming. `RunManifest.model_gateway_url` is the base URL, ending `/v1`.
- **Own authorization.** The endpoint is outside the connect interceptor. It
  accepts only a Run token, and only while the token's attempt is the Run's
  current one, bootstrapped and running, and `spec.cancel` is unset. The Run
  and Colony come from the token. A request has no field that names a Run.
- **Frozen model.** `model` must equal `spec.model.name` of the AgentVersion
  the Run is executing. `spec.model.provider` selects a configured provider.
  `spec.model.params` override what the Cell sends; only sampling settings,
  output limits and `reasoning_effort` are accepted there.
- **Requests are rebuilt, not forwarded.** Only listed fields are accepted, and
  the provider is sent a fresh encoding of what was checked, which also
  settles repeated JSON keys. Unknown fields are refused, because a provider
  may use one to pick a fallback model, multiply the output, store the
  request or run a tool itself, past the Tool Broker. Only `function` tools are
  allowed. Content is text or inline `data:image/` images: a remote image URL
  would make the provider fetch an address chosen in a Cell, a way out of a
  Cell that has none.
- **Replayed replies.** A client sends replies back as history. Null fields,
  and an assistant message's `reasoning`, `reasoning_content`, `thinking`,
  `annotations`, `audio` and tool call `index`, are dropped, not refused. They
  never reach the provider, so a provider that needs its reasoning replayed
  does not get it.
- **Credentials** stay in the Keeper, read from a file. A key is sent only over
  https or to loopback, redirects are not followed, and no provider error
  message reaches a Cell, since a provider may quote the key it rejected.
- **Ledger.** Usage is recorded per Run, over all attempts, in its own table.
  `RunStatus.tokens` shows a copy, and counts reported by a Drone are ignored
  when the gateway is on.
- **Budget.** `limits.max_tokens` bounds a Run's total tokens. One call per Run
  runs at a time (others get 429 `call_in_progress`). A call is refused once
  the total has reached the limit (403 `run_token_budget_exhausted`), and the
  reply is capped at what is left, using `max_tokens` unless the Keeper is
  configured for `max_completion_tokens`. A Run therefore passes its budget by
  at most the input of its last call, provided the provider honours the cap.
- **Nothing is free by accident.** A call runs to completion even if the Cell
  hangs up. A reply whose usage cannot be recorded is withheld. If a provider
  reports no usable counts, or a call fails after it may have run, bytes are
  counted as tokens, which is an upper bound. In the second case only the
  request is counted.
- **No retries.** A retried call is billed again; the caller decides.
- **`limits.max_cost` is refused** at apply, and fails a Run whose stored
  AgentVersion sets it, because there is no price table to enforce it with.
- **Providers:** an OpenAI-compatible API, and `fake`, which calls nothing and
  picks a scripted reply by the number of assistant messages in the request,
  so a resumed Run gets the same continuation. A script may be kept per model
  name, a reply may be delayed, and a reply may quote a field of the latest
  tool result, which is what lets a scripted Run pass a child Run's name from
  `spawn_run` to `wait_run`. All of it reads only the request, so a replayed
  request still gets the same reply.

## Consequences

- A library that sends a field outside the list gets a clear 400 and has to be
  configured not to, or the list has to grow, which is a decision about what
  that field can reach.
- One call at a time means a Run cannot fan out model calls. Child Runs can.
- The budget assumes one Keeper replica. If the Keeper stops during a call,
  or does not finish it within its shutdown time, that call is not counted.
- Counting bytes can exhaust a small budget quickly with a provider that
  reports no usage.
- There is no limit on how often a Run without `max_tokens` may call, and no
  limit across Runs, so provider spending limits still matter.
- The gateway does not write `ModelCalled` Events; ADR-0005 gives that to the
  Drone. The ledger, not the Event log, is the record of spending.

## Alternatives considered

- **Credentials in the Cell.** Rejected: agent code could use or leak them, and
  no limit could be enforced.
- **Forwarding requests and blocking known-bad fields.** Rejected: a new
  provider field would be allowed until someone noticed it.
- **Reserving an estimate before each call** to allow parallel calls. Rejected
  for M1: input tokens are only known afterwards.
- **A price table for `max_cost`.** Deferred: prices belong with
  `ModelBinding`, which does not exist yet.

## Update: Run tokens for routeD (vibeD ADR-0003)

routeD can require a Keeper-signed Run token on its model API (routeD
ADR-0028). With `HIVED_MODEL_AUTH=routed` the Gateway sends one per call,
for the audience `routed` and the Run that made the call, in place of a
provider key. The provider key moves to routeD, which never forwards the Run
token. The Gateway stays the only place a model call leaves the hive, and
the Cell still holds only its token for the Keeper.


# ADR-0030: A central PDP may narrow model tiers per caller

## Status

Accepted (2026-12-27). Part of the stack-wide identity design (vibeD
ADR-0003, section C; routeD#84). Builds on ADR-0028 (Run tokens) and keeps the
restriction-only rule of ADR-0007.

## Context

Organisations that already run a policy decision point (OpenFGA, OPA, Cedar, a
commercial PDP) want every project to ask it, so a rule lives in one place and
a revocation applies at once. ADR-0003 allows that as an option on one seam
and fixes the terms: the PDP only narrows what the token and local policy
allow, it fails closed, answers may be cached for a configured time, each
decision is attributable, and the default configuration makes no network call
to authorize a request.

In routeD, "what the token allows" is the set of tiers the matched
RoutingPolicy and its hard constraints leave. A PDP can say a given Run, Colony
or person may not use some of them (for example no non-EU tier for one
Colony).

## Decision

### Opt-in, off by default

The PDP is used only when `--pdp-url` (`ROUTED_PDP_URL`) is set. Without it no
code runs on the request path, no network call is made, decisions carry no
`pdp` field and goldens do not change. Setting it requires Run-token
authentication (ADR-0028) and inline mode, or the router refuses to start: the
PDP is asked about a verified Run, and without one every request would be
denied.

### The question

One batch call per forwarded request to the OpenID AuthZEN Authorization API
1.0, `POST <url>/access/v1/evaluations`, with `evaluations_semantic:
execute_all`. routeD always uses the batch endpoint, also for a single tier,
which keeps one code path; the single-evaluation endpoint is not used.

- `subject`: `{type: "run", id: "<hive>/<colony>/<run>", properties: {hive,
  colony, run, attempt, agent?, agentVersion?, onBehalfOf?: {iss, sub}}}`, all
  from the verified token (ADR-0003 invariant 2). Nothing the caller chose,
  such as `X-Routed-*` headers, becomes a subject property.
- `action`: `{name: "use"}`.
- `evaluations[]`: one `resource` per tier the matched policy could pick (its
  candidates and its fallback tier), `{type: "model_tier", id: <tier>}`.
- `context`: `{service: "routed", path, requestedModel}` (the alias,
  length-capped).

Never sent: prompt content, the token, or any credential of the caller.
routeD presents its own bearer credential to the PDP when
`--pdp-credential-file` is set.

### The answer narrows

A response must hold exactly one boolean `decision` per tier asked, in order.
`decision: false` puts the tier in a `denied` set. The engine receives it as
`DecisionInput.denied_tiers` and eliminates those tiers with the new reason
`pdp.denied`, in the hard-constraint step and again for the fallback tier, so
the fallback cannot be a way around it. The set can only remove candidates: a
`true` decision adds nothing, a tier the policy or data class already removed
stays removed, and the PDP is never asked about tiers outside the policy's
candidates. `crates/decision` stays pure; the network call is in the ingress.

If every candidate and the fallback are removed, the outcome is `BLOCK`: the
usual `403` `routed_policy_blocked` OpenAI envelope, with the PDP's reason
appended to `message` and `pdp.denied` in `reasons`.

### Failure is denial

No answer within `--pdp-timeout-ms` (default 500), a connection error, an
error status, a body that is not a well-formed evaluations response, or a
count that does not match the request: every tier asked about is denied, the
decision's `pdp.result` is `error` with the failure class as reason, and the
request is blocked. A forwarded request without a verified Run is also denied
when a PDP is configured. Errors are not cached.

### Cache

`--pdp-cache-secs` (default 0, off) reuses an answer for that long. The key is
the SHA-256 of the whole request body, so a different Run, person, tier set,
path or model alias is a different entry. The cache holds at most 4096
entries; when full it drops expired ones and, failing that, clears. A
revocation therefore applies within the TTL.

### Audit

An authenticated decision that consulted the PDP gains `pdp`:
`{result: allow | narrowed | deny | error, denied: [tier], reason?, cached?}`.
The reason is the PDP's `reason_user`, `reason_admin` or `reason` text, with
control characters removed and capped at 200 characters. It appears in the
decision JSON, the decision journal, the span (`routed.pdp.*`) and the
`routed.decision` log line (`pdp`, `pdp_reason`).

`routedctl explain` can simulate an answer: `overrides.json` accepts
`deniedTiers`, and `examples/028-route-pdp-denies-a-tier` is the golden for
`pdp.denied`.

### Scope

- Forwarded requests of inline mode only. `/v1/decide` is a service API
  (ADR-0020) with no Run, and extproc does not verify tokens (ADR-0028), so
  neither consults the PDP. A request routeD passes through (an alias no
  policy routes) has no tier to remove and is not sent to the PDP.
- The PDP call happens before classification and adds its latency to the
  request. Overlapping it with classification is a possible later change.

## Consequences

- Standalone and hiveD-only deployments are unchanged.
- A central policy can restrict model tiers per Run, Colony or person without
  touching RoutingPolicies, and a compromised or misconfigured PDP cannot route
  a request anywhere the policy excluded. It can deny service.
- With the PDP on, a PDP outage stops model traffic. That is the fail-closed
  rule of ADR-0003; operators size the timeout and the cache for it.

## Alternatives considered

- **Ask once per tier.** Rejected: N calls on the hot path. The batch
  endpoint does it in one.
- **Let the PDP return a preferred tier.** Rejected: that would let it widen
  or steer, and AuthZEN answers permit or deny.
- **Fail open on PDP errors.** Rejected by ADR-0003.
- **A PDP check inside the `Authenticator` trait.** Rejected: the trait is
  synchronous and runs before the body is read, while the question needs the
  matched policy's tiers. The authenticator still supplies the identity.

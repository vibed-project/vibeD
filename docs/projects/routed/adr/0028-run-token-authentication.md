# ADR-0028: Run-token authentication on the forwarding path

## Status

Accepted (2026-12-27). Part of the stack-wide identity design (vibeD
ADR-0003, routeD#82). Refines ADR-0020, which left the forwarding path to the
gateway behind the router.

## Context

ADR-0020 gave the decision APIs an authentication seam and deliberately left
the forwarding path (`/v1/chat/completions` and the rest of `/v1`) open: end
users authenticate at the gateway, which owns those credentials (ADR-0001).
That stays true for a standalone router. In a hiveD stack it leaves two gaps.
Whoever can reach routeD spends model budget, and a decision cannot say which
Colony or Run asked, so cost and routing audit cannot be joined to the Run
that caused them.

hiveD's Keeper already issues the credential that answers both: a PASETO
v4.public Run token, signed with Ed25519, that verifiers check offline with
the Keeper's public key (hiveD ADR-0002). The shared token contract adds one
claim for this: `aud`, one value per service. routeD's value is `routed`.

## Decision

### Opt-in, off by default

Run-token authentication is on only when the router is given a key source:
`--run-token-keys-file` (`ROUTED_RUN_TOKEN_KEYS_FILE`) or
`--run-token-keys-url` (`ROUTED_RUN_TOKEN_KEYS_URL`). Without either, nothing
changes: no new code runs on the request path, the `Authorization` header goes
to the gateway as before, and decisions carry no new field.

### What a token must be

A new crate, `routed-authn`, verifies a token without calling anyone:

- PASETO `v4.public`, Ed25519, unpadded base64url, at most 8 KiB. The footer is
  JSON with a `kid`; it is only used to choose a key, and the signature, which
  covers it, is checked before any claim is read.
- `iss` is `hived-keeper`, `use` is `run`, `aud` is the string `routed`. A token
  for another service (`vibed`, `steward`, `mindd`, `tool:<colony>/<tool>`),
  an operator or bootstrap token, and a token with an array or no `aud` are
  all refused.
- `exp` and `nbf` are required RFC 3339 times, checked with 60 seconds of
  clock skew.
- `hive`, `colony`, `run` are non-empty, at most 253 bytes and free of control
  characters; `attempt` is at least 1. With `--run-token-hive` the token's
  hive must match too.
- `onBehalfOf` and `onBehalfOfIss` come as a pair or not at all. They are
  verified and parsed, but not recorded in decisions: a person is personal
  data, and the Run id joins to them in the Keeper's own records.
- The `kid` is not trusted as advertised: routeD derives each key's name from
  its public key the way hiveD does (`k-` plus 8 bytes of the SHA-256, in hex)
  and indexes by that.

Verification uses `ring` for Ed25519, which the router already links through
rustls, so the check adds no new cryptographic dependency.

### Keys

Keys come from a file (one hex key per line as in hiveD's
`HIVED_TRUSTED_KEYS_FILE`, or the Keeper's `hived-keys.json`), from the
Keeper's `/.well-known/hived-keys.json`, or both; the live set is the union.
Startup fails if they cannot be read. A background task re-reads them every
`--run-token-keys-refresh-secs` (default 300) and, at most every 15 seconds,
when a token names a key routeD does not have, so a rotation is picked up
without waiting a full interval. A failed refresh keeps the previous set;
keys are never dropped because a fetch failed. During rotation the Keeper
publishes the old key until its tokens have expired, so the set stays valid.

### Enforcement

`AppState::with_forward_authenticator` attaches an `Authenticator` (the
ADR-0020 trait) to the forwarding path. It runs first in the inline proxy
handler, before routing, body reads or classification, for every forwarded
request: decision paths and the verbatim `/v1` pass-through alike, because all
of it spends gateway budget. `/healthz`, `/readyz`, `/metrics` and the
decision API keep the rules of ADR-0020.

A refusal is a `401` with the OpenAI error envelope (`type:
invalid_request_error`, `code: unauthorized`) and a short reason that names
the class of failure and never the credential. Refusals count in
`routed_requests_rejected_total{name="unauthenticated"}` and log once at
`warn` with the reason class.

The `Authenticator` trait gains `consumes_authorization()`, default `false`.
For the Run-token authenticator it is `true`, and routeD then drops the
caller's `Authorization` header before forwarding: a credential for routeD is
not for the gateway behind it, and a gateway that logs headers would otherwise
hold a replayable token. So the gateway can still be authenticated,
`--upstream-authorization-file` (`ROUTED_UPSTREAM_AUTHORIZATION_FILE`) holds a
key that routeD sends upstream as `Authorization: Bearer <key>` (read at
startup, sensitive in memory, never logged).

### Recording the caller

An authenticated decision gains an optional `caller` object:
`{hive, colony, run, attempt, agent?}`. It appears in the decision JSON, the
decision journal, the span (`routed.caller.*`) and the `routed.decision` log
line (`hive`, `colony`, `run`, `attempt`). It is absent, not empty, when the
caller is anonymous, so the default output is byte for byte what it was and
the goldens do not change. It is not a metric label: Runs are unbounded.

### Scope and limits

- Inline mode only. `--mode extproc` with a key source configured refuses to
  start, rather than run with a check that does nothing; there, authenticate
  at Envoy. Supporting it is a follow-up.
- Policy scope matching still reads `X-Routed-Tenant` and `X-Routed-Agent`,
  which the caller chooses (ADR-0007). They can only narrow. Deriving them from
  a verified token is a separate decision.
- No per-token revocation: a token is good until it expires. Removing the
  signing key from the key set revokes everything it signed.

## Consequences

- Standalone routeD is unchanged: no new flags are needed, the default build
  gains one small crate, and `ring` is already in the tree.
- A hiveD stack can require that every model call carries a Run, and see which
  Run each decision, cost and trace belongs to.
- The gateway behind routeD needs its own credential via
  `--upstream-authorization-file` when it requires one, because the caller's
  header no longer reaches it.
- Tokens are bearer secrets: serve routeD over TLS beyond one host.

## Alternatives considered

- **Reuse the `/v1/decide` authenticator slot.** Rejected: the decision API is
  called by gateways and tools, not by Runs, and the two want different
  credentials. A second slot keeps ADR-0020 behaviour exactly as it was.
- **A PASETO crate, or `ed25519-dalek` directly.** Rejected: the verifier is
  a fixed, small construction (a pre-authentication encoding and one Ed25519
  check) that `ring` already provides, and it is tested against a token minted
  by go-paseto, the library the Keeper signs with. `ed25519-dalek` was tried
  first and dropped: it pulls in `curve25519-dalek`, which carries
  RUSTSEC-2026-0620 today and would fail `make deny` for code routeD does not
  need.
- **Forward the Run token to the gateway.** Rejected: it is routeD's
  credential, with an audience that says so.
- **Put hive, Colony and Run in metric labels.** Rejected: unbounded
  cardinality. They are on spans, logs and the journal.

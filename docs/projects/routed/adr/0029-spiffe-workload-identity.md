# ADR-0029: SPIFFE workload identity

## Status

Accepted (2026-12-27). Part of the stack-wide identity design (vibeD
ADR-0003, routeD#83). An option: off by default.

## Context

ADR-0003 in vibeD separates which service is calling from which person and
Run it acts for. For the first question the default is bearer tokens and TLS
where a hop crosses a host. Platforms that run SPIRE or another SPIFFE
implementation want services to prove who they are with SVIDs and mTLS
instead of network position or shared secrets, and want peers authorized by
SPIFFE ID. routeD's decision API and ingress had no peer identity at all
(ADR-0020), and a decision could not name the service that asked.

## Decision

### Opt-in

SPIFFE is on only when `--spiffe-socket`, `--spiffe-trust-domain` and
`--spiffe-allowed-ids` are set (`ROUTED_SPIFFE_*`). With none of them nothing
changes: the listener is plain HTTP, no new code runs on the request path,
and decisions carry no new field. A partial configuration, an empty allowlist
or an allowed ID outside the trust domain stops startup. Inline mode only:
`--mode extproc` refuses to start with SPIFFE set.

### Workload API

The new crate `routed-spiffe` is a small client for the SPIFFE Workload API
over its unix socket (`FetchX509SVID`, `FetchJWTBundles`), generated from the
subset of the public proto the crate carries. Each request carries
`workload.spiffe.io: true`. Two background tasks follow the streams and swap
new material in as it arrives; a broken stream is retried with backoff and
the last good material stays in use. Startup waits for the first X.509-SVID
(`--spiffe-ready-timeout-secs`, default 30) and fails without one.

No existing SPIFFE crate was used: the surface is two streaming calls plus the
JWT check, routeD runs `ring` as its only crypto provider (two providers in
one process break tonic and kube), and a hand-written client keeps the
dependency graph, and what `make deny` has to vouch for, small.

### mTLS

The router serves the inline ingress and the decision API over TLS with its
X.509-SVID. A client certificate is optional at the handshake but, when
presented, must chain to the trust domain's bundle (an expired or foreign one
fails the handshake). Optional, because the kubelet's probes and JWT-SVID
callers have no certificate; identity is enforced per request, not per
connection. Federated bundles are ignored: only the configured trust domain
is trusted.

The peer's SPIFFE ID is read from the verified leaf certificate by the
transport, never from a header: exactly one URI SAN, a valid SPIFFE ID of the
trust domain, and not a CA certificate. It reaches the `Authenticator` as a
request extension (`Peer`) set by the TLS accept path, through a new default
method `authenticate_peer`, so existing authenticators are unchanged.

### Authorization

The allowlist is exact SPIFFE IDs. A caller with a verified ID not on it gets
`403`; no identity gets `401`; both in the OpenAI error envelope. Suggested
IDs: `spiffe://<td>/routed/<instance>` for routeD, and the Keeper is
`spiffe://<td>/hived/<hive>/keeper`.

- **Decision API** (`/v1/decide`, `/v1/feedback`): the certificate, or a
  JWT-SVID in `Authorization: Bearer`.
- **Forwarded model API**: when SPIFFE is configured it is gated too, by the
  certificate only. There `Authorization` belongs to the gateway, or to a Run
  token (ADR-0028): the SVID authenticates the hop, the Run token says for
  whom (ADR-0003 A.4). When both are configured the forwarding path needs
  both, and the decision records `spiffeId` and `caller` together. A JWT-SVID is
  not accepted on that path.
- `/healthz`, `/readyz` and `/metrics` stay open (ADR-0020).

### JWT-SVIDs

Verified offline against the JWT bundle of the trust domain: `ES256`,
`ES384`, `RS*` and `PS*` only, so `none`, HMAC and EdDSA are refused; the key
found by `kid` must be of the kind `alg` names; the signature is checked
before any claim; `aud` must contain `routed`; `exp` is required and `nbf`
checked, with 60 seconds of skew; `sub` must be a valid SPIFFE ID of the trust
domain. Errors never carry the token.

### Recording the caller

An authenticated decision gains an optional top-level `spiffeId`. It appears
in the decision JSON, the decision journal, the span (`routed.caller.spiffe_id`)
and the `routed.decision` log line (`spiffe_id`). Absent, not empty, when
SPIFFE is not used, so default output and the goldens are unchanged. It is
not a metric label.

## Consequences

- Standalone routeD is unchanged. The chart gains `probeScheme` (default
  `HTTP`); set `HTTPS` when SPIFFE is on, because the port then speaks TLS.
- With SPIFFE the certificate is the only identity on the forwarding path: a
  caller without one cannot use it, whatever token it holds.
- Revocation is as fast as the agent: an ID leaves the allowlist at the next
  restart, a CA leaves the bundle when the agent pushes it.
- The allowlist is static configuration. A central policy decision point is
  the next layer (routeD#84), and only ever narrows.

## Alternatives considered

- **Require a client certificate at the handshake.** Rejected: probes and
  JWT-SVID callers have none, and a connection-level refusal cannot return
  the OpenAI error envelope.
- **Read the caller's ID from a header set by a mesh sidecar.** Rejected: a
  header is a field the caller chose (ADR-0003, invariant 2).
- **Accept JWT-SVIDs on the forwarded API.** Rejected: it collides with the
  gateway's and the Run token's use of `Authorization`.
- **A SPIFFE crate.** Rejected, as above.
- **mTLS with static certificate files** (the snapshot stream's model,
  ADR-0021). Kept for that stream; it does not give SPIFFE IDs or rotation
  from an agent.

## Not covered

- Ext_proc mode and the operator's own listeners.
- Calling out over mTLS with the SVID (routeD's upstream and snapshot client
  keep their existing credentials).
- Federated trust domains.

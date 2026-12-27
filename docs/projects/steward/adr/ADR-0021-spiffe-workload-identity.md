# ADR-0021: SPIFFE workload identity (option)

## Status
Accepted (2026-12-27). Issue #26. Revisits
[ADR-0015](ADR-0015-hived-run-tokens.md), which left SPIFFE IDs out of
M4. StewarD's part of vibeD's ADR-0003, "Identity and authorization
across the stack" (proposed in vibed-project/vibeD#249), option A.2.

## Context
A hiveD Run proves who it is with a run token signed by its Keeper
(ADR-0015). The token says which Run, agent and, later, person a read is
for. It does not say which service sent the request: whoever holds a
valid token can present it from anywhere the main listener is reachable.

Platforms that run SPIRE, or another SPIFFE implementation, give every
service an X.509-SVID from the Workload API and want services to prove
who they are with mTLS, not with network position. ADR-0003 asks each
project to offer this as an option, off by default, with the Keeper as
`spiffe://<trust-domain>/hived/<hive>/keeper`. SPIFFE identifies
services, never Cells or sandboxes, and does not replace the run token.

## Decision
- **Off by default.** Without a `spiffe` block nothing changes: no
  second listener, no Workload API, and hives keep working as in
  ADR-0015.
- **A second listener for Keepers.** With `spiffe` (trust domain,
  Workload API socket, listen address), `serve` also listens for mTLS
  with StewarD's X.509-SVID from the Workload API. The source follows
  rotation: the next handshake uses the new SVID. Start-up waits up to
  30 seconds for the first SVID, which must be in the trust domain, and
  otherwise fails. The listener serves only `/mcp`, `/healthz` and
  `/readyz`: no web UI, no `/v1`, no cookies.
- **Only configured Keepers get through the handshake.** A client SVID
  must verify against the trust domain's bundle and its ID must be the
  `spiffe_id` of a trusted issuer (`trusted_issuers[].spiffe_id`, in the
  trust domain). Any other peer, an expired SVID or no certificate fails
  the handshake. A `spiffe` block with no such ID is a configuration
  error.
- **A run token is still required.** The SVID says which service is
  calling; the run token says for which Run and, through its binding,
  for which user. All of ADR-0015's checks still apply.
- **A hive with a SPIFFE ID reads only over mTLS from it.** Its run
  tokens are an unknown credential on the main listener, and over mTLS
  from any other peer. Over mTLS, client keys and tokens of hives
  without a SPIFFE ID are unknown too. Hives without one keep using the
  main listener.
- **The peer comes from the handshake.** The mTLS listener sets the
  verified peer ID on each request itself, replacing any header of the
  same name. The main listener never reads it. No access decision
  depends on a field the caller chose (ADR-0003, invariant 2).
- **Logs, not the ledger.** The start-up log names StewarD's SVID and
  the accepted peers, and each mTLS request logs its peer. The ledger
  records the read as before (client `hived:<agent>@<version>`, session
  the Run); its format does not change.

## Options considered
- *JWT-SVIDs as bearer tokens.* ADR-0003 accepts them wherever a
  service bearer token is accepted today. StewarD accepts no service
  bearer tokens: agents present client keys or run tokens, which name a
  user or a Run, not a service. A JWT-SVID would add a credential that
  says less. Not accepted.
- *mTLS on the main listener.* People's browsers have no SVIDs, and an
  ingress usually terminates TLS before StewarD. A separate listener
  keeps the main path unchanged.
- *Accept a hive's tokens on both listeners.* Then the SPIFFE ID would
  prove nothing: a stolen token would still work over the main
  listener.
- *Record the peer ID in the ledger.* It would change the ledger's
  record and hash rule (ADR-0004, ADR-0018) for something that is the
  same for every read of a hive. Logged instead.
- *Fetch the Keeper's key set as a SPIFFE bundle.* StewarD fetches no
  keys (ADR-0014, ADR-0015); keys stay configured.

## Consequences
- hiveD's Keeper (or its Tool Broker) must call StewarD's mTLS address
  with its SVID (hiveD#75); until it does, nothing uses this.
- An operator who adds `spiffe_id` to a hive moves that hive's reads to
  the mTLS listener at once: Keepers still calling the main address get
  nothing.
- The Helm chart can mount the Workload API socket from the SPIFFE CSI
  driver or a host path, and opens the mTLS port in its NetworkPolicy.

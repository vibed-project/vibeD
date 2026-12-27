# ADR-0002: Identity and capability tokens

## Status
Draft. Issuance, verification and API authorization are implemented in
`internal/identity` and `internal/api` (M1). The Scheduler issues bootstrap
tokens, and `DroneService` issues Run tokens and, when mindD is configured,
mindD tokens (ADR-0004).

## Context

Every Run needs two related but distinct things once the Scheduler exists
(M1): an **identity** the Drone can present to the Keeper and to the Model
Gateway / Tool Broker, and a **capability** it can present to mindD to
scope what memory it may read or write. Both need to be short-lived,
verifiable without a round trip to the issuer wherever possible, and safe
to hand to code running inside an untrusted Cell. This decision needs to
be made before the proto is finalized, because the claim names show up in
`Run.status.identity` and constrain what the Scheduler and mindD client
build in M1.

## Decision

- **Token format: PASETO v4.public** for both Run identity tokens and
  mindD capability tokens. `v4.public` (asymmetric, Ed25519) rather than
  `v4.local` (symmetric) so that every verifier (the Drone, mindD, the
  Tool Broker) only needs the Keeper's **public** key, never a shared
  secret. This is also format-compatible with mindD's existing token
  story: mindD already verifies PASETO v4 tokens against a configured
  public key (see ADR-0004), so no new verification machinery is needed
  on that side.
- **The Keeper is the sole issuer** of every token. Neither the Drone nor
  any Executor mints tokens.
- **Two issuers, two keys.** Tokens the Keeper itself verifies carry
  `iss: hived-keeper`. mindD capability tokens carry `iss: mindd`, because
  mindD requires that value, and are signed with a separate key. The Keeper
  therefore never accepts a mindD token as its own.
- **Keeper token claims**: the standard `iss`, `sub`, `aud`, `iat`, `nbf`,
  `exp` and `jti`; `use` (`operator`, `bootstrap` or `run`); `hive`; and, as the kind
  requires, `colony`, `allColonies`, `agent`, `agentVersion`, `run`,
  `session`, `parentRun` and `attempt`; and, for a Run that acts for a
  person, `onBehalfOf` and `onBehalfOfIss`. A verifier refuses a token whose
  claims are incoherent for its `use`, or whose `hive` is not its own.
- **One audience per token.** `aud` names the one service a token is for:
  `hived` (the Keeper's own APIs), `routed`, `vibed`, `steward`, `mindd`, or
  `tool:<colony>/<tool>`. The Keeper mints a separate Run token for each
  service it calls for a Run, and every verifier refuses a token for another
  audience, so a token a tool server receives cannot be replayed against
  mindD, StewarD or the Keeper. Every token a Cell holds is for `hived`. The
  Keeper alone accepts a token without `aud`, which only a Keeper from before
  the claim issued, until the longest such token has expired. The contract
  other services implement is the website's Authentication page; it follows
  the stack-wide vibeD ADR-0003.
- **On whose behalf** (hiveD#63). `onBehalfOf` is the OIDC `sub` of the
  person a Run acts for and `onBehalfOfIss` their issuer URL: both or
  neither, in every bootstrap and Run token of every attempt, and never in an
  operator token. People are identified across the stack by `(iss, sub)`
  (vibeD ADR-0003), so the issuer is carried from the start rather than
  assumed to be shared. The Keeper fixes the value once, in
  `Run.status.onBehalfOf`, when the Run is created: the signed-in person who
  creates it, else the Agent's `spec.onBehalfOf`, else nobody. A binding
  decides whose data other services hand the Run, so only a hive-wide
  operator, or the person themselves, may set one. A child Run inherits its
  parent's value; it cannot drop or replace it. No request field sets it.
- **Operator tokens** manage resources and cannot act as a Drone. Each is
  confined to one Colony unless issued explicitly for all of them. The
  default lifetime is 8 hours and the longest is 7 days, which verification
  enforces as well as issuance. `hived-keeper token issue` signs them with the
  signing key itself, so access to that key is full authority over the hive.
  They remain the credential for automation.
- **People** (hiveD#74). With `HIVED_OIDC_ISSUER` set, the Keeper also accepts
  an OIDC ID or access token from that one issuer as an operator credential,
  and the Principal names the person by `(iss, sub)`. The Colony comes from
  one claim (`hived_colonies` by default): exactly one Colony, or `*` for all,
  so a person maps onto the same two scopes as an operator token. Several
  Colonies per person would need a principal with a set of Colonies, which
  every check that reads "no Colony" as "every Colony" would have to learn
  first; it is left for later. The JWT is checked with the issuer's
  published keys, its `iss`, its `aud` and its lifetime with the same 60 s
  skew; PASETO and JWT are told apart by form, so neither verifier sees the
  other's tokens. JWT's algorithm choice is the issuer's here, not hiveD's:
  `none` and HMAC are never accepted. Discovery happens on first use, and
  while the issuer is unreachable OIDC tokens are refused. `hived login`
  uses the device grant and keeps the token per Keeper.
- **Bootstrap tokens** (at most 15 minutes) may only call
  `DroneService/Bootstrap`. Single use per attempt is enforced by that
  handler, not by the token.
- **Run tokens** (at most 24 hours, refreshed for longer Runs) may call
  `DroneService/Heartbeat` and `Finish`, the Tool Broker, the Model Gateway,
  and `EventService/Append` with the Drone-emitted types of ADR-0005.
- **Authorization is default deny.** Every procedure needs an explicit rule.
  The interceptor confines bootstrap and run tokens to their own Colony, Run
  and attempt, and refuses them every streaming RPC. Checking that the
  attempt is still the Run's current one needs the stored Run, so it belongs
  to the handlers: `DroneService`, `EventService/Append` and the Model Gateway
  (ADR-0006) do it, and the Tool Broker must when it is built.
- **Cell token lifetimes.** A bootstrap token outlives the bootstrap timeout
  (2 minutes) by one minute. A Run token lasts one hour, and `Heartbeat`
  returns a new one once less than half of that is left. Replacing an attempt
  does not revoke its tokens: the attempt check is what stops them.
- **mindD capability tokens** list exact `block/name` namespaces and exact
  `block.verb` operations. Wildcards, bare verbs and `admin.*` are refused at
  issuance, so a token never covers a namespace or operation nobody listed.
- **Key rotation**: each signing key has a `kid`, derived from its public key
  and carried in the PASETO footer. The Keeper serves the public keys it
  trusts at `/.well-known/hived-keys.json`. To rotate, start the Keeper with
  the new signing key and list the previous public key in
  `HIVED_TRUSTED_KEYS_FILE` until the old tokens have expired. The Keeper
  reads keys at startup, so changing them needs a restart. External verifiers
  can follow by fetching the key set.
- **No per-token revocation in M1.** To cut access early, remove the signing
  key from the trusted set, which invalidates every token it signed.
- **Insecure dev auth** (`HIVED_INSECURE_DEV_AUTH=true`) accepts every
  request. It is off by default, cannot be combined with keys, and without
  either it or a signing key the Keeper does not start.

## Update: SPIFFE workload identity (hiveD#75)

Following vibeD ADR-0003 (A.2, A.3), SPIFFE is an option, off unless
`HIVED_SPIFFE_TRUST_DOMAIN` is set. The Keeper's SVID,
`spiffe://<trust-domain>/hived/<hive>/keeper` by default, comes from the
Workload API and identifies the Keeper as a service; it does not replace any
token, which still says for whom a request is made. The Tool Broker, the
Model Gateway and the vibeD Executor present it to the endpoints the
operator's peers file lists, each with the SPIFFE IDs its server may have,
and such an endpoint is never called without mTLS. Cells get no SVID,
because the agent's code could read it; the Keeper's components present the
SVID on their behalf.

The token key set is also served as a SPIFFE bundle, with each Ed25519 key
marked `jwt-svid`, the only use SPIFFE readers keep for a JWKS key that is
not a certificate. It is the Keeper's key set in another format, not a trust
domain bundle, and must not be federated as one.

The Keeper's API is not served over mTLS and accepts no JWT-SVID: Cells and
people reach it without an SVID, and no service calls the Keeper as a peer.
That can be a separate mTLS listener later, as vibeD and StewarD do.

## Consequences

- The proto's `Run.status.identity` field stays an opaque string. Nothing
  populates it: Run tokens are bearer secrets and are not stored.
- Because verification only needs a public key, the Tool Broker and mindD can
  verify tokens without calling the Keeper on every request.
- Bearer tokens are only as safe as the transport. The Keeper does not
  terminate TLS, so any deployment beyond one host needs TLS in front of it.

## Alternatives considered

- **JWT.** Rejected: JWT's algorithm-confusion class of vulnerabilities
  (e.g. `alg: none`, RS256/HS256 confusion) is a well-known footgun that
  PASETO's fixed-purpose versions avoid by construction. mindD also
  already speaks PASETO, so JWT would mean supporting two token formats
  for no benefit.
- **Macaroons.** Rejected for now: attractive for their delegation model
  (attenuation without contacting the issuer), but there is no mature,
  well-maintained Go and Python ecosystem support at the level PASETO and
  JWT have, and hiveD doesn't yet have a concrete use case that needs
  macaroon-style attenuation over simple short-lived, narrowly-scoped
  tokens.
- **v4.local (symmetric) PASETO.** Rejected: would require distributing a
  shared secret to every verifier (Drone, mindD, Tool Broker, any future
  Executor), which is a materially worse secret-management story than
  publishing a public key.

# ADR-0015: hiveD run tokens as agent credentials

## Status
Accepted (2026-12-12). Decision D19 of the M4 plan.

## Context
hiveD runs agents in Cells and gives each Run a PASETO v4.public token
signed by its Keeper (hiveD ADR-0002). The token's `sub` is the run id;
its claims are `use`, `hive`, `colony`, `agent`, `agentVersion`, `run`,
`session`, `parentRun` and `attempt`, with `iss = "hived-keeper"` and a
`kid` in the footer. It does not name the user a Run acts for. mindD's
profile lane (mindD C5) will read profiles through StewarD with the
Run's identity, and expects two users asking the same question to each
get their own profile.

## Decision
- **Trusted issuers are configured, not fetched.** Shared mode may list
  `trusted_issuers`: a hive name and its public keys by `kid`
  (Ed25519, hex). StewarD fetches no key sets (ADR-0014: no outbound
  calls besides the database and the IdP). Rotation is a configuration
  change; old keys are kept for at least the longest token lifetime.
- **Verification.** A bearer value starting with `v4.public.` is checked
  as a run token: signature by the key its `kid` names for that hive,
  `iss = "hived-keeper"`, `use = "run"`, `hive` equal to the configured
  hive, `exp` in the future and `nbf` not after now, with 60 seconds of
  skew. Anything else is an unknown credential (`denied`).
- **A user binds a hiveD agent.** In the UI a user registers
  `(hive, colony, agent)` as one of their agents. The binding is a
  client key with origin `hived` and no secret; it is approved and
  granted like any key, and appears in the user's agent list. A hiveD
  agent can be bound by one user at a time; after a revocation it can
  be bound again.
- **The owner comes from the binding.** A verified token selects the
  binding for its `(hive, colony, agent)`, and through it the owner,
  key and grant. The access event records `session_id = run` and
  `client = "hived:<agent>@<agentVersion>"`.
- **On-behalf-of claims.** hiveD's contract names the person a Run
  acts for with two claims, `onBehalfOf` (their OIDC `sub`) and
  `onBehalfOfIss` (their OIDC `iss`), always both. A token with only
  one of them is an unknown credential. If a token carries them, both
  must equal the bound user's `subject` and `issuer`, or the read is
  `denied`: a person is their `(iss, sub)`, never the subject alone. A
  token without them is accepted under the binding alone.
- **Audience (update, 2026-12-27).** hiveD's token contract (vibeD
  ADR-0003) gives every Keeper token an `aud`: one string naming the one
  service that may accept it. StewarD requires `aud = "steward"`. A
  token without `aud`, with a list, or for another service (`hived`,
  `routed`, `vibed`, `mindd`, `tool:<colony>/<tool>`) is an unknown
  credential, so a token minted for a tool server or for mindD is
  useless here. The audience is fixed, not configured: the Keeper
  issues no other value for StewarD. This refuses tokens of Keepers
  that predate the claim.
- SPIFFE IDs are not part of M4. (Since added as an option:
  [ADR-0021](ADR-0021-spiffe-workload-identity.md).)

## Limitation
Without `onBehalfOf`, one bound hiveD agent serves exactly one user.
A colony agent that works for many users, such as mindD's profile lane,
needs hiveD to add the claim. Then a binding can be keyed by
`(hive, colony, agent, onBehalfOf)`; this ADR will be amended when
hiveD agrees on the claim.

## Options considered
- *Leave run tokens out of M4.* Simpler, but mindD and hiveD would wait
  for M5 to integrate at all.
- *Map colonies to users in configuration.* The operator, not the user,
  would decide which agents read a profile. Contradicts consent
  (ADR-0007).
- *Fetch the Keeper's key set.* Easier rotation, but an outbound call to
  another service, and a Keeper outage would block reads.

## Consequences
- The shared-mode authenticator accepts both credential kinds (client
  key, run token); a run token only replaces the event's client and
  session id. Resolve, grants and the ledger do not change otherwise.
- The CHANGELOG and docs say plainly that multi-user hiveD agents need
  the hiveD claim.

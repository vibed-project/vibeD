---
sidebar_position: 3
---

# ADR-0003: Identity and authorization across the stack

- Status: Proposed (2026-12-27)
- Scope: vibeD, hiveD, mindD, routeD and StewarD. Each project decides its
  own part in its own ADRs; this one says how the parts fit together.
- Related: vibeD ADR-0001; hiveD ADR-0002, ADR-0003, ADR-0007; StewarD
  ADR-0014, ADR-0015; mindD ADR-0004 and ADR-0005 (proposed); routeD
  ADR-0001, ADR-0020

## Context

Every project authenticates on its own:

| Project | People | Agents and services | Authorization |
|---|---|---|---|
| vibeD | API keys, OIDC, an OAuth proxy, or a plug-in verifier | the same; per-pod tokens for its own sandbox agents (ADR-0001) | Apps belong to the user who deployed them; an admin role; per-key scopes; a pluggable authorizer and tenant resolver |
| hiveD | operator tokens signed with the Keeper's key | Run and bootstrap tokens, PASETO v4.public, signed by the Keeper (ADR-0002) | Default deny per procedure; tokens confined to their Colony, Run and attempt; Policies and approval gates |
| mindD | none of its own | PASETO or JWT from configured issuers, with a subject since M2 | Exact namespaces, operations and key prefixes in the token; tenant isolation is opt-in |
| StewarD | local admin token, or OIDC sessions in shared mode (ADR-0014) | client keys; hiveD Run tokens from trusted hives (ADR-0015) | Nothing by default; approved key plus an active grant; every read in a hash-chained ledger |
| routeD | none | none by default; a seam for `/v1/decide` and `/v1/feedback` (ADR-0020) | Policies restrict models; model traffic is left to the gateway behind it (ADR-0001) |

Two patterns already join them. People sign in with OIDC where there is a
login (vibeD, StewarD). Agents carry short-lived tokens that hiveD's Keeper
signs and that mindD and StewarD verify offline with the Keeper's public key.

Where the chain breaks, in the order of how much each one matters:

1. **Tool servers get no credential.** The Tool Broker sends none (hiveD
   ADR-0007). A tool server must trust its network or get a key another way.
   The stack demo needs a proxy that adds StewarD's client key for this
   reason.
2. **The user does not travel with the Run.** StewarD binds a hiveD agent to
   one user, but a Run token does not say on whose behalf it runs (hiveD#63).
3. **routeD's model API is open.** Whoever reaches it spends model budget,
   and its decisions cannot name the Colony or Run that asked.
4. **mindD tokens are not confined to one Run.** mindD enforces
   `key_prefixes` since M2; the Keeper does not set it yet (hiveD#66).
5. **The vibeD Executor has no identity to use.** Running Cells in vibeD
   (hiveD ADR-0003) would today mean one API key that can see every app.
6. **Defaults that are unsafe when shared:** mindD's tenant isolation is off
   by default and its HTTP gateway has no TLS; hiveD cannot revoke a single
   token.
7. **No common subject.** vibeD names a user `apikey-<name>` or by OIDC
   subject, StewarD by issuer and subject, hiveD by its own `sub`. Audit
   records cannot be joined across projects.

mindD's proposed ADR-0005 (access to shared documents) faces the same question
at a finer grain: who decides which records a caller may see. It splits
deciding from enforcing: the token issuer reads the source of truth (for
example OpenFGA) and writes access labels into a short-lived token; mindD only
filters by them, inside the query, and calls no authorization service on the
read path.

## Decision

Apply mindD ADR-0005's split to the whole stack: **issuers decide, services
enforce, and services verify offline.**

1. **People sign in with one OIDC issuer per deployment.** vibeD and StewarD
   already support it. hiveD operators and mindD administrators get it too,
   instead of tokens signed with the Keeper's own key. A person is identified
   everywhere by `(iss, sub)`.
2. **The Keeper is the only issuer for agents.** It already is for Run
   tokens and mindD tokens (hiveD ADR-0002). Run tokens gain:
   - `onBehalfOf`: the `(iss, sub)` of the person the Run acts for, taken
     from whoever created the Run or from the Agent's binding. StewarD
     already specifies how it checks the claim (ADR-0015).
   - `aud`: the service a token is for. One token per service, so a token
     captured by a tool server is useless against mindD.
   - mindD tokens with `key_prefixes` for the Run (hiveD#66) and, once mindD
     G3 lands, the access labels the Keeper read for `onBehalfOf`.
3. **Every service verifies offline.** Services fetch, or are configured
   with, the Keeper's keys from `/.well-known/hived-keys.json` and the OIDC
   issuer's JWKS. No service calls another to check a token, and none calls
   an authorization service on its request path.
4. **The Tool Broker attaches a credential per tool.** Either a Run token
   for that tool's audience, for tools that verify hiveD tokens (StewarD,
   mindD, vibeD), or a stored secret for tools that do not, injected on the
   way out the way vibeD's egress gateway injects declared credentials. The
   Cell never holds either.
5. **routeD can require a Run token on model calls,** through its existing
   seam extended to the forwarding path, and records the Colony and Run in
   each decision. Off by default so standalone routeD keeps working.
6. **vibeD accepts Keeper tokens** for the Executor: the Keeper calls vibeD
   with a token for audience `vibed`, scoped to its hive, and jobs it creates
   are owned by that hive and labelled with the Colony and Run.
7. **Safe defaults when shared.** A component in a multi-tenant deployment
   documents and checks its isolation switch at startup (mindD's
   `tenant_isolation`), and plain HTTP across a host boundary is a warning in
   every project's security page.

### Invariants

1. No credential in a Cell or a sandbox that the workload could reuse
   elsewhere. (vibeD ADR-0001, hiveD ADR-0007.)
2. No service decides access from a claim the caller chose. Owners, users and
   labels come from a verified token or a stored binding, never from a
   request field.
3. No authorization call on a request path. Changes to who may see what take
   effect at the next token; tokens that carry them are short-lived.
4. A component that only narrows (a plane binary, a policy, a grant) never
   widens what the caller's own token allows. (mindD ADR-0004.)

## Alternatives considered

- **A central authorization service every project calls** (OpenFGA,
  OPA as a service). Rejected for the request path: a network dependency on
  every call, and short or unbounded results for search (mindD ADR-0005).
  It stays welcome behind an issuer.
- **A service mesh with workload identity (SPIFFE).** Not chosen as a
  requirement: it identifies the pod, not the Run or the person, and the
  stack should run without one (vibeD ADR-0001, StewarD ADR-0015). A
  deployment can still add mTLS underneath.
- **Each project keeps its own identity and we document the mapping.**
  Today's state. It leaves gaps 1 to 3 open.

## Consequences

Work per project, each tracked in that project's issues:

| Project | Work |
|---|---|
| hiveD | Per-tool credentials in the Tool Broker (hiveD#72); `onBehalfOf` (hiveD#63) and `aud` (hiveD#73) in Run tokens; `key_prefixes` in mindD tokens (hiveD#66); operator sign-in with OIDC (hiveD#74) |
| routeD | Run-token verification on the forwarding path, off by default; Colony and Run in decisions (routeD#82) |
| mindD | Startup check and docs for `tenant_isolation` in multi-tenant setups (mindD#157); TLS for the HTTP gateway (mindD#158); G3 labels per ADR-0005 |
| vibeD | A verifier for Keeper tokens; jobs owned by the hive and labelled by Run (vibeD#250) |
| StewarD | Nothing new: ADR-0015 already verifies Run tokens and checks `onBehalfOf` |

- Revocation stays coarse: up to one token lifetime, or removing a signing
  key. Run tokens last an hour; tokens with access labels should last
  minutes.
- The stack demo's StewarD proxy goes away once the Tool Broker sends
  credentials.
- Logs and ledgers can be joined on `(iss, sub)` and the Run id.

---
sidebar_position: 3
---

# ADR-0003: Identity and authorization across the stack

- Status: Accepted (2026-12-27). Implemented in vibeD v0.9.0, hiveD v0.5.0,
  mindD v0.4.0, routeD v0.1.9 and StewarD 0.3.0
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

Two things this decision must leave room for:

- **A central authorization service.** Organisations that already run one
  (OpenFGA, OPA, Cedar, a commercial PDP) want every project to ask it, so
  that a policy lives in one place and a revocation applies at once.
- **Workload identity with SPIFFE.** Platforms that run SPIRE or another
  SPIFFE implementation want services to prove who they are with SVIDs and
  mTLS rather than with network position or shared secrets.

mindD's proposed ADR-0005 (access to shared documents) faces the access
question at a finer grain. It splits deciding from enforcing: the token
issuer reads the source of truth (for example OpenFGA) and writes access
labels into a short-lived token; mindD only filters by them, inside the
query. It also says where a central check cannot go: inside a search, where
filtering after the search returns short results and filtering before needs
unbounded id lists.

## Decision

Separate three questions, and give each a default that needs no extra
infrastructure and an option for platforms that have it.

| Question | Default | Option |
|---|---|---|
| A. Which **service** is calling? | Bearer tokens, TLS where a hop crosses a host | SPIFFE: X.509-SVIDs for mTLS, JWT-SVIDs as bearer tokens |
| B. Which **person and Run** is this for? | OIDC for people; Keeper-signed tokens for Runs | none: always tokens |
| C. Is this call **allowed**? | Decided by the issuer, carried in the token, enforced locally | A central decision point (PDP), asked through the AuthZEN API |

### A. Service identity

1. **Default.** Services authenticate to each other with the tokens they use
   today, and every project documents TLS for hops that cross a host.
2. **SPIFFE as an option in every project.** A service configured with a
   SPIFFE trust domain gets its SVIDs from the SPIFFE Workload API (SPIRE or
   any other implementation) and:
   - serves and calls over mTLS with X.509-SVIDs, rotating them as the
     Workload API delivers new ones;
   - accepts a JWT-SVID wherever it accepts a service bearer token today;
   - authorizes peers by SPIFFE ID, from an allowlist in its configuration.

   Suggested IDs: `spiffe://<trust-domain>/vibed/<component>`,
   `spiffe://<trust-domain>/hived/<hive>/keeper`,
   `spiffe://<trust-domain>/mindd/<instance>`,
   `spiffe://<trust-domain>/steward/<instance>`,
   `spiffe://<trust-domain>/routed/<instance>`.
3. **SPIFFE identifies services, not Cells or sandboxes.** A workload
   certificate inside a Cell or a sandbox is readable by the code it runs
   (vibeD ADR-0001, option 3), which breaks invariant 1. Cells keep Run
   tokens; the Tool Broker, the Model Gateway and the Executor act for them
   and present the Keeper's SVID.
4. **SPIFFE does not replace B.** An SVID says which service is calling, not
   for which person or Run. A request carries both: the SVID authenticates the
   hop, the Run token says for whom.

### B. Person and Run

5. **People sign in with one OIDC issuer per deployment.** vibeD and StewarD
   already support it. hiveD operators and mindD administrators get it too,
   instead of tokens signed with the Keeper's own key. A person is identified
   everywhere by `(iss, sub)`.
6. **The Keeper is the only issuer for agents.** It already is for Run
   tokens and mindD tokens (hiveD ADR-0002). Run tokens gain:
   - `onBehalfOf`: the `(iss, sub)` of the person the Run acts for, taken
     from whoever created the Run or from the Agent's binding. StewarD
     already specifies how it checks the claim (ADR-0015).
   - `aud`: the service a token is for. One token per service, so a token
     captured by a tool server is useless against mindD.
   - mindD tokens with `key_prefixes` for the Run (hiveD#66) and, once mindD
     G3 lands, the access labels the Keeper read for `onBehalfOf`.
7. **Tokens are verified offline.** Services use the Keeper's keys from
   `/.well-known/hived-keys.json` and the OIDC issuer's JWKS, configured or
   fetched. With SPIFFE, the Keeper's key set can also be published as a
   SPIFFE bundle.
8. **The Tool Broker attaches a credential per tool.** Either a Run token for
   that tool's audience, for tools that verify Keeper tokens (StewarD, mindD,
   vibeD), or a stored secret for tools that do not, injected on the way out
   the way vibeD's egress gateway injects declared credentials. With SPIFFE,
   the Broker also calls over mTLS with the Keeper's SVID. The Cell never holds
   any of these.

### C. Access decisions

9. **One enforcement seam per project, with one request shape.** Each
   project routes its access decisions through a single interface that takes
   a subject, an action, a resource and a context, the shape of the OpenID
   AuthZEN Authorization API. Existing seams become this interface: vibeD's
   authorizer, hiveD's Policy check and approval gates, routeD's
   authenticator (ADR-0020), StewarD's resolve decision, and mindD's token
   check.
10. **Default: the embedded decision.** The default implementation decides
    from the verified token and local state, as today: claims, grants,
    Policies, ownership. No network call.
11. **Option: a central PDP.** A second implementation sends the same request
    to a PDP over the AuthZEN API (single and batch evaluation) and enforces
    the answer. It is chosen by configuration, not by a different build.
    Rules for it:
    - **It narrows, never widens.** The token and local state set the
      upper bound; the PDP can deny what they allow but not allow what they
      deny. A compromised or misconfigured PDP cannot grant access a token
      never carried.
    - **It fails closed.** No answer within the timeout is a denial, with
      its own reason in logs and events.
    - **Decisions can be cached** for a configured time, keyed by the whole
      request, so a revocation applies within that time.
    - **Search stays label-filtered.** Where results are ranked (mindD
      semantic and hybrid search, `mindd-context`), the query still filters
      by the token's labels, and the PDP only post-checks the hits in one
      batch, with the shortfall stated in the explain output (mindD
      ADR-0005). mindD's sidecar keeps making no PDP call on its read path.
    - **Every decision is attributable**: the request, the PDP's answer and
      its reason reach the project's own audit trail (hiveD events, StewarD
      ledger, vibeD and routeD logs).
12. **Issuers may use the same PDP.** The Keeper, a token-exchange service or
    `mindd-ingest` may ask a PDP (or OpenFGA directly) which labels and scopes
    to put into a token. That is the default way a central policy reaches
    mindD.

### D. Defaults when shared

13. A component in a multi-tenant deployment documents and checks its
    isolation switch at startup (mindD's `tenant_isolation`), and plain HTTP
    across a host boundary is a warning in every project's security page.

### Invariants

1. No credential in a Cell or a sandbox that the workload could reuse
   elsewhere: no shared secrets, no SVIDs. (vibeD ADR-0001, hiveD ADR-0007.)
2. No service decides access from a claim the caller chose. Owners, users and
   labels come from a verified token, a verified SVID or a stored binding,
   never from a request field.
3. With the default configuration, no service calls another to authorize a
   request. A central PDP is opt-in, fails closed, and is never called from
   mindD's sidecar read path.
4. A component that only narrows (a plane binary, a policy, a grant, a PDP)
   never widens what the caller's own token allows. (mindD ADR-0004.)
5. Every option keeps the default working: a project runs without SPIFFE and
   without a PDP, and the stack demo uses neither.

## Alternatives considered

- **A central PDP as the only way to decide.** Not chosen as the default: a
  network dependency on every call, the stack would no longer run on a laptop
  without one, and search would get short or unbounded results (mindD
  ADR-0005). Supported as an option (C.11).
- **A central PDP that can grant beyond the token.** Rejected: the PDP would
  become a second issuer that no token records, and a fault in it would widen
  access across the stack.
- **SPIFFE as a requirement.** Not chosen: it adds mandatory infrastructure
  (vibeD ADR-0001, StewarD ADR-0015), and it identifies the workload, not the
  Run or the person. Supported as an option (A.2).
- **SPIFFE IDs for Cells.** Rejected for now: the certificate would be
  readable by the agent's code. Revisit if Cells gain a supervisor process
  that keeps the key away from the agent.
- **Each project keeps its own identity and we document the mapping.**
  Today's state. It leaves gaps 1 to 3 open.

## Consequences

Work per project, each tracked in that project's issues:

| Project | Default path | SPIFFE option | Central PDP option |
|---|---|---|---|
| hiveD | Per-tool credentials in the Tool Broker (hiveD#72); `onBehalfOf` (hiveD#63) and `aud` (hiveD#73) in Run tokens; `key_prefixes` in mindD tokens (hiveD#66); operator sign-in with OIDC (hiveD#74) | Keeper, Broker and Model Gateway with SVIDs; key set as a SPIFFE bundle (hiveD#75) | Policy checks and approval rules through the seam; labels for mindD tokens from a PDP (hiveD#76) |
| routeD | Run-token verification on the forwarding path, off by default; Colony and Run in decisions (routeD#82) | mTLS and JWT-SVIDs on the ingress (routeD#83) | The authenticator seam asks a PDP whether a Run may use a model class (routeD#84) |
| mindD | Startup check and docs for `tenant_isolation` in multi-tenant setups (mindD#157); TLS for the HTTP gateway (mindD#158); G3 labels per ADR-0005 | mTLS with SVIDs on gRPC and HTTP; SVIDs as an admin identity (mindD#159) | Only through issuers and `mindd-context`'s batch post-check (ADR-0005), never the sidecar |
| vibeD | A verifier for Keeper tokens; jobs owned by the hive and labelled by Run (vibeD#250) | API server and controller with SVIDs; JWT-SVIDs as an auth mode (vibeD#252) | An authorizer implementation that asks a PDP (vibeD#253) |
| StewarD | Nothing new: ADR-0015 already verifies Run tokens and checks `onBehalfOf` | SVIDs for the shared-mode service and for trusted hives (StewarD#26) | The resolve decision asks a PDP before it returns entries (StewarD#27) |

- Revocation in the default path is up to one token lifetime, or removing a
  signing key. With a central PDP it is up to the decision cache time.
- The stack demo's StewarD proxy goes away once the Tool Broker sends
  credentials. The demo keeps using neither SPIFFE nor a PDP; a later chapter
  may show both.
- Logs and ledgers can be joined on `(iss, sub)`, the Run id and, with
  SPIFFE, the calling service's SPIFFE ID.

# ADR-0014: Shared mode: user sessions and agent credentials

## Status
Accepted (2026-12-12). Decisions D18 and D20 of the M4 plan. Amends
[ADR-0005](ADR-0005-local-process-model-and-m1-identity.md) (outbound
calls, process model) and [ADR-0006](ADR-0006-local-client-keys.md) (key
minting) for shared mode only; local mode does not change.

## Context
Local mode trusts the OS user: the admin token (ADR-0008) and key files
(ADR-0006) protect against careless agents, not against code running as
the same user. A shared service is reached over the network by many
people, so users need real sign-in, agents need credentials a network
attacker cannot obtain by connecting, and no client may open the
database (ADR-0005).

## Decision
- **Modes.** `stewardd serve --config <file>` with `mode: local`
  (default, today's behaviour) or `mode: shared`. Shared mode needs a
  Postgres URL (ADR-0016), an OIDC issuer and client, a public URL and a
  role mapping (spec/shared-mode.md).
- **Users sign in with OIDC.**
  - Authorization code flow with PKCE (S256), `state` and `nonce`,
    against the one configured issuer. Library: `coreos/go-oidc/v3` and
    `golang.org/x/oauth2`.
  - The ID token must be valid for the configured client id. The user is
    identified by `iss` and `sub` only (ADR-0013). Groups come from a
    configured claim.
  - A successful login creates a server-side session: 32 random bytes in
    the cookie `steward_session` (`HttpOnly`, `Secure`, `SameSite=Lax`,
    `Path=/`), stored only as a SHA-256 hash. It expires after 2 hours
    without use and 12 hours after login.
  - `SameSite=Lax` is needed for the redirect back from the IdP. Writes
    stay protected by Go's `CrossOriginProtection`.
  - The admin token does not exist in shared mode. Every `/v1` route
    except the login routes needs a session.
- **Agents use client keys over HTTP.**
  - A signed-in user issues a key for an agent in the UI; it is shown
    once and starts `approved` with the default grant (as `POST
    /v1/agents` already does in local mode).
  - There is no minting on first connect in shared mode: a network
    service does not create pending keys for whoever connects. A request
    with an unknown key is `denied` and recorded in no one's ledger.
  - The service finds the owner from the key hash. Nothing in the request
    can choose another owner.
  - Key formats, states, grants and the decision table are unchanged
    (spec/access.md). A disabled user's keys are treated as revoked.
- **Stdio clients use a proxy.** `stewardd mcp --remote <url> --key-file
  <file>` forwards MCP from stdio to the service's `/mcp`. It opens no
  database and never creates a key. Without `--remote`, `stewardd mcp`
  stays local-only.
- **Transport.** The service listens on a configured address behind TLS
  (terminated by the ingress or by `serve` with a certificate). The
  Guard checks the Host header against `public_url` instead of loopback.
  Cross-origin protection stays on `/v1` and `/mcp`.
- **Outbound calls (amends ADR-0005).** Shared mode connects to its
  database and to the configured OIDC issuer (discovery, keys, token
  endpoint), and to nothing else. Local mode makes no outbound calls.
  No mode sends telemetry.

## Threat model
Shared mode separates users from each other and from agents: an agent
holding a client key can call `/mcp` but not `/v1`, cannot sign in as
its user and cannot approve itself or widen its grant. A stolen key
reads what its grant allows until the user revokes it, as in local mode.
Org admins cannot read users' data (ADR-0013). The operator of the
deployment (database and IdP access) is trusted; encryption at rest is
not part of M4 (decided later, in
[ADR-0020](ADR-0020-encryption-at-rest.md)).

## Options considered
- *Keep the admin token in shared mode.* One shared secret for every
  user, no per-user identity. Rejected.
- *Session state in a signed cookie.* No server state, but logout and
  disabling a user cannot end a session before it expires.
- *Mint on first connect, as in local mode.* Lets anyone on the network
  fill a user's pending list. Rejected.
- *Ed25519 client keys with a signed challenge.* Better against a key
  copied from a log, but every MCP client would need a custom auth step.
  Bearer keys over TLS match what MCP clients support today.

## Consequences
- The UI needs a login flow and a `/v1/me` call; the admin-token login
  stays for local mode.
- Users configure agents with a URL and a key instead of a launch
  command; the docs cover both.
- Sessions and login states need tables; both expire and are cleaned up.

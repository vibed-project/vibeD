# ADR-0008: Local admin token for the REST API and UI

## Status
Accepted (2026-11-29). Local mode only; shared mode uses OIDC sessions
([ADR-0014](ADR-0014-shared-mode-identity-and-sessions.md), M4).

## Context
In M1, anything that could reach the loopback REST API could use it. The
Guard blocks web pages: it checks that the Host header is a loopback
name and rejects cross-origin requests. It does not block local
processes. In M2 the REST API approves agents and edits grants. Agents
on the same machine, such as a coding agent with a shell tool, could
call `curl http://127.0.0.1:7474/v1/...` and approve themselves.

## Decision
- **Admin token.** `stewardd serve` creates `<data dir>/admin.token` the
  first time it runs, with mode 0600, in the database directory. The
  token is `stwa_` followed by 32 random bytes in base32.
- **Every `/v1` request needs the token**, sent in one of two ways:
  - `Authorization: Bearer stwa_...`, for scripts and tests;
  - the cookie `steward_admin`, for the UI.

  A request without it gets 401 `unauthorized`. Tokens are compared in
  constant time.
- **UI login.** `stewardd ui` prints `http://127.0.0.1:7474/#login=<token>`.
  - The token is in the fragment, so it is never sent in a request line
    or logged by the server.
  - The page posts it to `POST /v1/session`, the only `/v1` route that
    needs no token.
  - The server answers with the cookie set `HttpOnly`,
    `SameSite=Strict` and `Path=/`, and the page removes the fragment
    from the address bar.
  - `DELETE /v1/session` clears the cookie.
- **Static UI and `/mcp` need no admin token.** The UI assets hold no
  data. `/mcp` authenticates agents with client keys (ADR-0006).
- **The CLI opens the database directly.** `agents approve` and
  `agents add` need an interactive terminal and the user typing the
  fingerprint or agent id. There is no `--yes` flag. Agent shell tools
  normally have no TTY, so an agent cannot approve itself this way.
- **Rotation:** delete the token file and restart `serve`. Existing UI
  cookies stop working.
- The Guard (Host check, CrossOriginProtection) stays in front of
  everything.

## Threat model
This stops casual or accidental self-approval by local agents over REST,
and by a well-behaved agent over the CLI. It does not stop same-user
code that reads the token file or the database, or that runs a
pseudo-terminal (see ADR-0006).

## Options considered
- *Loopback only, as in M1.* Any local process could approve agents.
  Rejected.
- *A session in memory with a random cookie, instead of the token as the
  cookie.* This adds server state, and a restart logs the UI out. The
  token cookie is just as strong locally.
- *An OS keychain.* Platform-specific, and it does not change the
  same-user threat model.

## Consequences
- REST clients and tests need the token. The e2e test reads the file.
- Opening the UI now starts with `stewardd ui`, or with a pasted URL that
  contains the token.

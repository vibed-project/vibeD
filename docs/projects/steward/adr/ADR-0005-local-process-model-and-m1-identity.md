# ADR-0005: Local process model and M1 agent identity

## Status
Accepted (2026-11-29). The identity part is superseded by
[ADR-0006](ADR-0006-local-client-keys.md) (M2 client keys). Shared mode,
including its outbound calls to the database and the OIDC issuer, is in
[ADR-0014](ADR-0014-shared-mode-identity-and-sessions.md) (M4).

## Context
In local mode most MCP clients launch their server over stdio, one process
per client. The UI and REST API need a long-running process. M1 needs an
agent id to apply `agent:<id>` scope, but verified identity arrives in M2.

## Decision
- **`stewardd serve`** runs the REST API, the embedded UI and MCP over
  streamable HTTP on `127.0.0.1:7474` by default.
- **`stewardd mcp --agent <id> [--workspace <id>]`** runs MCP over stdio
  for one client and opens the same SQLite file directly.
- All processes share one database file in WAL mode. The default path is
  `$XDG_DATA_HOME/steward/steward.db` (macOS:
  `~/Library/Application Support/steward/steward.db`), overridable with
  `--db`.
- **M1 identity is self-reported and marked as such.** The agent id comes
  from the client's launch configuration (stdio) or an
  `X-Steward-Agent` header (HTTP). Every access event records
  `identity_verified: false`. M1 has no authorization, so nothing grants
  access on the strength of this id; it only selects the agent scope and
  labels the ledger.
- Single implicit local owner, `owner_id = "local"`.
- No telemetry and no outbound network calls in any mode.

## Options considered
- *Daemon only, stdio as a thin proxy to it* — one writer, but every
  client then depends on `serve` running. Can be added later.
- *Client keys already in M1* — moves M2 work forward and delays the
  first end-to-end result.

## Consequences
- M1 ledger entries are honest about being unverified, so M2 can show
  which history predates verified identity.
- Shared mode (M4) does not let clients open the database; they go
  through the service, and identity comes from OIDC, SPIFFE or hiveD's
  PASETO v4 run tokens.

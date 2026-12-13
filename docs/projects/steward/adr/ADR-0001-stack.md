# ADR-0001: Implementation stack

## Status
Accepted (2026-11-29). The Postgres driver is specified in
[ADR-0016](ADR-0016-postgres-driver.md) (M4).

## Context
StewarD must run as one local binary (embedded storage, MCP over stdio or
local HTTP, UI on localhost) and later as a shared service on Kubernetes.
Its siblings hiveD, mindD and vibeD are Go, use the official MCP Go SDK,
pure-Go SQLite and pgx. Contributors move between these repos.

## Decision
- **Go 1.26**, single static binary `stewardd`, `CGO_ENABLED=0`.
- **MCP:** `github.com/modelcontextprotocol/go-sdk`, stdio and streamable HTTP.
- **Storage:** `modernc.org/sqlite` (pure Go) for local mode; `jackc/pgx/v5`
  for the shared service (M4). Both sit behind one repository interface in
  `internal/store`; packages above it never import a driver.
- **UI:** Vite + React + TypeScript in `web/`, built to static files and
  embedded with `embed.FS`. Type-checked with `tsc --noEmit`.
- **License:** Apache-2.0, contributions under the DCO.

## Options considered
- *Rust single binary* — smaller footprint, but no sibling uses it for an
  MCP server and the Go SDK is the reference implementation.
- *Preact or plain TS for the UI* — smaller bundle, but diverges from
  vibeD/web for little gain at this UI size.
- *mattn/go-sqlite3* — mature, but needs CGO and breaks the static binary.

## Consequences
- Reuses sibling conventions (Makefile, podman toolchain, module path).
- modernc SQLite is slower than the CGO driver; irrelevant at
  single-user scale and measurable later.
- The UI adds a Node build step; the Go build embeds prebuilt `web/dist`.

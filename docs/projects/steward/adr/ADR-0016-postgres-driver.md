# ADR-0016: Postgres driver for shared mode

## Status
Accepted (2026-12-12). Amended by
[ADR-0020](ADR-0020-encryption-at-rest.md): the encryption columns and
keys exist only in the Postgres schema. Implements the storage part of
[ADR-0001](ADR-0001-stack.md) for M4.

## Context
ADR-0001 put storage behind repository interfaces in `internal/store`,
with SQLite for local mode and Postgres for the shared service. The
interfaces assume one write transaction at a time (`InTx`), and the
ledger must never fork (ADR-0004).

## Decision
- **Driver:** `internal/store/postgres` with `jackc/pgx/v5` through
  `database/sql` (`pgx/v5/stdlib`), so the queries stay close to the
  SQLite driver's. It implements `store.Store` exactly; nothing above
  `internal/store` imports a driver.
- **Schema:** its own embedded migrations, numbered like the SQLite ones
  and kept equivalent: same tables, columns, constraints and partial
  unique indexes, in the Postgres dialect (`timestamptz`, `boolean`).
  JSON columns (values, schemas, drafts, grant lists, delivered
  entries) are `text`, not `jsonb`: `jsonb` reorders keys and drops
  whitespace, and both drivers must return the same bytes. `serve`
  applies pending migrations at start in one transaction under an
  advisory lock, so several replicas can start at once (Postgres DDL is
  transactional).
- **Transactions:** `READ COMMITTED`. Inside a write transaction every
  operation on an owner's rows first takes `pg_advisory_xact_lock` on a
  hash of the owner, held until commit. One owner's writes are therefore
  serialized exactly as SQLite serializes all writes, so version checks,
  state transitions and service-level checks keep the same guarantees
  without row locks. Reads of the shared `org` and `team:<id>` owners do
  not lock, so resolves for different users never wait on each other.
- **Ledger:** an append reads the head and inserts its successor under
  the owner's lock, so the chain cannot fork; `UNIQUE (owner_id, seq)`
  is the backstop. Hashes are computed in Go exactly as for SQLite
  (JCS, ADR-0004), so a chain verifies the same on both drivers.
- **One test suite for both drivers:** `internal/store/storetest` holds
  the driver-neutral tests, including concurrent ledger appends. It runs
  against SQLite in `make check` and against Postgres in a podman
  container in `make test-pg`.
- **Connection:** the URL comes from an environment variable or a file
  named in the config, never from a flag (no secrets in process lists).

## Options considered
- *`SERIALIZABLE` everywhere.* Correct, but every conflict becomes a
  retry the callers do not expect.
- *Row locks (`SELECT … FOR UPDATE`) per operation.* Protects each row,
  but not checks a service makes across several rows in one
  transaction. The per-owner lock does, at the cost of serializing one
  user's writes, which are few.
- *`jsonb` columns.* Queryable, but the drivers would return different
  bytes for the same entry.
- *An ORM or a query builder.* Two small drivers with plain SQL are
  easier to review than a generated layer.
- *A shared SQL file for both drivers.* The dialects differ in types and
  triggers; equivalence is checked by the shared test suite instead.

## Consequences
- Every store change from now on lands in both drivers and the shared
  suite in the same commit.
- `make test-pg` needs podman and a Postgres image; `make check` stays
  runnable without it.

# ADR-0017: Export, import, forget and erase

## Status
Accepted (2026-12-13). Decisions D21–D25 of the M5 plan. Extends
[ADR-0004](ADR-0004-ledger-hash-chain.md) and
[ADR-0012](ADR-0012-outcome-checks-in-the-ledger.md).

## Context
A profile is the user's data. They should be able to take all of it
with them, move from local mode to a shared service, remove one entry
for good, and in shared mode remove their whole account.

ADR-0004 already set three conditions:
- An export must be verifiable offline.
- A hard delete removes entry content, including every stored version,
  but keeps the ledger.
- There is one chain per owner, so one user's data can be exported or
  erased without touching anyone else's.

The event hash covers `owner_id`, so a chain cannot be moved to a new
owner without re-hashing it.

## Decision
- **Export is one JSON document**, format `steward-export/1`
  ([spec/export.md](https://github.com/vibed-project/StewarD/blob/main/spec/export.md)).
  - It holds every version of every entry of one owner, including
    deleted ones, plus the grants, the key records without hashes, the
    proposals, the ledger with its hashes and head, and the chains
    imported earlier.
  - `stewardd ledger verify --file` checks its chains offline.
  - Profiles are small, so one file beats an archive of many.
- **Who exports what.**
  - A user exports their own owner: in local mode with the CLI or the
    admin token, in shared mode from their session.
  - An org admin exports the `org` space, and a team admin exports their
    team's space. Those exports have no ledger, because spaces have none
    (ADR-0013).
  - Nobody exports another user's data through StewarD.
  - Every user export appends a ledger event of kind `export`.
- **Owner events.** `export`, `forget` and `import` are new ledger
  kinds. They record what the owner did, not what an agent read:
  - `agent_id` is `@owner`, which no agent id can be (`profile.ValidID`
    has no `@`).
  - There is no decision, key or grant.
  - Reads and checks keep their hashes, as in ADR-0012.
- **Forget an entry (hard delete).**
  - This removes the entry and every stored version.
  - Proposals that target it or created it are removed: their draft
    and the agent's reason can both quote it. (Amended 2026-12-13 with
    the implementation: the plan was to keep them without a draft, but
    the reason would still carry the text.)
  - The ledger keeps its `{id, version}` references, and the UI shows
    them as forgotten.
  - A `forget` event names the entry and its last version.
  - SQLite runs with `secure_delete` and checkpoints the WAL afterwards,
    so the bytes are overwritten.
  - Postgres keeps dead rows until VACUUM, and both keep backups. The
    docs say so; StewarD cannot reach either.
- **Erase an account (shared mode only).**
  - All rows of a user's owner go in one transaction: entries, versions,
    keys and bindings, grants, requests, proposals, sessions and the
    ledger chain.
  - The append-only triggers allow this only inside one Postgres
    function, and only for the owner it was called for. No other code
    path deletes ledger or grant rows.
  - A user can erase their own account. They may sign in again later,
    and then start empty.
  - An org admin can erase a *disabled* user (offboarding). That user's
    row stays, disabled and with an empty name, so the account cannot
    come back by signing in. (Implemented: enabling the user again lets
    them start an empty account.)
  - Each erasure adds a line to an `erasures` table with the owner id
    (already a hash of issuer and subject), the time, and who erased it.
    It holds no content.
  - Local mode has no erase: deleting the database file does it.
- **Import goes into an empty owner.**
  - The target has no entries, live or deleted, and has never imported
    anything. There is no merge in M5.
  - Entry ids and versions are kept. If an id already exists anywhere
    (ids are unique across owners), the whole import is refused.
  - Every entry version is validated as if it were created now. Each
    chain in the file must verify before anything is written.
  - The imported chain is kept as it is, still under its old owner id,
    read-only, in `imported_ledgers`.
  - The new chain gets an `import` event that names the old chain's
    owner, head `seq` and head `hash`, which links the two.
  - Keys, grants and proposals are not imported: the new place issues
    its own keys, and approvals are given again.
- **Local org and team entries.**
  - In local mode they live under `local`. A personal import into a
    shared account skips them and lists them in its result.
  - An org admin can import the same file into the `org` space, and a
    team admin into their team (only those entries).
  - Restricted entries are refused there, as ADR-0013 requires.

## Options considered
- *A zip of NDJSON files:* scales to very large profiles, but is harder
  to verify and to read by hand.
- *Re-hashing an imported chain under the new owner:* one chain instead
  of two, but the old head hash would prove nothing afterwards.
- *Keeping an erased user's ledger for the operator:* an audit trail
  for the organization, but the chain is the user's record of what
  agents read about them, and per-owner chains exist so that it can go.
- *Merging imports into an owner that has data:* needs conflict rules
  for keys, scopes and versions; postponed until someone needs it.
- *Importing grants:* the agents would hold different keys at the new
  place, so the grants would point at nothing.

## Consequences
- The ledger has five record kinds (read, check, export, forget,
  import). `stewardd ledger verify` is unchanged.
- The first delete path for ledger rows exists, in one Postgres
  function. Tests must show that it touches only the owner it was called
  for, and that every other chain still verifies.
- An export file holds restricted entries in plain JSON. The UI warns,
  and the docs say to treat it like the database.

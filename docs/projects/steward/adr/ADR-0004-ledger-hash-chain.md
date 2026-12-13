# ADR-0004: Ledger hash chain

## Status
Accepted (2026-11-29).

## Context
The access ledger is StewarD's core promise: every resolve is recorded,
and the record cannot be changed or removed without detection. Export
(M5) must let a third party verify the chain offline. Hard delete (M5)
must remove entry content but keep ledger records.

## Decision
- **One chain per owner.** Each `AccessEvent` carries `seq` (1, 2, ...),
  `prev_hash` and `hash`. Genesis `prev_hash` is 32 zero bytes.
- **Hash:** `hash = SHA-256(prev_hash || JCS(event))`, where `event` is the
  access event without the `hash` field, serialized with RFC 8785 JSON
  Canonicalization Scheme. Hashes are stored and exported as lowercase hex.
- **Content:** events hold entry ids and versions only, never values. Hard
  delete therefore leaves no profile content in the ledger. The store
  keeps every entry version (`entry_versions`) so the UI can show what a
  recorded `{id, version}` said; hard delete (M5) must remove those rows too.
- **Atomicity:** a resolve reads the entries and appends its event in one
  transaction. In SQLite that is `BEGIN IMMEDIATE` (WAL mode, busy
  timeout), so several stdio processes serialize on the write lock and
  cannot fork the chain. A unique index on `(owner_id, seq)` is the
  backstop.
- **Append-only:** the repository interface offers append and read only.
  SQLite triggers reject `UPDATE` and `DELETE` on the ledger table.
- **Verification:** `stewardd ledger verify` recomputes every hash in
  order and reports the first broken `seq`. Verification detects edited
  fields, removed rows, reordered rows and inserted rows.

## Options considered
- *Merkle tree / transparency log* — enables inclusion proofs, but is more
  than one user's ledger needs now. A chain can be anchored or upgraded later.
- *Signing each event* — needs key management in local mode; deferred
  until identity keys exist (M2). The chain already shows tampering.
- *Global chain across owners* — breaks per-user export and erasure.

## Consequences
- A chain shows that records were changed; it does not stop someone with
  write access to the file from rewriting the whole chain. Periodic
  anchoring (for example exporting the head hash) is a later option.
- Truncating the tail (deleting the newest events) is only detectable
  against a known head hash; `verify` prints the head so it can be kept.

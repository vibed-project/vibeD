# ADR-0012: Outcome checks are ledger records

## Status
Accepted (2026-11-29). Extends [ADR-0004](ADR-0004-ledger-hash-chain.md).

## Context
`check_outcome(expectation_id, result)` lets an agent validate its result
against a typed expectation (ADR-0009). For audit (ISO 42001, the EU AI
Act), the user should be able to see which agent checked which
expectation, when, and whether it passed. On 2026-11-29 the user chose
to record checks in the hash chain (decision D12).

## Decision
- **A check appends one access event** with `kind: "check"`, plus:
  - `entries`: the expectation's `{id, version}`;
  - `outcome`: `pass` or `fail`;
  - `error_count`;
  - `purpose: "check_outcome"`;
  - the key, grant and identity fields, as for reads.
- **No result body:** the agent's result is never stored, only its
  outcome. The tool returns the errors to the agent.
- **No `decision` on checks:** only allowed checks are recorded. A
  check by a caller without an approved key and an active grant, or of
  an expectation the grant does not cover, is a tool error and records
  nothing. The caller learns nothing about the entry.
- **Free-text expectations** return `not_checkable` and are not recorded.
- **Hash compatibility:** reads omit `kind`, `outcome` and
  `error_count` from their canonical form. M1 and M2 records keep their
  hashes, and `kind` absent means `read`.

## Options considered
- *A separate table:* simpler, but not tamper-evident.
- *Not recorded:* no audit trail of what agents claimed to have checked.
- *Storing the result body:* useful for disputes, but it can contain
  anything (code, personal data), and the ledger must stay content-free.

## Consequences
- The ledger UI and `/v1/ledger` show two kinds of records. The agent
  summary counts checks separately from reads.
- `stewardd ledger verify` is unchanged: the hash rule already covers
  any field set.

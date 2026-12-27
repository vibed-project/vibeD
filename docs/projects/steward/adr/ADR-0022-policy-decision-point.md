# ADR-0022: A central policy decision point (option)

## Status
Proposed (2026-12-27), accepted with the pull request that implements
it (issue #27). StewarD's part of vibeD ADR-0003 C ("access decisions").
Amends [ADR-0014](ADR-0014-shared-mode-identity-and-sessions.md), which
allowed no outbound calls besides the database and the IdP, and
[ADR-0004](ADR-0004-ledger-hash-chain.md) by an optional ledger field.

## Context
StewarD decides every read itself: an approved client key (or a
verified hiveD Run token and its binding) and the user's grant set what
an agent may receive (ADR-0007, ADR-0015). That decision needs no other
service, and it stays the default.

Organisations that run a central authorization service (OpenFGA, OPA,
Cedar, a commercial PDP) want it to have a say: to keep health notes
from every agent during an audit, or to cut off a category for one
colony at once, without each user changing their grants. vibeD ADR-0003
asks each project for one access decision seam in the shape of the
OpenID AuthZEN Authorization API and, as an option, an implementation
that asks a PDP. The PDP narrows and never widens, fails closed, may be
cached, and every decision reaches the project's audit trail.

## Decision
- **Off by default.** Without `pdp` in the configuration, StewarD makes
  no authorization call and nothing changes: views and ledger events
  are as before. It is a shared mode option; local mode has one person.
- **The seam.** `internal/authz` has the AuthZEN request shape (subject,
  action, resource, context) and a `Decider` interface. The embedded
  decision (key and grant) is not routed through it, since it needs no
  call; the PDP is the second implementation.
- **Where it is asked.** Only a `delivered` read asks, after the grant
  filter and the merge, inside the read's transaction. It asks once per
  category and scope among the merged entries, in one AuthZEN batch
  evaluation, or one by one for PDPs without batch.
- **It only narrows.** The PDP is asked only about entries the grant
  allows. A denied group is removed; an allowed group is delivered
  exactly as merged, so withholding an entry never brings a weaker one
  it shadowed into view.
- **Boundaries are not optional.** If the PDP denies a `boundary` group,
  the whole read is `denied`: an agent must not work without its
  boundaries, and removing them would widen what it does.
- **It fails closed.** No answer within the timeout (default 2 s, at
  most 30 s), an error status or an answer that does not parse: the read
  is `denied` and delivers nothing.
- **Only verified facts.** The subject is the agent with its owner, key
  fingerprint and the user's OIDC `(iss, sub)`, and for a hiveD binding
  the hive, colony, agent and Run from the verified token; over the
  SPIFFE listener (ADR-0021) also the peer's verified SPIFFE ID. The purpose
  and the reported client name, which the caller chose, are never sent
  (vibeD ADR-0003, invariant 2).
- **In the ledger.** A read that withheld something records it in a new
  optional event field `withheld`: per category and scope, the entry
  versions kept back and the PDP's reason for the user
  (`reason_user`). It is part of the hash when present and absent
  otherwise, so earlier hashes do not change. The agent's view lists
  the withheld categories and scopes, not their content.
- **Cache.** Off by default; `cache_ttl` (at most 1 h) keeps definite
  answers keyed by the whole request. A change in the PDP then applies
  within that time. Failures are never cached.

## Options considered
- *Ask the PDP once per entry.* Finer, but one evaluation per entry on
  every read, and entry ids mean nothing to a central policy. Category
  and scope are what policies name.
- *Ask the PDP before the merge.* Withholding a strong entry would let
  a weaker one it shadows through, which the user never meant to
  deliver.
- *Let the PDP drop boundaries like any category.* It would make agents
  less constrained, the opposite of narrowing.
- *Fail open when the PDP is down.* The policy would stop applying
  exactly when someone breaks the PDP.
- *A separate ledger event per withheld group.* More records and two
  events for one read; one read stays one event (spec/access.md).
- *Send the purpose to the PDP.* Useful to policies, but the caller
  chooses it; a policy on it could be talked around.

## Consequences
- A configured PDP is on the read path of every delivered read; its
  latency adds to each resolve, and its outage blocks reads (by design).
- Ledger, export and the web UI know the `withheld` field. Migrations:
  SQLite 0009, Postgres 0011.
- `check_outcome` and `propose_update` do not ask the PDP: they name
  entries the agent already received.

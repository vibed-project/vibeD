# ADR-0003: Merge rules and the boundary rule

## Status
Accepted (2026-11-29).

## Context
A resolve combines entries from up to five scopes into one view for the
calling agent. The brief requires a resolution order and that boundaries
"cannot be weakened by a stronger scope, only tightened". With free-text
values (ADR-0002) the engine cannot judge whether one boundary is tighter
than another.

## Decision
1. **Scope order, weakest to strongest:** `org < team < user < workspace < agent`.
   A resolve considers `org`, `team`, `user`, the caller's workspace (if
   any) and the caller's agent id. Entries for other workspaces or agents
   are never considered.
2. **Merge identity:** `(category, key)`. Entries without a key never
   collide and are all delivered.
3. **style, preference, expectation, context:** for the same
   `(category, key)`, the entry at the strongest scope wins. The result
   names the winner and the ids of entries it shadowed.
4. **boundary is additive:** a stronger scope may add boundaries; it can
   never remove, shadow or replace a weaker-scope boundary. When several
   scopes hold a boundary with the same key, all of them are delivered.
   M3 adds schema-defined tightening comparators for typed boundaries;
   until then no boundary is ever dropped by merging.
   *Amended by [ADR-0010](ADR-0010-boundary-comparators.md):* a typed
   boundary that is at least as strict as every other one of its group
   replaces them; nothing weaker is ever delivered.
5. **Excluded from every resolve:** soft-deleted entries; entries with
   `sensitivity = restricted` (M1 never delivers them; M2 makes them
   grantable).
   *Amended by [ADR-0007](ADR-0007-grants-and-consent.md):* from M2 the
   grant filter runs before merge and decides which entries, including
   restricted ones, are candidates.
6. **Ordering of the result:** by category in the order `boundary, style,
   preference, expectation, context`, then scope weakest to strongest,
   then key, then id. The order is deterministic so that identical inputs
   give identical ledger events.

## Options considered
- *Strongest wins for boundaries too* — simple, but violates the brief:
  an agent-scope entry could silently replace an org boundary.
- *Drop the weaker boundary when the stronger one has the same key* —
  assumes the stronger one is tighter, which free text cannot show.

## Consequences
- Boundaries can only accumulate; a user who wants to change an inherited
  boundary must change it at its own scope (or, in M4, ask an admin).
- The merge engine is pure (no I/O) and fully table-tested, including all
  five levels even though M1 only edits user, workspace and agent.
- Contradicting free-text boundaries are both delivered; the agent sees
  both. Detecting contradictions is out of scope.

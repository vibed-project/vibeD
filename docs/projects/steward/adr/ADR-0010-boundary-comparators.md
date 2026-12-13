# ADR-0010: Comparators for typed boundaries

## Status
Accepted (2026-11-29). Amends rule 4 of
[ADR-0003](ADR-0003-merge-and-boundary-rule.md).

## Context
ADR-0003 makes boundaries additive: every boundary from every scope is
delivered, so none can be weakened. That is safe, but agents receive
redundant or conflicting duplicates. For example, "max 400 changed
lines" at user scope and "max 600" at agent scope. ADR-0003 deferred
"schema-defined tightening comparators" to M3. On 2026-11-29 the user
chose to build them now (decision D13) rather than waiting for org and
team scopes in M4.

## Decision
- **Where it applies:** boundaries with the same `key` whose `schema`
  is the same comparable template (`forbidden_actions`, or
  `numeric_limit` with the same metric, unit and bound).
- **Rule:** if one of these boundaries is at least as strict as every
  other one in its group, only that one is delivered. The others are
  listed in its `tightened` array. Among equally strict candidates, the
  one at the strongest scope is delivered, then the lowest id.
- **Otherwise all are delivered**, as in ADR-0003. "Otherwise" means:
  - incomparable data;
  - different templates;
  - free text;
  - custom schemas;
  - no single strictest member.
- **Never weaker:** the delivered boundary is at least as strict as each
  boundary it replaces, so nothing is lost by merging. This holds
  whatever the scopes are. A stronger scope cannot deliver a looser
  boundary, because the looser one is never chosen.
- **Restricted boundaries** take part only when the grant includes
  restricted entries (ADR-0007). A boundary the agent may not see never
  tightens one it may.
- `tightened` is separate from `shadowed`. `shadowed` keeps its meaning
  for non-boundary categories, where the strongest scope wins.

## Options considered
- *Keep boundaries additive (recommended at the time):* zero risk, more
  duplicates. Rejected by the user.
- *Strongest scope wins for typed boundaries:* simple, but lets an agent
  scope loosen a user boundary. Violates the brief.
- *Synthesize a merged boundary, for example the union of forbidden
  actions:* the delivered entry would be one nobody wrote, and the
  ledger could not name its version.

## Consequences
- Merge stays pure and deterministic. The comparator matrix in
  spec/templates.md is table-tested, with mutation checks on each
  comparator.
- The ledger records only the delivered boundary's `{id, version}`. The
  tightened ones were not delivered.
- M4's org and team scopes get the same behaviour without new rules.

# ADR-0019: Rules that approve agent suggestions

## Status
Accepted (2026-12-13). Decisions D35–D41 of the M7 plan. Amends
[ADR-0011](ADR-0011-proposals.md), which left auto-approval out of
scope.

## Context
Agents suggest profile changes with `propose_update`, and each
suggestion waits until the user approves or rejects it (ADR-0011).
Agents that pick up small preferences ("prefers tables", "uses pnpm")
produce a steady stream of them. Users then approve without reading,
which is worse than a narrow rule they chose on purpose.

Consent stays the user's (ADR-0007): an agent gets nothing until the
user approves its key, and only what its grant allows. A rule must not
weaken that. It also must not let one agent steer the others without
the user noticing: an entry in the `user` scope reaches every agent.

## Decision
- **A rule approves suggestions, nothing else.** New keys and access
  requests always need the user. They are one-time consent decisions;
  automating them would let any program that can start `stewardd mcp`
  read the profile.
- **What a rule covers.** One agent, named exactly. Kinds `create`
  and/or `update`; never `delete`. Categories from `style`,
  `preference`, `context` and `expectation`; never `boundary`. Scope
  patterns `agent` (the agent's own scope), `workspace:*` and `user`;
  `user` is opt-in and the UI warns about it. Only `normal` sensitivity.
  A daily cap (1 to 50, default 10) and an optional expiry.
- **One active rule per agent, immutable.** Saving a rule for an agent
  revokes its previous one, so "approved by rule X" always names
  exactly what allowed the change, as for grants.
- **Where it runs.** Inside the transaction that stores the suggestion,
  after the existing propose checks (approved key, active grant,
  validation). If the agent's active rule matches, the suggestion is
  approved through the same path as a user approval, without edits or
  rebase. For an `update`, the existing entry must match the rule too
  (category, scope, sensitivity) and still be at the version the agent
  saw. Anything that does not match, or would fail, leaves the
  suggestion pending; it is never half-applied and never an error
  because of the rule.
- **Revoking stops it at once.** Revoking the rule, the agent's key or
  its grant takes effect on the next suggestion; a suggestion without
  an approved key and active grant is refused before rules are looked
  at.
- **Traceable without a ledger change.** The suggestion records
  `decided_by = rule:<id>` and the entry keeps
  `source = agent_proposal:<agent>`. The ledger keeps recording reads
  and owner events; its kinds and hash rule do not change (ADR-0018).
- **Undo.** An approval by a rule can be undone while the entry is
  still at the version the rule wrote: an update gets a new version
  with the previous content, a create is deleted (soft), both with
  `source = user`. The suggestion becomes `undone`. Nothing is
  rewritten.
- **The user's own rules only.** In shared mode a signed-in user makes
  rules for their own profile. Admins cannot make rules for users, and
  org and team entries cannot be proposed at all (ADR-0011).
- **Creating a rule is a consent step.** The CLI asks for confirmation
  at a terminal, as `stewardd agents approve` does; the web UI and REST
  need the admin token (local) or the user's session (shared).

## Options considered
- *Also auto-approve keys of a named agent.* Removes a one-time click
  but lets any local program claim that name and read the profile.
- *Rules over all agents, or by text pattern.* Less typing, but the
  user can no longer say which agent may change what; text patterns are
  easy to get wrong and to game.
- *An `auto_approve` event in the ledger.* More audit in one place, but
  adds a ledger kind for an action the user did not take at that moment,
  and the change is already recorded in the entry's history and the
  suggestion.
- *Admin rules in shared mode.* The operator would decide what agents
  write into a user's profile.

## Consequences
- `propose_update` may now return `status: "approved"` with the entry
  id and version; agents that only expected `pending` keep working
  (an addition, ADR-0018).
- A manipulated agent can still write what its rule allows. The default
  (own scope, no boundaries, no restricted, a cap) and undo limit the
  damage; the security model says so.
- Rules are not in `steward-export/1`: its top level is closed, and
  like grants they would not be imported. The exported suggestions
  carry `decided_by`, so what a rule approved is in the file. Exporting
  the rules themselves waits for a new format version.
- Erasing an account removes its rules with everything else.

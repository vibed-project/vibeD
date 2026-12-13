# ADR-0007: Grants, consent and the resolve decision

## Status
Accepted (2026-11-29). Amends ADR-0003 rule 5 (restricted entries).

## Context
The brief says "no grant means no access". Grants give an agent
permission to read some categories in some scopes, with an optional
expiry. Consent happens on first access, and revoking must take effect
on the next resolve. Two questions were left open: should boundaries
need a grant, and what should "public" mean? The user decided both on
2026-11-29.

## Decision
- **Grant** fields: `{id, owner_id, agent_id, categories[], scopes[],
  include_restricted, expires_at?, created_at, revoked_at?}`.
  - **Grants are immutable.** Changing one revokes it and creates a new
    one, so the `grant_id` in a ledger record always names exactly the
    permission that was used.
  - **An agent has at most one active grant.** Active means not revoked
    and not expired.
- **Scope patterns** in `scopes`:
  - `org` and `team`: accepted now, used from M4 on.
  - `user`.
  - `workspace:*` or `workspace:<id>`.
  - `agent`: the caller's own agent scope. No agent can be granted
    another agent's entries.
  - The default grant is `[org, team, user, workspace:*, agent]`.
- **Boundaries are always delivered to an approved agent.** `boundary`
  is always included in a grant's categories and cannot be removed
  (decision D9). A grant may narrow the scopes. The UI shows the
  boundary category as fixed.
- **Restricted entries** are delivered only with
  `include_restricted: true`, and still only in granted categories and
  scopes. This replaces M1's "never delivered".
- **Public entries need no category grant, but do need approval**
  (decision D10). An approved agent receives public entries in its
  granted scopes even if their category is not in the grant. Pending and
  unknown agents receive nothing at all. This is stricter than the
  brief.
- **The grant filter runs before merge** (ADR-0003). Merge ranks and
  shadows only what the agent may see, so an entry the agent may not see
  never shadows one it may.
- **Resolve decision.** It is computed inside the resolve transaction on
  every call:

  | Situation | Decision | Entries |
  |---|---|---|
  | No key, unknown key, key bound to another agent, or revoked key | `denied` | none |
  | Key `pending` | `pending` | none |
  | Key approved, no active grant (revoked or expired) | `denied` | none |
  | Key approved, active grant | `delivered` | filtered and merged |

  Every decision is written to the ledger. `grant_id` is set only for
  `delivered`.
- **Approval.** Approving a pending key approves it and creates the
  agent's default grant (all categories, the default scopes, no
  restricted entries, no expiry). Alternatively the user can save a
  narrower grant in the same step.
- **`request_access(categories, reason)`** creates an access request
  that is shown in the UI.
  - Approving a request replaces the agent's active grant with one that
    adds those categories.
  - Only the user can turn a request into a grant.
  - Each agent has at most one open request; a new one replaces the old.
  - Requests are not access events, because nothing is delivered.
- **Revoking** an agent revokes all its keys and its active grant.
  Revoking a grant alone keeps the keys, so the user can grant again
  without a new pairing.

## Options considered
- *Boundaries grantable like any other category.* A narrow grant would
  leave an agent unaware of hard constraints. Rejected (D9).
- *Public entries for every agent, including pending ones* (the brief's
  wording). Rejected (D10), so that "a new agent gets nothing" holds
  without exceptions.
- *Mutable grants.* The ledger could not show which permission was
  used. Rejected.
- *Several active grants per agent.* Unions are harder to show and to
  revoke. This can be revisited with the org and team grants in M4.

## Consequences
- The M2 DoD holds by construction: no approved key means no entries,
  and a revocation is visible to the next transaction.
- Denied and pending reads are in the ledger. The user sees who tried,
  not only who succeeded.

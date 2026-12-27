# ADR-0013: Shared mode: tenancy, owners and roles

## Status
Accepted (2026-12-12). Decisions D15, D16 and D17 of the M4 plan.
Amended by [ADR-0023](ADR-0023-several-teams-per-user.md) (M9): a user
may be in several teams; "One team per user" below no longer holds.

## Context
Up to M3 StewarD runs for one person: every row has `owner_id = "local"`
(ADR-0005), and the `org` and `team` scopes exist in the schema and the
merge engine (ADR-0003) but cannot be edited. M4 adds a shared service
that many people in one organisation sign in to. The org and team
entries then have to be written once, by admins, and read by everyone
they apply to. Each user's own entries, agents, grants and ledger have
to stay theirs.

## Decision
- **One org per deployment.** A shared StewarD serves exactly one
  organisation. Several organisations run several deployments.
- **Owners.** `owner_id` names whose data a row is:

  | Owner | Holds | Format |
  |---|---|---|
  | local user (local mode) | everything | `local` |
  | user (shared mode) | user, workspace and agent entries; keys; grants; requests; proposals; the ledger | `user:` + first 32 hex characters of SHA-256(`iss` + `"\n"` + `sub`) |
  | the org | `org` entries | `org` |
  | a team | that team's `team` entries | `team:<team id>` |

  The owner of a user comes only from the OIDC issuer and subject
  (ADR-0014), never from an email or a display name.
- **Scope and owner match.** An `org` entry is stored under `org`, a
  `team` entry under its team, and the other scopes under a user. The
  store refuses any other combination. In local mode `org` and `team`
  entries stay not editable, as in M1–M3.
- **One team per user.** In M4 a user belongs to no team or one team.
  Merge keeps one rank for teams, so ADR-0003 and ADR-0010 do not change.
  A login that maps to two teams is refused (`ambiguous_team`), so a
  user's team boundaries never silently disappear.
- **Resolve reads three owners.** A resolve for a user's agent reads the
  user's entries, the `org` entries and the user's team's entries, then
  applies the grant filter and merge exactly as before. The scope gives
  the rank; the owner is only where the entry is stored.
- **Ledger.** One chain per user, as before. Org and team owners have no
  chain: nobody reads as an org. Access events refer to entries by
  `{id, version}`; ids are unique across owners.
- **Roles come from OIDC groups**, mapped in configuration:

  | Role | May |
  |---|---|
  | member (every signed-in user) | edit their own user, workspace and agent entries; manage their own agents, keys, grants, requests and proposals; read their own ledger; read the org entries and their team's entries |
  | `team_admin:<id>` | also create, change and delete that team's entries |
  | `org_admin` | also edit org entries; list users (name, team, last login, disabled) and disable or enable them |

- **Admins do not see users' data.** No role can read another user's
  entries, agents, keys, grants, requests, proposals or ledger.
- **No restricted entries at org or team scope.** Sensitivity there is
  `public` or `normal`; `restricted` is refused (400 `invalid`).
- **Membership is stored at login.** An agent resolves without its user
  being signed in, so the user's team and roles are those of their last
  login. Disabling a user takes effect at once: all their agents are
  then `denied`.
- **Proposals stay in the user's scopes.** An agent cannot propose org or
  team entries (ADR-0011 unchanged).

## Options considered
- *Several orgs per deployment.* An org id on every row and query, and
  cross-org isolation tests, for a need nobody has yet. The owner layout
  leaves room to add it.
- *Several teams per user.* Needs a new merge rule for two same-rank
  entries with the same key (side by side, flagged as `conflict`).
  Deferred until there is a real case.
- *Org and team entries copied into each user's owner.* Simple reads,
  but every org edit fans out to every user and the history splits.
- *Admins see users' ledgers.* Useful for audits, but it contradicts
  "the profile and its ledger belong to the user". An org that needs an
  audit asks the user, who can export their ledger (M5).

## Consequences
- The store needs a scope-to-owner check, a users table and a team
  lookup. Services already take the owner as a parameter.
- Removing someone from a team in the IdP only takes effect at their next
  login. Org admins can disable a user at once.
- A user's ledger shows exactly which org and team entry versions their
  agents received.

# ADR-0023: Several teams per user

## Status
Accepted (2026-12-27). Decisions D50–D56 of the M9 plan. Amends
[ADR-0013](ADR-0013-shared-mode-tenancy-and-owners.md), which allowed a
user no team or one team and refused a login that mapped to two
(`ambiguous_team`).

## Context
People belong to more than one team: a platform engineer is also in the
on-call rotation, a data scientist in a product team. Today such a user
cannot sign in at all, or the operator has to give up one of their
teams in the role mapping.

ADR-0013 deferred several teams per user because merge has one rank for
teams: two teams can each have an entry with the same key, and nothing
says which one counts. For boundaries this is already settled: plain
boundaries are additive and typed ones keep the strictest (ADR-0003,
ADR-0010), whichever team they come from. The open question is the
other categories: two teams with a different `tone` style, for example.

## Decision
- **Any number of teams.** A login maps to every team whose member or
  admin groups the user is in. `ambiguous_team` goes away. A group may
  map to several teams. Membership is stored at login, as before, now
  as a set (`user_teams`).
- **One rank for all teams.** Teams stay between org and user, and no
  team outranks another. The operator does not order teams.
- **Same key from two teams: both, marked.** For style, preference,
  expectation and context, when the strongest entries with the same
  `(category, key)` are team entries from different teams, all of them
  are delivered, each with `conflict` listing the ids of the others.
  Nothing is dropped silently, and the agent and the user see both. An
  entry at a stronger scope (user, workspace, agent) shadows all of
  them, so the user settles a conflict with their own entry.
- **Boundaries do not change.** Plain boundaries from every team are
  delivered; typed ones with the same key and template keep the
  strictest, across teams. Among equally strict ones the lowest id wins,
  as for any tie at one rank.
- **Agents can tell teams apart.** A delivered `team` entry carries
  `team_id`. Its scope stays `team`.
- **Grants do not change.** The `team` scope pattern means the user's
  team entries, now from all their teams. There is no per-team pattern.
- **Additive API (ADR-0018).** `/v1/me` and the users list gain
  `team_ids`, sorted. `team_id` stays: the team when there is exactly
  one, otherwise null. It is deprecated and goes in a later release.
  Team admins administer their own teams: `team_admin:<id>` per team.
- **Ledger and export do not change.** Access events name entry
  versions, which are unique across owners; export spaces are already
  per team.

## Options considered
- *Keep one team per user.* Simple, but people in two teams cannot sign
  in, which is the reason for this change.
- *A team order in the configuration.* `team_order: [platform, data]`
  would pick a winner, but the losing team's entry would disappear
  without anyone noticing, and the order would be the operator's, not
  the teams' or the user's.
- *Refuse the resolve on a conflict.* One clash between two teams would
  block every agent of every user in both.
- *A primary team per user.* Another setting to keep in sync with the
  identity provider, and the same silent loss for the other teams.

## Consequences
- A login refused before (`ambiguous_team`) now succeeds. Configurations
  that were valid stay valid; a group in two teams becomes valid.
- Migrations add `user_teams` (SQLite and Postgres), filled from
  `users.team_id`, which is kept for one release.
- The view's entries gain the optional fields `team_id` and `conflict`.
  A user in one team gets the same entries as before, now with
  `team_id` on team entries; only a user in several teams can get
  entries in a conflict.
- The web UI shows each team's entries under its name, has a team
  picker on the Team tab, and marks conflicts.
- Removing a user from a team in the identity provider takes effect at
  their next login, as before.

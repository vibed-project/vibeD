---
sidebar_position: 5
title: Local and shared mode
---

# Local and shared mode

StewarD runs in one of two modes. The entries, grants, suggestions,
checks and ledger work the same in both; what differs is who uses it,
where it stores data and how people and agents prove who they are.

| | Local mode | Shared mode |
|---|---|---|
| For | one person on one machine | an organization |
| Start | `stewardd serve` | `stewardd serve --config steward.yaml` with `mode: shared` |
| Storage | a SQLite file in your home directory | PostgreSQL |
| Listens on | loopback only (`127.0.0.1:7474`) | any address, behind a public HTTPS URL |
| People sign in with | the admin token in the `stewardd ui` link | your OIDC provider |
| Agents connect with | stdio (`stewardd mcp --agent`, key created on first start) or HTTP with an issued key | HTTP with a key the user issued, `stewardd mcp --remote`, or hiveD run tokens |
| Entry scopes | user, workspace, agent | org and team too |
| Outbound network | none | the database and the OIDC provider |

Neither mode sends telemetry.

## Local mode

The default. One owner, a database file readable only by you, and a web
UI on loopback. Agents usually run `stewardd mcp` themselves over stdio,
so you do not even need `serve` running except for the UI or for HTTP
clients. All processes share the one database file.

Local mode runs as your OS user, like your agents. Its protections stop
careless or overly helpful agents, not malicious code running as you;
see [Security and threat model](../operations/security.md).

## Shared mode

One StewarD serves a whole organization:

- **Each person has their own** profile, agents, grants, suggestions and
  ledger. No route takes an owner id; every request acts for the
  signed-in user, or for the user who owns the agent's key.
- **Org and team entries** are maintained by admins and delivered to
  every member's agents, merged with the member's own entries. A
  member's entry can override an org style, but never remove an org
  boundary.
- **Roles come from your identity provider's groups:** member, team
  admin and org admin. A person can be in several teams; their agents
  get every team's entries.
- **hiveD agents** can read their user's profile with the run token
  hiveD signs for each Run.

An example: Acme's platform team sets an org boundary "Never deploy to
production on Fridays" and a team expectation "Every change has a
runbook entry". Mara, a member of the platform team, adds her own style
entries. When her Claude Code resolves, it gets the org boundary, the
team expectation and her own entries, filtered by the grant Mara gave
it. Mara's colleague on another team never sees the platform team's
entries, and neither sees the other's personal entries or ledger.

If Mara also joins the data team, her agents get both teams' entries.
When both teams set the same style or preference, her agents get both,
marked as a conflict, until Mara adds her own entry for it
([Several teams](../guides/shared-mode.md#several-teams)).

Shared mode does not change local mode. To set it up, see
[Run shared mode](../guides/shared-mode.md) and
[Deploy on Kubernetes](../guides/deploy-kubernetes.md). To bring a
local profile along, see
[Move from local to shared mode](../guides/move-to-shared.md).

## Not in shared mode yet

Several organizations per deployment (planned) and several users per
hiveD agent: a binding is one user's, and a Run that hiveD marks as
acting for someone else gets nothing
([One user per agent](../guides/hived-agents.md#one-user-per-agent)).

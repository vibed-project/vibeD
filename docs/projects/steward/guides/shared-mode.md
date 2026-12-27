---
sidebar_position: 7
title: Run shared mode
---

# Run shared mode

This guide sets up one StewarD for an organization: people sign in
through your OIDC provider, each keeps their own profile, agents and
ledger, and admins maintain org and team entries. To run it on
Kubernetes, follow this page for the provider and roles, then
[Deploy on Kubernetes](deploy-kubernetes.md). What shared mode is:
[Local and shared mode](../concepts/local-and-shared-mode.md).

> Shared mode is pre-alpha: configuration and APIs may still change.

## 1. Prepare Postgres, the provider and a URL

- **PostgreSQL** (tested with Postgres 17): a database and a user that
  may create tables in it. StewarD applies its migrations at startup.
- **An OIDC provider.** Register StewarD as a confidential client with
  the redirect URI `<public_url>/v1/auth/callback`. StewarD asks for the
  `openid` and `profile` scopes and reads the users' groups from the ID
  token (claim `groups` by default). If your provider sends groups only
  when asked for a `groups` scope, as Dex and Okta do, set
  `extra_scopes: [groups]` in step 2; without it, users get no roles,
  and with `allowed_groups` set nobody can sign in.
- **A public HTTPS URL**, such as `https://steward.example.org`.
  Terminate TLS in StewarD (`tls`) or at a proxy or ingress in front of
  it.

Plan the groups: one group whose members may sign in at all, one for
org admins, and per team one group of members and one of team admins.

## 2. Write the configuration

`steward.yaml`, for Acme with one team, `platform`:

```yaml
mode: shared
listen: ":7474"
public_url: https://steward.example.org
database:
  url_env: STEWARD_DATABASE_URL          # or url_file: /run/secrets/database-url
oidc:
  issuer: https://idp.example.org/realms/acme
  client_id: steward
  client_secret_file: /run/secrets/oidc-client-secret
  allowed_groups: [steward-users]
  # extra_scopes: [groups]               # for Dex, Okta and similar
roles:
  org_admin: [steward-admins]
  teams:
    platform:
      members: [team-platform]
      admins: [team-platform-leads]
```

Secrets are never in the file: it names the environment variable or
file that holds them, and they are never logged. Every key is described
in [Configuration and environment](../reference/configuration.md).

StewarD checks the whole file before it starts and reports every
problem at once, for example:

```
stewardd: steward.yaml: public_url "https://steward.example.org/app": must be https://host[:port] with no path
database: set exactly one of url_env and url_file
oidc: issuer, client_id and client_secret_file are required
```

Unknown keys are an error too, so a typo does not go unnoticed.

## 3. Start it

```sh
export STEWARD_DATABASE_URL='postgres://steward:…@db.example.org:5432/steward?sslmode=require'
stewardd serve --config steward.yaml
```

Database migrations and OIDC discovery run before the server listens;
if either fails, `stewardd serve` exits with an error. `--addr` cannot
be combined with `--config` (use `listen`), and `--db` is refused in
shared mode.

Check it:

```sh
curl https://steward.example.org/readyz
```

```
ok
```

`/healthz` answers while the process is up, `/readyz` while the
database is reachable (otherwise 503 `not ready`). Both are exempt from
the host check and need no session.

## 4. Sign in and check the roles

Open the public URL and choose **Sign in**. Roles come from the groups
claim at each sign-in:

| Role | Can |
|---|---|
| member | edit their own profile, agents, grants and suggestions; read the org's entries and the entries of each of their teams |
| team admin | as member, and edit the entries of the teams they are an admin of |
| org admin | as member, edit org entries, read any team's entries, and disable or enable users (not themselves) |

- A user belongs to every team their groups map to, or to none. A group
  may map to several teams, and a team admin is also a member of that
  team.
- Sign-in is refused when `allowed_groups` is set and the user is in
  none of them, or when an org admin has disabled them.
- Sessions end 2 hours after the last request or 12 hours after sign-in,
  whichever comes first, or with **Sign out**. Roles are read at
  sign-in, so a changed group membership applies at the next sign-in.

After sign-in, the UI shows **My profile** (your entries, with the
org's and your teams' read-only beside them, each team entry labelled
with its team), **Suggestions**,
**Agents** and **Who read what** for your own agents, **Organization**
and **Team** for the shared entries, and **Users** for org admins.

### Several teams

If two of a user's teams set the same key in style, preference,
expectation or context, and the user has no entry of their own for it,
their agents get both entries. Each carries `team_id` and names the
other in `conflict`, and the text an agent reads says so:

```
Style (how to talk to the user):
- Terse. [team platform] (id 01MAW08PHH4GA64G4PGHVESTQG, version 1)
  Conflicts with 01MAW08PHH4GA64G4PGM52HTHS from another of the user's teams; the user has not said which applies.
- Friendly. [team data] (id 01MAW08PHH4GA64G4PGM52HTHS, version 1)
  Conflicts with 01MAW08PHH4GA64G4PGHVESTQG from another of the user's teams; the user has not said which applies.
```

In **My profile** both entries are marked *conflicts with team …*, and
**Settle with my own entry** opens a new entry with that key. The
user's own entry shadows both, and the marks go away. A user in several
teams picks the team on the **Team** tab, and can edit only the teams
they are an admin of. Boundaries never conflict: every team's boundaries are delivered,
and of comparable typed ones the strictest wins. Details:
[ADR-0023](https://github.com/vibed-project/StewarD/blob/main/docs/adr/ADR-0023-several-teams-per-user.md).

## 5. Write org and team entries

An org admin adds org entries on **Organization**, a team admin team
entries on **Team**. They go to every member's agents (team entries to
the team's members), merged with each member's own entries as usual:
the stronger scope wins for the same key, and org and team boundaries
can never be removed by a user entry. Org and team entries cannot be
`restricted`.

Over the API, with a signed-in session cookie, org entries are under
`/v1/org/entries` and team entries under `/v1/teams/{team}/entries`,
with the same body as `/v1/entries` and scope `org` or `team`. See the
[HTTP API reference](../reference/http-api.md).

Coming from local mode? Users import their own profile, and admins the
org and team entries of the same export: see
[Move from local to shared mode](move-to-shared.md).

## 6. Connect agents

In shared mode keys are not created on first connect. Each person
creates a key per agent on **Agents** ("Connect an agent"); it is shown
once, approved with the default grant, and belongs to that person. HTTP
clients connect to `<public_url>/mcp` with the key; stdio-only clients
use `stewardd mcp --remote`. Step by step:
[Connect to a shared StewarD](connect-clients.md#connect-to-a-shared-steward).

An agent of a user receives that user's own entries plus the org's and
the user's team's entries, filtered by the agent's grant.
`check_outcome` can check an org or team expectation the agent can see;
`propose_update` can only target the user's own entries.

The `stewardd agents` and `stewardd ledger` commands act on a local
database only; in shared mode, use the web UI.

hiveD agents can read profiles with signed run tokens instead of keys:
[Bind hiveD agents](hived-agents.md).

## 7. Offboard someone

An org admin opens **Users** and disables the user. Their sessions end
at once, sign-in is refused, and their agents get nothing. Over the API:
`POST /v1/users/{owner_id}/disable`, and `/enable` to undo it.

To remove their data as well, choose **Erase** next to the disabled
user. Their entries with every version, agents, keys, grants,
requests, suggestions and ledger are deleted for good. They stay in the
list as a disabled user named "erased", so they cannot sign in again;
enabling them would let them start an empty account. Over the API:
`POST /v1/users/{owner_id}/erase` with the body
`{"confirm": "<owner_id>"}`. Org and team entries they wrote stay.

Users can also erase their own account: see
[Erase your account](export-your-data.md#erase-your-account-shared-mode).

## Housekeeping

Expired sessions and login states are deleted every 10 minutes. Shared
mode connects only to its database and the OIDC provider, and sends no
telemetry. Backups and upgrades:
[Data, backups and upgrades](../operations/data.md).

The full specification is
[spec/shared-mode.md](https://github.com/vibed-project/StewarD/blob/main/spec/shared-mode.md).

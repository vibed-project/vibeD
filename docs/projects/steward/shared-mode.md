---
sidebar_position: 7
title: Shared mode (preview)
---

# Shared mode (preview)

> **Preview.** Shared mode is part of milestone M4, which is still in
> progress. What this page describes works on `main` today. There is no
> container image or Helm chart yet: you build `stewardd` yourself and run
> it next to a Postgres database you provide. Configuration and APIs may
> still change.

In shared mode one StewarD serves a whole organization. People sign in
through your identity provider (OIDC), each keeps their own profile,
agents, grants and ledger, and admins maintain `org` and `team` entries
that every member's agents receive. Local mode does not change.

## What you need

- PostgreSQL (the tests run against Postgres 17).
- An OIDC provider. Register StewarD as a confidential client with the
  redirect URI `<public_url>/v1/auth/callback`. StewarD asks for the
  `openid` and `profile` scopes, so configure the provider to put the
  users' groups in the ID token (claim `groups` by default).
- A public HTTPS URL. Terminate TLS in StewarD (`tls`) or at an ingress
  in front of it.

## Configuration

```sh
stewardd serve --config steward.yaml
```

```yaml
mode: shared                      # local (default) | shared
listen: ":7474"
public_url: https://steward.example.org   # Host check, OIDC redirect, cookies
tls:                              # optional; omit when an ingress terminates TLS
  cert_file: /etc/steward/tls.crt
  key_file: /etc/steward/tls.key
database:
  url_env: STEWARD_DATABASE_URL   # exactly one of url_env, url_file
  # url_file: /run/secrets/database-url
oidc:
  issuer: https://idp.example.org/realms/acme
  client_id: steward
  client_secret_file: /run/secrets/oidc-client-secret
  groups_claim: groups            # default "groups"
  allowed_groups: [steward-users] # optional; empty means any user of the issuer
roles:
  org_admin: [steward-admins]     # groups whose members are org admins
  teams:                          # team id → groups
    platform:
      members: [team-platform]
      admins: [team-platform-leads]
trusted_issuers:                  # optional: hiveD agents, see below
  - hive: acme
    keys:
      - kid: k1
        public_key_hex: "…64 hex characters (Ed25519 public key)…"
```

- Unknown keys are an error. `--addr` cannot be combined with `--config`,
  and `--db` is refused in shared mode.
- Secrets (database URL, OIDC client secret) are read from the named
  environment variable or file and never logged.
- `public_url` must be `https://host[:port]` with no path (`http` only
  for localhost). Every request's Host must match it.
- Database migrations and OIDC discovery run before the server listens;
  if either fails, `stewardd serve` exits with an error.
- `mode: local` in a config file works like the flags: it reads only
  `listen`, which must be a loopback address.

## Roles and teams

Roles come from the groups claim at each sign-in:

| Role | Can |
|---|---|
| member | edit their own profile, agents, grants and suggestions; read the org's entries and their team's entries |
| team admin | as member, and edit their own team's entries |
| org admin | as member, edit org entries, read any team's entries, and disable or enable users (not themselves) |

- A user belongs to at most one team. A group may map to only one team,
  and a team admin is also a member of that team.
- Sign-in is refused when `allowed_groups` is set and the user is in none
  of them, when their groups map to more than one team, or when an org
  admin has disabled them. Disabling a user ends their sessions at once,
  and their agents get nothing.
- `org` and `team` entries cannot be `restricted`.

## What people see

After **Sign in**, the web UI shows:

- **My profile**: your own entries, with the org's and your team's
  entries read-only beside them.
- **Suggestions**, **Agents**, **Who read what**: as in local mode, for
  your own agents and ledger.
- **Organization**: org entries, editable by org admins.
- **Team**: your team's entries, editable by its admins; org admins pick
  any team to read.
- **Users** (org admins): the user list, disable and enable.

Sessions end 2 hours after the last request or 12 hours after sign-in,
whichever comes first, or with **Sign out**.

## How agents read

An agent of a user receives that user's own entries plus the org's and
the user's team's entries, filtered by the agent's grant and merged as
usual: the stronger scope wins, and org and team boundaries can never be
removed by a user entry. `check_outcome` can check an org or team
expectation the agent can see. `propose_update` can only target the
user's own entries.

## Connecting agents

In shared mode keys are not created on first connect. Create one per
agent on the **Agents** page ("Connect an agent"). It is shown once,
approved with the default grant, and belongs to you.

- **HTTP clients** connect to `<public_url>/mcp` and send the key as
  `Authorization: Bearer stwd_...`, for example:

  ```sh
  claude mcp add --transport http steward https://steward.example.org/mcp \
    --header "Authorization: Bearer stwd_..."
  ```

- **stdio-only clients** use `stewardd mcp --remote`, which relays stdio
  to the shared service. Save the key in a file only you can read, then:

  ```sh
  claude mcp add steward -- stewardd mcp --remote https://steward.example.org \
    --key-file ~/.config/steward/keys/claude-code.key
  ```

  `--remote` needs `--key-file`, accepts `--workspace`, and refuses
  `--agent` and `--db`: the key decides the agent, and no local database
  is opened. If the service cannot be reached or refuses a request, the
  client gets an error saying why, also written to stderr.

The `stewardd agents` commands act on a local database only; in shared
mode, manage agents in the web UI.

## hiveD agents

If `trusted_issuers` lists a hive, agents run by hiveD can read profiles
with the run token their Keeper signs for each Run; they need no
StewarD key. StewarD checks each token against the configured public
keys and fetches nothing.

A user binds a hiveD agent on the **Agents** page ("Bind a hiveD
agent"): the hive, the colony, the hiveD agent, and the agent id it gets
in their StewarD. The binding is approved with the default grant (if
that agent id has none yet), its Runs then read that user's profile, and
the ledger records the client as `hived:<agent>@<version>` with the Run
as session. A hiveD agent can be bound by one user at a time; once that
binding is revoked, anyone can bind it again. See
[ADR-0015](adr/ADR-0015-hived-run-tokens.md).

## Operations

- `GET /healthz` answers 200 while the process is up, `GET /readyz` while
  the database is reachable (503 `not ready` otherwise). Both need no
  session and are exempt from the Host check; local mode serves them too.
- Expired sessions and login states are deleted every 10 minutes.
- Shared mode connects only to its database and the configured OIDC
  issuer, and sends no telemetry.

## Not in shared mode yet

Several organizations per deployment, several teams per user, SPIFFE
identities, export and delete of your data, and automatic approval rules
are not part of M4. The full specification is
[spec/shared-mode.md](https://github.com/vibed-project/StewarD/blob/main/spec/shared-mode.md);
the decisions are [ADR-0013](adr/ADR-0013-shared-mode-tenancy-and-owners.md)
(tenancy and owners), [ADR-0014](adr/ADR-0014-shared-mode-identity-and-sessions.md)
(identity and sessions), [ADR-0015](adr/ADR-0015-hived-run-tokens.md)
(hiveD run tokens) and [ADR-0016](adr/ADR-0016-postgres-driver.md)
(Postgres).

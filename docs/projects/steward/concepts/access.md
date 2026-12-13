---
sidebar_position: 2
title: Agents, keys and grants
---

# Agents, keys and grants

StewarD shares nothing by default. An agent receives entries only after
you approved its **client key** and while it has an active **grant**.
This page explains both, and what an agent sees in each state.

## Agent ids

Every client has an agent id, such as `claude-code`, `codex`, `cursor`
or `claude-desktop`. It is what you approve and grant, it selects which
`agent:<id>` entries apply, and it labels the client's reads in the
ledger. Pick one id per agent and keep it stable. Ids use letters,
digits and `. _ : -`, at most 128 characters.

## Client keys

What a client receives is decided by the key it presents, never by the
name it reports. A key has a fingerprint, such as `879f-16ba-de9c-401a`,
that the agent shows you so you can tell keys apart, and one of three
states:

| State | Meaning |
|---|---|
| `pending` | Registered, waiting for you. The agent gets nothing. |
| `approved` | You approved it. The agent gets what its grant allows. |
| `revoked` | You revoked it. Final: the agent gets nothing. |

Keys come from three places:

| Origin | How | Mode |
|---|---|---|
| `stdio` | `stewardd mcp --agent <id>` creates a key file on first start and registers the key as pending. You approve it once. | local |
| `issued` | You create the key (**Agents** tab, `stewardd agents add`, or the API) for an HTTP client. It is shown once and approved at once. | local and shared |
| `hived` | You bind a hiveD agent; its Runs present signed run tokens instead of a key. | shared |

StewarD stores only a SHA-256 hash of each key. A key used under
another agent id is refused.

## Grants

Each approved agent has at most one active grant: which entries it may
read.

| Field | Meaning | Default |
|---|---|---|
| `categories` | Categories it may read. `boundary` is always included. | all five |
| `scopes` | Scopes it may read from: `org`, `team`, `user`, `workspace:*` (any workspace), `workspace:<id>`, `agent` (its own agent scope) | all |
| `include_restricted` | Whether it gets entries marked `restricted` | no |
| `expires_at` | When the grant stops working | never |

Approving a key without choosing creates the default grant. Grants
never change in place: saving a new grant for an agent revokes its old
one in the same step, so the ledger can always name the exact grant a
read used.

Two rules always hold:

- **Boundaries are always delivered** to an approved agent (in the
  scopes it may read), so it knows your hard constraints.
- **Entries marked `public`** go to every approved agent (again in the
  scopes it may read), whatever categories its grant lists.

For example, this grant lets Codex read style and expectations, plus
boundaries, from `user` and `agent:codex` entries only, until the end
of January:

```json
{
  "agent_id": "codex",
  "categories": ["boundary", "style", "expectation"],
  "scopes": ["user", "agent"],
  "include_restricted": false,
  "expires_at": "2027-01-31T00:00:00Z"
}
```

## What an agent sees

Every `resolve` returns a **decision** and is recorded in the
[ledger](ledger.md), whatever the decision:

| Situation | Decision | What the agent is told |
|---|---|---|
| No key, unknown key, revoked key | `denied` | why, for example "The user revoked this client key (or their StewarD account is disabled), so StewarD shares nothing." |
| Key waiting for approval | `pending` | the fingerprint to approve and to run `stewardd ui` |
| Key approved, no active grant | `denied` | nothing to share |
| Key approved, active grant | `delivered` | the granted entries, merged |

A revoked agent's next read, as seen by the agent:

```
User profile from StewarD for agent "codex" (identity unverified, decision denied, key 989f-89ce-671a-b0ec). This read is recorded as access event 01M9QR68NP33FCXMHTFHQMMTX1.

The user revoked this client key (or their StewarD account is disabled), so StewarD shares nothing.
```

Changes apply to the very next read. A running client does not need to
restart.

## Asking for more

An agent that needs more can call `request_access` with the categories
and a reason. It grants nothing: the request waits in the **Agents** tab
until you **Allow** it (which adds those categories to the agent's
grant) or decline it. An agent has at most one open request; a new one
replaces it.

## Who decides

- **Local mode:** you, through the web UI, the CLI or the REST API. The
  UI and API need the admin token that `stewardd ui` puts in its login
  link. `stewardd agents approve` and `stewardd agents add` work only at
  a terminal and ask you to type the fingerprint or agent id, so an
  agent's non-interactive shell cannot approve itself.
- **Shared mode:** each signed-in user, for their own agents. Agents
  cannot use their key on the REST API.

See [Security and threat model](../operations/security.md) for what
this does and does not protect against.

## Next

- [Manage agent access](../guides/manage-access.md): approve, narrow, revoke.
- [Connect MCP clients](../guides/connect-clients.md).

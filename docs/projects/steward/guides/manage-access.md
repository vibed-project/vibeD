---
sidebar_position: 2
title: Manage agent access
---

# Manage agent access

How to approve an agent, narrow what it reads, answer its requests for
more, and take access away. Each task shows the web UI first, then the
CLI or REST API where they offer the same. The model behind it is in
[Agents, keys and grants](../concepts/access.md).

The API examples use local mode and this helper, which sends the admin
token:

```sh
TOKEN=$(cat ~/.local/share/steward/admin.token)   # macOS: ~/Library/Application Support/steward/admin.token
api() { curl -s -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' "$@"; echo; }
```

## See your agents

**Agents** lists every agent with its keys, grant and activity. At a
terminal:

```sh
stewardd agents list
```

```
AGENT        STATUS    KEYS                          GRANT                                          READS  REFUSED  LAST SEEN
codex        approved  989f-89ce-671a-b0ec approved  boundary,style,expectation                     2      0        2026-12-13 14:06:30
claude-code  approved  879f-16ba-de9c-401a approved  boundary,style,preference,expectation,context  1      1        2026-12-13 14:06:04
```

`stewardd agents list --json` prints the same with key ids, the full
grant and counts of checks and waiting suggestions.

## Approve a waiting agent

1. Open **Agents**. Under **Waiting for your approval**, find the agent
   and compare the fingerprint with the one the agent showed you.
2. Choose **Review and approve**.
3. Untick categories and scopes it should not read, optionally tick
   **Also share entries marked restricted** or set an expiry, then
   **Approve and grant**.

If the fingerprint does not match, choose **Reject this key** instead.
A key you do not recognise may be another program using that agent id.

At a terminal, `stewardd agents approve <agent>` asks for the
fingerprint and approves with the default grant (see the
[Quickstart](../quickstart.md#4-approve-the-agent)). Over the API,
approve a key by its id, optionally with a grant:

```sh
api -X POST http://127.0.0.1:7474/v1/keys/01M9QR4TTDWE8K9SKWBPKBHTB7/approve \
  -d '{"grant":{"categories":["boundary","style","expectation"]}}'
```

## Narrow what an agent reads

Mara wants Codex, which only reviews code, to read her style and
expectations from `user` and `agent:codex` entries, and to stop at the
end of January.

1. In **Agents**, choose **Change grant** on `codex`.
2. Under **What codex may read**, keep Style and Expectations (Boundary
   is always included).
3. Under **From which scopes**, keep only **Entries for all my agents**
   and **Entries written for this agent**.
4. Under **Limits**, set **Expires**, then **Save grant**.

Over the API:

```sh
api -X POST http://127.0.0.1:7474/v1/grants -d '{
  "agent_id": "codex",
  "categories": ["style", "expectation"],
  "scopes": ["user", "agent"],
  "expires_at": "2027-01-31T00:00:00Z"
}'
```

```json
{
  "id": "01M9QR64GS4BXCDE6NSGSE8GFA",
  "owner_id": "local",
  "agent_id": "codex",
  "categories": ["boundary", "style", "expectation"],
  "scopes": ["user", "agent"],
  "include_restricted": false,
  "expires_at": "2027-01-31T00:00:00Z",
  "created_at": "2026-12-13T13:06:30.553Z",
  "revoked_at": null,
  "active": true
}
```

`boundary` was added: an approved agent always receives your
boundaries. The new grant replaces the old one, and Codex's next read
no longer contains the `context` entry. A grant past its expiry is no
longer active; the agent then gets `denied` until you grant again.

## Answer a request for more access

An agent that calls `request_access` shows up in **Agents** with the
categories it asked for and its reason. **Allow** adds those categories
to its grant; **Decline** changes nothing. To list them over the API:

```sh
api http://127.0.0.1:7474/v1/requests?status=open
```

```json
{"requests":[{"id":"01M9QR5B7DSTJEVPQME6GP1BW7","agent_id":"claude-code","key_id":"01M9QR4TTDWE8K9SKWBPKBHTB7","categories":["preference"],"reason":"To match your coding preferences.","status":"open","created_at":"2026-12-13T13:06:04.653Z"}]}
```

Then `POST /v1/requests/{id}/approve` or `/reject`.

## Let small suggestions through

An agent's suggestions wait for you
([Review suggestions](review-suggestions.md)). For small ones you can
give the agent an approval rule instead: on the **Agents** tab, choose
**Approve suggestions without asking…** under the agent, or use
[`stewardd rules add`](../reference/cli.md#rules). A rule covers only
new or changed `style`, `preference`, `context` or `expectation`
entries that are not restricted, by default only in the agent's own
scope, and at most 10 a day. Before you allow `user` entries, which
every agent reads, the editor asks you to confirm. **Revoke rule**
ends it; revoking the agent ends it too. The whole walkthrough is in
[Let an agent keep small preferences up to date](approval-rules.md).

## Take access away

All three take effect on the agent's very next read. A running client
does not need to restart.

| To | Web UI | CLI | API |
|---|---|---|---|
| Stop reads but keep the key, so you can grant again later | **Revoke grant** | | `POST /v1/grants/{id}/revoke` |
| Revoke one key, for example one machine | **revoke** next to the key | `stewardd agents revoke <agent> --key <fingerprint>` | `POST /v1/keys/{id}/revoke` |
| Revoke the agent: all its keys, its grant and its approval rule | **Revoke agent…** | `stewardd agents revoke <agent>` | `POST /v1/agents/{agent}/revoke` |

```sh
stewardd agents revoke codex
```

```
Revoked all keys, the grant and any approval rule of "codex". Its next resolve gets nothing.
```

Codex's next `resolve` is denied and recorded:

```
User profile from StewarD for agent "codex" (identity unverified, decision denied, key 989f-89ce-671a-b0ec). This read is recorded as access event 01M9QR68NP33FCXMHTFHQMMTX1.

The user revoked this client key (or their StewarD account is disabled), so StewarD shares nothing.
```

Revoking a key is final. To let a revoked stdio client back in, delete
its key file and restart it, so it registers a new key you can approve.
For an HTTP client, create a new key.

## In shared mode

The same tasks are on the shared StewarD's **Agents** page, for your own
agents. The `stewardd agents` commands act on a local database only.

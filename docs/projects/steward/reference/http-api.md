---
sidebar_position: 3
title: HTTP API
---

# HTTP API reference

`stewardd serve` offers a JSON REST API under `/v1`. The web UI uses
it, and so can your scripts. The machine-readable description is
[spec/openapi.yaml](https://github.com/vibed-project/StewarD/blob/main/spec/openapi.yaml).
MCP clients use `/mcp` instead; see [MCP tools](mcp.md).

## Authentication

**Local mode:** every `/v1` route except `POST /v1/session` needs the
admin token, as `Authorization: Bearer stwa_...` or in the
`steward_admin` cookie. The token is the file `admin.token` next to the
database.

```sh
TOKEN=$(cat ~/.local/share/steward/admin.token)
curl -s -H "Authorization: Bearer $TOKEN" http://127.0.0.1:7474/v1/me
```

```json
{"mode":"local"}
```

Without it:

```json
{"error":{"code":"unauthorized","message":"the admin token is required; open the UI with `stewardd ui` or send Authorization: Bearer <token>"}}
```

**Shared mode:** every `/v1` route except `/v1/auth/login` and
`/v1/auth/callback` needs the `steward_session` cookie from an OIDC
sign-in. There is no admin token, and agent keys are not accepted on
`/v1`. All routes act on the signed-in user's own data; role checks
answer 403 `forbidden`.

## Conventions

- Request bodies are JSON, at most 64 KiB, with no unknown fields.
- Requests must address a loopback host in local mode, or the host of
  `public_url` in shared mode; otherwise 403 `forbidden_host`.
  Cross-origin browser requests that change state are refused with 403.
- Every `/v1` response carries `X-Steward-Mode: local` or `shared`.
- Errors look like `{"error": {"code": "...", "message": "..."}}`.

| Status | `code` | When |
|---|---|---|
| 400 | `invalid` | malformed input, invalid typed data |
| 400 | `scope_not_editable` | `org` or `team` scope on `/v1/entries` |
| 401 | `unauthorized` | no or wrong admin token, no session |
| 403 | `forbidden`, `forbidden_host` | missing role, wrong host |
| 404 | `not_found` | unknown id, or a shared-mode route in local mode |
| 409 | `version_conflict` | an update or delete named an old version |
| 409 | `stale` | approving a suggestion whose entry changed, without `rebase` |
| 409 | `invalid_state`, `conflict` | a transition that is not allowed, a hiveD agent bound elsewhere |

## Entries

| Route | Does |
|---|---|
| `GET /v1/entries` | Your entries (`?include_deleted=true` for deleted ones too) |
| `POST /v1/entries` | Create an entry in `user`, `workspace:<id>` or `agent:<id>` scope |
| `GET /v1/entries/{id}` | One entry |
| `GET /v1/entries/{id}/versions/{version}` | An entry as it was at a version (what a ledger record delivered) |
| `PUT /v1/entries/{id}` | Replace an entry's content; the body names the `version` it replaces |
| `DELETE /v1/entries/{id}?version=N` | Delete an entry (it stays in the history) |
| `DELETE /v1/entries/{id}?version=N&forget=true` | Forget an entry, live or deleted, with every version, for good. `N` is its current version. Answers `{"forgotten": {"id", "version"}, "scrubbed": true}` and adds a `forget` record. See [Forget an entry](../guides/export-your-data.md#forget-an-entry) |

Create:

```sh
curl -s -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -X POST http://127.0.0.1:7474/v1/entries -d '{
    "scope": "user", "category": "style", "key": "tone",
    "value": { "text": "Short answers. Lead with the result." }
  }'
```

```json
{"id":"01M9QR4KDBZSQGWKCY7ZDAVWA9","owner_id":"local","scope":"user","category":"style","key":"tone","value":{"text":"Short answers. Lead with the result."},"schema":null,"sensitivity":"normal","source":"user","version":1,"created_at":"2026-12-13T13:05:40.267Z","updated_at":"2026-12-13T13:05:40.267Z"}
```

Update (`version` is the one you replace; the answer has `version: 2`):

```json
PUT /v1/entries/01M9QR4KDBZSQGWKCY7ZDAVWA9
{
  "scope": "user", "category": "style", "key": "tone",
  "value": { "text": "Short answers. Lead with the result. English only." },
  "version": 1
}
```

Body fields: `scope`, `category`, `key`, `value` (`text`, `data`),
`schema`, `sensitivity` (default `normal`). Typed forms are in
[Write typed expectations and boundaries](../guides/typed-entries.md).

## Agents, keys, grants and requests

| Route | Does |
|---|---|
| `GET /v1/agents` | Agents with keys, active grant and activity |
| `POST /v1/agents` | `{"agent_id": "codex"}`: issue an approved key for an HTTP client; the key is in the answer, once |
| `POST /v1/agents/{agent_id}/revoke` | Revoke all keys, the grant and the approval rule of an agent |
| `POST /v1/keys/{id}/approve` | Approve a waiting key, optionally with `{"grant": {...}}` |
| `POST /v1/keys/{id}/revoke` | Revoke one key (final) |
| `GET /v1/grants` | Grants (`?agent=`, `?include_inactive=true`) |
| `POST /v1/grants` | Create a grant for `agent_id`; replaces its active grant |
| `POST /v1/grants/{id}/revoke` | Revoke a grant |
| `GET /v1/requests` | Access requests (`?status=open`) |
| `POST /v1/requests/{id}/approve`, `/reject` | Decide a request |

A grant body: `categories`, `scopes`, `include_restricted`,
`expires_at`, each optional (defaults: all categories, all scopes, no
restricted entries, no expiry). Examples are in
[Manage agent access](../guides/manage-access.md).

Issuing a key:

```json
{
  "key": "stwd_ovpbygeodiarsydoi246s6oth2akfdtwgpknbgzhhybygwsjy2fa",
  "client_key": {
    "id": "01M9QR5X3D4J9FE3YP35EPYDRT",
    "agent_id": "codex",
    "fingerprint": "989f89ce671ab0ec",
    "status": "approved",
    "origin": "issued",
    "client": "",
    "created_at": "2026-12-13T13:06:22.957Z",
    "approved_at": "2026-12-13T13:06:22.957Z"
  }
}
```

## Suggestions (proposals)

| Route | Does |
|---|---|
| `GET /v1/proposals` | Suggestions (`?status=pending`, `?agent=`) |
| `GET /v1/proposals/{id}` | One suggestion with `base` (as the agent saw it) and `current` |
| `POST /v1/proposals/{id}/approve` | Approve; optional body `{"draft": {...}, "rebase": true}` |
| `POST /v1/proposals/{id}/reject` | Reject |
| `POST /v1/proposals/{id}/undo` | Undo a change an approval rule made: a new version with the content before it, or the created entry deleted; answers `{"proposal", "entry"}` |

A decided suggestion has `decided_by`: `user`, or `rule:<id>` when an
approval rule approved it. Suggestions decided before version 0.2 have
none.

Undo writes as you (`source` `user`) and marks the suggestion `undone`;
it keeps `decided_by`, `decided_at` and the result, so it still counts
toward the rule's daily cap. It is 409 `stale` if the entry changed
after the rule saved it, and 409 `invalid_state` for a suggestion you
approved yourself, one that is not approved, or one already undone:

```json
{"error":{"code":"invalid_state","message":"undo proposal: invalid state for this operation: proposal 01M9RN43HK4RR3Q6902DTME1HG is already undone"}}
```

See [Review suggestions](../guides/review-suggestions.md).

## Approval rules

A rule approves an agent's future suggestions in advance, within the
limits in the [CLI reference](cli.md#rules). A suggestion the rule
covers is approved when the agent makes it, and has `decided_by`
`rule:<id>`.

| Route | Does |
|---|---|
| `GET /v1/rules` | Your rules, newest first, revoked and expired ones included (`?agent=`) |
| `POST /v1/rules` | Create a rule; it replaces the agent's active rule |
| `DELETE /v1/rules/{id}` | Revoke a rule |

A rule body: `agent_id`, `kinds` (`create`, `update`), `categories`
(`style`, `preference`, `context`, `expectation`) and `scopes`
(`agent`, `workspace:*`, `user`) are required; `daily_cap` (1 to 50,
default 10) and `expires_at` are optional. The agent needs a key that
is waiting or approved. A rule in an answer also has `active`,
`approved_24h` and `last_used_at`:

```json
{
  "id": "01M9RCF6P0ZS2CQTZ4Q3DV8FW8",
  "owner_id": "local",
  "agent_id": "codex",
  "kinds": ["create"],
  "categories": ["style"],
  "scopes": ["agent"],
  "daily_cap": 5,
  "expires_at": "2027-01-31T00:00:00Z",
  "created_at": "2026-12-13T19:00:59.2Z",
  "revoked_at": null,
  "active": true,
  "approved_24h": 0,
  "last_used_at": null
}
```

A rule outside these limits is refused with 400 `invalid`:

```json
{"error":{"code":"invalid","message":"invalid rule: kind \"delete\": want create or update; category \"boundary\": want style, preference, context or expectation; scope \"org\": want agent, workspace:* or user"}}
```

Revoking a rule that is already revoked is 409 `invalid_state`.

## Ledger

| Route | Does |
|---|---|
| `GET /v1/ledger` | Records, oldest first. Filters: `agent`, `entry`, `kind` (`read`, `check`, `export`, `forget` or `import`), `from`, `to` (RFC 3339) |
| `GET /v1/ledger/verify` | Verify the chain, and that each import record names an imported ledger; optional `head_seq` and `head_hash` |
| `POST /v1/export` | All your data as a `steward-export/1` file (`Content-Disposition: attachment`). Adds an `export` record first. See [Export your data](../guides/export-your-data.md) |
| `POST /v1/import` | Import an export (the body is the file) into your empty profile. Answers `{"from", "entries", "versions", "skipped", "ledgers", "import_head", "event"}`; `400` if the file is not valid or a ledger does not verify, `409` if your profile is not empty or an id exists. See [Import an export](../guides/export-your-data.md#import-an-export) |
| `GET /v1/ledger/imported` | Ledgers brought in by your import: `{"ledgers": [{"owner_id", "imported_at", "count", "head", "verify"}]}` |

```sh
curl -s -H "Authorization: Bearer $TOKEN" 'http://127.0.0.1:7474/v1/ledger?agent=claude-code&kind=check'
```

The record format is in [The access ledger](../concepts/ledger.md).

## Session and identity

| Route | Mode | Does |
|---|---|---|
| `GET /v1/me` | both | The mode; in shared mode also the user, their roles and team, the teams and the trusted hives |
| `POST /v1/session` | local | `{"token": "stwa_..."}`: exchange the admin token for the UI cookie |
| `DELETE /v1/session` | both | Clear the cookie, or end the shared-mode session |
| `GET /v1/auth/login` | shared | Start an OIDC sign-in (redirect to the provider) |
| `GET /v1/auth/callback` | shared | Finish the sign-in, set `steward_session` |

## Shared mode only

These answer 404 in local mode. Org and team entries use the same body
as `/v1/entries`, with `"scope": "org"` or `"scope": "team"` (the team
comes from the path). They cannot be `restricted`.

| Route | Who | Does |
|---|---|---|
| `GET`, `POST /v1/org/entries` | read: everyone; write: org admins | Org entries |
| `GET`, `PUT`, `DELETE /v1/org/entries/{id}`, `GET .../versions/{version}` | as above | One org entry; `DELETE ...?forget=true` forgets it (no ledger record) |
| `GET`, `POST /v1/teams/{team}/entries` and `.../{id}`, `.../{id}/versions/{version}` | read: the team's members and org admins; write: the team's admins | Team entries; `DELETE ...?forget=true` forgets one |
| `POST /v1/org/export` | org admins | Every version of the org entries, as an export file without a ledger |
| `POST /v1/teams/{team}/export` | the team's admins | The same for a team |
| `POST /v1/org/import` | org admins | Import the `org` entries of an export (the body) into the empty org space. No ledger record |
| `POST /v1/teams/{team}/import` | the team's admins | The same for a team's `team` entries |
| `POST /v1/agents/hived` | any user | Bind a hiveD agent; see [Bind hiveD agents](../guides/hived-agents.md) |
| `GET /v1/users` | org admins | All users |
| `POST /v1/users/{owner_id}/disable`, `/enable` | org admins | Disable or enable a user (not yourself) |
| `POST /v1/users/{owner_id}/erase` | org admins | Erase a disabled user's account. Body `{"confirm": "<owner_id>"}`; `204`, `409` if the user is not disabled |
| `POST /v1/me/erase` | any user | Erase your own account and sign out. Body `{"confirm": "<your owner_id>"}`; `204`. See [Erase your account](../guides/export-your-data.md#erase-your-account-shared-mode) |

## Health

| Route | Answers |
|---|---|
| `GET /healthz` | `200 ok` while the process runs |
| `GET /readyz` | `200 ok` while the database is reachable, otherwise `503 not ready` |

Both need no authentication and are exempt from the host check, in both
modes.

---
sidebar_position: 4
title: Review suggestions
---

# Review suggestions

When an agent suggests a change with `propose_update`, nothing happens
to your profile until you decide. This guide walks through deciding in
the web UI and over the API, including a suggestion whose entry you
changed in the meantime. Background:
[Suggestions and outcome checks](../concepts/suggestions-and-checks.md).

## In the web UI

1. A badge on **Suggestions** shows how many are waiting. Open it.
2. Each suggestion shows the agent, its reason and the change field by
   field: **Now** (the entry as it is) and **Suggested**. A new entry
   shows **New entry** only.
3. Choose one:
   - **Approve** writes the suggestion as a new version, marked as
     proposed by the agent.
   - **Edit, then approve** opens the entry form with the agent's draft;
     **Approve my version** writes your edit instead.
   - **Reject** writes nothing.
4. **Decided** lists past decisions.

## When the entry changed since the agent saw it

Claude Code suggested adding "No emojis." to Mara's style entry,
version 1. Before she looked at it, Mara changed that entry herself to
"Short answers. Lead with the result. English only.", which made it
version 2.

The suggestion now shows a third column, **Agent saw (v1)**, next to
**Now (v2)** and **Suggested**, and the approve button reads **Apply to
current version**. Applying it would replace your version 2 text with
the agent's draft, which does not contain "English only." So here Mara
chooses **Edit, then approve**, combines both texts, and **Apply my
version**.

A suggestion for an entry that has been deleted since can only be
rejected.

## Over the API

The examples use the `api` helper from
[Manage agent access](manage-access.md).

List what is waiting:

```sh
api 'http://127.0.0.1:7474/v1/proposals?status=pending'
```

```json
{"proposals":[{"id":"01M9QR5GTCYN30CB0Y026HF71J","agent_id":"claude-code","key_id":"01M9QR4TTDWE8K9SKWBPKBHTB7","kind":"update","target_entry_id":"01M9QR4KDBZSQGWKCY7ZDAVWA9","target_version":1,"draft":{"scope":"user","category":"style","key":"tone","value":{"text":"Short answers. Lead with the result. No emojis."},"sensitivity":"normal"},"reason":"You removed emojis from my last three answers.","status":"pending","created_at":"2026-12-13T13:06:10.38Z"}]}
```

`GET /v1/proposals/{id}` adds `base` (the entry as the agent saw it) and
`current` (as it is now).

Approving a suggestion whose entry has changed is refused:

```sh
api -X POST http://127.0.0.1:7474/v1/proposals/01M9QR5GTCYN30CB0Y026HF71J/approve
```

```json
{"error":{"code":"stale","message":"approve proposal: the entry changed since the agent saw it (now version 2, the agent saw 1)"}}
```

Approve with your own edit, applied on top of the current version:

```sh
api -X POST http://127.0.0.1:7474/v1/proposals/01M9QR5GTCYN30CB0Y026HF71J/approve -d '{
  "draft": { "scope": "user", "category": "style", "key": "tone",
             "value": { "text": "Short answers. Lead with the result. English only. No emojis." } },
  "rebase": true
}'
```

```json
{
  "entry": {
    "id": "01M9QR4KDBZSQGWKCY7ZDAVWA9",
    "scope": "user",
    "category": "style",
    "key": "tone",
    "value": { "text": "Short answers. Lead with the result. English only. No emojis." },
    "source": "agent_proposal:claude-code",
    "version": 3
  },
  "proposal": {
    "id": "01M9QR5GTCYN30CB0Y026HF71J",
    "status": "approved",
    "result_entry_id": "01M9QR4KDBZSQGWKCY7ZDAVWA9",
    "result_version": 3
  }
}
```

(Shortened.) Without `draft`, the agent's draft is written. Reject
with `POST /v1/proposals/{id}/reject`. Only `pending` and `stale`
suggestions can be decided.

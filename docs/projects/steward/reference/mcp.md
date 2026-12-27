---
sidebar_position: 2
title: MCP tools
---

# MCP tools reference

StewarD is an MCP server named `steward`. It offers four tools and one
resource, over stdio (`stewardd mcp`) or streamable HTTP (`/mcp` on
`stewardd serve`). All examples are real responses; long ids are kept
so you can follow them across calls.

| Tool | Does | Writes |
|---|---|---|
| [`resolve`](#resolve) | Returns the profile you granted this agent | one ledger record |
| [`request_access`](#request_access) | Asks you for more categories | an access request |
| [`propose_update`](#propose_update) | Suggests a new entry, a change or a deletion | a suggestion |
| [`check_outcome`](#check_outcome) | Checks a result against a typed expectation | one ledger record |

Every tool result has a text part for the model and the same content as
structured JSON (`structuredContent`), with an output schema.

## How the caller is identified

| | stdio | streamable HTTP |
|---|---|---|
| Credential | the key file | `Authorization: Bearer stwd_...`, or in shared mode a hiveD run token (`v4.public.…`) |
| Agent id | `--agent`; must match the key | the key's agent |
| Workspace | `--workspace` | `X-Steward-Workspace` header |
| Client name | `clientInfo.name` from `initialize` | same |
| Session | one id per process | the MCP session id |

A call without a valid credential is not an error: `resolve` answers
with a `denied` decision and records it.

## Server instructions

Sent on `initialize`, for clients that pass them to the model:

> StewarD holds the user's own profile: how to talk to them, what they
> prefer, what outcomes they expect and boundaries you must never cross.
> Call the resolve tool with a short purpose at the start of a task and
> follow what it returns; boundaries are hard constraints. Every read is
> recorded and visible to the user. If the result says the decision is
> pending or denied, tell the user what it says (it names the key
> fingerprint to approve) and do not retry in a loop. When you learn
> something lasting about the user, or an entry is out of date, suggest
> the change with propose_update; the user decides, nothing changes
> until they approve. Before you report a task done, check your result
> against typed expectations with check_outcome.

## resolve

Returns the entries the user granted this agent, merged across scopes,
and records the read with its purpose.

**Input**

| Field | Type | |
|---|---|---|
| `purpose` | string, 1 to 256 characters | required. Why the agent needs the profile now, such as `"write release notes"`. Shown to the user. |

**Output** (`structuredContent`), for Codex in workspace `billing`:

```json
{
  "owner_id": "local",
  "agent_id": "codex",
  "workspace_id": "billing",
  "identity_verified": true,
  "access_event_id": "01M9QR5X4JD47F4SGGXWH2T8WC",
  "resolved_at": "2026-12-13T13:06:22.994Z",
  "access": {
    "decision": "delivered",
    "grant_id": "01M9QR5X3D4J9FE3YP37CE7HRP",
    "key_fingerprint": "989f89ce671ab0ec",
    "message": "Delivered under the user's grant. Boundaries are hard constraints."
  },
  "entries": [
    {
      "id": "01M9QR4KCHW2SPHGS4R6FCPGHP",
      "version": 1,
      "scope": "user",
      "category": "boundary",
      "key": "git",
      "value": {
        "text": "Never push to main. Open a pull request instead.",
        "data": { "actions": ["git.push:main"] }
      },
      "schema": { "template": "forbidden_actions" },
      "shadowed": [],
      "tightened": []
    },
    {
      "id": "01M9QR4KDQVAJ5SEVJYT3FWHGV",
      "version": 1,
      "scope": "agent:codex",
      "category": "style",
      "key": "tone",
      "value": { "text": "Detailed reviews with file and line references." },
      "shadowed": ["01M9QR4KDBZSQGWKCY7ZDAVWA9"],
      "tightened": []
    }
  ]
}
```

(Shortened to two entries.) Entries come in category order (boundary,
style, preference, expectation, context), then weakest scope first.
`shadowed` lists entries this one replaced; `tightened` lists weaker
typed boundaries this stricter one replaced. With a
[policy decision point](../guides/policy-decision-point.md), `withheld`
lists the categories and scopes it kept back, for example
`[{"category": "context", "scope": "user"}]`; without one it is absent.

| `access.decision` | When | `entries` |
|---|---|---|
| `delivered` | approved key and active grant | the granted entries |
| `pending` | the key waits for approval; `access.message` names the fingerprint | empty |
| `denied` | no key, unknown or revoked key, or no active grant; or a policy decision point denied a boundary or did not answer. `access.message` says which | empty |

The text part renders the same, grouped by category, as shown in the
[Quickstart](../quickstart.md#5-see-what-the-agent-gets).

## request_access

Asks the user to let the agent read more categories. Grants nothing by
itself.

**Input**

| Field | Type | |
|---|---|---|
| `categories` | array of 1 to 5 distinct categories | required |
| `reason` | string, 1 to 256 characters | required; shown to the user |

```json
{ "categories": ["preference"], "reason": "To match your coding preferences." }
```

**Output**

```json
{
  "request_id": "01M9QR5B7DSTJEVPQME6GP1BW7",
  "status": "open",
  "message": "Your request is waiting for the user. Nothing changes until they approve it; call resolve again afterwards."
}
```

A new request replaces the agent's previous open one.

## propose_update

Suggests creating, changing or deleting an entry. Changes nothing by
itself; the user decides.

**Input**

| Field | Type | |
|---|---|---|
| `kind` | `create`, `update` or `delete` | required |
| `target_entry_id` | string | `update`, `delete`: the entry id from `resolve` |
| `target_version` | integer | `update`, `delete`: the version the agent saw |
| `entry` | object | `create`, `update`: `scope`, `category`, `key` (optional), `value` (`text`, optional `data`), `schema` (optional), `sensitivity` (optional) |
| `reason` | string, 1 to 512 characters | required; shown to the user |

`entry.scope` is `user`, `agent:<this agent>` or
`workspace:<current workspace>`; for an update it may also be the
entry's current scope. `sensitivity` is optional: it defaults to
`"normal"` for a new entry and to the entry's current sensitivity for an
update, so a suggestion never lowers a restricted entry by leaving it out.

```json
{
  "kind": "create",
  "entry": {
    "scope": "user",
    "category": "preference",
    "key": "tests",
    "value": { "text": "Prefer table-driven tests." },
    "sensitivity": "normal"
  },
  "reason": "You asked me twice to rewrite tests as table-driven."
}
```

**Output**

```json
{
  "proposal_id": "01M9QR5GTCYN30CB0Y00GX9BEZ",
  "status": "pending",
  "message": "Your suggestion is waiting for the user. Nothing changes until they approve it; call resolve again afterwards."
}
```

If one of your [approval rules](cli.md#rules) covers the suggestion, it
is approved at once. The output then says `approved` and names the
written entry and its version:

```json
{
  "proposal_id": "01M9RN34DH664B8K4NWKWJDVFE",
  "status": "approved",
  "entry_id": "01M9RH5NVM9NA4FXP5HGW95CZY",
  "version": 4,
  "message": "Approved by the user's rule: entry 01M9RH5NVM9NA4FXP5HGW95CZY is now at version 4. The user can still undo it; call resolve again to see the profile."
}
```

Refusals are tool errors (`isError: true`) with a reason, for example
when the agent has no grant, the entry is not visible to it, the draft
is invalid, or 20 of its suggestions are already waiting. If StewarD
itself fails, the agent gets a general error and the details are in
StewarD's log. A new
suggestion for the same entry replaces the agent's earlier one.

## check_outcome

Checks a result against a typed expectation the agent can see, and
records the outcome (never the result) in the user's ledger.

**Input**

| Field | Type | |
|---|---|---|
| `expectation_id` | string | required; an expectation id from `resolve` |
| `result` | any JSON, at most 64 KiB | required; the shape depends on the form |

| Form | `result` |
|---|---|
| checklist | `{"done": ["tests", "docs"]}`: the item ids that are done |
| numeric limit | `{"value": 412}` |
| custom JSON Schema | anything the schema validates |

**Output**, failing:

```json
{
  "outcome": "fail",
  "errors": ["missing item \"docs\" (Docs updated)"],
  "error_count": 1,
  "expectation": { "id": "01M9QR4KE71BDJBJDKZ4T8Y9SZ", "version": 1 },
  "access_event_id": "01M9QR5B7BWQ58GJ0DB5GKCK4X",
  "message": "The result does not meet the expectation. The outcome (not your result) is recorded for the user."
}
```

Passing: `"outcome": "pass"`, `"error_count": 0` and no `errors`. For a
free-text expectation, or an entry that is not an expectation:

```json
{
  "outcome": "not_checkable",
  "message": "This entry has no machine-checkable form (free text, or not an expectation). Check it yourself against its text. Nothing was recorded."
}
```

At most 20 errors are returned; `error_count` is exact for templates.
Custom schemas report the first failure only.

## Resource `steward://profile/resolved`

The same view as `resolve`, as `application/json`. Each read is
recorded with purpose `resource:read`.

## Specification

Formal input and output schemas:
[spec/mcp.md](https://github.com/vibed-project/StewarD/blob/main/spec/mcp.md)
and
[spec/resolved-view.schema.json](https://github.com/vibed-project/StewarD/blob/main/spec/resolved-view.schema.json).

---
sidebar_position: 3
title: Suggestions and outcome checks
---

# Suggestions and outcome checks

Agents do more than read. They can suggest changes to your profile, and
check their own work against your expectations. Neither lets an agent
change anything on its own.

## Suggestions

Agents notice things: you corrected the same habit three times, or an
entry is out of date. With the `propose_update` tool an approved agent
can suggest a new entry, a change or a deletion, with a reason. In the
API and the specification suggestions are called *proposals*.

```json
{
  "kind": "update",
  "target_entry_id": "01M9QR4KDBZSQGWKCY7ZDAVWA9",
  "target_version": 1,
  "entry": {
    "scope": "user",
    "category": "style",
    "key": "tone",
    "value": { "text": "Short answers. Lead with the result. No emojis." },
    "sensitivity": "normal"
  },
  "reason": "You removed emojis from my last three answers."
}
```

The agent is told the suggestion is waiting, and nothing else changes:

```
Your suggestion is waiting for the user. Nothing changes until they approve it; call resolve again afterwards. Proposal id: 01M9QR5GTCYN30CB0Y026HF71J.
```

### What an agent may suggest

- It needs an approved key and an active grant.
- It can change or delete only entries it can see under its grant.
- It can create entries in `user`, its own `agent:<id>` scope or its
  current `workspace:<id>` scope.
- The suggested entry is validated like one you write, typed data
  included.
- At most 20 suggestions per agent wait at a time. A new suggestion for
  the same entry replaces the agent's earlier one.

A refusal for an entry the agent may not see looks the same as for an
entry that does not exist, so suggestions do not leak what you hid.

### What you decide

Waiting suggestions appear in the **Suggestions** tab, field by field:
the entry as it is now ("Now") next to the suggestion ("Suggested"),
and, if you changed the entry since the agent saw it, a third column
("Agent saw"). You can:

- **Approve**: the entry is written as a new version with source
  `agent_proposal:<agent>`, so you can always see it came from an agent;
- **Edit, then approve**: your edit is written instead of the agent's
  draft;
- **Reject**: nothing is written.

If the entry changed after the agent saw it, the suggestion is *stale*.
The button then reads **Apply to current version**, and approving
writes on top of your newer version, so check the "Now" column first. A
suggestion for an entry that has been deleted since can only be
rejected. The steps are in
[Review suggestions](../guides/review-suggestions.md).

### Suggestions approved by a rule

You can approve an agent's small suggestions in advance with an
approval rule ([`stewardd rules`](../reference/cli.md#rules)). A rule
names one agent and covers only new or changed `style`, `preference`,
`context` or `expectation` entries that are not restricted, in the
scopes you choose, up to a daily number. A suggestion it covers is
written at once, still with source `agent_proposal:<agent>`, and the
agent is told it was approved. Boundaries, deletes, restricted entries
and anything beyond the daily number wait for you. You set rules on
the **Agents** tab ([guide](../guides/approval-rules.md)), and you can undo each change a rule made
([Review suggestions](../guides/review-suggestions.md#undo-a-change-a-rule-made)).

## Outcome checks

A typed expectation, such as a checklist or a numeric limit, gives
agents something to check against. Before reporting a task done, an
agent calls `check_outcome` with the expectation's id and its result:

```json
{ "expectation_id": "01M9QR9SDPVTV044NXPPRRK8P1", "result": { "value": 412 } }
```

```json
{
  "outcome": "fail",
  "errors": ["412 lines is above the maximum of 400"],
  "error_count": 1,
  "expectation": { "id": "01M9QR9SDPVTV044NXPPRRK8P1", "version": 1 },
  "access_event_id": "01M9QR9Y6FZB5Y8JPS47FQ4SG4",
  "message": "The result does not meet the expectation. The outcome (not your result) is recorded for the user."
}
```

- The outcome is `pass`, `fail` or `not_checkable` (free-text
  expectations, and entries that are not expectations).
- Your [ledger](ledger.md) records which expectation was checked, its
  version, pass or fail, and the number of problems. It **never**
  records the agent's result.
- The agent can only check expectations its grant lets it see.
- A check tells you what the agent claims about its own work. StewarD
  cannot see the work itself.

The result formats per template are in
[Entries and typed values](entries.md#outcome-checks) and the
[MCP tools reference](../reference/mcp.md#check_outcome).

## Next

- [Write typed expectations and boundaries](../guides/typed-entries.md).
- [Review suggestions](../guides/review-suggestions.md).

---
sidebar_position: 5
title: Let an agent keep small preferences up to date
---

# Let an agent keep small preferences up to date

Agents notice small things about how you work: you want diffs instead
of whole files, tables instead of lists, `pnpm` instead of `npm`. With
`propose_update` they suggest saving these, and each suggestion waits
for you ([Review suggestions](review-suggestions.md)). If you trust an
agent with such small entries, an **approval rule** saves them without
asking you, within limits you set, and you can undo each one.

This guide sets up a rule for Codex, shows what Codex is told, and how
to check and undo what the rule saved. What a rule can never do, and
the risk it carries, is under [What a rule cannot do](#what-a-rule-cannot-do).

## Before you start

- The agent has an approved key ([Manage agent access](manage-access.md)).
- A rule needs you: in the web UI, or at a terminal for the CLI. An
  agent cannot create a rule for itself.

## Create a rule

**In the web UI:** open **Agents**, and under the agent choose
**Approve suggestions without asking…**. Pick what it may do, which
kinds of entries, in which scopes, how many a day and, optionally, an
expiry, then **Save rule**.

**With the CLI** (local mode):

```
$ stewardd rules add codex --categories style,preference
Suggestions from "codex" will be approved without asking you if they
  - create or update an entry
  - of category style or preference
  - in its own scope (agent:codex)
  - that is not restricted,
up to 10 in any 24 hours. Boundaries and deletes always wait for you.

This replaces the agent's current rule, if it has one.
Type the agent id again to confirm: codex
Rule 01M9RNBJSHE8TJH0G32HWH49S9 is active for "codex"; stewardd rules revoke codex ends it.
```

The defaults are narrow on purpose: new and changed entries, only in
the agent's own scope `agent:codex`, which no other agent reads, and at
most 10 a day. Widen them only as far as you need:

| Choice | Values | Default |
|---|---|---|
| What it may do | add new entries, change existing ones | both |
| Kinds of entries | `style`, `preference`, `context`, `expectation` | (you choose) |
| Scopes | the agent's own scope, any workspace, `user` | the agent's own scope |
| Daily number | 1 to 50 in any 24 hours | 10 |
| Expiry | a date, or `--expires-in 30d` | none |

For example, a rule that also covers workspace entries, at most 5 a
day, for a month:

```
$ stewardd rules add codex --categories style,preference --scopes 'agent,workspace:*' --daily-cap 5 --expires-in 30d
Suggestions from "codex" will be approved without asking you if they
  - create or update an entry
  - of category style or preference
  - in its own scope (agent:codex) or any workspace
  - that is not restricted,
up to 5 in any 24 hours, until 2027-01-12 22:36:31. Boundaries and deletes always wait for you.
```

An agent has one rule at a time. Saving a new one replaces the old
one, which stays in the list as revoked.

### Entries for all your agents

The `user` scope holds entries every agent reads. A rule that may
write there lets one agent change what all your agents see, so the CLI
warns and the web UI asks you to confirm:

```
Warning: user entries reach every agent. With the user scope, whatever this agent
is told can change what all your other agents see.
```

Prefer the agent's own scope, and approve `user` entries yourself.

## What the agent is told

A suggestion the rule covers is saved at once, and `propose_update`
says so:

```json
{
  "proposal_id": "01M9RNBJTAJ5J25E5RX97466PM",
  "status": "approved",
  "entry_id": "01M9RNBJTAJ5J25E5RXCGQFX3S",
  "version": 1,
  "message": "Approved by the user's rule: entry 01M9RNBJTAJ5J25E5RXCGQFX3S is now at version 1. The user can still undo it; call resolve again to see the profile."
}
```

Anything else waits for you, and the agent gets the usual answer.
In the same session, Codex suggested a `user` style entry and a
boundary; both wait:

```json
{
  "proposal_id": "01M9RNBJTBTTBEKENJ840B576K",
  "status": "pending",
  "message": "Your suggestion is waiting for the user. Nothing changes until they approve it; call resolve again afterwards."
}
```

The entry the rule saved is marked as proposed by the agent, like one
you approve yourself.

## Check what a rule did

- **Agents** shows each rule: what it covers, how many it approved in
  the last 24 hours against its daily number, its expiry and when it
  was last used.
- **Suggestions** lists, under **Approved by your rules**, what rules
  saved in the last 7 days; **Decided** marks them **by rule**.
- **Profile** marks the entry **approved by codex's rule**.

With the CLI:

```
$ stewardd rules list
AGENT  STATUS  KINDS           CATEGORIES         SCOPES  LAST 24H  EXPIRES  LAST USED
codex  active  create, update  style, preference  agent   1/10      -        2026-12-13 22:36:17
```

Once the daily number is reached, further suggestions wait for you
until approvals drop out of the last 24 hours.

## Undo a change

**Undo**, in **Suggestions** or on the entry, puts the entry back: a
change gets a new version with the content before it, and a new entry
is deleted. The steps, the API call and the limits are in
[Review suggestions](review-suggestions.md#undo-a-change-a-rule-made).
An undone change still counts toward the daily number.

## End a rule

**Revoke rule** on the **Agents** tab, or:

```
$ stewardd rules revoke codex
Revoked rule 01M9RNBVM7QV0KJMNZT30PX3X7 of "codex". Its suggestions wait for you again.
```

Revoking the agent (**Revoke agent…**, `stewardd agents revoke`) also
revokes its rule. A rule with an expiry ends by itself. The next
suggestion after any of these waits for you.

## What a rule cannot do

Whatever you choose, a rule never:

- approves a **boundary**, a **delete**, or an entry marked
  **restricted**, as a suggestion or as the entry it changes;
- writes **org** or **team** entries (agents cannot suggest those at
  all), or applies to **another agent**;
- approves more than its **daily number** in 24 hours;
- approves a change to an entry that changed after the agent read it;
- outlives its **expiry**, a **revoked** grant or key, or the agent's
  revocation;
- grants **reading**: what an agent may read stays its grant.

In shared mode, a rule belongs to one user: only you can create one,
for your own profile. There are no rules set by an admin.

**The risk.** A rule trusts what the agent suggests. An agent's
suggestions can be steered by what it reads, such as a web page, a
README or an issue, so a rule lets that content write into your profile
within the rule's limits. That is why the defaults keep it to the
agent's own scope, a few a day, and never to boundaries. Keep rules
narrow, give them an expiry, and glance at **Approved by your rules**
now and then. See [Security and threat model](../operations/security.md).

## Over the API

`GET /v1/rules`, `POST /v1/rules`, `DELETE /v1/rules/{id}` and
`POST /v1/proposals/{id}/undo`: see the
[HTTP API reference](../reference/http-api.md#approval-rules). In
shared mode, a signed-in user's session works the same way.

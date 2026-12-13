---
sidebar_position: 3
title: Entries, grants and suggestions
---

# Entries, grants and suggestions

## Entries

A profile entry is one statement you author. Each has a **category**:

| Category | For |
|---|---|
| `style` | How agents should talk to you |
| `preference` | What you like |
| `expectation` | Outcomes you expect, such as a definition of done |
| `boundary` | Hard constraints agents must never break |
| `context` | Stable facts about you or your work |

and a **scope**, where it applies. Scopes, weakest to strongest:
`org` → `team` → `user` → `workspace:<id>` → `agent:<id>`. In local mode
you write `user` ("All my agents"), `workspace:<id>` and `agent:<id>`
entries; `org` and `team` entries come from [shared mode](shared-mode.md).

An entry can also have a **key** and a **sensitivity** (`public`,
`normal` or `restricted`). Every change creates a new version, and the
ledger records exactly which version each agent received.

## How entries merge

For entries with the same category and key, the stronger scope wins.
**Boundaries never get overridden**: a stronger scope can add boundaries
but never remove a weaker one. Entries without a key never collide. The
full rules are in
[spec/merge-rules.md](https://github.com/vibed-project/StewarD/blob/main/spec/merge-rules.md).

## Grants

Each approved agent has one grant: which categories it may read, from
which scopes, whether it also gets entries you marked `restricted`, and
optionally until when. A new agent you approve gets the default grant
(all categories, all scopes, no restricted entries, no expiry) unless you
choose otherwise. Two rules always hold:

- **Boundaries are always delivered** to an approved agent, so it knows
  your hard constraints.
- **Entries marked `public`** go to every approved agent, whatever
  categories its grant lists. Agents you have not approved get nothing,
  not even public entries.

Agents can ask for more with the `request_access` tool; the request
waits in the **Agents** tab until you allow or decline it. Changing a
grant replaces it; revoking it takes effect on the agent's next read.
Details:
[spec/access.md](https://github.com/vibed-project/StewarD/blob/main/spec/access.md),
[ADR-0007](adr/ADR-0007-grants-and-consent.md).

## Typed expectations and boundaries

An expectation or boundary can be free text, or have a form agents can
work with. The entry editor offers each form for the categories it fits:

| Form | For | Example |
|---|---|---|
| Checklist | expectations | Done means: tests pass, docs updated |
| Forbidden actions | boundaries | `git.push:main`, `email.send` |
| Numeric limit | both | `pr.changed_lines` at most 400 lines |
| Custom JSON Schema | both | your own contract (draft 2020-12, at most 16 KiB, local `$ref` only) |

The text stays what agents read first; the typed data is validated on
every write.

- **Strictest boundary wins.** Typed boundaries under the same key and
  template are compared across scopes, and only the strictest is
  delivered, so a stronger scope can never loosen one. A forbidden-action
  list is stricter if it contains the other; a `max` limit is stricter
  when lower, a `min` limit when higher. Boundaries that cannot be
  compared (different templates, custom schemas) are all delivered.
- **Checks.** Agents check their work against a typed expectation with
  `check_outcome`, for example `{"done": ["tests", "docs"]}` for a
  checklist or `{"value": 412}` for a numeric limit, and get back what is
  missing, such as `412 lines is above the maximum of 400`. The ledger
  records which expectation was checked and whether it passed, never the
  agent's result. Free-text expectations are not checkable.

Details:
[spec/templates.md](https://github.com/vibed-project/StewarD/blob/main/spec/templates.md).

## Suggestions from agents

An approved agent can suggest a new entry, a change or a deletion with
`propose_update`, for example after you corrected it twice. It can only
suggest changes to entries it can see under its grant, and new entries in
`user`, its own `agent:<id>` or its current `workspace:<id>` scope. At
most 20 suggestions per agent wait at a time; a new suggestion for the
same entry replaces the agent's earlier one.

Nothing changes until you decide in the **Suggestions** tab. It shows
the entry as the agent saw it and as suggested, field by field, and a
third column ("Now") if you changed the entry since. You can:

- **approve**: the entry is written as a new version marked "proposed
  by" the agent;
- **edit, then approve**: your edit is saved instead of the agent's draft;
- **reject**: nothing is written.

If the entry changed after the agent saw it, approving applies the
suggestion on top of the current version, so check the "Now" column
first. A suggestion for an entry that has been deleted since can only be
rejected. Details:
[spec/proposals.md](https://github.com/vibed-project/StewarD/blob/main/spec/proposals.md),
[ADR-0011](adr/ADR-0011-proposals.md).

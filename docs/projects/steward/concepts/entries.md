---
sidebar_position: 1
title: Entries and typed values
---

# Entries and typed values

A profile entry is one statement you author about yourself, such as
"Short answers. Lead with the result." Everything an agent receives from
StewarD is built from entries.

## Anatomy of an entry

```json
{
  "id": "01M9QR4KDBZSQGWKCY7ZDAVWA9",
  "scope": "user",
  "category": "style",
  "key": "tone",
  "value": { "text": "Short answers. Lead with the result." },
  "schema": null,
  "sensitivity": "normal",
  "source": "user",
  "version": 1
}
```

| Field | Meaning |
|---|---|
| `category` | What kind of statement it is (below). |
| `scope` | Where it applies (below). |
| `key` | Optional. Entries with the same category and key compete across scopes; entries without a key never collide. |
| `value.text` | The statement as you would say it. This is what agents read first. |
| `value.data`, `schema` | Optional typed form, for expectations and boundaries (below). |
| `sensitivity` | `public`, `normal` (default) or `restricted`. |
| `source` | `user` when you wrote it, `agent_proposal:<agent>` when you approved an agent's suggestion. |
| `version` | Starts at 1. Every change creates a new version; old versions are kept, and the ledger records which version each agent received. |

### Categories

| Category | For | Example |
|---|---|---|
| `style` | How agents should talk to you | Short answers. Lead with the result. |
| `preference` | What you like | Prefer table-driven tests. |
| `expectation` | Outcomes you expect, such as a definition of done | Done means tests pass and docs are updated. |
| `boundary` | Hard constraints agents must never break | Never push to main. |
| `context` | Stable facts about you or your work | I maintain the billing service, written in Go. |

Agents receive them in this order, boundaries first, and StewarD's
server instructions tell agents to treat boundaries as hard
constraints.

### Scopes

Scopes, from weakest to strongest:

| Scope | In the UI | Applies to |
|---|---|---|
| `org` | Organization tab (shared mode) | every member's agents |
| `team` | Team tab (shared mode) | the agents of the team's members; a member of several teams gets each team's |
| `user` | All my agents | every agent of yours |
| `workspace:<id>` | One workspace | agents started with that workspace, for example `--workspace billing` |
| `agent:<id>` | One agent | one agent id, for example `agent:codex` |

In local mode you write `user`, `workspace:<id>` and `agent:<id>`
entries. `org` and `team` entries exist only in
[shared mode](local-and-shared-mode.md).

### Sensitivity

- `normal` entries go to agents whose grant covers their category and
  scope.
- `restricted` entries go only to agents whose grant explicitly
  includes restricted entries. Use it for things most agents never need.
- `public` entries go to every approved agent whose grant covers their
  scope, whatever categories the grant lists.

Agents you have not approved get nothing, not even public entries. See
[Agents, keys and grants](access.md).

## How entries merge

When an agent calls `resolve`, StewarD takes the entries the agent may
see under its grant, then merges them:

- **For the same category and key, the stronger scope wins.** The
  weaker entry is not delivered; the winner lists it in `shadowed`.
- **Boundaries are never overridden.** A stronger scope can add
  boundaries but never remove a weaker one. The only exception makes a
  boundary stricter, never looser (see
  [Strictest boundary wins](#strictest-boundary-wins)).
- **Entries without a key** are all delivered.
- Entries the agent may not see never shadow one it may: the grant
  filter runs before the merge.

For example, Mara has a `user` style entry and a `codex` style entry,
both with key `tone`. Codex receives only its own:

```json
{
  "id": "01M9QR4KDQVAJ5SEVJYT3FWHGV",
  "scope": "agent:codex",
  "category": "style",
  "key": "tone",
  "value": { "text": "Detailed reviews with file and line references." },
  "version": 1,
  "shadowed": ["01M9QR4KDBZSQGWKCY7ZDAVWA9"],
  "tightened": []
}
```

Claude Code, which has no `agent:claude-code` entry with that key, gets
the `user` one. The full rules are in
[spec/merge-rules.md](https://github.com/vibed-project/StewarD/blob/main/spec/merge-rules.md).

## Typed expectations and boundaries

An expectation or boundary can be free text, or also carry a form that
agents and StewarD can work with. The text stays what agents read first;
the typed data is validated on every write.

| Form (`schema`) | For | `value.data` example |
|---|---|---|
| `{"template": "checklist"}` | expectations | `{"items": [{"id": "tests", "text": "Tests pass"}, {"id": "docs", "text": "Docs updated"}]}` |
| `{"template": "forbidden_actions"}` | boundaries | `{"actions": ["git.push:main", "email.send"]}` |
| `{"template": "numeric_limit"}` | both | `{"metric": "pr.changed_lines", "unit": "lines", "bound": "max", "value": 400}` |
| `{"json_schema": {...}}` | both | your own contract (JSON Schema draft 2020-12, at most 16 KiB, local `$ref` only) |

Other categories are always free text. Forbidden actions are opaque
strings to StewarD (lowercase, such as `git.push:main` or
`deploy:prod/*`); agents interpret them together with the text.

### Outcome checks

An agent can check its result against a typed expectation with the
`check_outcome` tool and gets back what is missing. A checklist takes
the ids that are done, a numeric limit takes a value:

| Expectation | Result the agent sends | Answer |
|---|---|---|
| checklist `tests`, `docs` | `{"done": ["tests"]}` | fail: `missing item "docs" (Docs updated)` |
| checklist `tests`, `docs` | `{"done": ["tests", "docs"]}` | pass |
| numeric limit, max 400 lines | `{"value": 412}` | fail: `412 lines is above the maximum of 400` |
| custom JSON Schema | any JSON | pass if it validates, otherwise the first error |

Free-text expectations answer `not_checkable`. See
[Suggestions and outcome checks](suggestions-and-checks.md).

### Strictest boundary wins

Typed boundaries with the same key and the same template are compared
across scopes, and only the strictest is delivered, so a stronger scope
can never loosen one:

- a forbidden-action list is stricter if it contains the other;
- a `max` limit is stricter when lower, a `min` limit when higher (same
  metric and unit only).

Mara forbids `git.push:main` for all her agents and, in her `billing`
workspace, also `git.push:release/*`, both under key `git`. An agent in
that workspace receives only the stricter one, which names the other in
`tightened`:

```json
{
  "id": "01M9QR9SDJSE9ZCVDCF55XMGWW",
  "scope": "workspace:billing",
  "category": "boundary",
  "key": "git",
  "value": {
    "text": "In billing, never push to main or release branches.",
    "data": { "actions": ["git.push:main", "git.push:release/*"] }
  },
  "schema": { "template": "forbidden_actions" },
  "version": 1,
  "shadowed": [],
  "tightened": ["01M9QR4KCHW2SPHGS4R6FCPGHP"]
}
```

Boundaries that cannot be compared (different templates, free text,
custom schemas, or lists where neither contains the other) are all
delivered. The details are in
[spec/templates.md](https://github.com/vibed-project/StewarD/blob/main/spec/templates.md).

## Next

- [Write typed expectations and boundaries](../guides/typed-entries.md), step by step.
- [Agents, keys and grants](access.md): who gets which entries.

---
sidebar_position: 3
title: Write typed expectations and boundaries
---

# Write typed expectations and boundaries

A free-text expectation such as "Done means tests pass" is read by
agents, but nothing can check it. Give it a form, and agents can check
their result against it with `check_outcome`, and StewarD can make sure
a narrower scope never loosens a boundary. This guide writes one of
each form. The concepts are in
[Entries and typed values](../concepts/entries.md#typed-expectations-and-boundaries).

The API examples use the `api` helper from
[Manage agent access](manage-access.md).

## A definition of done (checklist)

**In the web UI:** on **Profile**, choose **Add** under Expectations,
write the text, pick **Form: Checklist**, and add an item for each part
of your definition of done. Each item has a short id (lowercase, such
as `tests`) and a text.

**Over the API:**

```sh
api -X POST http://127.0.0.1:7474/v1/entries -d '{
  "scope": "user", "category": "expectation", "key": "done",
  "value": {
    "text": "Done means tests pass and docs are updated.",
    "data": { "items": [ { "id": "tests", "text": "Tests pass" },
                         { "id": "docs",  "text": "Docs updated" } ] }
  },
  "schema": { "template": "checklist" }
}'
```

An agent sends the ids it has done. With `{"done": ["tests"]}` it gets:

```
Check FAIL for expectation 01M9QR4KE71BDJBJDKZ4T8Y9SZ (version 1). 1 problem(s):
- missing item "docs" (Docs updated)
```

With `{"done": ["tests", "docs"]}` the check passes. Ids that are not
in the checklist are errors too. A checklist has 1 to 50 items.

## A size limit (numeric limit)

"Keep pull requests under 400 changed lines" as something agents can
check. In the UI pick **Form: Numeric limit** and fill in metric, **at
most** or **at least**, value and unit.

```sh
api -X POST http://127.0.0.1:7474/v1/entries -d '{
  "scope": "user", "category": "expectation", "key": "pr-size",
  "value": {
    "text": "Keep pull requests under 400 changed lines.",
    "data": { "metric": "pr.changed_lines", "unit": "lines", "bound": "max", "value": 400 }
  },
  "schema": { "template": "numeric_limit" }
}'
```

An agent sends `{"value": 412}` and gets
`412 lines is above the maximum of 400`. A numeric limit also works as a
boundary, for example a maximum budget.

## Actions agents must never take (forbidden actions)

In the UI, add a Boundary, pick **Form: Forbidden actions**, and write
one action per line.

```sh
api -X POST http://127.0.0.1:7474/v1/entries -d '{
  "scope": "user", "category": "boundary", "key": "git",
  "value": {
    "text": "Never push to main. Open a pull request instead.",
    "data": { "actions": ["git.push:main"] }
  },
  "schema": { "template": "forbidden_actions" }
}'
```

Actions are lowercase strings such as `git.push:main`, `email.send` or
`deploy:prod/*`. StewarD does not interpret them; agents read them
together with the text. Boundaries are not checkable with
`check_outcome`, but they are compared across scopes.

### Tighten a boundary for one workspace

In the `billing` workspace Mara also forbids pushing to release
branches. She adds a second boundary with the **same key** `git` and the
same form, in scope `workspace:billing`:

```sh
api -X POST http://127.0.0.1:7474/v1/entries -d '{
  "scope": "workspace:billing", "category": "boundary", "key": "git",
  "value": {
    "text": "In billing, never push to main or release branches.",
    "data": { "actions": ["git.push:main", "git.push:release/*"] }
  },
  "schema": { "template": "forbidden_actions" }
}'
```

An agent started with `--workspace billing` now receives only the
stricter boundary, with the general one listed in `tightened`. Agents in
other workspaces still get the general one. A workspace or agent entry
that forbids *fewer* actions cannot loosen the general one: the
stricter one is delivered.

## Your own contract (custom JSON Schema)

For an expectation, the schema validates the agent's result. Mara wants
release notes to name the version and list breaking changes:

```sh
api -X POST http://127.0.0.1:7474/v1/entries -d '{
  "scope": "user", "category": "expectation", "key": "release-notes",
  "value": { "text": "Release notes name the version and list breaking changes." },
  "schema": { "json_schema": {
    "type": "object",
    "required": ["version", "breaking_changes"],
    "properties": {
      "version": { "type": "string" },
      "breaking_changes": { "type": "array", "items": { "type": "string" } }
    }
  } }
}'
```

A result of `{"version": "1.4.0"}` fails with
`validating root: required: missing properties: ["breaking_changes"]`;
`{"version": "1.4.0", "breaking_changes": []}` passes. For a custom
expectation, leave `value.data` out. For a custom boundary, `value.data`
is required and the schema validates it; custom boundaries are never
compared.

Schemas use JSON Schema draft 2020-12, at most 16 KiB, and only local
`$ref`s (`#/$defs/...`).

## When a write is refused

Typed data is validated on every write. An empty checklist, for
example:

```json
{"error":{"code":"invalid","message":"invalid profile entry: value.data: validating root: validating /properties/items: minItems: array length 0 is less than 1"}}
```

Only expectations and boundaries can have a form; the other categories
stay free text. All limits are in
[spec/templates.md](https://github.com/vibed-project/StewarD/blob/main/spec/templates.md).

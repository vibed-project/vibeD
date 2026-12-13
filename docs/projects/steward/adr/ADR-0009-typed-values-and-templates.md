# ADR-0009: Typed values with templates and custom schemas

## Status
Accepted (2026-11-29). Amends [ADR-0002](ADR-0002-typed-ready-values.md),
which reserved `value.data` and `schema` for this.

## Context
The brief asks for "outcome contracts and boundaries as typed,
machine-checkable entries" and a `check_outcome` tool. Users have to be
able to write these without knowing JSON Schema. Power users want their
own contracts. On 2026-11-29 the user chose built-in templates plus
custom schemas (decision D11).

## Decision
- **Shape:** `value = {text, data?}` and
  `schema = null | {"template": name} | {"json_schema": S}`.
  - `text` stays required. It is the statement agents read first and the
    fallback for every client.
- **Categories:** typed entries only in `expectation` and `boundary`.
- **Templates:**
  - `checklist` (expectation);
  - `forbidden_actions` (boundary);
  - `numeric_limit` (expectation or boundary).

  Their data schemas, check rules and comparators are normative in
  [spec/templates.md](https://github.com/vibed-project/StewarD/blob/542910cb910928d25d7c768478be46b85a15e4f0/spec/templates.md). Templates are versioned
  with the spec; a change to a template is a spec change.
- **Custom schemas:**
  - For an expectation, `S` is the result contract (no `data`).
  - For a boundary, `S` validates `data`, and the boundary is never
    compared.
  - Limits: 16 KiB, depth 32, local `$ref` only, draft 2020-12.
- **Validation everywhere a value is written,** with
  `github.com/google/jsonschema-go`, which is already a dependency.
  Template data schemas are embedded JSON Schemas, so a template and a
  custom schema go through the same validator.
- **No storage migration:** `entries.value` already holds a JSON object,
  and `entries.schema` is a nullable JSON column.

## Options considered
- *Templates only:* easier UI and HCP mapping, but no escape hatch for
  power users.
- *Custom schema only:* most flexible, but unusable for most people.
- *A typed `data` field without `text`:* agents and people would lose
  the plain statement.

## Consequences
- The UI needs a form per template and a JSON field for custom schemas.
- Existing free-text entries are unchanged and remain valid.
- The export format (M5) carries `schema` and `data` as they are.

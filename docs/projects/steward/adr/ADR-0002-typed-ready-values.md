# ADR-0002: Entry values are typed-ready JSON from M1

## Status
Accepted (2026-11-29). Typed values are specified in
[ADR-0009](ADR-0009-typed-values-and-templates.md) (M3).

## Context
The brief leaves open whether M1 stores free text only or typed fields.
M3 introduces typed expectations and boundaries with JSON Schema and
`check_outcome`. Changing the storage shape between milestones would force
a migration of every user's profile and of exported files.

## Decision
- `ProfileEntry.value` is always a JSON object. In M1 the only shape is
  `{"text": "<string>"}`; the UI and API accept and show free text.
- `ProfileEntry.schema` exists from M1 as a nullable column/field and is
  always null in M1. M1 rejects writes that set it.
- M3 adds schema-bound values (for example
  `{"text": "...", "data": {...}}` validated against `schema`) without
  changing existing rows.

## Options considered
- *Plain text column in M1* — simplest, but needs a migration and a new
  export format in M3.
- *Typed from the start* — earlier boundary-tightening checks, but builds
  JSON Schema handling before there is a UI to author it.

## Consequences
- M1 code wraps and unwraps `text`; the cost is small.
- Free-text boundaries cannot be checked for weakening; see ADR-0003.

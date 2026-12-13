# ADR-0024: Every applicable data class is enforced

## Status

Accepted (2026-12-13)

## Context

A request can carry several data classes at once: classes named by
`X-Routed-Data-Class` hints (ADR-0007), the classifier's inferred label, and
every class whose PII entities were detected. Until now the engine reduced
them to one effective class, the one with the highest `rank`, and checked
tiers against that class alone.

That reduction is only safe when tiers allow classes monotonically, that is
when a tier allowing a class also allows every lower-ranked one. Nothing
enforced that. A tier with `allowedDataClasses: [personal]` but without
`internal` broke the header trust model: a request detected as `internal`
was blocked, but the same request with `X-Routed-Data-Class: personal` was
routed to that tier, because the hint replaced `internal` with the
higher-ranked `personal`. An untrusted hint loosened a decision, which
ADR-0007 rules out. The `hints_only_restrict` property test found it.

## Decision

- The engine resolves the **set** of applicable data classes: every class
  matched by a hint, the inferred label, and every class whose PII entities
  were detected above its `minConfidence`.
- With `respectDataClass`, a tier must satisfy **every** class in the set:
  `allowedDataClasses` and each class's constraints. Classes are checked
  most restrictive first (rank descending, then name), so the elimination
  reason is deterministic and, for monotonic configurations, unchanged.
- The decision still reports one `dataClass`: the most restrictive in the
  set. The Decision JSON shape does not change.
- A hint can only add classes to the set, and each class only adds
  constraints, so a hint can only remove candidates. The
  `hints_only_restrict` property test, with its saved failing case, guards
  this.
- The compiler warns when a tier allows a class but not a lower-ranked one,
  since such a tier never receives requests that carry both.

## Consequences

- Monotonic configurations (all goldens, all shipped examples) decide
  exactly as before.
- Non-monotonic configurations change in the safe direction: a request
  carrying a class the tier does not allow is no longer routed there,
  whatever else it carries.
- `hard_constraint_violation` and `request_fact_violation` in
  `routed-decision` take the class set (`&[&CompiledDataClass]`) instead of
  one class. Both are public but have no callers outside the engine.

## Alternatives considered

- Reject non-monotonic `allowedDataClasses` in the compiler and keep the
  single-class check: rejected. It turns a configuration style into a
  compile error and leaves the engine relying on a compiler property to
  uphold a security invariant. A warning plus the engine-side fix keeps
  both layers safe.
- Treat a tier allowing a class as implicitly allowing every lower-ranked
  one: rejected. It silently widens what a tier receives, the opposite of
  what an operator who left a class out intended.

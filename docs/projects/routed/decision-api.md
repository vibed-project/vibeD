# Decision API

> Field semantics are implemented in `crates/decision`; the HTTP endpoints are
> served by `crates/ingress-inline` on `--http-addr` in both ingress modes.

## `POST /v1/decide`

Body: the raw OpenAI-format request (same as would be sent to the gateway).
Headers: the same `X-Routed-*` request headers, plus `X-Routed-Path` naming the
original request path when it is not `/v1/chat/completions` (one of
`/v1/chat/completions`, `/v1/completions`, `/v1/embeddings`, `/v1/messages`,
`/v1/responses`; anything else is a 400). Idempotent; no side effects beyond
telemetry and, with `--feedback-dir`, the decision journal. Response: `200`
with the `Decision` JSON below (also for `BLOCK`) and the response headers
listed further down.

## `POST /v1/feedback`

```json
{ "decisionId": "01J...", "outcome": { "rating": 4, "success": true, "tokensIn": 812, "tokensOut": 133, "latencyMs": 1430, "costEUR": 0.0031 }, "source": "agent" }
```

The body is capped at 64 KiB and `decisionId` must be a ULID; `source` is one
of `user`, `agent` or `gateway` (anything else is recorded as `unknown`).
Accepted feedback returns `202` and is persisted (with the decision journal) when the router
runs with `--feedback-dir`, and consumed by the offline trainer; the
trainer labels a decision positive on `success: true` or `rating >= 4`
(ADR-0018). Feedback never changes routing online.

Both endpoints run the pluggable `Authenticator` before reading the body
(ADR-0020). The default allows every caller; a denial returns `401` or `403`
with the OpenAI error envelope.

## Request headers (untrusted; may only restrict)

| Header | Effect |
|--------|--------|
| `X-Routed-Tenant` | Tenant identity for policy matching |
| `X-Routed-Agent` | Agent identity for policy matching |
| `X-Routed-Data-Class` | Explicit data class; added to the inferred classes, every class is enforced and the most restrictive is reported |
| `X-Routed-Policy` | Policy override; honoured only for a policy that matches the request scope and has `spec.overridable: true` |
| `X-Routed-Dry-Run: true` | Return the decision without rewriting |

All inbound `X-Routed-*` headers are stripped before the request is forwarded.

## Response headers

`X-Routed-Decision-Id`, `X-Routed-Tier`, `X-Routed-Data-Class`,
`X-Routed-Outcome`, `X-Routed-Decision` (base64 JSON, size-capped; the full
document is on the span), `X-Routed-Estimated-Cost`.

## `Decision`

| Field | Type | Notes |
|-------|------|-------|
| `id` | string (ULID) | Decision id, correlates feedback |
| `outcome` | `ROUTE` / `PASS_THROUGH` / `BLOCK` | |
| `policy` | `namespace/name` | Matched RoutingPolicy |
| `requestedModel` | string | Model alias the caller asked for |
| `selectedTier`, `gatewayModel` | string | Present for `ROUTE` |
| `parameters` | object | Reasoning budget, token caps to inject |
| `dataClass` | string | Effective data class |
| `classification` | object | `task`, `complexity`, `riskScore`, `piiEntities` |
| `candidates[]` | array | Every candidate with `eliminatedBy` or scores; `selected: true` on the winner |
| `estimatedCostEUR`, `estimatedSavingsEUR` | number | In EUR (ADR-0009); savings vs the most expensive surviving candidate |
| `latencyMs` | number | Decision latency |
| `snapshotHash` | `sha256:...` | Snapshot the decision was made against |
| `reason` | string | Why the request was blocked, passed through, or routed via fallback |
| `fallback` | bool | `true` when `fallbackDecision.tier` was applied (omitted when false) |
| `degraded` | []string | Classifiers that failed or timed out (`risk:missing` when no risk score was available but required) |
| `notes` | []string | Ignored hints and headers (for example a downgrade attempt or a non-overridable policy override) |
| `dryRun` | bool | `true` when `X-Routed-Dry-Run` was set (omitted when false) |

Every `eliminatedBy` value comes from a closed set: `hardConstraints.denyIfRiskScoreAbove`,
`dataClass.allowedDataClasses`, `dataClass.requireJurisdiction`, `dataClass.forbidCloudActExposed`,
`dataClass.requireOperatorControl`, `dataClass.forbidCapabilities`, `hardConstraints.requireCapabilities`,
`capabilities.tools`, `capabilities.contextWindow`, `security.maxRiskScore`, `security.toolCallingAllowed`,
`hardConstraints.maxCostPerRequestEUR`, `qualityFloor`.

See the [repository README](https://github.com/vibed-project/routeD#how-it-works) for a full example.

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

## Run tokens on the forwarding path

Everything the inline ingress forwards (`/v1/chat/completions` and every other
`/v1` path) can require a hiveD Run token, off by default. With a key source
configured (see [Operations](./operations.md#run-tokens-on-the-forwarding-path))
a request needs `Authorization: Bearer <run token>` with audience `routed`;
anything else is refused with `401` and the OpenAI error envelope
(`error.code: "unauthorized"`) before the body is read. `/v1/decide`,
`/v1/feedback` and the health endpoints are not affected (ADR-0020). The
decision records the caller in `caller` (ADR-0028).

## SPIFFE callers

With SPIFFE configured (see [Operations](./operations.md#spiffe-workload-identity))
the router serves TLS. `/v1/decide` and `/v1/feedback` need an allowed SPIFFE
identity: a client certificate (X.509-SVID), or `Authorization: Bearer
<JWT-SVID>` with audience `routed`. Without one the answer is `401`, for an ID
not on the allowlist `403`, both with the OpenAI error envelope. The forwarded
model API needs the client certificate. The decision names the caller in
`spiffeId` (ADR-0029).

## Request body limit

`POST /v1/decide` and the inline proxy routes accept request bodies up to
`--max-body-bytes` (environment `ROUTED_MAX_BODY_BYTES`, default 10 MiB,
10485760 bytes). In the Helm chart, set it through `extraEnv`. The router
never buffers more than the limit, and an oversized body is never forwarded
to the gateway.

A larger body is answered with `413` and the OpenAI error envelope, code
`routed_body_too_large` (message `request body exceeds <limit> bytes`). The
response carries `Connection: close`. Before answering, the router reads and
discards up to 1 MiB more of the upload, for at most one second, so that a
client that is still sending (for example a chunked upload) can finish and
read the `413`. Past that bound the connection is closed, and the client may
see a write error instead of the `413`.

A body that does not arrive within 30 seconds is answered with `408`, code
`routed_body_timeout`. `POST /v1/feedback` has its own fixed cap of 64 KiB.
In ext_proc mode the same `--max-body-bytes` limit applies to the buffered
body Envoy sends, and an oversized request gets the same `413` envelope as
an immediate response.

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
| `pdp` | object | `{result, denied?, reason?, cached?}`: what the central PDP said (`allow`, `narrowed`, `deny` or `error`); present only when a PDP is configured and was asked. Denied tiers carry `eliminatedBy: "pdp.denied"` (ADR-0030) |
| `caller` | object | `{hive, colony, run, attempt, agent?}` of the verified hiveD Run token; present only when run-token authentication is on and the request carried one (ADR-0028) |

| `spiffeId` | string | The caller's SPIFFE ID from its verified X.509-SVID or JWT-SVID; present only when SPIFFE is configured (ADR-0029) |

Every `eliminatedBy` value comes from a closed set: `hardConstraints.denyIfRiskScoreAbove`,
`dataClass.allowedDataClasses`, `dataClass.requireJurisdiction`, `dataClass.forbidCloudActExposed`,
`dataClass.requireOperatorControl`, `dataClass.forbidCapabilities`, `hardConstraints.requireCapabilities`,
`capabilities.tools`, `capabilities.contextWindow`, `security.maxRiskScore`, `security.toolCallingAllowed`,
`hardConstraints.maxCostPerRequestEUR`, `qualityFloor`.

See the [repository README](https://github.com/vibed-project/routeD#how-it-works) for a full example.

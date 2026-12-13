# Architecture

routeD is a decision layer between callers and an LLM gateway. One binary
(`routed`) serves two ingress modes and a decision API; an operator compiles
CRDs into snapshots; `routedctl` reuses the same compiler and engine offline.

import Architecture from './img/architecture.svg';

## Components and flows

<div className="stack-diagram-scroll">
  <Architecture
    className="stack-diagram"
    role="img"
    aria-labelledby="routed-arch-title routed-arch-desc"
  />
</div>

Callers send OpenAI-compatible requests with a routed alias such as
`model: auto`. In inline mode they call the `routed` forwarder, which decides,
rewrites `model` and the parameters, forwards to the gateway and streams the
response back untouched (ADR-0012). In the gateway modes they keep calling
the gateway, which asks `routed` over Envoy `ext_proc` (ADR-0017) or
`POST /v1/decide` from a plugin or hook (see [Gateway
integrations](./integration/README.md)). The decision API runs the pluggable
`Authenticator` first (ADR-0020). All three ingress paths share one
pipeline: the classifiers produce findings (heuristics always, ONNX models
and a [`type: http` classifier](./classifier-http.md) when the
`RouterProfile` asks for them), and the pure decision engine applies policy
precedence (ADR-0010), every applicable data class (ADR-0024) and the hard
constraints before the cost model and quality scoring (ADR-0003, ADR-0009),
against the current snapshot. Model artifacts are pulled once by digest from
https, file or `oci://` sources, optionally cosign-verified and with
private-registry credentials (ADR-0016, ADR-0022, ADR-0023). Every decision
emits a `routed.decision` OpenTelemetry span and metrics, and with
`--feedback-dir` it lands in the decision journal next to `/v1/feedback`
records, which the offline trainer turns into the ONNX learned router
(ADR-0018). The `routed-operator` turns the four CRDs into snapshots and
streams them to the routers; `routedctl` runs the same compiler and engine
without a cluster. The `routed-embed` and `routed-cache` crates are
placeholders: embeddings and a semantic cache are not built.

## Snapshot distribution (ADR-0014)

Every operator replica watches the four CRDs, relists on any change and runs
`routed_policy::compile` once over the full set. Compilation is pure and
deterministic, so replicas independently produce byte-identical snapshots and
serve them to routers over `SnapshotService.Watch` (gRPC, payload = canonical
Snapshot JSON) with no coordination. Leader election (`Lease`) gates only the
write paths: `status.conditions` / `compiledHash` on the CRs and the fallback
`ConfigMap` carrying the same compiled JSON, which the chart mounts into the
router as a file. Router source precedence: `--snapshot-addr` (gRPC), then
`--snapshot-path` (compiled file), then `--resources` (local compile,
standalone use). The router never talks to the Kubernetes API. With
`--snapshot-tls-dir` the router and operator authenticate each other with
mutual TLS on this stream (ADR-0021). The validating webhook runs the same
compiler as a dry run and denies a write only for errors attributed to the
incoming object, fail-open by default (ADR-0015).

## Decision pipeline

```
request
  -> extract context (tenant, agent, headers -> hints, requested model, tools, token estimate)
  -> select RoutingPolicy (match + priority)
  -> not a routed alias?            -> PASS_THROUGH
  -> classifiers in parallel (per-classifier timeouts; timeout => conservative findings)
  -> dataClass = max(explicit header, inferred)
  -> candidate set from policy.candidates
  -> hard constraints, in order, each recording eliminations:
       1 denyIfRiskScoreAbove         -> BLOCK
       2 DataClass constraints (jurisdiction, cloudAct, operatorControl, allowedDataClasses)
       3 capabilities, context window
       4 tier.security.maxRiskScore
       5 maxCostPerRequest
  -> empty?  fallbackDecision if it satisfies the DataClass, else BLOCK
  -> score survivors (quality floor, weighted cost/quality/latency, learned router)
  -> select, compute parameters (reasoning budget, max_tokens)
  -> Decision + explanation (span, header, metrics)
```

## Crates

See `CLAUDE.md` for the layout map and `docs/adr/0005-workspace-layout-and-containerized-toolchain.md`
for the seam rules. The engine (`routed-decision`) is pure and deterministic;
everything with I/O lives in `routed-router` and the ingress crates.

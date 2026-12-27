---
title: Architecture
sidebar_position: 1
---

import Architecture from './img/architecture.svg';

# Architecture

mindD runs as a co-process to one or more agents, typically in the
same Kubernetes pod, the same VM, or the same container network in local
dev. Agents make local calls over Unix domain socket or loopback gRPC; the
sidecar fans out to configured backends and enforces policy on the way
through.

## The whole picture

<div className="stack-diagram-scroll">
  <Architecture
    className="stack-diagram"
    role="img"
    aria-labelledby="mindd-arch-title mindd-arch-desc"
  />
</div>

Read it from the top. Clients reach the sidecar in four ways: an agent or app
through the Go, Python or TypeScript SDK over gRPC; any HTTP client through the
HTTP/JSON gateway, which forwards to gRPC and leaves out `graph` and `admin`;
an LLM host through `mindctl mcp`, which turns eight MCP tools into gRPC calls
under one token; and a hiveD Run, whose Keeper mints a token per Run (the
Colony is the tenant, namespaces and ops are listed exactly) and whose Drone
keeps the Run's checkpoint in `kv` and its transcript in `episodic`. The
context plane is two more clients of the same API: `mindd-ingest` reads
documents with its own scoped token and `mindd-context` serves `Recall` with
the caller's token. Every call then passes the interceptor chain and a block
service, whose registry hands it to the namespace's driver: PostgreSQL for
five blocks (pgvector for `semantic`, which also calls an embedding model),
a filesystem or an S3-compatible store for `artifact`. Records point at their
sources with `derived_from`. `mindd-context` also serves its tools over
[MCP on HTTP](../ops/context.md#mcp), each request with its caller's token.
The context plane is a preview.

## Request flow

The interceptor chain is intentional:

1. **Recovery** wraps everything so panics become `Internal` errors
   without taking down the process.
2. **Observability** records a span and an access-log line at the wire
   boundary. OTel metrics flow through the same `otelgrpc.StatsHandler`,
   so `/metrics` reports per-method latency histograms and counters for
   free, plus a memory-aware `mindd.op.duration` split by
   write/query op-class and per-block backend-latency / result-shape
   metrics. See [Observability](../ops/observability.md).
3. **Auth** reads `x-mindd-capability` from gRPC metadata, verifies
   the token (PASETO or JWT), and attaches a typed `*auth.Capability` to
   the request context. Missing → `Unauthenticated`; out-of-scope →
   `PermissionDenied`. See [Capabilities](./capabilities.md).
4. **Policy** consults the configured engine. The default `NoopEngine`
   allows everything; the YAML rule engine (allow / deny / rate-limit /
   cost-cap) slots in seamlessly. See [Policy](./policy.md).
5. **Service** dispatches to the building-block implementation, which
   resolves the namespace through a per-block **registry** to the
   appropriate **driver**.

## Per-block layout

Every block follows the same internal shape, which makes adding a new one
(or a new driver) cheap:

```
internal/<block>/
├── driver.go      # Driver interface: every backend must satisfy this
├── registry.go    # namespace → Driver lookup
├── service.go     # gRPC service: scope checks, request → Driver call
└── drivers/
    ├── memory/    # always present, used in tests and dev
    ├── postgres/  # //go:build integration tests + embedded migrations
    └── ...
```

The driver interface is deliberately narrow: five to seven methods per
block. New backends only need to satisfy that interface; the rest of the
stack (auth, policy, observability, HTTP gateway) costs them nothing.

## Listeners

mindD opens up to four listeners side by side:

| Listener | Purpose | TLS? |
|---|---|---|
| gRPC TCP | Cross-host RPC | yes (optional + mTLS) |
| gRPC UDS | Same-pod RPC | no (filesystem perms) |
| HTTP gateway | JSON-over-HTTP via grpc-gateway | no (terminate at ingress) |
| Prometheus `/metrics` | Scrape endpoint | no |

The gRPC and HTTP listeners are configured under
[`server`](../config/reference.md#server); the metrics listener under
[`observability.metrics`](../config/reference.md#observability).

## Hot reload

A `SIGHUP` re-reads the YAML config and atomically swaps the subsystems
that can change without restarting: the auth verifier, the policy engine,
and the log level. Backends, namespaces, and listeners still require a
full restart. See [Hot reload](../config/hot-reload.md).

## What's *not* in the sidecar

- **No agent framework.** mindD doesn't orchestrate, plan, or invoke
  LLMs.
- **No prompt assembly.** Final context-window construction stays in the
  agent or framework.
- **No inference cache.** Prompt/response caching for LLM calls is a
  future concern (could fit as another block).
- **No vector index or graph engine of its own.** The semantic block fronts
  pgvector (it doesn't implement ANN search), and the graph block fronts
  Postgres tables (it doesn't implement a query planner or a query language).
  The in-memory drivers exist for tests and dev. Both stay thin substrate
  layers.
- **No retrieval orchestration.** "Semantic-search then graph-expand" hybrid
  recall is composed by the agent (sharing ids across blocks), not by the
  sidecar.

These limits apply to the `mindd` sidecar. Data intake and context serving
belong to a separate, optional **context plane**: clients of the public API
that run outside the sidecar. Both halves ship as previews since v0.4.0:
[`mindd-ingest`](../ops/ingest.md) takes documents in, and
[`mindd-context`](../ops/context.md) composes recall across the blocks. See
[ADR-0004](https://github.com/vibed-project/mindD/blob/main/docs/adr/0004-context-plane.md).

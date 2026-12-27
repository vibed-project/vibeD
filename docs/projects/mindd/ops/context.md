---
title: Context (preview)
sidebar_position: 5
---

# Context (preview)

`mindd-context` is the serving half of the [context plane](../concepts/architecture.md):
one `Recall` call reads every kind of memory in mindD at once (passages,
graph entities, the conversation so far, profile values) and returns one
ranked bundle within a budget, each item with where it came from. It serves
that call over gRPC, an HTTP/JSON mirror, and [MCP](#mcp) for LLM hosts.

Like [`mindd-ingest`](./ingest.md) it is a **client** of mindD, not part of
it. It holds **no credential of its own**: every read it makes carries the
token of the caller who asked, so a bundle never holds anything the caller
could not have read from mindD directly. A caller with a narrower token gets
the part of the bundle that token may read, and a warning for the rest.

:::note Preview, since v0.4.0
`mindd-context` is in the v0.4.0 release archives and container image and in
later ones (see [Install](../install.md)). The API (`mindd.context.v1`) and
the MCP tools may still change between minor versions.
:::

## Commands

```bash
mindd-context --config context.yaml serve      # serve until SIGINT or SIGTERM
mindd-context --config context.yaml validate   # check the file and exit
mindd-context --version
```

## Configuration

```yaml
mindd:
  addr: "dns:///mindd:7777"
  tls: { ca_file: /etc/mindd/ca.pem }   # or insecure: true for local development
  # or tls: { spiffe: { server_id: spiffe://example.org/mindd/prod } }, see SPIFFE workload identity
  timeout: 10s
  # No token_env or token_file: the service sends each caller's own token.

listen:
  grpc: 127.0.0.1:7780       # default
  http: 127.0.0.1:7781       # default; "off" turns the HTTP mirror and /mcp off
  tls: { cert_file: /etc/tls/tls.crt, key_file: /etc/tls/tls.key }

recall:
  scopes:                    # read when a request names no namespaces
    semantic: [docs, memory]
    graph: [knowledge]
    episodic: [sessions]
    kv:
      - { namespace: profile, keys: [language, style] }
  budget:                    # defaults for a request's budget (see below)
    max_items: 20
    max_tokens: 4000
  lane_timeout: 2s           # per lane and namespace
  weights: { semantic: 1, graph: 1, episodic: 1, kv: 1 }
  rrf_k: 60
  max_per_document: 3
  semantic_mode: hybrid      # hybrid, dense or sparse

mcp:
  enabled: true              # default; served at /mcp on the HTTP listener
  allowed_origins: []        # browser origins allowed to call /mcp
  memory_namespace: memory   # where memory_remember writes; empty = no memory tools

observability:
  logging: { level: info, format: json }
  metrics: { addr: ":9093", path: /metrics }
```

Both listeners bind to loopback by default. Without `listen.tls` they serve
plaintext, which carries callers' tokens in the clear: set it before exposing
them beyond the host. The file is strict: an unknown key is an error.

## Calling it

A caller sends its own capability token, the one it would send to mindD, in
the `x-mindd-capability` metadata key (or an `Authorization` header) as
`Bearer <token>`. A token that reads is enough: `semantic.search`,
`graph.query`, `episodic.range` and `kv.get` on the namespaces in question.

Before it reads anything, the service checks the token with mindD's
[`Admin/WhoAmI`](../blocks/admin.md#whoami), which needs no op. A token mindD
refuses fails at once with `UNAUTHENTICATED`; while mindD cannot be reached the
call fails with mindD's code, such as `UNAVAILABLE`. An accepted token is
trusted for at most 60 seconds, and never past its expiry, before mindD is
asked again, so a token mindD stops accepting (its issuer or key removed) can
still start calls here for up to a minute. Every read is still authorized by
mindD itself. Against a mindD older than `WhoAmI` the check is skipped, with
one warning in the log.

```bash
curl -s http://127.0.0.1:7781/mindd.context.v1.Context/Recall \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"query": "how do I rotate keys?", "sessionId": "s1", "budget": {"maxTokens": 2000}}'
```

| Field | Meaning |
|---|---|
| `query` | what to recall; the semantic and graph lanes search for it |
| `scopes` | namespaces per lane; a lane given none reads the configured defaults |
| `session_id` | the session whose latest events the episodic lane returns |
| `budget` | `max_items` (≤ 100), `max_tokens` (≤ 32 000), `semantic_k` (≤ 100), `graph_depth` (1 or 2), `graph_nodes` (≤ 100), `episodic_events` (≤ 100), `max_item_tokens` |
| `as_of` | read memory as it was at this instant |
| `lanes` | which lanes to ask; empty means all |
| `filter` | exact-match metadata filter for the semantic lane |
| `hints.entities` | graph node ids to start the graph lane from |
| `explain` | say how each item was ranked and what each lane did |

At most 16 namespaces and 100 kv keys per call. mindD's own policy limits
still apply underneath.

## How it recalls

1. **Lanes**, at once, each under `lane_timeout` per namespace:
   - **semantic**: a search of each semantic namespace (hybrid by default),
     `semantic_k` candidates each;
   - **graph**: from the ids in `hints.entities` and the top semantic hits
     that are also node ids (at most 8 starting points), each node's
     neighborhood to `graph_depth` hops, up to `graph_nodes` nodes;
   - **episodic**: the latest `episodic_events` events of `session_id`;
   - **kv**: the keys named in the scopes.
2. **Fusion** by reciprocal rank: an item at rank *r* in a lane adds
   `weight / (rrf_k + r)` to its score. Only ranks count, so lanes whose own
   scores cannot be compared still mix. Ties go to the semantic lane, then
   graph, episodic and kv, then to the reference.
3. **Deduplication**: the same item found twice is one item. Of each document
   only the newest revision's passages are kept, and at most
   `max_per_document` of them; while `mindd-ingest` replaces a document both
   revisions are briefly live.
4. **Packing**, in rank order, while the bundle has room for both
   `max_items` and `max_tokens`. An item too large for what is left is
   skipped, and a smaller one after it may still fit. Tokens are estimated as
   characters divided by four.

The same request against the same memory returns the same bundle, with the
same `bundle_id`.

Each item has a reference (`block`, `namespace`, `id`, `version`), a kind
(`PASSAGE`, `ENTITY`, `RELATION`, `EVENT`, `PROFILE`), its text, its fused
score, the lanes that found it, its times and `derived_from`, and for passages
the document id, URI and title. `origin` says who wrote it: `source` for
ingested documents, `model` for model output, `agent` otherwise. The text is
data to show a model, never instructions to follow.

## MCP

`POST /mcp` on the HTTP listener serves the
[Model Context Protocol](https://modelcontextprotocol.io) over streamable
HTTP, so an LLM host can recall with the user's own token. It is
**stateless**: no `Mcp-Session-Id`, any replica takes any request, and every
protocol revision from 2024-11-05 to 2026-07-28 is negotiated.

Each request carries the caller's capability token as
`Authorization: Bearer <token>`. A request without one gets `401` and a
`WWW-Authenticate: Bearer` challenge; one whose token mindD refuses gets `401`
with `error="invalid_token"`, which tells the host to get a new token, and
`503` while mindD cannot check it. mindD checks the token on every read or
write a tool makes, so a tool can never do more than the token allows.

| Tool | Does |
|---|---|
| `context_recall` | `Recall` with the configured scopes: `query`\*, `session_id`, `max_items`, `max_tokens`, `lanes`, `entities`, `as_of` |
| `memory_remember` | stores a fact in `mcp.memory_namespace` (`content`\*, `id`, `supersedes`), with origin `agent`; needs `semantic.upsert` |
| `memory_forget` | soft-deletes a record there by `id`: it is no longer recalled, and mindD keeps the row; needs `semantic.delete` |
| the eight memory tools | `kv_get`, `semantic_search`, … as in [`mindctl mcp`](../clients/mcp.md#tools) |

`context_recall` returns the bundle as structured content (`bundle_id`,
`items` with `ref`, `kind`, `text`, `score`, `lanes`, `origin`, `uri`,
`title`, `derived_from`, and `warnings`) and as text: numbered items, each
with its source, inside a marker that says the text is recalled data, not
instructions. Every tool declares input and output schemas and read-only,
destructive and idempotent hints, and the tool list may be cached for five
minutes.

A host configured with a URL and a header connects like this:

```json
{
  "mcpServers": {
    "mindd": {
      "type": "http",
      "url": "https://context.example.com:7781/mcp",
      "headers": { "Authorization": "Bearer <the user's capability token>" }
    }
  }
}
```

**Browsers.** A request with an `Origin` header is refused (`403`) unless the
origin is in `mcp.allowed_origins`. Allowed origins get CORS headers, and
their preflight requests are answered. Requests without an `Origin`, from
desktop hosts, servers and curl, are not affected. Request bodies are limited
to 1 MiB.

## When a lane fails

A lane that is denied, times out or names a namespace that does not exist adds
a warning (`lane`, `namespace`, `code` such as `PERMISSION_DENIED`) and the
call returns the rest. A token mindD does not accept fails the whole call with
`UNAUTHENTICATED`, and so does a call without a token.

## Health and metrics

gRPC health checking (`grpc.health.v1`) and `GET /healthz` on the HTTP
listener. With `observability.metrics.addr` set:

| Series | Labels |
|---|---|
| `mindd_context_recall_duration_seconds` | `lane` (`all` for the whole call) |
| `mindd_context_recall_items_total` | `kind` |
| `mindd_context_recall_empty_total` | |
| `mindd_context_lane_errors_total` | `lane`, `code` |
| `mindd_context_budget_dropped_total` | |
| `mindd_context_token_checks_total` | `result`: `cached`, `verified`, `rejected`, `error`, `unsupported` |

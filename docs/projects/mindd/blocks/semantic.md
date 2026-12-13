---
title: Semantic
sidebar_position: 3
---

# Semantic

Embed-and-search over arbitrary records. Each namespace is bound to a
single embedder at config time, so the same record stored in different
namespaces can be embedded by different models.

## API

```proto
service Semantic {
  rpc Upsert(UpsertRequest) returns (UpsertResponse);
  rpc Search(SearchRequest) returns (SearchResponse);
  rpc Delete(DeleteRequest) returns (DeleteResponse);
  rpc Expire(ExpireRequest) returns (ExpireResponse);   // bounded, filter-scoped lifecycle op
  rpc Get(GetRequest) returns (GetResponse);
  rpc MultiGet(MultiGetRequest) returns (MultiGetResponse);  // at most 256 ids
  rpc Scan(ScanRequest) returns (stream Record);             // ascending id order
  rpc ListDerived(ListDerivedRequest) returns (ListDerivedResponse);  // reverse lineage
}

message Record {
  string id = 1;          // empty → server assigns UUID
  string content = 2;     // text source; if non-empty and vector is empty, server embeds
  bytes  payload = 3;
  repeated float vector = 4;     // optional precomputed vector
  map<string, string> metadata = 5;
  google.protobuf.Timestamp created_at = 6;
  // Lifecycle & revisability. All optional; unset = live/open-ended.
  google.protobuf.Timestamp valid_from = 7;   // becomes true at (default: now on write)
  google.protobuf.Timestamp valid_to   = 8;   // stops being true at (exclusive)
  google.protobuf.Timestamp deleted_at = 9;   // soft-delete tombstone
  repeated string supersedes = 10;            // ids this record revises → invalidated on write
  string source = 11;                         // opaque provenance handle
  uint64 version = 12;                         // server-set monotonic per-id counter (output)
  optional uint64 if_version = 13;             // CAS precondition on write (input-only)
  repeated mindd.common.v1.Ref derived_from = 15;  // sources; see Lineage
  // Document fields. All optional.
  string doc_id = 16;        // the document this record is a part of
  uint32 chunk_index = 17;   // position within it, from 0
  string uri = 18;           // where the content came from
  string content_type = 19;  // media type of the source
  Modality modality = 20;    // unspecified is stored and returned as TEXT
}

enum Modality { MODALITY_UNSPECIFIED = 0; MODALITY_TEXT = 1; MODALITY_IMAGE = 2; MODALITY_AUDIO = 3; MODALITY_STRUCTURED = 4; }

message GetRequest {
  string namespace = 1;
  string id = 2;
  bool include_payload = 3;
  bool include_vector = 4;
  google.protobuf.Timestamp as_of = 5;
  bool include_invalidated = 6;
}

message GetResponse { bool found = 1; Record record = 2; }

// MultiGetRequest has the same fields, with `repeated string ids = 2`.
message MultiGetResponse { repeated Record records = 1; }

message ScanRequest {
  string namespace = 1;
  string start_after = 2;    // exclusive resume cursor: the last id received
  uint32 limit = 3;          // 0 = unbounded
  bool include_payload = 4;
  bool include_vector = 5;
  google.protobuf.Timestamp as_of = 6;
  bool include_invalidated = 7;
  string doc_id = 8;         // one document's records, still in id order
}

message UpsertResponse {
  repeated string ids = 1;
  repeated uint64 versions = 2;   // new per-id version, aligned with ids
}

message SearchRequest {
  string namespace = 1;
  string query_text = 2;
  repeated float query_vector = 3;   // set query_text OR query_vector, not both
  uint32 top_k = 4;
  map<string, string> filter = 5;    // exact-match metadata filter
  bool include_payload = 6;
  bool include_vector = 7;
  google.protobuf.Timestamp as_of = 8;   // evaluate validity at this instant (default now)
  bool include_invalidated = 9;          // also return tombstoned/expired/future records
  bool ids_only = 10;                    // return only id + score (cheap seed set)
  repeated FieldPredicate predicates = 11;   // ranges / set membership, ANDed with filter
  google.protobuf.Timestamp created_after = 12;   // exclusive lower bound on created_at
  google.protobuf.Timestamp created_before = 13;  // exclusive upper bound on created_at
  SearchMode mode = 14;              // DENSE (default) | SPARSE | HYBRID
  uint32 rerank_candidate_k = 15;    // per-lane candidate depth for SPARSE/HYBRID
  string doc_id = 16;                // only this document's records
  repeated Modality modalities = 17; // any of these; empty = any
}

// DENSE is vector-only; SPARSE is lexical only; HYBRID fuses both with RRF.
enum SearchMode { SEARCH_MODE_UNSPECIFIED = 0; SEARCH_MODE_DENSE = 1; SEARCH_MODE_SPARSE = 2; SEARCH_MODE_HYBRID = 3; }

// EQ/NEQ/IN compare as strings; GT/GTE/LT/LTE compare numerically.
message FieldPredicate {
  string key = 1;
  PredicateOp op = 2;          // EQ | NEQ | GT | GTE | LT | LTE | IN
  repeated string values = 3;  // one value; IN takes one or more
}

message DeleteRequest {
  string namespace = 1;
  string id = 2;
  bool hard = 3;   // default false = soft delete (tombstone); true = physical delete
}

enum ExpireAction {
  EXPIRE_ACTION_UNSPECIFIED = 0;
  EXPIRE_ACTION_INVALIDATE  = 1;   // set valid_to = now()
  EXPIRE_ACTION_SOFT_DELETE = 2;   // set deleted_at = now()
  EXPIRE_ACTION_HARD_DELETE = 3;   // physical delete
}

message ExpireRequest {
  string namespace = 1;
  map<string, string> filter = 2;   // same shape as Search; empty matches all
  ExpireAction action = 3;
  uint32 max_rows = 4;              // required (> 0); caps the affected set
  string doc_id = 5;                // only this document; ANDed with filter
}

message ExpireResponse {
  uint64 affected = 1;
}
```

## Lifecycle & revisability

The semantic block is **bitemporal** and
**revisable**. The substrate stores the timestamps and applies the read filter; the
agent decides what is valid or superseded (no inference is done server-side).

- **As-of-now by default.** `Search` returns only records that are live and valid *now*:
  `deleted_at IS NULL AND valid_from ≤ now < valid_to`. Invalidated, retracted, and
  not-yet-valid records are hidden; no client change required. This is what stops an
  agent recalling stale facts ("hallucinations of the past").
- **Point-in-time recall.** Pass `as_of` to evaluate validity at a past instant, or
  `include_invalidated=true` to bypass the filter entirely (audit / supersession chains).
- **Soft delete by default.** `Delete` sets `deleted_at` and retains the row (visible via
  `include_invalidated`); `hard=true` removes it physically. Re-`Upsert`ing an id
  resurrects it (clears the tombstone) unless you set `deleted_at` yourself.
- **Supersession.** Set `supersedes=[id,…]` on a new record and the server sets those
  records' `valid_to` to the new record's `valid_from` in the same transaction:
  localized, id-targeted, self-references ignored. `source` is an opaque provenance
  handle (e.g. an episodic cursor or artifact id).
- **Optimistic concurrency.** Each id carries a monotonic `version`; pass `if_version`
  to make a write conditional (`0` = must-not-exist). A mismatch fails
  `FailedPrecondition` and changes nothing. `UpsertResponse.versions` returns the new
  versions.
- **Bulk maintenance.** `Expire` applies `invalidate` / `soft_delete` / `hard_delete` to
  every record matching a metadata filter in one bounded server-side statement
  (`max_rows` required), instead of a client-side read-all + per-id delete loop.

## Reading by id

`Get`, `MultiGet` and `Scan` follow the same visibility rules as `Search`: live
records by default, `as_of` for a past instant, and `include_invalidated` for
everything. Payload and vector are returned only when asked for.

- `Get` reports a missing or hidden record as `found=false`.
- `MultiGet` takes at most 256 ids. It omits missing and hidden records, returns
  a repeated id once, and follows the order of the request.
- `Scan` streams records in ascending **byte** order of id, on both drivers.
  Pass the last id you received as `start_after` to continue. One `Scan` on
  Postgres reads a single snapshot and holds a database connection until the
  client has read the last record, so page a large export with `limit`. Pages
  are separate reads: records written between them may or may not appear.

`Get` and `MultiGet` need the `semantic.get` op and `Scan` needs
`semantic.scan`. A verb-only grant (`get`, `scan`) gives neither; see
[Capabilities](../concepts/capabilities.md).

## Documents and re-ingest

`doc_id` ties the records of one document together. To replace a document
without losing what it said before, follow this convention. The server does not
enforce it.

1. Give each chunk an id that no other revision uses:
   `<doc_id>#<revision>#<index>`. Set `doc_id` and `chunk_index`, and put both
   `doc_id` and `doc_rev` in `metadata`.
2. Upsert the chunks of the new revision.
3. Retire the old revision with one bounded call:
   `Expire(doc_id, filter={doc_id, doc_rev: <old>}, INVALIDATE)`. `as_of` reads
   still see it. If `affected` equals `max_rows`, call again.

Between steps 2 and 3 both revisions are live.

Repeating `doc_id` in `filter` is deliberate. A server older than the `doc_id`
field ignores it without an error, and a request restricted only by `doc_id`
would then reach other documents.

`Scan` with `doc_id` returns a document's records in id order, which is not
chunk order once there are ten chunks (`…#10` sorts before `…#2`). Sort by
`chunk_index`, or zero-pad the index in the id.

The sidecar does not group search hits by document. That is a ranking choice for
the caller.

## Drivers

| Driver | Notes |
|---|---|
| `memory` | Brute-force cosine over an internal map. Normalises on write. Suitable for tests and small dev workloads. Honours the full lifecycle model above. |
| `postgres` | pgvector. One table **per namespace** (because `vector(N)` bakes the dimension into the column type), HNSW cosine index, `vector <=> $1` distance. `metadata @> $::jsonb` for filter; `predicates` compile to parameterized `metadata->>$k <op> $v` expressions (numeric casts guarded by a regex so malformed data is skipped, not fatal). Lifecycle columns (`valid_from`/`valid_to`/`deleted_at`/`supersedes`/`source`/`version`) and document columns (`doc_id`/`chunk_index`/`uri`/`content_type`/`modality`) are added idempotently in `ensureSchema`, so existing rows read as text outside any document. The default live-search pre-filter is backed by a partial index over non-tombstoned rows, document reads by an index on `(tenant, doc_id, chunk_index)`, and `Scan` by an index on `(tenant, id COLLATE "C")`. Building the new indexes on a large existing table delays the first startup after an upgrade and blocks writes to it meanwhile. |

## Embedders

| Provider | Use case | Notes |
|---|---|---|
| `fake` | Tests, dev | Deterministic SHA-256-derived L2-normalised vectors. Reproducible, **not** semantically meaningful. |
| `ollama` | Local dev with real embeddings | Calls `POST /api/embed`. Zero API key. |
| `openai` | Production | Calls `POST /v1/embeddings`. API key from a config-named env var (never in YAML). Sends the `dimensions` request param for `text-embedding-3-*` truncation. |

All three implement the `Embedder` interface. Adding Voyage, Cohere, or
a local llama.cpp endpoint is a one-file adapter.

## Configuration

```yaml
namespaces:
  - block: semantic
    name: notes
    backend: pg-main
    text_search: english           # optional; FTS language for hybrid's sparse lane (default simple)
    embedder:
      provider: openai
      model: text-embedding-3-small
      dimensions: 1536
      cache_size: 4096              # optional; embed-once cache, default 4096
      options:
        api_key_env: OPENAI_API_KEY
        timeout: 30s
```

The pgvector driver creates the table `semantic_notes` on startup with
`vector(1536)`.

The table name is `semantic_<namespace>`, with `-` turned into `_`. Postgres
ignores case in it and cuts it at 63 bytes. So `team-a` and `team_a`, `Notes`
and `notes`, or two names that agree on their first 54 characters, would share a
table. `mindd` refuses to start when two namespaces configured with the same DSN
would. It cannot see another server using the same database, or one database
reached through two different DSNs: keep names distinct there yourself.

Each namespace keeps a bounded **embedding cache** in front of its embedder:
identical content is embedded once and reused, so re-indexing the same text or
running a repeated `query_text` skips the provider round-trip. Tune it with
`embedder.cache_size` (omit/`0` = default 4096 entries; negative = disabled);
effectiveness shows up as `mindd.embedder.cache.{hits,misses}`.

## gRPC example

```bash
grpcurl -plaintext -H "x-mindd-capability: Bearer $TOKEN" \
  -d '{
    "namespace":"notes",
    "records":[
      {"id":"a","content":"apple pie recipe","metadata":{"topic":"food"}},
      {"id":"b","content":"how to debug a Go panic","metadata":{"topic":"code"}}
    ]
  }' \
  127.0.0.1:7777 mindd.semantic.v1.Semantic/Upsert

grpcurl -plaintext -H "x-mindd-capability: Bearer $TOKEN" \
  -d '{"namespace":"notes","query_text":"apple","top_k":2}' \
  127.0.0.1:7777 mindd.semantic.v1.Semantic/Search

# Revise a fact: "b" supersedes "a", so "a" is invalidated as of the new record.
grpcurl -plaintext -H "x-mindd-capability: Bearer $TOKEN" \
  -d '{"namespace":"notes","records":[
        {"id":"c","content":"how to debug a Go race","supersedes":["b"]}]}' \
  127.0.0.1:7777 mindd.semantic.v1.Semantic/Upsert

# Soft-delete every record tagged topic=food, in one bounded op.
grpcurl -plaintext -H "x-mindd-capability: Bearer $TOKEN" \
  -d '{"namespace":"notes","filter":{"topic":"food"},
       "action":"EXPIRE_ACTION_SOFT_DELETE","max_rows":100}' \
  127.0.0.1:7777 mindd.semantic.v1.Semantic/Expire
```

## Python example

```python
from mindd.semantic.v1 import semantic_pb2

resp = m.semantic.upsert("notes", [
    semantic_pb2.Record(id="a", content="apple pie recipe"),
])
print(resp.ids, resp.versions)   # ['a'] [1]

for hit in m.semantic.search("notes", query_text="apple", top_k=3):
    print(hit.record.id, hit.score)

# Revise "a" with optimistic concurrency, binding the new fact to the old one.
m.semantic.upsert("notes", [
    semantic_pb2.Record(id="b", content="apple crumble recipe",
                        supersedes=["a"], if_version=1),
])

# Soft delete, then recover it for audit.
m.semantic.delete("notes", "b")                     # tombstone (still stored)
m.semantic.search("notes", query_text="apple", include_invalidated=True)

# Read by id, and walk one document.
m.semantic.get("notes", "b", include_invalidated=True).record.content
for rec in m.semantic.scan("notes", doc_id="handbook"):
    print(rec.id, rec.chunk_index)

# Bulk-invalidate by filter (one bounded server-side op).
n = m.semantic.expire("notes", filter={"topic": "food"},
                      action=semantic_pb2.EXPIRE_ACTION_INVALIDATE, max_rows=100)
```

## Op names

| Op | Method |
|---|---|
| `semantic.upsert` | `Semantic/Upsert` |
| `semantic.search` | `Semantic/Search`, `Semantic/ListDerived` ([lineage](../concepts/lineage.md)) |
| `semantic.delete` | `Semantic/Delete` |
| `semantic.expire` | `Semantic/Expire` |
| `semantic.get` | `Semantic/Get`, `Semantic/MultiGet` |
| `semantic.scan` | `Semantic/Scan` |

## Notes

- Either `query_text` **or** `query_vector` may be set, never both;
  ambiguous combinations are rejected with `InvalidArgument`.
- `Search` returns cosine similarity in `[-1, 1]`, higher is more similar.
  Memory driver's normalisation may overshoot 1.0 by ~1e-6 due to float32
  precision; pgvector clamps server-side.
- Records can carry a pre-computed `vector` instead of `content`, useful
  when you embed offline and only use mindD for storage + search.
- `filter` is exact-match (AND of equalities); `predicates` adds ranges and
  set membership. `EQ`/`NEQ`/`IN` compare metadata values as strings;
  `GT`/`GTE`/`LT`/`LTE` compare **numerically**. The predicate value must
  parse as a number (else `InvalidArgument`), and a record whose stored value
  isn't numeric is simply skipped, never erroring the query. A predicate only
  matches when the key is present. `filter` and all `predicates` AND together
  and run as a pre-filter before the ANN ordering.
- `created_after` / `created_before` bound the record's `created_at`
  (exclusive on each side), applied as a pre-filter before ranking, for
  "recent" recall. **No recency scoring** is added: results are still ordered
  by similarity, and the agent re-ranks by the `created_at` already returned.
  Postgres backs the window with a btree index on `created_at`.
- `mode` opts into hybrid retrieval. **DENSE** (default) is vector-only and
  unchanged. **SPARSE** is lexical only (Postgres full-text `ts_rank`; the
  memory driver uses term overlap). **HYBRID** runs both lanes to
  `rerank_candidate_k` candidates each and fuses them with **Reciprocal Rank
  Fusion** (k=60): deterministic, no cross-encoder or learned reranker. SPARSE
  and HYBRID require `query_text`; HYBRID's `Hit.score` is the fused RRF score,
  not cosine. `rerank_candidate_k` is bounded by the policy `cap` effect. The
  sparse lane's language comes from the namespace's `text_search` config
  (default `simple`); Postgres backs it with a GIN index on the content's
  `tsvector`.
- Lifecycle timestamps and `supersedes`/`source` are **stored, not interpreted**:
  the sidecar never decides what supersedes what or resolves entities; the agent
  supplies the values (consistent with the block's non-goals).
- `ids_only=true` returns just each hit's `record.id` and `score`, skipping
  content/payload/vector/metadata (and the storage load / marshaling they cost);
  it overrides `include_payload`/`include_vector`. It's the **seed step** of
  agent-orchestrated hybrid recall: a semantic `Search` selects candidate ids,
  then the [Graph block](graph.md) expands them via `Neighbors`/`Traverse`. By
  convention a semantic record id and a graph node id denote the same entity, so
  the seed ids drop straight into a traversal. The sidecar does **no** traversal
  or orchestration itself.

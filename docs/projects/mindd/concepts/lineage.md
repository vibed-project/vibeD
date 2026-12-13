---
title: Lineage
sidebar_position: 7
---

# Lineage

A record can say what it was derived from, and you can ask the reverse
question: what came from this source?

```proto
// mindd.common.v1
message Ref {
  string block = 1;      // artifact | episodic | graph | kv | semantic
  string namespace = 2;
  string id = 3;         // record id, node id, artifact id, event id or key
  string version = 4;    // optional: record version, event cursor, artifact sha256
  string fragment = 5;   // optional locator: "page=3", "t=12.5-41.0", "row=118"
}
```

Semantic records, graph nodes and edges, episodic events and artifacts all
carry `repeated Ref derived_from`. Reverse lookup (`ListDerived`) exists for
semantic records and the graph; episodic events and artifacts store and return
their references, but you cannot yet ask which of them came from a source.

An event's references are fixed when it is appended; replaying an `Append` with
the same `dedup_key` returns the stored event with its original list. An
artifact's references are replaced when you `Put` the id again, so send them
again if they still hold. On the `s3` driver they live in the object's user
metadata, which S3 caps at 2 KiB for everything together; a list that would
not fit (about eleven references with UUID-sized ids) is refused with
`InvalidArgument` and nothing is stored. The other drivers have no such limit.

## What the sidecar does with a reference

It stores it and returns it, and does nothing else.

- It does not check that the target exists, or that the caller may read it.
- It does not follow it or cascade. Deleting a source leaves references to it
  in place, which is what an audit needs.
- A record keeps its references when it is invalidated or soft-deleted. A later
  upsert of the same id replaces the list, so send it again if it still holds.

A reference needs a known `block`, a `namespace` and an `id`. A record takes at
most 16. Several may name the same source with different fragments.

Because a reference is not checked, treat it as the writer's claim. Anyone who
can write to a namespace can name any source.

## Finding what came from a source

`Semantic/ListDerived` and `Graph/ListDerived` take a `Ref` and match its
`block`, `namespace` and `id`. `version` and `fragment` are ignored, so one
call covers every version and every part of a source.

A lookup searches **one namespace**, within the caller's tenant. To find
everything made from a source, ask each namespace that may hold derivatives.

Results come in pages: 100 by default, 1000 at most. Pass `next_page_token`
back as `page_token`, with the same request, until it is empty. Ids are in
ascending byte order. In the graph, `limit` covers nodes and edges together and
all matching nodes come before any matching edge. Pages are separate reads, so
records written between them may or may not appear.

`include_records` returns the records as well as their ids. Visibility follows
the block's other reads: live semantic records and currently valid edges by
default, with `as_of` and `include_invalidated`. Graph nodes have no validity
and are always listed.

`Semantic/ListDerived` needs the `semantic.search` op, and
`Graph/ListDerived` needs `graph.query`.

```python
from mindd.common.v1 import common_pb2

report = common_pb2.Ref(block="artifact", namespace="blobs", id=artifact_id)
page = m.semantic.list_derived("notes", report)
print(page.ids, page.next_page_token)
```

## Postgres

References live in a `derived_from jsonb` column with a GIN index, added at
startup. Building the index on a large table delays that start and blocks
writes to the table meanwhile. A page is cut from all matches, so each page of
a source with very many derivatives costs in proportion to that number.

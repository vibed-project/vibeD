---
title: Admin
sidebar_position: 7
---

# Admin

Read-only server introspection: which namespaces exist, how they're configured,
and their live item counts. Unlike the building blocks, `Admin` is
**cross-namespace**: it answers "what is this sidecar serving?" rather than
operating on one namespace's data. It's a prerequisite for backup and export
tooling, and for discovering contents without an external registry. It also
tells a caller [what its own token allows](#whoami).

## API

```proto
service Admin {
  rpc ListNamespaces(ListNamespacesRequest) returns (ListNamespacesResponse);
  rpc WhoAmI(WhoAmIRequest) returns (WhoAmIResponse);
}

message NamespaceInfo {
  string block = 1;      // kv | episodic | semantic | artifact | lease | graph
  string name = 2;
  string backend = 3;    // configured backend name
  string driver = 4;     // memory | postgres | fs | s3
  int64 item_count = 5;  // live count, when the driver reports one cheaply
  bool has_count = 6;    // false -> item_count is unavailable, ignore it
  EmbedderInfo embedder = 7;  // semantic namespaces only
}
```

- `ListNamespaces` returns every configured namespace (ordered by
  `(block, name)`) plus a `ServerInfo` with the server `version` and `commit`.
- `item_count` reuses each block registry's cheap per-namespace count, the same
  source that feeds the `mindd.namespace.items` gauge. Drivers with no cheap
  size (the `fs` and `s3` artifact drivers, and the shared-table Postgres
  blocks) report **`has_count = false`** rather than paying a `count(*)`; treat
  `item_count` as valid only when `has_count` is true.
- `embedder` (provider, model, dimensions) is populated for semantic namespaces
  only.

## WhoAmI

`WhoAmI` returns what the caller's own token allows, as the server verified it:
`tenant`, `agent`, `subject`, `issuer`, `token_id`, `expires_at`, `namespaces`,
`ops` and `key_prefixes` (one entry per namespace pattern, `*` when every
namespace is confined alike, none when the token is not confined). Two fields
describe the server:

- `tenant_isolation`: whether each tenant's data is kept apart.
- `features`: the token restrictions the server enforces at present:
  `key_prefixes`, and `strict_ops` while `auth.strict_ops` is on.

A server ignores a claim it does not know, so a confined token sent to a server
that predates `key_prefixes` is not confined there. Whatever mints restricted
tokens should check `features` first, and treat `Unimplemented` as a server
that enforces none of them.

It needs a valid token and nothing else: no op, and [policy
rules](../concepts/policy.md) do not apply to it, rate limits included.

```bash
$ mindctl whoami
tenant             acme
agent              drone
subject            run:42
issuer             mindd
expires            2026-12-15T11:00:00Z
namespaces         kv/*, lease/*
ops                kv.*, lease.*
key prefixes       * = run/42/
tenant isolation   false
server enforces    key_prefixes
```

In Python it is `m.admin.who_am_i()`, in TypeScript `m.admin.whoAmI()`.

## Authorization

`ListNamespaces` is gated on a single **cross-namespace** op, `admin.inspect`. It does
**not** check a per-namespace scope, so a token grants it purely through
`AllowedOps`:

```bash
mindctl token issue --tenant acme --agent ops \
  --ns 'kv/*' --ops admin.inspect --ttl 1h
```

(`--ns` is required by `mindctl` even though `Admin` ignores it.)

:::note Only a qualified grant reaches this service
`admin.inspect` needs `admin.inspect`, `admin.*` or `*`. A bare `inspect`,
meant for `lease.inspect`, does not reach it. Up to v0.3.0 it did, and so gave
cross-namespace introspection; check tokens minted with `--ops inspect` against
an older server. See [Security](../security.md).
:::

Note also that `admin.inspect` is not affected by
[tenant isolation](../concepts/tenant-isolation.md): it reports the server's
configuration, which is shared, not any tenant's data.

The service is optional in the server wiring: when it isn't registered the RPC
simply isn't served.

## Transport

`Admin` is **not** registered on the HTTP/JSON gateway. Use gRPC, an SDK, or
`mindctl ns ls`.

## CLI

```bash
mindctl ns ls
```

Prints `# mindd <version> (<commit>)` followed by a
`BLOCK NAME BACKEND DRIVER ITEMS` table. It reads `$MINDD_TOKEN` and
`$MINDD_ADDR`, and takes `--token`, `--addr` and `--tls`.

## gRPC example

```bash
grpcurl -plaintext -H "x-mindd-capability: Bearer $TOKEN" \
  -d '{}' 127.0.0.1:7777 mindd.admin.v1.Admin/ListNamespaces
```

## Python example

```python
resp = m.admin.list_namespaces()
print(resp.server.version, resp.server.commit)
for ns in resp.namespaces:
    count = ns.item_count if ns.has_count else "?"
    print(f"{ns.block}/{ns.name}  backend={ns.backend} ({ns.driver})  items={count}")
    if ns.embedder.provider:
        print(f"    embedder: {ns.embedder.provider} {ns.embedder.model} dim={ns.embedder.dimensions}")
```

## Op names

| Op | Method |
|---|---|
| `admin.inspect` | `Admin/ListNamespaces` |
| none | `Admin/WhoAmI` |

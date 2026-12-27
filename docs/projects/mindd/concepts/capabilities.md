---
title: Capability tokens
sidebar_position: 2
---

# Capability tokens

Every request to mindD carries a signed bearer token in the gRPC metadata key
`x-mindd-capability` (or the HTTP header of the same name). The token encodes
**who** is allowed to do **what**:

- `tenant`, the top-level isolation boundary. Required.
- `agent`, an informational id: the workload that calls.
- `sub`, optional: the principal the agent acts for, such as an end user
  (`user:alice`) or a run (`run:42`). It is the agent when the token has none.
  mindD reports it through `WhoAmI` and grants nothing by it.
- `namespaces`, a list of glob patterns (for example `kv/scratchpad`,
  `kv/tool-*`).
- `ops`, a list of permitted operations (`kv.put`, `episodic.append`, `*`).
- `key_prefixes`, optional: confines the token to keys under given prefixes
  inside its namespaces (see [Key-prefix scope](#key-prefix-scope)).
- `exp`, the expiration.
- `nbf`, optional: the token is refused before this time. PASETO tokens get one
  minute of allowance for clock skew, JWTs none.

Two signature formats are supported: **PASETO v4.public** (the default) and
**JWT** (HS256 or RS256). Both are pluggable behind a `TokenVerifier`
interface.

## Issuing a token

Use `mindctl` for development. In production the issuer is your IdP; mindD only
ever verifies, and never needs a private key.

```bash
mindctl token issue \
  --tenant acme --agent agent-1 \
  --ns 'kv/scratchpad,episodic/events' \
  --ops 'kv.get,kv.put,episodic.append,episodic.range' --ttl 1h
```

| Flag | Default | Meaning |
|---|---|---|
| `--tenant` | none, **required** | tenant the token acts as |
| `--ns` | none, **required** | comma-separated namespace glob patterns |
| `--agent` | empty | informational agent id |
| `--subject` | the agent | the principal the agent acts for, for example `user:alice` |
| `--ops` | `kv.get,kv.put,kv.delete,kv.scan` | comma-separated ops |
| `--issuer` | the built-in issuer | issuer name, when signing with the key of one configured in [`auth.issuers`](#token-issuers) |
| `--audience` | none | the `aud` claim: the service the token is for. See [Audience](#audience) |
| `--ttl` | `1h` | token lifetime |
| `--format` | `paseto` | `paseto` or `jwt` |
| `--secret-key-hex` | `$MINDD_PASETO_SECRET_HEX` | PASETO signing key |
| `--jwt-secret` | `$MINDD_JWT_SECRET` | JWT HS256 secret |
| `--jti` | empty | optional token id |
| `--key-prefix` | none | confine the token to keys under this prefix in every namespace; repeatable |
| `--key-prefix-for` | none | `'<ns-pattern>=<prefix>'`: confine it in the namespaces matching the pattern only; repeatable |

- `--ns` accepts comma-separated **glob** patterns. A trailing `*` matches any
  suffix: `kv/tool-*` covers `kv/tool-cache`, `kv/tool-results`, and so on.
  `*` alone matches every namespace.
- `--ops` accepts the dotted form (`kv.put`), a block wildcard (`kv.*`, every
  op in that block) or a verb-only form (`put`). `*` allows all ops. Quote
  wildcards so the shell does not expand them. These forms apply to tokens;
  [policy rules](./policy.md) do not accept block wildcards.

The default `--ops` is the four kv ops, which is what the SDK quickstarts need.
Up to v0.3.0 it was the verb-only `get,put,delete,scan`, which reaches those
verbs in every block. `mindctl` prints a warning whenever `--ops` holds a bare
verb.

:::warning Verb-only ops match across blocks
A bare verb such as `get` matches that verb in every block that has it,
including blocks added later. Mint fully-qualified ops (`kv.get`) or block
wildcards (`kv.*`) instead, and see [strict op matching](#strict-op-matching).
:::

## Token issuers

The keys under `auth.paseto` or `auth.jwt` belong to the built-in issuer, whose
tokens carry `iss: mindd` and may claim any tenant. Another system, such as an
orchestrator or an identity provider, can mint tokens with its own key once it
is listed:

```yaml
auth:
  paseto: { public_key_hex: "<your key>" }
  issuers:
    - name: hived-keeper
      paseto: { public_key_hexes: ["<keeper public key>"] }
      tenants: ["colony-*"]
      max_ttl: 1h
```

A token signed with that key is accepted only if:

- its `iss` is the issuer's `name`. A key speaks for the issuer it is listed
  under and no other, so two issuers cannot share one;
- its `tenant` matches `tenants`: exact names, a prefix with a trailing `*`, or
  `*` for any;
- its lifetime, `exp` minus `iat`, is at most `max_ttl`. Both claims are
  required.

Anything else is `Unauthenticated`. An issuer may use PASETO or JWT whatever
`auth.verifier` says. The limits cover tenant and lifetime only: within its
tenants, an issuer can grant every namespace and op. Set `tenants` narrowly, and
turn on [tenant isolation](./tenant-isolation.md) if issuers must not reach
each other's data.

Issuers reload on SIGHUP, so removing one ends its tokens at once. For tests,
`mindctl token issue --issuer hived-keeper --secret-key-hex <its key>` mints
as that issuer.

### Audience

An issuer that mints tokens for several services, such as hiveD's Keeper, puts
the service each token is for in its `aud` claim. Set `audience` and mindD
refuses a token minted for anything else, so a token a tool server received
cannot be replayed against mindD:

```yaml
auth:
  audience: mindd            # the built-in issuer's tokens
  issuers:
    - name: hived-keeper
      audience: mindd        # this issuer's tokens
      # ...
```

A token must then carry `aud` equal to the value, or a list that holds it;
without `aud`, or for another audience, it is `Unauthenticated`. Unset, which
is the default, `aud` is not looked at and every token works as before. Each
issuer has its own setting; `auth.audience` covers only the built-in one. It
reloads on SIGHUP. Turn it on once every issuer you trust sets `aud`.

## What a token allows

`Admin/WhoAmI` returns the verified claims of the token it is called with, and
the token restrictions the server enforces. Any valid token may call it; it
needs no op.

```bash
mindctl whoami
```

See [Admin](../blocks/admin.md#whoami).

## Strict op matching

```yaml
auth:
  strict_ops: true    # default false; reloaded on SIGHUP
```

With `strict_ops` on, the server rejects every token whose `--ops` holds a bare
verb, with `Unauthenticated`, whatever the call. Tokens that grant only dotted
ops, block wildcards or `*` are not affected. It is off by default so that
tokens minted with the old `mindctl` default keep working; the default turns on
at 1.0. Turn it on once your tokens are reissued.

## Key-prefix scope

A token can be confined to part of a namespace: one run, one session, one user.
An orchestrator then gives every agent invocation the same few namespaces and
a token that reaches only that invocation's own keys, without declaring a
namespace per run.

```bash
# every namespace the token reaches: only keys under run/42/
mindctl token issue --tenant acme --ns 'kv/*,lease/*' --ops 'kv.*,lease.*' \
  --key-prefix run/42/
# confined in kv/run-state, open in the other namespaces
mindctl token issue --tenant acme --ns 'kv/*' --ops 'kv.*' \
  --key-prefix-for 'kv/run-state=run/42/'
```

The claim `key_prefixes` takes two forms. A list, `["run/42/"]`, confines every
namespace. An object maps namespace patterns (the same patterns as
`namespaces`) to prefix lists:
`{"kv/run-state": ["run/42/"], "artifact/*": ["run-42."]}`. A namespace no
pattern matches is not confined; one that several match gets all their
prefixes. The claim only narrows: it never grants a namespace that
`namespaces` does not. Prefixes are plain string prefixes, so `session/a/`
also covers `session/a/run/42/`. Limits: 32 patterns, 16 prefixes each, 1 to
256 bytes each. A claim that is present but empty or malformed fails
verification; it is never read as "no confinement". Other issuers can write
the claim in either form.

What counts as the key, and what a confined token gets:

| Block | Key | Single-key calls | Listing |
|---|---|---|---|
| `kv` | the key | `Get`, `Put`, `Delete` outside the prefixes: `PermissionDenied`; `MultiGet` fails if any key is outside | `Scan` is clipped to the prefixes, in key order; `start_after` and `limit` work as before |
| `lease` | the lease key | `Acquire`, `Renew`, `Release`, `Inspect` outside: `PermissionDenied` | `List` returns the leases under the prefixes only |
| `artifact` | the artifact id | `Put`, `Get`, `Stat`, `Delete` outside: `PermissionDenied` | `List` returns the artifacts under the prefixes only, in id order |
| `episodic` | the event's `session_id` | `Append` to a session outside, or with no session: `PermissionDenied`; `supersedes` only tombstones events of permitted sessions | `Range` returns events of permitted sessions only, and `limit` counts only those; `Range` naming a `session_id` outside is `PermissionDenied`; `Tail` passes permitted sessions only |
| `graph` | node ids and edge ids; an edge is in scope only when its id **and both endpoints** are | `UpsertNodes`, `UpsertEdges` (id, `from`, `to`), `GetNode`, `DeleteNode`, `DeleteEdge` outside: `PermissionDenied`. `DeleteEdge` leaves an edge to an outside node alone (`existed: false`); `DeleteNode` is refused, even with `cascade`, while the node has an edge that is out of scope | `Neighbors` and `Traverse` (starting node must be in scope) neither return nor walk through anything out of scope, and their limits count only what is returned; `ListDerived` likewise |
| `semantic` | the record id | `Upsert` of an id outside, of a record without an id, or superseding an id outside; `Get`, `MultiGet`, `Delete` outside: `PermissionDenied` | `Search` (every mode), `Scan` and `ListDerived` see only records under the prefixes; `top_k` and `limit` are filled from those |

A listing that covers nothing the token may see is empty, not an error.
Artifact ids allow no `/`, so use another separator there (`run-42.`).

`Expire` in episodic and semantic selects by cursor, time, filter or document,
not by key, so it is refused for a token confined in that namespace. Run
retention with a token the claim does not confine there.

An `Append` whose `dedup_key` is already taken by an event of another session
is refused, and the stored event is not returned.

## Ops that need a qualified grant

A verb-only grant never matches the ops below, so a token minted with
`get,scan` before they existed does not gain them. Grant the dotted form, the
block wildcard or `*`.

| Op | Guards |
|---|---|
| `semantic.get` | `Semantic/Get` and `MultiGet`: reading records by id |
| `semantic.scan` | `Semantic/Scan`: enumerating a namespace |
| `admin.inspect` | `Admin/ListNamespaces`: introspection of every namespace (up to v0.3.0 a bare `inspect` reached it) |

Ops added in later releases follow the same rule.

## Op names

| Block | Ops |
|---|---|
| `kv` | `kv.get`, `kv.put`, `kv.delete`, `kv.scan` |
| `episodic` | `episodic.append`, `episodic.range`, `episodic.tail`, `episodic.expire` |
| `semantic` | `semantic.upsert`, `semantic.search`, `semantic.delete`, `semantic.expire`, `semantic.get`, `semantic.scan` |
| `artifact` | `artifact.put`, `artifact.get`, `artifact.stat`, `artifact.delete`, `artifact.list` |
| `lease` | `lease.acquire`, `lease.renew`, `lease.release`, `lease.inspect`, `lease.list` |
| `graph` | `graph.upsert`, `graph.get`, `graph.query`, `graph.delete` |
| `admin` | `admin.inspect` (cross-namespace; not tied to any `--ns` pattern) |

`ListDerived` uses an existing op in each block: `semantic.search` for
`Semantic/ListDerived` and `graph.query` for `Graph/ListDerived`.
`Admin/WhoAmI` needs no op.

## Authority chain

The auth interceptor enforces this on every request:

```
metadata -> verify signature -> decode scope -> namespace match? -> op match? -> expired?
```

Failures map to gRPC codes:

| Cause | Code |
|---|---|
| Header missing | `Unauthenticated` |
| Bad signature, malformed token | `Unauthenticated` |
| Token expired, or before its `nbf` | `Unauthenticated` |
| Namespace not covered by scope | `PermissionDenied` |
| Op not in scope | `PermissionDenied` |

The capability check happens **before** the per-block service is invoked, and
again inside each service before the driver is touched, which means an unscoped
peer never reaches storage even when a real backend would have served the
request. That second check is why the token's namespace pattern is the
boundary you can rely on most; unlike the policy engine, it applies uniformly
to unary and streaming RPCs.

## Key rotation

Both verifiers accept a list of trusted public keys, not just one. See
[Key rotation](../ops/key-rotation.md) for the overlap-window flow that never
drops in-flight RPCs.

```yaml
auth:
  verifier: paseto
  paseto:
    public_key_hexes:
      - "<new>"   # add the new key first
      - "<old>"   # keep the old one until tokens minted under it expire
```

`mindctl token gen-keypair` generates a fresh pair. Do not use the one in this
repository's examples: its private half is published with it. See
[Security](../security.md).

## Tenant isolation

The `tenant` claim only separates data physically when `tenant_isolation: true`
is set on the server. It defaults to `false`, in which case every tenant shares
one partition and only the namespace pattern separates them. See
[Tenant isolation](./tenant-isolation.md).

## mTLS adds a second factor

When the gRPC TCP listener runs with `client_ca_file` and
`require_client_cert`, peers must also present an X.509 cert chained to that
CA. Capability tokens still apply on top: mTLS authenticates the *peer*, the
token scopes *what they can do*. See
[Transport security](../ops/tls.md).

---
title: Security
sidebar_position: 4
---

# Security

mindD stores an agent's memory: cached tool results, conversation history,
embeddings, blobs and locks. A compromised sidecar therefore exposes everything
the agents around it have read or written. This page is the deployment
checklist, the list of weaknesses we already know about in v0.4.0, and how to
report one we do not.

## Turn on tenant isolation if you are multi-tenant

`tenant_isolation` defaults to `false`. With it off, every tenant shares one
physical partition of each namespace, and only the token's namespace pattern
separates them: two tenants holding tokens for `kv/scratchpad` read and write
the same data.

```yaml
tenant_isolation: true
```

Set it to `true` for any deployment serving more than one trust domain, and set
it **before** the first write. Enabling it later changes where data is
addressed, so anything written under the un-prefixed namespace stops being
visible to tenant-scoped reads. See
[Tenant isolation](./concepts/tenant-isolation.md).

mindD checks this at startup. When `tenant_isolation` is off and `auth.issuers`
trusts tokens for more than one tenant (an issuer whose `tenants` holds a
pattern such as `"*"` or `acme-*`, or issuers that between them name two
tenants), it logs a warning. With `tenant_isolation_required: true` it refuses
to start instead. The built-in issuer can sign a token for any tenant, which no
config shows, so mindD also logs a warning, once, when a token for a second
tenant arrives while isolation is off.

```yaml
tenant_isolation_required: true   # refuse to start a shared config without isolation
```

## Generate your own signing keypair

:::danger The keypair in the examples is public
The PASETO keypair used throughout this repository is a **development key whose
private half is published alongside it**. It appears in `configs/example.yaml`,
`configs/compose.yaml`, `docker-compose.yml`, the repository `README.md`, this
site's [Quickstart](./quickstart.md) and `examples/README.md`.

Anyone who has read the repository can mint a valid token for any tenant, any
namespace and any op against a server that trusts it. Treat it as if it were
printed on the front page of the project.
:::

Before any deployment that is not a laptop, mint your own:

```bash
mindctl token gen-keypair
```

Put the **public** half in `auth.paseto.public_key_hex` (or
`public_key_hexes`), and keep the private half wherever your token issuer
lives, outside the cluster that runs mindD. mindD only ever verifies; it never
needs the private key.

The Helm chart ships **no** default key. It fails at template time if
`config.auth.paseto.public_key_hex` is unset, and fails again if it is set to
the published development key, so a `helm install` cannot accidentally trust
it. See [Helm](./deploy/helm.md).

## Scope tokens narrowly

Mint tokens with fully-qualified ops (`kv.get`, `kv.put`) or a block wildcard
(`kv.*`) rather than bare verbs. A bare verb such as `get` matches that verb in
every block that has it, including blocks added later. Ops added since v0.2.0
(`semantic.get`, `semantic.scan`) and the cross-namespace `admin.inspect` are
never matched by a bare verb, and `mindctl token issue` warns when it mints
one.

Set `auth.strict_ops: true` to reject every token that carries a bare verb. It
is off by default so that existing tokens keep working; the default turns on at
1.0. See [Capability tokens](./concepts/capabilities.md#strict-op-matching).

`--ops '*'`, which every example on this site uses for convenience, is a
development shortcut, not a production scope.

When an issuer mints tokens for several services, set `audience` on it (and
`auth.audience` for the built-in issuer) so mindD refuses tokens meant for
another service. See [Audience](./concepts/capabilities.md#audience).

Namespace patterns are enforced on **every** RPC inside each service, before
the driver is touched, so the token's `--ns` pattern is the boundary you can
rely on most. See [Capability tokens](./concepts/capabilities.md).

Below the namespace, `key_prefixes` confines a token to one run's or one
user's keys, so a leaked token cannot read a sibling's state. Every block
enforces it. See
[Key-prefix scope](./concepts/capabilities.md#key-prefix-scope).

## Do not expose the sidecar

mindD is designed to run as a co-process next to its agents, on loopback or a
unix domain socket.

:::warning gRPC reflection is unauthenticated
The gRPC reflection service is on by default and is exempt from the auth
interceptor, so a reachable sidecar reveals its full schema to anonymous
callers. Set `server.grpc.reflection: false` on a shared deployment.
:::

- Bind the gRPC listener to loopback, a UDS, or a private network.
- Turn on TLS or mTLS on the gRPC TCP listener and on the HTTP/JSON gateway
  (`server.http.tls`) when either crosses a host boundary. Without it, tokens
  cross the network in clear text. See [TLS and mTLS](./ops/tls.md).
- On a platform with SPIRE, `server.spiffe` serves both over mTLS with
  X.509-SVIDs and admits only the SPIFFE IDs you list. An SVID names the calling
  service; data calls still need a capability token. See
  [SPIFFE workload identity](./ops/spiffe.md).
- Callers that must not hold an SVID, such as hiveD Cells, get their own port
  with `server.spiffe.token_only`: TLS without a client certificate, a
  capability token on every call, and no admin access by SVID. Keep that port
  apart from the mTLS one with a NetworkPolicy or firewall. See
  [Callers without an SVID](./ops/spiffe.md#callers-without-an-svid).

:::warning Plain HTTP across hosts
Both listeners are plaintext by default. Do not reach either from another host
without TLS, here or at a proxy in front.
:::

## Encrypt values at rest when the substrate is not trusted

[Encryption at rest](./concepts/encryption-at-rest.md) is opt-in per namespace
and covers `kv` and `episodic` payloads with AES-256-GCM. It protects against
offline access to the substrate: dumps, backups, snapshots, disks, and a
database account that can read rows but not the sidecar's environment.

It does **not** protect against anyone holding a valid capability token, or
against an attacker who has the sidecar's process environment, since that is
where the keys are.

## Rotate signing keys without downtime

Both the PASETO and the JWT (RS256) verifiers accept a list of trusted keys,
and the list is hot-reloadable on `SIGHUP`. Add the new key, switch the issuer,
wait out the longest live token TTL, then drop the old key. On a suspected
compromise, skip the overlap and remove the old key in one `SIGHUP`. See
[Key rotation](./ops/key-rotation.md).

## Fixed since v0.3.0

v0.4.0 fixes three ways a token or a policy reached further than it should.
Policy rules that match on `namespace` now apply to artifact uploads; up to
v0.3.0 they never matched one. PASETO tokens are refused before their `nbf`.
A bare `inspect` grant no longer reaches `admin.inspect`. It also updates
`golang.org/x/net` for GO-2026-7051. Read the **Upgrading from 0.3.0**
section of
[CHANGELOG.md](https://github.com/vibed-project/mindD/blob/main/CHANGELOG.md)
before you upgrade: rules and tokens that did nothing before now take effect.

## Fixed since v0.2.0

v0.3.0 updates gRPC, `golang.org/x/net`, `golang.org/x/text` and
OpenTelemetry to fix vulnerabilities the server reaches, including a request
that could panic it and HTTP/2 frames that could exhaust its memory. Upgrade.
The **Security** section of
[CHANGELOG.md](https://github.com/vibed-project/mindD/blob/main/CHANGELOG.md)
lists them.

## Fixed since v0.1.0

v0.2.0 fixes security problems in v0.1.0, so upgrade. Namespace-scoped policy
rules and `cap` rules now apply to streaming RPCs, which they did not before.
The **Security** and **Upgrading from 0.1.0** sections of
[CHANGELOG.md](https://github.com/vibed-project/mindD/blob/main/CHANGELOG.md)
list every fix and what to check before upgrading.

## Known limitations in v0.4.0

These are the weaknesses we have found and documented.

| Limitation | Impact | What to do instead |
|---|---|---|
| Capability ops still match on the bare verb for the ops that predate v0.2.0. | A token minted with `--ops get` can read in every block that has `get`. | Mint fully-qualified ops or block wildcards, and set `auth.strict_ops: true`. |
| `tenant_isolation` defaults to `false`. | Every tenant shares one physical store; only the namespace pattern separates them. mindD warns at startup when `auth.issuers` trusts several tenants. | Set `tenant_isolation: true` from the start of a multi-tenant deployment, and `tenant_isolation_required: true` to refuse to start without it. |
| Leases compare an application-clock expiry against the database clock. | Skew between the two can expire or extend a lease. | Keep NTP running on both, and renew comfortably ahead of `expires_at`. |
| Expired leases are never reclaimed from storage. | Rows accumulate in the `leases` table. Correctness is unaffected: expired leases are not honoured. | Prune out of band if the table grows. |
| The check against two semantic namespaces sharing a Postgres table compares connection strings. | Two different strings for one database, or a second server on it, are not checked. | Keep table names distinct yourself. See [Semantic](./blocks/semantic.md). |
| The gRPC reflection service is on by default and is exempt from auth. | An exposed sidecar reveals its schema to anonymous callers. | Set `server.grpc.reflection: false`, and do not expose the sidecar. |
| Access logs and spans name the caller: `tenant`, `agent`, `subject`, `token_id` and `issuer`. | If your tokens name people, logs and traces hold personal data. | Limit who can read them and how long they are kept, or mint tokens whose agent and subject do not name people. See [Observability](./ops/observability.md#logs). |

## Supported versions

mindD is experimental and pre-1.0. Proto shapes under `proto/mindd/*/v1` may
still change between minor versions. Security fixes land on `main` and ship in
the next tagged release; there are no backports to earlier tags.

| Version | Supported |
|---------|-----------|
| `main` | yes |
| `v0.4.x` (latest tag) | yes |
| Older tags | no |

## Reporting a vulnerability

**Please do not open a public GitHub issue for a security vulnerability.**

Report privately through
[GitHub Security Advisories](https://github.com/vibed-project/mindD/security/advisories/new)
("Report a vulnerability"). That is the only private channel the maintainers
monitor. If you cannot use it, open a public issue saying only that you have a
security report and asking for a private contact, with no details and no
reproduction steps, and a maintainer will follow up.

Please include, where you can:

- A description of the issue and the impact you believe it has.
- The affected component: a block (`kv`, `episodic`, `semantic`, `artifact`,
  `lease`, `graph`), a driver (`memory`, `postgres`, `fs`, `s3`), or the auth,
  policy or server layer.
- Steps to reproduce, or a proof of concept.
- The version or commit you tested against, and the relevant configuration.

### In scope

- Authentication or capability bypass, including token forgery and scope
  escalation.
- Cross-tenant or cross-namespace data access.
- Path or key traversal in any storage driver.
- Flaws in the encryption-at-rest envelope: key handling, nonce reuse, AEAD
  misuse.
- Remote crashes or unbounded resource consumption reachable by an
  authenticated caller.

Reports matching the **Known limitations** above are still welcome, especially
with a sharper exploit than we expect, but they will not be treated as new
findings.

The full policy lives in
[SECURITY.md](https://github.com/vibed-project/mindD/blob/main/SECURITY.md).

---
title: SPIFFE workload identity
sidebar_position: 1.5
---

# SPIFFE workload identity (optional)

:::note Since v0.4.0
`server.spiffe` and `server.spiffe.token_only` are in mindD v0.4.0 and later.
:::

On a platform that runs [SPIRE](https://spiffe.io/docs/latest/spire-about/)
or another SPIFFE implementation, mindD can prove who it is, and check who
calls it, with X.509-SVIDs instead of certificate files. It is off by default;
without `server.spiffe` nothing on this page applies and mindD runs as before.

With it, mindD:

- takes its X.509-SVID and trust bundle from the SPIFFE Workload API, and
  serves the next connection with a rotated SVID as soon as the Workload API
  delivers it, without a restart;
- serves the gRPC TCP listener and the HTTP/JSON gateway over mTLS, and refuses
  in the handshake any peer without an SVID from the trust domain whose SPIFFE
  ID is not in `allowed_peers`;
- lets the SPIFFE IDs in `admins` call the Admin service (`admin.inspect`)
  without a token.

:::warning An SVID is not a capability
An SVID says which **service** is calling, not for which tenant, namespace or
Run. Every data call still needs a [capability token](../concepts/capabilities.md),
and the token alone decides what it may do. A call that sends a token is decided
by the token even from an admin SVID.
:::

## Config

```yaml
server:
  grpc:
    tcp: "0.0.0.0:7777"
  http:
    addr: "0.0.0.0:8080"
  spiffe:
    trust_domain: example.org
    socket: unix:///run/spire/agent/public/api.sock   # empty: SPIFFE_ENDPOINT_SOCKET
    allowed_peers:
      - spiffe://example.org/hived/*/keeper
      - spiffe://example.org/mindd-context/*
    admins:
      - spiffe://example.org/ops/mindctl
```

| Key | Meaning |
|---|---|
| `trust_domain` | Required. Peers must hold an SVID from this trust domain. |
| `socket` | The Workload API address. Empty uses `SPIFFE_ENDPOINT_SOCKET`. |
| `allowed_peers` | Required. SPIFFE IDs that may connect. `*` matches one path segment (`spiffe://example.org/hived/*/keeper` matches every hive's Keeper). |
| `admins` | SPIFFE IDs, in the same form, that may call `Admin/ListNamespaces` without a token. Each must also be in `allowed_peers` to connect at all. |

`server.spiffe` replaces `server.grpc.tls` and `server.http.tls`; setting both
is a startup error. mindD waits up to 30 seconds at startup for its first SVID
and does not start without one. The `listening` log lines report
`"security":"spiffe-mtls"`, and a `spiffe workload identity` line names mindD's
own SPIFFE ID. Changing `server.spiffe` needs a restart.

The UDS listener stays plaintext and token-only, as without SPIFFE: its
callers have no SVID, and filesystem permissions guard it. The HTTP/JSON
gateway reaches the gRPC server in process, so it needs no SVID of its own.

A caller over the network without an SVID is refused on both TCP listeners.
For those callers, open the [token-only listener](#callers-without-an-svid).

## The context plane

`mindd-context` and `mindd-ingest` connect to a mindD that serves with SPIFFE
by presenting their own SVID:

```yaml
mindd:
  addr: "dns:///mindd:7777"
  tls:
    spiffe:
      socket: unix:///run/spire/agent/public/api.sock   # empty: SPIFFE_ENDPOINT_SOCKET
      server_id: spiffe://example.org/mindd/prod       # the ID mindD must present
```

Put their SPIFFE IDs in mindD's `allowed_peers`. Their own listeners, which
agents call, keep `listen.tls`.

## Callers without an SVID

Some callers cannot hold an SVID. A hiveD Cell is one: an agent's code runs in
it, and code that can read an SVID can act as the service it names, so a Cell
never gets one (vibeD ADR-0003). It calls mindD with the capability token its
Run was given. `server.spiffe.token_only` (off by default) opens a second gRPC
listener, a second HTTP/JSON gateway, or both, for such callers:

```yaml
server:
  grpc:
    tcp: "0.0.0.0:7777"          # mTLS: services with an SVID
  http:
    addr: "0.0.0.0:8080"         # mTLS gateway
  spiffe:
    trust_domain: example.org
    allowed_peers:
      - spiffe://example.org/hived/*/keeper
      - spiffe://example.org/mindd-context/*
    admins:
      - spiffe://example.org/ops/mindctl
    token_only:
      grpc_tcp: "0.0.0.0:7778"   # TLS, no client certificate: hiveD Cells
      http_addr: "0.0.0.0:8081"  # optional: the same for HTTP/JSON
      # tls:                     # optional: serve these files, not the SVID
      #   cert_file: /etc/mindd/token-tls/tls.crt
      #   key_file:  /etc/mindd/token-tls/tls.key
auth:
  audience: mindd
  issuers:
    - name: hived-keeper
      paseto: { public_key_hexes: ["<the Keeper's mindD token key>"] }
      tenants: ["colony-*"]
      max_ttl: 1h
      audience: mindd
```

| Key | Meaning |
|---|---|
| `token_only.grpc_tcp` | Address of the token-only gRPC listener. Empty: none. |
| `token_only.http_addr` | Address of the token-only HTTP/JSON gateway. Empty: none. One of the two is required. |
| `token_only.tls` | `cert_file` and `key_file` to serve on both, reread when they change. Unset: mindD serves its X.509-SVID, rotating as on the mTLS listeners. `client_ca_file` and `require_client_cert` are refused. |

On the token-only listeners:

- mindD serves TLS 1.3 and asks for no client certificate. A plaintext client
  is refused in the handshake.
- Every call needs a capability token, and the token alone decides what it may
  do, as on every other listener. `auth.audience` and `issuers[].audience`
  apply, so a token minted for another service is refused.
- An SVID gives nothing: the listener does not ask for one, so `admins` never
  applies there. An Admin call needs a token with `admin.inspect`.
- The access log line of each call has `"listener":"token-only-grpc"` or
  `"listener":"token-only-http"`. Lines from the other listeners have no
  `listener` field, as before. The `listening` log lines report
  `"purpose":"token-only"` and `"security":"tls-token-only"`.

The mTLS listeners do not change: they still refuse in the handshake every
peer without an SVID in `allowed_peers`. Each address must differ from
`server.grpc.tcp`, `server.http.addr` and the other one. Without `token_only`
mindD opens no other listener and behaves as before.

**Which certificate.** A caller has to verify the certificate it is served.
With the SVID, a caller checks it against the trust bundle and mindD's SPIFFE
ID; most HTTP and gRPC clients check a DNS name instead, which an SVID has
only if its registration entry lists one. If your callers expect a DNS name,
set `token_only.tls` to a certificate for the name they dial, for example one
from cert-manager.

**Why a separate port.** With a second port, the guarantee of the mTLS port
stays "every peer has an allowed SVID", and you can firewall the two apart: a
NetworkPolicy lets Cells reach only the token-only port, and only your
services reach the mTLS port.

### hiveD

This needs hiveD v0.5.0 or later; older releases mint no `aud` or
`key_prefixes` and cannot reach a token-only port. Put hiveD's Keeper in
`allowed_peers`, as above, and point the Cells at the token-only port:
hiveD's mindD endpoint for Cells is `https://<mindd-host>:7778`. The Keeper mints each Run a token with
`aud: mindd` and `key_prefixes`, as issuer `hived-keeper`. Let Cells reach only
the token-only port, for example in Kubernetes:

```yaml
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata: { name: mindd, namespace: mindd }
spec:
  podSelector: { matchLabels: { app.kubernetes.io/name: mindd } }
  ingress:
    - from: [{ namespaceSelector: { matchLabels: { hived.io/cells: "true" } } }]
      ports: [{ port: 7778 }]
    - from: [{ namespaceSelector: { matchLabels: { kubernetes.io/metadata.name: hived } } }]
      ports: [{ port: 7777 }]
```

The labels are examples; use the ones of your cluster. The Helm chart's
Service does not expose the token-only ports yet; add a Service for them.

## Suggested IDs

From vibeD ADR-0003: `spiffe://<trust-domain>/mindd/<instance>` for mindD,
`spiffe://<trust-domain>/hived/<hive>/keeper` for a hive's Keeper. SPIFFE
identifies services, not Cells or sandboxes: an agent's code keeps using its
Run's capability token, on the [token-only listener](#callers-without-an-svid),
and the services that act for it present their SVIDs.

## What it does not do

- JWT-SVIDs are not accepted as tokens. mindD's tokens are capabilities; a
  JWT-SVID names a service, not a scope.
- Federation: peers from other trust domains are refused.
- No authorization service is called: the allowlist is local configuration.

## In Kubernetes

Mount the SPIRE agent's socket (or the SPIFFE CSI driver's volume) with the
chart's `extraVolumes` and `extraVolumeMounts`, and point `server.spiffe.socket`
at it.

---
sidebar_position: 6
---

# Egress Control

By default a sandbox can reach the public internet (the NetworkPolicy only blocks cluster-internal addresses). For enterprise data-governance you usually want the opposite: a sandbox should reach **only** the hosts its app explicitly needs. vibeD's egress control enforces a **per-app hostname allow-list** that untrusted code cannot bypass.

## How it works

```
sandbox --HTTPS_PROXY--> [Squid egress proxy] --asks--> [vibed-egress-authz]
                              │  allow → dst host          (src podIP → VibedApp → allowedHosts?)
                              │  deny  → 403 (logged)
NetworkPolicy: a sandbox may egress ONLY to the proxy; there is no direct internet path.
```

- The sandbox NetworkPolicy permits egress **only to the egress proxy** (port 3128) plus DNS. The broad `0.0.0.0/0` rule is removed, so raw sockets and non-HTTP traffic simply can't leave.
- Sandboxes get `HTTP(S)_PROXY` pointed at the proxy, so their HTTP libraries route through it.
- For every connection, the proxy asks **`vibed-egress-authz`**, which maps the source pod IP → the owning `VibedApp` → its `egress.allowedHosts`, and allows or denies (default-deny). vibeD's **system hosts** (e.g. the S3 source store endpoint) are always allowed so the agent can still pull source. Denials are logged.

:::note Metadata / DNS-rebinding protection
The allow-list authorizes a **hostname**, but the decision to connect is also enforced on the **resolved IP**, so an allow-listed domain whose DNS answers `169.254.169.254` (the cloud metadata endpoint) or a link-local/loopback address is still refused. The same goes for metadata hosts outside link-local (Alibaba Cloud's `100.100.100.200`, AWS's `fd00:ec2::254`) and for a forbidden IPv4 address reached through an IPv6 address that embeds it (NAT64 `64:ff9b::/96`, IPv4-compatible `::/96`, 6to4 `2002::/16`). `vibed-egress-authz` rejects a host that resolves to a metadata/link-local range, and Squid additionally denies these ranges by the IP it actually connects to. In the production posture (`storage.tarball.backend: s3`, external object store) Squid also denies RFC1918 / IPv6-ULA ranges and CGNAT space (`100.64.0.0/10`), since there's no legitimate in-cluster egress target. With the in-cluster `served` source store those private ranges stay reachable so source injection keeps working.
:::

## Declaring an app's allowed hosts

Per app, via the deploy metadata or the MCP tool:

```jsonc
// POST /v1/deploy  metadata
{ "name": "my-app", "egress": { "allowed_hosts": ["api.openai.com", "*.internal.example.com"] } }
```

```jsonc
// deploy_artifact (MCP)
{ "name": "my-app", "files": { ... }, "allowed_hosts": ["api.openai.com"] }
```

This lands on `VibedApp.spec.egress.allowedHosts`. Matching is case- and port-insensitive; `*.example.com` matches any subdomain (`a.example.com`, `a.b.example.com`) but **not** the apex `example.com`. **Omitting the list = no external egress** (default-deny).

[Jobs](../concepts/jobs.md#network-access) use the same proxy and the same matching, with `egress.allowed_hosts` on `POST /v1/jobs`.

## Enabling it

Egress control is off by default. Turn it on alongside vibeD's own sandbox NetworkPolicy:

```yaml
runtime:
  sandboxNetworkPolicy: Unmanaged   # vibeD owns the policy
networkPolicy:
  enabled: true                     # the locked-down sandbox policy
egressControl:
  enabled: true
  systemHosts:                      # always reachable (don't lock yourself out of the source store)
    - s3.us-east-1.amazonaws.com
```

This deploys the Squid proxy + `vibed-egress-authz`, rewrites the sandbox NetworkPolicy to proxy-only egress, and injects the proxy env into sandboxes.

:::tip Source store
With egress control on, the agent pulls source **through the proxy** too, so your `storage.tarball.s3` endpoint host must be in `egressControl.systemHosts`, or source injection will be denied.
:::

## Proxy engine: Squid or Envoy

`egressControl.engine` picks the proxy. Both serve the same contract (`HTTP(S)_PROXY` on port 3128, the same allow-lists, the same system hosts, default-deny), so sandboxes, the NetworkPolicy and your apps don't change.

```yaml
egressControl:
  enabled: true
  engine: envoy        # default: squid
```

| | `squid` (default) | `envoy` |
|---|---|---|
| Decision | Squid asks `vibed-egress-authz` over HTTP (`external_acl`) | Envoy asks `vibed-egress-authz` over gRPC (`ext_authz`) |
| Where it connects | Squid resolves DNS itself, then checks the IP against its `dst` ACLs | `vibed-egress-authz` resolves the host, drops forbidden addresses, and returns one vetted IP. Envoy connects to **exactly that IP** and never does its own lookup, so a DNS rebind between the check and the connection can't redirect it. |
| Ports | `Safe_ports` 80/443 (+ the served-store port), CONNECT only to 443 | Same rules, enforced by `vibed-egress-authz` |
| Private ranges | Denied by `dst` ACL in the production posture | Same switch (`--deny-private` when `storage.tarball.backend` isn't `served`) |
| Authz unreachable | Request denied | Request denied (`failure_mode_allow: false`) |
| Image | `vibed-egress-proxy` (Squid + helper) | Upstream `envoyproxy/envoy` distroless, pinned by digest, no shell |
| Configuration | `squid.conf` in a ConfigMap | A small bootstrap; the listener, routes and clusters come from `vibed-egress-authz` over xDS. Until Envoy has them it has no listener, so nothing gets out. |

A denied request gets a `403` with a JSON body naming the reason, for example `{"error":"egress_denied","reason":"host_not_allowed"}`. The other reasons are `port_not_allowed`, `resolves_to_blocked_range`, `resolve_failed` and `bad_authority`.

Envoy is the base for upcoming egress features (injecting credentials for declared hosts so apps never hold the secret). Squid stays available for at least one more minor release; the default switches once Envoy has run in production.

## Egress credentials (alpha)

With the Envoy engine, the gateway can add a secret to an app's HTTPS requests to a specific host, so **the app never holds it**: not in its environment, its files, or a snapshot. The app (or the agent writing it) only names the secret; the operator decides which secrets can be named.

### Turn it on

```yaml
egressControl:
  enabled: true
  engine: envoy
  credentials:
    enabled: true
    # Which references apps may use. Empty refuses every credential.
    allowedRefs:
      - "file:/etc/vibed/egress-secrets/"
    # Optional: a Secret in the release namespace, mounted into
    # vibed-egress-authz at /etc/vibed/egress-secrets (one file per key).
    secretName: egress-credentials
```

```bash
kubectl create secret generic egress-credentials -n vibed-system \
  --from-literal=openai="$OPENAI_API_KEY"
```

References are resolved by `vibed-egress-authz` through vibeD's secret schemes. The core build has `file:` and `env:` (of the authz pod); builds with more schemes registered (for example a Vault or OpenBao scheme) can use those. A value without a registered scheme is **never** treated as a literal secret.

### Declare it on a deploy

```jsonc
// POST /v1/deploy  metadata
{
  "name": "my-app",
  "egress": {
    "allowed_hosts": ["api.openai.com"],
    "credentials": [{
      "name": "openai",
      "host": "api.openai.com",           // exact host, must also be in allowed_hosts
      "header": "Authorization",
      "format": "Bearer {{value}}",       // empty = the bare secret
      "value_from": "file:/etc/vibed/egress-secrets/openai",
      "placeholder_env": "OPENAI_API_KEY" // optional
    }]
  }
}
```

The MCP `deploy_artifact` tool takes the same list as `credentials`. On the `VibedApp` it is `spec.egress.credentials` (camelCase fields).

### What happens

- **Only declared hosts, only for the declaring app.** When this app opens an HTTPS tunnel to `api.openai.com:443`, the gateway terminates TLS with a certificate for `api.openai.com` from the cluster's **egress CA**, checks the decrypted request again (the `Host` must be `api.openai.com`, else `421`), **sets the declared header to the real value** (whatever the app sent in it is replaced), and opens its own TLS connection to the real server, verified against the system roots for exactly that name. Every other host, and every other app's traffic to `api.openai.com`, stays a blind tunnel the gateway can't read. Plain HTTP never gets credentials.
- **The placeholder.** With `placeholder_env`, the app's process gets that variable set to `vibed-egress-credential-<name>`, which is not a secret. It exists for client libraries that refuse to start without an API key. It overrides a same-named variable from `env`.
- **Checked twice.** The deploy API rejects a credential whose reference doesn't match `allowedRefs` (or uses `..`, a literal, or an unknown scheme), whose host isn't exactly allow-listed, or whose header is one the gateway must own (`Host`, framing and hop-by-hop headers, `x-vibed-*`, `x-envoy-*`). The gateway re-checks all of this on every request, because a `VibedApp` can also be written directly.
- **Fail closed.** If a declared credential can't be supplied (reference not allowed, secret missing, or a value that would break the header), the request is refused with `403 {"error":"egress_denied","reason":"credential_unavailable"}` instead of being sent without it.
- **Rotation.** Values are resolved at request time and cached for 60 seconds, so a rotated secret takes effect within a minute without redeploying.
- **Audit.** Every use logs one event from `vibed-egress-authz` with `audit=egress_credential`, the app, host, credential name, header and outcome (`injected`, `refused`, `unavailable`). Never the value.

### The egress CA and sandbox trust

`vibed-egress-authz` creates the CA once in the Secret `<release>-egress-ca` (ECDSA P-256, can't sign sub-CAs). To use your own, create a `kubernetes.io/tls` Secret with that name before installing. Leaf certificates are minted in memory per declared host, valid for 24 hours, and renewed at half life.

Warm-pool sandboxes mount the public certificate from the ConfigMap `<release>-egress-ca` and get `SSL_CERT_FILE`, `REQUESTS_CA_BUNDLE` and `CURL_CA_BUNDLE` (system roots plus the egress CA) and `NODE_EXTRA_CA_CERTS` (the egress CA alone). Sandboxes are pre-booted before anyone knows which app they'll serve, so every sandbox trusts the CA, but the gateway only ever presents a certificate from it to an app that declared that host.

:::caution What this means for your threat model
For declared hosts the gateway sees the request in clear text and `vibed-egress-authz` reads the secrets, so both (and the CA key) are as sensitive as the secrets themselves. `allowedRefs` applies to every app equally: use one Secret (or one reference prefix) per trust domain. With credentials enabled the chart adds a NetworkPolicy so only gateway pods can reach `vibed-egress-authz`. Clients that pin certificates, or ignore the CA environment variables above, can't use credentials for that host: their TLS handshake to the gateway fails.
:::

:::caution Non-HTTP egress
The proxy speaks HTTP/HTTPS (CONNECT) only, and the NetworkPolicy blocks everything else, so a sandbox can't open arbitrary raw TCP/UDP connections at all. That's intentional for web apps; workloads needing other protocols aren't supported under egress control.
:::

## Observing denials

`vibed-egress-authz` logs each denied connection (`egress denied src=… host=…`), and Squid's access log records allow/deny per request. These feed the deploy/egress **audit trail** (a later governance milestone).

To debug the Squid engine's authz helper, set `egressControl.debug: true`: the helper then logs every raw request line Squid sends it, and how it parsed it, to the `squid` container's stderr. That is the source pod IP and destination host of every sandbox connection, so it is off by default; turn it off again once you're done.

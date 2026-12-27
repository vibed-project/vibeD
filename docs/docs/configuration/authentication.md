---
sidebar_position: 4
---

# Authentication & HTTPS

vibeD protects its MCP and API endpoints with bearer token authentication, using the official MCP SDK auth middleware. This ensures MCP clients like Claude Desktop, Cursor, and others can securely connect to your vibeD instance.

## Why Authenticate?

MCP clients do not trust unsecured tool servers. Without authentication:

- Any process on the network could invoke deployment tools
- Built artifacts and source code could be exposed
- There is no audit trail of who deployed what

With auth disabled, **every request is treated as admin**. To stop that being exposed by accident, vibeD **refuses to start** when auth is disabled *and* the server binds a non-loopback address, unless you explicitly acknowledge it with `auth.devInsecure: true`. Use that only for local dev or a network-isolated in-cluster listener; the Helm chart's no-auth path sets it for you. The right move for anything reachable by others is to enable auth.

## Quick Start

The fastest way to enable auth is via a single environment variable:

```bash
export VIBED_AUTH_API_KEY="vibed_sk_your_secret_key_here"
./vibed --config vibed.yaml --transport http
```

This automatically enables API key authentication. MCP clients then connect with:

```
Authorization: Bearer vibed_sk_your_secret_key_here
```

## Authentication Modes

### API Key Mode (Default)

Simple bearer tokens validated against a configured list. Best for single-user setups, CI/CD pipelines, and development.

```yaml
auth:
  enabled: true
  mode: "apikey"
  apiKeys:
    - key: "env:VIBED_API_KEY"      # Resolved from environment variable
      name: "default"
    - key: "vibed_sk_ci_deploy_key"  # Literal value
      name: "ci-pipeline"
      scopes: ["deploy"]
```

**Key features:**

- Keys can be literal values or resolved from environment variables using the `env:` prefix
- Keys also support `file:/path/to/token` to read tokens from files
- Each key has a human-readable `name`; the owning user identity (UserID) is `apikey-<name>`, and a user record is auto-provisioned under that ID on first authentication
- Optional `scopes` restrict what the key can do (empty = unrestricted)
- A key's `role` (default `user`) applies only to requests that authenticate with that key. It is never granted by matching the user ID alone, so an OIDC subject or a proxy-forwarded user whose ID happens to be `apikey-<name>` does not inherit it. (In `oauth` mode the configured keys are proxy secrets, their `role` is not applied to forwarded users, and a forwarded user ID starting with `apikey-` is rejected; see [OAuth Proxy Mode](#oauth-proxy-mode).)
- Constant-time comparison prevents timing attacks
- **Suspension is enforced:** setting a key's user record `status: suspended` revokes access (401). The change propagates within at most [`auth.identityCacheTTL`](config-reference.md#auth) (default 30s) on a warm cache, or immediately when the TTL is `0`. A role change is reflected on the same bound.

:::note Static keys are resolved once at startup
Static API-key secrets (literal values, `env:VAR`, and `file:/path`) are read **once at startup**. Rotating a key file or environment variable therefore takes effect only after a `vibed` restart. (The API-key user record still self-heals: provisioning is retried until it durably succeeds.)
:::

:::caution Upgrading to v0.4.4
The canonical user ID for a static API key is now `apikey-<name>` everywhere: request identity, the provisioned user record, the role map, and **artifact ownership**. Before v0.4.4 the raw `name` was used for ownership, so artifacts deployed by a static-key user on an older version are owned under the bare `name` and won't match after upgrade. If you rely on static-key owner-scoping with pre-existing artifacts, re-key their ownership or redeploy. OIDC and no-auth users are unaffected.
:::

### OIDC Mode

For production environments with an OpenID Connect identity provider (Keycloak, Auth0, Okta, Google). vibeD validates JWT tokens directly against the provider's JWKS endpoint.

```yaml
auth:
  enabled: true
  mode: "oidc"
  oidc:
    issuer: "https://auth.example.com/realms/vibed"   # OIDC issuer URL
    audience: "vibed"                                    # Expected audience claim
    usernameClaim: "preferred_username"                   # JWT claim for username
    emailClaim: "email"                                  # JWT claim for email
    roleClaim: "realm_access.roles"                      # JWT claim for roles
    adminRole: "vibed-admin"                             # Role value that grants admin access
    scopes:                                              # Scopes to request
      - "openid"
      - "profile"
      - "email"
```

vibeD publishes an [OAuth Protected Resource Metadata](https://datatracker.ietf.org/doc/html/rfc9728) endpoint at `/.well-known/oauth-protected-resource` so MCP clients can discover the authorization server automatically.

**Environment variable overrides:**

| Variable | Description |
|----------|-------------|
| `VIBED_AUTH_OIDC_ISSUER` | OIDC issuer URL |
| `VIBED_AUTH_OIDC_AUDIENCE` | Expected audience claim |
| `VIBED_AUTH_OIDC_ADMIN_ROLE` | Role that grants admin access |

### OAuth Proxy Mode

For environments where an external OAuth gateway or reverse proxy validates tokens. vibeD trusts the proxy to authenticate requests.

```yaml
auth:
  enabled: true
  mode: "oauth"
```

The external proxy (e.g., OAuth2 Proxy, Pomerium, or an API gateway) should:

1. Validate the OAuth token against your identity provider
2. Forward the request to vibeD with the original `Authorization: Bearer` header
3. Set the `X-Forwarded-User` header with the authenticated user's identity

The `apikey-` prefix is reserved for static API keys. vibeD rejects a request with `401` when the forwarded user ID starts with `apikey-`, so a forwarded identity can never resolve to a user record that an earlier `apikey`-mode run provisioned on the same store, or take that record's role. OIDC mode behaves the same way: a token whose subject matches an existing non-OIDC account (such as `apikey-<name>`) is rejected. Make sure your proxy does not forward user IDs in that namespace.

### hiveD Keeper Tokens

[hiveD](https://vibed.run/hived/) runs each agent attempt as a vibeD [job](../concepts/jobs.md). Its Keeper can authenticate with tokens it signs itself, instead of an API key that would see every app. vibeD verifies them offline with the Keeper's public keys and calls nothing per request.

Keeper tokens work next to any mode: a bearer token that starts with `v4.public.` goes to the Keeper verifier, every other token to the configured mode. With `mode: "hived"` the installation accepts Keeper tokens only.

```yaml
auth:
  enabled: true
  mode: "oidc"                 # people sign in as before
  hived:
    audience: "vibed"          # the default
    hives:
      - name: prod             # the hive claim of its tokens
        keys:                  # the Keeper's Ed25519 public keys, hex
          - "1eb9dbbbbc04…"
        # and/or the Keeper's key set, read at startup and every keysRefresh:
        keysURL: "http://hived-keeper.hived.svc:8080/.well-known/hived-keys.json"
        keysRefresh: 5m
```

vibeD accepts a token only if all of this holds:

- It is PASETO `v4.public`, signed by a key listed for the hive in its `hive` claim. The `kid` in the footer picks the key; vibeD derives each key's ID from the key itself, as the Keeper does, so a key set can't relabel a key.
- `iss` is `hived-keeper` and `aud` is the configured audience. A token the Keeper issued for routeD, StewarD, mindD or a tool server is refused.
- `nbf` and `exp` are set and the token is valid now, with 60 seconds of clock skew allowed. A run token may be valid for at most 24 hours, an operator token for at most 7 days.
- `use` is `run` (with a colony, a run and an attempt) or `operator` (with one colony or `allColonies`, and no run). Bootstrap tokens and every other use are refused.

What a hive may do:

| Token | Create jobs | See, stop, delete and read logs of |
|---|---|---|
| `run` | Yes, owned by `hived:<hive>` and labelled with its Colony, Run and attempt | The hive's jobs of that Run |
| `operator` for a Colony | No | The hive's jobs of that Colony |
| `operator` with `allColonies` | No | All of the hive's jobs |

A Keeper token reaches only the jobs API (`/v1/jobs…`) and `GET /v1/capabilities`; every other endpoint answers `403`. A hive has no user record and never the admin role, and an [authorizer](../extending/auth-providers.md) can deny a hive more but never allow it more. While hives are configured, a token of any other mode whose user ID starts with `hived:` is refused, so no other provider can act as a hive. Every create is in the [audit log](audit-log.md) with the hive as actor and the Colony, Run and attempt in its detail, and with the person the Run acts for (`onBehalfOfIss`, `onBehalfOf`) when the Keeper set them.

**Keys.** List the new key next to the previous one while the Keeper rotates, or use `keysURL`. A key set that can't be read keeps the keys read last; one that can't be read at startup is logged, and that hive's tokens are refused until it can. There is no per-token revocation: remove a key to cut off every token it signed. Read `keysURL` over a network you trust or over HTTPS, since whoever can change the key set can sign tokens for that hive.

`jobs.maxActivePerOwner` counts per hive: raise it to the number of Runs the hive runs at once.

### SPIFFE Workload Identity

On a platform that runs [SPIFFE](https://spiffe.io) (SPIRE or another implementation of the Workload API), the API server can prove who it is with an SVID, and services can call it with theirs. Both parts are optional and off by default; without `auth.spiffe` the server runs exactly as before.

```yaml
auth:
  enabled: true
  mode: "oidc"
  spiffe:
    trustDomain: "example.org"
    workloadAPIAddr: "unix:///spiffe-workload-api/spire-agent.sock"  # default: $SPIFFE_ENDPOINT_SOCKET
    mtls:
      addr: ":8443"            # a second listener; the main one is unchanged
      allowedIDs:
        - "spiffe://example.org/hived/prod/keeper"
    jwt:
      audience: "vibed"        # the aud a JWT-SVID must carry
      allowed:
        - id: "spiffe://example.org/ci/deployer"
          role: user           # or admin
```

**mTLS listener.** With `mtls.addr`, the API server also serves its API on a second port, presenting its X.509-SVID. It accepts a connection only from a client whose X.509-SVID chains to the trust domain's bundle and names one of `allowedIDs`. Every other client fails the TLS handshake. SVIDs and bundles rotate as the Workload API delivers new ones, without a restart. The SVID says which service is calling, not for whom, so requests on this port still need a bearer token: an API key, an OIDC token, a JWT-SVID, or a Keeper token for a hive. The main listener, its TLS settings, the gateway and the probes stay as they are.

**JWT-SVIDs.** With `jwt.audience`, a bearer token that is a JWT with a SPIFFE ID as its subject is checked as a JWT-SVID, against the trust domain's JWT bundle, for the audience and expiry. Only the SPIFFE IDs under `allowed` are accepted. The SPIFFE ID becomes the caller's user ID (it owns what it deploys, like an API key's name), with the role listed for it. Over the mTLS listener, a JWT-SVID must name the same service as the connection's X.509-SVID. Every other token still goes to `mode`. While JWT-SVIDs are on, a token of another mode whose user ID starts with `spiffe://` is refused.

**Failing closed.** A configured Workload API that doesn't deliver the server's SVID and bundles within 30 seconds of startup stops the server.

**Only the API server.** The chart mounts the Workload API socket into the API server Pod only, through the SPIFFE CSI driver (`auth.spiffe.csiDriver`, default `csi.spiffe.io`). Sandboxes and the workerd loaders never get one: they run user code, which could read an SVID and reuse it ([ADR-0001](../adr/ADR-0001-per-sandbox-agent-auth.md), option 3). They keep their per-pod tokens. The controller and `vibed-router` don't call each other or the API server; they work through the Kubernetes API, so they need no SVID.

### Custom Modes (Extensible Registry)

Auth modes are a registry, not a fixed enum. The core registers `apikey`, `oauth`, `oidc` and `hived` from `init()`, and an out-of-tree Go module can register additional modes (for example a SAML SP or a bespoke JWT issuer) the same way, without patching the core. Set `auth.mode` to the registered name and vibeD resolves the provider at startup:

```yaml
auth:
  enabled: true
  mode: "saml"   # any registered mode; unknown modes fail fast at startup
```

An unknown `auth.mode` is rejected at startup with an error listing the registered modes, so a typo can never silently disable auth.

Each mode is a **provider** that contributes a required token `Verifier`, checked on every authenticated request, and, optionally, a set of **public login routes**. The built-in bearer-only modes (`apikey`, `oauth`, `oidc`) contribute no routes. A mode whose login flow needs browser-facing endpoints (for example an SSO metadata document or an assertion-consumer / callback endpoint) declares them as routes, and vibeD mounts those routes **outside** the bearer-auth middleware. That is deliberate: a login route is how a caller obtains a session in the first place, so it cannot itself require one. Login routes must live on public paths, not under `/api`, `/v1`, `/mcp`, or `/internal/sources/`.

Clients discover all of this at runtime through the public **`GET /api/auth`**, which reports `{enabled, mode, loginUrl}`. `loginUrl` is non-empty only for modes with a browser login flow, and the dashboard uses it to redirect to SSO rather than showing an API-key prompt that cannot work in that mode. A mode that mounts login routes should therefore also be reachable this way; see the [HTTP API reference](../reference/http-api.md#get-apiauth).

See [Custom Auth Providers](../extending/auth-providers.md) for the extension surface, the exported types in `pkg/plugin`, and how to build a custom binary.

## What Gets Protected

| Endpoint | Authentication |
|----------|----------------|
| `/mcp/*` | **Required** when auth is enabled |
| `/api/*` | **Required** when auth is enabled |
| `/api/share/*` | Always open (public share links) |
| `/healthz` | Always open (Kubernetes liveness probe) |
| `/readyz` | Always open (Kubernetes readiness probe) |
| `/metrics` | Always open (Prometheus scraping) |
| `/` (dashboard) | Always open (static frontend assets) |

## HTTPS / TLS

Since bearer tokens are sent on every request, running without TLS exposes credentials on the network. vibeD supports three TLS configurations:

### Certificate Files (Production)

Use certificates from cert-manager, Let's Encrypt, or your PKI:

```yaml
auth:
  tls:
    enabled: true
    certFile: "/etc/vibed/tls/tls.crt"
    keyFile: "/etc/vibed/tls/tls.key"
```

Or via environment variables:

```bash
export VIBED_TLS_ENABLED=true
export VIBED_TLS_CERT_FILE=/etc/vibed/tls/tls.crt
export VIBED_TLS_KEY_FILE=/etc/vibed/tls/tls.key
```

### Auto-Generated Self-Signed Certificate (Development)

For local development and testing, vibeD can generate a self-signed certificate automatically:

```yaml
auth:
  tls:
    enabled: true
    autoTLS: true
```

Or:

```bash
export VIBED_TLS_ENABLED=true
export VIBED_TLS_AUTO=true
```

The self-signed certificate covers `localhost`, `127.0.0.1`, `::1`, and the system hostname. MCP clients will need to trust this certificate or skip verification.

:::warning
Do **not** use `autoTLS` in production. Use proper certificates from a trusted CA.
:::

### TLS Termination at the Gateway (Kubernetes)

In Kubernetes, TLS is typically terminated in front of vibeD, at a Gateway API Gateway or an Ingress controller. In this case, disable TLS in vibeD:

```yaml
# vibed.yaml: no TLS needed, the Gateway handles it
auth:
  enabled: true
  mode: "apikey"
  # tls not enabled; the Gateway terminates TLS
```

With the Helm chart, attach vibeD to an HTTPS listener of your Gateway (see [Gateway API](../deployment/gateway-api.md) for a full Envoy Gateway example):

```yaml
gateway:
  enabled: true
  parentRefs:
    - name: eg                       # your Gateway
      namespace: envoy-gateway-system
      sectionName: https             # listener with tls.mode: Terminate
  hostnames: [vibed.example.com]
  timeouts:
    request: 0s                      # keep SSE and MCP streams open
```

Any conformant Gateway API implementation works. If you use an `Ingress` (`ingress.enabled` in the chart), pick a maintained controller: the community ingress-nginx controller was retired in March 2026 and no longer gets security patches.

## Helm Chart Setup

### Enable Auth with a Secret

Create a Kubernetes Secret with your API key:

```bash
kubectl create secret generic vibed-auth \
  --from-literal=api-key="vibed_sk_your_secret_key_here"
```

Then enable auth in your Helm values:

```yaml
auth:
  enabled: true
  mode: "apikey"
  existingSecret: "vibed-auth"  # References the Secret above
```

### Enable TLS with cert-manager

Create a Certificate resource:

```yaml
apiVersion: cert-manager.io/v1
kind: Certificate
metadata:
  name: vibed-tls
spec:
  secretName: vibed-tls
  issuerRef:
    name: letsencrypt-prod
    kind: ClusterIssuer
  dnsNames:
    - vibed.example.com
```

Then enable TLS in your Helm values:

```yaml
auth:
  enabled: true
  mode: "apikey"
  tls:
    enabled: true
    existingSecret: "vibed-tls"  # References the cert-manager Secret
```

## Artifact Ownership

See also [Access Decisions](authorization.md), including a central PDP that can narrow these rules.

When authentication is enabled, vibeD enforces per-user artifact isolation:

- **Deploy** stamps each artifact with the deploying user's `owner_id` (the API key's `name` field)
- **List** only returns artifacts owned by the current user
- **Status**, **Update**, **Delete**, and **Logs** verify ownership before proceeding
- Accessing another user's artifact returns "not found" (not "forbidden") to avoid leaking artifact existence

When authentication is disabled, ownership checks are skipped and all users see all artifacts.

## Connecting MCP Clients

Step-by-step client guides are under [How-Tos](../how-tos/overview.md). The Claude Desktop snippet below is the remote-connector shape; see [Connect Claude Desktop](../how-tos/connect-claude-desktop.md) for the `mcp-remote` variant that works with API keys and local installs.

### Claude Desktop

Add vibeD as a remote MCP server in Claude Desktop settings:

```json
{
  "mcpServers": {
    "vibed": {
      "url": "https://vibed.example.com/mcp/",
      "headers": {
        "Authorization": "Bearer vibed_sk_your_secret_key_here"
      }
    }
  }
}
```

### Environment Variables Reference

| Variable | Description | Example |
|----------|-------------|---------|
| `VIBED_AUTH_API_KEY` | Set a single API key (auto-enables auth) | `vibed_sk_...` |
| `VIBED_AUTH_ENABLED` | Enable/disable authentication | `true` |
| `VIBED_AUTH_MODE` | Authentication mode | `apikey`, `oidc`, or `oauth` |
| `VIBED_AUTH_OIDC_ISSUER` | OIDC issuer URL | `https://auth.example.com` |
| `VIBED_AUTH_OIDC_AUDIENCE` | OIDC expected audience | `vibed` |
| `VIBED_AUTH_OIDC_ADMIN_ROLE` | OIDC role granting admin | `vibed-admin` |
| `VIBED_TLS_ENABLED` | Enable HTTPS | `true` |
| `VIBED_TLS_CERT_FILE` | Path to TLS certificate | `/etc/tls/tls.crt` |
| `VIBED_TLS_KEY_FILE` | Path to TLS private key | `/etc/tls/tls.key` |
| `VIBED_TLS_AUTO` | Generate self-signed cert | `true` |

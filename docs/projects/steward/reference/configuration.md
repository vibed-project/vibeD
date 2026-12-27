---
sidebar_position: 4
title: Configuration and environment
---

# Configuration and environment

Local mode needs no configuration: flags and defaults cover it. Shared
mode reads a YAML file given with `stewardd serve --config FILE`.

## Configuration file

A complete shared-mode file:

```yaml
mode: shared
listen: ":7474"
public_url: https://steward.example.org
tls:
  cert_file: /etc/steward/tls.crt
  key_file: /etc/steward/tls.key
database:
  url_env: STEWARD_DATABASE_URL
oidc:
  issuer: https://idp.example.org/realms/acme
  client_id: steward
  client_secret_file: /run/secrets/oidc-client-secret
  groups_claim: groups
  allowed_groups: [steward-users]
  extra_scopes: [groups]
roles:
  org_admin: [steward-admins]
  teams:
    platform:
      members: [team-platform]
      admins: [team-platform-leads]
encryption:
  key_file: /etc/steward/encryption/key
trusted_issuers:
  - hive: acme
    keys:
      - kid: k1
        public_key_hex: 3b6a27bcceb6a42d62a3a8d02a6f0d73653215771de243a63ac048a18b59da29
```

| Key | Default | Meaning |
|---|---|---|
| `mode` | `local` | `local` or `shared`. |
| `listen` | `127.0.0.1:7474` (local), `:7474` (shared) | Listen address. In local mode it must be loopback. |
| `public_url` | | Shared, required. `https://host[:port]` with no path (`http` only for localhost). Every request's host must match it; it is also the base of the OIDC redirect URI and the cookie scope. |
| `tls.cert_file`, `tls.key_file` | | Optional. Serve HTTPS directly. Omit `tls` when a proxy or ingress terminates TLS. Both are required if `tls` is set. |
| `database.url_env` | | Name of the environment variable holding the Postgres URL. |
| `database.url_file` | | File holding the Postgres URL. Set exactly one of `url_env` and `url_file`. |
| `oidc.issuer` | | Required. The provider's issuer URL, `https` (`http` only for localhost). |
| `oidc.client_id` | | Required. |
| `oidc.client_secret_file` | | Required. File holding the client secret. |
| `oidc.groups_claim` | `groups` | ID token claim with the user's groups. |
| `oidc.allowed_groups` | any user | Only members of these groups may sign in. |
| `oidc.extra_scopes` | none | Scopes to request besides `openid` and `profile`, such as `groups` for providers that send groups only when asked (Dex, Okta). Each a valid OAuth scope token, named once. |
| `roles.org_admin` | | Groups whose members are org admins. |
| `roles.teams.<team>.members`, `.admins` | | Per team id, the groups of its members and of its admins. A group may map to several teams; a user is in every team their groups name. |
| `encryption.key_file` | off | File with the master key for [encryption at rest](#encryption-at-rest): 32 random bytes in base64. |
| `encryption.additional_key_files` | none | Other master keys to accept, while the master key is being changed. |
| `pdp.url` | off | AuthZEN base URL of a [policy decision point](#policy-decision-point) asked before agents receive entries. https, or http on localhost. |
| `pdp.timeout` | `2s` | How long to wait for its answer, at most `30s`. No answer: nothing is delivered. |
| `pdp.cache_ttl` | `0s` | How long to reuse its answers, at most `1h`. `0s`: ask on every read. |
| `pdp.batch` | `true` | One batch evaluation per read; `false` sends one evaluation per category and scope. |
| `pdp.token_file` | none | File with a bearer token for the PDP. |
| `trusted_issuers[].hive` | | A hiveD hive whose run tokens are accepted. |
| `trusted_issuers[].keys[].kid`, `.public_key_hex` | | Its Keeper keys: key id and Ed25519 public key as 64 hex characters. |
| `trusted_issuers[].spiffe_id` | none | Optional, needs `spiffe`. The Keeper's SPIFFE ID: this hive's run tokens are then accepted only over the [mTLS listener](#spiffe-workload-identity) from that ID. |
| `spiffe.trust_domain` | off | Turns on the [mTLS listener](#spiffe-workload-identity) for hiveD Keepers, in this SPIFFE trust domain, such as `example.org`. |
| `spiffe.listen` | | Required with `spiffe`. Address of the mTLS listener; not the same as `listen`. |
| `spiffe.socket` | `$SPIFFE_ENDPOINT_SOCKET` | The SPIFFE Workload API, such as `unix:///run/spire/agent-sockets/spire-agent.sock`. |

Rules:

- Unknown keys are an error, and every problem is reported at once.
- Secrets are read from the named variable or file and are never
  logged.
- With `mode: local`, only `listen` is read, and `encryption`,
  `spiffe` and `pdp` are errors.
- `--addr` cannot be combined with `--config`, and `--db` is refused in
  shared mode.

The Helm chart writes this file from its values; see
[Deploy on Kubernetes](../guides/deploy-kubernetes.md) and the chart's
[`values.yaml`](https://github.com/vibed-project/StewarD/blob/main/deploy/helm/steward/values.yaml).

### Encryption at rest

With `encryption.key_file` set, what people and agents write is stored
encrypted in Postgres. The first start with a key encrypts what is
already stored; it cannot be turned off again. Losing the key loses
every profile. Without a key, `serve` logs a warning at start; with an
encrypted database and no key, or another one, it refuses to start.

How to create, keep and change the key, and what stays readable:
[Encrypt profiles at rest](../guides/encryption-at-rest.md).

### SPIFFE workload identity

Optional, off by default. If your platform runs SPIRE or another SPIFFE
implementation, hiveD Keepers can prove who they are with their
X.509-SVID instead of only their network position:

```yaml
spiffe:
  trust_domain: example.org
  listen: ":7475"
trusted_issuers:
  - hive: acme
    spiffe_id: spiffe://example.org/hived/acme/keeper
    keys:
      - kid: k1
        public_key_hex: 3b6a27bcceb6a42d62a3a8d02a6f0d73653215771de243a63ac048a18b59da29
```

`serve` then gets its own SVID from the Workload API, waiting up to 30
seconds for it, and opens a second listener that serves only `/mcp`,
`/healthz` and `/readyz` over mTLS. Only a client whose SVID is one of
the configured `spiffe_id`s gets through the handshake. The Keeper still
sends its run token; a hive with a `spiffe_id` is accepted only there,
and nothing else is (no client keys, no other hives). The main listener
works as before for people, client keys and hives without a
`spiffe_id`.

At start, and for each request over mTLS:

```
level=INFO msg="spiffe mTLS listener" listen=127.0.0.1:36463 svid=spiffe://example.org/steward/e2e peers=[spiffe://example.org/hived/acme/keeper]
level=INFO msg="mTLS request" peer=spiffe://example.org/hived/acme/keeper method=POST path=/mcp
```

A refused peer is logged as a failed handshake:

```
level=WARN msg="http: TLS handshake error from 127.0.0.1:53468: unexpected ID \"spiffe://example.org/hived/beta/keeper\""
```

Details: [Bind hiveD agents](../guides/hived-agents.md#over-spiffe-mtls)
and [ADR-0021](https://github.com/vibed-project/StewarD/blob/main/docs/adr/ADR-0021-spiffe-workload-identity.md).

### Policy decision point

With `pdp.url` set, every read an agent may receive first asks your
policy decision point, through the AuthZEN API, once per category and
scope. It can withhold entries the grant allows, never add any. If it
does not answer within `pdp.timeout`, the agent gets nothing. Each
withheld group, and its reason, is recorded in the user's ledger.
Without `pdp`, StewarD calls no authorization service.

What is asked and how to answer:
[Ask a central policy decision point](../guides/policy-decision-point.md).

## Environment variables

| Variable | Used by | Meaning |
|---|---|---|
| `XDG_DATA_HOME` | local mode | Database directory: `$XDG_DATA_HOME/steward/`. Also on macOS. |
| `XDG_CONFIG_HOME` | `stewardd mcp` | Key file directory: `$XDG_CONFIG_HOME/steward/keys/`. Also on macOS. |
| `HOME` | local mode | Base of the defaults when the XDG variables are not set. |
| the one named in `database.url_env` | shared mode | The Postgres URL, for example `STEWARD_DATABASE_URL` (the name the Helm chart uses). |
| `SSL_CERT_FILE`, `SSL_CERT_DIR` | shared mode | Standard Go variables for extra CA certificates, for example for an OIDC provider with a private CA. The chart's `extraCA.configMap` sets `SSL_CERT_DIR`. |

StewarD itself reads no other environment variables.

## Files

| File | Default (Linux) | Default (macOS) | Notes |
|---|---|---|---|
| Database | `~/.local/share/steward/steward.db` | `~/Library/Application Support/steward/steward.db` | `--db` to change. SQLite also keeps `-wal` and `-shm` files next to it. |
| Admin token | `admin.token` next to the database | same | Created on first `serve` or `ui`. Delete it and restart `serve` to rotate. |
| Client keys | `~/.config/steward/keys/<agent>.key` | `~/Library/Application Support/steward/keys/<agent>.key` | `--key-file` to change. |

StewarD creates the directories with mode 0700 and the files with mode
0600, and refuses to use a local key file or admin token that group or
others can read or write.

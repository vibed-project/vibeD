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
| `roles.teams.<team>.members`, `.admins` | | Per team id, the groups of its members and of its admins. A group maps to one team only. |
| `trusted_issuers[].hive` | | A hiveD hive whose run tokens are accepted. |
| `trusted_issuers[].keys[].kid`, `.public_key_hex` | | Its Keeper keys: key id and Ed25519 public key as 64 hex characters. |

Rules:

- Unknown keys are an error, and every problem is reported at once.
- Secrets are read from the named variable or file and are never
  logged.
- With `mode: local`, only `listen` is read.
- `--addr` cannot be combined with `--config`, and `--db` is refused in
  shared mode.

The Helm chart writes this file from its values; see
[Deploy on Kubernetes](../guides/deploy-kubernetes.md) and the chart's
[`values.yaml`](https://github.com/vibed-project/StewarD/blob/main/deploy/helm/steward/values.yaml).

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

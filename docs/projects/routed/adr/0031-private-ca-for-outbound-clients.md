# ADR-0031: A private CA for the key-set and PDP clients

## Status

Accepted (2026-12-27). Fixes routeD#89. Touches ADR-0028 (key set) and
ADR-0030 (PDP).

## Context

The two outbound HTTPS clients added with Run tokens, the fetch of the Keeper's
key set and the call to the PDP, trusted only the Mozilla roots compiled into
the binary. The Keeper and a central PDP are internal services, usually with
certificates from a company CA or a mesh. With no setting for that, an
operator could only use plain HTTP or buy a public certificate for an internal
host. In the stack-wide test the PDP call failed closed on every request.

## Decision

A new option, `--ca-file` (`ROUTED_CA_FILE`): a PEM bundle of certificate
authorities. It applies to exactly the clients that had no TLS setting of their
own, the key-set fetch and the PDP client, and to no other outbound client
(the snapshot client keeps `ROUTED_SNAPSHOT_TLS_DIR`).

The bundle replaces the built-in roots for those two clients. The HTTP library
offers either its built-in roots or a given list, not both, and replacement is
also the safer reading: an internal service has no reason to be trusted through
a public CA, and a private CA has no reason to vouch for the public web. An
operator who needs both puts both in the bundle.

The file is read once at startup. A file that is missing, not PEM, or without a
certificate, and `--ca-file` without a user (`--run-token-keys-url` or
`--pdp-url`), stop the router from starting, so the option cannot silently do
nothing.

Without the option nothing changes. Verification stays strict: a server that
does not chain to the configured roots is not reached, which keeps the existing
fail-closed behaviour (the PDP denies every tier; the key set keeps its last
good keys).

## Not done

- Honouring `SSL_CERT_FILE` or the system store. It would make the trust set
  depend on the container image rather than on routeD's configuration.
- Using the SPIFFE trust bundle for the PDP client; it can follow when the PDP
  is reached over SPIFFE mTLS.
- The upstream gateway and artifact clients. They were not part of the issue
  and have their own settings (the gateway URL, ADR-0023).
- Reloading the bundle without a restart (ADR-0026 covers the server
  certificates).

## Consequences

Operators with an internal CA can use HTTPS to the Keeper and the PDP. The
change adds one flag and no new dependency in the binary; `rcgen` is a
dev-dependency for the tests, which run a real TLS server with a throwaway CA.

# ADR-0006: Local client keys and verified agent identity

## Status
Accepted (2026-11-29). Supersedes the identity part of ADR-0005.
In shared mode keys are not minted on first connect
([ADR-0014](ADR-0014-shared-mode-identity-and-sessions.md), M4).

## Context
M2 must make sure a new agent gets nothing until the user approves it,
and that revoking stops the next resolve. That needs an agent identity
that is more than a name the client typed into its launch configuration.

In local mode, most clients launch `stewardd mcp` over stdio. That
process opens the database itself, so there is no network boundary
between the client and the store. HTTP clients reach `stewardd serve` and
can send a header. The brief asks for "per-client keys generated at
first connect, approved by the user once".

## Decision
- **Client key.** A key is `stwd_` followed by the unpadded lowercase
  base32 encoding of 32 random bytes.
  - The database stores only `SHA-256(key)`, never the key itself.
  - The **fingerprint** is the first 16 hex characters of that hash. It
    is shown on the client side (stderr and the `resolve` text) and in
    the UI, so the user can match the two.
- **A key belongs to one agent id.** The agent id stays a user-visible
  slug, used in `agent:<id>` scope and in grants.
  - An agent may have several keys, for example one per machine or
    client install. Each key is approved separately.
  - A key presented with a different agent id is `denied`.
- **Key states:** `pending`, then `approved` or `revoked`.
  - Revoking is final for that key.
  - The client gets access again only through a new key that the user
    approves.
- **stdio: minted on first connect.** `stewardd mcp --agent X` reads its
  key file at startup.
  - The default path is `<config dir>/steward/keys/<agent>.key`
    (`$XDG_CONFIG_HOME`, macOS `~/Library/Application Support`). It can
    be overridden with `--key-file`.
  - If the file does not exist, the process creates a new key with
    `O_EXCL`, mode 0600, in a 0700 directory, and registers it as
    `pending`.
  - A key file whose key is unknown to the database (for example after
    the database was reset) is registered as `pending` again.
- **HTTP: issued by the user.** `stewardd agents add <agent>` or the UI
  creates a key that is approved from the start and shows it once.
  - Clients send it as `Authorization: Bearer stwd_...`.
  - An HTTP request with no key or an unknown key is `denied` and never
    registers anything.
  - `X-Steward-Agent` becomes a display label only. The agent id comes
    from the key.
- **`identity_verified` is true only when the key is approved.** The
  self-reported client name and session id are still recorded, for
  display only.
- **Upgrade from M1:** no agent is approved automatically. Existing
  clients show up as `pending` on their first M2 connect. M1 ledger
  records stay unverified.

## Threat model (local mode)
Stops:
- A new client silently reading the profile.
- A second client reusing an approved agent's name without its key.
- A revoked client continuing to read, including on a long-lived HTTP
  session.

Does not stop code running as the same OS user that reads the key
files, the admin token (ADR-0008) or the database file directly, or that
drives a terminal. The default key path is derived from the agent id, so
two installs launched with the same `--agent` and no `--key-file` share
a key. The docs recommend one key file per client install.

Real separation between agents and the steward needs separate OS users
or the shared service (M4), where identity comes from OIDC subjects,
SPIFFE IDs or hiveD PASETO v4 run tokens.

## Options considered
- *Explicit pairing only* (the user always creates the key first). This
  is simpler, but there is no first-access prompt, and the stdio setup
  needs an extra step.
- *Ed25519 keys with a signed challenge.* This only adds value across a
  network boundary. The stdio process opens the database itself, and an
  HTTP bearer key over loopback has the same local threat model.
  Signatures can come with the shared service.
- *Trust the agent name (M1).* The ledger cannot be trusted, and the M2
  DoD cannot be met.

## Consequences
- Every client connects once, then waits for approval.
- The key file is the client's credential. Deleting it and restarting
  asks for approval again with a new fingerprint.
- Key hashes are unsalted SHA-256. That is enough for 256-bit random
  keys, and it lets the store look up a key by its hash.

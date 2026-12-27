# ADR-0020: Encryption at rest in shared mode

## Status
Accepted (2026-12-15). Decisions D42–D49 of the M8 plan. Amends
[ADR-0014](ADR-0014-shared-mode-identity-and-sessions.md), which left
encryption at rest open, and [ADR-0016](ADR-0016-postgres-driver.md),
which keeps the two drivers' schemas equivalent.

## Context
In shared mode every profile is plain text in Postgres. Whoever obtains
a dump, a backup, a disk snapshot or a database account reads what
everyone wrote, without touching StewarD.

StewarD has to read entries itself: it merges and filters them for an
agent on every resolve, also when the user is not signed in. So the
running service needs the means to decrypt, and whoever controls it has
them too.

## Decision
- **The goal is narrow.** The database, or a copy of it, does not reveal
  what people wrote to someone without the key. It does not hide
  profiles from whoever runs the StewarD process or holds the key, and
  the documentation says so.
- **Shared mode only.** In local mode the key would sit beside the
  database, readable by the same user, and protect nothing that disk
  encryption does not.
- **The deployment holds one master key,** 32 random bytes in a file
  (a Kubernetes Secret), kept apart from the database and its backups.
- **One data key per owner** (each user, each team, the org), stored
  wrapped by the master key. Changing the master key rewraps the data
  keys and leaves the content alone.
- **Content is encrypted, metadata is not.** Encrypted: the value and
  schema of every entry version, the draft and reason of suggestions,
  and the reason of access requests. Plain: scope, category, merge key,
  sensitivity, source, versions, times, agent and user names, grants,
  rules, and the ledger.
- **AES-256-GCM from Go's standard library.** Each ciphertext is bound to
  its owner, record and column, so it cannot be moved to another user or
  record unnoticed. Each row names the data key it uses; a row without
  one is plain text. Nothing is guessed from the content.
- **Optional, with a warning at start without it.** An upgrade from
  0.2.0 must keep working unchanged (ADR-0018).
- **Turning it on encrypts what is already there,** before the server
  listens, one owner per transaction.
- **It fails closed.** With encryption on, a StewarD without the right
  key does not start. A record that cannot be decrypted is an error for
  the whole read: leaving it out could silently drop a boundary.
- **No switch back** in this version. Going back means restoring a
  backup.
- **In the Postgres driver.** The driver validates content and copies
  rows between tables itself, so a wrapper around `store.Store` would
  have to bypass both. The SQLite schema does not change.

The format and the start-up rules are in
[spec/encryption.md](https://github.com/vibed-project/StewarD/blob/main/spec/encryption.md).

## Options considered
- *Keys held by users and their agents.* An agent's client key could
  unwrap its user's data key, so the database and the master key
  together would not be enough. But sign-in would need a passphrase,
  losing it loses the profile, hiveD run tokens carry no such secret,
  and a malicious operator could still read memory. One data key per
  owner leaves room for it.
- *A cloud KMS.* Keeps the master key out of the pod, at the price of a
  dependency per vendor. A Secret filled from a vault works today.
- *Encrypting content with the master key directly.* Simpler, but every
  rotation rewrites every row.
- *Encrypting merge keys and indexing an HMAC of them.* Merge keys can
  hint at a topic ("tone", "diet"), so this has value, but uniqueness,
  import and error handling would all depend on it. Possible later.
- *Encrypting the ledger's purposes.* Ledger rows are append-only by
  trigger (ADR-0004). Rewriting old ones would weaken that guarantee.
- *`pgcrypto`.* Sends the key to the database, which is what this
  protects against.
- *An explicit command to encrypt existing rows.* Easy to forget, and it
  leaves plain text behind that the operator believes is encrypted.

## Consequences
- **Losing the master key loses every profile.** It needs its own
  backup, apart from the database's.
- Plain text from before stays in older backups, in the write-ahead log,
  and in dead rows until `VACUUM`.
- Someone who can write to the database can still delete rows or put an
  older state of a row back. The ledger's hash chain covers reads, not
  entry content.
- Erasing an account deletes its data key too. A database backup still
  holds that key, wrapped, so this does not erase the user from backups.
- Exports stay plain `steward-export/1` files: they are the user's own
  copy.
- Ciphertext length shows roughly how long a text is.
- A 0.2.0 process cannot read encrypted rows, so every replica is
  upgraded before encryption is turned on.

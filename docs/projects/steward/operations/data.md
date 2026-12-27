---
sidebar_position: 2
title: Data, backups and upgrades
---

# Data, backups and upgrades

## What StewarD stores

| Data | Kept |
|---|---|
| Entries | Every version. A deleted entry is marked deleted and its history stays, so the ledger can always show what a record delivered. A forgotten entry is removed with all versions. |
| Agents, keys, grants | Keys as SHA-256 hashes only. Revoked keys and old grants stay, marked revoked. |
| Requests and suggestions | With their status and decision time. |
| Ledger | Append-only. The database refuses updates and deletes; in shared mode, erasing an account is the one exception, for that account only. |
| Imported ledgers | Chains brought in by an import, as they were. Read-only in the same way. |
| Shared mode: users, sessions, login states | Sessions and login states as hashes; expired ones are deleted every 10 minutes. |

In local mode everything is in one SQLite file readable only by you,
not encrypted by StewarD: use disk encryption. In shared mode it is in
Postgres, and entries are encrypted if you
[configure a master key](../guides/encryption-at-rest.md).
Each user can
[export their data](../guides/export-your-data.md) as one JSON file
and [forget single entries](../guides/export-your-data.md#forget-an-entry)
for good. In shared mode, users can
[erase their account](../guides/export-your-data.md#erase-your-account-shared-mode),
and org admins can erase a disabled user's. Each erasure leaves a row
in the `erasures` table (owner id, time, who asked; no content).
Backups made before a forget or an erasure still hold the data, and
Postgres keeps deleted rows until its next VACUUM.

## Back up local mode

The database is one file (see [Files](../reference/configuration.md#files)).
SQLite's own backup command makes a consistent copy while StewarD runs:

```sh
sqlite3 ~/.local/share/steward/steward.db ".backup '/backups/steward-$(date +%F).db'"
```

Or stop `stewardd serve` and your clients, and copy `steward.db`
together with any `steward.db-wal` and `steward.db-shm` next to it.

Check a backup by verifying its ledger:

```sh
stewardd ledger verify --db /backups/steward-2026-12-13.db
```

```
OK: 13 records verified.
head seq 13
head hash 764075d66226d11158efd88ef8a5d0293da021e825400b67f64123708fd0288d
Keep the head somewhere else; passing it back with --head-seq/--head-hash detects removal of newer records.
```

Key files and the admin token do not need a backup. A new admin token
is created when the old one is missing. A client whose key file is
lost creates a new key on its next start, which you approve again (and
you can revoke the old one).

To restore, stop StewarD and its clients and put the backup in place of
`steward.db`, removing any `-wal` and `-shm` files of the old one.

## Back up shared mode

Back up the Postgres database with your usual tooling, such as
`pg_dump`. It holds everything: profiles, agents, ledgers, users and
sessions. The configuration file and the secrets it names live outside
it. With [encryption at rest](../guides/encryption-at-rest.md),
a backup is useless without the master key: back the key up too, in a
different place.

## Upgrade

Upgrade to a newer [release](https://github.com/vibed-project/StewarD/releases),
or build a newer commit.

**Local mode:**

1. Back up the database.
2. Download or build the new `stewardd` ([Install](../install.md)).
3. Restart `stewardd serve` and your MCP clients.

Database migrations run automatically when `stewardd` opens the
database. They only go forward, so keep the backup if you may want to
go back to the older binary: an older `stewardd` refuses a database
that a newer one has upgraded, instead of writing to a schema it does
not know:

```
stewardd: the database was upgraded by a newer stewardd (schema version 8, this stewardd knows up to 7): run the newer stewardd, or restore the backup taken before the upgrade
```

**Shared mode:** back up Postgres, then roll out the new image, for
example with `helm upgrade`
([Deploy on Kubernetes](../guides/deploy-kubernetes.md#upgrades)).
Migrations run before the new server listens; if they fail, the new
pod exits and never becomes ready.

Read the
[CHANGELOG](https://github.com/vibed-project/StewarD/blob/main/CHANGELOG.md)
before upgrading: StewarD is pre-alpha, and configuration or APIs may
change.

### What an upgrade keeps

Versions are numbered `MAJOR.MINOR.PATCH`. While the major version is
0, every later version keeps these working:

- **Your database.** It opens with any later version, which migrates it
  on start; you never need to export and import to upgrade.
- **Your ledger.** Records written by an earlier version still verify.
- **Your exports.** A `steward-export/1` file can be imported and
  verified by every later version.
- **Your agents' setup.** The MCP tools (`resolve`, `request_access`,
  `propose_update`, `check_outcome`) keep their names and inputs; the
  resolved view may gain fields but not lose them.

A minor version (0.**2**.0) may change the REST API, `steward.yaml`
keys, Helm values, the CLI's text output and the web UI; the CHANGELOG
says what changed. Exit codes and `--json` fields only gain additions.
A patch version (0.1.**1**) only fixes bugs. Only the newest version
gets fixes.

The rules are recorded in
[ADR-0018](https://github.com/vibed-project/StewarD/blob/main/docs/adr/ADR-0018-releases-and-compatibility.md).

---
sidebar_position: 2
title: Data, backups and upgrades
---

# Data, backups and upgrades

## What StewarD stores

| Data | Kept |
|---|---|
| Entries | Every version. A deleted entry is marked deleted and its history stays, so the ledger can always show what a record delivered. |
| Agents, keys, grants | Keys as SHA-256 hashes only. Revoked keys and old grants stay, marked revoked. |
| Requests and suggestions | With their status and decision time. |
| Ledger | Append-only. The database refuses updates and deletes. |
| Shared mode: users, sessions, login states | Sessions and login states as hashes; expired ones are deleted every 10 minutes. |

Entries are not encrypted at rest. In local mode everything is in one
SQLite file readable only by you; in shared mode, in Postgres. Each user can
[export their data](../guides/export-your-data.md) as one JSON file;
deleting single entries for good and erasing an account are not
available yet.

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
it.

## Upgrade

There are no releases yet; you upgrade by building a newer commit.

**Local mode:**

1. Back up the database.
2. Build and install the new `stewardd` ([Install](../install.md)).
3. Restart `stewardd serve` and your MCP clients.

Database migrations run automatically when `stewardd` opens the
database. They only go forward, so keep the backup if you may want to
go back to the older binary.

**Shared mode:** back up Postgres, then roll out the new image, for
example with `helm upgrade`
([Deploy on Kubernetes](../guides/deploy-kubernetes.md#upgrades)).
Migrations run before the new server listens; if they fail, the new
pod exits and never becomes ready.

Read the
[CHANGELOG](https://github.com/vibed-project/StewarD/blob/main/CHANGELOG.md)
before upgrading: StewarD is pre-alpha, and configuration or APIs may
change.

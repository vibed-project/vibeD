---
sidebar_position: 6
title: Export your data
---

# Export your data

How to take everything StewarD holds about you with you, as one JSON
file, and how to check that file without a server.

## What the export contains

- every version of every entry, including deleted entries;
- your agents' keys (fingerprints only, never the key or its hash),
  grants, access requests and suggestions;
- your ledger, with every record's hash, and its head.

Restricted entries are in the file in plain text. Keep it as carefully
as the database itself.

Every export adds a record to your ledger. The record names no agent,
and the file you get already contains it, as the newest record.

## In the web UI

Open **Who read what** and choose **Export all my data**. The browser
downloads `steward-export-user-<time>.json`. The export shows up in the
records as **You · export**, and the agent list does not count it.

## At a terminal (local mode)

```sh
stewardd export --out steward-export.json
```

```
stewardd: wrote steward-export.json (entry versions: 1, ledger records: 3). It holds restricted entries in plain text; keep it like the database.
```

The file is created with mode 0600 and must not exist yet. Without
`--out`, the export goes to stdout. `--db` picks another database. The
file starts like this:

```json
{
  "format": "steward-export/1",
  "exported_at": "2026-12-13T15:28:37.023Z",
  "server_version": "dev",
  "mode": "local",
  "space": "user",
  "owner_id": "local",
  "entry_versions": [
    {
      "id": "01M9R08X0S1QPZK858W9F55KQF",
      "scope": "user",
      "category": "style",
      "key": "tone",
      "value": { "text": "Short answers, no emojis." },
      "version": 1
    }
  ],
  "grants": [],
  "keys": [],
  "access_requests": [],
  "proposals": [],
  "ledger": { "owner_id": "local", "events": [ ... ], "head": { "seq": 3, "hash": "6de16aae…" } },
  "imported_ledgers": []
}
```

(Entries are shortened here.)

## Check an export offline

```sh
stewardd ledger verify --file steward-export.json
```

```
OK: ledger of local, 3 records verified.
head seq 3
head hash 6de16aae0877f023c4f5e11dbf918df1cceabaf454fee09a666078a855986064
```

This needs neither a server nor a database, so anyone you give the
file to can run it. It checks every chain in the file the way
[Verify the ledger](verify-ledger.md) checks the database. It also
refuses a record with fields that StewarD did not write, and a head
that does not match the last record. `--json` prints the result per
chain. `--head-seq` and `--head-hash` compare against a head you
recorded earlier. The exit status is 1 if a chain is broken.

If someone changed a record in the file:

```
BROKEN ledger of local at seq 1: hash does not match the event's content (event modified)
0 records verified before the break.
```

## Over the API

`POST /v1/export` returns the file, with your session in shared mode
or the admin token in local mode. It is a `POST` because it adds a
ledger record.

```sh
curl -s -X POST -H "Authorization: Bearer $(cat ~/.local/share/steward/admin.token)" \
  -o steward-export.json http://127.0.0.1:7474/v1/export
```

## Org and team entries (shared mode)

Org admins find **Export the org entries** on the **Organization**
tab, and team admins **Export the team entries** on their team's tab
(also `POST /v1/org/export` and `POST /v1/teams/{team}/export`). These
files hold every version of the space's entries and no ledger, because
org and team entries have none. They add no ledger record.

An export does not remove anything from StewarD. Moving your data into
another StewarD, forgetting single entries and erasing an account are
planned for M5 and not available yet.

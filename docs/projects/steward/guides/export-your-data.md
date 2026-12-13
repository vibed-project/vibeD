---
sidebar_position: 6
title: Export, import, forget and erase your data
---

# Export, import, forget and erase your data

How to take everything StewarD holds about you with you, as one JSON
file, how to check that file without a server, how to bring it into
another StewarD, how to remove an entry for good, and how to erase your
whole account in shared mode.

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

While a space is empty, its admins can import the matching entries of
any export there (**Import an export…** on the tab, or
`POST /v1/org/import` and `POST /v1/teams/{team}/import`): only `org`
or `team` entries are taken, and a restricted one refuses the file. See
[Move from local to shared mode](move-to-shared.md).

An export does not remove anything from StewarD.

## Import an export

An export goes into an **empty** profile: one without entries (live or
deleted) and without an earlier import, on this StewarD or another
one. Use it to move to a new machine, or from local mode to a shared
StewarD. There is no merge: a profile that has entries refuses the
import, and nothing is written.

What comes along:

- **Every entry with every version**, with ids, versions and
  timestamps unchanged, so the old ledger's references still point at
  the same text.
- **The ledger**, kept read-only beside your new one as an *imported
  ledger*, together with any ledgers that file had imported itself.
  Their hashes are unchanged and still verify.
- **An `import` record** in your new ledger. It names the old ledger's
  owner, last record and hash, which links the two chains.

What does not: keys, grants, access requests and suggestions. Your
agents get new keys here, and you approve them again.

In a shared StewarD your profile holds only your own entries, so org
and team entries in the file are skipped and listed in the result.
Their admins import them separately: see
[Move from local to shared mode](move-to-shared.md). In local mode, everything is
kept.

Before anything is written, every ledger in the file must verify and
every entry version must be valid as if you created it now. Each entry
id can exist only once on a StewarD, so importing the same file into a
second profile on the same server is refused.

**In the web UI:** on **Who read what**, under **Your data**, choose
**Import an export…** and pick the file. Imported ledgers are listed
there with their records, head and whether they still verify.

**At a terminal (local mode):** `stewardd import` creates the database
if there is none yet:

```
$ stewardd import steward-export.json
Imported 1 entry (1 version) from local.
Kept 1 ledger read-only as imported.
Import record #1 links to local record #3 (ce5ae668341e…).
Keys, grants, requests and suggestions are not imported: connect and approve your agents again.
```

**Over the API:** `POST /v1/import` with the file as the body
(`Content-Type: application/json`):

```sh
curl -s -X POST -H "Authorization: Bearer $(cat ~/.local/share/steward/admin.token)" \
  -H 'Content-Type: application/json' --data-binary @steward-export.json \
  http://127.0.0.1:7474/v1/import
```

`stewardd ledger verify` and **Who read what** check the imported
ledgers with your own: see
[Verify the ledger](verify-ledger.md#imported-ledgers). An export you
make later holds the imported ledgers too, so
`stewardd ledger verify --file` checks the whole history.

## Forget an entry

**Delete** hides an entry from your agents but keeps its history, so
the ledger can always show what a read delivered. **Forget** removes
the entry and every earlier version for good, together with any
suggestions about it (their text and the agent's reason can quote it).
Use it for something that should not be stored at all anymore.

The ledger keeps its records. A read that delivered the entry still
shows that it did, by id and version, but no longer its text:

```
01M9R0RTXS5JFHNCK05JYF1SJJ v1: text no longer stored (forgotten, or not readable for you)
```

Forgetting adds a **You · forget** record that names the entry and its
last version.

**In the web UI:** on **Profile**, choose **Forget** under the entry,
then **Forget for good**.

**At a terminal (local mode):** it asks you to type `forget`, and only
runs at a terminal, so an agent's shell tool cannot do it:

```
$ stewardd forget 01M9R0RTXVP6HMYA7Q03SRQ2PK
Entry 01M9R0RTXVP6HMYA7Q03SRQ2PK (style, user, live, 1 version(s)): "Short answers."
Forgetting removes it and every earlier version for good, with the suggestions that carry its text.
Ledger records that delivered it stay, without content. This cannot be undone.
Type forget to confirm: forget
Forgot entry 01M9R0RTXVP6HMYA7Q03SRQ2PK (1 version(s)). The ledger records it.
```

**Over the API:** `DELETE /v1/entries/{id}?version=N&forget=true`,
where `N` is the entry's current version. This also works for an entry
you deleted before, with the version its deletion created.

**Org and team entries:** their admins forget them in the same way, on
the **Organization** or team tab, or with `?forget=true` on the org
or team route. That adds no ledger record, as spaces have no ledger.

**Where the bytes go.** In local mode, SQLite overwrites the deleted
content in the database file and empties its write-ahead log right
away. If another process is reading the database at that moment, the
log is emptied at its next checkpoint instead; the API then answers
`"scrubbed": false`. In shared mode, Postgres keeps deleted rows until
its next VACUUM, and both keep them in backups made before. Copies
you exported earlier are yours to delete.

## Erase your account (shared mode)

On a shared StewarD you can remove your whole account: on **Who read
what**, under **Your data**, choose **Erase my account…**, type
`erase` and confirm. Your entries with every version, your agents and
their keys, grants, requests, suggestions and your ledger are deleted
in one go, and you are signed out. Org and team entries stay. If you
sign in again, you start with an empty account.

[Export](#in-the-web-ui) first if you want a copy. Over the
API: `POST /v1/me/erase` with the body `{"confirm": "<your owner_id>"}`
(`GET /v1/me` shows your `owner_id`).

The server keeps a line saying that your account was erased, when and
by whom, without content. As for forgetting, Postgres keeps deleted
rows until its next VACUUM, and backups until they expire.

In local mode there is no account to erase: stop `stewardd` and delete
its database folder (see [Data, backups and upgrades](../operations/data.md)).

Import your export into another StewarD: see
[Import an export](#import-an-export).

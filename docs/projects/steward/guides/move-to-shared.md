---
sidebar_position: 8
title: Move from local to shared mode
---

# Move from local to shared mode

How to take the profile you built on your own machine into a StewarD
that your organization runs in [shared mode](shared-mode.md): your
entries with their history, and your ledger as a read-only record.

You need a running shared StewarD that you can sign in to, and
`stewardd` on the machine with your local database.

## 1. Export your local profile

```sh
stewardd export --out steward-export.json
stewardd ledger verify --file steward-export.json
```

The file holds every version of your entries, your agents, grants and
ledger. Restricted entries are in it in plain text, so keep it as
carefully as the database, and delete it when you are done. Details:
[Export your data](export-your-data.md).

## 2. Import your own entries

Sign in to the shared StewarD. Your profile there must be empty: import
before you add anything.

On **Who read what**, under **Your data**, choose **Import an
export…** and pick the file. You get:

- your `user`, `workspace:` and `agent:` entries, with every version
  and their original ids and times;
- your local ledger, read-only under **Imported ledgers**, and an
  `import` record in your new ledger that names its last record and
  hash.

Org and team entries in the file are skipped, and the result says how
many: in shared mode they belong to the org and team spaces, not to
you. Over the API: `POST /v1/import` with the file as the body.

## 3. Import org and team entries (admins)

In local mode you may have written `org` and `team` entries for
yourself. In shared mode only admins write them, for everyone:

- An **org admin** opens **Organization**. While the space is empty, it
  offers **Import an export…**, which takes only the file's `org`
  entries.
- A **team admin** does the same on their team's tab, which takes only
  the file's `team` entries.

Restricted entries are not allowed in org and team spaces, so a file
with a restricted org or team entry is refused as a whole. Change that
entry to normal in your local StewarD (or delete it) and export again.
Over the API: `POST /v1/org/import` and `POST /v1/teams/{team}/import`.

If you are not an admin, send the file (or just those entries) to one,
or let the admins write the org and team entries themselves.

## 4. Connect your agents again

Keys and grants are not imported: the shared StewarD issues its own
keys, and you decide again what each agent may read.

1. On **Agents**, create a key for each agent id you use.
2. Point the clients at the shared StewarD, over HTTP or through
   `stewardd mcp --remote` for stdio-only clients:
   [Connect to a shared StewarD](connect-clients.md#connect-to-a-shared-steward).
3. Adjust each agent's grant if it should read less than the default:
   [Manage access](manage-access.md).

## 5. Check and clean up

- **Who read what** shows the ledger intact and the imported ledger as
  *intact*. An export you make now holds both, and
  `stewardd ledger verify --file` checks them offline.
- Remove StewarD from your clients' local configuration, so they stop
  starting `stewardd mcp` against the old database.
- Keep the local database as a backup for a while, or delete its
  folder (see [Data, backups and upgrades](../operations/data.md)).
  Delete `steward-export.json` too.

The import works only once per profile and does not merge. To start
over in shared mode, [erase your account](export-your-data.md#erase-your-account-shared-mode)
and import again.

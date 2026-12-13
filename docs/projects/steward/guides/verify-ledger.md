---
sidebar_position: 5
title: Verify the ledger
---

# Verify the ledger

How to check that no one changed your ledger, and how to detect that
recent records were removed. What the ledger contains is explained in
[The access ledger](../concepts/ledger.md).

## Check the chain

**Who read what** runs the check when you open it and shows "Ledger
intact" with the number of records, or where the chain is broken. At a
terminal:

```sh
stewardd ledger verify
```

```
OK: 7 records verified.
head seq 7
head hash 097864ce55769ae23d79f1b20722ed1ac9ddb628c6e66516eed73e23e7f85b32
Keep the head somewhere else; passing it back with --head-seq/--head-hash detects removal of newer records.
```

The exit status is 0 when the chain is intact and 1 when it is broken,
so you can run it from a script or a scheduled job. `--json` prints the
result as JSON:

```json
{
  "ok": true,
  "count": 7,
  "head": {
    "seq": 7,
    "hash": "097864ce55769ae23d79f1b20722ed1ac9ddb628c6e66516eed73e23e7f85b32"
  }
}
```

## What a broken chain looks like

If a record was edited, removed, reordered or inserted, verification
names the first record that no longer fits. Here someone changed the
purpose of record 2 directly in the database file:

```
BROKEN at seq 2: hash does not match the event's content (event modified)
1 records verified before the break.
```

Records before the break are still trustworthy; from the break on they
are not.

## Detect removed records

A chain cannot show that its newest records were cut off. Record the
head now and then somewhere StewarD does not control (a note, a commit,
a message to yourself), then pass it back:

```sh
stewardd ledger verify --head-seq 7 \
  --head-hash 097864ce55769ae23d79f1b20722ed1ac9ddb628c6e66516eed73e23e7f85b32
```

This passes while record 7 still exists with that hash. If the ledger
was cut back to 7 records and you had recorded a later head, it fails:

```
BROKEN at seq 8: chain ends at seq 7 but the recorded head is seq 9 (events removed)
7 records verified before the break.
```

Pass the full 64-character hash.

## Verify over the API

`GET /v1/ledger/verify` returns the same JSON, and takes `head_seq` and
`head_hash` as query parameters:

```sh
api 'http://127.0.0.1:7474/v1/ledger/verify?head_seq=7&head_hash=097864ce55769ae23d79f1b20722ed1ac9ddb628c6e66516eed73e23e7f85b32'
```

(`api` is the helper from [Manage agent access](manage-access.md).)
`GET /v1/ledger` lists the records, filtered with `agent`, `entry`,
`kind` (`read`, `check` or `export`), `from` and `to`.

To check a copy of your ledger somewhere else, export it and run
`stewardd ledger verify --file`; see
[Export your data](export-your-data.md#check-an-export-offline).

## In shared mode

`stewardd ledger verify` reads a local database only. In shared mode,
each user verifies their own ledger in **Who read what**, or with
`GET /v1/ledger/verify` while signed in.

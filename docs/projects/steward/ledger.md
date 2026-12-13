---
sidebar_position: 5
title: The access ledger
---

# The access ledger

Every resolve writes one access event, and every `check_outcome` one
check record. Events form one hash chain per
owner: each event's hash covers its content and the previous event's
hash. The exact format is in [spec/ledger.md](https://github.com/vibed-project/StewarD/blob/main/spec/ledger.md) and the
reasoning in [ADR-0004](adr/ADR-0004-ledger-hash-chain.md).

## What a record contains

Agent id, whether its identity was verified (an approved client key),
the decision (`delivered`, `pending` or `denied`), the client key and
grant used, client name, session, workspace, purpose, time, and the
`{id, version}` of every entry delivered. Refused reads are recorded too.
Check records name the expectation's `{id, version}`, pass or fail and
the number of problems, and have no decision. Records never contain
entry text or an agent's result. Records written before M2 have no
decision or key, reads have no kind, and all of them still verify. The UI looks up what a
version said in the entry history.

## Verifying

```sh
stewardd ledger verify
```

```
OK: 42 records verified.
head seq 42
head hash 58514353b7b6077bcf50ba196b3d991ff8ffd53c5ceeff6fae586436b7852d64
```

Verification fails, with exit status 1, when a record was edited,
removed, reordered or inserted:

```
BROKEN at seq 17: hash does not match the event's content (event modified)
```

The **Who read what** tab runs the same check and shows the head.
`stewardd ledger verify` reads the local database; in
[shared mode](shared-mode.md) each user verifies their own ledger in
that tab.

## Keep the head somewhere else

A chain shows changes inside it. It cannot show that the newest records
were cut off, or that someone with write access to the file rebuilt the
whole chain from scratch. To detect that, record the head now and then
somewhere StewarD does not control (a note, a commit, a message to
yourself), and check against it later:

```sh
stewardd ledger verify --head-seq 42 \
  --head-hash 58514353b7b6077bcf50ba196b3d991ff8ffd53c5ceeff6fae586436b7852d64
```

Pass the full 64-character hash. This fails if record 42 is missing or no longer has that hash.

## Append-only

The database refuses updates and deletes on the ledger table. Someone who
can write the file can remove that protection; the hash chain is what
makes the change visible.

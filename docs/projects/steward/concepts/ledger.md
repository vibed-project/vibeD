---
sidebar_position: 4
title: The access ledger
---

# The access ledger

Every `resolve` (and every read of the `steward://profile/resolved`
resource) writes one record, and so does every `check_outcome`. Refused
reads are recorded too. The **Who read what** tab shows them; this page
explains what they contain and why you can trust them.

## What a record contains

A delivered read by Claude Code:

```json
{
  "id": "01M9QR55ZQ735DSZJ9Y1CGYDHY",
  "seq": 2,
  "ts": "2026-12-13T13:05:59.287Z",
  "agent_id": "claude-code",
  "identity_verified": true,
  "client": "claude-code",
  "session_id": "01M9QR55ZPYENKVW2NDPT4YTFP",
  "workspace_id": "",
  "purpose": "fix the failing invoice test",
  "decision": "delivered",
  "key_id": "01M9QR4TTDWE8K9SKWBPKBHTB7",
  "grant_id": "01M9QR55YPB0C8F9SWWG8T0SCT",
  "entries": [
    { "id": "01M9QR4KCHW2SPHGS4R6FCPGHP", "version": 1 },
    { "id": "01M9QR4KDBZSQGWKCY7ZDAVWA9", "version": 1 },
    { "id": "01M9QR4KE71BDJBJDKZ4T8Y9SZ", "version": 1 },
    { "id": "01M9QR4KEMZX1N5VK5VRNVRAKQ", "version": 1 }
  ],
  "prev_hash": "72286db46d458cdaf7c55c9dfeb45d2e554a21acd1f5f148871d936721ef8c58",
  "hash": "ed1f66c16c60a5da97b7bc3754154c603d2dc5f245169426da6eaeb9611ccec0"
}
```

- **Who:** the agent id, whether its identity was verified (an approved
  key), the key and grant used, and the client name and session the
  client reported.
- **Why:** the purpose the agent gave. Client names and purposes are
  self-reported and shown for information only.
- **What:** the decision (`delivered`, `pending` or `denied`) and the
  `{id, version}` of every entry delivered. The UI looks up what a
  version said in the entry history.

A check record has `"kind": "check"`, names the expectation's
`{id, version}`, and has `outcome` (`pass` or `fail`) and
`error_count` instead of a decision:

```json
{
  "seq": 3,
  "agent_id": "claude-code",
  "purpose": "check_outcome",
  "entries": [{ "id": "01M9QR4KE71BDJBJDKZ4T8Y9SZ", "version": 1 }],
  "kind": "check",
  "outcome": "fail",
  "error_count": 1
}
```

When you export your data or forget an entry, that is recorded too, as
your own record rather than an agent's. Its `agent_id` is `@owner`,
which no agent can have, and its `client` is `rest` (web UI or API) or
`cli`. An export record has `"kind": "export"` and names no entries; a
forget record has `"kind": "forget"` and names the forgotten entry's
last `{id, version}`. An import record has `"kind": "import"`, names no
entries, and carries `import_head`: the owner, `seq` and `hash` of the
last record of the ledger that came with the file. That ledger is kept
read-only beside yours, unchanged, so its hashes still verify, and the
import record links your new chain to it
([Import an export](../guides/export-your-data.md#import-an-export)).
An export:

```json
{
  "seq": 3,
  "agent_id": "@owner",
  "client": "cli",
  "purpose": "export",
  "entries": [],
  "kind": "export"
}
```

Records **never** contain entry text or an agent's result. That is why
forgetting an entry needs no change to the chain: records that
delivered it keep its id and version, and only the text is gone.

## The hash chain

Each record's `hash` covers its content and the previous record's
hash (`prev_hash`), so the records form one chain per owner (in local
mode, you; in shared mode, each user). Changing, removing, reordering
or inserting a record breaks the chain from that point on, and
verification says where.

The database also refuses updates and deletes on the ledger table.
Someone who can write the database file can remove that protection; the
hash chain is what makes the change visible.

## What a chain cannot show

A chain shows changes inside it. It cannot show that the newest records
were cut off, or that someone with write access rebuilt the whole chain
from scratch. To detect that, keep a copy of the **head** (the last
record's `seq` and `hash`) somewhere StewarD does not control, and
check against it later. [Verify the ledger](../guides/verify-ledger.md)
shows how.

## Which reads are not recorded

In shared mode, a request with no key or an unknown key belongs to no
user, so no user's ledger records it. The server logs it without the
presented value. Everything else is recorded, whatever the decision.

The exact record format is in
[spec/ledger.md](https://github.com/vibed-project/StewarD/blob/main/spec/ledger.md).

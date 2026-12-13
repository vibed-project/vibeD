---
sidebar_position: 6
title: Security model
---

# Security model (local mode)

What StewarD protects in local mode, and what it does not. The decisions
behind it are [ADR-0006](adr/ADR-0006-local-client-keys.md) (client
keys), [ADR-0007](adr/ADR-0007-grants-and-consent.md) (grants and
consent) and [ADR-0008](adr/ADR-0008-local-admin-token.md) (admin token).

## What it protects

| Threat | Protection |
|---|---|
| A new MCP client silently reads your profile | It gets nothing until you approve its key; every attempt is in the ledger |
| A client claims to be an agent you approved | Access follows the key, not the name; a key used under another agent id is refused |
| An approved agent keeps reading after you change your mind | Revoking a grant, key or agent applies to the next read, also in a running client |
| An agent reads more than you meant | Grants limit categories and scopes; restricted entries need an explicit grant |
| An agent approves itself over the REST API | Every `/v1` call needs the admin token |
| An agent approves itself with the CLI | `agents approve` and `agents add` refuse without a terminal and need the fingerprint or agent id typed |
| A web page in your browser calls StewarD | Loopback-only Host check (DNS rebinding) and cross-origin protection on the API, MCP and UI |
| Someone edits or removes ledger records | The hash chain detects it; keep the head hash elsewhere to detect removal of the newest records ([ledger.md](ledger.md)) |
| An agent rewrites your profile | Agents can only suggest changes; nothing is written until you approve, and approved entries are marked with the proposing agent |
| An agent learns about entries it may not read through proposals or checks | Both only accept entries the agent's grant covers; refusals look the same as for entries that do not exist |
| Agent results end up in the ledger | `check_outcome` records only the outcome and error count, never the result |
| Key or token in the database leaks | Only SHA-256 hashes of client keys are stored; the admin token lives in its own 0600 file |

## What it does not protect

Local mode runs as your OS user, and so do your agents. Code running as
you can:

- read the key files, the admin token and the database file directly;
- start `stewardd` with any key file it can read;
- drive a pseudo-terminal to answer the CLI's prompts.

So the protections above stop accidental, careless or overly helpful
agents, not malicious code running as you. For real separation, run
agents as a different OS user, in a sandbox without access to your
StewarD files, or connect them to a shared StewarD
([shared mode](shared-mode.md), preview), where people sign in through
OIDC and agents use keys issued per user or hiveD run tokens.

Two practical consequences:

- **Key files are credentials.** Do not copy them between machines or
  commit them. Give each client install its own `--key-file` if you use
  the same agent id more than once.
- **The `stewardd ui` link logs you in.** Do not paste it anywhere. To
  rotate the admin token, delete `admin.token` next to the database and
  restart `serve`.

## What StewarD records

The ledger records every read, including refused ones: agent id, the
client name and session the client reported, purpose, time, decision,
the key and grant used, and the ids and versions of the entries
delivered. It never contains entry text. Client names and purposes are
self-reported and shown for information only.

StewarD makes no outbound network calls and sends no telemetry.

---
sidebar_position: 1
title: CLI
---

# CLI reference

Everything StewarD does is one binary, `stewardd`. `stewardd help`
prints a summary; every command takes `-h` for its flags.

| Command | Does |
|---|---|
| [`serve`](#serve) | Runs the web UI, REST API and MCP over HTTP |
| [`mcp`](#mcp) | Runs MCP over stdio for one client, or relays to a shared StewarD |
| [`ui`](#ui) | Prints the link that logs you in to the web UI |
| [`agents`](#agents) | Lists, approves, adds and revokes agents |
| [`rules`](#rules) | Lists, adds and revokes approval rules for an agent's suggestions |
| [`ledger verify`](#ledger-verify) | Recomputes the ledger hash chain, in the database or in an export file |
| [`export`](#export) | Writes all your data as one JSON file |
| [`import`](#import) | Brings an export into an empty profile |
| [`forget`](#forget) | Removes one entry and every version of it for good |
| `version` | Prints version, commit and build date |

**Exit status:** 0 on success, 1 on an error (and when
`ledger verify` finds a broken chain), 2 on a usage error such as an
unknown flag.

**`--db PATH`** is accepted by `serve`, `mcp`, `ui`, `agents`, `rules`,
`ledger verify`, `export`, `import` and `forget` and names the local database file. The default is
`$XDG_DATA_HOME/steward/steward.db`, otherwise
`~/Library/Application Support/steward/steward.db` on macOS and
`~/.local/share/steward/steward.db` elsewhere. The admin token is the
file `admin.token` in the same directory.

## serve

```
stewardd serve  [--db PATH] [--addr 127.0.0.1:7474]
stewardd serve  --config steward.yaml
```

| Flag | Default | Meaning |
|---|---|---|
| `--addr` | `127.0.0.1:7474` | Listen address. Must be loopback (`127.0.0.1`, `::1`, `localhost`) in local mode. |
| `--config` | | Configuration file. Required for shared mode; see [Configuration](configuration.md#configuration-file). |
| `--db` | see above | Local mode database. Refused in shared mode. |

`--addr` and `--config` cannot be combined; set `listen` in the file.
Serves `/` (web UI), `/v1/` (REST API), `/mcp` (MCP over streamable
HTTP), `/healthz` and `/readyz`. Logs to stderr. Stops on `SIGINT` or
`SIGTERM`.

```
$ stewardd serve --addr 0.0.0.0:7474
stewardd: --addr "0.0.0.0:7474" is not a loopback address; local mode has no authentication, so it only listens on 127.0.0.1, ::1 or localhost
```

## mcp

```
stewardd mcp  --agent ID [--workspace ID] [--key-file PATH] [--db PATH]
stewardd mcp  --remote URL --key-file PATH [--workspace ID]
```

| Flag | Meaning |
|---|---|
| `--agent` | Agent id of this client. Required without `--remote`. Letters, digits and `. _ : -`, at most 128. |
| `--workspace` | Workspace id, so `workspace:<id>` entries apply. |
| `--key-file` | The client key file. Default `<config dir>/steward/keys/<agent>.key`. Created on first run in local mode. With `--remote`, required, and must hold a key issued by the shared StewarD. |
| `--remote` | URL of a shared StewarD (`https://`, or `http://` for localhost). Relays stdio to `<URL>/mcp` instead of opening a database. Refuses `--agent` and `--db`. |
| `--db` | Local database. |

stdout carries the MCP protocol; status messages go to stderr, for
example:

```
stewardd: key 879f-16ba-de9c-401a for agent "claude-code" was created in /home/mara/.config/steward/keys/claude-code.key and waits for approval. Run `stewardd ui` and approve this fingerprint.
stewardd: key 879f-16ba-de9c-401a for agent "claude-code" is approved.
```

`<config dir>` is `$XDG_CONFIG_HOME`, otherwise `~/.config` on Linux and
`~/Library/Application Support` on macOS.

## ui

```
stewardd ui  [--db PATH] [--addr 127.0.0.1:7474] [--open]
```

Prints `http://<addr>/#login=<admin token>` on stdout. `--open` also
opens it in the default browser (`open` on macOS, `xdg-open`
elsewhere). `stewardd serve` must be running with the same `--db` and
`--addr`. Creates the admin token if it does not exist yet.

## agents

Acts on the local database only. In shared mode, use the web UI.

```
stewardd agents list    [--db PATH] [--json]
stewardd agents approve AGENT [--db PATH]
stewardd agents add     AGENT [--db PATH]
stewardd agents revoke  AGENT [--key FINGERPRINT] [--db PATH]
```

| Subcommand | Does |
|---|---|
| `list` | A table of agents: status, keys, grant categories, reads, refused reads, last seen. `--json` prints all details. |
| `approve AGENT` | Asks you to type the fingerprint of a waiting key and approves that key with the default grant. |
| `add AGENT` | Asks you to type the agent id again, then creates an approved key for an HTTP client with the default grant and prints it once. |
| `revoke AGENT` | Revokes all keys, the grant and the approval rule of the agent. With `--key FINGERPRINT`, only that key. |

`approve` and `add` need you at a terminal and refuse otherwise:

```
stewardd: this needs you at a terminal: run it yourself, not through an agent or a pipe
```

Examples of each are in the [Quickstart](../quickstart.md#4-approve-the-agent),
[Connect MCP clients](../guides/connect-clients.md#connect-over-http) and
[Manage agent access](../guides/manage-access.md).

## rules

An approval rule lets an agent's suggestions be approved without asking
you, within limits you set: one agent, `create` and/or `update` (never
delete), `style`, `preference`, `context` or `expectation` entries
(never boundaries), entries that are not restricted, and at most a
daily number. An agent has at most one rule; a new one replaces it.
Acts on the local database only. The web UI's **Agents** tab sets the
same rules, also in shared mode, and **Suggestions** undoes a change
a rule made.

A suggestion the rule covers is approved the moment the agent makes
it, and the agent is told so. Anything else, and anything beyond the
daily number, waits for you as before.

```
stewardd rules list   [AGENT] [--db PATH] [--json]
stewardd rules add    AGENT --categories LIST [--kinds create,update] [--scopes agent]
                      [--daily-cap 10] [--expires-in DURATION] [--db PATH]
stewardd rules revoke AGENT [--db PATH]
```

| Subcommand | Does |
|---|---|
| `list` | A table of rules, newest first, revoked and expired ones included: status, kinds, categories, scopes, approvals in the last 24 hours against the cap, expiry, last use. `--json` prints all details. |
| `add AGENT` | Shows what the rule allows, asks you to type the agent id again, then makes it the agent's rule. |
| `revoke AGENT` | Revokes the agent's rule. Its suggestions wait for you again. |

| Flag of `add` | Default | Values |
|---|---|---|
| `--categories` | (required) | `style`, `preference`, `context`, `expectation`, comma-separated |
| `--kinds` | `create,update` | `create`, `update` |
| `--scopes` | `agent` | `agent` (the agent's own scope), `workspace:*`, `user` |
| `--daily-cap` | `10` | 1 to 50 approvals in any 24 hours |
| `--expires-in` | none | A duration such as `30d` or `12h` |

`add` needs you at a terminal, like `agents approve`, so an agent
cannot approve its own suggestions in advance:

```
$ stewardd rules add codex --categories style,preference
Suggestions from "codex" will be approved without asking you if they
  - create or update an entry
  - of category style or preference
  - in its own scope (agent:codex)
  - that is not restricted,
up to 10 in any 24 hours. Boundaries and deletes always wait for you.

This replaces the agent's current rule, if it has one.
Type the agent id again to confirm: codex
Rule 01M9RCFN066GJ7MK8F1XMGS8J1 is active for "codex"; stewardd rules revoke codex ends it.

$ stewardd rules list
AGENT  STATUS  KINDS           CATEGORIES         SCOPES  LAST 24H  EXPIRES  LAST USED
codex  active  create, update  style, preference  agent   0/10      -        -
```

With `--scopes` including `user`, `add` warns first: a `user` entry
reaches every agent, so whatever this agent is told can change what
your other agents see.

## ledger verify

```
stewardd ledger verify  [--db PATH | --file EXPORT] [--head-seq N --head-hash HEX] [--json]
```

| Flag | Meaning |
|---|---|
| `--file` | Verify every chain in an export file instead of the database, offline. Not with `--db`. |
| `--head-seq`, `--head-hash` | A head you recorded earlier. Verification fails if that record is missing or has another hash. Give both; the hash is 64 hex characters. |
| `--json` | Print `{"ok", "count", "head": {"seq", "hash"}}`, or `broken_seq` and `reason` when broken, plus `imported`: one result per imported ledger with `owner_id` and `imported_at`. |

Verifies your ledger and every ledger you imported, and that each
import record names exactly the imported ledger it brought in. Exit
status 1 if a chain is broken. Reads the local database or an
export file, never a server. With `--file`, `--json` prints `{"ok",
"owner_id", "space", "chains": [...]}` with one result per chain, and
the recorded head applies to the file's own ledger. See
[Verify the ledger](../guides/verify-ledger.md) and
[Export your data](../guides/export-your-data.md#check-an-export-offline).

## export

```
stewardd export  [--db PATH] [--out FILE]
```

| Flag | Meaning |
|---|---|
| `--out` | Write to this file, created with mode 0600; it must not exist. Default: stdout. |

Writes the `steward-export/1` document of the local database: every
entry version, keys (without hashes), grants, requests, suggestions and
the ledger. Appends an `export` record to the ledger first, so the file
ends with it. With `--out`, prints a summary on stderr. See
[Export your data](../guides/export-your-data.md).

## import

```
stewardd import  FILE [--db PATH]
```

Imports a `steward-export/1` file into the local profile, which must
have no entries and no earlier import; creates the database if there is
none. Checks every ledger in the file and every entry version first,
then writes entries with all versions, keeps the file's ledgers
read-only, and adds an `import` record. Keys, grants, requests and
suggestions are not imported. See
[Import an export](../guides/export-your-data.md#import-an-export).

## forget

```
stewardd forget  ENTRY_ID [--db PATH]
```

Shows the entry and asks you to type `forget`. It refuses without a
terminal, like `agents approve`. Removes the entry (live or deleted),
every version and the suggestions about it, adds a `forget` record to
the ledger and empties SQLite's write-ahead log. See
[Forget an entry](../guides/export-your-data.md#forget-an-entry).

## version

```
$ stewardd version
stewardd dcf4981 (commit dcf498173eeddda527b30aea9e0e145897b448a5, built 2026-12-13T13:05:08Z)
```

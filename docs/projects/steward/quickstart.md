---
sidebar_position: 2
title: Quickstart
---

# Quickstart

This page runs StewarD in local mode: one user, one machine, a SQLite
database in your home directory, and the web UI on loopback.

## Build and start

```sh
git clone https://github.com/vibed-project/StewarD.git && cd StewarD
make build                      # builds bin/stewardd (needs podman; no host Go)
cp bin/stewardd ~/.local/bin/   # or anywhere on your PATH
stewardd serve                  # UI, REST API and MCP on http://127.0.0.1:7474
stewardd ui                     # in another terminal: prints the link that logs you in
```

The link `stewardd ui` prints logs you in to the web UI; do not paste it
anywhere (`stewardd ui --open` opens it in your browser).

## Add entries

Open the link and add a few entries on the **Profile** tab, for example:

| Category | Applies to | Text |
|---|---|---|
| boundary | All my agents | Never push to main. Open a pull request instead. |
| style | All my agents | Short answers. Lead with the result. |
| style | One agent: `codex` | Detailed reviews with file and line references. |
| expectation | All my agents | Done means tests pass and docs are updated. |

Expectations and boundaries can also have a typed form, such as a
checklist or a list of forbidden actions; see
[Entries, grants and suggestions](entries.md).

## Connect an agent

For Claude Code:

```sh
claude mcp add steward -- stewardd mcp --agent claude-code
```

Other clients are in [Connecting MCP clients](connecting-clients.md).

**A new agent gets nothing until you approve it.** On its first start
the client creates its own key and tells you its fingerprint (in its
StewarD answer, and on stderr). Open the **Agents** tab, check that the
fingerprint matches, and approve it, choosing what it may read. From then
on the agent calls `resolve` with a purpose and receives the entries you
granted.

## See who read what

The **Who read what** tab shows every read, including refused ones, with
the exact entry versions delivered, and every check an agent ran.
Revoking an agent or its grant takes effect on its very next read. To
verify the ledger from a terminal:

```sh
stewardd ledger verify
```

See [The access ledger](ledger.md).

## Commands

```
stewardd serve  [--db PATH] [--addr 127.0.0.1:7474]
stewardd serve  --config steward.yaml  # shared mode (preview), see shared-mode.md
stewardd ui     [--db PATH] [--addr 127.0.0.1:7474] [--open]
stewardd mcp    --agent ID [--workspace ID] [--key-file PATH] [--db PATH]
stewardd mcp    --remote URL --key-file PATH [--workspace ID]   # shared StewarD
stewardd agents list [--json]
stewardd agents approve AGENT          # asks you to type the fingerprint
stewardd agents add AGENT              # key for an HTTP client, shown once
stewardd agents revoke AGENT [--key FINGERPRINT]
stewardd ledger verify [--db PATH] [--head-seq N --head-hash HEX] [--json]
stewardd version
```

The database defaults to `~/Library/Application Support/steward/steward.db`
on macOS and `$XDG_DATA_HOME/steward/steward.db` (or
`~/.local/share/steward/steward.db`) elsewhere. The admin token for the
UI and REST API (`admin.token`) sits next to it; client keys are in
`~/Library/Application Support/steward/keys/` (macOS) or
`$XDG_CONFIG_HOME/steward/keys/`. All of them are readable by you only.

`serve` listens on loopback only, needs the admin token for `/v1`, and
rejects requests from web pages (cross-origin and DNS-rebinding checks).

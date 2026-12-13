---
sidebar_position: 4
title: Connecting MCP clients
---

# Connecting MCP clients

Every client has an **agent id**: `claude-code`, `codex`, `cursor`,
`claude-desktop`. It decides which `agent:<id>` entries the client can
receive, it is what you approve and grant, and it labels the client's
reads in the ledger. Pick one id per agent and keep it stable.

**A new client gets nothing until you approve it.** What a client
receives is decided by its client key and your grant, never by the name
it reports (see [ADR-0006](adr/ADR-0006-local-client-keys.md)).

There are two ways to connect.

| | stdio (recommended) | Streamable HTTP |
|---|---|---|
| How | The client launches `stewardd mcp` | The client calls a running `stewardd serve` |
| Key | Created on first start in a key file | Created by you (`stewardd agents add`, or the Agents tab) |
| Agent id | `--agent` flag, must match the key | Taken from the key |
| Workspace | `--workspace` flag | `X-Steward-Workspace` header |
| Needs `serve` running | No (only for the UI) | Yes |

All processes share one database file, so stdio clients and the UI see
the same profile, agents and ledger.

## First connect and approval (stdio)

1. Add StewarD to the client (examples below) and start the client.
2. On its first start, `stewardd mcp` creates a key in
   `~/Library/Application Support/steward/keys/<agent>.key` (macOS) or
   `$XDG_CONFIG_HOME/steward/keys/<agent>.key`, readable by you only,
   and registers it as waiting for approval.
3. The agent's first `resolve` returns nothing and a message with the
   key **fingerprint**, for example `6ec4-185d-6af3-4c5d`. Most agents
   show you that message; `stewardd mcp` also prints it on stderr.
4. Run `stewardd ui`, open the link, and go to **Agents**. Approve the
   key whose fingerprint matches, and choose what the agent may read.
   At a terminal you can also run `stewardd agents approve <agent>` and
   type the fingerprint.
5. The agent's next `resolve` returns what you granted.

If you use the same agent id on several machines or in several installs,
give each its own key file with `--key-file`, so you approve, and can
revoke, each one separately.

## HTTP clients

Create a key for the client in the **Agents** tab ("Connect a client
over HTTP") or with `stewardd agents add <agent>` at a terminal. The key
is shown once; StewarD keeps only its hash. It is approved with the
default grant. The client sends it on every request:

```
Authorization: Bearer stwd_...
```

`X-Steward-Agent` is not needed; if sent, it is only a label for reads
without a valid key.

## A shared StewarD

If your organization runs StewarD in [shared mode](shared-mode.md)
(preview), you do not run `stewardd serve` yourself. Create a key per
agent on the shared StewarD's **Agents** page, then point HTTP clients
at `<public_url>/mcp` with that key, or start stdio-only clients with
`stewardd mcp --remote <public_url> --key-file <file>`. See
[Connecting agents](shared-mode.md#connecting-agents).

The client configuration formats below were current when this was
written; check your client's documentation if one has changed.

## Claude Code

```sh
claude mcp add steward -- stewardd mcp --agent claude-code
# with a workspace
claude mcp add steward -- stewardd mcp --agent claude-code --workspace kontor
# over HTTP instead, with a key from `stewardd agents add claude-code`
claude mcp add --transport http steward http://127.0.0.1:7474/mcp --header "Authorization: Bearer stwd_..."
```

## Codex CLI

`~/.codex/config.toml`:

```toml
[mcp_servers.steward]
command = "stewardd"
args = ["mcp", "--agent", "codex"]
```

## Claude Desktop

`~/Library/Application Support/Claude/claude_desktop_config.json`:

```json
{
  "mcpServers": {
    "steward": {
      "command": "/Users/you/.local/bin/stewardd",
      "args": ["mcp", "--agent", "claude-desktop"]
    }
  }
}
```

Desktop apps often do not inherit your shell `PATH`; use the full path to
`stewardd`.

## Cursor

`~/.cursor/mcp.json`:

```json
{
  "mcpServers": {
    "steward": { "command": "stewardd", "args": ["mcp", "--agent", "cursor"] }
  }
}
```

## Any other client, or a quick test

The MCP Inspector:

```sh
npx @modelcontextprotocol/inspector stewardd mcp --agent inspector
```

## What the agent sees

- Tool **`resolve(purpose)`**: the profile you granted as structured data
  and as text grouped by category, boundaries first, plus the decision
  (`delivered`, `pending` or `denied`). When nothing is delivered, the
  text says what you need to do. The purpose is recorded, so ask agents
  to state it plainly ("write release notes").
- Tool **`request_access(categories, reason)`**: asks you for more
  categories. It grants nothing; the request waits in the Agents tab.
- Tool **`propose_update(kind, target_entry_id?, target_version?, entry?, reason)`**:
  suggests a new entry, a change or a deletion. Nothing changes until you
  decide in the Suggestions tab. Only approved agents with a grant can
  propose, and only for entries they can see.
- Tool **`check_outcome(expectation_id, result)`**: checks the agent's
  result against a typed expectation, for example
  `{"done": ["tests", "docs"]}` for a checklist, and returns what is
  missing. The ledger records the outcome, never the result.
- Resource **`steward://profile/resolved`**: the same view as `resolve`;
  reads are recorded with purpose `resource:read`.
- Server instructions ask the agent to call `resolve` at the start of a
  task, to treat boundaries as hard constraints, to tell you when it is
  waiting for approval instead of retrying, to suggest lasting changes
  with `propose_update`, and to check its result with `check_outcome`
  before reporting a task done. Whether a client follows
  server instructions is up to the client; you can also add "call
  steward's resolve tool first" to the client's own instructions.

## Revoking

In the Agents tab, revoke an agent's grant (it keeps its key, and you can
grant again later), a single key, or the whole agent. From a terminal:
`stewardd agents revoke <agent>` or `--key <fingerprint>`. The agent's
next read gets nothing; a running client does not need to restart.

## Using a different database

Pass `--db PATH` to every command (the clients' `mcp` entries, `serve`,
`ui` and `agents`) to keep a separate profile, for example for testing.
The admin token lives next to that database. Set `XDG_CONFIG_HOME` or
`--key-file` to keep test keys apart too.

---
sidebar_position: 1
title: Connect MCP clients
---

# Connect MCP clients

This guide connects an MCP client (Claude Code, Codex, Claude Desktop,
Cursor or any other) to a local StewarD and gets it approved. For a
StewarD your organization runs, see
[Connect to a shared StewarD](#connect-to-a-shared-steward).

## Choose how the client connects

| | stdio (recommended) | Streamable HTTP |
|---|---|---|
| How | The client launches `stewardd mcp` | The client calls a running `stewardd serve` at `http://127.0.0.1:7474/mcp` |
| Key | Created on first start, in a key file | Created by you, shown once |
| Approval | You approve the fingerprint once | Approved when you create it |
| Agent id | `--agent` flag | Taken from the key |
| Workspace | `--workspace` flag | `X-Steward-Workspace` header |
| Needs `serve` running | No (only for the UI) | Yes |

Pick one agent id per client and keep it stable: `claude-code`,
`codex`, `claude-desktop`, `cursor`. See
[Agents, keys and grants](../concepts/access.md).

## Connect over stdio

### 1. Add StewarD to the client

**Claude Code**

```sh
claude mcp add steward -- stewardd mcp --agent claude-code
# for one workspace, so workspace:billing entries apply
claude mcp add steward -- stewardd mcp --agent claude-code --workspace billing
```

**Codex CLI**, in `~/.codex/config.toml`:

```toml
[mcp_servers.steward]
command = "stewardd"
args = ["mcp", "--agent", "codex"]
```

**Claude Desktop**, in
`~/Library/Application Support/Claude/claude_desktop_config.json`
(desktop apps often do not inherit your shell `PATH`, so use the full
path to `stewardd`):

```json
{
  "mcpServers": {
    "steward": {
      "command": "/Users/mara/.local/bin/stewardd",
      "args": ["mcp", "--agent", "claude-desktop"]
    }
  }
}
```

**Cursor**, in `~/.cursor/mcp.json`:

```json
{
  "mcpServers": {
    "steward": { "command": "stewardd", "args": ["mcp", "--agent", "cursor"] }
  }
}
```

**Any other client:** run `stewardd mcp --agent <id>` as a stdio MCP
server. To try StewarD without a client, use the MCP Inspector:

```sh
npx @modelcontextprotocol/inspector stewardd mcp --agent inspector
```

These configuration formats were current when this was written; check
your client's documentation if one has changed.

### 2. Start the client and note the fingerprint

On its first start, `stewardd mcp` creates a key file, registers the
key as waiting for approval and says so on stderr (many clients show it
in their MCP log):

```
stewardd: key 879f-16ba-de9c-401a for agent "claude-code" was created in /home/mara/.config/steward/keys/claude-code.key and waits for approval. Run `stewardd ui` and approve this fingerprint.
```

The agent's first `resolve` returns nothing and the same fingerprint,
which most agents pass on to you.

### 3. Approve it

Run `stewardd ui`, open the link, go to **Agents**, and under **Waiting
for your approval** choose **Review and approve** on the key whose
fingerprint matches. Choose what the agent may read and save. Or, at a
terminal:

```sh
stewardd agents approve claude-code
```

The command asks you to type the fingerprint and approves only a key
that matches. It refuses to run without a terminal, so an agent cannot
run it for itself.

### 4. Check that it works

Ask the agent to call StewarD's `resolve` tool. The answer now starts
with `decision delivered` and lists your entries. On its next start the
client logs:

```
stewardd: key 879f-16ba-de9c-401a for agent "claude-code" is approved.
```

## Connect over HTTP

Use HTTP for clients that cannot launch a process, or that run
somewhere `stewardd` is not installed. `stewardd serve` must be
running.

1. Create a key in **Agents** under **Connect a client over HTTP**, or
   at a terminal:

   ```sh
   stewardd agents add codex
   ```

   ```
   This creates an approved key for "codex" with the default grant (all categories except restricted entries).
   Type the agent id again to confirm: codex

   Key for "codex" (fingerprint 989f-89ce-671a-b0ec). StewarD keeps only a hash; copy it now:

     stwd_ovpbygeodiarsydoi246s6oth2akfdtwgpknbgzhhybygwsjy2fa

   Send it with every request to /mcp as:  Authorization: Bearer <key>
   ```

2. Configure the client to send it. For Claude Code:

   ```sh
   claude mcp add --transport http steward http://127.0.0.1:7474/mcp \
     --header "Authorization: Bearer stwd_..."
   ```

   Add `--header "X-Steward-Workspace: billing"` to select a workspace.

The key decides the agent id. An `X-Steward-Agent` header is not
needed; if sent, it only labels reads that come without a valid key.

## Connect to a shared StewarD

If your organization runs StewarD in shared mode, you do not run
`stewardd serve` yourself, and keys are not created on first connect.

1. Sign in to the shared StewarD, open **Agents**, and under **Connect
   an agent** create a key for the agent id. It is shown once.
2. For HTTP clients, point them at `<public URL>/mcp` with the key:

   ```sh
   claude mcp add --transport http steward https://steward.example.org/mcp \
     --header "Authorization: Bearer stwd_..."
   ```

3. For clients that only speak stdio, save the key in a file only you
   can read and let `stewardd mcp --remote` relay to the service:

   ```sh
   mkdir -p ~/.config/steward/keys
   install -m 600 /dev/null ~/.config/steward/keys/claude-code.key
   # paste the key (stwd_...) into that file with an editor, then:
   claude mcp add steward -- stewardd mcp --remote https://steward.example.org \
     --key-file ~/.config/steward/keys/claude-code.key
   ```

   `--remote` needs `--key-file`, accepts `--workspace`, and refuses
   `--agent` and `--db`: the key decides the agent, and no local
   database is opened. If the service cannot be reached or refuses a
   request, the client gets an error saying why, also on stderr.

## Troubleshooting

| You see | Meaning and fix |
|---|---|
| `decision pending` | The key waits for approval. Approve the fingerprint in **Agents**. |
| `decision denied`, "No client key was presented" | An HTTP client sent no `Authorization` header. |
| `decision denied`, "The user revoked this client key" | The key was revoked, which is final. Over stdio, delete the key file and restart the client to register a new key, then approve it. Over HTTP, create a new key. |
| `the key in <file> belongs to agent "x", not "y"` on stderr | The key file was created for another agent id. Use `--key-file` with another path. |
| The agent never calls `resolve` | Whether a client follows server instructions is up to the client. Add "call steward's resolve tool first" to the client's own instructions. |
| `cannot reach StewarD at https://…/mcp` from `--remote` | The shared service is down, or the URL is wrong. |
| The client says it cannot start the server | It cannot find `stewardd` on its `PATH`. Use the full path. |

## Several machines or installs

If you use the same agent id in several places, give each its own key
file with `--key-file`, so you approve, and can revoke, each one
separately. Do not copy key files between machines; they are
credentials.

## A separate profile for testing

Pass `--db PATH` to every command (the clients' `mcp` entries, `serve`,
`ui` and `agents`) to keep a separate profile. The admin token lives
next to that database. Set `XDG_CONFIG_HOME` or `--key-file` to keep
test keys apart too.

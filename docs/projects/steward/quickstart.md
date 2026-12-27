---
sidebar_position: 3
title: Quickstart
---

# Quickstart

This page runs StewarD in local mode (one user, one machine), adds a few
entries, connects Claude Code, approves it, and shows the read in the
ledger. You need `stewardd` on your `PATH` ([Install](install.md)) and,
for step 3, [Claude Code](https://docs.anthropic.com/en/docs/claude-code).
Any other MCP client works too; see
[Connect MCP clients](guides/connect-clients.md).

:::tip See it work first
The [stack demo](https://vibed.run/docs/getting-started/try-the-stack)
has a chapter for StewarD. A narrow grant, a suggestion from an agent, a revocation, and the ledger
that records them. You need no MCP client.

```bash
git clone https://github.com/vibed-project/vibeD.git
vibeD/demo/demo.sh up steward
vibeD/demo/demo.sh down    # removes it again
```

It needs Podman or Docker with Compose, curl and jq.
:::

## 1. Start StewarD

```sh
stewardd serve
```

```
time=2026-12-13T14:05:27.784+01:00 level=INFO msg="stewardd serving" mode=local url=http://127.0.0.1:7474 mcp=http://127.0.0.1:7474/mcp db=/home/mara/.local/share/steward/steward.db admin_token=/home/mara/.local/share/steward/admin.token version=dcf4981
```

`serve` creates the database on first start and serves the web UI, the
REST API (`/v1`) and MCP over HTTP (`/mcp`) on loopback only. Leave it
running. In a second terminal, get the link that logs you in:

```sh
stewardd ui
```

```
http://127.0.0.1:7474/#login=stwa_awdszspbxihwla2nvyk23ygp4ia3fkrhqzynyortg7p2fndcg3eq
This link logs you in to StewarD; do not share it. `stewardd serve` must be running.
```

Open it in your browser (`stewardd ui --open` does that for you). The
link holds your admin token, so do not paste it anywhere else.

## 2. Add entries

On the **Profile** tab, use **Add** under each category. For this
walkthrough, add:

| Category | Applies to | Text | Form |
|---|---|---|---|
| Boundary | All my agents | Never push to main. Open a pull request instead. | Forbidden actions: `git.push:main` |
| Style | All my agents | Short answers. Lead with the result. | |
| Style | One agent: `codex` | Detailed reviews with file and line references. | |
| Expectation | All my agents | Done means tests pass and docs are updated. | Checklist: `tests` Tests pass, `docs` Docs updated |
| Context | All my agents | I maintain the billing service, written in Go. | |

Give the two style entries the same **key**, `tone`, so the `codex`
one replaces the general one for Codex. The forms on the boundary and
the expectation are optional; they let agents work with the entry, as
step 5 shows. [Entries](concepts/entries.md) explains categories,
scopes, keys and forms.

<details>
<summary>Prefer the terminal? The same entries over the REST API</summary>

The admin token sits next to the database; send it as a bearer token.

```sh
TOKEN=$(cat ~/.local/share/steward/admin.token)   # macOS: ~/Library/Application Support/steward/admin.token
api() { curl -s -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' "$@"; echo; }

api -X POST http://127.0.0.1:7474/v1/entries -d '{"scope":"user","category":"boundary","key":"git",
  "value":{"text":"Never push to main. Open a pull request instead.","data":{"actions":["git.push:main"]}},
  "schema":{"template":"forbidden_actions"}}'
api -X POST http://127.0.0.1:7474/v1/entries -d '{"scope":"user","category":"style","key":"tone",
  "value":{"text":"Short answers. Lead with the result."}}'
api -X POST http://127.0.0.1:7474/v1/entries -d '{"scope":"agent:codex","category":"style","key":"tone",
  "value":{"text":"Detailed reviews with file and line references."}}'
api -X POST http://127.0.0.1:7474/v1/entries -d '{"scope":"user","category":"expectation","key":"done",
  "value":{"text":"Done means tests pass and docs are updated.",
           "data":{"items":[{"id":"tests","text":"Tests pass"},{"id":"docs","text":"Docs updated"}]}},
  "schema":{"template":"checklist"}}'
api -X POST http://127.0.0.1:7474/v1/entries -d '{"scope":"user","category":"context",
  "value":{"text":"I maintain the billing service, written in Go."}}'
```

Each call answers `201` with the stored entry, for example:

```json
{"id":"01M9QR4KDBZSQGWKCY7ZDAVWA9","owner_id":"local","scope":"user","category":"style","key":"tone","value":{"text":"Short answers. Lead with the result."},"schema":null,"sensitivity":"normal","source":"user","version":1,"created_at":"2026-12-13T13:05:40.267Z","updated_at":"2026-12-13T13:05:40.267Z"}
```

See the [HTTP API reference](reference/http-api.md).
</details>

## 3. Connect Claude Code

```sh
claude mcp add steward -- stewardd mcp --agent claude-code
```

Start Claude Code and give it a task. StewarD's server instructions ask
it to call `resolve` first. On its first start, `stewardd mcp` creates a
key for this client and registers it as waiting for approval, so the
first answer shares nothing:

```
User profile from StewarD for agent "claude-code" (identity unverified, decision pending, key 879f-16ba-de9c-401a). This read is recorded as access event 01M9QR4TTEPFNZ25PNTZZWFDBY.

This client is waiting for the user's approval, so StewarD shares nothing yet. Ask the user to open StewarD (run `stewardd ui`) and approve agent "claude-code" with key fingerprint 879f-16ba-de9c-401a.
```

Most agents pass that message on to you. Note the fingerprint.

## 4. Approve the agent

In the web UI, open **Agents**. Under **Waiting for your approval** you
see `claude-code` with its fingerprint. Check that it matches the one
your agent showed you, choose **Review and approve**, keep or narrow
what it may read, and save.

At a terminal you can do the same; it asks you to type the fingerprint:

```sh
stewardd agents approve claude-code
```

```
Agent "claude-code" has 1 key(s) waiting. Type the fingerprint your agent shows you
(in its StewarD answer or when it starts); only a key that matches is approved.
Fingerprint to approve: 879f-16ba-de9c-401a
Approved key 879f-16ba-de9c-401a for "claude-code". Grant 01M9QR55YPB0C8F9SWWG8T0SCT: boundary, style, preference, expectation, context.
Narrow the grant in the UI (stewardd ui) if this agent should see less.
```

```sh
stewardd agents list
```

```
AGENT        STATUS    KEYS                          GRANT                                          READS  REFUSED  LAST SEEN
claude-code  approved  879f-16ba-de9c-401a approved  boundary,style,preference,expectation,context  0      1        2026-12-13 14:05:47
```

## 5. See what the agent gets

Ask Claude Code to continue. Its next `resolve` returns your entries,
boundaries first:

```
User profile from StewarD for agent "claude-code" (identity verified, decision delivered, key 879f-16ba-de9c-401a). This read is recorded as access event 01M9QR55ZQ735DSZJ9Y1CGYDHY.

Boundaries (hard constraints, never cross these):
- Never push to main. Open a pull request instead. [user] (id 01M9QR4KCHW2SPHGS4R6FCPGHP, version 1)
  form: template forbidden_actions, data {"actions":["git.push:main"]}

Style (how to talk to the user):
- Short answers. Lead with the result. [user] (id 01M9QR4KDBZSQGWKCY7ZDAVWA9, version 1)

Expectations (definition of done):
- Done means tests pass and docs are updated. [user] (id 01M9QR4KE71BDJBJDKZ4T8Y9SZ, version 1)
  form: template checklist, data {"items":[{"id":"tests","text":"Tests pass"},{"id":"docs","text":"Docs updated"}]}; checkable with check_outcome

Context:
- I maintain the billing service, written in Go. [user] (id 01M9QR4KEMZX1N5VK5VRNVRAKQ, version 1)

To suggest a change, call propose_update with the entry id and version. To check your result against a typed expectation, call check_outcome with its id.
```

The `codex` style entry is not there: it applies to Codex only. When
the agent finishes, it can check its result against your checklist with
`check_outcome`. Reporting only the tests gives:

```
Check FAIL for expectation 01M9QR4KE71BDJBJDKZ4T8Y9SZ (version 1). 1 problem(s):
- missing item "docs" (Docs updated)
The result does not meet the expectation. The outcome (not your result) is recorded for the user. Access event 01M9QR5B7BWQ58GJ0DB5GKCK4X.
```

Whether an agent calls `check_outcome` is up to the agent; StewarD
enforces nothing. You can add "call steward's resolve tool first and
check_outcome before you report done" to your client's own
instructions.

## 6. See who read what

Open **Who read what**. It lists every read, including the refused
first one, with its purpose, decision and the exact entry versions
delivered, and every check. To verify the ledger from a terminal:

```sh
stewardd ledger verify
```

```
OK: 3 records verified.
head seq 3
head hash afe8bb5536b8dd150b48ef35555445d5e8f947b185c2f0156553f36c3cc78f97
Keep the head somewhere else; passing it back with --head-seq/--head-hash detects removal of newer records.
```

## Next

- Connect Codex, Cursor or Claude Desktop: [Connect MCP clients](guides/connect-clients.md).
- Narrow or revoke what an agent reads: [Manage agent access](guides/manage-access.md).
- Make expectations and boundaries agents can check:
  [Write typed expectations and boundaries](guides/typed-entries.md).
- Understand the model: [Entries](concepts/entries.md),
  [Agents, keys and grants](concepts/access.md).

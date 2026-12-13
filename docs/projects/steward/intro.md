---
slug: /
sidebar_position: 1
title: Introduction
---

import Architecture from './img/architecture.svg';

# StewarD

![StewarD logo](img/steward.png)

StewarD is an open, user-owned profile and consent layer for AI agents.
You tell StewarD once how agents should talk to you, what you like, what
outcomes you expect and what agents must never do. Every agent that
wants this context asks StewarD for it over MCP, and StewarD records
each read in an append-only, hash-chained ledger, so you can always see
which agent read what, when, and for what purpose.

> **Status: pre-alpha.** Local mode (one user, one machine) is complete.
> Shared mode (one StewarD for an organization, with Postgres, OIDC
> sign-in and a Helm chart) is complete too, but configuration and APIs
> may still change.

## The problem

If you work with several coding agents, you repeat yourself. Each one
has its own instructions file, its own memory and its own idea of what
"done" means. You tell Claude Code to open pull requests instead of
pushing to `main`, then tell Codex the same thing, then a new tool
arrives and you start again. Nobody shows you which agent read which of
those instructions, or whether it still has them after you changed your
mind.

StewarD keeps those statements in one place that you own, gives each
agent only what you allowed, and writes down every read.

## An example

Mara maintains a billing service written in Go. She uses Claude Code
for day-to-day changes and Codex for reviews. She writes five entries
in StewarD:

| Category | Applies to | Text |
|---|---|---|
| boundary | all her agents | Never push to main. Open a pull request instead. |
| style | all her agents | Short answers. Lead with the result. |
| style | only `codex` | Detailed reviews with file and line references. |
| expectation | all her agents | Done means tests pass and docs are updated. |
| context | all her agents | I maintain the billing service, written in Go. |

Then she connects both agents. Here is what happens:

1. Claude Code starts, calls StewarD's `resolve` tool with the purpose
   "fix the failing invoice test", and gets nothing: StewarD has never
   seen this client. The answer names a key fingerprint and tells Mara
   to approve it.
2. Mara opens the StewarD web UI, checks that the fingerprint matches,
   and approves Claude Code. She leaves the default grant: everything
   except entries she marked restricted.
3. Claude Code's next `resolve` returns her boundary, her style, her
   definition of done and her context. Codex, connected the same way,
   gets the `codex` style instead of the general one, because a
   narrower scope wins.
4. Before it reports the fix as done, Claude Code calls `check_outcome`
   with `{"done": ["tests"]}` and is told `missing item "docs" (Docs
   updated)`. It updates the docs and checks again: pass.
5. Claude Code notices Mara keeps removing emojis from its answers and
   suggests a change to her style entry with `propose_update`. Nothing
   changes until Mara approves it in the **Suggestions** tab.
6. A month later Mara stops using Codex and revokes it. Its very next
   `resolve` gets nothing, and the **Who read what** tab still shows
   every read Codex made, with the exact entry versions it received.

The [Quickstart](quickstart.md) walks through the same story on your
machine in about ten minutes.

## How it works

<div style={{overflowX: 'auto'}}>
  <Architecture
    className="stack-diagram"
    style={{display: 'block', width: '100%', minWidth: '720px', maxWidth: '1000px', height: 'auto', margin: '1rem auto'}}
  />
</div>

StewarD is one Go binary, `stewardd`. People use its web UI, which
talks to the REST API under `/v1`: they edit entries, approve agents and
set their grants, decide suggestions in the inbox and see who read what.
Agents connect to the MCP server, either over stdio (`stewardd mcp`) or
over HTTP at `/mcp` with a key; `stewardd mcp --remote` relays a stdio
client to a shared StewarD. Every call is checked by identity first: a
client key in local mode, and in shared mode also OIDC sign-in with
roles from your provider's groups. `resolve` decides on the key and the
grant, merges your entries (with your team's and your org's in shared
mode) and appends the access event to the ledger in one transaction.
`check_outcome` checks a result against a typed expectation and is
recorded too. Everything is stored per owner, in a SQLite file in local
mode or in PostgreSQL in shared mode. `stewardd ledger verify`
recomputes the hash chain of a local database, and
`GET /v1/ledger/verify` does the same in shared mode. For shared mode there is a container image
and a Helm chart. hiveD agents are meant to read a user's profile with
the run token hiveD signs for each Run: StewarD verifies these tokens
today, but hiveD does not hand them to its agents for StewarD yet, so
that edge is dashed.

- **Entries** are statements you author, in five categories (style,
  preference, expectation, boundary, context) and a scope (all your
  agents, one workspace, one agent). See [Entries](concepts/entries.md).
- **Client keys and grants** decide which agent gets what. A new agent
  gets nothing until you approve it. See
  [Agents, keys and grants](concepts/access.md).
- **Suggestions and checks** let agents propose changes you decide on,
  and check their work against your typed expectations. See
  [Suggestions and outcome checks](concepts/suggestions-and-checks.md).
- **The ledger** records every read and check in a hash chain you can
  verify. See [The access ledger](concepts/ledger.md).

## What StewarD is not

- **It is not** an agent memory database (that is mindD) or an agent
  runtime or control plane (that is hiveD). It works on its own with any
  MCP client.
- **It does not claim** to know how an entry influenced a model's
  output. It records what was delivered.
- **It does not enforce anything.** Boundaries and expectations are
  delivered to agents, and `check_outcome` checks what an agent reports
  about its own result. Whether the agent follows them, or reports
  honestly, is up to the agent.

## Where to go next

- New here: [Install](install.md), then the [Quickstart](quickstart.md).
- Connecting a specific client: [Connect MCP clients](guides/connect-clients.md).
- Running StewarD for a team: [Run shared mode](guides/shared-mode.md)
  and [Deploy on Kubernetes](guides/deploy-kubernetes.md).
- Looking up a command, tool or route: the [Reference](reference/cli.md).

StewarD is Apache-2.0 licensed:
[github.com/vibed-project/StewarD](https://github.com/vibed-project/StewarD).

---
slug: /
sidebar_position: 1
title: Introduction
---

# StewarD

StewarD is an open, user-owned profile and consent layer for AI agents.
You tell StewarD once how agents should talk to you, what you like, what
outcomes you expect and what agents must never do. Every agent that wants
this context asks StewarD for it over MCP, and StewarD records each read
in an append-only, hash-chained ledger, so you can always see which agent
read what, when, and for what purpose.

> **Status: pre-alpha.** Local mode (one user, one machine) is complete:
> per-client keys you approve, grants per agent, typed expectations and
> boundaries, and agents that suggest changes you approve. Shared mode, a
> multi-user service with Postgres and OIDC sign-in, is in progress and
> available as a [preview](shared-mode.md).

## What it is, and what it is not

- **It is** the source of truth for what you author about yourself:
  style, preferences, expectations (definition of done), boundaries
  (hard constraints) and stable context, scoped to all your agents, one
  workspace or one agent.
- **It is not** an agent memory database (that is mindD) or an agent
  runtime or control plane (that is hiveD). It works on its own with any
  MCP client.
- **It does not claim** to know how an entry influenced a model's output.
  It records what was delivered.
- **It does not enforce anything.** Boundaries and expectations are
  delivered to agents, and `check_outcome` checks what an agent reports
  about its own result. Whether the agent follows them, or reports
  honestly, is up to the agent.

## Vocabulary

| Term | Meaning |
|---|---|
| Profile entry | One statement authored by the user. |
| Category | `style`, `preference`, `expectation`, `boundary`, `context`. |
| Scope | Where an entry applies: `org`, `team`, `user`, `workspace:<id>`, `agent:<id>`. |
| Resolve | Merging the entries an agent may see into one view, and recording it. |
| Ledger | Append-only hash chain of every read and check. |
| Client key | An agent's credential; `pending`, `approved` or `revoked`. |
| Grant | Permission for an agent to read categories in scopes. |
| Proposal | An agent-suggested entry awaiting your decision (a "suggestion" in the UI). |
| Check | A `check_outcome` call, recorded in the ledger. |

## Where to go next

- [Quickstart](quickstart.md): build StewarD, add entries, connect Claude Code.
- [Entries, grants and suggestions](entries.md): how entries merge, what
  agents may read, typed expectations and boundaries, and suggestions
  from agents.
- [Connecting MCP clients](connecting-clients.md): Claude Code, Codex,
  Claude Desktop, Cursor and any other MCP client.
- [The access ledger](ledger.md): what is recorded and how to verify it.
- [Security model](security-model.md): what local mode protects, and
  what it does not.
- [Shared mode (preview)](shared-mode.md): one StewarD for an
  organization, with OIDC sign-in, org and team entries, and hiveD agents.
- [Architecture decisions](adr/ADR-0001-stack.md): the ADRs behind all of this.

The interfaces (MCP tools, REST API, schemas) are specified in
[`spec/`](https://github.com/vibed-project/StewarD/tree/main/spec) in the
repository. StewarD is Apache-2.0 licensed:
[github.com/vibed-project/StewarD](https://github.com/vibed-project/StewarD).

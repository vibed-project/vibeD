---
slug: /
sidebar_position: 1
title: Introduction
---

# hiveD

hiveD is a standalone, open source control plane that defines, schedules,
governs and observes AI agents, running them inside isolated sandboxes
(vibeD by default) and giving them durable memory (mindD by default).

> vibeD builds the cells, mindD keeps the memory, hiveD runs the colony.

## Why it exists

Agent frameworks (CrewAI, LangGraph, ADK, the OpenAI and Anthropic SDKs)
solve the in-process problem: how to write an agent loop. They do not solve
the operational problem: where the agent runs, under what identity, with
which tools and budget, how it is paused, resumed, audited and stopped, and
how many agents coordinate without stepping on each other. Hyperscalers
answer that with proprietary managed runtimes. hiveD is meant to be the
vendor-neutral, self-hostable answer.

Four things follow from that:

- **Framework-agnostic.** hiveD does not care which library an agent's logic
  uses. Third-party frameworks are user code inside the sandbox, not a hiveD
  dependency.
- **Composable, not monolithic.** hiveD, vibeD and mindD are three
  repositories with hard API contracts. Each is useful alone.
- **Governance is a core primitive.** Identity, policy, budgets, approval
  gates and audit are in the resource model from day one, not bolted on.
- **Boring, operable software.** Go binaries, Postgres, protobuf and
  connect-go. No exotic dependencies.

## Vocabulary

This vocabulary is normative. Use these words exactly, in code, docs and UI,
not synonyms.

| Term | Meaning |
|---|---|
| Hive | A hiveD installation (control plane instance). Multi-tenant. |
| Colony | Tenant / isolation boundary. |
| Agent | A versioned, immutable definition of an agent. |
| Run ("Worker" in prose) | One running instance of an Agent. |
| Cell | The isolated sandbox a Run executes in. |
| Session | Optional grouping of Runs sharing context and episodic memory. |
| Tool | A registered capability a Run may call. |
| Policy | Rules attached to a Colony or Agent. |
| Keeper | The control plane process. Binary `hived-keeper`. |
| Drone | The per-Cell runtime binary. Binary `hived-drone`. |

## Status today

**v0.2.0 is released.** It is the second tagged release and it is
pre-alpha. Be clear about what that means.

What works:

- The Keeper's resource API: `Apply`, `Get`, `List` and `Watch` for Colony,
  Agent, AgentVersion, Run and Tool, plus an append-only Event log.
- A Postgres-backed resource store with optimistic concurrency, pagination,
  and a List-then-Watch cursor handoff.
- Authentication with PASETO tokens and default-deny authorization (see the
  [Quickstart](./quickstart.md#authentication)). Colony scoping is enforced:
  colony-scoped requests must name a colony, writes check that the Colony and
  any referenced Agent or Run exist, and names must be DNS-1123 subdomains.
- With an [executor configured](./quickstart.md#running-cells), a Scheduler
  that creates Cells with `local-docker` and tracks their Runs, mindD tokens
  for them, the Model Gateway and the Tool Broker.
- The `hived` CLI: `apply`, `get`, `watch`, `events`, `run`, `version`.
- A docker-compose dev stack (Keeper plus Postgres) and released binaries
  and a container image.

What does not work yet:

- **No agent runs end to end.** The `hived-drone` binary, the Drone that
  would work inside a Cell, does not exist. Its proto contract is defined;
  the implementation is not.
- v0.1.0 had no authentication and `List` returned every Colony's resources
  when no colony was given. Do not expose a v0.1.0 Keeper to untrusted
  callers.
- Policy is stored but never evaluated. `Tool.spec.riskClass` is recorded and
  not enforced.
- `hived approve` exits non-zero on purpose. `hived logs` needs a Keeper
  that runs Cells.

The full list is in [Roadmap and known limitations](./roadmap.md).

## Next

- [Quickstart](./quickstart.md): install, start a Keeper, apply your first
  Colony and Agent.
- [Architecture](./architecture.md): the Keeper/Drone split, the invariants,
  and how the store works.
- [Resource reference](./resources.md): every kind and every spec field.
- [CLI reference](./cli.md): every command and flag.

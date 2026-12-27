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

The [architecture diagram](./architecture.md#system-context) shows the Keeper,
a Cell with its Drone, and how they connect to vibeD, mindD, routeD and
StewarD.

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

**v0.5.0 is released.** It is the fifth tagged release. It completes M1 and
carries the rest of M2's scope, and it is pre-alpha. Be clear about what that means.

What works:

- The Keeper's resource API: `Apply`, `Get`, `List` and `Watch` for Colony,
  Agent, AgentVersion, Run, Tool and Policy, plus an append-only Event log and
  Approvals.
- A Postgres-backed resource store with optimistic concurrency, pagination,
  and a List-then-Watch cursor handoff.
- Authentication with PASETO tokens and default-deny authorization (see the
  [Quickstart](./quickstart.md#authentication)). Colony scoping is enforced:
  colony-scoped requests must name a colony, writes check that the Colony and
  any referenced Agent or Run exist, and names must be DNS-1123 subdomains.
- With an [executor configured](./quickstart.md#running-cells), a Scheduler
  that creates Cells with `local-docker` or, since v0.5.0, as vibeD jobs, and tracks their Runs, mindD tokens
  for them, the Model Gateway and the Tool Broker.
- The Drone, `hived-drone`, which runs the agent loop inside a Cell and
  resumes a Run from its last checkpoint in a new Cell. With the compose
  overlay `deploy/compose/cells.yaml` an agent runs end to end.
- Child Runs: the Tool Broker serves `spawn_run`, `wait_run` and `AGENT`
  Tools.
- The `hived` CLI: `apply`, `get`, `watch`, `events`, `run`, `logs` (with
  `--follow`, across every attempt's Cell), `approve`, `version` and, since
  v0.5.0, `login` and `logout`.
- Policies, enforced in the Keeper: which tools and models a Run may use, its
  limits, approval gates that hold risky tool calls until `hived approve`
  lets them through, and, since v0.5.0, which external hosts its Cells may
  reach.
- Since v0.5.0, hiveD's part of the stack's identity design: one audience per
  token, `onBehalfOf`, Run-confined mindD tokens, per-Tool credentials and
  sign-in with OIDC (`hived login`), and, as options, SPIFFE and a central
  PDP. See [Authentication](./authentication.md).
- `examples/hello-agent`, the smallest complete Agent, and the acceptance
  test, which kills Cells mid-run and checks that the Run resumes, and checks
  Policies and approvals end to end.
- A docker-compose dev stack, released binaries, and Keeper and Drone
  container images, signed with Sigstore cosign.

What does not work yet:

- Policies say nothing about memory, a call's arguments or cost, and any
  operator of a Colony may decide its Approvals. In v0.3.x Policies were
  stored but not enforced.
- The vibeD Executor needs vibeD v0.9.0 or later. With `local-docker` a Cell
  gets no egress, so a Run whose AgentVersion asks for hosts fails there.
- v0.1.0 had no authentication and `List` returned every Colony's resources
  when no colony was given. Do not expose a v0.1.0 Keeper to untrusted
  callers.

The full list is in [Roadmap and known limitations](./roadmap.md).

## Next

- [Quickstart](./quickstart.md): install, start a Keeper, apply your first
  Colony and Agent.
- [Architecture](./architecture.md): the diagram, the Keeper/Drone split, the invariants,
  and how the store works.
- [Resource reference](./resources.md): every kind and every spec field.
- [CLI reference](./cli.md): every command and flag.

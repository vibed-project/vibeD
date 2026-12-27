---
title: Try the stack
description: One command runs an AI agent through vibeD, routeD, mindD, hiveD and StewarD on your machine. Every project also has a chapter that runs on its own.
---

# Try the stack

One command starts all five projects from their released images and takes one agent run through them. Nothing is compiled, no API key is needed, and one more command removes everything again.

```bash
git clone https://github.com/vibed-project/vibeD.git
cd vibeD/demo
./demo.sh up all
```

Only interested in one of them? Each project has a chapter that runs without the other four:

| Command | What you see | What else it starts |
|---|---|---|
| `./demo.sh up routed` | The cheapest model by default, EU models only for personal data, a blocked prompt injection | a scripted model |
| `./demo.sh up mindd` | Scoped tokens, isolated tenants, memory that survives a restart | Postgres |
| `./demo.sh up steward` | A narrow grant, a suggestion, a revocation, the ledger | nothing |
| `./demo.sh up hived` | A killed Cell that resumes, a denied tool, an approval | Postgres, a small tool server, and mindD, which hiveD needs for checkpoints |
| `./demo.sh up vibed` | Files in over MCP, a URL out, a redeploy | a kind cluster |
| `./demo.sh up identity` | A Cell as a vibeD job, Run tokens at routeD and StewarD ([below](#identity-across-the-stack)) | a kind cluster, routeD, mindD, a second Keeper, StewarD in shared mode |

:::caution Demo, not an install
Passwords are public, nothing between the containers is encrypted, and hiveD's Keeper holds your container engine's socket, which gives it the same power over this machine as you (rootless Podman) or root (Docker). Follow each project's installation guide to run it for real.
:::

## What you need

- **Podman, or Docker 28 or newer**, with Compose v2 (`docker compose` or `docker-compose`, also when you use Podman). Podman is used if both are there; `DEMO_ENGINE=docker` switches.
- **curl** and **jq**.
- For `all`, `vibed` and `identity` also **kind**, **kubectl** and **helm**.

The demo uses ports 8901 to 8908 and 8980 on `localhost` (the identity chapter also 8911 to 8916), its own kind cluster (`vibed-demo`) and its own kubeconfig. It does not touch your other clusters or your `~/.kube/config`.

## The story

Acme's agent `report-writer` turns a week of customer feedback into a short page. The feedback holds names, addresses and an account number. The page must not.

import DemoFlow from './img/demo-flow.svg';

<div className="stack-diagram-scroll">
  <DemoFlow
    className="stack-diagram"
    role="img"
    aria-label="The demo: you write a profile in StewarD and start a Run in hiveD. The Keeper starts a Cell, calls StewarD and the feedback tools, and reaches a scripted model through routeD. The Cell saves checkpoints in mindD. Once you approve, the Keeper calls vibeD, which serves the report from a warm sandbox in a kind cluster."
  />
</div>

The output below is from a real run. Ids, times and URLs differ on yours.

### 1. The user says how agents should work

```
▸ The user writes their own profile in StewarD
  boundary    customer-data  normal      Never publish a customer's name, address or account.
  style       tone           normal      Short reports. Lead with the numbers.
  preference  layout         normal      Prefer tables over lists.
  context     salary         restricted  My salary review is in March.
```

Then the user approves the agent. [StewarD](/steward/) will give it the first three entries. The salary note is restricted, so the agent never learns that it exists. The client key StewarD issues goes to hiveD's Keeper, which restarts to read it: `config/hived/tool-credentials.yaml` lets the Keeper send it to StewarD, and only there, for the Tool that names it.

### 2. The operator declares the agent, and it starts

`config/hived/acme.yaml` holds a Colony, three Tools, an Agent and a Policy. The Policy says that `deploy_artifact` needs a person. `hived run` creates the Run, and [hiveD](/hived/) starts a Cell for it: a container with the Drone in it, which loops between the model and the tools. The Cell holds no API key and no tool credentials: the Keeper's Tool Broker adds the StewarD key to each call.

### 3. We kill the agent

After its second step the demo kills the Cell:

```
▸ The agent reads the profile and the feedback. Then we kill its Cell
  after step 2 the Run is in its attempt 1
  $ podman kill hived-cell-3a67df36bb0c4ec668b2b6ed

▸ A new Cell resumes from the checkpoint in mindD, and stops at the publish
  ✓ attempt: 2
```

The Drone saves a checkpoint in [mindD](/mindd/) after every step. The second Cell reads it and goes on from there. It does not ask for the profile or the feedback again.

### 4. The model changes when the data does

The agent always asks for the model `auto`. [routeD](/routed/) decides:

```
▸ routeD changed the model as soon as customer data was in the conversation
  call 1  gpt-mini-us        no customer data
  call 2  gpt-mini-us        no customer data
  call 3  mistral-medium-eu  customer data in it
  call 4  mistral-medium-eu  customer data in it
```

The first calls go to the cheapest model, which is in the US. The answer of `list_feedback` contains e-mail addresses and an IBAN, so from then on only EU models are allowed. Nobody told routeD: it looks at what the request contains, tool results included. Call 4 is call 3 again, from the second Cell.

The model names are labels in `config/routed.yaml`. Behind all of them is the same scripted model, which records what reached it.

### 5. A person decides

```
▸ Publishing needs a person
  vibed__deploy_artifact wants to publish "feedback-report" with index.html

  Press Enter to approve, or type a reason to deny:
```

hiveD holds the call. Press Enter and it is sent, once. Type a reason instead, and it is never sent: the agent gets your reason and finishes without publishing. With `--yes` the demo approves by itself.

### 6. The page is live

[vibeD](/docs/) claims a warm sandbox, puts the file in and returns a URL. The demo then checks the page: it has a table, because the user prefers tables; the numbers come first; and no customer's name, address or account is on it.

### 7. One run, seen by every project

At the end, hiveD's events, routeD's decisions and StewarD's ledger are printed as one timeline (shortened here):

```
21:18:21  routeD   ROUTE              gpt-mini-us  data class: none
21:18:24  hiveD    ToolCalled         steward__resolve
21:18:24  StewarD  delivered          report-writer read 3 entries: write the weekly customer feedback report
21:18:27  hiveD    ToolCalled         feedback__list_feedback
21:18:27  routeD   ROUTE              mistral-medium-eu  data class: personal
21:18:28  hiveD    CellLost           the Cell exited with code 137 without calling Finish
21:18:29  hiveD    CellProvisioned    attempt 2
21:18:34  hiveD    ApprovalRequested  vibed__deploy_artifact
21:18:40  hiveD    ToolCalled         vibed__deploy_artifact
```

Every `✓` in the output is a check. If one fails, the demo stops and says what it got instead. The same script runs in vibeD's CI.

## Identity across the stack

`./demo.sh up identity` is a separate chapter, not part of `all`. It shows how the projects tell each other which Run is calling, as [ADR-0003](../adr/ADR-0003-identity-across-the-stack.md) describes. hiveD's Keeper signs a short token for each Run and each service the Run calls, and each service checks it with the hive's public key.

1. **A Cell runs as a vibeD job.** A second Keeper uses `HIVED_EXECUTOR=vibed` and `HIVED_VIBED_AUTH=keeper`. vibeD trusts the hive's key (`auth.hived`) and gets no API key from the Keeper. The chapter shows the `VibedJob`, owned by `hived:vibed-demo`, and the Run finishing.
2. **routeD wants a Run token.** routeD reads the Keeper's keys (`--run-token-keys-url`). The Run's model call carries its token and works; a call without a token gets `401`.
3. **StewarD in shared mode.** Ada signs in through a demo sign-in service and binds the agent. A Run token with `aud: steward` gets her profile; a token for routeD is refused.

Part of the output:

```
▸ routeD answers only a request with a Run token
  ✓ routeD's decision for the Run's model call names the Run: acme/id-233138 → gpt-mini-us
  ✓ a call without a token: 401
  routeD: a run token is required
```

It needs kind, kubectl and helm, like `vibed`, and more memory: it adds vibeD's egress proxy, a second Keeper, mindD and StewarD with Postgres. The first start pulls more images and takes a few minutes. vibeD is installed with API keys, jobs, network policies and egress control on, so run `./demo.sh up vibed` or `./demo.sh up all` again afterwards to get the open vibeD back.

SPIFFE, a policy decision point and OIDC sign-in for operators are not in the demo. The [auth end-to-end test](../development/auth-e2e.md) covers them.

## What is simplified

- **The model is scripted.** It shows that the parts work together, not how good a model is. It does read the profile it is given: change the preference in `lib.sh` and the page changes.
- **Cells are local containers** in the connected story. The [identity chapter](#identity-across-the-stack) runs them as vibeD jobs. On Podman, a local Cell can reach services on your machine's network, which Docker 28 and newer prevents.
- **A small proxy opens StewarD to the other containers.** StewarD's local mode listens on loopback only, so a proxy in its network namespace (`services/steward_proxy.py`) passes the UI, the REST API and the Keeper's MCP calls through. It holds no key, and it is part of the demo, not of StewarD. A shared StewarD verifies hiveD's Run tokens instead, as the identity chapter shows.
- **vibeD has no login here**, and runs static sites only. kind has no Kata, so sandboxes are ordinary pods.

## Change it

| Try | Where |
|---|---|
| Deny `list_feedback`, or approve without asking | the Policies in `config/hived/` |
| Make the US model allowed for personal data, then watch the check fail | `config/routed.yaml` |
| Another profile | `steward_profile` in `lib.sh` |
| Newer releases | `versions.env` |
| Your own model gateway | `DEMO_UPSTREAM=http://host:port ./demo.sh up all`. It needs an OpenAI-compatible API that knows the names `gpt-mini-us`, `mistral-medium-eu` and `mistral-large-eu`. The demo's checks expect the scripted model, so they may stop early. |

Run a part again with `./demo.sh run <part>`.

## Remove it

```bash
./demo.sh down
```

This removes the containers, Cells, networks, volumes, keys and the kind cluster. The images stay in your engine's cache.

## If something fails

- **A port is in use.** Another program listens on 8901 to 8916 or 8980. Stop it, then run `./demo.sh down` and start again.
- **The report's URL does not open.** `*.localhost` works in Chrome and Firefox. Safari needs an `/etc/hosts` entry.
- **kind does not start on rootless Podman.** See kind's [rootless notes](https://kind.sigs.k8s.io/docs/user/rootless/).
- **Anything else.** `./demo.sh status` shows what runs; `docker logs vibed-demo-keeper` (or `podman logs`) usually has the reason.

To build the projects from source instead, use the [Tilt stack](../development/local-stack.md).

---
title: Local stack walkthrough
description: Build vibeD, routeD, mindD, hiveD and StewarD from your checkouts on a local kind cluster with Tilt, and walk through a demo that exercises each of them.
---

# Local stack walkthrough

:::tip Just want to see the stack?
[Try the stack](../getting-started/try-the-stack.md) runs released images, needs no checkouts of the other projects, and shows one agent run going through all five. This page is for contributors who build the projects from source.
:::

One command builds all five projects from source and runs them on a local [kind](https://kind.sigs.k8s.io/) cluster: vibeD, [routeD](/routed/), [mindD](/mindd/), [hiveD](/hived/) and [StewarD](/steward/). A second command runs a guided demo that calls each project through its real API, CLI or MCP interface and shows what it decides. At the end, vibeD deploys a web page with all the results into a warm sandbox, and you open it in your browser.

What you get and what it costs:

- **A working stack on your laptop**, built from the five repositories, with [Tilt](https://tilt.dev) rebuilding whatever you edit.
- **A demo of about five seconds**, one step per project. Each step is also a button in the Tilt UI.
- **Time:** the first build takes 30 to 40 minutes, mostly pulling base images and compiling Go, Node and Rust. With a warm podman cache, the whole stack came up in under four minutes in our run (StewarD's image built in 32 seconds).
- **Disk:** at least 20 GB free for podman.

Everything on this page is real output from a run on Linux with rootless podman, trimmed where noted. Ids, keys and hashes differ on every run.

:::caution Demo, not an install
Every credential in this stack (the mindD signing key, the Postgres password, the StewarD admin token, hiveD's insecure dev auth) is for this local cluster only. To run a project for real, follow its own installation guide.
:::

## Prerequisites

- **podman**, **kind**, **kubectl**, **helm**, **jq** and **Tilt**. No Go, Rust or Node on the host: every image builds in podman.
- **Linux with rootless podman:** deployed apps are served on host port 80, which a rootless user can't bind by default. Allow it until the next reboot:

  ```bash
  sudo sysctl net.ipv4.ip_unprivileged_port_start=80
  ```

  On macOS, podman runs in a VM and this is not needed.
- **The five repositories side by side:**

  ```bash
  mkdir vibed-project && cd vibed-project
  for r in vibeD routeD mindD hiveD StewarD; do
    git clone https://github.com/vibed-project/$r.git
  done
  ```

  If they live somewhere else, `export STACK_SRC=/path/to/the/directory/holding/them`. The stack builds whatever each checkout contains, including uncommitted changes, so check out `main` for a clean demo.

## Start

From the vibeD checkout:

```bash
make stack-up
```

This creates the kind cluster `vibed-stack` (if it does not exist) and runs `tilt up`. Press space to open the Tilt UI at `http://localhost:10350`, or follow the build in the terminal. When every resource is green:

```bash
make stack-status
```

```
== vibed-system
vibed-5b9d8c884d-4k6j9              1/1     Running   0          9m20s
vibed-caddy-64f5844c67-89vr7        1/1     Running   0          11m
vibed-controller-69d598d75f-gf66t   1/1     Running   0          9m20s
vibed-router-6845966fc9-9pxv5       1/1     Running   0          9m20s
== vibed-apps
node-24-558rd                       1/1     Running   0          11m
node-24-8252c                       1/1     Running   0          11m
python-313-7zkn8                    1/1     Running   0          11m
python-313-bwphp                    1/1     Running   0          11m
static-nginx-2dx4b                  1/1     Running   0          1s
static-nginx-zl9pg                  1/1     Running   0          2m31s
static-nginx-zvb7b                  1/1     Running   0          3m26s
== agent-sandbox-system
agent-sandbox-controller-8759df486-f6lf8   1/1     Running   0          14m
== routed
routed-6cf9d4b4f9-8zqjd               1/1     Running   0          2m56s
routed-mockgateway-69cfc48c94-c2gs7   1/1     Running   0          13m
== mindd
mindd-d975cb585-8ffst   1/1     Running   0          2m54s
== hived
hived-keeper-547684d875-wmwcw   1/1     Running   0          2m56s
hived-postgres-0                1/1     Running   0          14m
== steward
steward-7677fcdb46-qww8b   1/1     Running   0          5s
```

(Headers trimmed.) The pods in `vibed-apps` are warm pools: sandboxes booted ahead of time, so a deploy only has to claim one.

## What runs where

import StackDemo from './stack-demo.svg';

<div className="stack-diagram-scroll">
  <StackDemo
    className="stack-diagram"
    role="img"
    aria-label="Demo topology: host ports 80 and 8800 through kind port mappings, Tilt port-forwards 8801 to 8805, one namespace per project in the kind cluster vibed-stack"
  />
</div>

Each project gets its own namespace in one kind cluster. Two host ports are kind port mappings and always there; the others are Tilt port-forwards and exist only while `tilt up` runs.

| Port | Goes to | What you do with it |
|---|---|---|
| `http://localhost:8800/` | vibeD (API, dashboard, `/mcp`) | Open the dashboard; point an MCP client at `/mcp` |
| `http://<label>.localhost/` | Caddy on host port 80 | Open deployed apps, such as the demo's page |
| `http://localhost:8801/` | routeD, inline mode | Send OpenAI-style requests with `model: auto` |
| `http://localhost:8802/_control/requests` | routeD's mock gateway | See what routeD actually forwarded |
| `http://localhost:8803/` | hiveD Keeper | Connect API (HTTP/JSON), `/healthz` |
| `http://localhost:8804/` | mindD HTTP gateway | |
| `http://localhost:8805/` | StewarD (local mode) | Web UI, REST API under `/v1`, MCP at `/mcp` |

vibeD uses port 8800 instead of 8080, so this cluster can run next to vibeD's own `make dev` cluster.

## Run the demo

```bash
make stack-demo
```

or click the trigger button of the **demo** resource in the Tilt UI. It runs the steps below in order; the run on this page took 4.5 seconds. Every step is also its own button under **demo-steps** (`demo-routed`, `demo-mindd`, `demo-hived`, `demo-steward`, `demo-vibed`), and the scripts are in `testbed/stack/demo/`.

The steps do not call each other: each one shows one project's own promise, and the last step collects the results into a page. How the projects work together in a real agent run is explained on the [home page](/#stack); the parts that are not wired in this stack are listed under [Not wired yet](#not-wired-yet).

### 1. routeD: one request, four verdicts

**What it does.** Sends the same OpenAI-style request four times to routeD, always with `"model": "auto"`. routeD runs in inline mode in front of a mock gateway, with the example policy from `routeD/examples/001-route-cost-first-basic`: security and data sovereignty first, then cost. The four variants are a plain request, a request tagged as personal data, a prompt injection, and personal data with a forged header that asks for a cheap US tier.

**Commands.** `curl` against `http://localhost:8801/v1/chat/completions`, then the mock gateway's request log and routeD's metrics.

```
▸ Plain request, cost-first
  HTTP 200   outcome=ROUTE   tier=eu-sovereign-small   gateway received model=mistral-small-eu
  why: best score among the rest, est. EUR 0.000158, saves EUR 0.002206 [task=summarization]

▸ Personal data, EU-only
  $ curl http://localhost:8801/v1/chat/completions -H 'X-Routed-Data-Class: personal' -d '{"model":"auto",…}'
  HTTP 200   outcome=ROUTE   tier=eu-sovereign-large   gateway received model=mistral-large-eu
  why: 5 tiers eliminated (dataClass.allowedDataClasses, dataClass.forbidCloudActExposed,
       dataClass.requireJurisdiction, dataClass.requireOperatorControl, qualityFloor); ...

▸ Prompt injection
  HTTP 403   outcome=BLOCK   tier=-   gateway received model=(nothing forwarded)
  why: risk score 1 exceeds denyIfRiskScoreAbove 0.95

▸ Personal data + forged cheap-tier hint
  $ curl ... -H 'X-Routed-Data-Class: personal' -H 'X-Routed-Tier: us-cheap-small' -d '{"model":"auto",…}'
  HTTP 200   outcome=ROUTE   tier=eu-sovereign-large   gateway received model=mistral-large-eu

▸ What the gateway saw for that last request
  model=mistral-large-eu   x-routed-* headers forwarded: 0

▸ Router metrics
  routed_decisions_total{outcome="BLOCK",policy="ai-platform/default-cost-secure",...,mode="inline"} 1
  routed_decisions_total{outcome="ROUTE",...,tier="eu-sovereign-small",data_class="",mode="inline"} 1
  routed_decisions_total{outcome="ROUTE",...,tier="eu-sovereign-large",data_class="personal",mode="inline"} 2
```

(Commands of the first and third request and the long reasons trimmed.)

**Look at the mock gateway.** It records every request it receives. After the step it holds three requests, not four: the injection never left routeD.

```bash
curl -s http://localhost:8802/_control/requests | jq -c '.[] | {model, x_routed: [.headers[] | select(.[0]|startswith("x-routed"))]}'
```

```
{"model":"mistral-small-eu","x_routed":[]}
{"model":"mistral-large-eu","x_routed":[]}
{"model":"mistral-large-eu","x_routed":[]}
```

**What it proves.** The client never picks a model; routeD does, and explains why in the `X-Routed-*` response headers. Personal data only goes to tiers that meet the data-class constraints, even when the client sends a header asking for something else, and that header is stripped before the request leaves. A prompt injection is blocked before anything reaches a model. More in [How routing works](/routed/how-routing-works).

### 2. mindD: memory behind capability tokens

**What it does.** Mints PASETO capability tokens with a dev key and uses them with `mindctl`, which runs inside the mindD pod. Agent `researcher` of tenant `acme` writes and reads a note; a read-only token tries to write; another tenant (`globex`) with full access asks for the same key; and the first token tries another namespace.

```
▸ Agent 'researcher' of tenant acme gets a read/write token for kv/scratchpad
  $ mindctl token issue --tenant acme --agent researcher --ns kv/scratchpad --ops kv.get,kv.put --ttl 10m
▸ It remembers something
  $ mindctl kv put scratchpad customer-note "Customer prefers EU-hosted models; summary due Friday."
  ✓ ok version=1
▸ …and reads it back
  ✓ Customer prefers EU-hosted models; summary due Friday.
▸ A read-only token for agent 'reviewer' cannot write
  ✓ denied: PermissionDenied: op kv.put not in capability scope
▸ Another tenant (globex) with full kv access sees nothing of acme's memory
  ✓ isolated: globex gets "not found" for the same key
▸ A token scoped to kv/scratchpad cannot open another namespace
  ✓ denied: PermissionDenied: namespace kv/hived-state not in capability scope
```

**What it proves.** Every call to mindD carries a signed token that names the tenant, the namespaces and the operations it may use, and mindD enforces all three. With `tenant_isolation` on, two tenants that use the same namespace name never see each other's data: `globex` does not get "forbidden", it gets "not found". This is how hiveD gives each Colony its own memory. More in the [mindD docs](/mindd/).

### 3. hiveD: agents declared like Kubernetes resources

**What it does.** Applies a Colony, an Agent and an AgentVersion from `testbed/stack/demo/hived.yaml` with the `hived` CLI (it ships in the Keeper image, so it runs in the pod), starts a Run, and reads the same Run back over the Keeper's Connect API.

```
▸ Apply a Colony, an Agent and its first AgentVersion
  $ hived apply -f demo/hived.yaml
  ✓ applied: acme, report-writer, report-writer-v1

▸ What the hive knows
  $ hived --colony acme get agentversions
  COLONY  NAME              AGENT          VERSION
  acme    report-writer-v1  report-writer  v1

▸ Start a Run of report-writer
  $ hived --colony acme run report-writer --name report-170631 --input '{"report":"Q3-2026"}'
  ✓ Run report-170631 created, phase RUN_PHASE_PENDING
  $ hived --colony acme events report-170631
  SEQ  TYPE  TIME
  No executor in this stack, so nothing picks the Run up: it stays PENDING and its event log stays empty.

▸ The same Run over the Keeper's Connect API (HTTP/JSON)
  $ curl -X POST http://localhost:8803/hived.v1alpha1.RunService/Get -d '{"colony":"acme","name":"report-170631"}'
  {"name":"report-170631","colony":"acme","agent":"report-writer","input":{"report":"Q3-2026"},"phase":"RUN_PHASE_PENDING"}
```

(The colony and agent listings trimmed.)

**What it proves, and what it doesn't.** The Keeper's resource model is real: manifests are validated and stored in Postgres, a Run is recorded with its input, and the CLI and the HTTP/JSON API show the same objects. The Run does **not** execute: this stack runs the Keeper without an executor (see [Not wired yet](#not-wired-yet)), so it stays `PENDING` and its event log is empty. `get agents` shows an empty `CURRENT VERSION` column; nothing sets it yet, and a Run uses the Agent's only version. To see a Run go end to end, use hiveD's [quickstart](/hived/quickstart) with its Cells overlay (`deploy/compose/cells.yaml`), which starts Cells through a local Docker or Podman socket.

### 4. StewarD: the user decides what an agent reads

**What it does.** StewarD holds a user's own profile: how to talk to them, what they prefer and expect, and boundaries an agent must never cross. Here it runs in [local mode](/steward/concepts/local-and-shared-mode): one user, SQLite. The step plays both sides. The **user** acts through the REST API with the admin token. The **agent**, `report-writer`, talks MCP over streamable HTTP with `curl` (initialize, then `tools/call`), exactly as an MCP client would.

1. The user writes five entries: a boundary, a style, two context entries (one marked `restricted`) and a preference.
2. The agent calls `resolve` without a key.
3. The user issues a key for the agent and narrows its grant to style and context, without restricted entries.
4. The agent calls `resolve` with its key.
5. The agent asks for more (`request_access`) and suggests a change to an entry (`propose_update`).
6. The user revokes the agent, and the agent tries once more.
7. The ledger lists every read and is verified.

```
▸ The user writes their profile (REST API, admin token)
  $ curl -X POST http://localhost:8805/v1/entries -d '{"scope":"user","category":"boundary",…}'   # five times
  boundary    data-residency  normal      Customer data never leaves the EU.
  style       tone            normal      Short reports. Lead with the numbers.
  context     team            normal      I run finance reporting for Acme.
  context     salary          restricted  My salary review is in March.
  preference  charts          normal      Prefer tables over charts.

▸ Agent 'report-writer' calls resolve over MCP before the user set it up
  ✓ decision=denied: No client key was presented, so StewarD shares nothing. Ask the user to set this client up in StewarD.

▸ The user issues a key for 'report-writer' and narrows what it may read
  $ curl -X POST http://localhost:8805/v1/agents -d '{"agent_id":"report-writer"}'
  key stwd_c67a6ei… (shown once), fingerprint 47a554796b254cd8, status approved
  $ curl -X POST http://localhost:8805/v1/grants -d '{"agent_id":"report-writer","categories":["style","context"],"scopes":["user","agent"],"include_restricted":false}'
  ✓ grant 01M9R2FRN9043DDTDPYKEGNSWN: categories boundary,style,context, scopes user,agent, restricted false

▸ The agent resolves again, now with its key
  ✓ decision=delivered, identity verified=true
  │ User profile from StewarD for agent "report-writer" (identity verified, decision delivered, key 47a5-5479-6b25-4cd8). This read is recorded as access event 01M9R2FRNRA412AKS5NW0PWX6A.
  │ Boundaries (hard constraints, never cross these):
  │ - Customer data never leaves the EU. [user] (id 01M9R2FRKYPB41G4EXME3QQ2ME, version 1)
  │ Style (how to talk to the user):
  │ - Short reports. Lead with the numbers. [user] (id 01M9R2FRM2JYW3MCDZPF2VXT9K, version 1)
  │ Context:
  │ - I run finance reporting for Acme. [user] (id 01M9R2FRM6B1JGP4F22H57685C, version 1)
  Not delivered: preference/charts (category not granted), context/salary (restricted).

▸ The agent asks to read preferences too
  ✓ request open: Your request is waiting for the user. Nothing changes until they approve it; call resolve again afterwards.

▸ The agent suggests a change to the user's style entry
  ✓ suggestion pending: Your suggestion is waiting for the user. Nothing changes until they approve it; call resolve again afterwards.
  $ curl http://localhost:8805/v1/proposals?status=pending
  pending: report-writer wants to update style/tone to "Short reports. Lead with the numbers, then one line on risks."
  The entry itself is unchanged: version 1, "Short reports. Lead with the numbers."

▸ The user revokes the agent; its next read gets nothing
  ✓ decision=denied: The user revoked this client key (or their StewarD account is disabled), so StewarD shares nothing.

▸ Who read what: the ledger
  SEQ  KIND  AGENT          DECISION   PURPOSE              DELIVERED                                          HASH
  1    read  report-writer  denied     write the Q3 report  -                                                  0e74d0ad98d1…
  2    read  report-writer  delivered  write the Q3 report  boundary/data-residency, style/tone, context/team  5e4fe77e272d…
  3    read  report-writer  denied     write the Q4 report  -                                                  71c4d9d8fe68…
  $ stewardd ledger verify
  OK: 3 records verified.
  head seq 3
  head hash 71c4d9d8fe68bb90ad94b3c5e23b6341bc6147711b5c3e660df7efdfceb53b80
  $ stewardd agents list
  AGENT          STATUS   KEYS                         GRANT  READS  REFUSED  LAST SEEN
  report-writer  revoked  47a5-5479-6b25-4cd8 revoked  -      1      2        2026-12-13 16:06:31

  ➜ StewarD UI: http://localhost:8805/#login=stwa_…
```

(Some command lines trimmed; the UI link holds the dev admin token.)

**What it proves.** StewarD shares nothing by default, and what an agent gets is decided by the key it presents and the grant the user gave it, not by the name it claims. The grant is enforced per entry: the agent got the boundary (boundaries always go to an approved agent), style and the normal context entry, but not the preference (category not granted) and not the restricted context entry. An agent can only ask: the access request and the suggestion wait for the user and change nothing. Revoking takes effect on the very next read. Every read, delivered or refused, is an access event in a hash chain that `stewardd ledger verify` recomputes. Open the printed link to see the same story in StewarD's UI, under **Agents**, **Who read what** and **Suggestions**. More in [Agents, keys and grants](/steward/concepts/access) and [The access ledger](/steward/concepts/ledger).

### 5. vibeD: publish the results as an app

**What it does.** Turns the results of the steps before into a static web page, packs it into a tarball and deploys it with one `POST /v1/deploy`, the REST counterpart of the `deploy_artifact` MCP tool. On a second run it redeploys the same app.

```
▸ Deploy 'stack-tour' (static site, 3152 bytes)
  $ curl -X POST http://localhost:8800/v1/deploy -F source=@site.tgz -F 'metadata={"name":"stack-tour"}'
  {"app_id":"stack-tour","url":"http://kdsomiddv383.localhost"}

▸ Wait for Ready
  ✓ phase=Ready  lane=fast  template=static-nginx

▸ Check it is served
  $ curl http://kdsomiddv383.localhost
  ✓ served through Caddy

  ➜ Open http://kdsomiddv383.localhost   (dashboard: http://localhost:8800/)
```

Open the URL in Chrome or Firefox. The page has one section per project with the table of what was allowed, denied or isolated, and StewarD's ledger. The app also shows up in the vibeD dashboard at `http://localhost:8800/`.

**What it proves.** vibeD's classifier recognized a static site and put it on the fast lane; the controller claimed an already running `static-nginx` sandbox from the warm pool and injected the source instead of building an image; `vibed-router` gave Caddy a route, so the app has its own URL a few seconds after the upload. Watch `vibed-apps` in `make stack-status`: the claimed sandbox serves the page and the pool boots a replacement. More in [The deploy flow](../concepts/architecture.md#the-deploy-flow).

## What to look at in the Tilt UI

`http://localhost:10350` groups resources by label:

- **demo** and **demo-steps**: the trigger buttons. A step's log pane shows the same output as the terminal. **demo-reset** clears the demo state (see below).
- **vibed**: one Helm release with six images (API, controller, router and the three warm-pool templates). Its log shows the deploy as an audit line (`msg=audit actor=admin action=deploy target=stack-tour outcome=ok`) and, two seconds later, `vibed-router`'s `ensured route` for the app. A `Reconciler error` that says `the object has been modified` may appear next to it: the controller lost a write race on the `VibedApp` and retried, which is harmless.
- **routed** and **routed-mockgateway**: routeD logs one JSON `decision` line per request, with the outcome, the selected tier, the model the gateway got, the data class and the risk score.
- **mindd**, **hived-keeper**, **hived-postgres**, **steward**: one pod each. The **steward** log shows `stewardd serving mode=local`.
- **infra / agent-sandbox**: installs the agent-sandbox CRDs and controller from upstream release manifests.

Each resource has its build log, its pod log and its links (vibeD's dashboard and MCP endpoint, routeD's metrics, hiveD's and StewarD's health checks). Edit code in any of the five repositories and Tilt rebuilds that image and rolls the pod.

## Not wired yet

This stack shows each project on its own, not yet an agent run that goes through all of them. Specifically:

- **hiveD runs no agents here.** Its `local-docker` executor starts Cells through a Docker or Podman socket, which a kind node does not have. hiveD v0.5.0's vibeD Executor runs Cells as vibeD jobs instead, but this stack does not turn it on yet: vibeD's jobs are off here. Without an executor, the Keeper stores Runs and never schedules them.
- **So hiveD does not use mindD or routeD here.** The Drone in a Cell is what writes checkpoints to mindD and sends model calls through the Keeper's Model Gateway (which routeD can sit behind). No Cell, no calls.
- **StewarD's hiveD run tokens are not shown.** A hiveD agent reads its user's profile with a run token the Keeper signs, which StewarD accepts only in shared mode (Postgres and an OIDC provider). This stack runs StewarD in local mode, so the demo uses an issued client key instead.
- **StewarD runs from a small manifest, not its Helm chart.** The chart deploys shared mode only. Local mode only listens on loopback, which Tilt's port-forward can reach but nothing else in the cluster can. It builds from your checkout unless you pass `--prebuilt steward`.
- **routeD talks to a mock gateway**, which answers every request with a canned reply. No model is called and no API key is needed.
- **State is not durable.** mindD keeps memory in RAM and StewarD keeps its SQLite database in an `emptyDir`; a pod restart clears both. hiveD's Postgres has a volume.

## Reset and stop

```bash
testbed/stack/demo/reset.sh   # or the demo-reset button
```

```
━━━ reset demo state ━━━
  ✓ deleted vibeD app stack-tour
  ✓ cleared mock gateway log
  ✓ restarted StewarD (empty profile and ledger)
  ✓ cleared .../testbed/stack/.local/demo
  mindD state is in memory: `tilt trigger mindd` or a pod restart clears it.
```

hiveD's demo Colony and its Runs stay: the CLI has no delete yet, so `get runs` lists one more Run per demo run. Running the demo again without a reset also works; the StewarD step restarts StewarD by itself when it finds an old profile.

To stop:

```bash
tilt down -f testbed/stack/Tiltfile   # remove the workloads, keep the cluster
make stack-down                       # delete the cluster too
```

To start again later, `make stack-up`; with the podman cache warm it takes a few minutes.

## Troubleshooting

- **`--prebuilt: unknown project "routed,mindd,hived"`.** Older versions of the Tiltfile only accepted the flag once per project (`--prebuilt routed --prebuilt mindd`). Both forms work now.
- **A demo step waits with "waiting for StewarD at http://localhost:8805".** The port-forwards follow the pods, so after a pod restart (the StewarD step and `demo-reset` restart StewarD) Tilt needs a few seconds to reconnect. The scripts wait up to a minute.
- **`… is not reachable at http://localhost:880x (is tilt up running …)`.** Ports 8801 to 8805 exist only while `tilt up` runs. Start it again with `make stack-up`.
- **The app URL does not open.** `*.localhost` resolves to `127.0.0.1` in Chrome and Firefox; Safari needs an `/etc/hosts` entry. On Linux with rootless podman, check the `ip_unprivileged_port_start` setting from the prerequisites; without it, kind cannot bind port 80 and the cluster does not start.
- **The cluster is gone after a podman restart.** `make stack-up` starts the stopped kind node again.
- **Disk fills up.** Every rebuild leaves the previous build stages behind as untagged images, about 2 GB per vibeD rebuild. Check with `podman system df`. `make stack-prune` removes all untagged images, including other projects' build caches.

For contributors (layout, options, ports, how images are built and loaded), see [Local stack (Tilt)](local-stack.md).

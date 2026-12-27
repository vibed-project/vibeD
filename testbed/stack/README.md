# Local stack: vibeD + routeD + mindD + hiveD + StewarD (Tilt)

One command brings up the whole vibeD stack on a local kind cluster, built
from your checkouts, plus a guided demo that touches all five projects. Use it
to test changes across projects or to show the stack to someone. A walkthrough
of the demo with real output is on vibed.run:
[Local stack walkthrough](https://vibed.run/docs/development/local-stack-demo).

`make dev` stays the way to work on vibeD alone (with Keycloak and the
observability stack). This is a separate cluster, `vibed-stack`, so the two
never collide.

## Prerequisites

- podman (machine running, at least 20 GB free in the podman machine), kind, kubectl, helm, jq and
  [Tilt](https://tilt.dev). No host Go or Rust: every image builds in podman.
- Linux with rootless podman: deployed apps are served on host port 80, which a
  rootless user can't bind by default. Allow it until the next reboot with
  `sudo sysctl net.ipv4.ip_unprivileged_port_start=80` (or persist it in
  `/etc/sysctl.d/`). `stack.sh` runs kind in a systemd user scope with
  `Delegate=yes`, which [kind's rootless mode](https://kind.sigs.k8s.io/docs/user/rootless/) needs.
- The sibling projects checked out next to this repository:

  ```
  vibeD-project/
  ├── vibeD/    (this repository)
  ├── routeD/   git clone https://github.com/vibed-project/routeD.git
  ├── mindD/    git clone https://github.com/vibed-project/mindD.git
  ├── hiveD/    git clone https://github.com/vibed-project/hiveD.git
  └── StewarD/  git clone https://github.com/vibed-project/StewarD.git
  ```

  Somewhere else? `export STACK_SRC=/path/to/dir-holding-them`.

## Start

```sh
make stack-up        # creates kind-vibed-stack if needed, then tilt up
```

Press space for the Tilt UI (http://localhost:10350). The first build takes
30-40 minutes (Go, Node and two Rust images, one at a time); after that only what changed is
rebuilt, and a restart with a warm podman cache takes a few minutes. Edit
code in any of the five repositories and Tilt rebuilds and rolls that service.

| What | Where |
|------|-------|
| vibeD dashboard + API | http://localhost:8800/ |
| vibeD MCP endpoint | http://localhost:8800/mcp |
| Deployed apps | http://&lt;label&gt;.localhost/ (Caddy on host port 80) |
| routeD (inline, OpenAI-compatible) | http://localhost:8801/v1/chat/completions |
| routeD mock gateway | http://localhost:8802/_control/requests |
| hiveD Keeper | http://localhost:8803/healthz |
| mindD HTTP gateway | http://localhost:8804/ |
| StewarD (web UI, REST `/v1`, MCP `/mcp`) | http://localhost:8805/ |

vibeD is on 8800 rather than `make dev`'s 8080 so the two clusters (and
anything else on 8080) can coexist. Ports 8801-8805 are Tilt port-forwards:
they exist while Tilt runs.

### Options

Pass Tilt arguments through `stack.sh`, or run Tilt directly:

```sh
testbed/stack/stack.sh up -- --prebuilt routed,mindd,hived,steward   # released images, skip those builds
testbed/stack/stack.sh up -- --pools static                  # fewer warm pools, faster start
testbed/stack/stack.sh up -- --parallel 2                    # two builds at once (needs a roomy podman machine)
tilt args -- --prebuilt mindd                                # switch a running Tilt, no restart
tilt up -f testbed/stack/Tiltfile vibed routed               # only some services (deps come along)
```

`--prebuilt` takes a comma list or the flag once per project and pins routeD
v0.1.9, mindD v0.4.0, hiveD v0.5.0 and StewarD 0.3.0. vibeD always builds
from this checkout.

## Demo

Click the **demo** resource's trigger button in the Tilt UI, or:

```sh
make stack-demo
```

It takes a few seconds. Each step is also its own button under `demo-steps`:

1. **routeD** sends the same `model: auto` request four ways: plain (the
   cheapest tier that meets the quality floor wins), tagged as personal data
   (only EU tiers survive), a prompt injection (blocked with 403 before
   anything reaches the gateway), and personal data with a forged
   `X-Routed-Tier: us-cheap-small` hint (ignored and stripped). The mock
   gateway shows which concrete model it received.
2. **mindD** mints PASETO capability tokens: a read/write token stores and
   reads a note, a read-only token can't write, another tenant can't see the
   note, and a token can't leave its namespace.
3. **hiveD** applies a Colony, an Agent and an AgentVersion like Kubernetes
   manifests, starts a Run, shows its event log (empty: no executor) and
   reads the Run back over the Keeper's HTTP/JSON (Connect) API.
4. **StewarD** writes the user's profile over the REST API (five entries,
   one restricted, one preference). Agent `report-writer` calls `resolve`
   over MCP without a key (denied), then with a key the user issued and a
   grant narrowed to style and context: it gets the boundary, style and the
   normal context entry, not the preference or the restricted one. Its
   `request_access` and `propose_update` wait for the user; after the user
   revokes it, its next read is denied. The hash-chained ledger lists all
   three reads and `stewardd ledger verify` checks it. The script prints a
   login link for StewarD's UI.
5. **vibeD** turns the results into a web page and deploys it: classified as
   static, a warm `static-nginx` sandbox is claimed, the source injected and
   Caddy routes `http://<label>.localhost` to it. Open the printed URL.

Running it again redeploys the same app with fresh results and starts
StewarD over with an empty profile. `demo-reset` deletes the app, clears the
mock gateway's log, restarts StewarD and clears local results.

For a live agent demo afterwards, point Claude Desktop, Claude Code or Goose at
`http://localhost:8800/mcp` and ask it to deploy something (see
[First deployment](../../docs/docs/getting-started/first-deployment.md); use
port 8800 instead of 8080).

## Layout

```
testbed/stack/
├── Tiltfile           the stack
├── stack.sh           up | demo | status | down (wrapped by make stack-*)
├── kind-config.yaml   cluster vibed-stack, host ports 80 and 8800
├── values/            Helm overlays for vibeD, routeD, mindD
├── k8s/               hiveD (Keeper + Postgres), StewarD, routeD mock gateway
├── scripts/           podman build + kind load, dev keys
├── demo/              one script per project + run.sh
└── .local/            generated, git-ignored: dev mindD keypair, demo output
```

Images are built with podman and loaded with `kind load` (`scripts/kind-build.sh`);
Tilt tags each build uniquely, so no registry is involved.

## Limits

- **hiveD runs without an executor.** `local-docker` needs a Docker or Podman
  socket, which a kind node doesn't have, and this stack does not turn on the
  vibeD Executor (hiveD v0.5.0), which needs vibeD's jobs. So Runs stay
  `PENDING` and the hiveD to mindD and routeD wiring (which goes through Cells)
  isn't active. The Keeper API, CLI, storage and event log are real.
- **StewarD runs in local mode** from `k8s/steward.yaml`: one user, SQLite in
  an `emptyDir` (a pod restart starts it empty). Its Helm chart deploys
  shared mode only (Postgres + OIDC), and hiveD run tokens need shared mode,
  so they are not part of the demo. Local mode listens on the pod's loopback
  only: Tilt's port-forward reaches it, nothing else in the cluster does.
- **mindD keeps memory in RAM.** A pod restart clears it.
- Each project builds from whatever is checked out, including uncommitted
  changes. Check out `main` in the siblings (or use `--prebuilt`) for a clean
  demo.
- Dev credentials only: the mindD keypair in `.local/`, the Postgres password
  and hiveD's insecure dev auth must never be used anywhere real.
- **Rebuilds use disk.** Each rebuild leaves the previous build stages behind
  as untagged images (podman's layer cache), about 2 GB per vibeD rebuild.
  When the podman machine fills up, its API dies and takes the kind node with
  it. Check with `podman system df`; `make stack-prune` removes untagged
  images (all of them, not only this stack's).
- Safari doesn't resolve `*.localhost`; use Chrome or Firefox, or add an
  `/etc/hosts` entry.

## Stop

```sh
tilt down -f testbed/stack/Tiltfile   # remove the workloads, keep the cluster
make stack-down                       # delete the cluster too
```

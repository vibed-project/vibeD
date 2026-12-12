# Local stack: vibeD + routeD + mindD + hiveD (Tilt)

One command brings up the whole vibeD stack on a local kind cluster, built
from your checkouts, plus a guided demo that touches all four projects. Use it
to test changes across projects or to show the stack to someone.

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
  └── hiveD/    git clone https://github.com/vibed-project/hiveD.git
  ```

  Somewhere else? `export STACK_SRC=/path/to/dir-holding-them`.

## Start

```sh
make stack-up        # creates kind-vibed-stack if needed, then tilt up
```

Press space for the Tilt UI (http://localhost:10350). The first build takes
30-40 minutes (Go, Node and two Rust images, one at a time); after that only what changed is
rebuilt. Edit code in any of the four repositories and Tilt rebuilds and
rolls that service.

| What | Where |
|------|-------|
| vibeD dashboard + API | http://localhost:8800/ |
| vibeD MCP endpoint | http://localhost:8800/mcp |
| Deployed apps | http://&lt;label&gt;.localhost/ (Caddy on host port 80) |
| routeD (inline, OpenAI-compatible) | http://localhost:8801/v1/chat/completions |
| routeD mock gateway | http://localhost:8802/_control/requests |
| hiveD Keeper | http://localhost:8803/healthz |
| mindD HTTP gateway | http://localhost:8804/ |

vibeD is on 8800 rather than `make dev`'s 8080 so the two clusters (and
anything else on 8080) can coexist. Ports 8801-8804 are Tilt port-forwards:
they exist while Tilt runs.

### Options

Pass Tilt arguments through `stack.sh`, or run Tilt directly:

```sh
testbed/stack/stack.sh up -- --prebuilt routed,mindd,hived   # released images, skip those builds
testbed/stack/stack.sh up -- --pools static-nginx            # fewer warm pools, faster start
testbed/stack/stack.sh up -- --parallel 2                    # two builds at once (needs a roomy podman machine)
tilt up -f testbed/stack/Tiltfile vibed routed               # only some services (deps come along)
```

`--prebuilt` pins routeD v0.1.4, mindD v0.2.0 and hiveD `latest`. vibeD always
builds from this checkout.

## Demo

Click the **demo** resource's trigger button in the Tilt UI, or:

```sh
make stack-demo
```

It takes about a minute. Each step is also its own button under `demo-steps`:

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
   manifests and starts a Run.
4. **vibeD** turns the results into a web page and deploys it: classified as
   static, a warm `static-nginx` sandbox is claimed, the source injected and
   Caddy routes `http://<label>.localhost` to it. Open the printed URL.

Running it again redeploys the same app with fresh results. `demo-reset`
deletes the app and clears local results.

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
├── k8s/               hiveD (Keeper + Postgres), routeD mock gateway
├── scripts/           podman build + kind load, dev keys, warm-pool re-check
├── demo/              one script per project + run.sh
└── .local/            generated, git-ignored: dev mindD keypair, demo output
```

Images are built with podman and loaded with `kind load` (`scripts/kind-build.sh`);
Tilt tags each build uniquely, so no registry is involved.

## Limits

- **hiveD runs without an executor.** Its only executor today (`local-docker`)
  needs a Docker or Podman socket, which a kind node doesn't have, so Runs stay
  `PENDING` and the hiveD to mindD and routeD wiring (which goes through Cells)
  isn't active. The Keeper API, CLI, storage and event log are real.
- **mindD keeps memory in RAM.** A pod restart clears it.
- Each project builds from whatever is checked out, including uncommitted
  changes. Check out `main` in the siblings (or use `--prebuilt`) for a clean
  demo.
- After vibeD deploys, `vibed-warm-pools` restarts the controller once the
  pools are Ready. The controller validates warm-pool images at startup and
  then every 2 minutes; on a fresh install the startup pass runs before any
  pool pod is Ready and deploys fail with `TemplateInvalid` until the next pass.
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

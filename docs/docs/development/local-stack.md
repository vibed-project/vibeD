---
sidebar_position: 3
title: Local stack (Tilt)
---

# Local stack: vibeD, routeD, mindD and hiveD

`testbed/stack/` brings up vibeD together with [routeD](/routed/), [mindD](/mindd/) and [hiveD](/hived/) on a local kind cluster, built from your checkouts, plus a guided demo that touches all four projects. Use it to test a change across projects or to show the stack to someone.

`make dev` stays the way to work on vibeD alone (with Keycloak and the observability stack). The stack runs on its own cluster, `vibed-stack`, so the two never collide.

## Prerequisites

- podman (with at least 20 GB free in the podman machine), kind, kubectl, helm, jq and [Tilt](https://tilt.dev). No host Go or Rust is needed: every image builds in podman.
- On Linux with rootless podman, deployed apps are served on host port 80, which a rootless user can't bind by default. Allow it until the next reboot with `sudo sysctl net.ipv4.ip_unprivileged_port_start=80`, or persist it in `/etc/sysctl.d/`.
- The sibling repositories checked out next to this one:

  ```
  vibeD-project/
  ├── vibeD/
  ├── routeD/
  ├── mindD/
  └── hiveD/
  ```

  If they live somewhere else, `export STACK_SRC=/path/to/dir-holding-them`.

## Start and stop

```bash
make stack-up       # create the kind-vibed-stack cluster if needed, then tilt up
make stack-status   # what is running
make stack-down     # delete the cluster
```

Press space for the Tilt UI (`http://localhost:10350`). The first build takes 30 to 40 minutes; after that Tilt rebuilds and rolls only what changed in any of the four repositories. `tilt down -f testbed/stack/Tiltfile` removes the workloads and keeps the cluster.

| What | Where |
|---|---|
| vibeD dashboard and API | `http://localhost:8800/` |
| vibeD MCP endpoint | `http://localhost:8800/mcp` |
| Deployed apps | `http://<label>.localhost/` (Caddy on host port 80) |
| routeD (OpenAI-compatible) | `http://localhost:8801/v1/chat/completions` |
| routeD mock gateway | `http://localhost:8802/_control/requests` |
| hiveD Keeper | `http://localhost:8803/healthz` |
| mindD HTTP gateway | `http://localhost:8804/` |

vibeD is on port 8800 rather than `make dev`'s 8080, so both clusters can run at once. Ports 8801 to 8804 are Tilt port-forwards and exist only while Tilt runs.

### Options

Pass Tilt arguments through `stack.sh`:

```bash
testbed/stack/stack.sh up -- --prebuilt routed,mindd,hived   # use released images, skip those builds
testbed/stack/stack.sh up -- --pools static-nginx            # fewer warm pools, faster start
testbed/stack/stack.sh up -- --parallel 2                    # two image builds at once
```

vibeD itself always builds from your checkout.

## Demo

```bash
make stack-demo
```

It takes about a minute and runs one step per project (each is also its own button in the Tilt UI):

1. **routeD** routes the same `model: auto` request four ways: plain, tagged as personal data, a prompt injection (blocked), and personal data with a forged tier hint (ignored).
2. **mindD** shows capability tokens: read/write, read-only, another tenant and another namespace.
3. **hiveD** applies a Colony, an Agent and an AgentVersion and starts a Run.
4. **vibeD** deploys a web page with the results to a warm `static-nginx` sandbox and prints its URL.

Running it again redeploys the same app. For a live agent demo afterwards, point an MCP client at `http://localhost:8800/mcp` (see [First deployment](../getting-started/first-deployment.md), with port 8800 instead of 8080).

## Limits

- hiveD runs without an executor, so Runs stay `PENDING` and the hiveD to mindD and routeD wiring is not active. The Keeper API, CLI, storage and event log are real.
- mindD keeps memory in RAM; a pod restart clears it.
- Each project builds from whatever is checked out, including uncommitted changes.
- Credentials are for development only and must never be used anywhere real.
- Rebuilds leave old build stages behind as untagged images (about 2 GB per vibeD rebuild). Check with `podman system df`; `make stack-prune` removes all untagged images, not only this stack's.

The full details are in [`testbed/stack/README.md`](https://github.com/vibed-project/vibeD/tree/main/testbed/stack).

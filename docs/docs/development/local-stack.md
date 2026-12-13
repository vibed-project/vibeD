---
sidebar_position: 3
title: Local stack (Tilt)
---

# Local stack: vibeD, routeD, mindD, hiveD and StewarD

`testbed/stack/` brings up vibeD together with [routeD](/routed/), [mindD](/mindd/), [hiveD](/hived/) and [StewarD](/steward/) on a local kind cluster, built from your checkouts, plus a guided demo that touches all five projects. Use it to test a change across projects or to show the stack to someone.

This page is the reference for contributors. For a walkthrough of what the demo does and shows, with real output, see [Try the whole stack](../getting-started/try-the-stack.md).

`make dev` stays the way to work on vibeD alone (with Keycloak and the observability stack). The stack runs on its own cluster, `vibed-stack`, so the two never collide.

## Prerequisites

- podman (with at least 20 GB free for it), kind, kubectl, helm, jq and [Tilt](https://tilt.dev). No host Go, Rust or Node is needed: every image builds in podman.
- On Linux with rootless podman, deployed apps are served on host port 80, which a rootless user can't bind by default. Allow it until the next reboot with `sudo sysctl net.ipv4.ip_unprivileged_port_start=80`, or persist it in `/etc/sysctl.d/`. `stack.sh` runs kind in a systemd user scope with `Delegate=yes`, which [kind's rootless mode](https://kind.sigs.k8s.io/docs/user/rootless/) needs.
- The sibling repositories checked out next to this one:

  ```
  vibed-project/
  ├── vibeD/
  ├── routeD/
  ├── mindD/
  ├── hiveD/
  └── StewarD/
  ```

  If they live somewhere else, `export STACK_SRC=/path/to/dir-holding-them`. Each project builds from whatever is checked out, including uncommitted changes.

## Start and stop

```bash
make stack-up       # create the kind-vibed-stack cluster if needed, then tilt up
make stack-status   # pods per namespace
make stack-down     # tilt down and delete the cluster
```

Press space for the Tilt UI (`http://localhost:10350`). The first build takes 30 to 40 minutes; after that Tilt rebuilds and rolls only what changed in any of the five repositories, and a restart with a warm podman cache takes a few minutes. `tilt down -f testbed/stack/Tiltfile` removes the workloads and keeps the cluster.

| What | Where | How |
|---|---|---|
| vibeD dashboard and API | `http://localhost:8800/` | kind port mapping (NodePort 31808) |
| vibeD MCP endpoint | `http://localhost:8800/mcp` | same |
| Deployed apps | `http://<label>.localhost/` | Caddy, kind port mapping 80 (NodePort 31080) |
| routeD (OpenAI-compatible) | `http://localhost:8801/v1/chat/completions` | Tilt port-forward |
| routeD mock gateway | `http://localhost:8802/_control/requests` | Tilt port-forward |
| hiveD Keeper | `http://localhost:8803/healthz` | Tilt port-forward |
| mindD HTTP gateway | `http://localhost:8804/` | Tilt port-forward |
| StewarD (UI, `/v1`, `/mcp`) | `http://localhost:8805/` | Tilt port-forward |

vibeD is on port 8800 rather than `make dev`'s 8080, so both clusters can run at once. Ports 8801 to 8805 are Tilt port-forwards and exist only while Tilt runs.

### What runs how

| Project | Built from | Deployed with | Notes |
|---|---|---|---|
| vibeD | this checkout: API, controller, router, three warm-pool templates | its Helm chart, `values-kind.yaml` plus `values/vibed.yaml` | agent-sandbox comes from upstream release manifests |
| routeD | `routeD/build/*.Dockerfile` (routeD and the mock gateway) | its Helm chart plus `values/routed.yaml`, inline mode | routing resources from `routeD/examples/001-route-cost-first-basic` |
| mindD | `mindD/Dockerfile` | its Helm chart plus `values/mindd.yaml` | in-memory backends, tenant isolation on; dev PASETO keypair in `.local/` |
| hiveD | `hiveD/Dockerfile` (Keeper) | `k8s/hived.yaml` (Keeper and Postgres) | no executor, insecure dev auth |
| StewarD | `StewarD/Containerfile` | `k8s/steward.yaml` | local mode, SQLite in an `emptyDir`, listens on the pod's loopback only |

StewarD's Helm chart deploys shared mode only (Postgres and OIDC), so the stack uses a small manifest for local mode instead. Local mode refuses any non-loopback listen address; Tilt's port-forward reaches the pod's `127.0.0.1`, kubelet probes can't, so the manifest has none. The demo reads the admin token with `stewardd ui` through `kubectl exec`.

Images are built with podman and loaded into the kind node with `kind load` (`scripts/kind-build.sh`). Tilt tags each build uniquely, so no registry is involved.

### Options

Pass Tilt arguments through `stack.sh`:

```bash
testbed/stack/stack.sh up -- --prebuilt routed,mindd,hived   # use released images, skip those builds
testbed/stack/stack.sh up -- --pools static-nginx            # fewer warm pools, faster start
testbed/stack/stack.sh up -- --parallel 3                    # image builds at once (default 1)
tilt up -f testbed/stack/Tiltfile vibed routed               # only some services (deps come along)
```

`--prebuilt` pins routeD v0.1.6, mindD v0.3.0 and hiveD v0.3.0. vibeD always builds from your checkout, and so does StewarD, which has no released image yet. On a running Tilt, `tilt args -- --prebuilt mindd` switches without a restart.

## Demo

```bash
make stack-demo
```

It takes a few seconds and runs one script per project from `testbed/stack/demo/`, each also its own button in the Tilt UI:

1. **routeD** (`routed.sh`) routes the same `model: auto` request four ways: plain, tagged as personal data, a prompt injection (blocked), and personal data with a forged tier hint (ignored and stripped).
2. **mindD** (`mindd.sh`) shows capability tokens: read/write, read-only, another tenant and another namespace.
3. **hiveD** (`hived.sh`) applies a Colony, an Agent and an AgentVersion, starts a Run, shows its (empty) event log and reads the Run over the Keeper's HTTP/JSON API.
4. **StewarD** (`steward.sh`) writes a profile through the REST API, then an agent calls `resolve` over MCP without a key (denied), with a narrow grant (only the granted, non-restricted entries), asks for more and suggests a change (both wait for the user), and is revoked; the ledger lists every read and `stewardd ledger verify` checks it.
5. **vibeD** (`vibed.sh`) deploys a web page with the results to a warm `static-nginx` sandbox and prints its URL.

Results land in `testbed/stack/.local/demo/`. Running it again redeploys the same app and starts StewarD over with an empty profile. `demo-reset` (or `demo/reset.sh`) deletes the app, clears the mock gateway's log, restarts StewarD and clears the results. For a live agent demo afterwards, point an MCP client at `http://localhost:8800/mcp` (see [First deployment](../getting-started/first-deployment.md), with port 8800 instead of 8080).

## Limits

- hiveD runs without an executor (its only one, `local-docker`, needs a Docker or Podman socket that a kind node doesn't have), so Runs stay `PENDING` and the hiveD to mindD and routeD wiring is not active. The Keeper API, CLI and storage are real.
- StewarD runs in local mode, so hiveD run tokens (shared mode only) are not part of the demo.
- mindD keeps memory in RAM and StewarD its database in an `emptyDir`; a pod restart clears both.
- Credentials are for development only and must never be used anywhere real.
- Rebuilds leave old build stages behind as untagged images (about 2 GB per vibeD rebuild). Check with `podman system df`; `make stack-prune` removes all untagged images, not only this stack's.

The full details are in [`testbed/stack/README.md`](https://github.com/vibed-project/vibeD/tree/main/testbed/stack).

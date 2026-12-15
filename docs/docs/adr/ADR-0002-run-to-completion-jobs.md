---
sidebar_position: 2
---

# ADR-0002: Run-to-completion jobs (`VibedJob`)

- Status: Accepted (2026-12-13)
- Target: the release after v0.8.0
- Related: hiveD ADR-0003 (the vibeD executor contract), which lists what
  hiveD needs from vibeD to run agent Cells here

## Context

vibeD runs long-lived web apps. A `VibedApp` is built from source, gets a
sandbox from a warm pool whose image is fixed per template, is injected with
its source by `vibed-agent`, and is served at a URL until it is deleted or
suspended.

Some workloads are not apps. hiveD runs each attempt of an agent run in an
isolated sandbox it calls a Cell: a prebuilt image (the hiveD Drone and the
agent) that starts, works, and exits. hiveD needs to know how it exited and
to read its output afterwards, and nothing may connect to it. None of that
fits a `VibedApp`:

- A warm-pool sandbox runs a template image, not the client's image.
- An app is restarted, probed, routed and suspended; a run must happen once.
- The app's exit code is seen by `vibed-agent` but never reported.
- Logs come from a live pod, and the app's output stays in the agent's
  in-memory buffer.

Constraints:

- Keep `VibedApp` and everything that reads it (router, dashboard, MCP) as
  it is.
- The same isolation as the general lane: a Kata microVM in production.
- Nothing here may widen what an untrusted workload can do.

## Decision drivers

1. Run a client's image once and report its exit code, including a kill for
   memory.
2. Keep its output readable after it exits, until it is deleted.
3. Stop it without deleting it, so its output and exit code survive.
4. Create by a client-chosen name, safely retried; list by client labels.
5. No inbound path, ever.
6. Off by default; an operator chooses which images may run.

## Considered options

1. **A second CRD, `VibedJob`, run by vibed-controller as one Pod.**
2. **A run-to-completion mode of `VibedApp`.** One CRD, but its phases,
   routing, suspend and source fields would each need an exception, and
   every reader of `VibedApp` would have to ignore jobs.
3. **Pods written by the API server, with no CRD.** Least code, but it
   bypasses the controller, so the custom resource would no longer be the
   source of truth, and quota, audit and authorization would need their own
   wiring.

## Decision

Option 1.

`VibedJob` (`vibed.dev/v1alpha1`, short name `vjob`) lives in the tenant's
apps namespace, like `VibedApp`. vibed-controller, started with `--jobs`,
runs each as one Pod named after the job and owned by it:

- `restartPolicy: Never`, the image, command, args and literal environment
  of the spec, and CPU and memory requests equal to limits.
- `runtimeClassName` from `runtime.defaultClass` (Kata in production), and
  the placement of `runtime.nodeSelector` and `runtime.tolerations`.
- No service account token, no service links, non-root, read-only root
  filesystem, no privilege escalation, all capabilities dropped, seccomp
  `RuntimeDefault`, and an emptyDir at `/tmp`.
- No Service and no route. A NetworkPolicy gives job Pods no ingress at all
  and the same egress as sandboxes.

The job's status follows the Pod: `Pending`, `Running`, `Succeeded` or
`Failed`, with a reason, the exit code, whether it was killed for memory,
and its start and finish times. The Pod is kept after it exits, so its logs
stay readable until the job is deleted, which deletes the Pod.

**Stop** is `spec.stop`. The controller sets the Pod's
`activeDeadlineSeconds` to the time it has run, so the kubelet sends SIGTERM
and, after the job's stop grace period, SIGKILL, and the Pod stays. A
container that can never start (a container config error, such as an image
that runs as root) fails the job and its Pod is deleted; image pull errors
leave it pending, since they can pass.

**Secrets.** `secret_env` values never enter the job's spec, which lists only
their names. The API server creates the job, then an immutable Secret named
after the job's UID and owned by the job, and the Pod refers to it. The API
server may create Secrets and not read them, so it cannot leak one it did not
just receive. If it fails between the two writes, repeating the create stores
the Secret; the controller fails a job whose Secret has not come after two
minutes. Considered and not done: a hash of the values in the spec, to detect a
changed value on a repeated create (it would let a reader of the spec guess
weak secrets offline), and references to existing Secrets or a secret store (a
client would need write access to it, and vibeD a policy for who may refer to
what).

**Egress.** A job names external hosts and in-cluster Services. Hosts go
through the same egress proxy as apps: the authorizer matches a connection's
source to the job by the Pod IP in the job's status. A container can connect
before that IP is there, so the authorizer waits up to three seconds for an
unknown source while a job is starting. Services are opened by a NetworkPolicy
per job, because the proxy speaks only HTTP on ports 80 and 443 and refuses
in-cluster addresses in production. The operator lists the Services that may be
named, and both the API server and the controller check the list: the controller
could otherwise be used to open any Service in the cluster.

**API.** `/v1/jobs` creates (by client-chosen name: the same spec again
returns the job, a different one is a conflict), lists by label selector,
gets, stops, deletes and streams logs. `/v1/capabilities` tells a client
whether jobs are on and how they are isolated, so it can refuse to rely on a
feature that is missing. An operator enables jobs with `jobs.enabled`, lists
the image prefixes that may run, and sets resource, deadline and per-owner
limits. The authorizer seam gets `job.get`, `job.create`, `job.stop` and
`job.delete`; without one, a job is its owner's alone.

## Consequences

- A job does not come from a warm pool, so it pays a cold start: a Kata
  microVM boot and, the first time on a node, an image pull.
- The VibedJob CRD is new. Helm installs CRDs only on first install, so an
  upgraded install needs it applied once by hand before enabling jobs, and
  the controller refuses `--jobs` without it.
- Pod creation is granted to the controller only in the namespaces jobs run
  in, not cluster-wide.
- Kubernetes has no per-Pod process limit, so a job's process count is
  bounded only by the node's kubelet setting (and, under Kata, the guest).
- Egress is only as strict as the network plugin: a plugin that isolates a new
  Pod late lets a job connect anywhere in that time.
- Repeating a create with other secret values returns the job with its first
  ones. vibeD does not detect the difference, because it cannot read them.

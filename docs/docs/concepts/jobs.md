---
sidebar_position: 7
---

# Jobs

A **job** runs a container image to completion, once, in its own isolated
Pod. Where an [app](app-lifecycle.md) is built from source and served at a URL
until it is deleted, a job starts, works, exits, and reports how it exited.
Its output stays readable until the job is deleted.

Jobs are for workloads such as agent runs: hiveD can run each attempt of an
agent run as a job. The design is recorded in
[ADR-0002](../adr/ADR-0002-run-to-completion-jobs.md).

Jobs are **off by default**. They are not available over MCP or in the
dashboard yet, only through the [HTTP API](../reference/http-api.md#jobs).

## What a job gets

Every job is one Pod, named after the job, with:

- the image, command, args and environment of the request;
- CPU and memory requests equal to its limits, from the request or the
  operator's defaults;
- the RuntimeClass of `runtime.defaultClass`, a Kata microVM in production,
  and the placement of `runtime.nodeSelector` and `runtime.tolerations`;
- `restartPolicy: Never`: a job runs once;
- no service account token, no Service, no route and no inbound traffic;
- a non-root user, a read-only root filesystem with a writable `/tmp`, no
  privilege escalation and no capabilities.

An image whose user is root cannot run as a job: the job fails with reason
`Invalid`. Build images with a numeric non-root `USER`, as distroless
`:nonroot` images have.

A job does not come from a warm pool, so it pays a cold start: a microVM boot,
and an image pull the first time on a node.

## Lifecycle

| Phase | Meaning |
|---|---|
| `Pending` | The Pod is being created, scheduled or pulled. `reason` says what it waits for (`ImagePullFailed`, `Unschedulable`) when the Pod says so. |
| `Running` | The container runs. |
| `Succeeded` | The container exited with code 0. |
| `Failed` | Anything else. `reason` says what. |

| Reason | Meaning |
|---|---|
| `Exited` | The container exited by itself; `exit_code` has the code. |
| `OOMKilled` | Killed for exceeding its memory limit. |
| `Stopped` | Stopped on request. |
| `DeadlineExceeded` | Ran past its active deadline. |
| `Invalid` | Could not be started as specified, such as an image that runs as root. |
| `SecretMissing` | The Secret with the job's `secret_env` is not there. The job waits two minutes for it, then fails. |
| `ServiceMissing` | A Service in `allowed_services` does not exist, lacks the port or selects no Pods. The job stays `Pending` until it does, or until it is stopped or deleted. |
| `PodRefused` | Kubernetes refuses the Pod, such as for a full ResourceQuota or a Pod Security rule; `message` says why. The job stays `Pending` and is retried until it is stopped or deleted. |
| `PodFailed` | The Pod failed without the container exiting, such as an eviction. |
| `PodLost` | The Pod was deleted while the job ran. |

**Stop** sends the container SIGTERM, then SIGKILL after the job's stop grace
period (default 10 seconds, at most 5 minutes). The job and its Pod stay, so
its logs and exit code can still be read. Stopping a finished job changes
nothing.

**Delete** removes the job and its Pod, with its logs.

## Create, retry, find

A client chooses the job's name. Creating a job again with the same spec and
labels returns the existing one (`200`), so a client can retry safely; a
different spec under the same name is refused (`409`).

Labels set at create time are copied to the Pod, and `GET /v1/jobs?selector=`
lists the jobs that match a label selector. Keys under `vibed.dev/`,
`agents.x-k8s.io/` and `kubernetes.io/` are vibeD's and Kubernetes' own and
are refused.

```bash
curl -sS -X POST "$VIBED/v1/jobs" -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' -d '{
    "name": "report-42",
    "image": "ghcr.io/acme/report@sha256:…",
    "args": ["--month", "2026-11"],
    "env": [{"name": "LOG_LEVEL", "value": "info"}],
    "labels": {"acme.dev/batch": "november"},
    "resources": {"cpu": "1", "memory": "512Mi"},
    "active_deadline": "30m"
  }'

curl -sS "$VIBED/v1/jobs/report-42" -H "Authorization: Bearer $TOKEN"
curl -sS -N "$VIBED/v1/jobs/report-42/logs?follow=true" -H "Authorization: Bearer $TOKEN"
curl -sS -X POST "$VIBED/v1/jobs/report-42/stop" -H "Authorization: Bearer $TOKEN"
curl -sS "$VIBED/v1/jobs?selector=acme.dev/batch%3Dnovember" -H "Authorization: Bearer $TOKEN"
```

**Jobs of a hive.** With [Keeper tokens](../configuration/authentication.md#hived-keeper-tokens),
a job created by hiveD is owned by `hived:<hive>` and carries the labels
`vibed.dev/hived-hive`, `vibed.dev/hived-colony`, `vibed.dev/hived-run` and
`vibed.dev/hived-attempt`, taken from the token and not from the request. A
run token sees only the jobs of its Run; an operator token those of its
Colony, or all of the hive's.

`GET /v1/capabilities` says whether this installation serves jobs, and
whether they run in a microVM (`isolation: vm`) or under the cluster default
(`none`), so a client can refuse to rely on them when they are missing.

## Secrets

Values in `env` are stored in the job's spec, where anyone who can read
`VibedJob`s sees them. Pass secret values in `secret_env` instead:

```json
"secret_env": [{"name": "API_TOKEN", "value": "…"}]
```

- vibeD puts the values in a Kubernetes Secret named `vjob-<job UID>` in the
  job's namespace. The job's spec lists only the names, and the container gets
  the values as environment variables.
- No response returns a value. vibeD's API server may create Secrets in the
  namespaces jobs run in, but not read them.
- The Secret cannot be changed, and is deleted with the job.
- Creating the same job again does not compare the values, since vibeD cannot
  read them: the job keeps the ones it was created with. To use new values,
  delete the job or pick another name.
- If a create fails while storing the values, the job exists without them.
  Sending the same request again stores them.

The values are protected as any Kubernetes Secret is: whoever may read Secrets
or start Pods in the jobs' namespace can get them, and encryption at rest is up
to the cluster.

## Network access

Nothing can connect to a job. What a job can reach beyond cluster DNS depends on
the operator's setup, which `GET /v1/capabilities` reports as `jobs.egress`:

| `jobs.egress` | Chart values | A job reaches |
|---|---|---|
| `allowlist` | `networkPolicy.enabled` and `egressControl.enabled` | only what its `egress` names |
| `public` | `networkPolicy.enabled` | that, and the public internet |
| `open` | neither | anything |

A job names what it needs when it is created:

```json
"egress": {
  "allowed_hosts": ["api.example.com", "*.example.org"],
  "allowed_services": ["hived/hived-keeper:8080"]
}
```

- **`allowed_hosts`** are external hosts, reached over HTTP on port 80 and HTTPS
  on 443 through the [egress proxy](../configuration/egress-control.md). The
  job's environment gets `HTTP_PROXY`, `HTTPS_PROXY` and `NO_PROXY` in both
  cases, unless it sets them itself. The operator's `systemHosts` are allowed
  for every job too. Without egress control the list limits nothing.
- **`allowed_services`** are in-cluster Services, as `namespace/service:port`.
  The job connects to them directly, with any protocol. The operator lists the
  Services that jobs may name in `jobs.allowedServices`; any other is refused
  with `400`. vibeD opens each with a NetworkPolicy for that job alone, to the
  Pods the Service selects when the job starts. If the Service does not exist
  yet, the job waits with reason `ServiceMissing`. The Service's own namespace
  must also let the job in, if it has policies of its own.

:::caution Your network plugin enforces this
A NetworkPolicy does nothing without a network plugin that supports it, and a
plugin must isolate a Pod before it starts. Kind's default plugin starts about
a second late, so a job there can make a connection in that time that should be
blocked.
:::

## Enabling jobs

```yaml
jobs:
  enabled: true
  allowedImages:               # prefixes; end each with "/"
    - ghcr.io/acme/
  requireDigest: true          # only @sha256: references
  allowedServices:             # in-cluster Services a job may ask to reach
    - hived/hived-keeper:8080
  maxActivePerOwner: 20        # jobs of one owner that have not finished
  maxActiveDeadline: 24h       # also the deadline of a job that sets none
  defaultResources: { cpu: 500m, memory: 256Mi }
  maxResources: { cpu: "4", memory: 8Gi }
networkPolicy:
  enabled: true                # job Pods: no ingress, limited egress
```

With `allowedImages` empty, every image is refused. The chart grants the
controller Pod creation, and the API server Secret creation, only in
`namespaces.apps` and `jobs.extraNamespaces`.

**Upgrading.** Helm installs CRDs only on the first install. On an install
that predates jobs, apply the CRD once before enabling them; the controller
refuses `--jobs` without it:

```bash
kubectl apply -f deploy/helm/vibed/crds/vibed.dev_vibedjobs.yaml
```

## Limits today

- **Egress credentials** (secrets the gateway adds to requests) are for apps
  only.
- **Processes.** Kubernetes has no per-Pod process limit: the node's kubelet
  setting (and, under Kata, the guest) bounds it.

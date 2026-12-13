---
sidebar_position: 2
title: Quickstart
---

# Quickstart

This page takes you from nothing to a running Keeper with a Colony, an Agent
and a Run. Everything here works against v0.4.0.

Read the honest ending first: the Run you create at the end will sit in
`RUN_PHASE_PENDING` and never execute, because the compose stack configures
no Executor. To run Cells, add the overlay in `deploy/compose/cells.yaml`; see
`deploy/compose/README.md`. See [Roadmap](./roadmap.md).

## Prerequisites

- podman or docker, with compose support. The dev stack runs the Keeper and
  Postgres as containers.
- Optionally a Go toolchain, if you want to `go install` the CLI or build
  from source.

## Install the CLI

Three options.

**Release binaries.** Every [release](https://github.com/vibed-project/hiveD/releases)
attaches `hived` and `hived-keeper` binaries for linux, macOS and Windows on
amd64 and arm64, plus a `checksums.txt`. Since v0.3.0 the Linux archives also
carry `hived-drone`, and releases sign `checksums.txt` and the Keeper and
Drone images with [Sigstore](https://www.sigstore.dev/)
cosign, keyless; there is no key to download. With cosign v2.4 or newer:

```bash
VERSION=X.Y.Z   # the release you downloaded
cosign verify-blob checksums.txt \
  --bundle checksums.txt.sigstore.json \
  --certificate-identity "https://github.com/vibed-project/hiveD/.github/workflows/ci.yaml@refs/tags/v${VERSION}" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
sha256sum -c checksums.txt --ignore-missing

cosign verify "ghcr.io/vibed-project/hived-keeper:v${VERSION}" \
  --certificate-identity "https://github.com/vibed-project/hiveD/.github/workflows/ci.yaml@refs/tags/v${VERSION}" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

Verify `ghcr.io/vibed-project/hived-drone` the same way. Images built from
`main` are signed too; their certificate identity ends in `@refs/heads/main`
instead of the tag.

**With a Go toolchain:**

```bash
go install github.com/vibed-project/hiveD/cmd/hived@latest
```

**From a checkout**, which builds through the pinned toolchain container:

```bash
make build-cli   # produces bin/hived
make build       # produces bin/hived-keeper
```

## The Keeper container image

The Keeper ships as a container image:

```bash
docker pull ghcr.io/vibed-project/hived-keeper:v0.4.0
```

The image is multi-arch (linux amd64 and arm64). The Drone, which runs inside
each Cell, has its own image, published with every release since v0.3.0:

```bash
docker pull ghcr.io/vibed-project/hived-drone:v0.4.0
```

Pin a version tag. `:latest` is republished on every push to `main`, not only
on releases, so it does not track the newest release and can move under you.

## Start a Keeper

From a checkout of the repository:

```bash
make compose-up     # Keeper + Postgres
make compose-logs
make compose-down   # tears down, including volumes
```

`make compose-up` runs `podman compose -f deploy/compose/docker-compose.yaml
up -d --build`, or `docker compose` when podman is not installed or
`HIVED_CONTAINER_ENGINE=docker` is set. The same file also works directly:

```bash
docker compose -f deploy/compose/docker-compose.yaml up -d --build
```

Check that it came up:

```bash
curl localhost:8080/healthz    # {"status":"ok"}
curl localhost:8080/readyz     # {"status":"ready"} once Postgres is reachable
curl localhost:9090/metrics    # Prometheus metrics, separate port
```

The compose file also defines a mindD service behind the `mind` profile.
Nothing in this quickstart uses it, so you do not need it. See
`deploy/compose/README.md` to start it.

### Keeper configuration

The Keeper is configured entirely through environment variables.

| Variable | Default | Meaning |
|---|---|---|
| `HIVED_PG_DSN` | `postgres://hived:hived@localhost:5432/hived?sslmode=disable` | Postgres connection string |
| `HIVED_LISTEN_ADDR` | `:8080` | API listener (connect-go: gRPC, gRPC-Web, HTTP/JSON) |
| `HIVED_METRICS_ADDR` | `:9090` | Prometheus listener, deliberately a separate port |
| `HIVED_LOG_LEVEL` | `info` | `debug`, `info`, `warn`, `error` |
| `HIVED_LOG_FORMAT` | `json` | `json` or `text` |
| `HIVED_AUTO_MIGRATE` | `true` | Run schema migrations on startup |
| `HIVED_SIGNING_KEY_FILE` | none | Secret signing key. Required unless insecure dev auth is on (since v0.2.0) |
| `HIVED_TRUSTED_KEYS_FILE` | none | More public keys to accept, one hex key per line, for rotation (since v0.2.0) |
| `HIVED_HIVE_NAME` | `default` | Written into every token and checked on verification (since v0.2.0) |
| `HIVED_INSECURE_DEV_AUTH` | `false` | Accept every request without a token. Local development only; the compose stack sets it (since v0.2.0) |

### Running Cells

New in v0.2.0. By default the Keeper runs nothing. The Drone, `hived-drone`,
is new in v0.3.0, with its image `ghcr.io/vibed-project/hived-drone`.
The compose stack does not configure the Scheduler; `deploy/compose/cells.yaml`
is an overlay that does. Since v0.3.0 it runs an agent end to end on one machine:
it turns the Scheduler on, with the Drone in each Cell, the `fake` model and
mindD for checkpoints. It needs two signing keys and the Drone image on the
engine, and it turns insecure dev auth off. `deploy/compose/README.md`
("Running Cells") has the commands. Development only.

`examples/hello-agent` is the smallest complete Agent on that stack: a Run
that calls a real MCP tool through the Tool Broker, on the `fake` model or on
Ollama. Its README shows how to start the stack with its tool server through
`make test-acceptance`, which needs Docker, and then:

```bash
hived apply -f examples/hello-agent/hello.yaml
hived apply -f examples/hello-agent/version-fake.yaml
hived --colony demo run hello --name hello-1 --input '{"name":"colony"}'
hived --colony demo get run hello-1      # SUCCEEDED, output "Hello, colony!"
hived --colony demo logs hello-1
```

| Variable | Default | Meaning |
|---|---|---|
| `HIVED_EXECUTOR` | none | `local-docker` turns the Scheduler on. Needs `HIVED_SIGNING_KEY_FILE` and cannot be combined with insecure dev auth. |
| `HIVED_ENGINE_SOCKET` | `/var/run/docker.sock` | Docker or Podman socket. **Access to it is equivalent to root on the engine host.** |
| `HIVED_KEEPER_CONTAINER` | none | Name of the Keeper's own container. The Keeper must run as a container on that engine. |
| `HIVED_CELL_KEEPER_URL` | none | How a Cell reaches the Keeper, such as `http://keeper:8080`. The host name becomes the Keeper's name on Cell networks. |
| `HIVED_DRONE_IMAGE` | none | Image for AgentVersions without `spec.runtime.image`. Images must already be on the engine. |
| `HIVED_ENGINE_ALLOW_HOST_ACCESS` | `false` | Accept Podman, or Docker older than 28, where **Cells can reach services on the engine host**. |
| `HIVED_CELL_RETENTION` | `0s` | How long the stopped Cells of a finished Run, and so its `hived logs`, are kept after it ends. The Cells of lost attempts are kept until the Run is finished either way. |

Turning the Scheduler on also schedules every Run already `PENDING`. The
released image runs as an unprivileged user, which needs permission to use the
socket. A Cell gets `HIVED_KEEPER_URL`, `HIVED_BOOTSTRAP_TOKEN`,
`HIVED_COLONY`, `HIVED_RUN` and `HIVED_ATTEMPT`, plus the AgentVersion's
`spec.runtime.env`, which may not use names starting `HIVED_`.

To serve models, configure a provider. Drones then get the
OpenAI-compatible Model Gateway, and an AgentVersion's `spec.model.provider`
must name a configured provider.

| Variable | Default | Meaning |
|---|---|---|
| `HIVED_MODEL_BASE_URL` | none | An OpenAI-compatible API, such as `https://api.openai.com/v1` or `http://ollama:11434/v1`. The Keeper must be able to reach it; Cells never do. |
| `HIVED_MODEL_PROVIDER` | `openai` | Name of that API in `spec.model.provider`. |
| `HIVED_MODEL_API_KEY_FILE` | none | File holding its API key. Needs `https`, except to loopback. |
| `HIVED_MODEL_MAX_TOKENS_FIELD` | `max_tokens` | Field used to cap replies. Some models need `max_completion_tokens`. |
| `HIVED_MODEL_FAKE` | `false` | Adds the provider `fake`, which calls no model. For tests and demos. |
| `HIVED_MODEL_FAKE_SCRIPT` | none | Path to a file of scripted replies for `fake`, which needs `HIVED_MODEL_FAKE=true`: a JSON list such as `[{"content":"hi"}]`, or an object of lists keyed by model name with `"*"` as the default. Replies may set `delay_ms` and use `{{tool.<path>}}` from the latest tool result; see `examples/hello-agent`. |

See [Model Gateway](./architecture.md#model-gateway) for what it allows.

To let Runs use MCP tools, name the servers the Keeper may contact. Without
this no tool server is contacted.

| Variable | Default | Meaning |
|---|---|---|
| `HIVED_TOOL_ENDPOINTS` | none | Comma-separated URLs of MCP servers, such as `http://tools:9000/mcp`. A Tool whose endpoint is not inside one of them is never contacted. The Keeper sends no credentials, so the server must accept it, and only it. |
| `HIVED_TOOL_CALL_TIMEOUT` | `60s` | How long one call may take. After it the outcome is unknown. |
| `HIVED_TOOL_CALL_RETENTION` | `720h` | How long call records, which hold tool arguments and results, are kept. |

See [Tool Broker](./architecture.md#tool-broker).

To give Runs memory, set the first three of these together. Without them
Drones get no mindD access.

| Variable | Default | Meaning |
|---|---|---|
| `HIVED_MIND_ENDPOINT` | none | How a Cell reaches mindD, such as `http://mind:7777`. The host name becomes mindD's name on Cell networks and must differ from the Keeper's. |
| `HIVED_MIND_SIGNING_KEY_FILE` | none | Key that signs mindD tokens. mindD is configured with its public half. It must not be a key the Keeper trusts. |
| `HIVED_MIND_CONTAINER` | none | Name of the mindD container on the same engine. **Cells can reach every port it listens on.** |
| `HIVED_MIND_KV_NAMESPACE` | `hived-state` | `kv` namespace declared in mindD's configuration. |
| `HIVED_MIND_EPISODIC_NAMESPACE` | `hived-transcripts` | `episodic` namespace declared there. |

mindD must run with `tenant_isolation: true`, or Colonies can read each
other's memory. Even then, **Runs of one Colony can read and write each
other's memory.** `deploy/compose/mind.yaml` is a working configuration.

`hived-keeper` has five subcommands: `serve`, `migrate <up|down|status>`,
`key`, `token` (see [Authentication](#authentication)) and `version`. `key`
and `token` are new in v0.2.0.

## Apply a Colony

Manifests use a Kubernetes-style envelope: `apiVersion`, `kind`, `metadata`,
`spec`. The only accepted `apiVersion` is `hived/v1alpha1`; anything else is
rejected rather than silently reinterpreted. Unknown fields are also rejected,
so a typo fails the apply instead of producing an empty spec.

```yaml
# colony.yaml
apiVersion: hived/v1alpha1
kind: Colony
metadata:
  name: acme
spec:
  displayName: Acme Corp
  quotas:
    maxConcurrentRuns: 4
    tokenBudget: 1000000
    costBudget: "25.00"
  memoryRoot: colony/acme
```

```bash
hived apply -f colony.yaml
hived get colonies
```

Colony is the only hive-scoped kind: it has no `metadata.colony` of its own.
Quotas and policies are stored but not enforced.

## Apply an Agent and an AgentVersion

`Agent` is the mutable envelope. The real definition lives on `AgentVersion`,
whose spec is immutable after creation. Both carry `metadata.colony`, which is
required.

```yaml
# agent.yaml
apiVersion: hived/v1alpha1
kind: Agent
metadata:
  name: greeter
  colony: acme
spec:
  description: says hello
---
apiVersion: hived/v1alpha1
kind: AgentVersion
metadata:
  name: greeter-v1
  colony: acme
spec:
  agent: greeter
  version: v1
  instructions: "Say hello politely, then stop."
  model:
    provider: openai
    name: gpt-4o-mini
  limits:
    maxSteps: 8
    maxTokens: 20000
    timeout: 300s
```

```bash
hived apply -f agent.yaml
```

`apply -f` accepts a file, a directory (which applies `*.yaml`, `*.yml` and
`*.json` in filename order), or `-` for stdin. Multi-document YAML works, and
so do `---` separators with trailing comments and the `...` end-of-document
marker.

The order matters since v0.2.0: the Keeper rejects
an Agent whose Colony does not exist, and an AgentVersion or Run whose Agent
does not exist, with `FailedPrecondition`. Apply the Colony first, and keep
the Agent above its AgentVersion in a multi-document file. Names must be
DNS-1123 subdomains (lowercase alphanumerics, `-` and `.`).

Applying a *different* AgentVersion spec to the same name is rejected as
immutable. Re-applying an identical one is a no-op success and does not even
advance `resourceVersion`.

## List and inspect

```bash
hived get colonies
hived --colony acme get agents
hived --colony acme get agentversions
hived --colony acme get agent greeter
hived --colony acme get agents -o json
hived --colony acme get agentversions -o yaml
```

`get <kind>` with no name lists; with a name it fetches one object. Lists in
`table` format print a per-kind column set; a single object always prints as
YAML unless you ask for `-o json`.

Aliases work as you would expect: `co`, `colonies`, `ag`, `agents`, `av`,
`agentversions`, `runs`, `tools`. The full list is in the
[CLI reference](./cli.md#kind-aliases).

Colony-scoped kinds need `--colony`. Since v0.2.0, `hived get agents`
without it fails with `InvalidArgument`. A v0.1.0 Keeper instead returns every
Colony's resources, which is a known v0.1.0 limitation.
`hived get colonies` never needs it.

## Watch

`watch` streams `ADDED`, `MODIFIED`, `DELETED` and `BOOKMARK` events for a
kind, printing type, resource version and name as tab-separated lines. Press
Ctrl-C to stop.

```bash
hived --colony acme watch agents
```

To pick up exactly where a `List` left off, pass the list's
`listMeta.resourceVersion`:

```bash
hived --colony acme watch runs --since-resource-version 42
```

`hived watch` ignores `--output` and does not reconnect if the Keeper
restarts.

## Create a Run

```bash
hived --colony acme run greeter --name run-1 --input '{"question":"hi"}'
hived --colony acme get runs
```

The Run's phase is `RUN_PHASE_PENDING` (a v0.1.0 CLI also prints a warning
to stderr):

```
COLONY  NAME   AGENT    PHASE
acme    run-1  greeter  RUN_PHASE_PENDING
```

It stays there. `RunService.Apply` always persists a new Run as `PENDING`
with `attempt` 0. The compose stack configures no
[executor](#running-cells), so no Scheduler picks it up.

`--name` and `--colony` are both required. `--input` must be a JSON object.

## Events

```bash
hived --colony acme events run-1
```

The event log is append-only and per Run. In v0.1.0 nothing emits into it. Since
v0.2.0 the Scheduler records its decisions there when an
[executor](#running-cells) is configured. The CLI has no command to write an
Event. The vocabulary is fixed in ADR-0005.

## What deliberately fails

```bash
hived approve run-1
```

It fails, because there is no Approval of that name: since v0.4.0
`hived approve` takes the name of an Approval, which a Policy creates when it
holds a tool call (see the [CLI reference](./cli.md#hived-approve)). In v0.3.x
it exits non-zero with a "not implemented" message. Since v0.3.0, `hived logs run-1` works once the
Keeper runs Cells; on a Keeper without an executor it fails with
`CodeUnimplemented`. In v0.2.0 it exits non-zero too.

## Pointing the CLI elsewhere

```bash
hived --server https://keeper.example.internal --token "$HIVED_TOKEN" get colonies
```

`--token` is sent as a bearer token on every request, including streams. A
v0.1.0 Keeper accepts anything, including no token at all. Since v0.2.0 the
Keeper verifies it; see [Authentication](#authentication).

## Authentication

New in v0.2.0. The compose stack runs with
`HIVED_INSECURE_DEV_AUTH=true`, so the commands above need no token, and it
publishes the Keeper on `127.0.0.1` only. To run a Keeper that verifies
tokens, create a signing key once:

```bash
hived-keeper key generate --out keeper.key   # mode 0600, never overwrites
HIVED_SIGNING_KEY_FILE=keeper.key hived-keeper serve
```

Then issue operator tokens wherever the key is available:

```bash
export HIVED_TOKEN=$(hived-keeper token issue --key keeper.key \
  --subject alice --colony acme)             # one Colony, 8h
hived --token "$HIVED_TOKEN" --colony acme get agents
```

`--all-colonies` issues a hive-wide token, which is needed to create a new
Colony. `--ttl` changes the lifetime, up to `168h` (7 days), and `--hive` must match the Keeper's
`HIVED_HIVE_NAME`. Whoever can read the key can issue any token. There is no
per-token revocation: to cut access early, replace the signing key and restart.
To rotate without cutting access, also list the old public key in
`HIVED_TRUSTED_KEYS_FILE` until its tokens expire. The Keeper does not
terminate TLS, so put TLS in front of it before sending tokens over a network.

## Next

- [Resource reference](./resources.md) for every spec field you can put in a
  manifest.
- [CLI reference](./cli.md) for every command and flag.
- [Architecture](./architecture.md) for what the Keeper is doing underneath.

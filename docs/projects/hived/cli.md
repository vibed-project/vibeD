---
sidebar_position: 5
title: CLI reference
---

# `hived` CLI reference

`hived` drives a hiveD Keeper: apply resources, inspect Runs, watch events.
This page documents every command and flag that exists in v0.3.0, and marks
what is new since v0.2.0. Commands described in the design brief but
not implemented are listed at the bottom.

```
hived [command] [flags]
```

## Persistent flags

These are accepted by every subcommand.

| Flag | Type | Default | Meaning |
|---|---|---|---|
| `--server` | string | `http://localhost:8080` | hiveD Keeper base URL. |
| `--colony` | string | `""` | Colony to scope colony-scoped commands to. |
| `--token` | string | `""` | Bearer token, sent as `Authorization: Bearer <token>` on unary **and** streaming requests. An operator token from `hived-keeper token issue`; unnecessary with insecure dev auth. A v0.1.0 Keeper ignores it. Without it, `hived` sends the sign-in that [`hived login`](#hived-login) kept for `--server`, if any (since v0.5.0). |
| `-o`, `--output` | string | `table` | Output format: `table`, `json` or `yaml`. Validated before the command runs, so a bogus value fails rather than printing nothing. |
| `--timeout` | duration | `30s` | Per-request timeout. `0` disables it. |

### How `--timeout` applies

- Unary commands get it as a context deadline, which bounds the whole request.
- `apply` applies it per document, so a 100-document manifest does not fail
  because the whole apply took longer than one request's timeout.
- Streaming commands (`watch`, `logs`) are not bounded by it. It still applies to dial
  and response headers on the transport, so a black-hole server cannot hang
  the CLI, but an established stream stays open.

Ctrl-C cancels in-flight requests and streams.

## Commands

### `hived apply`

```
hived apply -f FILE|DIR|-
```

Create or update resources from a manifest.

| Flag | Type | Default | Meaning |
|---|---|---|---|
| `-f`, `--filename` | string | `""` | Manifest file, directory, or `-` for stdin. Required. |

Behaviour:

- Manifests use the envelope `apiVersion` / `kind` / `metadata` / `spec`. The
  only accepted `apiVersion` is `hived/v1alpha1`.
- Accepted kinds: `Colony`, `Agent`, `AgentVersion`, `Run`, `Tool`, and since
  v0.3.0 `Policy`.
- Multi-document YAML is supported, including `--- # comment` separators and
  the `...` end-of-document marker. Empty and comment-only documents are
  skipped.
- A directory applies `*.yaml`, `*.yml` and `*.json`, sorted by filename.
- Unknown fields are an error. A typo such as `dispalyName` fails the apply
  instead of creating a resource with an empty spec.
- Apply is not atomic. On failure partway through, the CLI reports how many
  documents landed and how many were never attempted.
- Error messages name the kind, colony, name and document position. They never
  include the document body, which carries instructions and tool config and
  would otherwise end up in CI logs.
- The applied object is printed per `--output`.

The Colony a resource belongs to comes from `metadata.colony` in the manifest,
not from `--colony`.

Since v0.2.0 the Keeper also validates what you apply:

- A colony-scoped manifest with no `metadata.colony` fails with
  `InvalidArgument`.
- Colony names and `metadata.name` must be DNS-1123 subdomains (lowercase
  alphanumerics, `-` and `.`, at most 253 characters), or the apply fails with
  `InvalidArgument`.
- A reference to a Colony, Agent or Run that does not exist fails with
  `FailedPrecondition`. Apply a Colony before its Agents, and an Agent before
  its AgentVersions, Runs and AGENT Tools. Within one manifest, order the
  documents accordingly, since they are applied in sequence.
- Since v0.3.0, an AgentVersion's `spec.policies` must name existing Policies,
  so apply a Policy before the AgentVersions that name it. A Colony may name
  a Policy that does not exist yet.

See [Colony scoping and errors](./resources.md#colony-scoping-and-errors).

### `hived get`

```
hived get <kind> [name]
```

With a name, fetch one object. Without, list the objects of that kind in the
`--colony` Colony (or every Colony, for `get colonies`).

No local flags. Uses `--colony` and `--output`.

A single object always prints as YAML unless you pass `-o json`. Lists in
`table` format print these columns:

| Kind | Columns |
|---|---|
| Colony | `NAME`, `DISPLAY NAME`, `GENERATION` |
| Agent | `COLONY`, `NAME`, `CURRENT VERSION` |
| AgentVersion | `COLONY`, `NAME`, `AGENT`, `VERSION` |
| Run | `COLONY`, `NAME`, `AGENT`, `PHASE` |
| Tool | `COLONY`, `NAME`, `TYPE`, `RISK` |
| Policy | `COLONY`, `NAME`, `RULES` (the sections it sets), `GENERATION` |
| Approval | `COLONY`, `NAME`, `RUN`, `TOOL`, `POLICY`, `STATE`, `DEADLINE` (for a pending one). Since v0.4.0; oldest first. Approvals cannot be applied or watched. |

Lists in `json` print a JSON array; lists in `yaml` print `---`-separated
documents.

`get colony <name>` and `get colonies` ignore `--colony`, since Colony is
hive-scoped. For every other kind, `--colony` is required since
v0.2.0: without it the Keeper answers `InvalidArgument`
instead of listing every Colony. A v0.1.0 Keeper returns every Colony's
resources in that case; see
[Roadmap](./roadmap.md#known-limitations-in-v010).

```bash
hived get colonies
hived --colony acme get agents
hived --colony acme get agent greeter
hived --colony acme get runs -o json
```

### `hived watch`

```
hived watch <kind>
```

Stream `ADDED`, `MODIFIED`, `DELETED` and `BOOKMARK` events for a resource
kind until interrupted.

| Flag | Type | Default | Meaning |
|---|---|---|---|
| `--since-resource-version` | int64 | `0` | Only stream events after this `resourceVersion`. |

Output is one tab-separated line per event: event type, resource version, and
name. For Colony the name is bare; for every other kind it is `colony/name`.

As with `get`, a colony-scoped kind needs `--colony` since v0.2.0;
`watch colonies` ignores it.

`watch` ignores `--output` and does not reconnect after a Keeper restart.

```bash
hived --colony acme watch runs
hived --colony acme watch runs --since-resource-version 42
```

### `hived events`

```
hived events <run>
```

List events recorded for a Run. Requires `--colony`.

| Flag | Type | Default | Meaning |
|---|---|---|---|
| `--since-seq` | int64 | `0` | Only list events with `seq` greater than this. |

`table` output prints `SEQ`, `TYPE` and `TIME` (formatted `15:04:05.000`).
`json` and `yaml` print each event in full.

In v0.1.0 nothing emits events, so this is empty. Since v0.2.0 the Scheduler
and the Tool Broker record events when the Keeper has an
[executor configured](./quickstart.md#running-cells).

### `hived run`

```
hived run <agent>
```

Create a Run for an Agent. Requires `--colony`.

| Flag | Type | Default | Meaning |
|---|---|---|---|
| `--name` | string | `""` | Name for the new Run. Required; Run names must be unique within a colony. |
| `--input` | string | `""` | JSON object passed as the Run's input. Must parse as JSON. |

The Run is created in `RUN_PHASE_PENDING` and the object is printed per
`--output`. It stays there unless the Keeper has an
[executor configured](./quickstart.md#running-cells). A v0.1.0 CLI also prints
a warning to stderr.

```bash
hived --colony acme run greeter --name run-1 --input '{"question":"hi"}'
```

### `hived logs`

```
hived logs <run> [--follow]
```

| Flag | Type | Default | Meaning |
|---|---|---|---|
| `--follow`, `-f` | bool | `false` | Keep printing, across new attempts, until the Run is finished. |

New in v0.3.0; in v0.2.0 the command exits non-zero with a "not
implemented" message. Requires `--colony`.

Prints what the Run's Cells wrote, oldest attempt first. stdout gets only the
Cells' output. stderr gets a line where each attempt starts, such as
`==> attempt 2 (cell hived-cell-...) <==`, so a Cell that was lost and
replaced is easy to spot.

The Keeper keeps the stopped Cell of a lost attempt until the Run is
finished, and for `HIVED_CELL_RETENTION` after that (none by default). Once a
Cell is removed its output is gone. Needs an operator token and a Keeper with
an [executor](./quickstart.md#running-cells); without one the Keeper answers
`CodeUnimplemented`.

```bash
hived --colony acme logs run-1 --follow
```

### `hived approve`

```
hived approve <approval> [--deny] [--reason TEXT]
```

Since v0.4.0. Decides a tool call that a Policy holds for a
person ([Approval gates](./resources.md#approval-gates)). Without `--deny` the
call is approved and is sent once, the next time the Run asks for it. With
`--deny` it is not sent, and the model is told it was denied, with the
`--reason` if given. Prints `<approval> approved: <tool> in Run <run>`, or the
Approval with `-o json` or `-o yaml`.

Find the name with `hived get approvals`. Deciding an Approval that is already
decided differently, has expired, or whose Run has ended fails; the same
decision again succeeds. Only operators can decide: an operator token, or a
person signed in with `hived login` (since v0.5.0), whose issuer is then
recorded with their subject.

In v0.3.x, `hived approve <run>` exits non-zero with a "not implemented"
message.

### `hived login`

```
hived login [--issuer URL] [--client-id ID] [--audience AUD] [--scopes a,b]
hived logout
```

Since v0.5.0. Signs in to the Keeper at `--server` with its
OIDC identity provider, using the OAuth 2.0 device flow: it prints a URL and
a code, and waits until you have signed in there, from any device. The
issuer, client ID, audience and scopes come from the Keeper's
`/.well-known/hived-login.json`; the flags override them. A Keeper without
OIDC publishes nothing, and then `--issuer` and `--client-id` are needed.

The sign-in is kept per `--server` in `~/.config/hived/credentials.json`
(the user config directory; `HIVED_CREDENTIALS_FILE` moves it), mode 0600.
Later commands to that Keeper send it unless `--token` is given, and renew
it with the refresh token shortly before it expires. When it cannot be
renewed, the command fails before contacting the Keeper and says to run
`hived login` again. `hived logout` forgets it; it does not sign you out at
the identity provider.

The token sent is the ID token when the Keeper's audience is the client ID,
and the access token otherwise. The Keeper accepts it as described in
[People and automation](./authentication.md#people-and-automation-at-the-keeper).

### `hived version`

```
hived version
```

Prints the CLI build information: version, commit and build date. Takes no
arguments. The format matches `hived-keeper version` so the two can be
compared at a glance when debugging a version skew.

## Kind aliases

`get` and `watch` accept any of these for `<kind>`.

| Kind | Aliases |
|---|---|
| `Colony` | `colony`, `colonies`, `co` |
| `Agent` | `agent`, `agents`, `ag` |
| `AgentVersion` | `agentversion`, `agentversions`, `av` |
| `Run` | `run`, `runs` |
| `Tool` | `tool`, `tools` |
| `Policy` | `policy`, `policies`, `pol` (since v0.3.0) |
| `Approval` | `approval`, `approvals`, `ap` (since v0.4.0; `get` only) |

Anything else is rejected with a message listing the valid kinds. Note that
`apply` routes on the manifest's `kind` field, which is the canonical
UpperCamelCase name, not an alias.

## Errors and exit codes

Errors print once, to stderr, and the CLI exits non-zero. Cobra's usage text
is suppressed on error, so a failure shows the failure and not a wall of help.

## Not implemented

`docs/PROJECT.md` sketches a wider verb set. These do **not** exist as
commands today:

`hived delete`, `hived cancel`, `hived colony create`, `hived tool register`,
`hived executor list`, `hived dev`.

There is also no delete, at any layer. The Keeper's services expose only
`Apply`, `Get`, `List` and `Watch` (plus `Logs` on Run), the store interface
has no delete method, and although the schema carries a `deletedAt` column and
`Watch` knows how to classify a `DELETED` event, nothing ever sets it.
To cancel a Run, apply it again with `spec.cancel: true`. Only a Keeper that
schedules Runs acts on it (since v0.2.0).

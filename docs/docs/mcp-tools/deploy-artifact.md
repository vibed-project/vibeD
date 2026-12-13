---
sidebar_position: 2
---

# deploy_artifact

The primary tool for deploying web artifacts to the cluster.

## Input Schema

| Parameter | Type | Required | Description |
|-----------|------|----------|-------------|
| `name` | string | Yes | Unique DNS-safe name (lowercase, hyphens OK) |
| `files` | object | Yes | Map of relative file paths to file content. No container image is built: the files select a pre-built runtime template, and the source runs in a warm sandbox of it. A root `Dockerfile` is **not built or read**; see below. |
| `env_vars` | object | No | Environment variables for the artifact |

The runtime, template and port are detected from the source (see
[lanes and templates](../concepts/lanes-and-templates.md)); there is no
per-call override.

A `Dockerfile` does not customise anything. vibeD never builds an image per
deploy, and it never reads the Dockerfile's contents (`FROM`, `RUN`, `CMD` are all
ignored). A root `Dockerfile` only matters when the files carry no other runtime
marker (`package.json`, `requirements.txt`, `pyproject.toml`, `go.mod`,
`worker.js`, `wrangler.toml`, `spin.toml`): then the app goes to the
general-purpose `base-al2023` template, which works out the start command from the
files themselves (a prebuilt `./app` binary, `npm start` or a Node entry file,
`app.py`/`main.py`/`server.py`/`run.py`, or `go run .`). A `Dockerfile` also
keeps otherwise static files off the static web server. To change the image a
template runs on, an operator can swap in a
[custom base image](../configuration/custom-base-images.md).

:::caution Removed inputs
Earlier versions listed `language`, `target`, `port` and `secret_refs` here, but
the server ignored them. They are no longer part of the schema, and a call that
still sends one is rejected with an error naming the field
(`unexpected additional properties ["secret_refs"]`) instead of deploying
without it. Drop the field from the call. There is no replacement for
`secret_refs` (Kubernetes Secret references) yet; for secrets an app sends to an
outside API, see the alpha `credentials` input.
:::

## Example

```json
{
  "name": "my-portfolio",
  "files": {
    "index.html": "<!DOCTYPE html><html>...</html>",
    "style.css": "body { font-family: sans-serif; }",
    "app.js": "console.log('Hello from vibeD!');"
  }
}
```

## Response

```json
{
  "artifact_id": "a1b2c3d4e5f6g7h8",
  "name": "my-portfolio",
  "url": "http://my-portfolio.default.localhost",
  "status": "running"
}
```

A `"status": "failed"` result also carries `reason` and `message` explaining
why:

```json
{
  "artifact_id": "my-api",
  "name": "my-api",
  "status": "failed",
  "reason": "TemplateMissing",
  "message": "no SandboxTemplate for template \"go-123\" (no warm pool configured for it)"
}
```

**Read them before retrying.** A deploy that fails this early never gets a pod,
so `get_logs` returns nothing, and most such failures are configuration gaps
that will fail again identically. `get_artifact_status` surfaces the same text
in its `error` field.

## What Happens

1. **Validates** the name (DNS-safe, unique).
2. **Stores** the source tarball to the configured [source store](../configuration/storage.md).
3. **Classifies** the source into a [lane and template](../concepts/lanes-and-templates.md).
4. **Creates** a [`VibedApp`](../concepts/app-lifecycle.md) and the controller **claims a warm sandbox** and injects the source, with no container build on the deploy path.
5. **Returns** the access URL once the app reaches `Ready` (or a `status_url` to poll if it took a slow path).

See [App lifecycle](../concepts/app-lifecycle.md) for the phases the app moves through.

---
sidebar_position: 4
---

# get_artifact_status

Get detailed status information for a specific deployed artifact, including URL, deployment target, image reference, and any errors.

## Input Schema

| Parameter | Type | Required | Description |
|-----------|------|----------|-------------|
| `artifact_id` | string | Yes | ID of the artifact to check |

## Example

```json
{
  "artifact_id": "a1b2c3d4"
}
```

## Response

Returns the full artifact object:

```json
{
  "id": "a1b2c3d4",
  "name": "my-portfolio",
  "status": "running",
  "target": "sandbox",
  "url": "http://k3v9q2m7xa1c.apps.example.com",
  "language": "static",
  "version": 0,
  "owner_id": "env-key",
  "created_at": "2026-03-14T10:00:00Z",
  "updated_at": "2026-03-14T12:30:00Z"
}
```

The status reflects the app's [phase](../concepts/app-lifecycle.md) (`Pending` → `Claiming` → `Starting` → `Ready`, or `Suspended` / `Failed`) along with its URL and the bound sandbox.

## Status values

The `status` field is derived from the app's phase and its health checks. The same mapping is used by
`list_artifacts`, the `status` field of `artifact.status_changed` events on the
dashboard's event stream, and the dashboard itself.

| Phase | `status` | Meaning |
|-------|----------|---------|
| `Pending`, `Claiming` | `pending` | Waiting for a sandbox. |
| `Starting` | `deploying` | Sandbox bound, source being injected. |
| `Ready` | `running` | Serving at `url`. |
| `Ready` | `unavailable` | Deployed, but its runtime is not serving it right now; `error` says why. If the app's process exited or failed, deploy it again. Otherwise the runtime is down and the app recovers by itself: wait and check again. See [Availability](../concepts/app-lifecycle.md#availability). |
| `Suspended` | `suspended` | Compute released. `url` is kept but does not serve until the app is resumed or redeployed. |
| `Failed` | `failed` | See `error`. |

:::note New status values
Suspended apps used to be reported as `running`. They now report `suspended`, so
a client that treats any status other than `running` as "not serving" gets the
right answer. A client that matches on an exact list of status values should add
`suspended` and `unavailable`.
:::

Note: environment variables and secret references are never included in the response, because secret values are never exposed.

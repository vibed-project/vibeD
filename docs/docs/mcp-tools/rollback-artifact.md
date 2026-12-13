---
sidebar_position: 10
---

# rollback_artifact

Roll back a deployed artifact to a previous version. vibeD redeploys the source it stored for that version, on the runtime template and lane that version used. A new version entry is created for the rollback; history is never rewritten.

## Input Schema

| Parameter | Type | Required | Description |
|-----------|------|----------|-------------|
| `artifact_id` | string | Yes | ID of the artifact to roll back |
| `version` | number | Yes | Target version number to roll back to |

## Example

```json
{
  "artifact_id": "a1b2c3d4",
  "version": 1
}
```

## Response

```json
{
  "artifact_id": "a1b2c3d4",
  "name": "my-portfolio",
  "url": "http://k3v9q2m7xa1c.apps.example.com",
  "target": "sandbox",
  "status": "running",
  "image_ref": "",
  "new_version": 3,
  "message": "Successfully rolled back to version 1. New version is v3."
}
```

## What Happens

1. **Looks up** the target version in the app's history.
2. **Redeploys** the source stored for that version (its tarball), with that version's runtime template and lane. No image is built or pulled per app: apps run on shared runtime templates.
3. **Creates** a new version entry (e.g., version 3) that points at the restored source and records which version it rolled back from.
4. Use `list_versions` to see the full version history, including rollbacks.

`image_ref` is always empty. It is kept so existing clients that read it don't break.

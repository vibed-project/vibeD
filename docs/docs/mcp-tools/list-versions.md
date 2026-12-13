---
sidebar_position: 9
---

# list_versions

List all versions of a deployed artifact, newest first. Each version records the stored source it was deployed from (`storage_ref`), when it was created and by whom. `image_ref` is always empty: apps run on shared runtime templates, not per-app images; the field is kept so existing clients don't break.

## Input Schema

| Parameter | Type | Required | Description |
|-----------|------|----------|-------------|
| `artifact_id` | string | Yes | ID of the artifact to list versions for |

## Example

```json
{
  "artifact_id": "my-portfolio",
  "versions": [
    {
      "version_id": "my-portfolio.v2",
      "artifact_id": "my-portfolio",
      "version": 2,
      "image_ref": "",
      "storage_ref": "s3://vibed-sources/my-portfolio.v2.5f0c3a9e1b7d4c2a8e6f0b1d3c5a7e9f.tar.gz",
      "status": "running",
      "url": "http://k3v9q2m7xa1c.apps.example.com",
      "created_at": "2026-12-13T12:30:00Z",
      "created_by": "alice"
    },
    {
      "version_id": "my-portfolio.v1",
      "artifact_id": "my-portfolio",
      "version": 1,
      "image_ref": "",
      "storage_ref": "s3://vibed-sources/my-portfolio.v1.9a1b2c3d4e5f60718293a4b5c6d7e8f9.tar.gz",
      "status": "running",
      "url": "http://k3v9q2m7xa1c.apps.example.com",
      "created_at": "2026-12-13T10:00:00Z",
      "created_by": "alice"
    }
  ]
}
```

## Response

```json
{
  "artifact_id": "a1b2c3d4",
  "versions": [
    {
      "version": 1,
      "status": "running",
      "url": "http://my-portfolio.default.localhost:31080",
      "image_ref": "ghcr.io/vibed-project/vibed-template-static-nginx:0.6.0",
      "created_at": "2026-03-14T10:00:00Z"
    },
    {
      "version": 2,
      "status": "running",
      "url": "http://my-portfolio.default.localhost:31080",
      "image_ref": "ghcr.io/vibed-project/vibed-template-static-nginx:0.6.0",
      "created_at": "2026-03-14T12:30:00Z"
    }
  ]
}
```

A new version is created on each `update_artifact` or `rollback_artifact` call. Versions are immutable snapshots; they are never modified after creation.

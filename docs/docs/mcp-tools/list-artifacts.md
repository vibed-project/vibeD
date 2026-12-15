---
sidebar_position: 3
---

# list_artifacts

List deployed artifacts with their status and access URLs. Supports pagination.

## Input Schema

| Parameter | Type | Required | Description |
|-----------|------|----------|-------------|
| `status` | string | No | Filter by status: `pending`, `deploying`, `running`, `unavailable`, `suspended`, `failed`, `all` (default: `all`) |
| `offset` | int | No | Number of matching artifacts to skip (default: 0) |
| `limit` | int | No | Max artifacts to return (default: 50, max: 200; larger values are capped at 200) |

A negative `offset` or `limit` is rejected with an error. See
[Status values](./get-artifact-status.md#status-values) for what each status means.

## Example

```json
{
  "status": "running",
  "offset": 0,
  "limit": 10
}
```

## Response

```json
{
  "artifacts": [
    {
      "id": "a1b2c3d4",
      "name": "my-portfolio",
      "status": "running",
      "target": "sandbox",
      "mode": "built",
      "url": "http://my-portfolio.default.localhost",
      "created_at": "2026-03-14T10:00:00Z"
    }
  ],
  "total": 42,
  "offset": 0,
  "limit": 10
}
```

## Pagination

Use `offset` and `limit` to paginate through large artifact lists:

- **First page:** `{"limit": 10}` (offset defaults to 0)
- **Next page:** `{"offset": 10, "limit": 10}`
- **Check for more:** `offset + len(artifacts) < total`

The `total` field contains the count of all matching artifacts (after the `status` filter, before pagination), useful for displaying "showing 10 of 42". The response echoes the `offset` and `limit` actually applied: `limit` after the default and cap, and `offset` clamped to `total` (an `offset` past the end returns an empty page).

## REST API

The `/v1` equivalent is:

```
GET /v1/apps?offset=0&limit=10
```

It returns `{items, total}` where each item is an `App` (`app_id`, `phase`, `runtime`, `url`, …); see the [HTTP API Reference](../reference/http-api.md#get-v1apps). The legacy `GET /api/artifacts` route was removed in v0.6 ([migration guide](../migrating-to-v0.6.md)).

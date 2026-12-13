---
sidebar_position: 2
---

# Source Storage

When an app is deployed, its source tree is a gzipped tarball that `vibed-agent` pulls into the sandbox at start time. vibeD stores that tarball in a pluggable **source-blob store**, selected by `storage.tarball.backend`.

## `served` (development only)

vibeD keeps the tarball on its own PVC and serves it at an in-cluster URL (`/internal/sources/...`). The agent pulls from the vibeD Service's cluster-DNS name. The URL's key is an unguessable capability, so the pull needs no bearer token and works with `auth.enabled` on; see [`GET /internal/sources/{id}.tar.gz`](../reference/http-api.md#get-internalsourcesidtargz).

```yaml
storage:
  tarball:
    backend: "served"
    served:
      basePath: "/data/vibed/sources"
      publicBaseURL: ""   # empty -> http://<vibed-svc>.<ns>.svc.cluster.local:8080
```

This works **only in dev**, where sandboxes run `Unmanaged` and keep normal cluster DNS. Once a restrictive NetworkPolicy is in place (production), sandboxes can't resolve cluster DNS or reach in-cluster Services, so `served` fails.

:::tip
Leave `publicBaseURL` empty so it defaults to the Service DNS name. Don't hardcode the Service ClusterIP; it changes on every reinstall and silently breaks the agent's source pull.
:::

## `s3` (production)

vibeD streams the tarball to S3 (or any S3-compatible store) and hands the agent a **pre-signed URL** the sandbox reaches over its allowed public egress. This is the only backend that works under a locked-down sandbox NetworkPolicy.

The app records a durable reference, `s3://<bucket>/<key>`, in `spec.source.tarballRef` and in its version history. It never stores a pre-signed URL. Each time `vibed-controller` hands the source to an agent or to the workerd fast lane, it signs a new GET URL from that reference. This covers the first inject, a re-inject after a pod replacement, a resume and a rollback. So `presignTTL` only has to cover one download, and an app can be restarted or rolled back any time after its upload.

```yaml
storage:
  tarball:
    backend: "s3"
    s3:
      endpoint: ""        # empty for AWS S3; set for any S3-compatible service
      bucket: "vibed-sources"
      region: "us-east-1" # optional; defaults to us-east-1
      usePathStyle: null  # optional; defaults to true when endpoint is set
      presignTTL: "15m"
```

### S3-compatible services

The `s3` backend works with any service that implements the S3 API with SigV4 signing, for example Ceph RGW, SeaweedFS, Garage, VersityGW, Zenko CloudServer, Cloudflare R2, Backblaze B2, Wasabi, Hetzner or OVH Object Storage, and Google Cloud Storage's XML API. vibeD only uses `PutObject`, `DeleteObject` and pre-signed `GetObject` URLs, and keeps to the parts of the API every implementation supports:

- **Plain signed uploads:** each upload is a single `PUT` with a `Content-Length` and a signed SHA-256 payload hash. vibeD turns off the AWS SDK's default CRC32 checksum headers and `aws-chunked` uploads, which many non-AWS services reject.
- **Addressing:** with an `endpoint`, objects are addressed path-style (`<endpoint>/<bucket>/<key>`). Set `usePathStyle: false` for a service that only takes virtual-hosted addresses (`<bucket>.<endpoint>/<key>`).
- **Region:** SigV4 always signs for a region. Leave `region` empty for `us-east-1`, which most services accept, or set what your service expects (R2 takes `auto`).

The agent downloads the source from the pre-signed URL, so the `endpoint` must be reachable from the sandboxes, and its host has to be in the egress `systemHosts` when egress control is on.

The tarball store is tested against SeaweedFS and VersityGW in CI.

Credentials come from the standard AWS SDK chain, which S3-compatible services use too (their access key and secret go in the same `AWS_*` variables): `AWS_*` environment variables, shared config files, web identity (IRSA), or an ECS/EC2 instance role. Static `accessKey`/`secretKey` in the vibeD config take precedence when set. With the Helm chart, use one of:

- **A Secret:** set `config.storage.tarball.s3.credentialsSecret` to the name of a Secret with `AWS_ACCESS_KEY_ID` and `AWS_SECRET_ACCESS_KEY`. The chart loads it into both the API server and the controller.
- **A role (IRSA / workload identity):** annotate both ServiceAccounts with `serviceAccount.annotations` and `controller.serviceAccount.annotations`, for example `eks.amazonaws.com/role-arn`.

Earlier versions only used static keys from the config file, so the documented chain didn't apply.

Because the controller does the signing, it needs the same `storage.tarball` settings and S3 credentials as the API server. It reads them from the vibeD config file passed with `--source-config`. The Helm chart mounts the release's `vibed.yaml` ConfigMap into the controller and sets that flag, so the two can't drift apart. A config change restarts the controller. If you give the API server S3 credentials some other way (environment variables, a service-account role), give the controller's pod the same. A controller started without `--source-config` hands out `served` URLs unchanged and fails `s3://` sources with a "needs the s3 tarball backend" error instead of injecting them.

:::note Apps deployed by earlier versions
Earlier versions stored the pre-signed URL itself, and that URL expired after `presignTTL`. The controller still accepts such a URL. If it points at the configured bucket, the controller re-signs its key. If it points anywhere else, the controller hands it out unchanged, as before. Old apps and old version records work without a migration. The controller only signs `*.tar.gz` source keys in the configured bucket.
:::

## Why the dev/prod split exists

agent-sandbox's network model gives sandbox pods no cluster-internal egress and no cluster DNS once a NetworkPolicy is enforced. By design, this is where enterprise data-egress controls live. A pre-signed S3 URL is a *public* (or external-egress-allowed) URL the sandbox can reach without touching the cluster network, which is exactly why `s3` is required in production. See the [production guide](../deployment/production-guide.md).

## Metadata store

The source-blob store above holds the tarball bytes. App **metadata** (the artifact records, version history, users, share links, and the audit log) lives in a separate **metadata store**, selected by the top-level `store.backend` key (this is `store.*`, not `storage.tarball.*`).

| Backend    | `store.backend` | Persistence                                   | Use                                  |
| ---------- | --------------- | --------------------------------------------- | ------------------------------------ |
| `sqlite`   | default         | SQLite file on vibeD's PVC                     | Single-replica default; full audit log |
| `memory`   | `memory`        | In-process; lost on restart                   | Tests and throwaway dev              |
| `configmap`| `configmap`     | A Kubernetes ConfigMap                         | No PVC available; no audit log        |

```yaml
store:
  backend: "sqlite"            # sqlite | memory | configmap
  sqlite:    { path: "/data/vibed/vibed.db" }
  configmap: { name: "vibed-artifacts" }
```

:::note
The `configmap` backend does not implement the audit log; the server falls back to an in-memory audit log there. Use `sqlite` if you need a persistent audit trail.
:::

### Custom backends

The metadata store is a registry: each backend registers a factory under a name from its `init()`, and the server builds the one named by `store.backend`. An out-of-tree Go module can add its own backend (for example a hosted SQL or key-value store) by calling `RegisterStoreBackend` and reading its settings from the generic `store.options` map:

```yaml
store:
  backend: "my-backend"        # name your factory registered
  options:                     # passed verbatim to the factory
    dsn: "postgres://..."
    poolSize: "10"
```

`store.options` is a `map[string]string` passed through unchanged, so adding a backend needs no change to the core config schema. See [Extending → Store backends](../extending/store-backends.md) for the `pkg/plugin` interfaces and a worked example.

## App ownership

App metadata is keyed by the authenticated `owner`. With auth enabled, `GET /v1/apps` returns only the caller's apps, and get/delete check ownership. With auth disabled (dev), all apps are visible under the `admin` identity.

---
sidebar_position: 2
---

# Lanes & Templates

vibeD exposes a uniform API. You don't pick a runtime; a deterministic **classifier** inspects the uploaded source and routes it to a **lane** and a **template**. You *can* override either via `runtime.lane` / `runtime.template` in the deploy metadata, but that's the exception.

## Lanes

| Lane | Isolation | Used for |
|---|---|---|
| **fast** | V8 isolates (workerd) or a static-file sandbox (Caddy) | Static sites and small trusted-language workers. Sub-second cold start. |
| **general** | Kata **microVM** (QEMU or Firecracker) | Arbitrary code: Node, Python, Go, or any image. Hardware-grade isolation. |

The fast lane has two flavors: `static` (a sandbox pod where Caddy serves `/workspace`) and `workerd` (V8 isolates managed by a loader). The general lane always runs on a Kata microVM sandbox.

## The classifier

`internal/classifier` is a pure, deterministic function that reads only file *names* and `package.json` top-level keys; it never installs anything and runs in well under 50 ms. Rules run in order, first match wins:

1. **No server-side code** (only `.html`/`.css`/`.js`/images, no `package.json`/`requirements.txt`/`Dockerfile`) → **fast**, `static`.
2. **`package.json` with only browser deps + a `build` script** → build asynchronously, serve the output from `static`.
3. **`worker.js` / `worker.ts` / `wrangler.toml`** → **fast**, `workerd`.
4. **`package.json`** (Node app with deps) → **general**, `node-24`.
5. **`requirements.txt` / `pyproject.toml`** → **general**, `python-313`.
6. **`go.mod`** → **general**, `go-123`.
7. **`Dockerfile` at root** → **general**, `base-al2023` (the Dockerfile is a hint for the start command, *not* built).
8. **Else** → **general**, `base-al2023` with entrypoint autodetection.

## Templates

A template is a directory under `templates/` with a `Dockerfile`, an `entrypoint.sh`, and a `template.yaml` (the `SandboxTemplate` + `SandboxWarmPool` manifests). Template images are built by CI **on template changes, never per deploy**, and each embeds `vibed-agent` as PID 1.

The shipped template set:

| Template | Base image | Lane | Default warm pool |
|---|---|---|---|
| `node-24` | `node:26-bookworm-slim` | general | 5 |
| `python-313` | `python:3.15-slim` | general | 5 |
| `go-123` | `golang:1.27-bookworm` | general | 5 |
| `base-al2023` | `amazonlinux:2023` | general | 5 |
| `static` | `caddy:2.11.9-alpine` | fast | 5 |

The template names are stable slot identifiers, not version pins: the base images are kept current, so the `node-24` slot runs Node.js 26, `python-313` runs Python 3.15 and `go-123` runs Go 1.27. Check `templates/<name>/Dockerfile` for the exact base of the release you run.

### The `static` template

`static` serves the site from `/workspace` with [Caddy](https://caddyserver.com/), the same web server vibeD already runs as its router. It listens on `:8080` and:

- serves `index.html` for `/` and for directories (`/about/` → `about/index.html`; `/about` redirects to `/about/`);
- falls back to `/index.html` for any path that matches no file, so client-side routers (React Router, Svelte, Vue) work on deep links;
- compresses text responses with gzip when the client accepts it;
- sends `ETag`/`Last-Modified` and answers conditional and range requests.

Caddy runs with its admin API off, automatic HTTPS off (TLS ends at vibeD's router), no access log, and as UID 1000 on a read-only root filesystem; it writes only under `/tmp`.

:::info Renamed from static-nginx
Until this release the template was called `static-nginx` and ran nginx. The behaviour above is the same as before, except gzip (new), directory redirects (`308` with a relative `Location` instead of nginx's `301` with an absolute one) and a directory without an `index.html` (`404` instead of `403`).

- **Apps and overrides keep working.** `static-nginx` is a deprecated alias: a `runtime.template` of `static-nginx` in a deploy request is stored as `static`, and existing apps whose spec still says `static-nginx` get any new sandbox from the `static` pool. The upgrade doesn't restart running apps: they keep their current sandbox (still nginx), including across redeploys, until it is replaced, for example after a suspend and resume.
- **Helm values must move.** The warm pool is now `warmPools.static`. The chart refuses to render if your values still contain `warmPools.static-nginx`; move those overrides (replicas, resources, image) to `warmPools.static`.
- **Image name.** The image is published as `ghcr.io/vibed-project/vibed-template-static`. `vibed-template-static-nginx` gets no new tags; if you pinned it, switch to the new name.
- **Dashboards.** Metrics labelled with the template name (for example `vibed_deploy_duration_seconds`) report new static deploys as `static`.
:::

:::note
`refactor.md` lists additional templates (`node-22`, `bun-1`, `deno-2`) as design targets. The five above are what currently ship; the others are not yet built. Every pool defaults to **5** warm replicas in `values.yaml`; size each one to your expected concurrent-deploy burst per runtime (see [Warm pools](sandbox-isolation.md#warm-pools-how-vibed-hides-microvm-boot-latency) in the isolation deep-dive).
:::

## Source injection, not image builds

The deploy path never builds an image. The user's source is a gzipped tarball; `vibed-agent` extracts it into `/workspace` inside a pre-booted sandbox and starts the process. New runtime/dependency combinations are handled by an **async template builder** that refreshes the warm pool out of band; it never blocks a user-visible deploy.

## The workerd image

The `workerd` flavor is off by default; turn it on with `workerd.enabled`. Every vibeD release publishes the image it runs, `ghcr.io/vibed-project/workerd`, for amd64 and arm64, signed like the other vibeD images. It contains the unmodified [workerd](https://github.com/cloudflare/workerd) binary from Cloudflare's npm package, at the version pinned in `deploy/workerd/package.json`.

To run another workerd version, change that file, refresh the lockfile, build the image and set `workerd.image.repository` and `workerd.image.tag`:

```bash
(cd deploy/workerd && npm install --package-lock-only --save-exact workerd@<version>)
docker build -f deploy/workerd/Dockerfile -t registry.example.com/workerd:<version> .
```

If you bring your own image instead, its entrypoint must be the workerd binary, because the chart passes `serve <config> --watch` as arguments. It also needs CA certificates and a working directory that user 1000 can read: workerd does not start without them.

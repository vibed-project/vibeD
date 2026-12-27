---
sidebar_position: 1
---

# Production Deployment

This guide covers the hardened, production setup. For a laptop, use the [dev overlay](../getting-started/local-dev.md).

## Prerequisites

- Kubernetes 1.29+ with a CNI that enforces `NetworkPolicy` (Cilium, Calico, …).
- [agent-sandbox](https://github.com/kubernetes-sigs/agent-sandbox) v0.5.0+ installed.
- A **dedicated sandbox node pool** labeled `vibed.dev/sandbox-node: "true"`, running `containerd` + `containerd-shim-kata-v2`, with KVM available (bare metal, `*.metal` on AWS, or nested-virt images on GCP).
- A **Kata RuntimeClass**: `kata-fc` (Firecracker, needs KVM) or `kata-qemu`.
- **S3 or an S3-compatible object store** for source tarballs (in-cluster: for example SeaweedFS, Garage or Ceph RGW via Rook).
- A **DNS-01 capable** DNS provider for Caddy's wildcard cert on `*.<your-domain>`.

## 1. Container images

CI builds and pushes all component images to GHCR: `vibed`, `vibed-controller`, `vibed-router`, and the five template images. Pin a released tag (never `latest`) in your values.

## 2. Production values

```yaml
image: { repository: ghcr.io/vibed-project/vibed, tag: "0.8.0", pullPolicy: IfNotPresent }
controller: { image: { tag: "0.8.0" }, domain: apps.example.com }
router:     { image: { tag: "0.8.0" } }

# Sandbox isolation
runtime:
  defaultClass: kata-fc
  nodeSelector: { vibed.dev/sandbox-node: "true" }
  sandboxNetworkPolicy: Unmanaged   # vibeD owns the policy (see below)

networkPolicy:
  enabled: true                     # default-deny + control-plane->sandbox + DNS/S3 egress

# Source store: MUST be s3 in production
config:
  storage:
    tarball:
      backend: s3
      s3: { bucket: vibed-sources, region: us-east-1, presignTTL: "15m" }
  server: { logFormat: json }

# Wildcard TLS
caddy:
  tls:
    dns01: { enabled: true, provider: cloudflare, tokenSecret: vibed-cloudflare }

auth:
  enabled: true
  mode: oidc        # or apikey
  oidc: { issuer: "https://idp.example.com/...", audience: vibed, adminRole: vibed-admin }
```

## 3. The network model (important)

agent-sandbox gives sandbox pods **no cluster-internal egress and no cluster DNS** once a NetworkPolicy is enforced; this is where enterprise data-egress controls live. Two consequences:

- **Source must come from `s3`.** A pre-signed S3 URL is reachable over the sandbox's allowed public egress; the in-cluster `served` backend is not. `served` is dev-only.
`networkPolicy.enabled: true` also locks down **Caddy's admin API** (`:2019`), which can repoint any app's hostname at an arbitrary upstream. It is published on the `vibed-caddy` Service and must listen on the pod IP (vibed-router programs it from another pod), so without a policy any pod in the cluster (including a user sandbox) can reach it. The shipped policy admits `:2019` from vibed-router only, while leaving the HTTP/HTTPS data plane open.

- **vibeD must own the NetworkPolicy.** agent-sandbox's `Managed` mode allows ingress only from an `app: sandbox-router` pod it doesn't ship, and blocks all cluster egress, which breaks the controller's probe and Caddy's proxy. Set `runtime.sandboxNetworkPolicy: Unmanaged` and `networkPolicy.enabled: true`; vibeD then ships a policy that allows exactly: control-plane → sandbox `:8080`/`:9000`, DNS, and public egress (for the S3 pull), with cluster-internal CIDRs denied.

## 4. Install

```bash
helm install vibed deploy/helm/vibed/ -n vibed-system --create-namespace -f values-production.yaml
kubectl rollout status deploy/vibed -n vibed-system
kubectl get sandboxwarmpool -n vibed-apps
```

## 5. Expose Caddy

Front the `vibed-caddy` Service with a LoadBalancer or a Gateway API `TLSRoute` (TLS passthrough), and point your wildcard DNS record `*.apps.example.com` at it. Caddy obtains the wildcard cert via DNS-01 and routes `<id>.apps.example.com` to each app's per-app Service. The chart can render the routes for you, for the app hosts and for the vibeD UI, API and MCP endpoint: see [Gateway API](gateway-api.md). Don't put a new install behind the community ingress-nginx controller: it was retired in March 2026 and gets no more security patches.

Run **one** Caddy replica: `caddy.replicaCount` must be `1`, and the chart refuses to render with a higher value. vibed-router programs routes through Caddy's admin API behind the load-balanced Service, and each replica keeps its own in-memory config, so extra replicas would each hold only some of the routes and apps would 404 intermittently. For ingress HA, rely on the external load balancer in front of the single Caddy and on Kubernetes restarting the pod.

## Upgrading

```bash
helm upgrade vibed deploy/helm/vibed/ -n vibed-system -f values-production.yaml
```

:::note CRD upgrades
Helm installs CRDs from `crds/` only on first install. The controller updates the installed `VibedApp` CRD to its schema at startup (`controller.upgradeCRDs`, default on), with RBAC limited to get/update on `vibedapps.vibed.dev`. If your policy forbids a controller writing CRDs, set it to `false` and apply the CRD yourself after every upgrade, or new status fields are silently dropped:

```bash
kubectl apply -f deploy/helm/vibed/crds/vibed.dev_vibedapps.yaml
```
:::

## Software supply chain (SBOMs & attestations)

Every tagged release ships a Software Bill of Materials so you can audit what you're deploying:

- **In-registry attestations**: each image carries an SBOM attestation generated by BuildKit at push time. Inspect it without downloading the image:

  ```bash
  docker buildx imagetools inspect ghcr.io/vibed-project/vibed:<version> --format '{{ json .SBOM }}'
  ```

- **Downloadable SPDX files**: the GitHub Release attaches an SPDX SBOM per image (`<image>.spdx.json`) plus a source SBOM (`vibed-source.spdx.json`), suitable for ingesting into a vulnerability scanner or compliance pipeline.

Both are produced automatically by the release workflow (`.github/workflows/release.yaml`); no action is needed beyond tagging a release.

### Verifying signatures

Releases after v0.7.0 sign every image, the Helm chart (OCI) and a `SHA256SUMS` file covering the release assets with [Sigstore](https://www.sigstore.dev/) cosign, keyless. The signing certificate is issued to vibeD's release workflow at the release tag and every signature is in the public Rekor transparency log; there is no key to download. Use cosign v3 or newer: the image and chart signatures are stored in cosign v3's format, and cosign v2 reports "no signatures found" for them (the `SHA256SUMS` check works with either).

```bash
VERSION=X.Y.Z   # the release you install
ID="https://github.com/vibed-project/vibeD/.github/workflows/release.yaml@refs/tags/v${VERSION}"
ISSUER="https://token.actions.githubusercontent.com"

# Each image you deploy (vibed, vibed-controller, vibed-router, ...)
cosign verify "ghcr.io/vibed-project/vibed:${VERSION}" \
  --certificate-identity "$ID" --certificate-oidc-issuer "$ISSUER"

# The chart
cosign verify "ghcr.io/vibed-project/charts/vibed:${VERSION}" \
  --certificate-identity "$ID" --certificate-oidc-issuer "$ISSUER"

# Downloaded release assets
cosign verify-blob SHA256SUMS --bundle SHA256SUMS.sigstore.json \
  --certificate-identity "$ID" --certificate-oidc-issuer "$ISSUER"
sha256sum -c SHA256SUMS --ignore-missing
```

To enforce this in the cluster, admit only images whose signature matches that identity, for example with a Sigstore policy-controller or Kyverno `verifyImages` policy.

## Governance (multi-tenant installs)

For shared/enterprise installs, enable the governance controls (each has a dedicated page):

- [Egress control](../configuration/egress-control.md): per-app outbound allow-lists enforced by a forward proxy.
- [Deploy quotas](../configuration/quotas.md): per-owner / per-department caps on concurrent apps.
- [Audit trail](../configuration/audit-log.md): who deployed/deleted/rolled back what (persistent on the SQLite store).

## Security checklist

- [ ] `auth.enabled: true` before exposing the API
- [ ] (hiveD) the Keeper authenticates with its own tokens (`auth.hived`), not an API key that sees every app; `keysURL` over HTTPS or a trusted in-cluster network
- [ ] (SPIFFE) services in other namespaces or clusters call the API over the mTLS listener (`auth.spiffe.mtls`), with `allowedIDs` limited to those services; plain HTTP to the API server across a host boundary only behind a TLS-terminating gateway
- [ ] (central PDP) `authz.pdp.url` over HTTPS, a `timeout` the PDP meets under load (no answer is a denial), and a `cacheTTL` short enough for your revocation needs
- [ ] Image tags pinned to a release (not `latest`)
- [ ] `runtime.sandboxNetworkPolicy: Unmanaged` + `networkPolicy.enabled: true`
- [ ] `storage.tarball.backend: s3` (never `served`)
- [ ] Sandbox node pool isolated + Kata RuntimeClass in place
- [ ] Caddy wildcard DNS-01 TLS enabled with the provider token in a Secret
- [ ] `controller.domain` is a real domain (not `localhost`)
- [ ] CRD re-applied after any schema-changing upgrade
- [ ] (Multi-tenant) `egressControl.enabled` + `quotas.enabled` reviewed; audit trail on a persistent store
- [ ] Release SBOMs reviewed / ingested into your scanner
- [ ] Image and chart signatures verified (cosign), ideally enforced at admission

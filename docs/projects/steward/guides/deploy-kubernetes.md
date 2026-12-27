---
sidebar_position: 9
title: Deploy on Kubernetes
---

# Deploy on Kubernetes

How to run a [shared StewarD](shared-mode.md) on Kubernetes with the
Helm chart. One release serves one organization. You provide Postgres
and an OIDC provider; the chart deploys StewarD only.

## The image

The chart runs `ghcr.io/vibed-project/stewardd` at its own
`appVersion` (0.3.0 for this chart) unless you set `image.repository`
and `image.tag`. Each release publishes it for linux/amd64 and
linux/arm64, signed with cosign
([check the signature](../install.md#container-image)). Install the
chart from the same release's tag:

```sh
git clone --branch v0.3.0 --depth 1 https://github.com/vibed-project/StewarD.git
```

To run your own build instead, `make image` builds
`localhost/stewardd:<version>`; push it to your registry and set
`image.repository` and `image.tag`.

The image
([`Containerfile`](https://github.com/vibed-project/StewarD/blob/main/Containerfile))
holds a static `stewardd` on distroless, runs as UID 65532, and needs no
writable path. The web UI is built in.

## Before you install

1. **Postgres.** A database and a user that may create tables in it.
   StewarD applies its migrations at startup.
2. **OIDC client.** Register a confidential client with the redirect
   URI `<publicURL>/v1/auth/callback`. StewarD reads the user's groups
   from the ID token (claim `groups` by default). If the provider sends
   them only for a `groups` scope, as Dex and Okta do, set
   `oidc.extraScopes: [groups]`.
3. **Secrets.** Create them in the release's namespace; the chart only
   references them:

   ```sh
   kubectl create secret generic steward-db \
     --from-literal=url='postgres://steward:…@postgres.example.org:5432/steward?sslmode=require'
   kubectl create secret generic steward-oidc --from-literal=client-secret='…'
   ```

## Install

A minimal `values.yaml`:

```yaml
publicURL: https://steward.example.org
database:
  existingSecret: steward-db        # key "url"
oidc:
  issuer: https://idp.example.org/realms/acme
  clientID: steward
  existingSecret: steward-oidc      # key "client-secret"
  allowedGroups: [steward-users]
roles:
  orgAdmin: [steward-admins]
  teams:
    platform:
      members: [team-platform]
      admins: [team-platform-leads]
gateway:                            # or ingress, see "Expose StewarD"
  enabled: true
  parentRefs:
    - name: eg
      namespace: envoy-gateway-system
      sectionName: https
```

To see the configuration file the chart will generate before you
install:

```sh
helm template steward deploy/helm/steward -n steward -f values.yaml \
  --show-only templates/configmap.yaml
```

```yaml
data:
  config.yaml: |
    database:
      url_env: STEWARD_DATABASE_URL
    listen: :7480
    mode: shared
    oidc:
      allowed_groups:
      - steward-users
      client_id: steward
      client_secret_file: /etc/steward/oidc/client-secret
      extra_scopes: []
      groups_claim: groups
      issuer: https://idp.example.org/realms/acme
    public_url: https://steward.example.org
    roles:
      org_admin:
      - steward-admins
      teams:
        platform:
          admins:
          - team-platform-leads
          members:
          - team-platform
```

Then install, and wait for the pod to be ready:

```sh
helm install steward deploy/helm/steward -n steward -f values.yaml
kubectl -n steward rollout status deployment/steward
curl https://steward.example.org/readyz
```

The chart turns these values into the configuration file described in
[Configuration and environment](../reference/configuration.md#configuration-file). Rendering fails if a
required value is missing or `publicURL` is not `https://host[:port]`.
All values, with comments:
[`values.yaml`](https://github.com/vibed-project/StewarD/blob/main/deploy/helm/steward/values.yaml).

| Value | What it does |
|---|---|
| `publicURL` | The URL people and agents use. Requests for another host are refused, and the ingress uses its host. |
| `database.existingSecret`, `database.key` | Secret and key holding the Postgres URL. |
| `encryption.existingSecret`, `encryption.key` | Secret and key holding the master key for [encryption at rest](../guides/encryption-at-rest.md). Off when empty. `encryption.additionalKeys` names more keys of the same Secret while you change it. |
| `oidc.*` | Issuer, client id, the client secret's Secret, groups claim, allowed groups, extra scopes. |
| `roles.orgAdmin`, `roles.teams` | Groups that make org admins and team members or admins. |
| `trustedIssuers` | hiveD Keepers whose run tokens are accepted: `hive` and `keys` (`kid`, `publicKeyHex`), and optionally `spiffeID`. |
| `spiffe.enabled`, `spiffe.trustDomain`, `spiffe.port` | Off by default. The [SPIFFE mTLS listener](../reference/configuration.md#spiffe-workload-identity) for hiveD Keepers, on its own Service port (default 8444). |
| `spiffe.csiDriver`, `spiffe.hostPath`, `spiffe.socketName` | Where the Workload API socket comes from: the SPIFFE CSI driver (`csi.spiffe.io`, default), or with `csiDriver: ""` a host path. |
| `spiffe.ingressFrom` | Peers allowed to reach the mTLS port in the NetworkPolicy; empty allows any. |
| `gateway.*` | A Gateway API HTTPRoute for `publicURL`'s host, attached to your Gateway or to one the chart creates. See [Expose StewarD](#expose-steward). |
| `ingress.*` | An Ingress for `publicURL`'s host, with an optional TLS Secret. |
| `tls.existingSecret` | Let the pod serve TLS itself from a `kubernetes.io/tls` Secret, instead of a Gateway or an ingress. |
| `extraCA.configMap` | A ConfigMap of CA certificates to trust, for an OIDC provider with a private CA. |
| `networkPolicy.*` | See below. |
| `replicaCount`, `resources`, `nodeSelector`, … | As usual. Sessions live in Postgres, so several replicas work. |

## Expose StewarD

People and agents reach StewarD at `publicURL`. The chart can route
there through the [Gateway API](https://gateway-api.sigs.k8s.io/)
(`gateway.*`, recommended) or an Ingress (`ingress.*`); both are off by
default, and you can also route to the Service yourself. When a Gateway
or an ingress terminates TLS, leave `tls.existingSecret` empty: the
route sends plain HTTP to the Service.

**ingress-nginx is retired.** The Kubernetes community ingress-nginx
controller was retired in March 2026 and has had no fixes or security
patches since. Kubernetes recommends the Gateway API instead. The
chart works with any conformant Gateway API implementation; this guide
uses [Envoy Gateway](https://gateway.envoyproxy.io/) as the example.

### Gateway API

`gateway.enabled: true` renders an `HTTPRoute`
(`gateway.networking.k8s.io/v1`) for `publicURL`'s host that sends every
path to StewarD. The cluster needs the Gateway API CRDs; Envoy
Gateway's chart installs them.

| Value | What it does |
|---|---|
| `gateway.parentRefs` | The Gateway, and optionally its listener (`sectionName`), the route attaches to. Required unless `gateway.create.enabled`. |
| `gateway.hostnames` | The route's hostnames. Default: `publicURL`'s host. |
| `gateway.annotations` | Annotations on the HTTPRoute. |
| `gateway.create.enabled` | Also create a Gateway for this release, in its namespace, and attach the route to it. |
| `gateway.create.gatewayClassName` | That Gateway's GatewayClass. Required with `create`. |
| `gateway.create.tlsSecret` | A `kubernetes.io/tls` Secret for `publicURL`'s host: the Gateway listens with HTTPS on `publicURL`'s port (443 if none). Empty: it listens with HTTP on port 80, for TLS terminated in front of it. |
| `gateway.create.annotations` | Annotations on that Gateway. |

Rendering fails with `gateway.enabled needs gateway.parentRefs (the
Gateway to attach to) or gateway.create.enabled` if neither is set.

**1. Install Envoy Gateway.** Its chart brings the Gateway API CRDs:

```sh
helm install eg oci://docker.io/envoyproxy/gateway-helm --version v1.10.1 \
  -n envoy-gateway-system --create-namespace --wait
```

**2. Create a GatewayClass and a Gateway** with an HTTPS listener for
StewarD's host in `gateway.yaml`. The certificate's Secret lives next
to the Gateway:

```sh
kubectl -n envoy-gateway-system create secret tls steward-tls \
  --cert steward.example.org.crt --key steward.example.org.key
kubectl apply -f gateway.yaml
```

```yaml
apiVersion: gateway.networking.k8s.io/v1
kind: GatewayClass
metadata:
  name: eg
spec:
  controllerName: gateway.envoyproxy.io/gatewayclass-controller
---
apiVersion: gateway.networking.k8s.io/v1
kind: Gateway
metadata:
  name: eg
  namespace: envoy-gateway-system
spec:
  gatewayClassName: eg
  listeners:
    - name: https
      protocol: HTTPS
      port: 443
      hostname: steward.example.org
      tls:
        mode: Terminate
        certificateRefs:
          - name: steward-tls
      allowedRoutes:
        namespaces:
          from: All   # or a selector for StewarD's namespace
```

**3. Attach StewarD** in `values.yaml`, and let only the Envoy proxies
reach the pod:

```yaml
gateway:
  enabled: true
  parentRefs:
    - name: eg
      namespace: envoy-gateway-system
      sectionName: https
networkPolicy:
  ingressFrom:
    - namespaceSelector:
        matchLabels:
          kubernetes.io/metadata.name: envoy-gateway-system
```

After `helm install`, the Gateway has accepted the route:

```sh
kubectl -n steward get httproute steward \
  -o jsonpath='{range .status.parents[*].conditions[*]}{.type}={.status} {end}{"\n"}'
```

```text
Accepted=True ResolvedRefs=True
```

Point `steward.example.org` at the Gateway's address
(`kubectl -n envoy-gateway-system get gateway eg`), then
`curl https://steward.example.org/readyz`.

For a simple install without a shared Gateway, skip the Gateway in step
2 (keep the GatewayClass) and let the chart create one in StewarD's
namespace, with the certificate's Secret there too:

```yaml
gateway:
  enabled: true
  create:
    enabled: true
    gatewayClassName: eg
    tlsSecret: steward-tls
```

### Ingress

`ingress.enabled: true` renders an Ingress for `publicURL`'s host. Set
`className` to the IngressClass of the controller you run, and its
settings in `annotations`:

```yaml
ingress:
  enabled: true
  className: example        # your controller's IngressClass
  tlsSecret: steward-tls    # kubernetes.io/tls Secret for publicURL's host
networkPolicy:
  ingressFrom:
    - namespaceSelector:
        matchLabels:
          kubernetes.io/metadata.name: example-ingress   # your controller's namespace
```

## What the chart sets up

- A Deployment whose pod runs as non-root with a read-only root file
  system, no capabilities, the RuntimeDefault seccomp profile and no
  service account token.
- Probes: `/healthz` for startup and liveness, `/readyz` (database
  reachable) for readiness. StewarD exits at startup if migrations or
  OIDC discovery fail, so a ready pod has both.
- A Service, and, if enabled, the HTTPRoute (with its own Gateway
  under `gateway.create`) and the Ingress.
- A NetworkPolicy (on by default): only the HTTP port is reachable, and
  outbound traffic is limited to DNS and the TCP ports in
  `networkPolicy.egressPorts` (443 and 5432 by default). Narrow it with
  `networkPolicy.ingressFrom` and `networkPolicy.egressTo`.
  `ingressFrom` must match the pods that forward requests to StewarD,
  that is the proxies of whichever Gateway API implementation or
  Ingress controller you run: the namespace `envoy-gateway-system` for
  Envoy Gateway's default deployment, or your controller's namespace.
  Your network plugin must enforce NetworkPolicies. Many plugins,
  kind's among them, start filtering a new pod's traffic only about a
  second after it starts,
  and connections opened before are not filtered afterwards; stewardd
  opens its database and issuer connections at startup and keeps them.

A changed configuration rolls the pods.

## Upgrades

Check out the new release's tag and run `helm upgrade` with the chart
from it; the chart's `appVersion` selects the matching image. If you
pin `image.tag`, change it too. Migrations run when the
new pods start; they are forward only, so take a database backup first
(see [Data, backups and upgrades](../operations/data.md)).

## Trying it on kind

`make kind-smoke` builds the image and installs the chart in a
throwaway [kind](https://kind.sigs.k8s.io/) cluster, next to Postgres
and Dex, first with the last release's image. It signs in through Dex,
writes an entry, issues a key and resolves over `/mcp`, all with `curl`.
It then checks the NetworkPolicy from a probe pod: Postgres and Dex
reachable, the Kubernetes API not. Last, it upgrades to the new image
with a master key Secret, as in
[Encrypt profiles at rest](encryption-at-rest.md), and checks that the
entry is still delivered and no longer readable in Postgres.
`KEEP=1 make kind-smoke` keeps the cluster afterwards; `FROM=` installs
the new image directly. Its values are a working example:
[`examples/kind-values.yaml`](https://github.com/vibed-project/StewarD/blob/main/deploy/helm/steward/examples/kind-values.yaml).

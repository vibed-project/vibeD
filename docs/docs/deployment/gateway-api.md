---
sidebar_position: 2
---

# Gateway API

The vibeD Helm chart can expose vibeD through [Gateway API](https://gateway-api.sigs.k8s.io/) routes instead of, or next to, a Kubernetes `Ingress`. Gateway API is the routing API Kubernetes recommends for new installs, and the community [ingress-nginx controller was retired in March 2026](https://kubernetes.io/blog/2025/11/11/ingress-nginx-retirement/): it gets no more fixes or security patches. If you run vibeD behind ingress-nginx, move to a Gateway API implementation or another maintained Ingress controller.

The chart stays controller-neutral: any [conformant Gateway API implementation](https://gateway-api.sigs.k8s.io/implementations/) works. We recommend [Envoy Gateway](https://gateway.envoyproxy.io/), because vibeD already runs Envoy for sandbox egress, and the example below uses it.

## What gets routed

| Route | Hostnames | Backend | Carries |
|---|---|---|---|
| `HTTPRoute <release>-vibed` | `gateway.hostnames` | `vibed` Service, port `service.port` (8080) | web UI, REST API, `/api/events` (SSE), MCP endpoint `/mcp` |
| `HTTPRoute <release>-vibed-apps` (`gateway.apps.enabled`, Caddy serves plain HTTP) | `*.<controller.domain>` | `vibed-caddy` Service, port 80 | every deployed app |
| `TLSRoute <release>-vibed-apps` (`gateway.apps.enabled` with `caddy.tls.dns01.enabled`) | `*.<controller.domain>` | `vibed-caddy` Service, port 443 | every deployed app, TLS passed through to Caddy |

The first route carries the same traffic as the chart's `Ingress`. The app hosts are optional: you can keep fronting the `vibed-caddy` Service with a LoadBalancer as before.

For the app hosts, pick one TLS model:

- **Caddy terminates TLS** (`caddy.tls.dns01.enabled: true`, the [production default](production-guide.md)). The chart renders a `TLSRoute`, so the Gateway listener must use `protocol: TLS` with `tls.mode: Passthrough`. Caddy keeps its DNS-01 wildcard certificate and the Gateway never sees plaintext.
- **The Gateway terminates TLS** (`caddy.tls.dns01.enabled: false`). The chart renders an `HTTPRoute` to Caddy's port 80, and the Gateway's HTTPS listener needs a wildcard certificate for `*.<controller.domain>`, for example from cert-manager with a DNS-01 issuer. Keep `controller.urlScheme: https` so app URLs point at the HTTPS listener.

That is why the chart switches to a `TLSRoute` when `caddy.tls.dns01.enabled` is set: Caddy owns TLS for the app hosts then, and its automatic HTTPS can redirect plain HTTP back to HTTPS, which loops behind a TLS-terminating Gateway.

## Values

```yaml
gateway:
  enabled: true
  # The Gateway(s) the routes attach to. Required unless gateway.create.enabled.
  parentRefs:
    - name: eg
      namespace: envoy-gateway-system
      sectionName: https
  hostnames: [vibed.example.com]
  # Envoy Gateway applies a 15 s request timeout by default, which cuts the
  # UI's event stream and long MCP calls. 0s turns it off for these routes.
  timeouts:
    request: 0s
  apps:
    enabled: true
    # Defaults to gateway.parentRefs. Point it at the passthrough listener
    # when Caddy terminates TLS.
    parentRefs:
      - name: eg
        namespace: envoy-gateway-system
        sectionName: apps-tls
```

The chart refuses to render when `gateway.enabled` is set without `parentRefs` and without `gateway.create.enabled`, when `gateway.create.enabled` has no `gatewayClassName`, and when `gateway.apps.enabled` is set with `caddy.enabled: false`.

Check that your Gateway's listeners admit routes from the vibeD namespace (`allowedRoutes.namespaces`). A Gateway in another namespace only accepts routes from there if the listener allows it.

### Letting the chart create a Gateway

The Gateway usually belongs to the platform team. For a small install you can let the chart create one in the release namespace. With `parentRefs` left empty, the routes attach to it:

```yaml
gateway:
  enabled: true
  create:
    enabled: true
    gatewayClassName: eg
    listeners:            # default: one HTTP listener on port 80
      - name: http
        port: 80
        protocol: HTTP
```

### Moving from Ingress

`ingress.enabled` and `gateway.enabled` can be on at the same time. Both point at the same Services, so you can install the routes, test them against the Gateway's address, move DNS, and then set `ingress.enabled: false`. Defaults are unchanged: with neither value set the chart renders no `Ingress` and no Gateway API objects.

## Worked example: Envoy Gateway

This setup was checked on kind with Envoy Gateway v1.10.1, which installs the Gateway API CRDs it needs (bundle v1.6.1).

1. Install Envoy Gateway:

   ```bash
   helm install eg oci://docker.io/envoyproxy/gateway-helm \
     --version v1.10.1 -n envoy-gateway-system --create-namespace --wait
   ```

2. Create a GatewayClass and a shared Gateway. The `https` listener terminates TLS for the vibeD UI and API; `apps-tls` passes app traffic through to Caddy.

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
         port: 443
         protocol: HTTPS
         hostname: vibed.example.com
         tls:
           mode: Terminate
           certificateRefs:
             - name: vibed-tls        # e.g. issued by cert-manager
         allowedRoutes:
           namespaces: { from: All }
       - name: apps-tls
         port: 443
         protocol: TLS
         hostname: "*.apps.example.com"
         tls: { mode: Passthrough }
         allowedRoutes:
           namespaces: { from: All }
           kinds: [{ kind: TLSRoute }]
   ```

3. Install or upgrade vibeD with the values from [Values](#values) and `controller.domain: apps.example.com`.

4. Check that Envoy Gateway accepted the routes:

   ```bash
   kubectl get httproute,tlsroute -n vibed-system \
     -o custom-columns='NAME:.metadata.name,TYPE:.status.parents[*].conditions[*].type,STATUS:.status.parents[*].conditions[*].status'
   ```

   Every route should show `Accepted` and `ResolvedRefs` as `True`.

5. Point DNS for `vibed.example.com` and `*.apps.example.com` at the Gateway's address (`kubectl get gateway eg -n envoy-gateway-system`).

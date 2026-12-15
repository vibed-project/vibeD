# End-to-end tests

Two layers, matching what can run where.

## In-process E2E (default — `slice_test.go`)

Wires the **real** components together — the `/v1` HTTP server, the deploy
service, the classifier, the `vibed-controller` reconciler, and `vibed-router`
— against a controller-runtime fake API and an httptest fake Caddy. A
"reconcile pump" goroutine stands in for the controller-manager; agent-sandbox
binding and the vibed-agent probe are simulated by the controller's `Dummy*`
implementations.

It deploys one fixture per classifier destination (static, node-24,
python-313, go-123, base-al2023, workerd) and drives each all the way to a
programmed Caddy route, then tears it down — the closest thing to refactor.md
§10.2 ("deploy each fixture, assert a route") that runs **without a cluster,
Kata, workerd, or built images**.

```sh
make e2e          # or: go test ./test/e2e/...
```

## Cluster E2E (`cluster_test.go`, build tag `e2ecluster`)

The literal §10.2 smoke test against a **real cluster with the full stack
installed**. Gated behind the `e2ecluster` tag and skips when no cluster (or
no `VibedApp` CRD) is reachable, so it never breaks the default `go test`.

```sh
make dev          # kind + agent-sandbox + deps
helm install vibed deploy/helm/vibed -n vibed-system --create-namespace
make e2e-cluster  # go test -tags=e2ecluster ./test/e2e/...
```

It creates a `VibedApp` and waits for the controller to drive it to `Ready`
with a URL. The richer "POST /v1/deploy, curl the URL, p99 < 10s over 100
deploys" loop belongs in a load harness (`test/load/`) once the runtime images
are published — see refactor.md §10.3.

## workerd E2E (`workerd_cluster_test.go`, build tag `e2ecluster`)

Runs in the `workerd` job of `.github/workflows/e2e-cluster.yaml`, on a
cluster without warm pools, installed with `values-e2e-workerd.yaml`. It deploys two
worker apps, checks their public URLs, redeploys one, and replaces its workerd
pod. Skips unless `VIBED_E2E_WORKERD=1`. If the cluster's ingress isn't on
`localhost:80`, set `VIBED_E2E_INGRESS=host:port`.

## Upgrade E2E (`upgrade_cluster_test.go`, build tag `e2ecluster`)

Runs in the `upgrade` job of `.github/workflows/e2e-cluster.yaml`, in two
phases around a `helm upgrade`:

1. Install the previous release from its published chart
   (`oci://ghcr.io/vibed-project/charts/vibed`) and images, with
   `testdata/upgrade-from-values.yaml`.
2. `VIBED_E2E_UPGRADE_PHASE=deploy`: deploy two static apps and record their
   generation, sandbox, pods and Ready time in `VIBED_E2E_UPGRADE_STATE`.
3. Stop the old controller and zero one app's `status.observedGeneration`
   (what a controller that predates the field leaves behind).
4. `helm upgrade` to the chart and images built from the commit, probing both
   apps through their Services the whole time.
5. `VIBED_E2E_UPGRADE_PHASE=verify`: the CRD carries the new schema (the
   controller's `--upgrade-crds`), both apps are Ready on the same pods with no
   restart and no Ready transition (observedGeneration 0 is adopted, not
   re-injected), still serve, and a redeploy still works.

Without `VIBED_E2E_UPGRADE_PHASE` the test skips.

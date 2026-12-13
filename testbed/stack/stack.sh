#!/usr/bin/env bash
# Local vibeD stack: cluster lifecycle around testbed/stack/Tiltfile.
# The Makefile wraps it (make stack-up / stack-demo / stack-status / stack-prune / stack-down).
#
#   stack.sh up [tilt args]   create the kind cluster if needed, then tilt up
#   stack.sh demo             run the full demo (needs `up` running)
#   stack.sh status           pods per namespace
#   stack.sh prune            free podman disk: drop old build stages
#   stack.sh down             tilt down + delete the cluster
set -euo pipefail

HERE="$(cd "$(dirname "$0")" && pwd)"
CLUSTER=vibed-stack
CONTEXT="kind-$CLUSTER"
export KIND_EXPERIMENTAL_PROVIDER="${KIND_EXPERIMENTAL_PROVIDER:-podman}"
cd "$HERE"

need() { command -v "$1" >/dev/null 2>&1 || { echo "missing: $1 ($2)" >&2; exit 1; }; }

# Rootless podman on Linux: kind needs the cpu/cpuset/io cgroup controllers in
# the calling process's own cgroup, which a terminal's app scope usually lacks.
# Run node-creating commands in a user scope with Delegate=yes
# (https://kind.sigs.k8s.io/docs/user/rootless/). macOS runs podman in a VM, so no-op there.
delegated() {
  if [[ "$(uname -s)" == Linux && "$KIND_EXPERIMENTAL_PROVIDER" == podman ]] \
     && [[ "$(podman info --format '{{.Host.Security.Rootless}}' 2>/dev/null)" == true ]] \
     && command -v systemd-run >/dev/null 2>&1; then
    systemd-run --scope --user --quiet -p Delegate=yes "$@"
  else
    "$@"
  fi
}

cluster_up() {
  need kind "https://kind.sigs.k8s.io"; need kubectl "https://kubernetes.io/docs/tasks/tools/"
  need helm "https://helm.sh"; need podman "https://podman.io"; need tilt "https://tilt.dev"
  need jq "https://jqlang.org"
  if kind get clusters 2>/dev/null | grep -qx "$CLUSTER"; then
    echo "kind cluster $CLUSTER exists"
    # A podman machine restart leaves the node container stopped.
    if [[ "$(podman inspect -f '{{.State.Running}}' "$CLUSTER-control-plane" 2>/dev/null)" != true ]]; then
      echo "starting stopped node $CLUSTER-control-plane"
      delegated podman start "$CLUSTER-control-plane" >/dev/null
      until kubectl --context "$CONTEXT" get nodes 2>/dev/null | grep -q ' Ready'; do sleep 3; done
    fi
  else
    delegated kind create cluster --config kind-config.yaml
  fi
  kubectl config use-context "$CONTEXT" >/dev/null
}

case "${1:-}" in
  up)
    shift
    cluster_up
    exec tilt up -f Tiltfile "$@"
    ;;
  cluster)
    cluster_up
    ;;
  demo)
    exec demo/run.sh
    ;;
  status)
    for ns in vibed-system vibed-apps agent-sandbox-system routed mindd hived steward; do
      echo "== $ns"; kubectl --context "$CONTEXT" -n "$ns" get pods 2>/dev/null || true
    done
    ;;
  prune)
    # Every rebuild leaves the previous build stages behind as untagged
    # images (podman's layer cache), ~2 GB per vibeD rebuild. This removes
    # ALL untagged images, including ones from other projects; the next
    # build of each image is slower once.
    podman image prune -f
    podman system df
    ;;
  down)
    if kubectl config get-contexts -o name | grep -qx "$CONTEXT"; then
      kubectl config use-context "$CONTEXT" >/dev/null
      tilt down -f Tiltfile 2>/dev/null || true
    fi
    kind delete cluster --name "$CLUSTER"
    rm -rf .local/demo
    ;;
  *)
    sed -n '2,10p' "$0" | sed 's/^# \{0,1\}//'
    exit 2
    ;;
esac

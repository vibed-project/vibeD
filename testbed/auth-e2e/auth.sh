#!/usr/bin/env bash
# End-to-end test of the stack's identity and authorization (vibeD ADR-0003):
# hiveD, routeD, mindD, StewarD and vibeD from their main branches, wired the
# way the ADR describes, with every check able to fail.
#
#   ./auth.sh up              generate keys and certs, start everything
#   ./auth.sh test [stage...] run stages against what is running: setup default
#                             people approval audience secrets mindd pdp vibed
#                             spiffe (all of them by default, in this order)
#   ./auth.sh down            remove containers, Cells, volumes, the kind
#                             cluster and state
#   ./auth.sh all             up, test, down
#
# DEMO_ENGINE=docker runs it on Docker; the default is Podman. Docs:
# https://vibed.run/docs/development/auth-e2e
# Images: set MINDD_IMAGE, STEWARD_IMAGE, HIVED_KEEPER_IMAGE, HIVED_DRONE_IMAGE
# and ROUTED_IMAGE, or let up build/pull the defaults below.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")"
HERE=$(pwd)
ST=$HERE/.state
ENGINE=${DEMO_ENGINE:-podman}
PROJECT=vibed-auth
NET=${PROJECT}_default
PY=${AUTH_PY_IMAGE:-localhost/vibed-auth-e2e-py:dev}

: "${HIVED_KEEPER_IMAGE:=ghcr.io/vibed-project/hived-keeper:1d87b853710f17c30ea51a4688b6d9edba3d84bb}"
: "${HIVED_DRONE_IMAGE:=ghcr.io/vibed-project/hived-drone:1d87b853710f17c30ea51a4688b6d9edba3d84bb}"
: "${ROUTED_IMAGE:=ghcr.io/vibed-project/routed:27eeca7d0a9734bf31878173ba1c01b3c24fd878}"
: "${MINDD_IMAGE:=localhost/mindd:e2e-221805a}"
: "${STEWARD_IMAGE:=localhost/stewardd:e2e-6f7034b}"
# mindD and StewarD publish images only for releases; these are the commits on
# main whose images the defaults above name, built if the engine lacks them.
MINDD_SRC=(https://github.com/vibed-project/mindD 221805a4662f1768a61949ae4d940bfd5363bcfe Dockerfile)
STEWARD_SRC=(https://github.com/vibed-project/StewarD 6f7034b5956a343b484f7acb9afd2360ba99395e Containerfile)
: "${VIBED_TAG:=sha-0f7e4d3}"          # vibeD from main
: "${AGENT_SANDBOX_VERSION:=v0.5.2}"
: "${SPIRE_SERVER_IMAGE:=ghcr.io/spiffe/spire-server:1.13.3}"
: "${SPIRE_AGENT_IMAGE:=ghcr.io/spiffe/spire-agent:1.13.3}"
CLUSTER=vibed-auth

PASS=0 FAILED=() B=$'\e[1m' G=$'\e[32m' R=$'\e[31m' D=$'\e[2m' N=$'\e[0m'
step() { printf '\n%s▸ %s%s\n' "$B" "$*" "$N"; }
info() { printf '  %s%s%s\n' "$D" "$*" "$N"; }
pass() { PASS=$((PASS + 1)); printf '  %s✓ %s%s\n' "$G" "$*" "$N"; }
fail() { FAILED+=("$1"); printf '  %s✗ %s%s\n' "$R" "$1" "$N"; [[ -n "${2:-}" ]] && printf '    %sgot: %s%s\n' "$R" "${2:0:600}" "$N"; return 0; }
# check NAME ACTUAL EXPECTED-SUBSTRING
check() { if [[ "$2" == *"$3"* ]]; then pass "$1"; else fail "$1 (want: $3)" "$2"; fi; }
# refute NAME ACTUAL FORBIDDEN-SUBSTRING
refute() { if [[ "$2" != *"$3"* ]]; then pass "$1"; else fail "$1 (must not contain: $3)" "$2"; fi; }

sock() { echo "${XDG_RUNTIME_DIR:-/tmp}/vibed-auth-podman.sock"; }
engine_up() {
  if [[ "$ENGINE" == docker ]]; then
    ENGINE_SOCKET=/var/run/docker.sock ALLOW_HOST_ACCESS=false
  else
    ENGINE_SOCKET=$(sock) ALLOW_HOST_ACCESS=true
    if ! curl -fsS --unix-socket "$ENGINE_SOCKET" http://d/_ping >/dev/null 2>&1; then
      rm -f "$ENGINE_SOCKET"
      nohup podman system service --time=0 "unix://$ENGINE_SOCKET" >"$ST/podman-service.log" 2>&1 </dev/null &
      echo $! >"$ST/podman-service.pid"
      for _ in $(seq 50); do curl -fsS --unix-socket "$ENGINE_SOCKET" http://d/_ping >/dev/null 2>&1 && break; sleep 0.2; done
    fi
    export DOCKER_HOST="unix://$ENGINE_SOCKET"
  fi
}
dc() {
  if docker compose version >/dev/null 2>&1; then docker compose --env-file "$ST/env" -p "$PROJECT" "${COMPOSE_FILES[@]}" "$@"
  else docker-compose --env-file "$ST/env" -p "$PROJECT" "${COMPOSE_FILES[@]}" "$@"; fi
}
COMPOSE_FILES=(-f compose.yaml)
cx() { dc exec -T client "$@"; }                     # a command inside the network
js() { cx curl -sS "$@"; }
hived() {                                              # hived CLI, as $TOKEN
  "$ENGINE" run --rm --network "$NET" -v "$HERE/manifests:/m:ro,z" --entrypoint /usr/local/bin/hived \
    "$HIVED_KEEPER_IMAGE" --server "${KEEPER_URL:-http://keeper:8080}" --token "$TOKEN" "$@"
}
mint() { "$ENGINE" run --rm -v "$ST/keys:/keys:ro,z" "$PY" python mint.py "$@"; }
claims() { mint claims "$1" | jq -c .claims; }
operator_token() { "$ENGINE" exec vibed-auth-keeper hived-keeper token issue --key /keys/keeper.key --subject "$1" "${@:2}" 2>/dev/null | tail -1; }
idp_token() { # user client_id -> id_token
  js -X POST https://idp:8443/token -d grant_type=password -d "username=$1" -d "client_id=$2" | jq -r .id_token
}

wait_run() { # colony run -> waits for a final phase, prints it
  local p
  for _ in $(seq 120); do
    p=$(hived --colony "$1" get runs "$2" -o json 2>/dev/null | jq -r '.status.phase // empty')
    case "$p" in *SUCCEEDED | *FAILED | *CANCELLED | *TIMED_OUT) echo "$p"; return 0 ;; esac
    sleep 2
  done
  echo "${p:-unknown}"
}
run_output() { hived --colony "$1" get runs "$2" -o json | jq -r '.status.result.output // empty'; }

# --- steward helpers: sign in through the IdP with a cookie jar per user ---
steward_login() {
  js "https://idp:8443/_control/user?name=$1" >/dev/null
  cx sh -c "rm -f /tmp/$1.jar; curl -sS -o /dev/null -L -c /tmp/$1.jar -b /tmp/$1.jar https://steward:7474/v1/auth/login"
}
steward() { local u=$1; shift; cx curl -sS -b "/tmp/$u.jar" -H 'Content-Type: application/json' "$@"; }

has_image() { "$ENGINE" image inspect "$1" >/dev/null 2>&1; }
build_from() { # image repo commit dockerfile
  has_image "$1" && return 0
  local src
  src="${XDG_CACHE_HOME:-$HOME/.cache}/vibed-auth-e2e/$(basename "$2")-$3"
  if [[ ! -d "$src/.git" ]]; then
    info "building $1 from $2 at ${3:0:7} (once) …"
    rm -rf "$src"; mkdir -p "$src"
    git -C "$src" init -q && git -C "$src" fetch -q --depth 1 "$2" "$3" && git -C "$src" checkout -q FETCH_HEAD
  fi
  "$ENGINE" build -q -t "$1" -f "$src/$4" "$src" >/dev/null
}
cmd_up() {
  mkdir -p "$ST"
  has_image "$PY" || "$ENGINE" build -q -t "$PY" -f Containerfile . >/dev/null
  [[ "$MINDD_IMAGE" == localhost/mindd:e2e-221805a ]] && build_from "$MINDD_IMAGE" "${MINDD_SRC[@]}"
  [[ "$STEWARD_IMAGE" == localhost/stewardd:e2e-6f7034b ]] && build_from "$STEWARD_IMAGE" "${STEWARD_SRC[@]}"
  AUTH_PY_IMAGE=$PY DEMO_ENGINE=$ENGINE bash setup.sh >/dev/null
  engine_up
  cat >"$ST/env" <<EOF
ENGINE_SOCKET=$ENGINE_SOCKET
ALLOW_HOST_ACCESS=$ALLOW_HOST_ACCESS
MINDD_IMAGE=$MINDD_IMAGE
STEWARD_IMAGE=$STEWARD_IMAGE
HIVED_KEEPER_IMAGE=$HIVED_KEEPER_IMAGE
HIVED_DRONE_IMAGE=$HIVED_DRONE_IMAGE
ROUTED_IMAGE=$ROUTED_IMAGE
SPIRE_SERVER_IMAGE=$SPIRE_SERVER_IMAGE
SPIRE_AGENT_IMAGE=$SPIRE_AGENT_IMAGE
AUTH_PY_IMAGE=$PY
EOF
  has_image "$HIVED_DRONE_IMAGE" || "$ENGINE" pull -q "$HIVED_DRONE_IMAGE" >/dev/null
  dc up -d idp pdp model tool client postgres pg-init mindd steward keeper >/dev/null 2>&1
  for _ in $(seq 90); do cx curl -fsS http://keeper:8080/readyz >/dev/null 2>&1 && break; sleep 1; done
  dc up -d routed >/dev/null 2>&1
  for _ in $(seq 30); do cx curl -fsS http://routed:8080/healthz >/dev/null 2>&1 && break; sleep 1; done
  dc ps --format '{{.Service}} {{.State}}' | sort | tr '\n' ' '; echo
}

cmd_down() {
  engine_up 2>/dev/null || true
  # The kind node joins the compose network, so the cluster goes first.
  if command -v kind >/dev/null 2>&1 && grep -qx "$CLUSTER" < <(kind get clusters 2>/dev/null); then
    KIND_EXPERIMENTAL_PROVIDER=$ENGINE kind delete cluster --name "$CLUSTER" >/dev/null 2>&1 || true
  fi
  "$ENGINE" rm -f e2e-sniff >/dev/null 2>&1 || true
  "$ENGINE" ps -aq --filter "label=hived.hive=e2e" | xargs -r "$ENGINE" rm -f >/dev/null 2>&1 || true
  if [[ -f "$ST/env" ]]; then
    COMPOSE_FILES=(-f compose.yaml -f compose.pdp.yaml -f compose.vibed.yaml -f compose.spiffe.yaml)
    dc down -v --remove-orphans >/dev/null 2>&1 || true
  fi
  "$ENGINE" network ls -q --filter "label=hived.hive=e2e" | xargs -r "$ENGINE" network rm >/dev/null 2>&1 || true
  if [[ -f "$ST/podman-service.pid" ]]; then kill "$(cat "$ST/podman-service.pid")" 2>/dev/null || true; rm -f "$(sock)"; fi
  rm -rf "$ST" "$HERE"/manifests/.*.yaml
  echo "auth e2e removed"
}

source "$HERE/stages.sh"

[[ "${BASH_SOURCE[0]}" == "$0" ]] || return 0
case "${1:-all}" in
up) cmd_up ;;
down) cmd_down ;;
test) engine_up; run_stages "${@:2}" ;;
all) trap cmd_down EXIT; cmd_up; run_stages ;;   # down runs however it ends
*) echo "usage: $0 up|test [stage...]|down|all"; exit 2 ;;
esac

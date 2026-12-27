#!/usr/bin/env bash
# Shared by demo.sh and the chapters. Sourced, not run.
set -euo pipefail

DEMO_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
STATE="$DEMO_DIR/.state"
CLUSTER=vibed-demo
# shellcheck disable=SC2034  # used by demo.sh
HIVE=vibed-demo
set -a; . "$DEMO_DIR/versions.env"; set +a

ROUTED_URL=http://localhost:8901
MODEL_URL=http://localhost:8902
HIVED_URL=http://localhost:8903
STEWARD_URL=http://localhost:8905
FEEDBACK_URL=http://localhost:8906
VIBED_URL=http://localhost:8908
APPS_PORT=8980
# chapters/identity.sh
ROUTED_ID_URL=http://localhost:8911
KEEPER_ID_URL=http://localhost:8913
STEWARD_ID_URL=http://localhost:8915

# ---- output ------------------------------------------------------------------
if [[ -t 1 || -n "${FORCE_COLOR:-}" ]]; then
  B=$'\033[1m' DIM=$'\033[2m' G=$'\033[32m' R=$'\033[31m' C=$'\033[36m' N=$'\033[0m'
else
  B='' DIM='' G='' R='' C='' N=''
fi
banner() { printf '\n%s━━━ %s ━━━%s\n' "$B$C" "$*" "$N"; }
step()   { printf '\n%s▸ %s%s\n' "$B" "$*" "$N"; }
say()    { printf '  %s\n' "$*"; }
cmd()    { printf '  %s$ %s%s\n' "$DIM" "$*" "$N"; }
ok()     { printf '  %s✓ %s%s\n' "$G" "$*" "$N"; }
die()    { printf '  %s✗ %s%s\n' "$R" "$*" "$N" >&2; exit 1; }
table()  { column -t -s $'\t' | sed 's/^/  /'; }

# Every claim a chapter makes is checked; a wrong one ends the demo.
expect() { # what actual expected
  [[ "$2" == "$3" ]] || die "$1: got \"$2\", expected \"$3\""
  ok "$1: $2"
}

need() { command -v "$1" >/dev/null 2>&1 || die "missing: $1 ($2)"; }

wait_url() { # name url
  local i
  for ((i = 0; i < 90; i++)); do
    curl -fsS -o /dev/null --max-time 3 "$2" 2>/dev/null && return 0
    sleep 1
  done
  die "$1 does not answer at $2"
}

# ---- container engine --------------------------------------------------------
ENGINE="${DEMO_ENGINE:-}"
if [[ -z "$ENGINE" ]]; then
  if command -v podman >/dev/null 2>&1; then ENGINE=podman; else ENGINE=docker; fi
fi
[[ "$ENGINE" == podman || "$ENGINE" == docker ]] || die "DEMO_ENGINE must be podman or docker"
export KIND_EXPERIMENTAL_PROVIDER="$ENGINE"
# The demo's own kubeconfig: yours is never read or changed.
export KUBECONFIG="$STATE/kubeconfig"

PODMAN_SOCKET="${XDG_RUNTIME_DIR:-/tmp}/vibed-demo-podman.sock"

# Finds the engine's API socket, which compose and hiveD's Keeper need. On
# Linux with Podman the demo runs its own API service instead of enabling
# podman.socket in your session; `demo.sh down` stops it.
engine_up() {
  mkdir -p "$STATE/keys"
  chmod 700 "$STATE/keys"
  if [[ "$ENGINE" == docker ]]; then
    DEMO_ENGINE_SOCKET="${DEMO_ENGINE_SOCKET:-/var/run/docker.sock}"
    DEMO_ALLOW_HOST_ACCESS=false
  else
    DEMO_ALLOW_HOST_ACCESS=true
    if [[ "$(uname -s)" == Linux ]]; then
      DEMO_ENGINE_SOCKET="${DEMO_ENGINE_SOCKET:-$PODMAN_SOCKET}"
      if [[ "$DEMO_ENGINE_SOCKET" == "$PODMAN_SOCKET" ]] &&
        ! curl -fsS --unix-socket "$PODMAN_SOCKET" http://d/_ping >/dev/null 2>&1; then
        rm -f "$PODMAN_SOCKET"
        nohup podman system service --time=0 "unix://$PODMAN_SOCKET" >"$STATE/podman-service.log" 2>&1 </dev/null &
        echo $! >"$STATE/podman-service.pid"
        local i
        for ((i = 0; i < 50; i++)); do
          curl -fsS --unix-socket "$PODMAN_SOCKET" http://d/_ping >/dev/null 2>&1 && break
          sleep 0.2
        done
      fi
      export DOCKER_HOST="unix://$DEMO_ENGINE_SOCKET"
    else
      # podman machine: the socket's path inside the VM, for the Keeper.
      DEMO_ENGINE_SOCKET="${DEMO_ENGINE_SOCKET:-$(podman info --format '{{.Host.RemoteSocket.Path}}' | sed 's|^unix://||')}"
    fi
  fi
  DEMO_MINDD_PUBLIC_KEY=$(cat "$STATE/keys/mindd.pub" 2>/dev/null || true)
  export DEMO_ENGINE_SOCKET DEMO_ALLOW_HOST_ACCESS DEMO_MINDD_PUBLIC_KEY
}

# One Ed25519 key pair for the Keeper and one for mindD, made once per demo.
# hiveD and mindD use the same hex format, so mindctl can make both.
keys_up() {
  local name pair
  for name in mindd keeper; do
    if [[ ! -s "$STATE/keys/$name.pub" ]]; then
      pair=$("$ENGINE" run --rm --entrypoint mindctl "ghcr.io/vibed-project/mindd:$MINDD_VERSION" token gen-keypair)
      rm -f "$STATE/keys/$name.key"
      (umask 077; awk '/secret_key_hex/{print $2}' <<<"$pair" | tr -d '"' >"$STATE/keys/$name.key")
      awk '/public_key_hex/{print $2}' <<<"$pair" | tr -d '"' >"$STATE/keys/$name.pub"
    fi
  done
  DEMO_MINDD_PUBLIC_KEY=$(<"$STATE/keys/mindd.pub"); export DEMO_MINDD_PUBLIC_KEY
  # The Keeper will not start without the StewarD key its tool credentials
  # name. Until the user issues one (chapters/all.sh), StewarD refuses this.
  [[ -s "$STATE/keys/steward-agent.key" ]] || (umask 077; echo not-issued >"$STATE/keys/steward-agent.key")
}

compose() {
  if [[ "$ENGINE" == docker ]] || docker compose version >/dev/null 2>&1; then
    docker compose --project-directory "$DEMO_DIR" -f "$DEMO_DIR/compose.yaml" "$@"
  elif command -v docker-compose >/dev/null 2>&1; then
    docker-compose --project-directory "$DEMO_DIR" -f "$DEMO_DIR/compose.yaml" "$@"
  else
    podman compose --project-directory "$DEMO_DIR" -f "$DEMO_DIR/compose.yaml" "$@"
  fi
}

# ---- starting a part -----------------------------------------------------------
quiet() { # run a command; show its output only if it fails
  local log; log=$(mktemp)
  if ! "$@" >"$log" 2>&1; then cat "$log" >&2; rm -f "$log"; die "failed: $*"; fi
  rm -f "$log"
}

part_up() {
  case "$1" in
    vibed)    vibed_up; return ;;
    all)      vibed_up ;;
    identity) keys_up; vibed_up identity; identity_up; return ;;
  esac
  keys_up
  say "starting $1 … (the first time, this pulls images)"
  case "$1" in steward|all) steward_clear ;; esac
  # Cells are the Keeper's, so compose does not pull their image, and neither
  # does the Keeper.
  case "$1" in hived|all)
    local drone="ghcr.io/vibed-project/hived-drone:$HIVED_VERSION"
    "$ENGINE" image inspect "$drone" >/dev/null 2>&1 || quiet "$ENGINE" pull "$drone" ;;
  esac
  quiet compose --profile "$1" up -d
  case "$1" in routed|all) wait_url routeD "$ROUTED_URL/readyz"; wait_url "the model" "$MODEL_URL/healthz" ;; esac
  case "$1" in steward|all) wait_url StewarD "$STEWARD_URL/readyz" ;; esac
  case "$1" in hived|all) wait_url hiveD "$HIVED_URL/readyz"; wait_url "the feedback tools" "$FEEDBACK_URL/healthz" ;; esac
  case "$1" in mindd) mindd_ready ;; esac
  # The Keeper calls vibeD's MCP endpoint on the kind node.
  if [[ "$1" == all ]]; then
    "$ENGINE" network connect kind vibed-demo-keeper >/dev/null 2>&1 || true
  fi
}

# Rootless Podman on Linux: kind needs cgroup controllers that a terminal's own
# scope usually lacks (https://kind.sigs.k8s.io/docs/user/rootless/).
delegated() {
  if [[ "$(uname -s)" == Linux && "$ENGINE" == podman ]] && command -v systemd-run >/dev/null 2>&1 &&
    [[ "$(podman info --format '{{.Host.Security.Rootless}}')" == true ]]; then
    systemd-run --scope --user --quiet -p Delegate=yes "$@"
  else
    "$@"
  fi
}

cluster_exists() {
  command -v kind >/dev/null 2>&1 || return 1
  local all; all=$(kind get clusters 2>/dev/null || true)
  [[ $'\n'"$all"$'\n' == *$'\n'"$CLUSTER"$'\n'* ]]
}

k() { kubectl --context "kind-$CLUSTER" "$@"; }

# vibeD on kind. "identity" adds jobs and trust in the hive's Keeper key
# (config/vibed-identity.yaml), which also turns on API keys: the other
# chapters' open MCP endpoint is then closed, so each install says which it is.
vibed_up() { # [identity]
  need kind https://kind.sigs.k8s.io; need kubectl https://kubernetes.io/docs/tasks/tools/; need helm https://helm.sh
  local url="https://github.com/kubernetes-sigs/agent-sandbox/releases/download/$AGENT_SANDBOX_VERSION"
  local flavour=${1:-plain} chart=oci://ghcr.io/vibed-project/charts/vibed
  if ! cluster_exists; then
    say "creating the kind cluster $CLUSTER …"
    quiet delegated kind create cluster --config "$DEMO_DIR/config/kind.yaml" --wait 180s
  else
    kind export kubeconfig --name "$CLUSTER" >/dev/null 2>&1
  fi
  if [[ "$(k -n vibed-system get deploy vibed -o jsonpath='{.status.readyReplicas}' 2>/dev/null)" != 1 ||
    "$(cat "$STATE/vibed-flavour" 2>/dev/null || echo plain)" != "$flavour" ]]; then
    say "installing agent-sandbox $AGENT_SANDBOX_VERSION and vibeD $VIBED_VERSION …"
    quiet k apply --server-side -f "$url/sandbox.yaml"
    quiet k apply --server-side -f "$url/extensions.yaml"
    quiet k wait --for=condition=Established --timeout=120s crd --all
    quiet k -n agent-sandbox-system rollout status deploy --timeout=300s
    local values=(-f "$DEMO_DIR/config/vibed.yaml")
    if [[ "$flavour" == identity ]]; then
      # Helm installs CRDs only once; an older install lacks VibedJob.
      helm show crds "$chart" --version "$VIBED_VERSION" >"$STATE/vibed-crds.yaml" 2>/dev/null
      quiet k apply --server-side -f "$STATE/vibed-crds.yaml"
      [[ -s "$STATE/keys/vibed-api-key" ]] || (umask 077; head -c 24 /dev/urandom | od -An -tx1 | tr -d ' \n' >"$STATE/keys/vibed-api-key")
      k create namespace vibed-system --dry-run=client -o yaml | quiet k apply -f -
      k -n vibed-system create secret generic vibed-demo-api-key --from-file=api-key="$STATE/keys/vibed-api-key" \
        --dry-run=client -o yaml | quiet k apply -f -
      values+=(-f "$DEMO_DIR/config/vibed-identity.yaml"
        --set-json "auth.hived.hives=[{\"name\":\"$HIVE\",\"keys\":[\"$(<"$STATE/keys/keeper.pub")\"]}]")
    fi
    quiet helm upgrade --install vibed "$chart" --version "$VIBED_VERSION" \
      --kube-context "kind-$CLUSTER" -n vibed-system --create-namespace "${values[@]}" --wait --timeout 10m
    echo "$flavour" >"$STATE/vibed-flavour"
    # After an upgrade the new controller waits until the old one's lease runs
    # out; until then a deploy stays "deploying".
    local i holder
    for ((i = 0; i < 90; i++)); do
      holder=$(k -n vibed-system get lease vibed-controller.vibed.dev -o jsonpath='{.spec.holderIdentity}' 2>/dev/null || true)
      [[ -n "$holder" && "$(k -n vibed-system get pod "${holder%%_*}" -o jsonpath='{.metadata.deletionTimestamp}{.status.phase}' 2>/dev/null)" == Running ]] && break
      sleep 1
    done
  fi
  wait_url vibeD "$VIBED_URL/healthz"
}

# ---- talking to the parts --------------------------------------------------------
mindctl() { "$ENGINE" exec vibed-demo-mindd mindctl "$@"; }

mindd_ready() {
  local i token answer
  token=$(mindd_token demo probe kv/scratchpad kv.get)
  for ((i = 0; i < 60; i++)); do
    # "not found" is an answer; anything else means mindD is not there yet.
    answer=$(mindctl kv get --token "$token" scratchpad probe 2>&1 || true)
    [[ "$answer" == *"not found"* ]] && return 0
    sleep 1
  done
  die "mindD does not answer"
}

mindd_token() { # tenant agent ns ops
  mindctl token issue --secret-key-hex "$(<"$STATE/keys/mindd.key")" --tenant "$1" --agent "$2" --ns "$3" --ops "$4" --ttl 10m
}

# HIVED_KEEPER picks the Keeper container: chapters/identity.sh uses its own.
hived() {
  local keeper=${HIVED_KEEPER:-vibed-demo-keeper}
  if [[ -z "${HIVED_OPERATOR_TOKEN:-}" ]]; then
    HIVED_OPERATOR_TOKEN=$("$ENGINE" exec "$keeper" hived-keeper token issue --subject demo --all-colonies --ttl 1h)
  fi
  "$ENGINE" exec "$keeper" hived --token "$HIVED_OPERATOR_TOKEN" "$@"
}

run_json() { hived --colony "$1" get run "$2" -o json; }  # colony run

# Waits until a Run is in one of the phases (a regex); fails if it ends early.
wait_phase() { # colony run regex
  local i phase
  for ((i = 0; i < 180; i++)); do
    phase=$(run_json "$1" "$2" | jq -r '.status.phase' | sed 's/^RUN_PHASE_//')
    [[ "$phase" =~ ^($3)$ ]] && { echo "$phase"; return 0; }
    if [[ "$phase" =~ ^(FAILED|CANCELLED|SUCCEEDED)$ ]]; then
      run_json "$1" "$2" | jq -c '.status | {phase, message, result}' >&2
      die "Run $2 ended in $phase"
    fi
    sleep 1
  done
  die "Run $2 is still $phase, expected $3"
}

# Kills the Cell of a Run once it has done the given number of steps.
kill_cell() { # colony run steps
  local i status
  for ((i = 0; i < 120; i++)); do
    status=$(run_json "$1" "$2" | jq -c '.status')
    [[ "$(jq -r '.steps // 0' <<<"$status")" -ge "$3" ]] && break
    sleep 0.3
  done
  if [[ "$(jq -r '.steps // 0' <<<"$status")" -lt "$3" ]]; then
    "$ENGINE" logs vibed-demo-keeper 2>&1 | grep -E '"level":"(WARN|ERROR)"' | tail -3 >&2 || true
    die "the Run $2 did not get to step $3"
  fi
  local cell; cell=$(jq -r '.cellRef' <<<"$status")
  say "after step $(jq -r '.steps' <<<"$status") the Run is in its attempt $(jq -r '.attempt' <<<"$status")"
  cmd "$ENGINE kill $cell"
  "$ENGINE" kill "$cell" >/dev/null || die "could not kill the Cell $cell"
}

pending_approval() { # colony run
  hived --colony "$1" get approvals -o json |
    jq -r --arg r "$2" '.[] | select(.run == $r and .state == "APPROVAL_STATE_PENDING") | .name'
}

# Asks you to approve. Without a terminal, or with --yes, it goes on by itself.
# Sets REASON, which is empty for an approval.
# shellcheck disable=SC2034  # used by the chapters
decide() {
  if [[ -t 0 && -z "${DEMO_YES:-}" ]]; then
    printf '\n  %sPress Enter to approve, or type a reason to deny: %s' "$B" "$N"
    read -r REASON
  else
    REASON=""
  fi
}

# The proxy lives in StewarD's network namespace, so it has to go first.
steward_clear() {
  quiet compose --profile steward rm -sf steward-proxy
  quiet compose --profile steward rm -sf steward
}

steward_fresh() { # a new, empty StewarD; its proxy shares its network, so both
  steward_clear
  quiet compose --profile steward up -d
  wait_url StewarD "$STEWARD_URL/readyz"
  STEWARD_TOKEN=$(compose exec -T steward stewardd ui --db /data/steward/steward.db --addr localhost:8905 2>/dev/null </dev/null | sed -n 's/.*#login=//p' | tr -d '\r')
  [[ "$STEWARD_TOKEN" == stwa_* ]] || die "could not read StewarD's admin token"
}
steward_api() { curl -fsS -H "Authorization: Bearer $STEWARD_TOKEN" -H 'content-type: application/json' "$@"; }
steward_entry() { # category key text [sensitivity]; prints the id
  steward_api -X POST "$STEWARD_URL/v1/entries" -d "$(jq -nc --arg c "$1" --arg k "$2" --arg t "$3" --arg s "${4:-normal}" \
    '{scope:"user",category:$c,key:$k,value:{text:$t},sensitivity:$s}')" | jq -r '.id'
}
steward_profile() {
  step "The user writes their own profile in StewarD"
  steward_entry boundary customer-data "Never publish a customer's name, address or account." >/dev/null
  steward_entry style tone "Short reports. Lead with the numbers." >/dev/null
  steward_entry preference layout "Prefer tables over lists." >/dev/null
  steward_entry context salary "My salary review is in March." restricted >/dev/null
  steward_api "$STEWARD_URL/v1/entries" | jq -r '.entries[] | [.category, .key, .sensitivity, .value.text] | @tsv' | table
}

# One MCP tool call over streamable HTTP: initialize, initialized, tools/call.
# Prints the JSON-RPC result.
mcp_call() { # url tool arguments-json [bearer]
  local h=(-H 'content-type: application/json' -H 'accept: application/json, text/event-stream' -H 'Mcp-Protocol-Version: 2025-06-18')
  [[ -n "${4:-}" ]] && h+=(-H "Authorization: Bearer $4")
  local sid reply
  sid=$(curl -fsS -D - -o /dev/null "${h[@]}" -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"vibed-demo","version":"1"}}}' "$1" |
    awk 'tolower($1)=="mcp-session-id:"{print $2}' | tr -d '\r')
  [[ -n "$sid" ]] && h+=(-H "Mcp-Session-Id: $sid")
  curl -fsS -o /dev/null "${h[@]}" -d '{"jsonrpc":"2.0","method":"notifications/initialized"}' "$1"
  reply=$(curl -fsS "${h[@]}" -d "$(jq -nc --arg n "$2" --argjson a "$3" '{jsonrpc:"2.0",id:2,method:"tools/call",params:{name:$n,arguments:$a}}')" "$1")
  # The answer is JSON, or one server-sent event that holds it.
  { grep '^data: ' <<<"$reply" | sed 's/^data: //' || true; [[ "$reply" == "{"* ]] && printf '%s\n' "$reply"; true; } | jq -c 'select(.id == 2) | .result'
}

# *.localhost needs no DNS in browsers; curl gets the address spelled out.
app_get() { # url
  local host=${1#http://}; host=${host%%[:/]*}
  curl -fsS --max-time 5 --resolve "$host:$APPS_PORT:127.0.0.1" "$1"
}

# ---- the identity chapter ------------------------------------------------------
# A second Keeper whose Cells are vibeD jobs, routeD that wants a Run token,
# and StewarD in shared mode with a demo sign-in service (compose profile
# identity).
kind_ip() { # container: its address on kind's network, which the node shares
  "$ENGINE" inspect "$1" | jq -r '.[0].NetworkSettings.Networks.kind.IPAddress // empty'
}

# A Service in the namespace hived whose Pod passes connections on to a
# container of the demo (services/forward.py), so a Cell reaches it as
# <name>.hived. vibeD opens a job's NetworkPolicy to the Pods a Service selects.
forward() { # name port ip
  k -n hived create configmap forward --from-file="$DEMO_DIR/services/forward.py" --dry-run=client -o yaml | quiet k apply -f -
  k -n hived delete pod "fwd-$1" --ignore-not-found --wait >/dev/null
  k apply -f - >/dev/null <<YAML
apiVersion: v1
kind: Pod
metadata: { name: fwd-$1, namespace: hived, labels: { app: $1 } }
spec:
  containers:
    - name: forward
      image: docker.io/library/python:3.13-alpine
      command: [python, -u, /app/forward.py, "$2", "$3", "$2"]
      ports: [{ containerPort: $2 }]
      readinessProbe: { tcpSocket: { port: $2 }, periodSeconds: 1 }
      securityContext: { runAsUser: 65534, runAsNonRoot: true, readOnlyRootFilesystem: true, allowPrivilegeEscalation: false, capabilities: { drop: [ALL] } }
      volumeMounts: [{ name: app, mountPath: /app }]
  volumes: [{ name: app, configMap: { name: forward } }]
---
apiVersion: v1
kind: Service
metadata: { name: $1, namespace: hived }
spec: { selector: { app: $1 }, ports: [{ port: $2, targetPort: $2 }] }
YAML
  quiet k -n hived wait --for=condition=Ready "pod/fwd-$1" --timeout=180s
}

pymint() { # mint.py arguments, in a throwaway container
  "$ENGINE" run --rm --user 0:0 -v "$DEMO_DIR/services:/app:ro,z" -v "$STATE/keys:/keys:ro,z" \
    docker.io/library/python:3.13-alpine python /app/mint.py "$@"
}

identity_up() {
  say "starting the identity chapter … (the first time, this pulls images)"
  mkdir -p "$STATE/identity"
  "$ENGINE" image inspect docker.io/library/python:3.13-alpine >/dev/null 2>&1 || quiet "$ENGINE" pull docker.io/library/python:3.13-alpine
  # StewarD's configuration names the Keeper's public key and its ID.
  local pub kid; pub=$(<"$STATE/keys/keeper.pub"); kid=$(pymint kid "$pub")
  echo demo-only-not-a-secret >"$STATE/identity/steward-client-secret"
  cat >"$STATE/identity/steward.yaml" <<YAML
mode: shared
listen: ":8915"
public_url: http://localhost:8915
database: { url_env: STEWARD_DB }
oidc: { issuer: "http://127.0.0.1:8916", client_id: steward, client_secret_file: /cfg/steward-client-secret }
roles: { org_admin: [steward-admins] }
trusted_issuers:
  - hive: $HIVE
    keys: [{ kid: "$kid", public_key_hex: "$pub" }]
YAML
  chmod 755 "$STATE/identity"; chmod 644 "$STATE/identity"/*
  quiet compose --profile identity up -d identity-postgres mindd-postgres mindd model steward-idp
  # The Keeper asks vibeD on the kind node at startup, so it joins kind's
  # network first. Cells call the Keeper and mindD on that network.
  quiet compose --profile identity create keeper-id
  "$ENGINE" network connect kind vibed-demo-keeper-id >/dev/null 2>&1 || true
  "$ENGINE" network connect kind vibed-demo-mindd >/dev/null 2>&1 || true
  quiet compose --profile identity start keeper-id
  wait_url "the identity Keeper" "$KEEPER_ID_URL/readyz"
  local keeper_ip mind_ip
  keeper_ip=$(kind_ip vibed-demo-keeper-id); mind_ip=$(kind_ip vibed-demo-mindd)
  [[ -n "$keeper_ip" && -n "$mind_ip" ]] || die "could not connect the Keeper and mindD to kind's network"
  # The node pulls the Drone now, so the first Run does not wait for it.
  quiet "$ENGINE" exec "$CLUSTER-control-plane" crictl pull "ghcr.io/vibed-project/hived-drone:$HIVED_VERSION"
  quiet "$ENGINE" exec "$CLUSTER-control-plane" crictl pull docker.io/library/python:3.13-alpine
  k create namespace hived --dry-run=client -o yaml | quiet k apply -f -
  forward hived-keeper 8080 "$keeper_ip"
  forward mind 7777 "$mind_ip"
  quiet compose --profile identity up -d routed-id
  wait_url "routeD (Run tokens)" "$ROUTED_ID_URL/readyz"
  wait_url "the model" "$MODEL_URL/healthz"
}

# A new, empty StewarD: its database is dropped and made again.
steward_id_fresh() {
  quiet compose --profile identity rm -sf steward-id
  quiet compose --profile identity exec -T identity-postgres psql -U hived -d hived -q -c 'DROP DATABASE IF EXISTS steward' -c 'CREATE DATABASE steward'
  quiet compose --profile identity up -d steward-id
  wait_url "StewarD (shared mode)" "$STEWARD_ID_URL/readyz"
}

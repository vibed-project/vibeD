#!/usr/bin/env bash
# Shared helpers for the stack demo. Sourced, not run.
set -euo pipefail

STACK_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
RESULTS="$STACK_DIR/.local/demo"
mkdir -p "$RESULTS"

: "${KUBE_CONTEXT:=kind-vibed-stack}"
: "${VIBED_URL:=http://localhost:8800}"
: "${ROUTED_URL:=http://localhost:8801}"
: "${MOCKGW_URL:=http://localhost:8802}"
: "${HIVED_URL:=http://localhost:8803}"
: "${STEWARD_URL:=http://localhost:8805}"

if [[ -t 1 || -n "${TILT_HOST:-}${FORCE_COLOR:-}" ]]; then
  B=$'\033[1m' DIM=$'\033[2m' G=$'\033[32m' Y=$'\033[33m' R=$'\033[31m' C=$'\033[36m' N=$'\033[0m'
else
  B='' DIM='' G='' Y='' R='' C='' N=''
fi

banner() { printf '\n%s━━━ %s ━━━%s\n' "$B$C" "$*" "$N"; }
step()   { printf '\n%s▸ %s%s\n' "$B" "$*" "$N"; }
say()    { printf '  %s\n' "$*"; }
cmd()    { printf '  %s$ %s%s\n' "$DIM" "$*" "$N"; }
ok()     { printf '  %s✓ %s%s\n' "$G" "$*" "$N"; }
warn()   { printf '  %s! %s%s\n' "$Y" "$*" "$N"; }
die()    { printf '  %s✗ %s%s\n' "$R" "$*" "$N" >&2; exit 1; }

k() { kubectl --context "$KUBE_CONTEXT" "$@"; }

# Fail early with a useful message when a port-forward isn't there (the
# scripts can run outside Tilt, but the forwards only exist under `tilt up`).
need_url() { # name url path
  local i
  for i in $(seq 1 30); do
    curl -fsS -o /dev/null --max-time 3 "$2$3" 2>/dev/null && return 0
    [[ $i == 1 ]] && say "${DIM}waiting for $1 at $2 …${N}"
    sleep 2
  done
  die "$1 is not reachable at $2 (is \`tilt up\` running and the $1 resource green?)"
}

# HTML-escape stdin.
html_escape() { sed -e 's/&/\&amp;/g' -e 's/</\&lt;/g' -e 's/>/\&gt;/g'; }

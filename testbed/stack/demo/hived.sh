#!/usr/bin/env bash
# hiveD: declare a Colony, an Agent and an AgentVersion, then start a Run.
# The `hived` CLI ships in the Keeper image, so it runs inside the pod.
# In this stack the Keeper has no executor (hiveD's only one needs a Docker or
# Podman socket), so the Run is recorded and stays PENDING.
source "$(dirname "$0")/lib.sh"

banner "hiveD · agent control plane"
need_url hiveD "$HIVED_URL" /readyz

hived() { k -n hived exec -i deploy/hived-keeper -- hived "$@"; }

out="$RESULTS/hived.txt"
: >"$out"
show() { # title, then the command's output is shown and recorded
  local title="$1"; shift
  cmd "hived $*"
  local res
  res=$(hived "$@" 2>&1) || { printf '%s\n' "$res" | sed 's/^/  /'; die "hived $* failed"; }
  printf '%s\n' "$res" | sed 's/^/  /'
  printf '$ hived %s\n%s\n\n' "$*" "$res" >>"$out"
}

step "Apply a Colony, an Agent and its first AgentVersion"
cmd "hived apply -f demo/hived.yaml"
res=$(hived apply -f - <"$STACK_DIR/demo/hived.yaml" 2>&1) || { echo "$res"; die "apply failed"; }
applied="applied: $(awk '/^  name:/{print $2}' <<<"$res" | paste -sd, - | sed 's/,/, /g')"
ok "$applied"
printf '$ hived apply -f hived.yaml\n%s\n\n' "$applied" >>"$out"

step "What the hive knows"
show "Colonies" get colonies
show "Agents" --colony acme get agents
show "Agent versions" --colony acme get agentversions

RUN="report-$(date +%H%M%S)"
step "Start a Run of report-writer"
cmd "hived --colony acme run report-writer --name $RUN --input '{\"report\":\"Q3-2026\"}'"
res=$(hived --colony acme run report-writer --name "$RUN" --input '{"report":"Q3-2026"}' 2>/dev/null) || die "run failed"
created="Run $RUN created, phase $(awk '/phase:/{print $2}' <<<"$res")"
ok "$created"
printf '$ hived --colony acme run report-writer --name %s\n%s\n\n' "$RUN" "$created" >>"$out"
show "Runs" --colony acme get runs
say "${DIM}No executor in this stack, so the Run stays PENDING. The Run, its spec and its event log are real.${N}"

step "The same data over the Keeper's HTTP/JSON API"
cmd "curl $HIVED_URL/healthz"
curl -fsS "$HIVED_URL/healthz" | sed 's/^/  /'; echo
ok "hiveD demo done"

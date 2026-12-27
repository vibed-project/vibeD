#!/usr/bin/env bash
# The vibeD stack demo: the whole stack, or any one project on its own.
#
#   ./demo.sh up all        start everything and run the connected story
#   ./demo.sh up routed     start one project and run its chapter
#                           (routed, mindd, steward, hived, vibed)
#   ./demo.sh up identity   the stack's identity features: Cells as vibeD
#                           jobs, Run tokens at routeD and StewarD
#   ./demo.sh run <part>    run it again, without starting anything
#   ./demo.sh status        what is running
#   ./demo.sh down          remove everything the demo created
#
# --yes (or DEMO_YES=1) approves without asking. DEMO_ENGINE=docker uses Docker
# instead of Podman. See README.md.
DEMO_ROOT="$(cd "$(dirname "$0")" && pwd)"
. "$DEMO_ROOT/lib.sh"

usage() { sed -n '2,15p' "$DEMO_ROOT/demo.sh" | sed 's/^# \{0,1\}//'; exit 2; }

args=()
for a in "$@"; do
  if [[ "$a" == --yes ]]; then export DEMO_YES=1; else args+=("$a"); fi
done
action="${args[0]:-}" part="${args[1]:-}"

case "$action" in
  up|run)
    case "$part" in all|routed|mindd|steward|hived|vibed|identity) ;; *) usage ;; esac
    need "$ENGINE" "https://podman.io or https://docs.docker.com/engine/"; need curl https://curl.se; need jq https://jqlang.org
    if [[ "$action" == up ]]; then engine_up; part_up "$part"; fi
    "$DEMO_ROOT/chapters/$part.sh"
    if [[ "$action" == up ]]; then say ""; say "Still running. Again: ./demo.sh run $part   Remove it all: ./demo.sh down"; fi
    ;;
  status)
    "$ENGINE" ps --filter "label=com.docker.compose.project=vibed-demo" --format 'table {{.Names}}\t{{.Status}}'
    if cluster_exists; then k get pods -A | grep -E 'NAMESPACE|vibed'; fi
    ;;
  down)
    [[ -d "$STATE" ]] || { say "nothing to remove"; exit 0; }
    engine_up
    say "removing the demo …"
    # Cells are the Keeper's, not compose's: stop the Keeper, then remove them by label.
    # The identity Keeper's Cells are vibeD jobs, which go with the cluster.
    "$ENGINE" rm -f vibed-demo-keeper vibed-demo-keeper-id >/dev/null 2>&1 || true
    for c in $("$ENGINE" ps -aq --filter "label=hived.hive=$HIVE"); do "$ENGINE" rm -f -v "$c" >/dev/null 2>&1 || true; done
    quiet compose --profile all --profile identity down -v --remove-orphans
    for n in $("$ENGINE" network ls -q --filter "label=hived.hive=$HIVE"); do "$ENGINE" network rm -f "$n" >/dev/null 2>&1 || "$ENGINE" network rm "$n" >/dev/null 2>&1 || true; done
    if cluster_exists; then quiet kind delete cluster --name "$CLUSTER"; fi
    if [[ -s "$STATE/podman-service.pid" ]]; then kill "$(<"$STATE/podman-service.pid")" 2>/dev/null || true; rm -f "$PODMAN_SOCKET"; fi
    rm -rf "$STATE"
    ok "gone (the images stay in $ENGINE's cache)"
    ;;
  *) usage ;;
esac

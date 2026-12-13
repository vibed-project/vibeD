#!/usr/bin/env bash
# The full stack tour: routeD -> mindD -> hiveD -> StewarD, then vibeD publishes a page
# with the results. Each step is also its own script (and Tilt button).
source "$(dirname "$0")/lib.sh"
here="$(dirname "$0")"

printf '%s\n' "${B}vibeD stack tour${N}  ${DIM}($KUBE_CONTEXT)${N}"
"$here/routed.sh"
"$here/mindd.sh"
"$here/hived.sh"
"$here/steward.sh"
"$here/vibed.sh"
banner "done"
say "Report: $(cat "$RESULTS/url" 2>/dev/null || echo '?')"
say "Dashboard: $VIBED_URL/   MCP: $VIBED_URL/mcp"

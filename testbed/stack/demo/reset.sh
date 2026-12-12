#!/usr/bin/env bash
# Reset demo state: delete the vibeD report app, the hiveD demo Colony's
# resources are left alone (hiveD has no delete in its CLI yet), clear the
# mock gateway's request log and local results.
source "$(dirname "$0")/lib.sh"

banner "reset demo state"
if id=$(curl -fsS --max-time 5 "$VIBED_URL/v1/apps" 2>/dev/null | jq -r '.items[] | select(.name=="stack-tour" or .app_id=="stack-tour") | .app_id' | head -1) && [[ -n "$id" ]]; then
  curl -fsS -X DELETE "$VIBED_URL/v1/apps/$id" >/dev/null && ok "deleted vibeD app $id"
else
  say "no stack-tour app"
fi
curl -fsS --max-time 3 -X DELETE "$MOCKGW_URL/_control/requests" >/dev/null 2>&1 && ok "cleared mock gateway log" || true
rm -rf "$RESULTS"
ok "cleared $RESULTS"
say "${DIM}mindD state is in memory: \`tilt trigger mindd\` or a pod restart clears it.${N}"

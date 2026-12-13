#!/usr/bin/env bash
# Reset demo state: delete the vibeD report app, clear the mock gateway's
# request log, restart StewarD (its database is in an emptyDir) and clear
# local results. The hiveD demo Colony's resources are left alone (hiveD has
# no delete in its CLI yet).
source "$(dirname "$0")/lib.sh"

banner "reset demo state"
if id=$(curl -fsS --max-time 5 "$VIBED_URL/v1/apps" 2>/dev/null | jq -r '.items[] | select(.name=="stack-tour" or .app_id=="stack-tour") | .app_id' | head -1) && [[ -n "$id" ]]; then
  curl -fsS -X DELETE "$VIBED_URL/v1/apps/$id" >/dev/null && ok "deleted vibeD app $id"
else
  say "no stack-tour app"
fi
curl -fsS --max-time 3 -X DELETE "$MOCKGW_URL/_control/requests" >/dev/null 2>&1 && ok "cleared mock gateway log" || true
if k -n steward get deploy/steward >/dev/null 2>&1; then
  k -n steward rollout restart deploy/steward >/dev/null && ok "restarted StewarD (empty profile and ledger)"
fi
rm -rf "$RESULTS"
ok "cleared $RESULTS"
say "${DIM}mindD state is in memory: \`tilt trigger mindd\` or a pod restart clears it.${N}"

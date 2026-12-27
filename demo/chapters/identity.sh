#!/usr/bin/env bash
# Identity across the stack (vibeD ADR-0003): each call carries a token for one
# Run and one service, and each service checks it with the hive's public key.
. "$(dirname "$0")/../lib.sh"
engine_up
export HIVED_KEEPER=vibed-demo-keeper-id

banner "Identity · every call says which Run makes it"
say "hiveD's Keeper signs a short token for each Run and each service the Run calls: aud vibed, routed,"
say "steward. Each service checks the token with the hive's public key. None holds a secret of the hive."
wait_url "the identity Keeper" "$KEEPER_ID_URL/readyz"; wait_url "routeD (Run tokens)" "$ROUTED_ID_URL/readyz"
RUN="id-$(date +%H%M%S)"
curl -fsS -X DELETE "$MODEL_URL/_control/requests" >/dev/null

step "hiveD runs the Run's Cell as a vibeD job"
cmd "curl $KEEPER_ID_URL/.well-known/hived-keys.json"
curl -fsS "$KEEPER_ID_URL/.well-known/hived-keys.json" | jq -r '.keys[] | "  key \(.kid): \(.public_key_hex[0:16])…"'
say "vibeD trusts this key for the hive $HIVE (auth.hived). The Keeper has no vibeD API key: it signs"
say "a token with aud vibed for each Run, and vibeD lets that token use the jobs API only."
cmd "hived apply -f config/hived/identity.yaml"
hived apply -f /demo/identity.yaml >/dev/null
cmd "hived --colony acme run reader --name $RUN"
hived --colony acme run reader --name "$RUN" --input '{"prompt":"Who are you?"}' >/dev/null
wait_phase acme "$RUN" SUCCEEDED >/dev/null
cmd "kubectl get vibedjobs -A -l vibed.dev/hived-run=$RUN"
k get vibedjobs -A -l "vibed.dev/hived-run=$RUN" \
  -o custom-columns='NAMESPACE:.metadata.namespace,NAME:.metadata.name,OWNER:.spec.owner,COLONY:.metadata.labels.vibed\.dev/hived-colony,ATTEMPT:.metadata.labels.vibed\.dev/hived-attempt' | sed 's/^/  /'
expect "the job's owner" "$(k get vibedjobs -A -l "vibed.dev/hived-run=$RUN" -o json | jq -r '.items[0].spec.owner')" "hived:$HIVE"
expect "who created it, in vibeD's audit log" "$(curl -fsS -H "Authorization: Bearer $(<"$STATE/keys/vibed-api-key")" "$VIBED_URL/v1/audit?limit=200" |
  jq -r --arg r "run=$RUN " '[.events[] | select(.action == "job.create" and (.detail // "" | contains($r)))][0].actor')" "hived:$HIVE"
expect "the Run" "$(run_json acme "$RUN" | jq -r '.status.phase' | sed 's/^RUN_PHASE_//')" SUCCEEDED

step "routeD answers only a request with a Run token"
say "The Keeper's Model Gateway sent routeD a token with aud routed for this Run, not a provider key."
say "routeD checks it with the Keeper's public keys, read at startup (--run-token-keys-url)."
routed_log() { compose --profile identity logs --no-log-prefix routed-id 2>/dev/null; }
expect "routeD's decision for the Run's model call names the Run" \
  "$(routed_log | grep '"message":"decision"' | jq -r --arg r "$RUN" 'select(.fields.run == $r) | "\(.fields.colony)/\(.fields.run) → \(.fields.gateway_model)"' | head -1)" \
  "acme/$RUN → gpt-mini-us"
expect "the Run's answer" "$(run_json acme "$RUN" | jq -r '.status.result.output')" "(scripted answer from gpt-mini-us)"
chat() { # [bearer]: the HTTP status of one model call
  curl -sS -o /dev/null -w '%{http_code}' -X POST "$ROUTED_ID_URL/v1/chat/completions" -H 'content-type: application/json' \
    ${1:+-H "Authorization: Bearer $1"} -d '{"model":"auto","messages":[{"role":"user","content":"hi"}]}'
}
refused() { routed_log | grep '"forwarding request refused"' | tail -1 | jq -r '.fields.reason'; }
cmd "curl -X POST $ROUTED_ID_URL/v1/chat/completions   # no token"
expect "a call without a token" "$(chat)" 401
say "routeD: $(refused)"
say "The chapter signs two more tokens for the Run $RUN with the Keeper's key. Only the audience differs."
FOR_STEWARD=$(pymint sign /keys/keeper.key steward acme reader "$RUN")
FOR_ROUTED=$(pymint sign /keys/keeper.key routed acme reader "$RUN")
cmd "curl -X POST $ROUTED_ID_URL/v1/chat/completions -H 'Authorization: Bearer <token with aud steward>'"
expect "a call with a token for StewarD" "$(chat "$FOR_STEWARD")" 401
say "routeD: $(refused)"
expect "a call with a token for routeD" "$(chat "$FOR_ROUTED")" 200

step "StewarD gives the profile only to a token for StewarD"
say "StewarD runs in shared mode. People sign in with OIDC, here through a demo sign-in service that"
say "knows one person, Ada. A Run gets the profile of the person who bound its agent."
steward_id_fresh
JAR="$STATE/identity/ada.jar"
rm -f "$JAR"
sid() { curl -fsS -b "$JAR" -H 'content-type: application/json' "$@"; }
curl -fsS -o /dev/null -L -c "$JAR" -b "$JAR" "$STEWARD_ID_URL/v1/auth/login"
expect "signed in as" "$(sid "$STEWARD_ID_URL/v1/me" | jq -r '.user.name')" ada
sid -X POST "$STEWARD_ID_URL/v1/entries" \
  -d '{"scope":"user","category":"style","key":"tone","value":{"text":"Short reports. Lead with the numbers."}}' >/dev/null
cmd "POST /v1/agents/hived {\"agent_id\":\"reader\",\"hive\":\"$HIVE\",\"colony\":\"acme\",\"agent\":\"reader\"}"
expect "Ada binds the hiveD agent acme/reader" "$(sid -X POST "$STEWARD_ID_URL/v1/agents/hived" \
  -d "{\"agent_id\":\"reader\",\"hive\":\"$HIVE\",\"colony\":\"acme\",\"agent\":\"reader\"}" | jq -r '.origin')" hived
say "StewarD gets the two tokens from before."
resolve() { mcp_call "$STEWARD_ID_URL/mcp" resolve '{"purpose":"write a short report"}' "$1"; }
cmd "tools/call resolve   # Authorization: Bearer <token with aud steward>"
answer=$(resolve "$FOR_STEWARD")
expect "decision" "$(jq -r '.structuredContent.access.decision' <<<"$answer")" delivered
expect "delivered" "$(jq -r '[.structuredContent.entries[]? | "\(.category)/\(.key)"] | join(", ")' <<<"$answer")" style/tone
cmd "tools/call resolve   # Authorization: Bearer <token with aud routed>"
expect "decision" "$(jq -r '.structuredContent.access.decision' <<<"$(resolve "$FOR_ROUTED")")" denied

say ""
say "Not shown here: SPIFFE, a policy decision point and operators who sign in with OIDC."
say "The end-to-end test covers them: https://vibed.run/docs/development/auth-e2e"
ok "identity chapter done"

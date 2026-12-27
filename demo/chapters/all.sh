#!/usr/bin/env bash
# The connected story: one agent run through all five projects.
. "$(dirname "$0")/../lib.sh"
engine_up

banner "The whole stack · one agent run, five projects"
say "Acme's agent report-writer turns customer feedback into a published page. The model is scripted and"
say "the feedback is invented; the five projects are the released ones."
RUN="report-$(date +%H%M%S)"
curl -fsS -X DELETE "$MODEL_URL/_control/requests" >/dev/null
SINCE=$(date -u +%Y-%m-%dT%H:%M:%SZ)
steward_fresh

steward_profile
step "…and approves the agent report-writer"
KEY=$(steward_api -X POST "$STEWARD_URL/v1/agents" -d '{"agent_id":"report-writer"}' | jq -r '.key')
[[ "$KEY" != "" && "$KEY" != null ]] || die "StewarD issued no key"
ok "key issued; the salary note is restricted, so the agent will not get it"
say "The key goes to hiveD's Keeper, which sends it to StewarD for report-writer. The Cell never sees it."
(umask 077; printf '%s\n' "$KEY" >"$STATE/keys/steward-agent.key")
# The Keeper reads its tool credentials at startup.
quiet compose --profile all restart keeper
wait_url hiveD "$HIVED_URL/readyz"

step "The operator declares the agent and its Policy in hiveD, and starts a Run"
cmd "hived apply -f config/hived/acme.yaml"
hived apply -f /demo/acme.yaml >/dev/null
cmd "hived --colony acme run report-writer --name $RUN"
hived --colony acme run report-writer --name "$RUN" --input '{"prompt":"Write the weekly customer feedback report."}' >/dev/null

step "The agent reads the profile and the feedback. Then we kill its Cell"
kill_cell acme "$RUN" 2

step "A new Cell resumes from the checkpoint in mindD, and stops at the publish"
wait_phase acme "$RUN" WAITING_FOR_APPROVAL >/dev/null
expect "attempt" "$(run_json acme "$RUN" | jq -r '.status.attempt')" 2

step "routeD changed the model as soon as customer data was in the conversation"
models=$(curl -fsS "$MODEL_URL/_control/requests" | jq -r '[.[].model] | unique | join(", ")')
curl -fsS "$MODEL_URL/_control/requests" | jq -r 'to_entries[] | ["call \(.key + 1)", .value.model, (if .value.customer_data then "customer data in it" else "no customer data" end)] | @tsv' | table
expect "models used" "$models" "gpt-mini-us, mistral-medium-eu"
expect "US model calls with customer data" "$(curl -fsS "$MODEL_URL/_control/requests" | jq '[.[] | select(.model == "gpt-mini-us" and .customer_data)] | length')" 0

step "Publishing needs a person"
A=$(pending_approval acme "$RUN")
hived --colony acme get approvals -o json | jq -r --arg a "$A" '.[] | select(.name == $a) | "  \(.tool) wants to publish \"\(.arguments.name)\" with \(.arguments.files | keys | join(", "))"'
decide
if [[ -n "$REASON" ]]; then
  cmd "hived --colony acme approve $A --deny --reason \"$REASON\""
  hived --colony acme approve "$A" --deny --reason "$REASON" >/dev/null
  wait_phase acme "$RUN" SUCCEEDED >/dev/null
  ok "denied, and nothing was published: $(run_json acme "$RUN" | jq -r '.status.result.output')"
  exit 0
fi
cmd "hived --colony acme approve $A"
hived --colony acme approve "$A" >/dev/null
wait_phase acme "$RUN" SUCCEEDED >/dev/null
OUTPUT=$(run_json acme "$RUN" | jq -r '.status.result.output')
URL=$(grep -oE 'http://[a-z0-9.-]+:[0-9]+' <<<"$OUTPUT" || true)
[[ -n "$URL" ]] || die "the Run gave no URL: $OUTPUT"

step "vibeD serves the page, and it follows the user's profile"
page=""
for ((i = 0; i < 60; i++)); do
  page=$(app_get "$URL" 2>/dev/null || true); [[ "$page" == *"Customer feedback"* ]] && break; sleep 1
done
expect "a table, as the user prefers" "$(grep -c '<table>' <<<"$page")" 1
expect "customer names, addresses or accounts on it" "$(grep -ciE 'jane|yilmaz|dupont|smith|novak|example\.org|DE89' <<<"$page" || true)" 0
expect "the restricted salary note on it" "$(grep -ci salary <<<"$page" || true)" 0

step "One run, seen by every project"
{
  hived --colony acme events "$RUN" -o json | jq -r '[.ts[11:19], "hiveD", .type, (.payload | .tool // .subject // .reason // (if .attempt then "attempt \(.attempt)" else "" end) | tostring)] | @tsv'
  compose logs --no-log-prefix --since "$SINCE" routed 2>/dev/null | grep '"message":"decision"' |
    jq -r '[.timestamp[11:19], "routeD", .fields.outcome, "\(.fields.gateway_model)  data class: \(.fields.data_class | if . == "" then "none" else . end)"] | @tsv'
  steward_api "$STEWARD_URL/v1/ledger" | jq -r '.events[] | [.ts[11:19], "StewarD", .decision, "\(.agent_id) read \((.entries // []) | length) entries: \(.purpose)"] | @tsv'
} | sort -s -k1,1 | table
say "mindD kept the checkpoint: $(run_json acme "$RUN" | jq -r '.status.checkpoint')"

printf '\n  %sOpen the report:  %s%s\n' "$B$G" "$URL" "$N"
say "vibeD dashboard:  $VIBED_URL"
say "StewarD UI:       $STEWARD_URL/#login=$STEWARD_TOKEN"
ok "the whole story is done"

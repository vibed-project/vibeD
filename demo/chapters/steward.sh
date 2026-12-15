#!/usr/bin/env bash
# StewarD alone: the user decides what an agent learns about them.
. "$(dirname "$0")/../lib.sh"
engine_up

banner "StewarD · your profile, your rules, your ledger"
say "You play the user, over the REST API. The agent report-writer is an MCP client."
steward_fresh
MCP="$STEWARD_URL/mcp"
resolve() { mcp_call "$MCP" resolve '{"purpose":"write the weekly report"}' "${1:-}"; }
decision() { jq -r '.structuredContent.access.decision' <<<"$1"; }
delivered() { jq -r '[.structuredContent.entries[]? | "\(.category)/\(.key)"] | sort | join(", ")' <<<"$1"; }

steward_profile

step "An agent the user does not know gets nothing"
cmd "tools/call resolve {\"purpose\":\"write the weekly report\"}      # no key"
expect "decision" "$(decision "$(resolve)")" denied

step "The user gives report-writer a key, and lets it read style only"
KEY=$(steward_api -X POST "$STEWARD_URL/v1/agents" -d '{"agent_id":"report-writer"}' | jq -r '.key')
steward_api -X POST "$STEWARD_URL/v1/grants" -d '{"agent_id":"report-writer","categories":["style"],"scopes":["user","agent"],"include_restricted":false}' >/dev/null
answer=$(resolve "$KEY")
expect "decision" "$(decision "$answer")" delivered
expect "delivered" "$(delivered "$answer")" "boundary/customer-data, style/tone"
say "Boundaries always reach an approved agent. The preference was not granted, the salary note is restricted."

step "The agent may suggest a change; nothing changes until the user accepts"
id=$(jq -r '.structuredContent.entries[] | select(.key=="tone") | .id' <<<"$answer")
args=$(jq -nc --arg id "$id" '{kind:"update",target_entry_id:$id,target_version:1,reason:"You asked for risks three times.",
  entry:{scope:"user",category:"style",key:"tone",value:{text:"Short reports. Lead with the numbers, then one line on risks."}}}')
expect "the suggestion" "$(mcp_call "$MCP" propose_update "$args" "$KEY" | jq -r '.structuredContent.status')" pending
expect "the entry still says" "$(steward_api "$STEWARD_URL/v1/entries/$id" | jq -r '.value.text')" "Short reports. Lead with the numbers."

step "The user revokes the agent; its next read gets nothing"
steward_api -X POST "$STEWARD_URL/v1/agents/report-writer/revoke" >/dev/null
expect "decision" "$(decision "$(resolve "$KEY")")" denied

step "Every read is in the ledger, the refused ones too"
steward_api "$STEWARD_URL/v1/ledger" | jq -r '.events[] | [.seq, (if .agent_id == "" then "(unknown)" else .agent_id end), .decision, .purpose, "\((.entries // []) | length) entries", .hash[0:12]] | @tsv' | table
cmd "stewardd ledger verify"
expect "ledger" "$(compose exec -T steward stewardd ledger verify --db /data/steward/steward.db 2>/dev/null </dev/null | head -1 | tr -d '\r')" "OK: 3 records verified."

printf '\n  %sStewarD UI: %s/#login=%s%s\n' "$B" "$STEWARD_URL" "$STEWARD_TOKEN" "$N"
ok "StewarD chapter done"

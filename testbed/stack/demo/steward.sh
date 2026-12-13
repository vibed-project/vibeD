#!/usr/bin/env bash
# StewarD: the user's own profile, what each agent may read of it, and a
# hash-chained ledger of every read. The user acts through the REST API with
# the admin token; the agent ("report-writer") talks MCP over streamable
# HTTP with the client key the user issued, exactly like any MCP client.
# StewarD runs in local mode: one user, SQLite (see k8s/steward.yaml).
source "$(dirname "$0")/lib.sh"

banner "StewarD · the user's profile, consent and access ledger"
need_url StewarD "$STEWARD_URL" /readyz

DB=/data/steward/steward.db
AGENT=report-writer
stewardd() { k -n steward exec deploy/steward -- stewardd "$@"; }

# A fresh profile every run: the database is in an emptyDir, so a new pod
# starts empty. (Tilt moves the port-forward to the new pod.)
admin_token() { stewardd ui --db "$DB" --addr "${STEWARD_URL#http://}" 2>/dev/null | sed 's/.*#login=//'; }
TOKEN=$(admin_token)
[[ "$TOKEN" == stwa_* ]] || die "could not read StewarD's admin token"
api() { curl -fsS -H "Authorization: Bearer $TOKEN" -H 'content-type: application/json' "$@"; }
if [[ "$(api "$STEWARD_URL/v1/entries" | jq '.entries | length')" != 0 ]]; then
  say "${DIM}profile left over from an earlier run: restarting StewarD for a clean one${N}"
  k -n steward rollout restart deploy/steward >/dev/null
  k -n steward rollout status deploy/steward --timeout=120s >/dev/null
  sleep 3
  need_url StewarD "$STEWARD_URL" /readyz
  TOKEN=$(admin_token)
fi

out="$RESULTS/steward.tsv"
: >"$out"
record() { printf '%s\t%s\t%s\n' "$1" "$2" "$3" >>"$out"; }

# ---- MCP over streamable HTTP, with curl -----------------------------------
# mcp_session [key] starts a session (initialize + initialized); mcp_call
# calls a tool in it and prints the JSON-RPC result.
MCP_H=(-H 'content-type: application/json' -H 'accept: application/json, text/event-stream' -H 'Mcp-Protocol-Version: 2025-06-18')
mcp_session() {
  MCP_AUTH=(-H "X-Steward-Agent: $AGENT")
  [[ -n "${1:-}" ]] && MCP_AUTH+=(-H "Authorization: Bearer $1")
  local hdrs
  hdrs=$(curl -fsS -D - -o /dev/null "${MCP_H[@]}" "${MCP_AUTH[@]}" \
    -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"stack-demo","version":"1"}}}' \
    "$STEWARD_URL/mcp")
  MCP_SID=$(awk 'tolower($1)=="mcp-session-id:"{print $2}' <<<"$hdrs" | tr -d '\r')
  [[ -n "$MCP_SID" ]] || die "MCP initialize failed"
  curl -fsS -o /dev/null "${MCP_H[@]}" "${MCP_AUTH[@]}" -H "Mcp-Session-Id: $MCP_SID" \
    -d '{"jsonrpc":"2.0","method":"notifications/initialized"}' "$STEWARD_URL/mcp"
}
mcp_call() { # tool arguments-json
  local body
  body=$(jq -nc --arg n "$1" --argjson a "$2" '{jsonrpc:"2.0",id:2,method:"tools/call",params:{name:$n,arguments:$a}}')
  curl -fsS "${MCP_H[@]}" "${MCP_AUTH[@]}" -H "Mcp-Session-Id: $MCP_SID" -d "$body" "$STEWARD_URL/mcp" \
    | sed -n 's/^data: //p' | jq -c '.result'
}

# ---- 1. the user's profile ---------------------------------------------------
step "The user writes their profile (REST API, admin token)"
entry() { # category key text [sensitivity]
  local body
  body=$(jq -nc --arg c "$1" --arg k "$2" --arg t "$3" --arg s "${4:-normal}" \
    '{scope:"user",category:$c,key:$k,value:{text:$t},sensitivity:$s}')
  api -X POST "$STEWARD_URL/v1/entries" -d "$body" | jq -r '.id'
}
cmd "curl -X POST $STEWARD_URL/v1/entries -d '{\"scope\":\"user\",\"category\":\"boundary\",…}'   # five times"
BOUNDARY=$(entry boundary data-residency "Customer data never leaves the EU.")
TONE=$(entry style tone "Short reports. Lead with the numbers.")
entry context team "I run finance reporting for Acme." >/dev/null
entry context salary "My salary review is in March." restricted >/dev/null
entry preference charts "Prefer tables over charts." >/dev/null
api "$STEWARD_URL/v1/entries" | jq -r '.entries[] | "  \(.category)\t\(.key)\t\(.sensitivity)\t\(.value.text)"' | column -t -s $'\t'

# ---- 2. an agent without a key -----------------------------------------------
step "Agent '$AGENT' calls resolve over MCP before the user set it up"
cmd "POST $STEWARD_URL/mcp  tools/call resolve {\"purpose\":\"write the Q3 report\"}   # no key"
mcp_session ""
res=$(mcp_call resolve '{"purpose":"write the Q3 report"}')
dec=$(jq -r '.structuredContent.access.decision' <<<"$res")
msg=$(jq -r '.structuredContent.access.message' <<<"$res")
ok "decision=$dec: $msg"
record "$AGENT resolves without a key" "$dec" "$msg"

# ---- 3. key and a narrow grant -----------------------------------------------
step "The user issues a key for '$AGENT' and narrows what it may read"
cmd "curl -X POST $STEWARD_URL/v1/agents -d '{\"agent_id\":\"$AGENT\"}'"
issued=$(api -X POST "$STEWARD_URL/v1/agents" -d "{\"agent_id\":\"$AGENT\"}")
KEY=$(jq -r '.key' <<<"$issued")
say "key ${KEY:0:12}… (shown once), fingerprint $(jq -r '.client_key.fingerprint' <<<"$issued"), status $(jq -r '.client_key.status' <<<"$issued")"
grant='{"agent_id":"'$AGENT'","categories":["style","context"],"scopes":["user","agent"],"include_restricted":false}'
cmd "curl -X POST $STEWARD_URL/v1/grants -d '$grant'"
g=$(api -X POST "$STEWARD_URL/v1/grants" -d "$grant")
ok "grant $(jq -r '.id' <<<"$g"): categories $(jq -r '.categories | join(",")' <<<"$g"), scopes $(jq -r '.scopes | join(",")' <<<"$g"), restricted $(jq -r '.include_restricted' <<<"$g")"
say "${DIM}boundary is always included. This grant replaces the default one (all categories) that came with the key.${N}"

# ---- 4. the agent reads its profile -------------------------------------------
step "The agent resolves again, now with its key"
cmd "POST $STEWARD_URL/mcp  Authorization: Bearer stwd_…  tools/call resolve {\"purpose\":\"write the Q3 report\"}"
mcp_session "$KEY"
res=$(mcp_call resolve '{"purpose":"write the Q3 report"}')
dec=$(jq -r '.structuredContent.access.decision' <<<"$res")
got=$(jq -r '[.structuredContent.entries[] | "\(.category)/\(.key)"] | join(", ")' <<<"$res")
ok "decision=$dec, identity verified=$(jq -r '.structuredContent.identity_verified' <<<"$res")"
jq -r '.content[0].text' <<<"$res" | sed '/^$/d; s/^/  │ /'
say "Not delivered: preference/charts (category not granted), context/salary (restricted)."
record "$AGENT resolves with its key" "$dec" "got: $got; withheld: preference/charts (not granted), context/salary (restricted)"
TONE_V=$(jq -r --arg id "$TONE" '.structuredContent.entries[] | select(.id==$id) | .version' <<<"$res")

# ---- 5. asking for more, suggesting a change -----------------------------------
step "The agent asks to read preferences too"
cmd "tools/call request_access {\"categories\":[\"preference\"],…}"
res=$(mcp_call request_access '{"categories":["preference"],"reason":"To format the report the way you like it."}')
ok "request $(jq -r '.structuredContent.status' <<<"$res"): $(jq -r '.structuredContent.message' <<<"$res")"
record "$AGENT asks for preference" "$(jq -r '.structuredContent.status' <<<"$res")" "waits for the user; grants nothing by itself"

step "The agent suggests a change to the user's style entry"
cmd "tools/call propose_update {\"kind\":\"update\",\"target_entry_id\":\"$TONE\",…}"
args=$(jq -nc --arg id "$TONE" --argjson v "${TONE_V:-1}" '{kind:"update",target_entry_id:$id,target_version:$v,
  entry:{scope:"user",category:"style",key:"tone",value:{text:"Short reports. Lead with the numbers, then one line on risks."}},
  reason:"You asked for a risks line in the last three reports."}')
res=$(mcp_call propose_update "$args")
ok "suggestion $(jq -r '.structuredContent.status' <<<"$res"): $(jq -r '.structuredContent.message' <<<"$res")"
cmd "curl $STEWARD_URL/v1/proposals?status=pending"
api "$STEWARD_URL/v1/proposals?status=pending" | jq -r '.proposals[] | "  \(.status): \(.agent_id) wants to \(.kind) \(.draft.category)/\(.draft.key) to \"\(.draft.value.text)\"\n  reason: \(.reason)"'
say "The entry itself is unchanged: version $(api "$STEWARD_URL/v1/entries/$TONE" | jq -r '.version'), \"$(api "$STEWARD_URL/v1/entries/$TONE" | jq -r '.value.text')\""
record "$AGENT suggests a style change" "pending" "entry unchanged until the user approves"

# ---- 6. revoke -----------------------------------------------------------------
step "The user revokes the agent; its next read gets nothing"
cmd "curl -X POST $STEWARD_URL/v1/agents/$AGENT/revoke"
api -X POST "$STEWARD_URL/v1/agents/$AGENT/revoke" >/dev/null
res=$(mcp_call resolve '{"purpose":"write the Q4 report"}')
dec=$(jq -r '.structuredContent.access.decision' <<<"$res")
msg=$(jq -r '.structuredContent.access.message' <<<"$res")
ok "decision=$dec: $msg"
record "$AGENT resolves after revoke" "$dec" "$msg"

# ---- 7. the ledger -------------------------------------------------------------
step "Who read what: the ledger"
cmd "curl $STEWARD_URL/v1/ledger"
names=$(api "$STEWARD_URL/v1/entries" | jq -c '[.entries[] | {key: .id, value: "\(.category)/\(.key)"}] | from_entries')
ledger=$(api "$STEWARD_URL/v1/ledger" | jq -r --argjson n "$names" '.events[] |
  [(.seq|tostring), (.kind // "read"), .agent_id, (.decision // "-"), (.purpose // "-"),
   ((.entries // []) | map($n[.id] // .id) | join(", ") | if .=="" then "-" else . end),
   (.hash[0:12] + "…")] | @tsv')
{ printf 'SEQ\tKIND\tAGENT\tDECISION\tPURPOSE\tDELIVERED\tHASH\n'; printf '%s\n' "$ledger"; } | column -t -s $'\t' | sed 's/^/  /' | tee "$RESULTS/steward-ledger.txt"
cmd "stewardd ledger verify"
v=$(stewardd ledger verify --db "$DB" 2>&1) || { printf '%s\n' "$v"; die "ledger verify failed"; }
printf '%s\n' "$v" | sed 's/^/  /'
record "stewardd ledger verify" "ok" "$(head -1 <<<"$v")"
cmd "stewardd agents list"
stewardd agents list --db "$DB" | sed 's/^/  /'

printf '\n  %s➜ StewarD UI: %s/#login=%s%s\n' "$B$G" "$STEWARD_URL" "$TOKEN" "$N"
say "${DIM}The link holds the dev admin token. Agents, Who read what and Suggestions show the same data.${N}"
ok "StewarD demo done"

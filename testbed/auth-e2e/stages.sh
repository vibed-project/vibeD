# shellcheck shell=bash
# Stages of the auth e2e; sourced by auth.sh. Each stage prints its checks;
# a failed check is recorded and the run goes on, so one run shows every result.

SNIFF_IMAGE=${SNIFF_IMAGE:-docker.io/nicolaka/netshoot:v0.17}

# Captures traffic in a container's network namespace, to read the tokens that
# really travelled. tshark decodes HTTP/2 (gRPC) headers.
sniff_start() { # container filter
  "$ENGINE" rm -f e2e-sniff >/dev/null 2>&1 || true
  "$ENGINE" run -d --name e2e-sniff --net "container:$1" --cap-add NET_RAW --cap-add NET_ADMIN \
    "$SNIFF_IMAGE" sleep 900 >/dev/null
  "$ENGINE" exec -d e2e-sniff tcpdump -i any -s 0 -U -w /tmp/c.pcap "$2"
  sleep 2
}
sniff_tokens() { # [http2 port] -> unique v4.public tokens seen
  local h2=${1:-}
  "$ENGINE" exec e2e-sniff sh -c "pkill tcpdump; sleep 1
    { tcpdump -r /tmp/c.pcap -A 2>/dev/null
      [ -n '$h2' ] && tshark -r /tmp/c.pcap -d tcp.port==$h2,http2 -T fields -e http2.header.value 2>/dev/null | tr , '\n'
    } | grep -aoE 'v4\.public\.[A-Za-z0-9_-]+(\.[A-Za-z0-9_-]+)?' | sort -u"
  "$ENGINE" rm -f e2e-sniff >/dev/null 2>&1 || true
}
pick() { # tokens-file jq-filter-on-claims -> first token whose claims match
  local t
  while read -r t; do
    [[ -n "$t" ]] || continue
    if claims "$t" | jq -e "$2" >/dev/null 2>&1; then echo "$t"; return 0; fi
  done <"$1"
  return 1
}
tool_result() { # run-output tool-name -> that tool's result text
  jq -r --arg t "$2" '.[$t] // empty' <<<"$1"
}

# ---------------------------------------------------------------- stage 1 --
stage_setup() {
  step "Setup: the hive, two StewarD users, and Ada's binding of the agent"
  TOKEN=$(operator_token e2e-admin --all-colonies)
  ADMIN=$TOKEN
  check "operator tokens carry aud hived" "$(claims "$TOKEN")" '"aud":"hived"'
  refute "manifests apply" "$(hived apply -f /m/acme.yaml 2>&1)" "Error"
  steward_login ada
  steward_login bob
  check "Ada signs in to StewarD through OIDC" "$(steward ada https://steward:7474/v1/me)" '"name":"ada"'
  steward ada -X POST https://steward:7474/v1/entries \
    -d '{"scope":"user","category":"style","key":"tone","value":{"text":"ADA-STYLE: short reports, numbers first."}}' >/dev/null
  steward bob -X POST https://steward:7474/v1/entries \
    -d '{"scope":"user","category":"style","key":"tone","value":{"text":"BOB-STYLE: long reports."}}' >/dev/null
  local bind='{"agent_id":"reader","hive":"e2e","colony":"acme","agent":"reader"}'
  check "Ada binds the hiveD agent acme/reader" \
    "$(steward ada -X POST https://steward:7474/v1/agents/hived -d "$bind")" '"origin":"hived"'
  check "Bob cannot bind an agent Ada holds" \
    "$(steward bob -X POST https://steward:7474/v1/agents/hived -d "$bind" -w ' %{http_code}')" "409"
}

stage_default() {
  step "Ada starts a Run with her OIDC sign-in"
  local ada out obo seen tooltok
  ada=$(idp_token ada hived)
  TOKEN=$ada
  js -X DELETE http://tool:9000/_control/seen >/dev/null
  js -X DELETE http://model:4000/_control/requests >/dev/null
  sniff_start vibed-auth-mindd "tcp port 7777"
  hived --colony acme run reader --name ada-1-$SFX >/dev/null
  check "the Run finishes" "$(wait_run acme ada-1-$SFX)" "SUCCEEDED"
  sniff_tokens 7777 >"$ST/mind-tokens.txt"
  obo=$(hived --colony acme get runs ada-1-$SFX -o json | jq -c .status.onBehalfOf)
  check "the Run acts on behalf of Ada, from her sign-in" "$obo" '"subject":"ada-0001"'
  check "  with her issuer" "$obo" '"issuer":"https://idp:8443"'
  check "RunScheduled records on_behalf_of" "$(hived --colony acme events ada-1-$SFX -o json 2>/dev/null | jq -sc '[.[] | select(.type=="RunScheduled") | .payload]')" '"on_behalf_of":"ada-0001","on_behalf_of_iss":"https://idp:8443"'
  out=$(hived --colony acme get runs ada-1-$SFX -o json | jq -r .status.result.output)

  step "StewarD: the Tool Broker sends a Run token with aud steward; no proxy"
  check "StewarD delivers Ada's profile" "$(tool_result "$out" steward__resolve)" "ADA-STYLE"
  refute "  and not Bob's" "$(tool_result "$out" steward__resolve)" "BOB-STYLE"
  check "  verified as the agent reader, and recorded" "$(tool_result "$out" steward__resolve)" "identity verified, decision delivered"

  step "Tool credentials: one audience per tool"
  check "the feedback tool verifies a Run token for tool:acme/feedback" "$(tool_result "$out" feedback__whoami)" '\"aud\": \"tool:acme/feedback\"'
  check "  that names the Run, its Colony and Ada" "$(tool_result "$out" feedback__whoami)" '\"onBehalfOf\": \"ada-0001\"'
  check "  and the tool serves the call" "$(tool_result "$out" feedback__list_feedback)" "Invoices"
  check "the same server under another Tool name refuses that Tool's token" "$(tool_result "$out" mislabeled__whoami)" "refused: audience 'tool:acme/mislabeled'"
  check "a Tool without a credential gets nothing" "$(tool_result "$out" nocred__whoami)" "no credential"
  seen=$(js http://tool:9000/_control/seen)
  tooltok=$(jq -r '[.[] | select(.path=="/mcp/acme/feedback" and .verdict=="ok")][0].token' <<<"$seen")
  echo "$tooltok" >"$ST/tool-token.txt"
  local c; c=$(claims "$tooltok")
  local life; life=$(jq -r '((.exp|fromdateiso8601) - (.iat|fromdateiso8601))' <<<"$c")
  if (( life <= 300 )); then pass "tool tokens live ${life}s (at most 5 minutes)"; else fail "tool tokens live at most 5 minutes" "$life s"; fi

  step "routeD: the Model Gateway sends a Run token; the provider key stays in routeD"
  local reqs; reqs=$(js http://model:4000/_control/requests)
  check "the model was called" "$(jq length <<<"$reqs")" ""
  if [[ "$(jq '[.[] | select(.run_token_seen)] | length' <<<"$reqs")" == 0 ]]; then pass "no Run token reached the model"; else fail "no Run token reached the model" "$reqs"; fi
  check "routeD sent its own upstream key" "$(jq -r '.[0].authorization' <<<"$reqs")" "Bearer $(cat "$ST/keys/upstream.key")"
  check "routeD's decisions name the Run" "$(dc logs routed 2>/dev/null | grep '"routed.decision"' | tail -1)" '"colony":"acme"'

  step "mindD: the Run's token is confined to its own keys"
  local mt own other
  mt=$(pick "$ST/mind-tokens.txt" '.aud=="mindd"') || true
  check "the Cell's mindD token carries aud mindd and key_prefixes" "$(claims "${mt:-none}" 2>/dev/null)" '"key_prefixes"'
  own=$(hived --colony acme get runs ada-1-$SFX -o json | jq -r .status.checkpoint | sed 's/@.*//')
  TOKEN=$ADMIN
  hived --colony acme run reader --name other-1-$SFX >/dev/null; wait_run acme other-1-$SFX >/dev/null
  other=$(hived --colony acme get runs other-1-$SFX -o json | jq -r .status.checkpoint | sed 's/@.*//')
  local get='{"namespace":"hived-state","key":"%s"}'
  check "  it reads its own checkpoint" "$(js -X POST https://mindd:8443/mindd.kv.v1.KV/Get -H "x-mindd-capability: Bearer $mt" -d "$(printf "$get" "$own")")" '"found":true'
  check "  not another Run's" "$(js -X POST https://mindd:8443/mindd.kv.v1.KV/Get -H "x-mindd-capability: Bearer $mt" -d "$(printf "$get" "$other")" -w ' %{http_code}')" "not in capability scope"
  check "  and cannot overwrite it" "$(js -X POST https://mindd:8443/mindd.kv.v1.KV/Put -H "x-mindd-capability: Bearer $mt" -d "{\"namespace\":\"hived-state\",\"key\":\"$other\",\"value\":\"aGFjaw==\"}" -w ' %{http_code}')" " 403"
}

stage_people() {
  step "Whose profile: onBehalfOf against StewarD's binding"
  local out
  TOKEN=$(idp_token bob hived)
  hived --colony acme run reader --name bob-1-$SFX >/dev/null
  check "Bob's Run finishes" "$(wait_run acme bob-1-$SFX)" "SUCCEEDED"
  out=$(hived --colony acme get runs bob-1-$SFX -o json | jq -r .status.result.output)
  check "StewarD refuses a Run on behalf of Bob for an agent Ada bound" "$(tool_result "$out" steward__resolve)" "denied"
  refute "  and delivers nothing of Ada's" "$(tool_result "$out" steward__resolve)" "ADA-STYLE"
  refute "  nor of Bob's" "$(tool_result "$out" steward__resolve)" "BOB-STYLE"

  TOKEN=$ADMIN
  hived --colony acme run reader --name op-1-$SFX >/dev/null; wait_run acme op-1-$SFX >/dev/null
  out=$(hived --colony acme get runs op-1-$SFX -o json)
  check "a Run an operator token starts acts for nobody" "$(jq -c '.status.onBehalfOf // "none"' <<<"$out")" "none"
  check "  and StewarD delivers under the binding alone" "$(tool_result "$(jq -r .status.result.output <<<"$out")" steward__resolve)" "ADA-STYLE"

  step "Agent.spec.onBehalfOf: who may set it"
  TOKEN=$(idp_token ada hived)
  check "Ada may not make the agent act for Bob" \
    "$(agent_obo https://idp:8443 bob-0002 2>&1)" "permission_denied"
  TOKEN=$ADMIN
  agent_obo https://idp:8443 bob-0002 >/dev/null 2>&1 || true
  hived --colony acme run reader --name obo-bob-$SFX >/dev/null; wait_run acme obo-bob-$SFX >/dev/null
  check "a hive-wide operator may, and StewarD then refuses the read" \
    "$(tool_result "$(run_output acme obo-bob-$SFX)" steward__resolve)" "denied"
  agent_obo https://idp:8443 ada-0001 >/dev/null 2>&1 || true
  hived --colony acme run reader --name obo-ada-$SFX >/dev/null; wait_run acme obo-ada-$SFX >/dev/null
  check "with onBehalfOf Ada, StewarD delivers Ada's profile" \
    "$(tool_result "$(run_output acme obo-ada-$SFX)" steward__resolve)" "ADA-STYLE"

  step "Operators sign in with OIDC; the Colony comes from a claim"
  TOKEN=$(idp_token eve hived)
  check "Eve, whose claim names another Colony, cannot read acme" \
    "$(hived --colony acme get agents 2>&1)" "ermission"
  TOKEN=$(idp_token ada hived)
  check "Ada, whose claim names acme, can" "$(hived --colony acme get agents 2>&1)" "reader"
  TOKEN=$(idp_token ada steward)
  check "an ID token for another client is refused" "$(hived --colony acme get agents 2>&1)" "nauthenticated"
}

# Agent.spec.onBehalfOf: re-applies the Agent with the given person.
agent_obo() {
  cat >"$HERE/manifests/.agent-obo.yaml" <<EOF
apiVersion: hived/v1alpha1
kind: Agent
metadata: { name: reader, colony: acme }
spec:
  description: calls one tool of every kind and reports what each said
  onBehalfOf: { issuer: "$1", subject: "$2" }
EOF
  hived apply -f /m/.agent-obo.yaml
}

stage_audience() {
  step "A token for one service is refused by every other"
  local tool routed_tok r
  tool=$(cat "$ST/tool-token.txt")
  # A real Model Gateway token (aud routed), captured at the Keeper.
  TOKEN=$ADMIN
  sniff_start vibed-auth-keeper "tcp port 8080"
  hived --colony acme run reader --name sniff-routed-$SFX >/dev/null; wait_run acme sniff-routed-$SFX >/dev/null
  sniff_tokens >"$ST/keeper-tokens.txt"
  routed_tok=$(pick "$ST/keeper-tokens.txt" '.aud=="routed"') || true
  check "captured a real Model Gateway token" "$(claims "${routed_tok:-none}" 2>/dev/null)" '"aud":"routed"'

  local chat='{"model":"auto","messages":[{"role":"user","content":"hi"}]}'
  r=$(js -X POST http://routed:8080/v1/chat/completions -H "Authorization: Bearer $tool" -H 'Content-Type: application/json' -d "$chat" -w ' %{http_code}')
  check "routeD refuses a tool's token" "$r" "not for this service"
  r=$(js -X POST http://routed:8080/v1/chat/completions -H 'Content-Type: application/json' -d "$chat" -w ' %{http_code}')
  check "routeD refuses a call without a token" "$r" "401"
  r=$(js -X POST http://routed:8080/v1/chat/completions -H "Authorization: Bearer $routed_tok" -H 'Content-Type: application/json' -H 'x-routed-dry-run: true' -d "$chat" -w ' %{http_code}')
  check "routeD accepts the Model Gateway's token" "$r" " 200"
  r=$(mcp_resolve "$routed_tok")
  check "StewarD refuses routeD's token" "$r" "denied"
  r=$(mcp_resolve "$tool")
  check "StewarD refuses a tool's token" "$r" "denied"
  TOKEN=$routed_tok
  check "the Keeper refuses routeD's token" "$(hived get colonies 2>&1)" "nauthenticated"
  r=$(js -X POST http://tool:9000/mcp/acme/feedback -H "Authorization: Bearer $routed_tok" -d '{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"whoami"}}')
  check "a tool server refuses routeD's token" "$r" "refused: audience"
  local mt; mt=$(pick "$ST/mind-tokens.txt" '.aud=="mindd"') || true
  r=$(js -X POST http://routed:8080/v1/chat/completions -H "Authorization: Bearer $mt" -H 'Content-Type: application/json' -d "$chat" -w ' %{http_code}')
  check "routeD refuses a mindD token" "$r" "401"

  step "Tokens the test signs itself: wrong key, wrong hive, expired, no aud, aud as a list"
  local base='{"iss":"hived-keeper","use":"run","hive":"e2e","colony":"acme","agent":"reader","agentVersion":"v1","run":"forged","attempt":1}'
  forged() { mint sign "/keys/$1.key" "$(jq -c ". + $2" <<<"$base")" "${@:3}"; }
  local t
  t=$(forged rogue '{"aud":"routed"}');                    check "routeD: unknown key" "$(routed_call "$t")" "unknown key"
  t=$(forged keeper '{"aud":"routed","hive":"other"}');      check "routeD: another hive" "$(routed_call "$t")" "another hive"
  t=$(forged keeper '{"aud":"routed"}' --age 4000 --ttl 600); check "routeD: expired" "$(routed_call "$t")" "expired"
  t=$(forged keeper '{}');                                   check "routeD: no aud" "$(routed_call "$t")" "not for this service"
  t=$(forged keeper '{"aud":"routed","use":"operator"}');    check "routeD: an operator token" "$(routed_call "$t")" "not a run token"
  t=$(forged keeper '{"aud":"routed","onBehalfOf":"ada-0001"}'); check "routeD: onBehalfOf without its issuer" "$(routed_call "$t")" "401"
  t=$(forged keeper '{"aud":"routed"}');                     check "routeD: a well-formed token signed by the Keeper's key passes" "$(routed_call "$t")" " 200"
  t=$(forged keeper '{"aud":["steward"]}');                  check "StewarD: aud as a list" "$(mcp_resolve "$t")" "denied"
  t=$(forged keeper '{"aud":"steward"}');                    check "StewarD: the right aud without onBehalfOf uses the binding" "$(mcp_resolve "$t")" "ADA-STYLE"
  t=$(forged keeper '{"aud":"steward","onBehalfOf":"bob-0002","onBehalfOfIss":"https://idp:8443"}')
  check "StewarD: onBehalfOf another user" "$(mcp_resolve "$t")" "denied"
  t=$(forged keeper '{"aud":"steward","onBehalfOf":"ada-0001","onBehalfOfIss":"https://evil.example"}')
  check "StewarD: the right subject at another issuer" "$(mcp_resolve "$t")" "denied"
  t=$(forged otherhive '{"aud":"steward"}');                 check "StewarD: a hive it does not trust" "$(mcp_resolve "$t")" "denied"
  t=$(mint sign /keys/mind.key '{"iss":"mindd","aud":"routed","sub":"reader","tenant":"acme","namespaces":["kv/hived-state"],"ops":["kv.get"]}')
  check "mindD: a token for another audience" "$(js -X POST https://mindd:8443/mindd.kv.v1.KV/Get -H "x-mindd-capability: Bearer $t" -d '{"namespace":"hived-state","key":"x"}')" "invalid token"
  t=$(mint sign /keys/keeper.key '{"iss":"hived-keeper","aud":"steward","use":"operator","hive":"e2e","sub":"x","allColonies":true}')
  TOKEN=$t
  check "Keeper: an operator token for another audience" "$(hived get colonies 2>&1)" "nauthenticated"
}
routed_real() { # without dry-run: the real answer, nothing reaches the model when blocked
  js -X POST http://routed:8080/v1/chat/completions -H "Authorization: Bearer $1" -H 'Content-Type: application/json' \
    -d '{"model":"auto","messages":[{"role":"user","content":"hi"}]}' -w ' %{http_code}'
}
routed_call() {
  js -X POST http://routed:8080/v1/chat/completions -H "Authorization: Bearer $1" -H 'Content-Type: application/json' \
    -H 'x-routed-dry-run: true' -d '{"model":"auto","messages":[{"role":"user","content":"hi"}]}' -w ' %{http_code}'
}
mcp_resolve() { # bearer [curl options...] -> StewarD resolve result; MCP_URL picks the listener
  local u=${MCP_URL:-https://steward:7474/mcp} t=$1; shift
  local h=(-H "Authorization: Bearer $t" -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' "$@")
  cx curl -sS -D /tmp/mcp.h -o /dev/null "$u" "${h[@]}" \
    -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"e2e","version":"1"}}}' 2>&1
  local sid; sid=$(cx sh -c "grep -i '^mcp-session-id' /tmp/mcp.h 2>/dev/null | cut -d' ' -f2 | tr -d '\r'")
  cx curl -sS "$u" "${h[@]}" ${sid:+-H "Mcp-Session-Id: $sid"} \
    -d '{"jsonrpc":"2.0","method":"notifications/initialized"}' >/dev/null 2>&1
  cx curl -sS "$u" "${h[@]}" ${sid:+-H "Mcp-Session-Id: $sid"} \
    -d '{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"resolve","arguments":{"purpose":"e2e"}}}' 2>&1
}

stage_secrets() {
  step "No credential where an agent could take it"
  local cells leaks=0 c
  cells=$("$ENGINE" ps -aq --filter label=hived.hive=e2e)
  for c in $cells; do
    # The bootstrap token is meant to be there (hiveD ADR-0002); anything else is a leak.
    if "$ENGINE" inspect "$c" | grep -v '"HIVED_BOOTSTRAP_TOKEN=' | grep -qE 'v4\.public\.|upstream-provider-key|BEGIN .*PRIVATE'; then leaks=$((leaks + 1)); fi
  done
  info "$(wc -w <<<"$cells") Cells inspected"
  if (( leaks == 0 )); then pass "no Run token, provider key or private key in any Cell's spec or environment"; else fail "no credential in a Cell's spec" "$leaks Cells"; fi
  # The one credential a Cell holds: a bootstrap token, good for one Bootstrap.
  TOKEN=$ADMIN
  hived --colony acme run reader --name boot-1-$SFX >/dev/null; wait_run acme boot-1-$SFX >/dev/null
  local cell bt
  cell=$(hived --colony acme get runs boot-1-$SFX -o json | jq -r .status.cellRef)
  bt=$("$ENGINE" inspect "$cell" | jq -r '.[0].Config.Env[]' | sed -n 's/^HIVED_BOOTSTRAP_TOKEN=//p')
  check "a Cell's bootstrap token is for the Keeper only, use bootstrap" "$(claims "$bt" | jq -c '{use,aud}')" '{"use":"bootstrap","aud":"hived"}'
  check "  and lives at most 15 minutes" "$(claims "$bt" | jq -r '((.exp|fromdateiso8601)-(.iat|fromdateiso8601)) <= 900')" "true"
  check "  replayed after the Cell started, Bootstrap refuses it" \
    "$(js -X POST http://keeper:8080/hived.v1alpha1.DroneService/Bootstrap -H "Authorization: Bearer $bt" -H 'Content-Type: application/json' -d "{\"colony\":\"acme\",\"run\":\"boot-1-$SFX\",\"attempt\":1}")" "already bootstrapped"
  check "  and it cannot call anything else" \
    "$(js -X POST http://keeper:8080/hived.v1alpha1.ColonyService/List -H "Authorization: Bearer $bt" -H 'Content-Type: application/json' -d '{}' -w ' %{http_code}')" " 403"
  TOKEN=$ADMIN
  check "no token in the Run's events" "$(hived --colony acme events ada-1-$SFX -o json 2>/dev/null | grep -c 'v4.public' || true)" "0"
  check "no token in the Run's Cell output" "$(hived --colony acme logs ada-1-$SFX 2>/dev/null | grep -c 'v4.public' || true)" "0"
  check "no token in the Keeper's log" "$(dc logs keeper 2>/dev/null | grep -c 'v4.public' || true)" "0"
  check "no token in routeD's log" "$(dc logs routed 2>/dev/null | grep -c 'v4.public' || true)" "0"
  check "no token in StewarD's log" "$(dc logs steward 2>/dev/null | grep -c 'v4.public' || true)" "0"
}

stage_mindd() {
  step "mindD: TLS on the HTTP gateway, and tenant isolation checked at startup"
  check "the gateway answers over TLS (401 without a token)" "$(js -o /dev/null -w '%{http_code}' -X POST https://mindd:8443/mindd.kv.v1.KV/Get -d '{}')" "401"
  check "and not over plain HTTP" "$(js -o /dev/null -w '%{http_code}' http://mindd:8443/healthz 2>&1 || true)" "400"
  local cfg="$ST/cfg/mindd-shared.yaml" out
  sed -e 's/^tenant_isolation: true/tenant_isolation: false/' \
      -e "s|^  audience: mindd|  audience: mindd\n  issuers:\n    - { name: hived-keeper, paseto: { public_key_hexes: [\"$(cat "$ST/keys/keeper.pub")\"] }, tenants: [\"colony-*\"], max_ttl: 1h, audience: mindd }|" \
      "$ST/cfg/mindd.yaml" >"$cfg"
  out=$("$ENGINE" run -d --network "$NET" -v "$cfg:/etc/mindd/config.yaml:ro,z" -v "$ST/certs:/certs:ro,z" \
    -e MINDD_PG_DSN=postgres://e2e:e2e@postgres:5432/mindd?sslmode=disable "$MINDD_IMAGE")
  sleep 5; local logs; logs=$("$ENGINE" logs "$out" 2>&1); "$ENGINE" rm -f "$out" >/dev/null
  check "a config that lets one issuer assert many tenants warns" "$logs" "tenant_isolation is off but"
  echo "tenant_isolation_required: true" >>"$cfg"
  logs=$("$ENGINE" run --rm --network "$NET" -v "$cfg:/etc/mindd/config.yaml:ro,z" -v "$ST/certs:/certs:ro,z" \
    -e MINDD_PG_DSN=postgres://e2e:e2e@postgres:5432/mindd?sslmode=disable "$MINDD_IMAGE" 2>&1 || true)
  check "with tenant_isolation_required it refuses to start" "$logs" "tenants would share one store"
}

run_stages() {
  local stages=("$@")
  [[ ${#stages[@]} -gt 0 ]] || stages=(setup default people approval audience secrets mindd pdp vibed spiffe)
  ADMIN=$(operator_token e2e-admin --all-colonies)
  SFX=${SFX:-$(date +%H%M%S)}
  for s in "${stages[@]}"; do "stage_$s"; done
  printf '\n%s%d passed, %d failed%s\n' "$B" "$PASS" "${#FAILED[@]}" "$N"
  for f in "${FAILED[@]}"; do printf '  %s✗ %s%s\n' "$R" "$f" "$N"; done
  [[ ${#FAILED[@]} -eq 0 ]]
}

# ---------------------------------------------------------------- stage 2 --
pdp() { js -X POST https://pdp:8443/_control/rules -H 'Content-Type: application/json' -d "$1" >/dev/null; }
pdp_log() { js https://pdp:8443/_control/log; }

stage_pdp() {
  step "A central PDP: hiveD, routeD and StewarD ask it"
  { cat "$ST/cfg/steward.yaml"; printf 'pdp:\n  url: https://pdp:8443\n  timeout: 1s\n'; } >"$ST/cfg/steward-pdp.yaml"
  COMPOSE_FILES=(-f compose.yaml -f compose.pdp.yaml)
  pdp '{"mode":"allow","rules":[],"clear_log":true}'
  dc up -d keeper steward >/dev/null 2>&1
  for _ in $(seq 60); do cx curl -fsS http://keeper:8080/readyz >/dev/null 2>&1 && break; sleep 1; done
  dc up -d --force-recreate routed >/dev/null 2>&1
  for _ in $(seq 30); do cx curl -fsS http://routed:8080/healthz >/dev/null 2>&1 && break; sleep 1; done
  sleep 2
  check "StewarD says the PDP is on" "$(dc logs steward 2>&1)" "policy decision point is on"
  TOKEN=$ADMIN
  # A local Policy the PDP must not be able to widen.
  cat >"$HERE/manifests/.policy.yaml" <<'YAML'
apiVersion: hived/v1alpha1
kind: Policy
metadata: { name: no-nocred, colony: acme }
spec:
  tools:
    deny:
      - tool: nocred
        serverTools: [whoami]
---
apiVersion: hived/v1alpha1
kind: Colony
metadata: { name: acme }
spec: { displayName: Acme, policies: [no-nocred] }
YAML
  refute "a local Policy denies nocred__whoami" "$(hived apply -f /m/.policy.yaml 2>&1)" "Error"

  local out log
  TOKEN=$(idp_token ada hived)
  hived --colony acme run reader --name pdp-allow-$SFX >/dev/null
  check "with the PDP allowing, the Run finishes" "$(wait_run acme pdp-allow-$SFX)" "SUCCEEDED"
  out=$(run_output acme pdp-allow-$SFX)
  check "  StewarD still delivers" "$(tool_result "$out" steward__resolve)" "ADA-STYLE"
  log=$(pdp_log)
  check "hiveD asked about tool calls, as the Run on behalf of Ada" \
    "$(jq -c '[.[] | select(.action.name=="tool.call")][0].subject' <<<"$log")" '"on_behalf_of":{"iss":"https://idp:8443","sub":"ada-0001"}'
  check "hiveD asked about the model" "$(jq -c '[.[] | select(.action.name=="model.call")] | length > 0' <<<"$log")" "true"
  check "routeD asked about model tiers, for the Run" \
    "$(jq -c '[.[] | select(.resource.type=="model_tier")][0].subject.properties' <<<"$log")" '"colony":"acme"'
  check "StewarD asked before delivering, naming the hiveD Run and the user" \
    "$(jq -c '[.[] | select(.resource.type=="steward_entries")][0].subject.properties' <<<"$log")" '"hived":'
  if [[ "$(jq '[.[] | select(.action.name=="tool.call" and (.resource.id|test("nocred")))] | length' <<<"$log")" == 0 ]]; then
    pass "hiveD did not ask about a call its own Policy denies"
  else fail "hiveD asks only about what its Policies allow" "$(jq -c '[.[] | select(.resource.id|test("nocred"))]' <<<"$log")"; fi
  check "the PDP allowing everything cannot widen the local Policy" \
    "$(TOKEN=$ADMIN hived --colony acme events pdp-allow-$SFX -o json | jq -sc '[.[] | select(.type=="PolicyDenied") | .payload.policy]')" '"no-nocred"'
  check "  the tool is not offered to the agent at all" "$(tool_result "$out" nocred__whoami)" ""
  [[ -z "$(tool_result "$out" nocred__whoami)" ]] && pass "  and the agent never called it" || fail "the agent never called nocred__whoami" "$(tool_result "$out" nocred__whoami)"

  step "The PDP denies one thing in each project"
  js -X DELETE http://tool:9000/_control/seen >/dev/null
  pdp '{"mode":"allow","clear_log":true,"rules":[
    {"action":"tool.call","resource_id":"acme/feedback/list_feedback","reason":"no feedback today"},
    {"resource_type":"model_tier","resource_id":"us-cheap","reason":"no US models"},
    {"resource_type":"steward_entries","resource_id":"style@user","reason":"styles are private"}]}'
  hived --colony acme run reader --name pdp-deny-$SFX >/dev/null
  check "the Run still finishes" "$(wait_run acme pdp-deny-$SFX)" "SUCCEEDED"
  out=$(run_output acme pdp-deny-$SFX)
  check "hiveD: the call the PDP denies is refused" "$(tool_result "$out" feedback__list_feedback)" "tool_denied"
  check "  and never reaches the tool" "$(js http://tool:9000/_control/seen | jq -c '[.[] | select(.tool=="list_feedback")] | length')" "0"
  check "  a PolicyDenied event names pdp:test-pdp" \
    "$(TOKEN=$ADMIN hived --colony acme events pdp-deny-$SFX -o json | jq -sc '[.[] | select(.type=="PolicyDenied") | .payload]')" '"policy":"pdp:test-pdp","reason":"no feedback today"'
  check "  other tools still work" "$(tool_result "$out" feedback__whoami)" '\"authenticated\": true'
  check "StewarD: the denied category is withheld" "$(tool_result "$out" steward__resolve)" "withheld"
  refute "  Ada's style entry is not delivered" "$(tool_result "$out" steward__resolve)" "ADA-STYLE"
  local t r
  t=$(mint sign /keys/keeper.key '{"iss":"hived-keeper","use":"run","hive":"e2e","colony":"acme","agent":"reader","run":"pdp-x","attempt":1,"aud":"routed"}')
  r=$(routed_call "$t")
  check "routeD: the denied tier is removed from the candidates" "$r" '"result":"narrowed"'
  refute "  and not chosen" "$(jq -r '.selectedTier // .decision.selectedTier // empty' <<<"${r% *}" 2>/dev/null)" "us-cheap"
  pdp '{"mode":"allow","rules":[{"resource_type":"model_tier","reason":"no models at all"}]}'
  r=$(routed_real "$t")
  check "routeD: every tier denied blocks the request" "$r" "routed_policy_blocked"
  check "  with 403, naming the PDP's reason" "$r" "no models at all"

  step "The PDP fails closed"
  local m
  for m in down garbage status hang; do
    pdp "{\"mode\":\"$m\",\"rules\":[]}"
    r=$(routed_real "$t")
    check "PDP $m: routeD blocks" "$r" "routed_policy_blocked"
    r=$(mcp_resolve "$(mint sign /keys/keeper.key '{"iss":"hived-keeper","use":"run","hive":"e2e","colony":"acme","agent":"reader","agentVersion":"v1","run":"pdp-y","attempt":1,"aud":"steward"}')")
    check "PDP $m: StewarD shares nothing" "$r" "shares nothing"
  done
  pdp '{"mode":"down","rules":[]}'
  TOKEN=$ADMIN
  hived --colony acme run reader --name pdp-down-$SFX >/dev/null
  check "PDP down: the hiveD Run cannot call its model and fails" "$(wait_run acme pdp-down-$SFX)" "FAILED"
  check "  a PolicyDenied event names the PDP" \
    "$(hived --colony acme events pdp-down-$SFX -o json | jq -sc '[.[] | select(.type=="PolicyDenied") | .payload]')" "pdp:test-pdp"
  pdp '{"mode":"allow","rules":[]}'
}

# ---------------------------------------------------------------- stage 3 --
k() { kubectl --context "kind-$CLUSTER" "$@"; }
ip_on_net() { "$ENGINE" inspect "$1" | jq -r --arg n "$NET" '.[0].NetworkSettings.Networks[$n].IPAddress'; }
kind_() {
  if [[ "$ENGINE" == podman ]] && command -v systemd-run >/dev/null 2>&1; then
    KIND_EXPERIMENTAL_PROVIDER=podman systemd-run --scope --user --quiet -p Delegate=yes kind "$@"
  else kind "$@"; fi
}

vibed_cluster_up() {
  grep -qx "$CLUSTER" < <(kind get clusters 2>/dev/null) || kind_ create cluster --config "$HERE/kind.yaml" --wait 180s >/dev/null 2>&1
  kind export kubeconfig --name "$CLUSTER" >/dev/null 2>&1
  "$ENGINE" network connect "$NET" "$CLUSTER-control-plane" 2>/dev/null || true
  NODE_IP=$(ip_on_net "$CLUSTER-control-plane")
  local sb="https://github.com/kubernetes-sigs/agent-sandbox/releases/download/$AGENT_SANDBOX_VERSION"
  k apply --server-side -f "$sb/sandbox.yaml" >/dev/null && k apply --server-side -f "$sb/extensions.yaml" >/dev/null
  k wait --for=condition=Established --timeout=120s crd --all >/dev/null
  k create namespace vibed-system --dry-run=client -o yaml | k apply -f - >/dev/null
  [[ -s "$ST/vibed-api-key" ]] || head -c 24 /dev/urandom | od -An -tx1 | tr -d ' \n' >"$ST/vibed-api-key"
  k -n vibed-system create secret generic vibed-auth-e2e --from-file=api-key="$ST/vibed-api-key" \
    --dry-run=client -o yaml | k apply -f - >/dev/null
  k apply --server-side -f "$HERE/../../deploy/helm/vibed/crds/" >/dev/null
  egress_images
  local reg=ghcr.io/vibed-project
  cat >"$ST/cfg/vibed-values.yaml" <<YAML
image: { repository: $reg/vibed, tag: $VIBED_TAG, pullPolicy: IfNotPresent }
controller: { image: { repository: $reg/vibed-controller, tag: $VIBED_TAG, pullPolicy: IfNotPresent } }
router: { enabled: false }
caddy: { enabled: false }
warmPools:
  static: { enabled: false }
  node-24: { enabled: false }
  python-313: { enabled: false }
  go-123: { enabled: false }
  base-al2023: { enabled: false }
auth:
  enabled: true
  mode: apikey
  existingSecret: vibed-auth-e2e
  hived:
    hives:
      - { name: e2e, keys: ["$(cat "$ST/keys/keeper.pub")"] }
      - { name: other, keys: ["$(cat "$ST/keys/otherhive.pub")"] }
jobs:
  enabled: true
  allowedImages: ["${HIVED_DRONE_IMAGE%%:*}"]
  requireDigest: false
  allowedServices: ["hived/hived-keeper:8080", "hived/mind:7777"]
networkPolicy: { enabled: true }
egressControl:
  enabled: true
  proxy: { image: { repository: localhost/vibed-egress-proxy, tag: e2e, pullPolicy: Never } }
  authz: { image: { repository: localhost/vibed-egress-authz, tag: e2e, pullPolicy: Never } }
authz:
  pdp: { url: "http://$(ip_on_net vibed-auth-pdp-1):8080", timeout: 1s }
YAML
  helm upgrade --install vibed "$HERE/../../deploy/helm/vibed" --kube-context "kind-$CLUSTER" -n vibed-system \
    -f "$HERE/../../deploy/helm/vibed/values-kind.yaml" -f "$ST/cfg/vibed-values.yaml" --wait --timeout 10m >/dev/null
  VIBED_URL="http://$NODE_IP:31808"
  grep -q '^VIBED_URL=' "$ST/env" && sed -i "s|^VIBED_URL=.*|VIBED_URL=$VIBED_URL|" "$ST/env" || echo "VIBED_URL=$VIBED_URL" >>"$ST/env"
  # keeper2: its own database, then a Service in the cluster that forwards to it.
  dc exec -T postgres sh -c 'createdb -U e2e hived2 2>/dev/null || true'
  COMPOSE_FILES+=(-f compose.vibed.yaml)
  dc up -d keeper2 >/dev/null 2>&1
  for _ in $(seq 60); do cx curl -fsS http://keeper2:8080/readyz >/dev/null 2>&1 && break; sleep 1; done
  k create namespace hived --dry-run=client -o yaml | k apply -f - >/dev/null
  forward hived-keeper 8080 "$(ip_on_net vibed-auth-keeper2-1)"
  forward mind 7777 "$(ip_on_net vibed-auth-mindd)"
}

forward() { # service port target-ip: a Service in hived that forwards to a container of the stack
  k -n hived delete pod "fwd-$1" --ignore-not-found --wait >/dev/null
  k -n hived apply -f - >/dev/null <<YAML
apiVersion: v1
kind: Pod
metadata: { name: fwd-$1, labels: { app: $1 } }
spec:
  containers:
    - name: socat
      image: $SNIFF_IMAGE
      command: [socat, "TCP-LISTEN:$2,fork,reuseaddr", "TCP:$3:$2"]
      ports: [{ containerPort: $2 }]
---
apiVersion: v1
kind: Service
metadata: { name: $1 }
spec: { selector: { app: $1 }, ports: [{ port: $2, targetPort: $2 }] }
YAML
  k -n hived wait --for=condition=Ready "pod/fwd-$1" --timeout=180s >/dev/null
}
# vibeD's egress images from source: main's chart passes flags the last release lacks.
egress_images() {
  local src="$HERE/../.." b
  # The proxy's Dockerfile names its base by a short name, which Podman resolves only locally.
  "$ENGINE" pull -q docker.io/ubuntu/squid:edge >/dev/null
  for b in "vibed-egress-authz:cmd/vibed-egress-authz/Dockerfile" "vibed-egress-proxy:deploy/egress-proxy/Dockerfile"; do
    local img="localhost/${b%%:*}:e2e"
    has_image "$img" ||
      "$ENGINE" build -q -t "$img" -f "$src/${b#*:}" "$src" >/dev/null
    "$ENGINE" save -o "$ST/img.tar" "$img" >/dev/null && kind_ load image-archive "$ST/img.tar" --name "$CLUSTER" >/dev/null; rm -f "$ST/img.tar"
  done
}
vapi() { # token method path [body] -> body + " " + status
  local t=$1 m=$2 p=$3; shift 3
  js -X "$m" "$VIBED_URL$p" -H "Authorization: Bearer $t" -H 'Content-Type: application/json' ${1:+-d "$1"} -w ' %{http_code}'
}
vtok() { # keyfile claims-json-extra -> a token for vibeD
  mint sign "/keys/$1" "$(jq -c ". + $2 | .sub = (.run // \"e2e-admin\")" <<<'{"iss":"hived-keeper","use":"run","hive":"e2e","colony":"acme","agent":"reader","run":"forge-1","attempt":1,"aud":"vibed"}')"
}

stage_vibed() {
  step "vibeD: a Keeper creates Cells as vibeD jobs, with its own tokens"
  info "starting a kind cluster with vibeD $VIBED_TAG (a few minutes the first time) …"
  vibed_cluster_up
  local key; key=$(cat "$ST/vibed-api-key")
  # shellcheck disable=SC2034 # read by hived() in auth.sh
  KEEPER_URL=http://keeper2:8080
  TOKEN=$ADMIN
  refute "keeper2 has the acme manifests" "$(hived apply -f /m/acme.yaml 2>&1)" "Error"
  TOKEN=$(idp_token ada hived)
  hived --colony acme run reader --name k8s-ada-$SFX >/dev/null
  check "Ada's Run on keeper2 finishes, its Cell a vibeD job" "$(wait_run acme k8s-ada-$SFX)" "SUCCEEDED"
  local out; out=$(run_output acme k8s-ada-$SFX)
  check "  the Cell's tools work through the Broker" "$(tool_result "$out" feedback__whoami)" 'ada-0001'
  check "  StewarD delivers for Ada" "$(tool_result "$out" steward__resolve)" "ADA-STYLE"
  local job; job=$(k get vibedjobs -A -l "vibed.dev/hived-run=k8s-ada-$SFX" -o json | jq -c '.items[0].metadata | {labels, ns: .namespace}')
  check "the job is labelled with the hive, Colony, Run and attempt" "$job" \
    "\"vibed.dev/hived-attempt\":\"1\",\"vibed.dev/hived-colony\":\"acme\",\"vibed.dev/hived-hive\":\"e2e\",\"vibed.dev/hived-run\":\"k8s-ada-$SFX\""
  check "  and owned by hived:e2e" "$(k get vibedjobs -A -l "vibed.dev/hived-run=k8s-ada-$SFX" -o json | jq -r '.items[0].spec.owner')" "hived:e2e"
  check "the audit trail has the create, with the Run and for Ada" \
    "$(js -H "Authorization: Bearer $key" "$VIBED_URL/v1/audit?limit=200" | jq -r --arg r "run=k8s-ada-$SFX " '[.events[] | select(.action=="job.create" and (.detail // "" | contains($r)))][0] | "\(.actor) \(.detail)"')" \
    'hived:e2e ghcr.io/vibed-project/hived-drone'
  check "  naming the person" "$(js -H "Authorization: Bearer $key" "$VIBED_URL/v1/audit?limit=200" | jq -r --arg r "run=k8s-ada-$SFX " '[.events[] | select(.detail // "" | contains($r))][0].detail')" \
    'on_behalf_of_iss="https://idp:8443" on_behalf_of="ada-0001"'
  refute "  no Keeper token in vibeD's log" "$(k -n vibed-system logs deploy/vibed 2>&1)" "v4.public."
  check "the Cell's Pod holds no Keeper token for vibeD in its spec" \
    "$(k get pods -A -l "vibed.dev/hived-run=k8s-ada-$SFX" -o json | grep -c '"aud":"vibed"\|v4\.public\.' || true)" "0"

  step "vibeD: which Keeper tokens it takes"
  local t r id
  body() { printf '{"name":"%s","image":"%s","command":["true"]}' "$1" "$HIVED_DRONE_IMAGE"; }
  t=$(vtok keeper.key '{}')
  r=$(vapi "$t" POST /v1/jobs "$(body "forge-$SFX")")
  check "a run token creates a job (201)" "$r" " 201"
  id=$(jq -r .job_id <<<"${r% *}")
  check "  owned by hived:e2e" "$r" '"owner":"hived:e2e"'
  check "  and reads it back" "$(vapi "$t" GET "/v1/jobs/$id")" " 200"
  check "another Run's token does not see it (404)" "$(vapi "$(vtok keeper.key '{"run":"forge-2"}')" GET "/v1/jobs/$id")" " 404"
  local op; op=$(vtok keeper.key '{"use":"operator","run":null,"attempt":null,"agent":null}')
  check "an operator token for acme sees it" "$(vapi "$op" GET "/v1/jobs/$id")" " 200"
  check "  but cannot create a job (403)" "$(vapi "$op" POST /v1/jobs "$(body "op-$SFX")")" " 403"
  check "an operator token for another Colony does not see it (404)" \
    "$(vapi "$(vtok keeper.key '{"use":"operator","colony":"beta","run":null,"attempt":null,"agent":null}')" GET "/v1/jobs/$id")" " 404"
  local o; o=$(mint sign /keys/otherhive.key '{"iss":"hived-keeper","use":"run","hive":"other","colony":"acme","agent":"reader","run":"forge-1","sub":"forge-1","attempt":1,"aud":"vibed"}')
  check "the other hive, same Colony and Run names, does not see it (404)" "$(vapi "$o" GET "/v1/jobs/$id")" " 404"
  check "a run token reaches only the jobs API (403 on apps)" "$(vapi "$t" GET /v1/apps)" " 403"
  check "an unknown key claiming hive e2e is refused (401)" "$(vapi "$(vtok rogue.key '{}')" GET /v1/jobs)" " 401"
  check "the other hive's key claiming hive e2e is refused (401)" "$(vapi "$(vtok otherhive.key '{}')" GET /v1/jobs)" " 401"
  check "a token for routeD is refused (401)" "$(vapi "$(vtok keeper.key '{"aud":"routed"}')" GET /v1/jobs)" " 401"
  check "a bootstrap token is refused (401)" "$(vapi "$(vtok keeper.key '{"use":"bootstrap"}')" GET /v1/jobs)" " 401"
  check "an expired token is refused (401)" "$(vapi "$(mint sign /keys/keeper.key '{"iss":"hived-keeper","use":"run","hive":"e2e","colony":"acme","agent":"reader","run":"forge-1","sub":"forge-1","attempt":1,"aud":"vibed"}' --ttl 60 --age 600)" GET /v1/jobs)" " 401"
  check "a run token valid for more than 24 hours is refused (401)" \
    "$(vapi "$(mint sign /keys/keeper.key '{"iss":"hived-keeper","use":"run","hive":"e2e","colony":"acme","agent":"reader","run":"forge-1","sub":"forge-1","attempt":1,"aud":"vibed"}' --ttl 90000)" GET /v1/jobs)" " 401"
  check "no token at all is refused (401)" "$(js -o /dev/null -w '%{http_code}' "$VIBED_URL/v1/jobs")" "401"

  step "vibeD asks the PDP"
  pdp '{"mode":"allow","clear_log":true,"rules":[{"action":"job.create","reason":"no new jobs today"}]}'
  r=$(vapi "$t" POST /v1/jobs "$(body "pdp-$SFX")")
  check "the PDP denies job.create: 403" "$r" " 403"
  check "  with its reason" "$r" "no new jobs today"
  check "the PDP was asked as the hive's Run" "$(pdp_log | jq -c '[.[] | select(.action.name=="job.create")][0].subject')" '"id":"hived:e2e"'
  check "  reads are still allowed" "$(vapi "$t" GET "/v1/jobs/$id")" " 200"
  TOKEN=$ADMIN
  hived --colony acme run reader --name k8s-pdp-$SFX >/dev/null
  sleep 15
  check "keeper2's Run gets no Cell while the PDP denies" "$(hived --colony acme get runs k8s-pdp-$SFX -o json | jq -r .status.phase)" "SCHEDULING"
  check "  the Keeper logs vibeD's answer" "$(dc logs keeper2 2>&1 | grep "k8s-pdp-$SFX" | tail -1)" "denied by the policy decision point: no new jobs today"
  check "  vibeD's audit trail has the denial" \
    "$(js -H "Authorization: Bearer $key" "$VIBED_URL/v1/audit?limit=200" | jq -c '[.events[] | select(.action=="job.create" and .outcome!="ok")][0]')" "no new jobs today"
  pdp '{"mode":"down","rules":[]}'
  check "PDP down: a read answers 404" "$(vapi "$t" GET "/v1/jobs/$id")" " 404"
  check "PDP down: a create answers 403" "$(vapi "$t" POST /v1/jobs "$(body "pdp2-$SFX")")" " 403"
  pdp '{"mode":"allow","rules":[]}'
  check "allowed again, the Run gets its Cell and finishes" "$(wait_run acme k8s-pdp-$SFX)" "SUCCEEDED"
  vapi "$t" DELETE "/v1/jobs/$id" >/dev/null
  unset KEEPER_URL
}

# ---------------------------------------------------------------- stage 4 --
TD=e2e.test
setenv() { grep -q "^$1=" "$ST/env" && sed -i "s|^$1=.*|$1=$2|" "$ST/env" || echo "$1=$2" >>"$ST/env"; }
spire() { dc exec -T spire-server /opt/spire/bin/spire-server "$@"; }
svid() { # name uid -> the SVID the agent gives that uid, in $ST/svid/<name>, seen by the client as /state/svid/<name>
  mkdir -p "$ST/svid/$1"; chmod 777 "$ST/svid/$1"
  "$ENGINE" run --rm --user "$2:$2" --network "$NET" -v "${PROJECT}_spire-sockets:/run/spire/sockets" -v "$ST/svid/$1:/out:z" \
    --entrypoint /opt/spire/bin/spire-agent "$SPIRE_AGENT_IMAGE" api fetch x509 -socketPath /run/spire/sockets/agent.sock -write /out 2>&1 | tail -1
  "$ENGINE" run --rm --user 0:0 -v "$ST/svid/$1:/out:z" "$PY" chmod -R a+rX /out   # for the test client
}
# curl options presenting a fetched SVID (-k: an SVID names no host to check).
KEEPER_SVID=(--cert /state/svid/keeper/svid.0.pem --key /state/svid/keeper/svid.0.key -k)
INTRUDER_SVID=(--cert /state/svid/intruder/svid.0.pem --key /state/svid/intruder/svid.0.key -k)

spiffe_up() {
  mkdir -p "$ST/spire"
  cat >"$ST/spire/server.conf" <<CONF
server {
  bind_address = "0.0.0.0"
  bind_port = "8081"
  trust_domain = "$TD"
  data_dir = "/tmp/spire-server"
  log_level = "INFO"
  default_x509_svid_ttl = "1h"
}
plugins {
  DataStore "sql" { plugin_data { database_type = "sqlite3"  connection_string = "/tmp/spire-server/datastore.sqlite3" } }
  NodeAttestor "join_token" { plugin_data {} }
  KeyManager "memory" { plugin_data {} }
}
CONF
  cat >"$ST/spire/agent.conf" <<CONF
agent {
  data_dir = "/tmp/spire-agent"
  log_level = "INFO"
  server_address = "spire-server"
  server_port = "8081"
  socket_path = "/run/spire/sockets/agent.sock"
  trust_domain = "$TD"
  insecure_bootstrap = true
}
plugins {
  NodeAttestor "join_token" { plugin_data {} }
  KeyManager "memory" { plugin_data {} }
  WorkloadAttestor "unix" { plugin_data {} }
}
CONF
  setenv SPIRE_SERVER_IMAGE "$SPIRE_SERVER_IMAGE"; setenv SPIRE_AGENT_IMAGE "$SPIRE_AGENT_IMAGE"
  COMPOSE_FILES=(-f compose.yaml -f compose.spiffe.yaml)
  dc up -d spire-server >/dev/null 2>&1
  for _ in $(seq 30); do spire healthcheck >/dev/null 2>&1 && break; sleep 1; done
  setenv SPIRE_JOIN_TOKEN "$(spire token generate -spiffeID "spiffe://$TD/agent" | awk '/Token:/{print $2}')"
  local id uid
  for e in "hived/e2e/keeper 0" "routed/main 1004" "steward/e2e 1003" "mindd 1002" "intruder 1099"; do
    read -r id uid <<<"$e"
    spire entry create -parentID "spiffe://$TD/agent" -spiffeID "spiffe://$TD/$id" -selector "unix:uid:$uid" >/dev/null 2>&1 || true   # exists on a rerun
  done
  dc up -d spire-agent >/dev/null 2>&1
  for _ in $(seq 30); do dc exec -T spire-agent /opt/spire/bin/spire-agent healthcheck -socketPath /run/spire/sockets/agent.sock >/dev/null 2>&1 && break; sleep 1; done
  sleep 6   # the agent syncs its entries

  # The services' SPIFFE settings.
  cat >"$ST/cfg/spiffe-peers.yaml" <<YAML
peers:
  - endpoints: ["https://steward:7475/mcp"]
    ids: ["spiffe://$TD/steward/e2e"]
  - endpoints: ["https://routed:8080/v1"]
    ids: ["spiffe://$TD/routed/main"]
YAML
  sed 's|https://steward:7474/mcp|https://steward:7475/mcp|' "$ST/cfg/tool-credentials.yaml" >"$ST/cfg/tool-credentials-spiffe.yaml"
  { cat "$ST/cfg/steward.yaml"; printf 'spiffe:\n  trust_domain: %s\n  listen: ":7475"\n' "$TD"; } |
    sed "s|^  - hive: e2e|  - hive: e2e\n    spiffe_id: spiffe://$TD/hived/e2e/keeper|" >"$ST/cfg/steward-spiffe.yaml"
  python3 - "$ST/cfg/mindd.yaml" "$ST/cfg/mindd-spiffe.yaml" "$TD" <<'PY'
import sys
s = open(sys.argv[1]).read()
s = s.replace('    tls: { cert_file: /certs/server.pem, key_file: /certs/server.key }\n', '')
s = s.replace('  shutdown_timeout: 5s\n', f'''  shutdown_timeout: 5s
  spiffe:
    trust_domain: {sys.argv[3]}
    socket: unix:///run/spire/sockets/agent.sock
    allowed_peers: ["spiffe://{sys.argv[3]}/hived/e2e/keeper"]
    token_only: {{ grpc_tcp: "0.0.0.0:7778", http_addr: "0.0.0.0:8444" }}
''')
open(sys.argv[2], 'w').write(s)
PY
  dc up -d --force-recreate mindd steward keeper >/dev/null 2>&1
  for _ in $(seq 60); do cx curl -fsS http://keeper:8080/readyz >/dev/null 2>&1 && break; sleep 1; done
  dc up -d --force-recreate routed >/dev/null 2>&1
  sleep 4
  sed 's|endpoint: https://steward:7474/mcp|endpoint: https://steward:7475/mcp|' "$HERE/manifests/acme.yaml" >"$HERE/manifests/.acme-spiffe.yaml"
}

stage_spiffe() {
  step "SPIFFE: services prove who they are with SVIDs from SPIRE"
  info "starting SPIRE and restarting the Keeper, routeD, StewarD and mindD with SPIFFE …"
  spiffe_up
  check "the Keeper got its SVID" "$(dc logs keeper 2>&1 | grep -i spiffe | tail -3)" "spiffe://$TD/hived/e2e/keeper"
  check "routeD got its SVID" "$(dc logs routed 2>&1 | grep -i spiffe | tail -3)" "spiffe://$TD/routed/main"
  check "StewarD opened its mTLS listener" "$(dc logs steward 2>&1 | grep 'spiffe mTLS listener' | tail -1)" "svid=spiffe://$TD/steward/e2e"
  check "mindD serves with SPIFFE" "$(dc logs mindd 2>&1 | grep -i 'spiffe' | tail -3)" "spiffe://$TD/mindd"
  svid keeper 0 >/dev/null; svid intruder 1099 >/dev/null
  check "a test SVID for the intruder" "$(cx ls /state/svid/intruder)" "svid.0.pem"

  TOKEN=$ADMIN
  refute "the steward Tool now points at StewarD's mTLS listener" "$(hived apply -f /m/.acme-spiffe.yaml 2>&1)" "Error"
  TOKEN=$(idp_token ada hived)
  hived --colony acme run reader --name spiffe-ada-$SFX >/dev/null
  check "Ada's Run finishes with every hop over SVID mTLS" "$(wait_run acme spiffe-ada-$SFX)" "SUCCEEDED"
  local out; out=$(run_output acme spiffe-ada-$SFX)
  check "  StewarD delivers over mTLS" "$(tool_result "$out" steward__resolve)" "ADA-STYLE"
  check "  StewarD saw the Keeper's SVID" "$(dc logs steward 2>&1 | grep 'mTLS request' | tail -1)" "peer=spiffe://$TD/hived/e2e/keeper"
  check "  routeD decided for the Keeper's SVID and the Run" \
    "$(dc logs routed 2>&1 | grep '"decision"' | grep "spiffe-ada-$SFX" | tail -1)" "spiffe://$TD/hived/e2e/keeper"
  check "  the Cell reached mindD on its token-only port, with its token" \
    "$(dc logs mindd 2>&1 | grep '"code":"OK"' | grep '"listener":"token-only-grpc"' | tail -1)" '"tenant":"acme","agent":"reader"'

  step "SPIFFE: who is refused"
  local t r
  t=$(mint sign /keys/keeper.key '{"iss":"hived-keeper","use":"run","hive":"e2e","colony":"acme","agent":"reader","agentVersion":"reader-v1","run":"spf-1","sub":"spf-1","attempt":1,"aud":"steward"}')
  check "StewarD: the hive's token on the main listener gets nothing" "$(mcp_resolve "$t")" "denied"
  check "StewarD: the same token over mTLS with the Keeper's SVID is accepted" \
    "$(MCP_URL=https://steward:7475/mcp mcp_resolve "$t" "${KEEPER_SVID[@]}")" "ADA-STYLE"
  check "StewarD: the intruder's SVID fails the handshake" \
    "$(MCP_URL=https://steward:7475/mcp mcp_resolve "$t" "${INTRUDER_SVID[@]}")" "curl: (56)"
  check "  and StewarD logs why" "$(dc logs steward 2>&1 | grep 'handshake error' | tail -1)" "unexpected ID \\\"spiffe://$TD/intruder\\\""
  check "StewarD: no client certificate fails the handshake" "$(MCP_URL=https://steward:7475/mcp mcp_resolve "$t" -k)" "curl: ("
  t=$(mint sign /keys/keeper.key '{"iss":"hived-keeper","use":"run","hive":"e2e","colony":"acme","agent":"reader","run":"spf-1","sub":"spf-1","attempt":1,"aud":"routed"}')
  routed_tls() { js -X POST https://routed:8080/v1/chat/completions -H "Authorization: Bearer $t" -H 'Content-Type: application/json' -H 'x-routed-dry-run: true' \
    -d '{"model":"auto","messages":[{"role":"user","content":"hi"}]}' -w ' %{http_code}' "$@" 2>&1; }
  check "routeD: plain HTTP is no longer served" "$(js -sS http://routed:8080/v1/models -w ' %{http_code}' 2>&1)" ""
  check "routeD: a Run token without an SVID is refused (401)" "$(routed_tls -k)" " 401"
  check "routeD: the intruder's SVID is refused (403)" "$(routed_tls "${INTRUDER_SVID[@]}")" " 403"
  check "routeD: the Keeper's SVID with the Run token is accepted" "$(routed_tls "${KEEPER_SVID[@]}")" " 200"
  check "mindD: no client certificate fails on the mTLS gateway" \
    "$(js -o /dev/null -w '%{http_code}' -k -X POST https://mindd:8443/mindd.kv.v1.KV/Get -d '{}' 2>&1)" "curl: ("
  check "mindD: the intruder's SVID fails on the mTLS gateway" \
    "$(js -o /dev/null -w '%{http_code}' "${INTRUDER_SVID[@]}" -X POST https://mindd:8443/mindd.kv.v1.KV/Get -d '{}' 2>&1)" "curl: (56)"
  check "mindD: the token-only gateway takes TLS without a certificate, and wants a token (401)" \
    "$(js -o /dev/null -w '%{http_code}' -k -X POST https://mindd:8444/mindd.kv.v1.KV/Get -d '{}' 2>&1)" "401"
  check "mindD: an SVID is not a capability (the Keeper's SVID without a token: 401)" \
    "$(js -o /dev/null -w '%{http_code}' "${KEEPER_SVID[@]}" -X POST https://mindd:8443/mindd.kv.v1.KV/Get -d '{}' 2>&1)" "401"

  step "SPIFFE: Cells hold no SVID"
  local cell; cell=$(TOKEN=$ADMIN hived --colony acme get runs spiffe-ada-$SFX -o json | jq -r .status.cellRef)
  refute "the Cell has no Workload API socket mounted" "$("$ENGINE" inspect "$cell" | jq -c '.[0].Mounts')" "spire"
  refute "  and no SPIFFE setting in its environment" "$("$ENGINE" inspect "$cell" | jq -c '.[0].Config.Env')" "SPIFFE_ENDPOINT"
  refute "  and no private key in its spec" "$("$ENGINE" inspect "$cell")" "PRIVATE KEY"
}

stage_approval() {
  step "A person approves a held tool call, and the Event names them"
  TOKEN=$ADMIN
  cat >"$HERE/manifests/.approval.yaml" <<'YAML'
apiVersion: hived/v1alpha1
kind: Policy
metadata: { name: ask-first, colony: acme }
spec:
  approvals:
    - tool: feedback
      serverTools: [list_feedback]
      timeout: 600s
---
apiVersion: hived/v1alpha1
kind: Colony
metadata: { name: acme }
spec: { displayName: Acme, policies: [ask-first] }
YAML
  refute "a Policy holds feedback__list_feedback for approval" "$(hived apply -f /m/.approval.yaml 2>&1)" "Error"
  hived --colony acme run reader --name appr-$SFX >/dev/null
  local a=""
  for _ in $(seq 60); do
    a=$(hived --colony acme get approvals -o json 2>/dev/null | jq -r --arg r "appr-$SFX" '[.[] | select(.run==$r and .state=="APPROVAL_STATE_PENDING")][0].name // empty')
    [[ -n "$a" ]] && break; sleep 2
  done
  check "the held call is recorded, under the Policy" "$(hived --colony acme get approvals -o json | jq -c --arg a "$a" '.[] | select(.name==$a) | {tool,policy}')" '{"tool":"feedback__list_feedback","policy":"ask-first"}'
  check "the Run waits for approval" "$(hived --colony acme get runs appr-$SFX -o json | jq -r .status.phase)" "WAITING_FOR_APPROVAL"
  check "Eve, a person of another Colony, cannot decide (permission_denied)" \
    "$(TOKEN=$(idp_token eve hived) hived --colony acme approve "$a" 2>&1)" "permission"
  TOKEN=$(idp_token ada hived)
  refute "Ada approves it with her OIDC token" "$(hived --colony acme approve "$a" 2>&1)" "rror"
  TOKEN=$ADMIN
  check "the Run finishes" "$(wait_run acme appr-$SFX)" "SUCCEEDED"
  check "ApprovalDecided names Ada and her issuer" \
    "$(hived --colony acme events appr-$SFX -o json | jq -sc '[.[] | select(.type=="ApprovalDecided") | .payload]')" '"decided_by":"ada-0001","decided_by_iss":"https://idp:8443"'
  check "  and the held call was sent once" "$(tool_result "$(run_output acme appr-$SFX)" feedback__list_feedback)" "feedback"
  printf 'apiVersion: hived/v1alpha1\nkind: Colony\nmetadata: { name: acme }\nspec: { displayName: Acme, policies: [] }\n' >"$HERE/manifests/.colony.yaml"
  hived apply -f /m/.colony.yaml >/dev/null
}

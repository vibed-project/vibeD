#!/usr/bin/env bash
# vibeD alone: files in over MCP, a running web app out.
. "$(dirname "$0")/../lib.sh"
engine_up

banner "vibeD · from files to a URL, over MCP"
say "This script is the MCP client. A coding agent would call the same tool."
wait_url vibeD "$VIBED_URL/healthz"
deploy() { # text
  mcp_call "$VIBED_URL/mcp" deploy_artifact "$(jq -nc --arg t "<!doctype html><title>hello</title><h1>$1</h1>" '{name:"hello-demo",files:{"index.html":$t}}')"
}
served() { # url text: waits until the app serves it
  local i
  for ((i = 0; i < 60; i++)); do
    if [[ "$(app_get "$1" 2>/dev/null || true)" == *"$2"* ]]; then return 0; fi
    sleep 1
  done
  die "$1 does not serve \"$2\""
}

step "Deploy one HTML file"
cmd "POST $VIBED_URL/mcp   tools/call deploy_artifact {\"name\":\"hello-demo\",\"files\":{\"index.html\":\"…\"}}"
start=$SECONDS
STAMP="Hello at $(date +%H:%M:%S)"
res=$(deploy "$STAMP")
[[ "$(jq -r '.isError // false' <<<"$res")" == false ]] || die "deploy failed: $(jq -r '.content[0].text' <<<"$res")"
URL=$(jq -r '.structuredContent.url' <<<"$res")
served "$URL" "$STAMP"
ok "$URL serves it, $((SECONDS - start)) s after the call; no image was built"

step "Deploy a new version under the same name"
STAMP2="Second version at $(date +%H:%M:%S)"
res=$(deploy "$STAMP2")
[[ "$(jq -r '.isError // false' <<<"$res")" == false ]] || die "deploy failed: $(jq -r '.content[0].text' <<<"$res")"
expect "the URL is the same" "$(jq -r '.structuredContent.url' <<<"$res")" "$URL"
served "$URL" "$STAMP2"
ok "it serves the new version"

step "Where it runs"
cmd "kubectl -n vibed-apps get vibedapps,pods"
k -n vibed-apps get vibedapps,pods | sed 's/^/  /'
printf '\n  %sOpen %s   (dashboard: %s)%s\n' "$B" "$URL" "$VIBED_URL" "$N"
ok "vibeD chapter done"

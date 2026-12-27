#!/usr/bin/env bash
# mindD alone: memory that only opens with a signed, scoped token.
. "$(dirname "$0")/../lib.sh"
engine_up

banner "mindD · memory behind capability tokens"
say "Every call carries a signed token that names a tenant, the namespaces and the operations."
mindd_ready
NOTE="Acme prefers EU-hosted models."
why() { sed 's/^error: rpc error: code = //; s/ desc = /: /' <<<"$1" | tail -1; }
refused() { # description, then the mindctl arguments
  local what=$1 out; shift
  if out=$(mindctl "$@" 2>&1); then die "$what was allowed: $out"; fi
  ok "refused: $(why "$out")"
}

step "Agent 'researcher' of tenant acme gets a token and remembers something"
RW=$(mindd_token acme researcher kv/scratchpad kv.get,kv.put)
cmd "mindctl token issue --tenant acme --agent researcher --ns kv/scratchpad --ops kv.get,kv.put --ttl 10m"
cmd "mindctl kv put scratchpad note \"$NOTE\""
mindctl kv put --token "$RW" scratchpad note "$NOTE" >/dev/null
expect "it reads back" "$(mindctl kv get --token "$RW" scratchpad note)" "$NOTE"

step "A read-only token cannot change it"
cmd "mindctl kv put scratchpad note overwritten      # token: kv.get"
refused "the write" kv put --token "$(mindd_token acme reviewer kv/scratchpad kv.get)" scratchpad note overwritten

step "A token for one namespace does not open another"
cmd "mindctl kv get hived-state anything             # token: kv/scratchpad"
refused "the read" kv get --token "$RW" hived-state anything

step "Another tenant does not even learn that the note exists"
cmd "mindctl kv get scratchpad note                  # tenant: globex"
refused "the read" kv get --token "$(mindd_token globex researcher 'kv/*' kv.get,kv.put)" scratchpad note

step "mindD restarts; the memory is still there"
cmd "$ENGINE restart vibed-demo-mindd"
"$ENGINE" restart vibed-demo-mindd >/dev/null
mindd_ready
expect "after the restart" "$(mindctl kv get --token "$RW" scratchpad note)" "$NOTE"

ok "mindD chapter done"

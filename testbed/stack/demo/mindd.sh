#!/usr/bin/env bash
# mindD: agent memory behind capability tokens. Every call carries a signed
# token that names a tenant, the namespaces and the operations it may use.
# mindctl runs inside the mindD pod, so no extra port-forward is needed.
source "$(dirname "$0")/lib.sh"

banner "mindD · memory with capability tokens"
SECRET_FILE="$STACK_DIR/.local/mindd-paseto.secret.hex"
[[ -s "$SECRET_FILE" ]] || die "no dev keypair at $SECRET_FILE (Tilt generates it on start)"
SECRET=$(cat "$SECRET_FILE")
k -n mindd rollout status deploy/mindd --timeout=60s >/dev/null || die "mindD is not running"

mindctl() { k -n mindd exec deploy/mindd -- mindctl "$@"; }
# mindD's own message from a failed call, without kubectl's exit-code line.
why() { grep -v '^command terminated' <<<"$1" | sed 's/^error: rpc error: code = //; s/ desc = /: /' | tail -1; }
token() { # tenant agent ns ops
  mindctl token issue --secret-key-hex "$SECRET" --tenant "$1" --agent "$2" --ns "$3" --ops "$4" --ttl 10m
}

out="$RESULTS/mindd.tsv"
: >"$out"
record() { printf '%s\t%s\t%s\n' "$1" "$2" "$3" >>"$out"; }

step "Agent 'researcher' of tenant acme gets a read/write token for kv/scratchpad"
cmd "mindctl token issue --tenant acme --agent researcher --ns kv/scratchpad --ops kv.get,kv.put --ttl 10m"
RW=$(token acme researcher kv/scratchpad kv.get,kv.put)
say "${DIM}${RW:0:48}…${N}"

NOTE="Customer prefers EU-hosted models; summary due Friday."
step "It remembers something"
cmd "mindctl kv put scratchpad customer-note \"$NOTE\""
res=$(mindctl kv put --token "$RW" scratchpad customer-note "$NOTE" 2>&1) || die "$res"
ok "$res"
record "acme/researcher writes kv/scratchpad" "allowed" "$res"

step "…and reads it back"
cmd "mindctl kv get scratchpad customer-note"
res=$(mindctl kv get --token "$RW" scratchpad customer-note 2>&1) || die "$res"
ok "$res"
record "acme/researcher reads kv/scratchpad" "allowed" "$res"

step "A read-only token for agent 'reviewer' cannot write"
RO=$(token acme reviewer kv/scratchpad kv.get)
cmd "mindctl kv put scratchpad customer-note \"overwritten\"   # token ops: kv.get"
if res=$(mindctl kv put --token "$RO" scratchpad customer-note overwritten 2>&1); then
  warn "unexpectedly allowed: $res"; record "acme/reviewer (get only) writes" "ALLOWED (unexpected)" "$res"
else
  ok "denied: $(why "$res")"; record "acme/reviewer (get only) writes" "denied" "$(why "$res")"
fi

step "Another tenant (globex) with full kv access sees nothing of acme's memory"
OTHER=$(token globex intruder 'kv/*' kv.get,kv.put)
cmd "mindctl kv get scratchpad customer-note   # tenant globex"
if res=$(mindctl kv get --token "$OTHER" scratchpad customer-note 2>&1); then
  warn "visible across tenants: $res"; record "globex reads acme's key" "VISIBLE (unexpected)" "$res"
else
  ok "isolated: globex gets \"$(why "$res")\" for the same key"; record "globex reads acme's key" "isolated" "$(why "$res")"
fi

step "A token scoped to kv/scratchpad cannot open another namespace"
cmd "mindctl kv get hived-state anything"
if res=$(mindctl kv get --token "$RW" hived-state anything 2>&1); then
  warn "unexpectedly allowed: $res"; record "acme/researcher reads kv/hived-state" "ALLOWED (unexpected)" "$res"
else
  ok "denied: $(why "$res")"; record "acme/researcher reads kv/hived-state" "denied" "$(why "$res")"
fi

ok "mindD demo done"

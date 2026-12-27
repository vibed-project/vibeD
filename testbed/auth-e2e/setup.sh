#!/usr/bin/env bash
# Generates everything the auth chapter needs into auth/.state: a test CA and
# one server certificate, the Keeper's and mindD's signing keys, keys the test
# owns for refusal cases, and the configs that name those keys.
# Test only: every secret here is thrown away by `auth.sh down`.
set -euo pipefail
cd "$(dirname "$0")"
ST=.state
PY=${AUTH_PY_IMAGE:-localhost/vibed-auth-e2e-py:dev}
ENGINE=${DEMO_ENGINE:-podman}
rm -rf "$ST" && mkdir -p "$ST"/{certs,keys,cfg}

# --- TLS: one CA, one server certificate for every service name ---
openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -days 2 \
  -subj "/CN=vibed auth e2e CA" -keyout "$ST/certs/ca.key" -out "$ST/certs/ca.pem" 2>/dev/null
openssl req -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes \
  -subj "/CN=auth-e2e" -keyout "$ST/certs/server.key" -out "$ST/certs/server.csr" 2>/dev/null
printf 'subjectAltName=DNS:idp,DNS:pdp,DNS:steward,DNS:mindd,DNS:keeper,DNS:routed,DNS:localhost,IP:127.0.0.1\nextendedKeyUsage=serverAuth,clientAuth\n' >"$ST/certs/ext"
openssl x509 -req -in "$ST/certs/server.csr" -CA "$ST/certs/ca.pem" -CAkey "$ST/certs/ca.key" \
  -CAcreateserial -days 2 -extfile "$ST/certs/ext" -out "$ST/certs/server.pem" 2>/dev/null
# CA bundle for distroless images: the system roots plus ours.
cat /etc/ssl/certs/ca-certificates.crt "$ST/certs/ca.pem" >"$ST/certs/bundle.pem" 2>/dev/null ||
  cp "$ST/certs/ca.pem" "$ST/certs/bundle.pem"

# --- Keys ---
key() { "$ENGINE" run --rm "$PY" python mint.py newkey; }
for k in keeper mind rogue otherhive; do
  j=$(key)
  jq -r .secret <<<"$j" >"$ST/keys/$k.key"
  jq -r .public <<<"$j" >"$ST/keys/$k.pub"
  jq -r .kid <<<"$j" >"$ST/keys/$k.kid"
done
echo "upstream-provider-key-$(openssl rand -hex 8)" >"$ST/keys/upstream.key"
openssl rand -hex 24 >"$ST/keys/steward-client-secret"
chmod -R a+rX "$ST"
chmod a+r "$ST"/keys/* "$ST"/certs/*

KPUB=$(cat "$ST/keys/keeper.pub") KKID=$(cat "$ST/keys/keeper.kid")
MPUB=$(cat "$ST/keys/mind.pub")

# --- mindD: the Keeper signs mindD tokens as the built-in issuer, aud mindd ---
cat >"$ST/cfg/mindd.yaml" <<EOF
server:
  grpc: { tcp: "0.0.0.0:7777" }
  http:
    addr: "0.0.0.0:8443"
    tls: { cert_file: /certs/server.pem, key_file: /certs/server.key }
  shutdown_timeout: 5s
observability:
  tracing: { exporter: none }
  metrics: { exporter: none }
  logging: { level: info, format: json }
tenant_isolation: true
auth:
  verifier: paseto
  paseto: { public_key_hex: "$MPUB" }
  audience: mindd
policy: { default: allow }
backends:
  - name: pg
    driver: postgres
    options: { dsn_env: MINDD_PG_DSN, max_conns: 10, sweeper_interval: 5m }
namespaces:
  - { block: kv, name: hived-state, backend: pg }
  - { block: episodic, name: hived-transcripts, backend: pg }
EOF

# --- StewarD: shared mode, OIDC from the test IdP, trusts the Keeper ---
cat >"$ST/cfg/steward.yaml" <<EOF
mode: shared
listen: ":7474"
public_url: https://steward:7474
database: { url_env: STEWARD_DB }
oidc:
  issuer: https://idp:8443
  client_id: steward
  client_secret_file: /keys/steward-client-secret
roles:
  org_admin: [steward-admins]
tls: { cert_file: /certs/server.pem, key_file: /certs/server.key }
trusted_issuers:
  - hive: e2e
    keys: [{ kid: "$KKID", public_key_hex: "$KPUB" }]
EOF

# --- hiveD: which audiences and secrets the Tool Broker may send where ---
cat >"$ST/cfg/tool-credentials.yaml" <<EOF
audiences:
  - audience: steward
    endpoints: ["https://steward:7474/mcp"]
EOF

# --- Test users of the IdP ---
cat >"$ST/cfg/idp-users.json" <<'EOF'
{"ada": {"sub": "ada-0001", "email": "ada@example.org", "groups": ["steward-admins"], "hived_colonies": "acme"},
 "bob": {"sub": "bob-0002", "email": "bob@example.org", "groups": [], "hived_colonies": "acme"},
 "eve": {"sub": "eve-0003", "email": "eve@example.org", "groups": [], "hived_colonies": "other"}}
EOF
echo "auth e2e state written to $(pwd)/$ST"

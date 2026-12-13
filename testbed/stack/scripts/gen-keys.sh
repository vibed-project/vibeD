#!/usr/bin/env bash
# Generate the dev-only mindD PASETO v4 keypair once, into testbed/stack/.local/.
# mindD gets the public half (Helm value); the demo mints tokens with the
# secret half. Never reuse these keys anywhere real.
#
# PASETO v4.public is Ed25519: the secret key is seed||public (64 bytes) and
# the public key is 32 bytes, both hex. That matches `mindctl token
# gen-keypair`, without needing the mindD image to exist yet.
set -euo pipefail

dir="$(cd "$(dirname "$0")/.." && pwd)/.local"
mkdir -p "$dir"
sec="$dir/mindd-paseto.secret.hex"
pub="$dir/mindd-paseto.public.hex"

if [[ -s "$sec" && -s "$pub" ]]; then
  exit 0
fi

# macOS ships LibreSSL, which has no Ed25519; prefer a real OpenSSL.
ossl=""
for c in openssl /opt/homebrew/opt/openssl/bin/openssl /opt/homebrew/opt/openssl@3/bin/openssl /usr/local/opt/openssl/bin/openssl; do
  if command -v "$c" >/dev/null 2>&1 && "$c" genpkey -algorithm ed25519 >/dev/null 2>&1; then ossl="$c"; break; fi
done

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
if [[ -n "$ossl" ]]; then
  "$ossl" genpkey -algorithm ed25519 -outform DER -out "$tmp/key.der"
  "$ossl" pkey -in "$tmp/key.der" -inform DER -pubout -outform DER -out "$tmp/pub.der"
else
  echo "no Ed25519-capable openssl on the host, using one in a container" >&2
  podman run --rm -v "$tmp:/out" docker.io/library/alpine:3 sh -c \
    'apk add -q openssl && openssl genpkey -algorithm ed25519 -outform DER -out /out/key.der &&
     openssl pkey -in /out/key.der -inform DER -pubout -outform DER -out /out/pub.der'
fi
# DER PKCS#8 / SPKI for Ed25519 end with the 32-byte seed / public key.
seed="$(tail -c 32 "$tmp/key.der" | xxd -p -c 64)"
public="$(tail -c 32 "$tmp/pub.der" | xxd -p -c 64)"

umask 077
printf '%s%s\n' "$seed" "$public" >"$sec"
printf '%s\n' "$public" >"$pub"
echo "generated dev mindD keypair in $dir"

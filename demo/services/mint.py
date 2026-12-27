"""Signs a Run token the way hiveD's Keeper does, for chapters/identity.sh.
Standard library only.

  python mint.py kid  <public key hex>
  python mint.py sign <secret key file> <audience> <colony> <agent> <run>

A Run token is PASETO v4.public: Ed25519 over the claims and a footer that
names the key. The chapter signs with the demo's Keeper key, so the token is
as good as one the Keeper made; only its audience differs.
"""

import base64
import datetime as dt
import hashlib
import json
import secrets
import struct
import sys

import ed25519

HEADER = b"v4.public."


def b64(b):
    return base64.urlsafe_b64encode(b).rstrip(b"=").decode()


def pae(*pieces):
    out = struct.pack("<Q", len(pieces))
    for p in pieces:
        out += struct.pack("<Q", len(p)) + p
    return out


def kid(pub_hex):
    return "k-" + hashlib.sha256(bytes.fromhex(pub_hex)).hexdigest()[:16]


def sign(key_file, aud, colony, agent, run):
    raw = bytes.fromhex(open(key_file).read().strip())
    seed, pub = raw[:32], raw[32:] or ed25519.public_key(raw[:32])
    now = dt.datetime.now(dt.timezone.utc).replace(microsecond=0)
    iso = lambda t: t.strftime("%Y-%m-%dT%H:%M:%SZ")
    claims = {"iss": "hived-keeper", "aud": aud, "use": "run", "hive": "vibed-demo", "colony": colony,
              "agent": agent, "agentVersion": "v1", "run": run, "sub": run, "attempt": 1,
              "iat": iso(now), "nbf": iso(now), "exp": iso(now + dt.timedelta(minutes=5)),
              "jti": secrets.token_hex(8)}
    m = json.dumps(claims, separators=(",", ":")).encode()
    f = json.dumps({"kid": kid(pub.hex())}, separators=(",", ":")).encode()
    sig = ed25519.sign(seed, pae(HEADER, m, f, b""))
    return HEADER.decode() + b64(m + sig) + "." + b64(f)


if __name__ == "__main__":
    a = sys.argv[1:]
    print(kid(a[1]) if a[0] == "kid" else sign(*a[1:6]))

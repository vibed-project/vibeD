"""Test helper: python mint.py newkey | sign <secret-hex-file> <claims-json>
[--kid K] [--ttl S] [--age S] | claims <token> | kid <pub-hex>.
sign fills iat/nbf/exp/jti from --ttl (default 600 s) and --age (seconds in the
past the token was issued) unless the claims set them; null removes a claim."""

import datetime as dt
import json
import secrets
import sys

import paseto


def iso(t):
    return t.strftime("%Y-%m-%dT%H:%M:%SZ")


def main(a):
    if a[0] == "newkey":
        sk, pub = paseto.new_key()
        print(json.dumps({"secret": sk, "public": pub, "kid": paseto.kid_of(pub)}))
    elif a[0] == "kid":
        print(paseto.kid_of(a[1]))
    elif a[0] == "claims":
        c, f = paseto.unverified(a[1])
        print(json.dumps({"claims": c, "footer": f}))
    elif a[0] == "sign":
        secret = open(a[1]).read().strip()
        claims = json.loads(a[2])
        opts = dict(zip(a[3::2], a[4::2]))
        now = dt.datetime.now(dt.timezone.utc) - dt.timedelta(seconds=int(opts.get("--age", 0)))
        base = {"iat": iso(now), "nbf": iso(now),
                "exp": iso(now + dt.timedelta(seconds=int(opts.get("--ttl", 600)))),
                "jti": secrets.token_hex(8)}
        base.update(claims)
        base = {k: v for k, v in base.items() if v is not None}
        # Like the Keeper, the footer names the signing key, unless --kid says otherwise
        # ("" for no footer).
        kid = opts.get("--kid", paseto.kid_of(secret[64:]))
        print(paseto.sign(secret, base, kid or None))


if __name__ == "__main__":
    main(sys.argv[1:])

"""PASETO v4.public, as hiveD's Keeper signs it: Ed25519 over PAE, a JSON
footer with the kid. Enough to verify the Keeper's tokens in the test's tool
server, and to sign tokens with keys the test owns for the refusal cases."""

import base64
import hashlib
import json
import struct

from cryptography.hazmat.primitives.asymmetric.ed25519 import (
    Ed25519PrivateKey,
    Ed25519PublicKey,
)

HEADER = b"v4.public."


def _b64e(b):
    return base64.urlsafe_b64encode(b).rstrip(b"=").decode()


def _b64d(s):
    return base64.urlsafe_b64decode(s + "=" * (-len(s) % 4))


def _pae(*pieces):
    out = struct.pack("<Q", len(pieces))
    for p in pieces:
        out += struct.pack("<Q", len(p)) + p
    return out


def kid_of(pub_hex):
    return "k-" + hashlib.sha256(bytes.fromhex(pub_hex)).hexdigest()[:16]


def new_key():
    """A key in the Keeper's file format: hex of seed || public key."""
    sk = Ed25519PrivateKey.generate()
    from cryptography.hazmat.primitives import serialization as s

    seed = sk.private_bytes(s.Encoding.Raw, s.PrivateFormat.Raw, s.NoEncryption())
    pub = sk.public_key().public_bytes(s.Encoding.Raw, s.PublicFormat.Raw)
    return (seed + pub).hex(), pub.hex()


def sign(secret_hex, claims, kid=None):
    raw = bytes.fromhex(secret_hex.strip())
    sk = Ed25519PrivateKey.from_private_bytes(raw[:32])
    if kid is None:
        kid = kid_of(raw[32:].hex())
    m = json.dumps(claims, separators=(",", ":")).encode()
    f = json.dumps({"kid": kid}, separators=(",", ":")).encode()
    sig = sk.sign(_pae(HEADER, m, f, b""))
    return HEADER.decode() + _b64e(m + sig) + "." + _b64e(f)


def unverified(token):
    """Claims and footer without checking anything: for reading what a
    captured token says."""
    body, _, foot = token[len(HEADER):].partition(".")
    raw = _b64d(body)
    return json.loads(raw[:-64]), json.loads(_b64d(foot)) if foot else {}


def verify(token, keys):
    """keys: {kid: public key hex}. Returns the claims or raises ValueError."""
    if not token.startswith(HEADER.decode()):
        raise ValueError("not a v4.public token")
    body, _, foot = token[len(HEADER):].partition(".")
    raw, f = _b64d(body), _b64d(foot) if foot else b""
    m, sig = raw[:-64], raw[-64:]
    kid = json.loads(f).get("kid") if f else None
    if kid not in keys:
        raise ValueError("unknown kid %r" % kid)
    try:
        Ed25519PublicKey.from_public_bytes(bytes.fromhex(keys[kid])).verify(
            sig, _pae(HEADER, m, f, b"")
        )
    except Exception:
        raise ValueError("bad signature")
    return json.loads(m)

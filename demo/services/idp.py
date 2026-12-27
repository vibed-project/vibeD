"""A demo-only OpenID provider for StewarD's shared mode. Standard library only.

StewarD in shared mode signs people in with OIDC. This provider knows one
person, Ada, and signs her in without a password: whoever asks is Ada. It
answers the authorization code flow with PKCE, which is all StewarD uses, and
signs ID tokens with an Ed25519 key it makes at every start (EdDSA).

  GET  /.well-known/openid-configuration
  GET  /jwks
  GET  /authorize    redirects back at once, with a code for Ada
  POST /token
  GET  /healthz

It shares StewarD's network namespace, so StewarD reaches it on the loopback
address, which is the one place shared mode accepts an OIDC issuer without
TLS.
"""

import base64
import hashlib
import json
import os
import secrets
import time
import urllib.parse
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

import ed25519

ISSUER = os.environ.get("IDP_ISSUER", "http://127.0.0.1:8916")
PORT = int(ISSUER.rsplit(":", 1)[1])
USER = {"sub": "ada-0001", "name": "ada", "email": "ada@example.org", "groups": ["steward-admins"]}
SEED = secrets.token_bytes(32)
PUB = ed25519.public_key(SEED)
KID = "demo-" + hashlib.sha256(PUB).hexdigest()[:8]
CODES = {}


def b64(b):
    return base64.urlsafe_b64encode(b).rstrip(b"=").decode()


def id_token(client_id, nonce):
    now = int(time.time())
    claims = {"iss": ISSUER, "aud": client_id, "iat": now, "nbf": now, "exp": now + 900, **USER}
    if nonce:
        claims["nonce"] = nonce
    head = b64(json.dumps({"alg": "EdDSA", "typ": "JWT", "kid": KID}).encode())
    body = b64(json.dumps(claims).encode())
    return f"{head}.{body}.{b64(ed25519.sign(SEED, f'{head}.{body}'.encode()))}"


class Handler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, *args):
        pass

    def send(self, status, body=None, location=None):
        data = json.dumps(body).encode() if body is not None else b""
        self.send_response(status)
        if location:
            self.send_header("Location", location)
        if body is not None:
            self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def do_GET(self):
        u = urllib.parse.urlparse(self.path)
        q = dict(urllib.parse.parse_qsl(u.query))
        if u.path == "/.well-known/openid-configuration":
            return self.send(200, {
                "issuer": ISSUER,
                "authorization_endpoint": ISSUER + "/authorize",
                "token_endpoint": ISSUER + "/token",
                "jwks_uri": ISSUER + "/jwks",
                "response_types_supported": ["code"],
                "subject_types_supported": ["public"],
                "id_token_signing_alg_values_supported": ["EdDSA"],
                "code_challenge_methods_supported": ["S256"],
                "scopes_supported": ["openid", "profile", "email"],
            })
        if u.path == "/jwks":
            return self.send(200, {"keys": [{"kty": "OKP", "crv": "Ed25519", "use": "sig", "alg": "EdDSA",
                                             "kid": KID, "x": b64(PUB)}]})
        if u.path == "/authorize" and "redirect_uri" in q:
            code = secrets.token_urlsafe(16)
            CODES[code] = (q.get("client_id"), q.get("nonce"), q.get("code_challenge"))
            sep = "&" if "?" in q["redirect_uri"] else "?"
            back = q["redirect_uri"] + sep + urllib.parse.urlencode({"code": code, "state": q.get("state", "")})
            return self.send(302, location=back)
        if u.path == "/healthz":
            return self.send(200, {"ok": True})
        self.send(404, {"error": "not_found"})

    def do_POST(self):
        n = int(self.headers.get("Content-Length") or 0)
        f = dict(urllib.parse.parse_qsl(self.rfile.read(n).decode()))
        if self.path != "/token" or f.get("grant_type") != "authorization_code":
            return self.send(400, {"error": "unsupported_grant_type"})
        got = CODES.pop(f.get("code"), None)
        if not got:
            return self.send(400, {"error": "invalid_grant"})
        client_id, nonce, challenge = got
        if challenge and b64(hashlib.sha256(f.get("code_verifier", "").encode()).digest()) != challenge:
            return self.send(400, {"error": "invalid_grant"})
        token = id_token(client_id, nonce)
        self.send(200, {"access_token": token, "id_token": token, "token_type": "Bearer", "expires_in": 900})


if __name__ == "__main__":
    ThreadingHTTPServer(("0.0.0.0", PORT), Handler).serve_forever()

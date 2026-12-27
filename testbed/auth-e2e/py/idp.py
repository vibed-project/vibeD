"""A test OpenID provider: discovery, JWKS (RS256), authorization code with
PKCE, device code, password and refresh grants. Nobody types a password: the
user is whoever /_control/user last named (or login_hint). For tests only."""

import base64
import hashlib
import json
import os
import secrets
import ssl
import time
import urllib.parse
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

from cryptography.hazmat.primitives import hashes, serialization
from cryptography.hazmat.primitives.asymmetric import padding, rsa

ISSUER = os.environ.get("IDP_ISSUER", "https://idp:8443")
USERS = json.loads(os.environ["IDP_USERS"])  # name -> extra claims, must have sub
KEY = rsa.generate_private_key(public_exponent=65537, key_size=2048)
KID = "idp-1"
state = {"user": os.environ.get("IDP_DEFAULT_USER", next(iter(USERS))), "codes": {}, "devices": {}}


def b64(b):
    return base64.urlsafe_b64encode(b).rstrip(b"=").decode()


def jwt(claims):
    head = b64(json.dumps({"alg": "RS256", "typ": "JWT", "kid": KID}).encode())
    body = b64(json.dumps(claims).encode())
    sig = KEY.sign(f"{head}.{body}".encode(), padding.PKCS1v15(), hashes.SHA256())
    return f"{head}.{body}.{b64(sig)}"


def tokens(user, client_id, nonce=None, scope="openid"):
    now = int(time.time())
    claims = {"iss": ISSUER, "aud": client_id, "iat": now, "nbf": now, "exp": now + 900}
    claims.update(USERS[user])
    claims.setdefault("name", user)
    if nonce:
        claims["nonce"] = nonce
    idt = jwt(claims)
    return {
        "access_token": idt,
        "id_token": idt,
        "token_type": "Bearer",
        "expires_in": 900,
        "refresh_token": f"rt.{user}.{client_id}",
        "scope": scope,
    }


def jwks():
    n = KEY.public_key().public_numbers()
    i2b = lambda i: i.to_bytes((i.bit_length() + 7) // 8, "big")
    return {"keys": [{"kty": "RSA", "use": "sig", "alg": "RS256", "kid": KID,
                      "n": b64(i2b(n.n)), "e": b64(i2b(n.e))}]}


class H(BaseHTTPRequestHandler):
    def log_message(self, fmt, *a):
        print("idp", self.command, self.path.split("?")[0], flush=True)

    def send(self, code, body=None, headers=()):
        self.send_response(code)
        for k, v in headers:
            self.send_header(k, v)
        data = b""
        if body is not None:
            data = json.dumps(body).encode()
            self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def form(self):
        n = int(self.headers.get("Content-Length") or 0)
        f = dict(urllib.parse.parse_qsl(self.rfile.read(n).decode()))
        auth = self.headers.get("Authorization", "")
        if auth.startswith("Basic "):
            cid, _, _ = base64.b64decode(auth[6:]).decode().partition(":")
            f.setdefault("client_id", urllib.parse.unquote(cid))
        return f

    def do_GET(self):
        u = urllib.parse.urlparse(self.path)
        q = dict(urllib.parse.parse_qsl(u.query))
        if u.path == "/.well-known/openid-configuration":
            return self.send(200, {
                "issuer": ISSUER,
                "authorization_endpoint": ISSUER + "/authorize",
                "token_endpoint": ISSUER + "/token",
                "device_authorization_endpoint": ISSUER + "/device/code",
                "jwks_uri": ISSUER + "/jwks",
                "userinfo_endpoint": ISSUER + "/userinfo",
                "response_types_supported": ["code"],
                "subject_types_supported": ["public"],
                "id_token_signing_alg_values_supported": ["RS256"],
                "code_challenge_methods_supported": ["S256"],
                "grant_types_supported": ["authorization_code", "refresh_token", "password",
                                          "urn:ietf:params:oauth:grant-type:device_code"],
                "scopes_supported": ["openid", "profile", "email", "groups", "offline_access"],
            })
        if u.path == "/jwks":
            return self.send(200, jwks())
        if u.path == "/authorize":
            user = q.get("login_hint") or state["user"]
            code = secrets.token_urlsafe(16)
            state["codes"][code] = (user, q.get("client_id"), q.get("nonce"), q.get("code_challenge"))
            sep = "&" if "?" in q["redirect_uri"] else "?"
            loc = q["redirect_uri"] + sep + urllib.parse.urlencode({"code": code, "state": q.get("state", "")})
            return self.send(302, None, [("Location", loc)])
        if u.path == "/_control/user":
            if q.get("name") in USERS:
                state["user"] = q["name"]
            return self.send(200, {"user": state["user"]})
        if u.path == "/healthz":
            return self.send(200, {"ok": True})
        self.send(404, {"error": "not_found"})

    def do_POST(self):
        u = urllib.parse.urlparse(self.path)
        f = self.form()
        if u.path == "/device/code":
            dc, uc = secrets.token_urlsafe(16), secrets.token_hex(3).upper()
            state["devices"][dc] = (state["user"], f.get("client_id"))  # approved at once
            return self.send(200, {"device_code": dc, "user_code": uc,
                                   "verification_uri": ISSUER + "/device",
                                   "verification_uri_complete": ISSUER + "/device?user_code=" + uc,
                                   "expires_in": 300, "interval": 1})
        if u.path != "/token":
            return self.send(404, {"error": "not_found"})
        g, cid = f.get("grant_type"), f.get("client_id")
        if g == "authorization_code":
            got = state["codes"].pop(f.get("code"), None)
            if not got:
                return self.send(400, {"error": "invalid_grant"})
            user, ccid, nonce, chal = got
            if chal:
                v = b64(hashlib.sha256(f.get("code_verifier", "").encode()).digest())
                if v != chal:
                    return self.send(400, {"error": "invalid_grant", "error_description": "pkce"})
            return self.send(200, tokens(user, ccid or cid, nonce))
        if g == "urn:ietf:params:oauth:grant-type:device_code":
            got = state["devices"].get(f.get("device_code"))
            if not got:
                return self.send(400, {"error": "expired_token"})
            return self.send(200, tokens(got[0], got[1] or cid))
        if g == "password":
            if f.get("username") not in USERS:
                return self.send(400, {"error": "invalid_grant"})
            return self.send(200, tokens(f["username"], cid))
        if g == "refresh_token":
            _, user, rcid = (f.get("refresh_token") or "..").split(".", 2)
            return self.send(200, tokens(user, rcid))
        self.send(400, {"error": "unsupported_grant_type"})


if __name__ == "__main__":
    srv = ThreadingHTTPServer(("0.0.0.0", 8443), H)
    ctx = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
    ctx.load_cert_chain(os.environ["TLS_CERT"], os.environ["TLS_KEY"])
    srv.socket = ctx.wrap_socket(srv.socket, server_side=True)
    print("idp on", ISSUER, flush=True)
    srv.serve_forever()

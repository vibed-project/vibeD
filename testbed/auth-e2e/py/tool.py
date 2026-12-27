"""An MCP tool server that checks hiveD Run tokens the way ADR-0003 says a tool
must: Authorization: Bearer, PASETO v4.public signed by a trusted Keeper key,
iss hived-keeper, use run, our hive, exp/nbf with 60 s skew, and aud exactly
tool:<colony>/<tool>, where /mcp/<colony>/<tool> is the path it was called on.

  whoami          what the token said, or why it was refused
  list_feedback   needs a valid token; refuses otherwise
  publish_report  needs a valid token

/_control/seen lists every call with its verdict and the raw token, so the test
can replay a real token against other services. Test only."""

import datetime as dt
import json
import os
import threading
import urllib.request
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

import paseto

KEYS_URL = os.environ["KEYS_URL"]
HIVE = os.environ["HIVE"]
SEEN, LOCK, KEYS = [], threading.Lock(), {}
NONE = {"type": "object", "properties": {}}
TOOLS = [
    {"name": "whoami", "description": "Who is calling, as the Run token says.", "inputSchema": NONE},
    {"name": "list_feedback", "description": "List this week's customer feedback.", "inputSchema": NONE},
    {"name": "publish_report", "description": "Publish a report.",
     "inputSchema": {"type": "object", "properties": {"title": {"type": "string"}}}},
]


def keys():
    if not KEYS:
        with urllib.request.urlopen(KEYS_URL, timeout=5) as r:
            for k in json.load(r)["keys"]:
                KEYS[k["kid"]] = k["public_key_hex"]
    return KEYS


def ts(v):
    return dt.datetime.fromisoformat(v.replace("Z", "+00:00"))


def check(auth, audience):
    if not auth:
        return None, "no credential"
    if not auth.startswith("Bearer "):
        return None, "refused: not a bearer token"
    try:
        c = paseto.verify(auth[7:], keys())
    except ValueError as e:
        return None, "refused: %s" % e
    now, skew = dt.datetime.now(dt.timezone.utc), dt.timedelta(seconds=60)
    if c.get("iss") != "hived-keeper":
        return None, "refused: issuer"
    if c.get("use") != "run":
        return None, "refused: not a run token"
    if c.get("hive") != HIVE:
        return None, "refused: another hive"
    if c.get("aud") != audience:
        return None, "refused: audience %r, want %r" % (c.get("aud"), audience)
    if ts(c["exp"]) < now - skew or ts(c["nbf"]) > now + skew:
        return None, "refused: time"
    return c, "ok"


class H(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, *a):
        pass

    def answer(self, status, body=None):
        data = b"" if body is None else json.dumps(body).encode()
        self.send_response(status)
        if data:
            self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def do_GET(self):
        if self.path == "/healthz":
            return self.answer(200, {"ok": True})
        if self.path == "/_control/seen":
            with LOCK:
                return self.answer(200, SEEN)
        self.answer(405)

    def do_DELETE(self):
        with LOCK:
            SEEN.clear()
        self.answer(200, {})

    def do_POST(self):
        parts = self.path.strip("/").split("/")  # mcp/<colony>/<tool>
        audience = "tool:%s/%s" % (parts[1], parts[2]) if len(parts) == 3 else "?"
        req = json.loads(self.rfile.read(int(self.headers.get("Content-Length") or 0)))
        if "id" not in req:
            return self.answer(202)
        auth = self.headers.get("Authorization", "")
        claims, verdict = check(auth, audience)
        m, p = req.get("method"), req.get("params") or {}
        with LOCK:
            SEEN.append({"path": self.path, "method": m, "tool": p.get("name"), "verdict": verdict,
                         "token": auth[7:] if auth.startswith("Bearer ") else auth})
        reply = {"jsonrpc": "2.0", "id": req["id"]}
        if m == "initialize":
            reply["result"] = {"protocolVersion": "2025-06-18", "capabilities": {"tools": {}},
                               "serverInfo": {"name": "authtool", "version": "1"}}
        elif m == "ping":
            reply["result"] = {}
        elif m == "tools/list":
            reply["result"] = {"tools": TOOLS}
        elif m == "tools/call":
            name = p.get("name")
            if name == "whoami":
                out = {"authenticated": claims is not None, "reason": verdict}
                if claims:
                    out.update({k: claims.get(k) for k in
                                ("hive", "colony", "agent", "run", "attempt", "aud",
                                 "onBehalfOf", "onBehalfOfIss")})
            elif claims is None:
                out = {"error": "unauthenticated: " + verdict}
            elif name == "list_feedback":
                out = {"feedback": [{"topic": "Invoices", "rating": 2, "email": "jane.doe@example.org"},
                                    {"topic": "Delivery", "rating": 5}]}
            else:
                out = {"published": p.get("arguments", {}).get("title", "")}
            reply["result"] = {"content": [{"type": "text", "text": json.dumps(out)}],
                               "structuredContent": out, "isError": "error" in out}
        else:
            reply["error"] = {"code": -32601, "message": "unknown method"}
        self.answer(200, reply)


if __name__ == "__main__":
    print("tool ready", flush=True)
    ThreadingHTTPServer(("0.0.0.0", 9000), H).serve_forever()

"""A stub AuthZEN PDP (evaluation and evaluations). Rules are set over
/_control/rules: a list of {"action":..., "resource_type":..., "resource_id":...,
"subject_id":...} matchers (missing fields match anything) that deny. Modes:
allow (apply the rules), down (close the connection), hang, garbage, status.
Every request is recorded at /_control/log. Serves TLS when TLS_CERT is set."""

import json
import os
import ssl
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

state = {"mode": "allow", "rules": [], "log": []}


def denied(subject, action, resource):
    for r in state["rules"]:
        if all([
            r.get("action") in (None, action.get("name")),
            r.get("resource_type") in (None, resource.get("type")),
            r.get("resource_id") in (None, resource.get("id")),
            r.get("subject_id") in (None, subject.get("id")),
        ]):
            return r.get("reason", "denied by the test PDP")
    return None


def decide(req, default=None):
    default = default or {}
    s = req.get("subject") or default.get("subject") or {}
    a = req.get("action") or default.get("action") or {}
    r = req.get("resource") or default.get("resource") or {}
    why = denied(s, a, r)
    state["log"].append({"t": time.time(), "subject": s, "action": a, "resource": r,
                         "decision": why is None})
    if why is None:
        return {"decision": True}
    return {"decision": False, "context": {"reason": why, "reason_user": why}}


class H(BaseHTTPRequestHandler):
    def log_message(self, *a):
        pass

    def send(self, code, body):
        data = json.dumps(body).encode() if not isinstance(body, bytes) else body
        self.send_response(code)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def body(self):
        n = int(self.headers.get("Content-Length") or 0)
        return json.loads(self.rfile.read(n) or b"{}")

    def do_GET(self):
        if self.path == "/_control/log":
            return self.send(200, state["log"])
        if self.path == "/healthz":
            return self.send(200, {"ok": True})
        self.send(404, {})

    def do_POST(self):
        if self.path == "/_control/rules":
            b = self.body()
            state["rules"] = b.get("rules", [])
            state["mode"] = b.get("mode", "allow")
            if b.get("clear_log"):
                state["log"] = []
            return self.send(200, {"mode": state["mode"], "rules": state["rules"]})
        req = self.body()
        mode = state["mode"]
        if mode == "down":
            self.close_connection = True
            self.connection.close()
            return
        if mode == "hang":
            time.sleep(60)
        if mode == "garbage":
            return self.send(200, b'{"decision":"yes"}')
        if mode == "status":
            return self.send(500, {"error": "pdp broken"})
        if self.path == "/access/v1/evaluation":
            return self.send(200, decide(req))
        if self.path == "/access/v1/evaluations":
            evs = req.get("evaluations") or []
            return self.send(200, {"evaluations": [decide(e, req) for e in evs]})
        self.send(404, {})


if __name__ == "__main__":
    import threading
    # Plain HTTP on 8080 too, for clients that cannot trust a private CA.
    threading.Thread(target=ThreadingHTTPServer(("0.0.0.0", 8080), H).serve_forever, daemon=True).start()
    srv = ThreadingHTTPServer(("0.0.0.0", 8443), H)
    if os.environ.get("TLS_CERT"):
        ctx = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
        ctx.load_cert_chain(os.environ["TLS_CERT"], os.environ["TLS_KEY"])
        srv.socket = ctx.wrap_socket(srv.socket, server_side=True)
    print("pdp ready", flush=True)
    srv.serve_forever()

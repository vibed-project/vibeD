"""A scripted OpenAI-compatible model for the auth chapter. It calls every
tool it is offered once, in order, then answers with a JSON object of what
each tool returned, so the test reads every tool's verdict from the Run's
output. /_control/requests records what reached it, including the
Authorization header routeD sent upstream (it must be routeD's upstream key,
never a Run token)."""

import json
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

LOG, LOCK = [], threading.Lock()


def args_for(name):
    if name.endswith("__resolve"):
        return {"purpose": "auth e2e"}
    if name.endswith("__publish_report"):
        return {"title": "auth e2e"}
    return {}


def step(messages, tools):
    called, results = {}, {}
    for m in messages:
        for c in m.get("tool_calls") or []:
            called[c["id"]] = c["function"]["name"]
        if m.get("role") == "tool":
            content = m.get("content") or ""
            if isinstance(content, list):
                content = "".join(p.get("text", "") for p in content)
            results[called.get(m.get("tool_call_id"), "?")] = content[:2000]
    for t in tools:
        n = t["function"]["name"]
        if n not in called.values():
            return n, args_for(n)
    return None, json.dumps(results)


class H(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, *a):
        pass

    def answer(self, code, body):
        data = json.dumps(body).encode()
        self.send_response(code)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def do_GET(self):
        if self.path == "/healthz":
            return self.answer(200, {"ok": True})
        if self.path == "/_control/requests":
            with LOCK:
                return self.answer(200, LOG)
        self.answer(404, {})

    def do_DELETE(self):
        with LOCK:
            LOG.clear()
        self.answer(200, {})

    def do_POST(self):
        raw = self.rfile.read(int(self.headers.get("Content-Length") or 0))
        req = json.loads(raw or b"{}")
        auth = self.headers.get("Authorization", "")
        with LOCK:
            LOG.append({"model": req.get("model"), "authorization": auth,
                        "run_token_seen": "v4.public." in auth or b"v4.public." in raw})
        msgs, tools = req.get("messages", []), req.get("tools") or []
        name, value = step(msgs, tools) if tools else (None, "ok")
        msg = {"role": "assistant", "content": value if name is None else None}
        if name:
            msg["tool_calls"] = [{"id": "call_%d" % len(msgs), "type": "function",
                                  "function": {"name": name, "arguments": json.dumps(value)}}]
        self.answer(200, {"id": "x", "object": "chat.completion", "created": int(time.time()),
                          "model": req.get("model"),
                          "choices": [{"index": 0, "message": msg,
                                       "finish_reason": "tool_calls" if name else "stop"}],
                          "usage": {"prompt_tokens": 1, "completion_tokens": 1, "total_tokens": 2}})


if __name__ == "__main__":
    ThreadingHTTPServer(("0.0.0.0", 4000), H).serve_forever()

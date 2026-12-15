"""A small MCP server for the demo: Acme's customer feedback. Standard library only.

  list_feedback      this week's messages, with customers' names and addresses
  delete_feedback    a tool the demo's Policy denies
  publish_report     stands in for vibeD when hiveD runs alone; a Policy holds it

GET /_control/calls lists the calls that really arrived, so the demo can show
that a denied call never did and an approved one did once.
"""

import json
import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

# Invented people; example.org is reserved for documentation.
FEEDBACK = [
    {"customer": "Jane Doe", "email": "jane.doe@example.org", "topic": "Invoices", "rating": 2,
     "text": "My invoice arrived twice. Please call me on +49 30 901820."},
    {"customer": "Ali Yilmaz", "email": "ali.yilmaz@example.org", "topic": "Delivery", "rating": 5,
     "text": "Arrived a day early, thank you!"},
    {"customer": "Marie Dupont", "email": "marie.dupont@example.org", "topic": "Invoices", "rating": 1,
     "text": "Refund to DE89 3704 0044 0532 0130 00 is still missing."},
    {"customer": "Tom Smith", "email": "tom.smith@example.org", "topic": "Delivery", "rating": 4,
     "text": "Good, but the box was damaged."},
    {"customer": "Eva Novak", "email": "eva.novak@example.org", "topic": "Support", "rating": 4,
     "text": "Friendly answer within an hour."},
]
NONE = {"type": "object", "properties": {}}
TOOLS = [
    {"name": "list_feedback", "description": "List this week's customer feedback.", "inputSchema": NONE},
    {"name": "delete_feedback", "description": "Delete all customer feedback.", "inputSchema": NONE},
    {"name": "publish_report", "description": "Publish a report.",
     "inputSchema": {"type": "object", "properties": {"title": {"type": "string"}}, "required": ["title"]}},
]
CALLS, LOCK = [], threading.Lock()


def call(name, arguments):
    if name == "list_feedback":
        return {"feedback": FEEDBACK}
    if name == "delete_feedback":
        return {"deleted": len(FEEDBACK)}
    if name == "publish_report":
        return {"published": arguments.get("title", "")}
    return None


def dispatch(request):
    method, params = request.get("method"), request.get("params") or {}
    if method == "initialize":
        return {"protocolVersion": "2025-06-18", "capabilities": {"tools": {}},
                "serverInfo": {"name": "feedback", "version": "1"}}
    if method == "ping":
        return {}
    if method == "tools/list":
        return {"tools": TOOLS}
    if method == "tools/call":
        with LOCK:
            CALLS.append(params.get("name"))
        result = call(params.get("name"), params.get("arguments") or {})
        if result is not None:
            return {"content": [{"type": "text", "text": json.dumps(result)}], "structuredContent": result}
    return None


class Handler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, *args):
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
        if self.path == "/_control/calls":
            with LOCK:
                return self.answer(200, CALLS)
        self.answer(405)

    def do_DELETE(self):
        if self.path == "/_control/calls":
            with LOCK:
                CALLS.clear()
        self.answer(200, {"ok": True})

    def do_POST(self):
        request = json.loads(self.rfile.read(int(self.headers.get("Content-Length") or 0)))
        if "id" not in request:
            return self.answer(202)
        result = dispatch(request)
        reply = {"jsonrpc": "2.0", "id": request["id"]}
        if result is None:
            reply["error"] = {"code": -32601, "message": f"unknown method or tool: {request.get('method')}"}
        else:
            reply["result"] = result
        self.answer(200, reply)


if __name__ == "__main__":
    ThreadingHTTPServer(("0.0.0.0", 9000), Handler).serve_forever()

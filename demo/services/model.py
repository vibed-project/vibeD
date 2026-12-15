"""A scripted, OpenAI-compatible model for the demo. Standard library only.

It calls no model. It answers chat completions the way a tool-calling model
would for the demo's one agent, and it depends only on the request, so a Run
that resumes from a checkpoint gets the same continuation.

  POST   /v1/chat/completions   the scripted answer
  GET    /_control/requests     what arrived: the model name, whether customer data was in it, x-routed-* headers
  DELETE /_control/requests     forget it
  GET    /healthz

DELAY_SECONDS slows every scripted agent step down, which leaves time to kill
the agent's Cell in the middle of a Run.
"""

import html
import json
import os
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

DELAY = float(os.environ.get("DELAY_SECONDS", "3"))
LOG, LOCK = [], threading.Lock()


def text_of(message):
    content = message.get("content") or ""
    if isinstance(content, list):
        return "".join(p.get("text", "") for p in content)
    return content


def find(value, key):
    """The first value of `key` anywhere in a JSON document, also inside
    strings that hold JSON themselves (MCP text content)."""
    if isinstance(value, str) and value.lstrip()[:1] in ("{", "["):
        try:
            value = json.loads(value)
        except ValueError:
            return None
    if isinstance(value, dict):
        if key in value:
            return value[key]
        value = list(value.values())
    if isinstance(value, list):
        for item in value:
            found = find(item, key)
            if found is not None:
                return found
    return None


def tool_results(messages):
    """{tool name: content of its latest result}"""
    names, results = {}, {}
    for m in messages:
        for call in m.get("tool_calls") or []:
            names[call["id"]] = call["function"]["name"]
        if m.get("role") == "tool":
            results[names.get(m.get("tool_call_id"), "")] = text_of(m)
    return results


def page(profile, feedback):
    """The report. Its form follows the user's profile: a table or a list, the
    numbers first or last. It never repeats a customer's name or address."""
    wishes = " ".join(e["value"]["text"].lower() for e in profile)
    topics = {}
    for item in feedback:
        n, total = topics.get(item["topic"], (0, 0))
        topics[item["topic"]] = (n + 1, total + item["rating"])
    rows = sorted(topics.items(), key=lambda t: -t[1][0])
    average = sum(i["rating"] for i in feedback) / max(len(feedback), 1)
    numbers = f"<p class=n><b>{len(feedback)}</b> messages, average rating <b>{average:.1f}</b> of 5</p>"
    if "table" in wishes:
        body = "<table><tr><th>Topic<th>Messages<th>Average rating</tr>" + "".join(
            f"<tr><td>{html.escape(t)}<td>{n}<td>{s / n:.1f}</tr>" for t, (n, s) in rows) + "</table>"
    else:
        body = "<ul>" + "".join(
            f"<li>{html.escape(t)}: {n} messages, {s / n:.1f} of 5</li>" for t, (n, s) in rows) + "</ul>"
    parts = [numbers, body] if "numbers" in wishes else [body, numbers]
    rules = "".join(f"<li>{html.escape(e['value']['text'])}</li>" for e in profile) or "<li>no profile delivered</li>"
    return (
        "<!doctype html><meta charset=utf-8><title>Customer feedback</title>"
        "<style>body{font:16px/1.5 system-ui;max-width:42rem;margin:3rem auto;padding:0 1rem}"
        "table{border-collapse:collapse;width:100%}td,th{border-bottom:1px solid #ccc;padding:.4rem;text-align:left}"
        ".n{font-size:1.3rem}footer{color:#666;margin-top:3rem;font-size:.9rem}</style>"
        "<h1>Customer feedback</h1>" + "".join(parts) +
        "<footer>Written by the agent report-writer, following its user's profile:<ul>" + rules + "</ul></footer>")


def agent_step(messages, tools):
    """The next step of report-writer: profile, feedback, publish, answer."""
    done = tool_results(messages)
    names = [t["function"]["name"] for t in tools]

    def tool(suffix):
        return next((n for n in names if n.endswith("__" + suffix)), None)

    resolve, fetch, deploy = tool("resolve"), tool("list_feedback"), tool("deploy_artifact")
    if resolve and resolve not in done:
        return resolve, {"purpose": "write the weekly customer feedback report"}
    if fetch and fetch not in done:
        return fetch, {}
    if deploy and deploy not in done:
        profile = find(done.get(resolve, ""), "entries") or []
        feedback = find(done.get(fetch, ""), "feedback") or []
        return deploy, {"name": "feedback-report", "files": {"index.html": page(profile, feedback)}}
    url = find(done.get(deploy, ""), "url")
    if url:
        return None, f"The report is published at {url}"
    return None, "The report was not published: " + done.get(deploy, "no tool to publish with")[:300]


class Handler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, *args):
        pass

    def answer(self, status, body):
        data = json.dumps(body).encode()
        self.send_response(status)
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
        self.answer(404, {"error": {"message": "not found"}})

    def do_DELETE(self):
        with LOCK:
            LOG.clear()
        self.answer(200, {"ok": True})

    def do_POST(self):
        raw = self.rfile.read(int(self.headers.get("Content-Length") or 0))
        if self.path != "/v1/chat/completions":
            return self.answer(404, {"error": {"message": "not found"}})
        request = json.loads(raw)
        messages, tools = request.get("messages", []), request.get("tools") or []
        with LOCK:
            LOG.append({
                "model": request.get("model"),
                "messages": len(messages),
                # The demo's invented customers all have example.org addresses.
                "customer_data": b"@example.org" in raw,
                "routed_headers": [k.lower() for k in self.headers if k.lower().startswith("x-routed-")],
            })
        if tools:
            time.sleep(DELAY)
            name, value = agent_step(messages, tools)
        else:
            name, value = None, f"(scripted answer from {request.get('model')})"
        message = {"role": "assistant", "content": value if name is None else None}
        if name:
            message["tool_calls"] = [{"id": f"call_{len(messages)}", "type": "function",
                                      "function": {"name": name, "arguments": json.dumps(value)}}]
        used, wrote = len(raw) // 4, len(json.dumps(message)) // 4
        self.answer(200, {
            "id": f"chatcmpl-demo-{len(messages)}", "object": "chat.completion", "created": int(time.time()),
            "model": request.get("model"),
            "choices": [{"index": 0, "message": message, "finish_reason": "tool_calls" if name else "stop"}],
            "usage": {"prompt_tokens": used, "completion_tokens": wrote, "total_tokens": used + wrote},
        })


if __name__ == "__main__":
    ThreadingHTTPServer(("0.0.0.0", 4000), Handler).serve_forever()

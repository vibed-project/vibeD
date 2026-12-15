"""Demo-only doors to StewarD. Standard library only.

StewarD's local mode listens on loopback only, and hiveD's Tool Broker sends
no credentials to tool servers yet (hiveD ADR-0007). This proxy shares
StewarD's network namespace and bridges both:

  :7476   for you: web UI and REST API, passed through unchanged
  :7475   for hiveD's Keeper: /mcp only, with the client key the user issued
          for report-writer added. Whoever can reach this port is that agent,
          so it is never published to the host.
"""

import http.client
import os
import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

KEY_FILE = os.environ.get("KEY_FILE", "/run/demo/steward-agent.key")
HOP = {"connection", "keep-alive", "transfer-encoding", "content-length", "te", "trailer", "upgrade"}


class Handler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"
    as_agent = False

    def log_message(self, *args):
        pass

    def refuse(self, status, text):
        self.send_response(status)
        self.send_header("Content-Length", str(len(text)))
        self.end_headers()
        self.wfile.write(text.encode())

    def forward(self):
        headers = {k: v for k, v in self.headers.items() if k.lower() not in HOP}
        if self.as_agent:
            if self.path != "/mcp" or self.command not in ("POST", "DELETE"):
                return self.refuse(405, "only POST /mcp")
            headers = {k: v for k, v in headers.items() if k.lower() not in ("host", "authorization")}
            headers["Host"] = "127.0.0.1:7474"
            try:
                with open(KEY_FILE) as f:
                    headers["Authorization"] = "Bearer " + f.read().strip()
            except FileNotFoundError:
                pass  # no key yet: StewarD answers "denied" and records it
        body = self.rfile.read(int(self.headers.get("Content-Length") or 0))
        upstream = http.client.HTTPConnection("127.0.0.1", 7474, timeout=60)
        try:
            upstream.request(self.command, self.path, body or None, headers)
            reply = upstream.getresponse()
            data = reply.read()
        except OSError as e:
            return self.refuse(502, f"StewarD is not reachable: {e}")
        finally:
            upstream.close()
        self.send_response(reply.status)
        for k, v in reply.getheaders():
            if k.lower() not in HOP:
                self.send_header(k, v)
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    do_GET = do_POST = do_PUT = do_PATCH = do_DELETE = forward


class AgentHandler(Handler):
    as_agent = True


if __name__ == "__main__":
    threading.Thread(target=ThreadingHTTPServer(("0.0.0.0", 7475), AgentHandler).serve_forever, daemon=True).start()
    ThreadingHTTPServer(("0.0.0.0", 7476), Handler).serve_forever()

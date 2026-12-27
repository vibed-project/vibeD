"""Passes TCP connections on to one address. Standard library only.

  python forward.py <listen port> <target host> <target port>

The identity chapter runs it in kind, behind the Services hived-keeper and
mind in the namespace hived: vibeD lets a job reach only Pods that a Service
it names selects, and the Keeper and mindD are containers outside the
cluster.
"""

import socket
import sys
import threading


def pipe(src, dst):
    try:
        while data := src.recv(65536):
            dst.sendall(data)
    except OSError:
        pass
    try:
        dst.shutdown(socket.SHUT_WR)
    except OSError:
        pass


def main(port, host, target_port):
    server = socket.create_server(("0.0.0.0", int(port)), backlog=64)
    while True:
        client, _ = server.accept()
        try:
            upstream = socket.create_connection((host, int(target_port)), timeout=10)
            upstream.settimeout(None)
        except OSError:
            client.close()
            continue
        threading.Thread(target=pipe, args=(client, upstream), daemon=True).start()
        threading.Thread(target=pipe, args=(upstream, client), daemon=True).start()


if __name__ == "__main__":
    main(*sys.argv[1:4])

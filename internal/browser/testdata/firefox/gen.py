"""Write real Firefox profiles with Firefox itself, driven over Marionette.

    empty/  Firefox started on a new profile and quit, nothing visited
    large/  localStorage on three sites, about 10 MB in total (test data only)

The fixtures next to this script come from one run, with firefox-esr 153.8.0
on Debian bookworm:

    docker run --rm -i debian:bookworm-slim bash -c 'cat > /gen.py &&
      apt-get update -qq && apt-get install -y -qq --no-install-recommends firefox-esr python3 >&2 &&
      mkdir -p /out && python3 /gen.py /out >&2 && tar -C /out -czf - .' < gen.py > out.tgz

- new-profile-cookies.sqlite.gz: empty/cookies.sqlite, gzipped
- large-storage.tgz: large/storage/default, every file
"""

import http.server
import json
import os
import shutil
import socket
import subprocess
import sys
import threading
import time

OUT = sys.argv[1]
FIREFOX = shutil.which("firefox-esr") or shutil.which("firefox")


class Marionette:
    def __init__(self, port):
        for _ in range(100):
            try:
                self.sock = socket.create_connection(("127.0.0.1", port))
                break
            except OSError:
                time.sleep(0.2)
        else:
            raise RuntimeError("marionette did not start")
        self.sock.settimeout(60)  # Firefox that stops answering fails the run
        self.buf = b""
        self.id = 0
        self.read()  # handshake

    def recv(self):
        chunk = self.sock.recv(65536)
        if not chunk:
            raise RuntimeError("marionette closed the connection")
        return chunk

    def read(self):
        while b":" not in self.buf:
            self.buf += self.recv()
        length, rest = self.buf.split(b":", 1)
        length = int(length)
        while len(rest) < length:
            rest += self.recv()
        self.buf = rest[length:]
        return json.loads(rest[:length])

    def call(self, name, params=None):
        self.id += 1
        body = json.dumps([0, self.id, name, params or {}]).encode()
        self.sock.sendall(str(len(body)).encode() + b":" + body)
        while True:
            msg = self.read()
            if msg[0] == 1 and msg[1] == self.id:
                if msg[2]:
                    raise RuntimeError(f"{name}: {msg[2]}")
                return msg[3]


def run_firefox(profile, port, steps):
    os.makedirs(profile, exist_ok=True)
    with open(os.path.join(profile, "user.js"), "w") as f:
        f.write(f'user_pref("marionette.port", {port});\n')
    proc = subprocess.Popen([FIREFOX, "--headless", "--marionette", "--no-remote", "--profile", profile],
                            stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    m = Marionette(port)
    m.call("WebDriver:NewSession", {"capabilities": {}})
    steps(m)
    try:
        m.call("Marionette:Quit", {"flags": ["eForceQuit"]})
    except (RuntimeError, OSError, ValueError):
        pass
    proc.wait(timeout=60)
    os.remove(os.path.join(profile, "user.js"))


def serve():
    class Handler(http.server.BaseHTTPRequestHandler):
        def do_GET(self):
            self.send_response(200)
            self.send_header("content-type", "text/html")
            self.end_headers()
            self.wfile.write(b"<!doctype html><title>fixture</title>")

        def log_message(self, *args):
            pass

    class Server(http.server.ThreadingHTTPServer):
        address_family = socket.AF_INET6

    server = Server(("::", 0), Handler)
    threading.Thread(target=server.serve_forever, daemon=True).start()
    return server.server_address[1]


def main():
    run_firefox(os.path.join(OUT, "empty"), 2828, lambda m: None)

    port = serve()
    sizes = {"localhost": 4_400_000, "127.0.0.1": 3_300_000, "[::1]": 2_200_000}

    def fill(m):
        for host, size in sizes.items():
            m.call("WebDriver:Navigate", {"url": f"http://{host}:{port}/"})
            stored = m.call("WebDriver:ExecuteScript", {"script": """
                const n = arguments[0];
                const chunk = 'synthetic-fixture-value-'.repeat(20000).slice(0, 400000);
                for (let i = 0; i * 400000 < n; i++) localStorage.setItem('fixture-' + i, chunk);
                return JSON.stringify(localStorage).length;
            """, "args": [size]})
            print(host, stored["value"], flush=True)
        # Let Firefox write the storage to disk before quitting.
        m.call("WebDriver:Navigate", {"url": "about:blank"})
        time.sleep(3)

    run_firefox(os.path.join(OUT, "large"), 2829, fill)


main()

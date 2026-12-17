"""A server for test-install-cli-windows.sh that writes down what the CLI
sends it, and has logs that never end.

    test-cli-server.py <file for request bodies> <file for the port>
"""
import sys
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer


class Handler(BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def record(self, status=200):
        body = self.rfile.read(int(self.headers.get("Content-Length") or 0))
        with open(sys.argv[1], "ab") as f:
            f.write(body + b"\n")
        self.reply(status)

    do_PUT = record

    # Routes: an error is enough, once the request is written down
    def do_POST(self):
        self.record(400)

    def reply(self, status=200):
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.end_headers()
        self.wfile.write(b'{"message": "ok", "error": "only a test"}')

    def do_GET(self):
        if "/logs" not in self.path:
            return self.reply()
        self.send_response(200)
        self.end_headers()
        try:
            while True:
                self.wfile.write(b"line\n")
                self.wfile.flush()
                time.sleep(0.5)
        except OSError:
            pass


server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
with open(sys.argv[2], "w") as f:
    f.write(str(server.server_port))
server.serve_forever()

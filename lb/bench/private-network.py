"""Helpers of private-network.sh: echo servers that say who they are, a
client, a latency probe, and the load balancer configs it tries."""
import json
import socket
import sys
import threading
import time


def serve(name):
    """tcp and udp on 9000: answers "<name>:<what it got>"."""
    def tcp(c):
        with c:
            while data := c.recv(4096):
                c.sendall(name.encode() + b":" + data)

    def udp():
        s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
        s.bind(("", 9000))
        while True:
            data, peer = s.recvfrom(4096)
            s.sendto(name.encode() + b":" + data, peer)

    threading.Thread(target=udp, daemon=True).start()
    ls = socket.create_server(("", 9000))
    while True:
        c, _ = ls.accept()
        c.setsockopt(socket.IPPROTO_TCP, socket.TCP_NODELAY, 1)
        threading.Thread(target=tcp, args=(c,), daemon=True).start()


def dial(proto, host, port):
    kind = socket.SOCK_STREAM if proto == "tcp" else socket.SOCK_DGRAM
    s = socket.socket(socket.AF_INET, kind)
    s.settimeout(1.5)
    # connected udp too: a reply from another address is not taken
    s.connect((host, int(port)))
    return s


def ask(proto, host, port):
    s = dial(proto, host, port)
    s.sendall(b"x")
    print(s.recv(100).decode().split(":")[0])


def hold(host, port):
    """One tcp connection, a line a round trip until it breaks."""
    s = dial("tcp", host, port)
    while True:
        s.sendall(b"x")
        s.recv(100)
        print("alive", time.time(), flush=True)
        time.sleep(0.1)


def latency(host, port, n=5000):
    s = dial("tcp", host, port)
    s.setsockopt(socket.IPPROTO_TCP, socket.TCP_NODELAY, 1)
    trips, setups = [], []
    for i in range(int(n) + 200):
        t = time.perf_counter()
        s.sendall(b"x")
        s.recv(100)
        if i >= 200:
            trips.append(time.perf_counter() - t)
    for _ in range(300):
        t = time.perf_counter()
        c = dial("tcp", host, port)
        c.sendall(b"x")
        c.recv(100)
        setups.append(time.perf_counter() - t)
        c.close()
    trips.sort()
    setups.sort()
    us = lambda v, q: round(v[int(len(v) * q)] * 1e6)
    print(f"round trip p50 {us(trips, .5)} us, p99 {us(trips, .99)} us; "
          f"new connection and first answer p50 {us(setups, .5)} us")


def web(name):
    """http on 9000, kept alive."""
    from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

    class H(BaseHTTPRequestHandler):
        protocol_version = "HTTP/1.1"
        wbufsize = -1  # headers and body in one packet: no delayed ACKs

        def do_GET(self):
            self.send_response(200)
            self.send_header("Content-Length", str(len(name)))
            self.end_headers()
            self.wfile.write(name.encode())

        def log_message(self, *a):
            pass

    ThreadingHTTPServer(("", 9000), H).serve_forever()


def keepalive(address, host, seconds):
    """Requests on one connection: how many worked, how often it broke, and
    the longest one took. A new connection only after a break."""
    import http.client
    end, good, breaks, worst, c = time.time() + float(seconds), 0, 0, 0, None
    while time.time() < end:
        t = time.time()
        try:
            c = c or http.client.HTTPConnection(address, timeout=3)
            c.request("GET", "/", headers={"Host": host})
            r = c.getresponse()
            r.read()
            good += r.status == 200
        except OSError:
            breaks, c = breaks + 1, None
        worst = max(worst, time.time() - t)
        time.sleep(0.02)
    print(f"{good} answers, {breaks} breaks, slowest {worst * 1000:.0f} ms")


SERVICES = {"db": ("10.88.255.254", 15432), "other": ("10.88.255.253", 15433)}


# "nat": a port of its own for each service, that the gateway's firewall
# redirects the service's address and port to
NAT_PORTS = {"db": 20001, "other": 20002}
# "agent": the same, a port per protocol, as in internal/wgnet/testdata
AGENT_PORTS = {"tcp-db": 20001, "udp-db": 20002, "tcp-other": 20004, "udp-other": 20005}


def config(mode):
    servers = {}

    def proxy(proto, port):
        dial = ("udp/" if proto == "udp" else "") + f"10.88.0.17:{port}"
        return [{"handler": "proxy", "upstreams": [{"dial": [dial]}]}]

    def server(name, listen, routes):
        servers[name] = {"listen": [listen], "routes": routes}

    for proto, port in (("tcp", 5432), ("udp", 5353)):
        public = [{"handle": proxy(proto, 15434)}]
        if mode == "matched" and proto == "tcp":
            public = [{"match": [{"local_ip": {"ranges": [a + "/32"]}}], "handle": proxy(proto, p)}
                      for a, p in SERVICES.values()] + public
        else:
            for name, (address, backend) in SERVICES.items():
                if mode == "nat":
                    server(f"{proto}-{name}", f"{proto}/:{NAT_PORTS[name]}", [{"handle": proxy(proto, backend)}])
                    continue
                if mode == "agent":
                    server(f"{proto}-{name}", f"{proto}/:{AGENT_PORTS[f'{proto}-{name}']}", [{"handle": proxy(proto, backend)}])
                    continue
                server(f"{proto}-{name}", f"{proto}/{address}:{port}", [{"handle": proxy(proto, backend)}])
        server(f"{proto}-{port}", f"{proto}/:{port}", public)
    # A public site: what must keep working whatever the services do
    print(json.dumps({"apps": {
        "layer4": {"servers": servers},
        "http": {"servers": {"web": {"listen": [":80"], "routes": [
            {"handle": [{"handler": "static_response", "body": "site"}]}]}}},
    }}))


if __name__ == "__main__":
    globals()[sys.argv[1]](*sys.argv[2:])

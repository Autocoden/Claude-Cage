"""Private SOCKS transport for Cage's authenticated guest VPN SSH bridge."""

import hashlib
import hmac
import http.client
import ipaddress
import json
import os
import pathlib
import re
import secrets
import signal
import socket
import socketserver
import ssl
import struct
import subprocess
import sys
import threading
import time


PREFACE = b"CAGE-VPN/1\x00"
TABLE = "32711"
PROTOCOL = "186"
CONNECT_TIMEOUT = 6
IDLE_TIMEOUT = 300
PUBLIC_DNS_IP = "1.1.1.1"
PUBLIC_DNS_NAME = "cloudflare-dns.com"
HOST_LABEL = re.compile(rb"[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?")


def ip(*args):
    return subprocess.check_output(
        ["/usr/sbin/ip", "-4", *args], text=True, stderr=subprocess.DEVNULL, timeout=3
    )


def read_exact(sock, size):
    data = bytearray(size)
    view = memoryview(data)
    while view:
        count = sock.recv_into(view)
        if not count:
            raise EOFError()
        view = view[count:]
    return bytes(data)


def is_public(address):
    return address.is_global and not address.is_multicast and not address.is_reserved


class Tunnel:
    def __init__(self, device):
        self.device = device
        self.lock = threading.Lock()
        self.ifindex = 0
        self.owns_rule = False
        self.owns_route = False
        self.owns_barrier = False

    def live_index(self):
        # A physical interface with the same configured name is never accepted.
        node = pathlib.Path("/sys/class/net") / self.device
        if not (int((node / "tun_flags").read_text(), 0) & 1
                and int((node / "flags").read_text(), 0) & 1):
            raise OSError("guest VPN TUN interface is unavailable")
        return socket.if_nametoindex(self.device)

    def ensure_route(self):
        index = self.live_index()
        with self.lock:
            if self.ifindex == index:
                return
            if not self.owns_rule:
                rules = json.loads(ip("-j", "rule", "show"))
                routes = json.loads(ip("-j", "route", "show", "table", "all"))
                occupied_routes = [entry for entry in routes if str(entry.get("table")) == TABLE]
                if any(entry.get("dst") != "default" or str(entry.get("protocol")) != PROTOCOL
                       or not (entry.get("dev") == self.device and entry.get("metric") == 18600
                               or entry.get("type") == "unreachable" and entry.get("metric") == 18601)
                       for entry in occupied_routes):
                    raise OSError("guest VPN routing table is already used")
                occupied = [rule for rule in rules if str(rule.get("priority")) == TABLE]
                # Only a dead helper can leave exactly this rule. The
                # SOCKS listener serializes ownership across SSH sessions.
                if occupied and (len(occupied) != 1 or occupied[0].get("src") != "all"
                                 or occupied[0].get("oif") != self.device
                                 or str(occupied[0].get("table")) != TABLE
                                 or occupied[0].keys() - {"priority", "src", "oif", "table", "flags"}):
                    raise OSError("guest VPN routing rule is already used")
                ip("route", "replace", "unreachable", "default", "table", TABLE,
                   "metric", "18601", "proto", PROTOCOL)
                self.owns_barrier = True
                if not occupied:
                    ip("rule", "add", "priority", TABLE, "oif", self.device, "lookup", TABLE)
                self.owns_rule = True
            # Match only sockets already bound to this interface. Binding the
            # socket itself also forbids fallback outside it on route failure.
            # This route follows device destruction automatically.
            ip("route", "replace", "table", TABLE, "default", "dev", self.device,
               "metric", "18600", "proto", PROTOCOL)
            self.owns_route = True
            self.ifindex = index

    def connect(self, address, port):
        self.ensure_route()
        sock = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
        try:
            sock.settimeout(CONNECT_TIMEOUT)
            sock.setsockopt(socket.SOL_SOCKET, socket.SO_BINDTODEVICE, self.device.encode() + b"\0")
            sock.connect((str(address), port))
            return sock
        except BaseException:
            sock.close()
            raise

    def close(self):
        with self.lock:
            if self.owns_route:
                try:
                    ip("route", "del", "table", TABLE, "default", "dev", self.device,
                       "metric", "18600", "proto", PROTOCOL)
                except subprocess.SubprocessError:
                    # Linux already removes the route when the device disappears.
                    pass
            if self.owns_rule:
                try:
                    ip("rule", "del", "priority", TABLE, "oif", self.device, "lookup", TABLE)
                except subprocess.SubprocessError:
                    pass
            if self.owns_barrier:
                try:
                    ip("route", "del", "unreachable", "default", "table", TABLE,
                       "metric", "18601", "proto", PROTOCOL)
                except subprocess.SubprocessError:
                    pass


class TunnelDNS(http.client.HTTPSConnection):
    def __init__(self, tunnel):
        super().__init__(PUBLIC_DNS_NAME, timeout=CONNECT_TIMEOUT, context=ssl.create_default_context())
        self.tunnel = tunnel

    def connect(self):
        with self.tunnel.connect(PUBLIC_DNS_IP, 443) as sock:
            self.sock = self._context.wrap_socket(sock, server_hostname=self.host)


def skip_name(message, offset):
    for _ in range(128):
        length = message[offset]
        offset += 1
        if length == 0:
            return offset
        if length & 0xC0 == 0xC0 and offset < len(message):
            return offset + 1
        if length > 63:
            break
        offset += length
    raise ValueError("invalid response name")


def resolve_hostname(tunnel, host):
    labels = host.removesuffix(b".").split(b".")
    if len(host) > 253 or any(not HOST_LABEL.fullmatch(label) for label in labels):
        raise ValueError("invalid SOCKS hostname")
    identifier = secrets.randbits(16)
    qname = b"".join(bytes([len(label)]) + label for label in labels) + b"\0"
    query = struct.pack("!HHHHHH", identifier, 0x0100, 1, 0, 0, 0) + qname + b"\x00\x01\x00\x01"
    # Resolve the SOCKS hostname itself over verified DoH on the same tunnel.
    # Using the normal guest or host resolver would recurse into Cage's gate.
    conn = TunnelDNS(tunnel)
    try:
        conn.request("POST", "/dns-query", query, {
            "Content-Type": "application/dns-message",
            "Accept": "application/dns-message",
        })
        response = conn.getresponse()
        if response.status != 200:
            raise OSError("VPN DNS lookup failed")
        data = response.read(65536)
    finally:
        conn.close()
    ident, flags, question_count, answer_count, _, _ = struct.unpack_from("!HHHHHH", data)
    if ident != identifier or flags & 0x820F != 0x8000 or question_count != 1 or answer_count > 128:
        raise ValueError("invalid VPN DNS reply")
    offset = skip_name(data, 12) + 4
    for _ in range(answer_count):
        offset = skip_name(data, offset)
        kind, dns_class, _, length = struct.unpack_from("!HHIH", data, offset)
        offset += 10
        if kind == 1 and dns_class == 1 and length == 4:
            address = ipaddress.IPv4Address(data[offset:offset + length])
            if is_public(address):
                return address
        offset += length
    raise OSError("VPN DNS did not return a public IPv4 address")


def relay(source, destination):
    try:
        while data := source.recv(65536):
            destination.sendall(data)
    except OSError:
        pass
    finally:
        try:
            destination.shutdown(socket.SHUT_WR)
        except OSError:
            pass


class SocksHandler(socketserver.BaseRequestHandler):
    def handle(self):
        try:
            self.run()
        except (OSError, EOFError, ValueError, IndexError, struct.error,
                subprocess.SubprocessError, http.client.HTTPException):
            pass

    def run(self):
        sock = self.request
        sock.settimeout(CONNECT_TIMEOUT)
        proof = read_exact(sock, len(PREFACE) + 32)
        if not proof.startswith(PREFACE):
            return
        sock.sendall(hmac.digest(self.server.token, proof, hashlib.sha256))
        ver, count = read_exact(sock, 2)
        if ver != 5 or 2 not in read_exact(sock, count):
            return
        sock.sendall(b"\x05\x02")
        ver, size = read_exact(sock, 2)
        user = read_exact(sock, size)
        token = read_exact(sock, read_exact(sock, 1)[0])
        if ver != 1 or user != b"cage-vpn" or not hmac.compare_digest(token, self.server.token):
            sock.sendall(b"\x01\x01")
            return
        sock.sendall(b"\x01\x00")
        ver, cmd, reserved, atype = read_exact(sock, 4)
        if ver != 5 or cmd != 1 or reserved or atype not in (1, 3):
            self.reply(7)
            return
        host = read_exact(sock, 4 if atype == 1 else read_exact(sock, 1)[0])
        port, = struct.unpack("!H", read_exact(sock, 2))
        try:
            tunnel = self.server.tunnel
            address = ipaddress.IPv4Address(host) if atype == 1 else resolve_hostname(tunnel, host)
            if not port or not is_public(address):
                self.reply(2)
                return
            outbound = tunnel.connect(address, port)
        except (OSError, ValueError, IndexError, struct.error,
                subprocess.SubprocessError, http.client.HTTPException):
            self.reply(4)
            return
        with outbound:
            self.server.add_relay(sock, outbound)
            try:
                self.reply(0)
                sock.settimeout(IDLE_TIMEOUT)
                outbound.settimeout(IDLE_TIMEOUT)
                sender = threading.Thread(target=relay, args=(sock, outbound), daemon=True)
                sender.start()
                relay(outbound, sock)
                sender.join(IDLE_TIMEOUT)
            finally:
                self.server.remove_relay(sock)

    def reply(self, code):
        self.request.sendall(bytes([5, code, 0, 1, 0, 0, 0, 0, 0, 0]))


class SocksServer(socketserver.ThreadingTCPServer):
    daemon_threads = True
    request_queue_size = 32

    def add_relay(self, user, outbound):
        with self.relay_lock:
            index = self.tunnel.live_index()
            if index != self.tunnel.ifindex:
                raise OSError("guest VPN interface was replaced")
            self.relays[user] = (outbound, index)

    def remove_relay(self, user):
        with self.relay_lock:
            self.relays.pop(user, None)

    def service_actions(self):
        now = time.monotonic()
        if now < self.next_probe:
            return
        self.next_probe = now + 0.5
        with self.relay_lock:
            try:
                index = self.tunnel.live_index() if self.relays else 0
            except (OSError, ValueError):
                index = 0
            for user, (outbound, prior) in self.relays.items():
                if index != prior:
                    for sock in (user, outbound):
                        try:
                            sock.shutdown(socket.SHUT_RDWR)
                        except OSError:
                            pass

    def process_request(self, request, address):
        # Refuse excess sessions before allocating a handler thread.
        if self.slots.acquire(blocking=False):
            try:
                super().process_request(request, address)
            except BaseException:
                self.slots.release()
                raise
        else:
            self.shutdown_request(request)

    def process_request_thread(self, request, address):
        try:
            super().process_request_thread(request, address)
        finally:
            self.slots.release()


def main():
    options = json.loads(sys.stdin.buffer.readline(1024))
    token = options["Token"].encode("ascii")
    device = options["Device"]
    if not re.fullmatch(r"[a-zA-Z0-9][a-zA-Z0-9_-]{0,14}", device):
        raise ValueError("invalid device")
    if not re.fullmatch(rb"[a-f0-9]{64}", token) or options["Port"] != 19365:
        raise ValueError("invalid bridge settings")
    tunnel = Tunnel(device)
    with SocksServer(("127.0.0.1", options["Port"]), SocksHandler) as server:
        server.token = token
        server.tunnel = tunnel
        server.slots = threading.BoundedSemaphore(64)
        server.relay_lock = threading.Lock()
        server.relays = {}
        server.next_probe = 0

        def wait_channel():
            try:
                os.read(0, 1)
            finally:
                server.shutdown()

        def stop(_signal, _frame):
            raise SystemExit(0)

        signal.signal(signal.SIGHUP, stop)
        signal.signal(signal.SIGTERM, stop)
        threading.Thread(target=wait_channel, daemon=True).start()
        try:
            server.serve_forever(poll_interval=0.1)
        finally:
            tunnel.close()


if __name__ == "__main__":
    main()

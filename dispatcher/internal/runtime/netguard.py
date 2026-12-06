#!/usr/bin/env python3
"""Cairn per-project container network allowlist guard.

Runs in the privileged sidecar container (CAP_NET_ADMIN) that owns the shared
network namespace of a project's worker container. Enforces an IPv4/IPv6/domain
allowlist via nftables (or iptables/ip6tables fallback) and a local DNS proxy
whose upstream sockets are tagged with SO_MARK so the unprivileged worker
container cannot forge or bypass it.
"""

import ipaddress
import json
import os
import signal
import shutil
import socket
import struct
import subprocess
import sys
import threading
import time

SO_MARK = 36
GUARD_MARK = 0xCA12
GUARD_DIR = "/etc/cairn-netguard"
UPSTREAM_FILE = os.path.join(GUARD_DIR, "upstream_dns.json")
READY_FILE = os.path.join(GUARD_DIR, "ready")


def log(msg: str) -> None:
    sys.stderr.write(f"[cairn-netguard] {msg}\n")
    sys.stderr.flush()


def parse_resolv_conf(path: str = "/etc/resolv.conf") -> list[str]:
    servers: list[str] = []
    try:
        with open(path, "r", encoding="utf-8") as fh:
            for line in fh:
                stripped = line.strip()
                if not stripped or stripped.startswith("#"):
                    continue
                parts = stripped.split()
                if len(parts) >= 2 and parts[0] == "nameserver":
                    addr = parts[1].split("%", 1)[0]
                    try:
                        ip = ipaddress.ip_address(addr)
                    except ValueError:
                        continue
                    if str(ip) in ("127.0.0.1", "::1"):
                        continue
                    if str(ip) not in servers:
                        servers.append(str(ip))
    except OSError:
        pass
    return servers


def load_or_save_upstreams() -> list[str]:
    if os.path.exists(UPSTREAM_FILE):
        try:
            with open(UPSTREAM_FILE, "r", encoding="utf-8") as fh:
                saved = json.load(fh)
            if isinstance(saved, list) and saved:
                return [str(x) for x in saved]
        except (OSError, ValueError):
            pass
    servers = parse_resolv_conf()
    if not servers:
        servers = ["1.1.1.1", "8.8.8.8"]
    os.makedirs(GUARD_DIR, exist_ok=True)
    with open(UPSTREAM_FILE, "w", encoding="utf-8") as fh:
        json.dump(servers, fh)
    return servers


def write_local_resolv_conf(path: str = "/etc/resolv.conf") -> None:
    with open(path, "w", encoding="utf-8") as fh:
        fh.write("# Managed by cairn-netguard\n")
        fh.write("nameserver 127.0.0.1\n")


def domain_matches(qname: str, exact: set[str], wildcards: list[str]) -> bool:
    name = qname.rstrip(".").lower()
    if not name:
        return False
    if name in exact:
        return True
    for suffix in wildcards:
        if name.endswith(suffix) and len(name) > len(suffix):
            return True
    return False


def decode_dns_name(packet: bytes, offset: int) -> tuple[str, int]:
    labels: list[str] = []
    jumped = False
    end_offset = offset
    seen: set[int] = set()
    length = len(packet)
    while offset < length:
        if offset in seen:
            raise ValueError("DNS compression loop")
        seen.add(offset)
        size = packet[offset]
        if size == 0:
            if not jumped:
                end_offset = offset + 1
            break
        if (size & 0xC0) == 0xC0:
            if offset + 1 >= length:
                raise ValueError("truncated DNS pointer")
            if not jumped:
                end_offset = offset + 2
                jumped = True
            offset = ((size & 0x3F) << 8) | packet[offset + 1]
            continue
        if (size & 0xC0) != 0:
            raise ValueError("invalid DNS label")
        offset += 1
        if offset + size > length:
            raise ValueError("truncated DNS label")
        labels.append(packet[offset : offset + size].decode("ascii", errors="replace"))
        offset += size
    else:
        raise ValueError("unterminated DNS name")
    return ".".join(labels), end_offset


def parse_dns_question(packet: bytes) -> tuple[str, int, int, int] | None:
    if len(packet) < 12:
        return None
    qdcount = struct.unpack("!H", packet[4:6])[0]
    if qdcount < 1:
        return None
    try:
        qname, next_off = decode_dns_name(packet, 12)
    except ValueError:
        return None
    if next_off + 4 > len(packet):
        return None
    qtype, qclass = struct.unpack("!HH", packet[next_off : next_off + 4])
    return qname, qtype, qclass, next_off + 4


def build_refused_response(request: bytes, q_end: int) -> bytes:
    txid = request[:2]
    req_flags = struct.unpack("!H", request[2:4])[0]
    rd = req_flags & 0x0100
    resp_flags = 0x8000 | rd | 0x0080 | 5  # QR=1, RA=1, RCODE=REFUSED(5)
    header = txid + struct.pack("!HHHHH", resp_flags, 1, 0, 0, 0)
    return header + request[12:q_end]


def extract_dns_ips(packet: bytes) -> tuple[list[str], list[str]]:
    v4: list[str] = []
    v6: list[str] = []
    if len(packet) < 12:
        return v4, v6
    qdcount, ancount, nscount, arcount = struct.unpack("!HHHH", packet[4:12])
    offset = 12
    try:
        for _ in range(qdcount):
            _, offset = decode_dns_name(packet, offset)
            offset += 4
        total_rr = ancount + nscount + arcount
        for _ in range(total_rr):
            if offset >= len(packet):
                break
            _, offset = decode_dns_name(packet, offset)
            if offset + 10 > len(packet):
                break
            rtype, rclass, _ttl, rdlen = struct.unpack("!HHIH", packet[offset : offset + 10])
            offset += 10
            if offset + rdlen > len(packet):
                break
            rdata = packet[offset : offset + rdlen]
            offset += rdlen
            if rclass == 1 and rtype == 1 and rdlen == 4:
                ip = str(ipaddress.IPv4Address(rdata))
                if ip not in v4:
                    v4.append(ip)
            elif rclass == 1 and rtype == 28 and rdlen == 16:
                ip = str(ipaddress.IPv6Address(rdata))
                if ip not in v6:
                    v6.append(ip)
    except ValueError:
        pass
    return v4, v6


def build_dns_query(domain: str, qtype: int) -> bytes:
    txid = os.urandom(2)
    header = txid + struct.pack("!HHHHH", 0x0100, 1, 0, 0, 0)
    parts = [p for p in domain.rstrip(".").split(".") if p]
    qname = b"".join(bytes([len(p)]) + p.encode("ascii") for p in parts) + b"\x00"
    return header + qname + struct.pack("!HH", qtype, 1)


class Firewall:
    def __init__(self, upstreams: list[str]) -> None:
        self.upstreams = upstreams
        self.lock = threading.Lock()
        self.backend = ""
        self.ipv6_enabled = False
        self.allowed_v4: set[str] = set()
        self.allowed_v6: set[str] = set()

    def _run(self, args: list[str], stdin_text: str | None = None, check: bool = True) -> subprocess.CompletedProcess:
        return subprocess.run(
            args,
            input=stdin_text,
            text=True,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            check=check,
        )

    def apply(self, ipv4_entries: list[str], ipv6_entries: list[str]) -> None:
        with self.lock:
            self.allowed_v4 = set(ipv4_entries)
            self.allowed_v6 = set(ipv6_entries)
            if shutil.which("nft"):
                try:
                    self._apply_nft(ipv4_entries, ipv6_entries)
                    self.backend = "nft"
                    self.ipv6_enabled = True
                    return
                except subprocess.CalledProcessError as exc:
                    log(f"nftables failed ({exc.stderr.strip()}), trying iptables fallback")
            if shutil.which("iptables"):
                self._apply_iptables(ipv4_entries, ipv6_entries)
                self.backend = "iptables"
                return
            raise RuntimeError("neither nft nor iptables is available in guard container")

    def _apply_nft(self, ipv4_entries: list[str], ipv6_entries: list[str]) -> None:
        # Remove previous table if present.
        self._run(["nft", "delete", "table", "inet", "cairn_guard"], check=False)

        v4_upstreams = [u for u in self.upstreams if ipaddress.ip_address(u).version == 4]
        v6_upstreams = [u for u in self.upstreams if ipaddress.ip_address(u).version == 6]

        lines = [
            "table inet cairn_guard {",
            "  set allow_v4 {",
            "    type ipv4_addr",
            "    flags interval",
            "    auto-merge",
        ]
        if ipv4_entries:
            lines.append("    elements = { " + ", ".join(sorted(set(ipv4_entries))) + " }")
        lines.extend([
            "  }",
            "  set allow_v6 {",
            "    type ipv6_addr",
            "    flags interval",
            "    auto-merge",
        ])
        if ipv6_entries:
            lines.append("    elements = { " + ", ".join(sorted(set(ipv6_entries))) + " }")
        lines.extend([
            "  }",
            "  chain output {",
            "    type filter hook output priority 0; policy drop;",
        ])
        if "127.0.0.11" in v4_upstreams:
            lines.append(f"    ip daddr 127.0.0.11 meta mark != 0x{GUARD_MARK:x} reject with icmpx type admin-prohibited")
        lines.append('    oifname "lo" accept')
        lines.append("    ct state established,related accept")
        for u in v4_upstreams:
            lines.append(f"    meta mark 0x{GUARD_MARK:x} ip daddr {u} udp dport 53 accept")
            lines.append(f"    meta mark 0x{GUARD_MARK:x} ip daddr {u} tcp dport 53 accept")
        for u in v6_upstreams:
            lines.append(f"    meta mark 0x{GUARD_MARK:x} ip6 daddr {u} udp dport 53 accept")
            lines.append(f"    meta mark 0x{GUARD_MARK:x} ip6 daddr {u} tcp dport 53 accept")
        lines.append("    ip daddr @allow_v4 accept")
        lines.append("    ip6 daddr @allow_v6 accept")
        lines.append("    reject with icmpx type admin-prohibited")
        lines.append("  }")
        lines.append("}")
        script = "\n".join(lines) + "\n"
        self._run(["nft", "-f", "-"], stdin_text=script, check=True)

    def _apply_iptables_family(self, binary: str, upstreams: list[str], entries: list[str], reject_with: str, block_docker_dns: bool) -> None:
        self._run([binary, "-N", "CAIRN_GUARD"], check=False)
        self._run([binary, "-N", "CAIRN_ALLOW"], check=False)
        self._run([binary, "-F", "CAIRN_GUARD"], check=True)
        self._run([binary, "-F", "CAIRN_ALLOW"], check=True)
        # Ensure OUTPUT jumps to CAIRN_GUARD at position 1.
        if self._run([binary, "-C", "OUTPUT", "-j", "CAIRN_GUARD"], check=False).returncode != 0:
            self._run([binary, "-I", "OUTPUT", "1", "-j", "CAIRN_GUARD"], check=True)
        if block_docker_dns:
            self._run([binary, "-A", "CAIRN_GUARD", "-d", "127.0.0.11", "-m", "mark", "!", "--mark", f"0x{GUARD_MARK:x}", "-j", "REJECT", "--reject-with", reject_with], check=True)
        self._run([binary, "-A", "CAIRN_GUARD", "-o", "lo", "-j", "ACCEPT"], check=True)
        conntrack = self._run([binary, "-A", "CAIRN_GUARD", "-m", "conntrack", "--ctstate", "ESTABLISHED,RELATED", "-j", "ACCEPT"], check=False)
        if conntrack.returncode != 0:
            self._run([binary, "-A", "CAIRN_GUARD", "-m", "state", "--state", "ESTABLISHED,RELATED", "-j", "ACCEPT"], check=True)
        for u in upstreams:
            for proto in ("udp", "tcp"):
                self._run([binary, "-A", "CAIRN_GUARD", "-m", "mark", "--mark", f"0x{GUARD_MARK:x}", "-d", u, "-p", proto, "--dport", "53", "-j", "ACCEPT"], check=True)
        for entry in sorted(set(entries)):
            self._run([binary, "-A", "CAIRN_ALLOW", "-d", entry, "-j", "ACCEPT"], check=True)
        self._run([binary, "-A", "CAIRN_GUARD", "-j", "CAIRN_ALLOW"], check=True)
        self._run([binary, "-A", "CAIRN_GUARD", "-j", "REJECT", "--reject-with", reject_with], check=True)

    def _apply_iptables(self, ipv4_entries: list[str], ipv6_entries: list[str]) -> None:
        v4_upstreams = [u for u in self.upstreams if ipaddress.ip_address(u).version == 4]
        v6_upstreams = [u for u in self.upstreams if ipaddress.ip_address(u).version == 6]
        self._apply_iptables_family("iptables", v4_upstreams, ipv4_entries, "icmp-admin-prohibited", "127.0.0.11" in v4_upstreams)
        if shutil.which("ip6tables"):
            try:
                self._apply_iptables_family("ip6tables", v6_upstreams, ipv6_entries, "icmp6-adm-prohibited", False)
                self.ipv6_enabled = True
            except subprocess.CalledProcessError as exc:
                log(f"ip6tables unavailable ({exc.stderr.strip()}), continuing with IPv4 only")
                self.ipv6_enabled = False

    def add_ips(self, v4_ips: list[str], v6_ips: list[str]) -> None:
        with self.lock:
            new_v4 = [ip for ip in v4_ips if ip not in self.allowed_v4]
            new_v6 = [ip for ip in v6_ips if ip not in self.allowed_v6]
            if not new_v4 and not new_v6:
                return
            if self.backend == "nft":
                if new_v4:
                    elems = ", ".join(new_v4)
                    if self._run(["nft", "add", "element", "inet", "cairn_guard", "allow_v4", "{", elems, "}"], check=False).returncode == 0:
                        self.allowed_v4.update(new_v4)
                if new_v6:
                    elems = ", ".join(new_v6)
                    if self._run(["nft", "add", "element", "inet", "cairn_guard", "allow_v6", "{", elems, "}"], check=False).returncode == 0:
                        self.allowed_v6.update(new_v6)
            elif self.backend == "iptables":
                for ip in new_v4:
                    if self._run(["iptables", "-A", "CAIRN_ALLOW", "-d", ip, "-j", "ACCEPT"], check=False).returncode == 0:
                        self.allowed_v4.add(ip)
                if self.ipv6_enabled:
                    for ip in new_v6:
                        if self._run(["ip6tables", "-A", "CAIRN_ALLOW", "-d", ip, "-j", "ACCEPT"], check=False).returncode == 0:
                            self.allowed_v6.add(ip)


class DNSProxy:
    def __init__(self, upstreams: list[str], firewall: Firewall) -> None:
        self.upstreams = upstreams
        self.firewall = firewall
        self.lock = threading.RLock()
        self.exact: set[str] = set()
        self.wildcards: list[str] = []
        self.running = True

    def set_domains(self, domains: list[str]) -> None:
        exact: set[str] = set()
        wildcards: list[str] = []
        for entry in domains:
            d = entry.strip().rstrip(".").lower()
            if not d:
                continue
            if d.startswith("*."):
                wildcards.append(d[1:])  # ".example.com"
            else:
                exact.add(d)
        with self.lock:
            self.exact = exact
            self.wildcards = wildcards

    def is_allowed(self, qname: str) -> bool:
        with self.lock:
            return domain_matches(qname, self.exact, self.wildcards)

    def forward_udp(self, query: bytes) -> bytes | None:
        for upstream in self.upstreams:
            family = socket.AF_INET6 if ipaddress.ip_address(upstream).version == 6 else socket.AF_INET
            sock = socket.socket(family, socket.SOCK_DGRAM)
            try:
                sock.setsockopt(socket.SOL_SOCKET, SO_MARK, GUARD_MARK)
                sock.settimeout(3.0)
                sock.sendto(query, (upstream, 53))
                resp, _ = sock.recvfrom(4096)
                return resp
            except OSError:
                continue
            finally:
                sock.close()
        return None

    def forward_tcp(self, query: bytes) -> bytes | None:
        framed = struct.pack("!H", len(query)) + query
        for upstream in self.upstreams:
            family = socket.AF_INET6 if ipaddress.ip_address(upstream).version == 6 else socket.AF_INET
            sock = socket.socket(family, socket.SOCK_STREAM)
            try:
                sock.setsockopt(socket.SOL_SOCKET, SO_MARK, GUARD_MARK)
                sock.settimeout(4.0)
                sock.connect((upstream, 53))
                sock.sendall(framed)
                hdr = self._recv_exact(sock, 2)
                if not hdr:
                    continue
                size = struct.unpack("!H", hdr)[0]
                resp = self._recv_exact(sock, size)
                if resp:
                    return resp
            except OSError:
                continue
            finally:
                sock.close()
        return None

    @staticmethod
    def _recv_exact(sock: socket.socket, n: int) -> bytes | None:
        buf = bytearray()
        while len(buf) < n:
            chunk = sock.recv(n - len(buf))
            if not chunk:
                return None
            buf.extend(chunk)
        return bytes(buf)

    def handle_query(self, packet: bytes, use_tcp: bool = False) -> bytes | None:
        parsed = parse_dns_question(packet)
        if parsed is None:
            return None
        qname, _qtype, _qclass, q_end = parsed
        if not self.is_allowed(qname):
            return build_refused_response(packet, q_end)
        resp = self.forward_tcp(packet) if use_tcp else self.forward_udp(packet)
        if resp is None:
            return None
        v4, v6 = extract_dns_ips(resp)
        if v4 or v6:
            self.firewall.add_ips(v4, v6)
        return resp

    def preresolve_exact(self) -> None:
        with self.lock:
            domains = sorted(self.exact)
        for domain in domains:
            for qtype in (1, 28):  # A, AAAA
                resp = self.forward_udp(build_dns_query(domain, qtype))
                if resp:
                    v4, v6 = extract_dns_ips(resp)
                    if v4 or v6:
                        self.firewall.add_ips(v4, v6)

    def bind_udp(self, addr: str, family: int) -> socket.socket:
        sock = socket.socket(family, socket.SOCK_DGRAM)
        sock.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        sock.bind((addr, 53))
        sock.settimeout(1.0)
        return sock

    def serve_udp(self, sock: socket.socket) -> None:
        while self.running:
            try:
                data, peer = sock.recvfrom(4096)
            except socket.timeout:
                continue
            except OSError:
                break
            threading.Thread(target=self._handle_udp_packet, args=(sock, data, peer), daemon=True).start()
        sock.close()

    def _handle_udp_packet(self, sock: socket.socket, data: bytes, peer) -> None:
        resp = self.handle_query(data, use_tcp=False)
        if resp:
            try:
                sock.sendto(resp, peer)
            except OSError:
                pass

    def bind_tcp(self, addr: str, family: int) -> socket.socket:
        sock = socket.socket(family, socket.SOCK_STREAM)
        sock.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        sock.bind((addr, 53))
        sock.listen(64)
        sock.settimeout(1.0)
        return sock

    def serve_tcp(self, sock: socket.socket) -> None:
        while self.running:
            try:
                conn, _peer = sock.accept()
            except socket.timeout:
                continue
            except OSError:
                break
            threading.Thread(target=self._handle_tcp_conn, args=(conn,), daemon=True).start()
        sock.close()

    def _handle_tcp_conn(self, conn: socket.socket) -> None:
        try:
            conn.settimeout(5.0)
            hdr = self._recv_exact(conn, 2)
            if not hdr:
                return
            size = struct.unpack("!H", hdr)[0]
            data = self._recv_exact(conn, size)
            if not data:
                return
            resp = self.handle_query(data, use_tcp=True)
            if resp:
                conn.sendall(struct.pack("!H", len(resp)) + resp)
        except OSError:
            pass
        finally:
            conn.close()


def load_policy(path: str) -> dict:
    with open(path, "r", encoding="utf-8") as fh:
        data = json.load(fh)
    return {
        "ipv4": list(data.get("ipv4") or []),
        "ipv6": list(data.get("ipv6") or []),
        "domains": list(data.get("domains") or []),
        "hash": str(data.get("hash") or ""),
    }


def write_ready(policy_hash: str) -> None:
    tmp = READY_FILE + ".tmp"
    with open(tmp, "w", encoding="utf-8") as fh:
        fh.write(policy_hash)
    os.replace(tmp, READY_FILE)


def main() -> int:
    if len(sys.argv) < 2:
        log("usage: netguard.py <policy.json>")
        return 2
    policy_path = sys.argv[1]
    upstreams = load_or_save_upstreams()
    log(f"upstreams={upstreams}")

    firewall = Firewall(upstreams)
    proxy = DNSProxy(upstreams, firewall)

    def apply_policy(mark_ready: bool = True) -> str:
        policy = load_policy(policy_path)
        firewall.apply(policy["ipv4"], policy["ipv6"])
        proxy.set_domains(policy["domains"])
        proxy.preresolve_exact()
        if mark_ready:
            write_ready(policy["hash"])
        log(f"policy active backend={firewall.backend} ipv4={len(policy['ipv4'])} ipv6={len(policy['ipv6'])} domains={len(policy['domains'])} hash={policy['hash'][:12]}")
        return policy["hash"]

    udp4 = proxy.bind_udp("127.0.0.1", socket.AF_INET)
    tcp4 = proxy.bind_tcp("127.0.0.1", socket.AF_INET)
    listeners = [
        (proxy.serve_udp, udp4),
        (proxy.serve_tcp, tcp4),
    ]
    # Best-effort IPv6 loopback listeners.
    try:
        listeners.append((proxy.serve_udp, proxy.bind_udp("::1", socket.AF_INET6)))
        listeners.append((proxy.serve_tcp, proxy.bind_tcp("::1", socket.AF_INET6)))
    except OSError:
        pass

    policy_hash = apply_policy(mark_ready=False)
    for fn, sock in listeners:
        threading.Thread(target=fn, args=(sock,), daemon=True).start()
    write_local_resolv_conf()
    write_ready(policy_hash)

    stop_event = threading.Event()

    def handle_hup(_signum, _frame) -> None:
        try:
            apply_policy()
        except Exception as exc:
            log(f"reload failed: {exc}")

    def handle_term(_signum, _frame) -> None:
        proxy.running = False
        stop_event.set()

    signal.signal(signal.SIGHUP, handle_hup)
    signal.signal(signal.SIGTERM, handle_term)
    signal.signal(signal.SIGINT, handle_term)

    while not stop_event.is_set():
        stop_event.wait(1.0)
    return 0


if __name__ == "__main__":
    sys.exit(main())

#!/usr/bin/env python3
"""
End-to-end bridge: runs the real EDA.COM on the emulated 8086 (see test_eda.py)
and connects it to the real host (edahost) over UDP on 127.0.0.1.

    python3 tests/agent/bridge.py lan PORT
        The agent is reachable at 127.0.0.1:PORT, as on a LAN.
    python3 tests/agent/bridge.py nat HOSTPORT
        Like 86Box SLiRP: the agent runs "EDA /HOST:10.0.2.2" behind NAT and
        calls home to the host listening on 127.0.0.1:HOSTPORT.

A tiny fake "COMMAND.COM" reads keys from the BIOS buffer and echoes them on
the text screen, so typing can be seen with "edahost screen". The timer ticks
about 18 times a second, as on a PC.
"""
import socket
import struct
import sys
import os
import time

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import test_eda as T   # noqa: E402

GW = bytes([10, 0, 2, 2])
GWMAC = bytes.fromhex("525400123502")
GUEST = bytes([10, 0, 2, 15])


def put_text(m, row, col, s):
    for i, ch in enumerate(s.encode("latin-1")):
        m.mu.mem_write(T.lin(0xB800, (row * 80 + col + i) * 2), bytes([ch, 7]))


ROWS = [(0x02, "1234567890-=", "!@#$%^&*()_+"), (0x10, "qwertyuiop[]", "QWERTYUIOP{}"),
        (0x1E, "asdfghjkl;'`", 'ASDFGHJKL:"~'), (0x2B, "\\zxcvbnm,./", "|ZXCVBNM<>?")]
SCAN2ASCII = {0x39: (32, 32), 0x1C: (13, 13)}
for first, lo, hi in ROWS:
    for i, (a, b) in enumerate(zip(lo, hi)):
        SCAN2ASCII[first + i] = (ord(a), ord(b))
kbd = {"shift": False, "e0": False}


def int9(m):
    """Like the BIOS INT 9 handler: scan codes from the 8042 into the BIOS buffer."""
    for code in m.injected:
        if code == 0xE0:
            kbd["e0"] = True
            continue
        e0, kbd["e0"] = kbd["e0"], False
        if code in (0x2A, 0x36):
            kbd["shift"] = True
        elif code in (0xAA, 0xB6):
            kbd["shift"] = False
        elif code < 0x80 and not e0 and code in SCAN2ASCII:
            ascii_ = SCAN2ASCII[code][1 if kbd["shift"] else 0]
            head, tail = struct.unpack("<HH", m.mem(0x40, 0x1A, 4))
            nxt = tail + 2 if tail + 2 < 0x3E else 0x1E
            if nxt != head:
                m.mu.mem_write(T.lin(0x40, tail), struct.pack("<H", code << 8 | ascii_))
                m.mu.mem_write(T.lin(0x40, 0x1C), struct.pack("<H", nxt))
    m.injected.clear()


def fake_dos(m):
    """Read keys from the BIOS buffer and echo them like a DOS prompt."""
    int9(m)
    head, tail = struct.unpack("<HH", m.mem(0x40, 0x1A, 4))
    col, row = m.mem(0x40, 0x50, 2)
    while head != tail:
        key = struct.unpack("<H", m.mem(0x40, head, 2))[0]
        head = head + 2 if head + 2 < 0x3E else 0x1E
        ascii_ = key & 0xFF
        if ascii_ == 13:
            row = min(row + 1, 24)
            put_text(m, row, 0, "C:\\>")
            col = 4
        elif 32 <= ascii_ < 127:
            put_text(m, row, col, chr(ascii_))
            col = min(col + 1, 79)
    m.mu.mem_write(T.lin(0x40, 0x1A), struct.pack("<H", head))
    m.mu.mem_write(T.lin(0x40, 0x50), bytes([col, row]))


def ip_udp(src, dst, sport, dport, payload, dst_mac, src_mac):
    udp = struct.pack("!HHHH", sport, dport, 8 + len(payload), 0) + payload
    ip = struct.pack("!BBHHHBBH4s4s", 0x45, 0, 20 + len(udp), 1, 0, 64, 17, 0, src, dst)
    ip = ip[:10] + struct.pack("!H", T.csum(ip)) + ip[12:]
    f = T.eth(dst_mac, src_mac, 0x0800, ip + udp)
    return f + b"\0" * max(0, 60 - len(f))


def main():
    mode, port = sys.argv[1], int(sys.argv[2])
    if mode in ("lan", "vga"):
        m = T.Machine(b"IPADDR 192.168.1.50\r\nHOSTNAME BRIDGE\r\n")
        m.run_com(T.PROG_SEG, b"")
    else:
        m = T.Machine(None)
        m.run_com(T.PROG_SEG, b" /ip:10.0.2.15 /name:R486 /host:10.0.2.2")
    if m.resident is None:
        print(m.out.decode("latin-1"))
        sys.exit("EDA.COM did not install")
    for i in range(80 * 25):
        m.mu.mem_write(T.lin(0xB800, i * 2), b" \x07")
    put_text(m, 0, 0, "C:\\>")
    m.mu.mem_write(T.lin(0x40, 0x50), bytes([4, 0]))
    if mode == "vga":                   # a 320x200x256 screen: pixel (x, y) = (x + y) & 255
        v = m.vga = T.FakeVGA(m.mu)
        v.seq[4], v.gc[5], v.atc[0x10] = 0x0E, 0x40, 0x41
        for r, val in {1: 0x4F, 0x12: 0x8F, 7: 0x1F, 9: 0x41, 0x13: 0x28, 0x14: 0x40, 0x17: 0xA3,
                       0x0C: 0, 0x0D: 0}.items():
            v.crtc[r] = val
        m.mu.mem_write(0x449, b"\x13")
        m.mu.mem_write(0xA0000, bytes((x + y) & 255 for y in range(200) for x in range(320)))
    h_ip = [h for h, v in m.handles.items() if v[0] == b"\x08\x00"][0]
    h_arp = [h for h, v in m.handles.items() if v[0] == b"\x08\x06"][0]

    s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    s.bind(("127.0.0.1", port if mode != "nat" else 0))
    s.settimeout(0.055)
    host = ("127.0.0.1", port)          # nat: where the host listens
    peer = None
    print("bridge ready", mode, port, flush=True)
    while True:
        try:
            data, peer = s.recvfrom(2048)
            if mode != "nat":
                m.deliver(T.udp_frame(data, sport=peer[1]), h_ip)
            else:                       # from the host, through "SLiRP": comes from 10.0.2.2
                m.deliver(ip_udp(GW, GUEST, 6510, 6510, data, T.MYMAC, GWMAC), h_ip)
        except socket.timeout:
            pass
        m.sent.clear()
        m.tick()
        fake_dos(m)
        for f in m.sent:
            if f[12:14] == b"\x08\x06" and mode == "nat" and f[38:42] == GW:
                # SLiRP answers ARP for the gateway
                arp = struct.pack("!HHBBH", 1, 0x0800, 6, 4, 2) + GWMAC + GW + T.MYMAC + GUEST
                m.deliver(T.eth(T.MYMAC, GWMAC, 0x0806, arp + b"\0" * 18), h_arp)
            elif f[12:14] == b"\x08\x00":
                ulen = struct.unpack("!H", f[38:40])[0]
                payload = f[42:42 + ulen - 8]
                if mode != "nat":
                    if peer:
                        s.sendto(payload, peer)
                elif f[0:6] == GWMAC and f[30:34] == GW:
                    s.sendto(payload, host)   # beacons and replies go out through the NAT


if __name__ == "__main__":
    main()

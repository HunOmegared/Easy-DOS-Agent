#!/usr/bin/env python3
"""
End-to-end bridge: runs the real EDA.COM on the emulated 8086 (see test_eda.py)
and exposes it as a UDP agent on 127.0.0.1, so the real host (edahost) can talk
to it. A tiny fake "COMMAND.COM" reads keys from the BIOS buffer and echoes them
on the text screen, so typing can be seen with "edahost screen".

    python3 tests/agent/bridge.py PORT
"""
import socket
import struct
import sys
import os

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import test_eda as T   # noqa: E402


def put_text(m, row, col, s):
    for i, ch in enumerate(s.encode("latin-1")):
        m.mu.mem_write(T.lin(0xB800, (row * 80 + col + i) * 2), bytes([ch, 7]))


def fake_dos(m):
    """Read keys from the BIOS buffer and echo them like a DOS prompt."""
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


def main():
    port = int(sys.argv[1])
    m = T.Machine(b"IPADDR 192.168.1.50\r\nHOSTNAME BRIDGE\r\n")
    m.run_com(T.PROG_SEG, b"")
    if m.resident is None:
        print(m.out.decode("latin-1"))
        sys.exit("EDA.COM did not install")
    for i in range(80 * 25):
        m.mu.mem_write(T.lin(0xB800, i * 2), b" \x07")
    put_text(m, 0, 0, "C:\\>")
    m.mu.mem_write(T.lin(0x40, 0x50), bytes([4, 0]))
    h_ip = [h for h, v in m.handles.items() if v[0] == b"\x08\x00"][0]

    s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    s.bind(("127.0.0.1", port))
    print("bridge ready on", port, flush=True)
    while True:
        data, peer = s.recvfrom(2048)
        m.sent.clear()
        # a broadcast HELLO arrives here as a directed one; both take the same path
        m.deliver(T.udp_frame(data, sport=peer[1]), h_ip)
        m.tick()
        fake_dos(m)
        for f in m.sent:
            if f[12:14] != b"\x08\x00":
                continue
            ulen = struct.unpack("!H", f[38:40])[0]
            s.sendto(f[42:42 + ulen - 8], peer)


if __name__ == "__main__":
    main()

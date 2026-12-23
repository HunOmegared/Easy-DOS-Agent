#!/usr/bin/env python3
"""
Runs the real EDA.COM on an emulated 8086 (Unicorn) with a fake DOS and a fake
packet driver, and checks installation, ARP, the UDP operations and removal.

    pip install unicorn
    python3 tests/agent/test_eda.py [path/to/EDA.COM]

Exit code = number of failed checks.
"""
import fnmatch
import struct
import sys
import os
from unicorn import Uc, UC_ARCH_X86, UC_MODE_16, UC_HOOK_INTR, UC_HOOK_INSN, UC_HOOK_CODE
from unicorn.x86_const import *

HERE = os.path.dirname(os.path.abspath(__file__))
COM = os.path.join(HERE, "..", "..", "agent", "EDA.COM")

PROG_SEG = 0x1000
ENV_SEG = 0x0F00
BIOS_SEG = 0xF000
STOP = (BIOS_SEG, 0x0FF0)          # HLT, used as return address
IRET08 = (BIOS_SEG, 0x0000)
IRET2F = (BIOS_SEG, 0x0010)
PKTDRV = (BIOS_SEG, 0x0100)
CLIENT = (0x6000, 0x0000)
CLIENT_BUF = (0x6000, 0x1000)
MYMAC = bytes.fromhex("525400123456")
PCMAC = bytes.fromhex("0a0b0c0d0e0f")
PCIP = bytes([192, 168, 1, 10])
AGIP = bytes([192, 168, 1, 50])

failures = 0


def check(what, ok):
    global failures
    print("%-66s %s" % (what, "ok" if ok else "FAIL"))
    if not ok:
        failures += 1


def lin(seg, off):
    return (seg << 4) + off


class Machine:
    def __init__(self, cfg_text=b"", cmdline=b"", envvar=b"MTCPCFG", model=0xFC):
        self.mu = Uc(UC_ARCH_X86, UC_MODE_16)
        self.mu.mem_map(0, 0x110000)
        self.vectors = {}
        self.out = bytearray()
        self.sent = []
        self.handles = {}
        self.released = []
        self.freed = []
        self.resident = None
        self.installed_seg = None
        self.xms = None                     # fake XMS driver: {handle: bytearray}
        self.spk = []                       # speaker / PIT channel 2 writes
        self.pic_isr = 0
        self.imr = [0xB8, 0xF3]       # PIC masks (master, slave)
        self.clobber32 = False
        self.imr_log = []
        self.cfg = cfg_text
        self.exit_code = None
        self.next_handle = 0x10
        self.kbc_cmd = None          # fake 8042: last command written to port 64h
        self.kbc_obf = 0             # output buffer full
        self.kbc_stuck = False       # nobody reads port 60h (INT 9 never runs)
        self.injected = []           # bytes written with D2h
        self.aux = []                # bytes written with D3h (mouse)
        self.mouse = None            # (x, y, buttons) of a fake INT 33h driver
        self.kbc_other = []          # anything else written to 60h/64h
        self.kbc_lag = 0             # status reads before a D2h byte shows up
        self.kbc_delay = 0
        self.kbc_pending = None
        self.kbc_seen = []           # bytes that really reached INT 9
        self.kbc_overrun = 0
        # fake DOS state: InDOS at 0070:0001, ErrorMode at 0070:0000
        self.dosver = 0x1606
        self.psp = 0x5000
        self.dta = (0x5000, 0x0080)
        self.files = {"C:\\CONFIG.SYS": bytearray(b"FILES=40\r\nBUFFERS=20\r\n"),
                      "C:\\AUTOEXEC.BAT": bytearray(b"@ECHO OFF\r\nPROMPT $P$G\r\n")}
        self.dirs = {"C:\\", "C:\\EDA", "C:\\MTCP"}
        if cfg_text is not None:
            self.files["C:\\MTCP\\TCP.CFG"] = bytearray(cfg_text)
        self.handles_fs = {}
        self.next_fh = 5
        self.find = None
        self.dos_calls = []
        mu = self.mu
        mu.mem_write(lin(0xF000, 0xFFFE), bytes([model]))
        # BIOS stubs
        mu.mem_write(lin(*IRET08), b"\xCF")
        mu.mem_write(lin(*IRET2F), b"\xCF")
        mu.mem_write(lin(*STOP), b"\xF4")
        mu.mem_write(0xFFFF0, b"\xEA" + struct.pack("<HH", STOP[1], STOP[0]))   # "reset" ends at STOP
        # fake packet driver: signature, then "INT F0h (Python) / RETF 2" (keeps the flags)
        mu.mem_write(lin(*PKTDRV), b"\xEB\x0A\x00PKT DRVR\x00\xCD\xF0\xCA\x02\x00")
        # fake network program (like mTCP): receiver is "INT F1h / RETF"
        mu.mem_write(lin(*CLIENT), b"\xCD\xF1\xCB")
        self.client_got = []
        self.client_full = False
        mu.mem_write(lin(PKTDRV[0], PKTDRV[1] + 0x20), b"NE2000\x00")
        self.pkt_before = bytes(mu.mem_read(lin(*PKTDRV), 0x40))
        mu.mem_write(lin(BIOS_SEG, 0x0200), b"\xCF" * 256)     # default: IRET
        for v in range(256):
            self.set_vec(v, (BIOS_SEG, 0x0200 + v))
        self.set_vec(0x08, IRET08)
        self.set_vec(0x2F, IRET2F)
        self.set_vec(0x60, PKTDRV)
        # BIOS data area: 80x25 colour text, AT keyboard buffer
        bda = lin(0x40, 0)
        mu.mem_write(bda + 0x49, bytes([3]))
        mu.mem_write(bda + 0x4A, struct.pack("<H", 80))
        mu.mem_write(bda + 0x84, bytes([24]))
        mu.mem_write(bda + 0x4C, struct.pack("<H", 4000))
        mu.mem_write(bda + 0x4E, struct.pack("<H", 0))
        mu.mem_write(bda + 0x62, bytes([0]))
        mu.mem_write(bda + 0x50, bytes([5, 7]))     # col 5, row 7
        mu.mem_write(bda + 0x63, struct.pack("<H", 0x3D4))
        mu.mem_write(bda + 0x60, struct.pack("<H", 0x0607))
        mu.mem_write(bda + 0x80, struct.pack("<HH", 0x1E, 0x3E))
        mu.mem_write(bda + 0x1A, struct.pack("<HH", 0x1E, 0x1E))
        # environment
        mu.mem_write(lin(ENV_SEG, 0), b"PATH=C:\\DOS\x00MTCPX=1\x00" + envvar + b"=C:\\MTCP\\TCP.CFG\x00\x00")
        mu.hook_add(UC_HOOK_INTR, self.on_int)
        self.vga = None
        mu.hook_add(UC_HOOK_INSN, self.on_in, None, 1, 0, UC_X86_INS_IN)
        mu.hook_add(UC_HOOK_INSN, self.on_out, None, 1, 0, UC_X86_INS_OUT)

    # --- helpers --------------------------------------------------------------
    def set_vec(self, v, segoff):
        self.vectors[v] = segoff
        self.mu.mem_write(v * 4, struct.pack("<HH", segoff[1], segoff[0]))

    def r(self, reg):
        return self.mu.reg_read(reg)

    def w(self, reg, val):
        self.mu.reg_write(reg, val)

    def mem(self, seg, off, n):
        return bytes(self.mu.mem_read(lin(seg, off), n))

    def asciiz(self, seg, off):
        b = bytearray()
        while True:
            c = self.mem(seg, off + len(b), 1)[0]
            if c == 0:
                return bytes(b)
            b.append(c)

    def indos(self, v):
        self.mu.mem_write(lin(0x70, 1), bytes([v]))

    def errmode(self, v):
        self.mu.mem_write(lin(0x70, 0), bytes([v]))

    @staticmethod
    def norm(p):
        return p.decode("latin-1").upper().replace("/", "\\")

    def fail(self, code):
        self.w(UC_X86_REG_AX, code)
        self.set_cf(True)

    def ok(self, ax=None):
        if ax is not None:
            self.w(UC_X86_REG_AX, ax)
        self.set_cf(False)

    def parent(self, path):
        d = path.rsplit("\\", 1)[0]
        return d + "\\" if len(d) == 2 else d

    def find_next(self):
        if not self.find:
            return self.fail(18)
        name, attr, size = self.find.pop(0)
        seg, off = self.dta
        rec = bytes([attr]) + struct.pack("<HHI", 0x6000, 0x5991, size) + name.encode().ljust(13, b"\0")[:13]
        self.mu.mem_write(lin(seg, off + 21), rec)
        self.ok(0)

    def fileop(self, ah, al):
        ds, dx, bx, cx = (self.r(r) for r in (UC_X86_REG_DS, UC_X86_REG_DX, UC_X86_REG_BX, UC_X86_REG_CX))
        self.dos_calls.append(ah)
        if ah in (0x3C, 0x3D, 0x41, 0x39, 0x4E):
            path = self.norm(self.asciiz(ds, dx))
        if ah == 0x3C:
            if self.parent(path) not in self.dirs:
                return self.fail(3)
            self.files[path] = bytearray()
            self.handles_fs[self.next_fh] = [path, 0]
        elif ah == 0x3D:
            if path not in self.files:
                return self.fail(2)
            self.handles_fs[self.next_fh] = [path, 0]
        if ah in (0x3C, 0x3D):
            self.next_fh += 1
            return self.ok(self.next_fh - 1)
        if ah == 0x3E:
            return self.ok() if self.handles_fs.pop(bx, None) else self.fail(6)
        if ah in (0x3F, 0x40, 0x42):
            h = self.handles_fs.get(bx)
            if not h:
                return self.fail(6)
            data = self.files[h[0]]
            if ah == 0x3F:
                chunk = bytes(data[h[1]:h[1] + cx])
                self.mu.mem_write(lin(ds, dx), chunk)
                h[1] += len(chunk)
                return self.ok(len(chunk))
            if ah == 0x40:
                buf = self.mem(ds, dx, cx)
                if cx == 0:
                    del data[h[1]:]
                else:
                    if len(data) < h[1]:
                        data.extend(b"\0" * (h[1] - len(data)))
                    data[h[1]:h[1] + cx] = buf
                    h[1] += cx
                return self.ok(cx)
            pos = (cx << 16) | dx
            h[1] = {0: pos, 1: h[1] + pos, 2: len(data) + pos}[al]
            self.w(UC_X86_REG_DX, h[1] >> 16)
            return self.ok(h[1] & 0xFFFF)
        if ah == 0x41:
            return self.ok() if self.files.pop(path, None) is not None else self.fail(2)
        if ah == 0x39:
            if path in self.dirs or path in self.files:
                return self.fail(5)
            self.dirs.add(path)
            return self.ok()
        if ah == 0x4E:
            d, mask = path.rsplit("\\", 1)
            d = d + "\\" if len(d) == 2 else d
            if d not in self.dirs:
                return self.fail(3)
            mask = "*" if mask == "*.*" else mask
            found = []
            for f, data in sorted(self.files.items()):
                if self.parent(f) == d and fnmatch.fnmatch(f.rsplit("\\", 1)[1], mask):
                    found.append((f.rsplit("\\", 1)[1], 0x20, len(data)))
            if cx & 0x10:
                for sub in sorted(self.dirs):
                    if sub != d and self.parent(sub) == d and fnmatch.fnmatch(sub.rsplit("\\", 1)[1], mask):
                        found.append((sub.rsplit("\\", 1)[1], 0x10, 0))
            self.find = found
            if not found:
                return self.fail(18)
            return self.find_next()
        if ah == 0x4F:
            return self.find_next()
        raise RuntimeError("fileop %02X" % ah)

    def xms_call(self, ah):
        if ah == 0x09:
            kb = self.r(UC_X86_REG_DX)
            if kb > self.xms_free:
                self.w(UC_X86_REG_AX, 0)
                self.w(UC_X86_REG_BX, 0xA0)
                return
            h = max(self.xms, default=0) + 1
            self.xms[h] = bytearray(kb * 1024)
            self.xms_free -= kb
            self.w(UC_X86_REG_AX, 1)
            self.w(UC_X86_REG_DX, h)
        elif ah == 0x0A:
            h = self.r(UC_X86_REG_DX)
            ok = self.xms.pop(h, None) is not None
            self.w(UC_X86_REG_AX, 1 if ok else 0)
        elif ah == 0x0B:
            ds, si = self.r(UC_X86_REG_DS), self.r(UC_X86_REG_SI)
            n, sh, so, dh, do = struct.unpack("<IHIHI", self.mem(ds, si, 16))
            self.xms_moves.append((n, sh, so, dh, do, self.r(UC_X86_REG_EFLAGS) & 0x200))
            def where(h, o):
                if h == 0:
                    return None, lin(o >> 16, o & 0xFFFF)
                return self.xms.get(h), o
            sb, sa = where(sh, so)
            db, da = where(dh, do)
            if n & 1 or (sh and sb is None) or (dh and db is None) \
                    or (sb is not None and sa + n > len(sb)) or (db is not None and da + n > len(db)):
                self.w(UC_X86_REG_AX, 0)
                self.w(UC_X86_REG_BX, 0xA7)
                return
            data = bytes(sb[sa:sa + n]) if sb is not None else bytes(self.mu.mem_read(sa, n))
            if db is not None:
                db[da:da + n] = data
            else:
                self.mu.mem_write(da, data)
            self.w(UC_X86_REG_AX, 1)
        else:
            raise RuntimeError("XMS %02Xh" % ah)

    def set_cf(self, on):
        fl = self.r(UC_X86_REG_EFLAGS)
        self.w(UC_X86_REG_EFLAGS, (fl | 1) if on else (fl & ~1))

    def on_in(self, uc, port, size, user):
        if self.vga is not None and port in FakeVGA.PORTS:
            return self.vga.inp(port)
        if port == 0x20:
            return self.pic_isr
        if port == 0x21:
            return self.imr[0]
        if port == 0xA1:
            return self.imr[1]
        if port == 0x64:
            # like 86Box: a byte written with D2h shows up in the output buffer
            # only after a few status reads; then INT 9 takes it
            if self.kbc_delay > 0:
                self.kbc_delay -= 1
                if self.kbc_delay == 0:
                    self.kbc_obf = 1
                    self.kbc_seen.append(self.kbc_pending)
                return 0
            st = self.kbc_obf
            if self.kbc_obf and not self.kbc_stuck:
                self.kbc_obf = 0     # INT 9 runs and reads port 60h
            return st
        return 0

    def on_out(self, uc, port, size, value, user):
        if port in (0x21, 0xA1):
            i = 0 if port == 0x21 else 1
            self.imr[i] = value & 0xFF
            self.imr_log.append((port, value & 0xFF, uc.reg_read(UC_X86_REG_EFLAGS) & 0x200))
            return
        if self.vga is not None and port in FakeVGA.PORTS:
            self.vga.outp(port, value & 0xFF)
        elif port in (0x42, 0x43, 0x61):
            self.spk.append((port, value & 0xFF))
        elif port in (0x3B4, 0x3B5, 0x3D4, 0x3D5):
            self.kbc_other.append((port, value))    # video (CRTC) writes, also recorded
        elif port == 0x64:
            if value in (0xD2, 0xD3):
                self.kbc_cmd = value
            elif value not in (0x0B, 0x0A):
                self.kbc_other.append((port, value))
        elif port == 0x60:
            if self.kbc_cmd == 0xD3:
                self.kbc_cmd = None
                self.aux.append(value)
                self.kbc_obf = 1             # the IRQ 12 handler reads it
            elif self.kbc_cmd == 0xD2:
                if self.kbc_delay or self.kbc_obf:
                    self.kbc_overrun += 1    # written before INT 9 got the last one
                self.injected.append(value)
                self.kbc_cmd = None
                if self.kbc_lag:
                    self.kbc_pending = value
                    self.kbc_delay = self.kbc_lag
                else:
                    self.kbc_obf = 1
                    self.kbc_seen.append(value)
            else:
                self.kbc_other.append((port, value))

    # --- interrupts -------------------------------------------------------------
    def on_int(self, uc, intno, user):
        ax = self.r(UC_X86_REG_AX)
        ah, al = ax >> 8, ax & 0xFF
        if intno == 0x21:
            self.dos(ah, al)
        elif intno == 0x2F:
            if ax == 0xAD80 and getattr(self, 'keyb', False):
                self.w(UC_X86_REG_AX, 0xADFF)
            if ax == 0x4A10:
                self.smartdrv_commit = self.r(UC_X86_REG_BX) == 1
            if ah == 0xE7 and al in (0, 0xFE) and self.installed_seg is not None:
                # run the resident copy's own INT 2Fh handler, as DOS would
                seg, off = self.vectors[0x2F]
                if seg == self.installed_seg:
                    sp = self.r(UC_X86_REG_SP)
                    self.push(0x0202)
                    self.push(self.r(UC_X86_REG_CS))
                    self.push(self.r(UC_X86_REG_IP))
                    self.w(UC_X86_REG_CS, seg)
                    self.w(UC_X86_REG_IP, off)
                elif al == 0xFE:                    # an early build does not know "detach"
                    pass
                else:                               # an older build answers without CX
                    self.w(UC_X86_REG_AX, (ax & 0xFF00) | 0xFF)
                    self.w(UC_X86_REG_BX, 0x4144)
                    self.w(UC_X86_REG_ES, self.installed_seg)
            if ax == 0x4300 and self.xms is not None:
                self.w(UC_X86_REG_AX, 0x4380)
            if ax == 0x4310 and self.xms is not None:
                self.w(UC_X86_REG_ES, 0xF000)
                self.w(UC_X86_REG_BX, 0x0300)
        elif intno == 0xF2:
            self.xms_call(ah)
        elif intno == 0x33 and ax == 3 and self.mouse is not None:
            x, y, b = self.mouse
            self.w(UC_X86_REG_BX, b)
            self.w(UC_X86_REG_CX, x)
            self.w(UC_X86_REG_DX, y)
        elif intno in (0x60, 0xF0):
            self.pkt(ah, al)
        elif intno == 0xF1:
            self.client_rcv()
        else:
            raise RuntimeError("unexpected INT %02Xh AX=%04X" % (intno, ax))

    def dos(self, ah, al):
        ds = self.r(UC_X86_REG_DS)
        dx = self.r(UC_X86_REG_DX)
        if ah == 0x09:
            off = dx
            while True:
                c = self.mem(ds, off, 1)
                if c == b"$":
                    break
                self.out += c
                off += 1
        elif ah == 0x02:
            self.out.append(dx & 0xFF)
        elif ah == 0x30:
            self.w(UC_X86_REG_AX, self.dosver)
        elif ah == 0x66 and al == 1:
            self.w(UC_X86_REG_BX, getattr(self, 'codepage', 437))
            self.w(UC_X86_REG_DX, 437)
            self.set_cf(False)
        elif ah == 0x34:
            self.w(UC_X86_REG_ES, 0x70)
            self.w(UC_X86_REG_BX, 1)
        elif ah == 0x50:
            self.psp = self.r(UC_X86_REG_BX)
        elif ah == 0x51:
            self.w(UC_X86_REG_BX, self.psp)
        elif ah == 0x1A:
            self.dta = (ds, dx)
        elif ah == 0x2F:
            self.w(UC_X86_REG_ES, self.dta[0])
            self.w(UC_X86_REG_BX, self.dta[1])
        elif ah in (0x3C, 0x3D, 0x3E, 0x3F, 0x40, 0x41, 0x42, 0x39, 0x4E, 0x4F):
            self.fileop(ah, al)
        elif ah == 0x35:
            seg, off = self.vectors[al]
            self.w(UC_X86_REG_ES, seg)
            self.w(UC_X86_REG_BX, off)
        elif ah == 0x25:
            self.set_vec(al, (ds, dx))
        elif ah == 0x49:
            self.freed.append(self.r(UC_X86_REG_ES))
            self.set_cf(False)
        elif ah == 0x0D:
            self.dos_calls.append(0x0D)
        elif ah == 0x31:
            self.resident = dx
            self.exit_code = al
            self.mu.emu_stop()
        elif ah == 0x4C:
            self.exit_code = al
            self.mu.emu_stop()
        else:
            raise RuntimeError("unexpected DOS call AH=%02X" % ah)

    def client_rcv(self):
        if self.r(UC_X86_REG_AX) == 0:
            if self.client_full:
                self.w(UC_X86_REG_ES, 0)
                self.w(UC_X86_REG_DI, 0)
            else:
                self.w(UC_X86_REG_ES, CLIENT_BUF[0])
                self.w(UC_X86_REG_DI, CLIENT_BUF[1])
        else:
            ds, si, cx = self.r(UC_X86_REG_DS), self.r(UC_X86_REG_SI), self.r(UC_X86_REG_CX)
            self.client_got.append((self.r(UC_X86_REG_BX), (ds, si), self.mem(ds, si, cx)))

    def pktcall(self, regs):
        """A network program calls the packet driver interrupt (now the agent's)."""
        seg, off = self.vectors[0x60]
        self.call_far(seg, off, regs, interrupt=True)
        return self.r(UC_X86_REG_AX), self.r(UC_X86_REG_EFLAGS) & 1, self.r(UC_X86_REG_DX) >> 8

    def pkt(self, ah, al):
        if ah == 0x01:
            # like a real driver: DS:SI = driver name (this changes DS!)
            self.w(UC_X86_REG_BX, 11)
            self.w(UC_X86_REG_CX, 0x0100)      # class 1, number 0
            self.w(UC_X86_REG_DX, 1)
            self.w(UC_X86_REG_DS, PKTDRV[0])
            self.w(UC_X86_REG_SI, PKTDRV[1] + 0x20)
            self.set_cf(False)
        elif ah == 0x02:
            ds, si, cx = self.r(UC_X86_REG_DS), self.r(UC_X86_REG_SI), self.r(UC_X86_REG_CX)
            t = self.mem(ds, si, cx)
            h = self.next_handle
            self.next_handle += 1
            self.handles[h] = (t, self.r(UC_X86_REG_ES), self.r(UC_X86_REG_DI), al)
            self.w(UC_X86_REG_AX, h)
            self.set_cf(False)
        elif ah == 0x03:
            self.released.append(self.r(UC_X86_REG_BX))
            self.set_cf(False)
        elif ah == 0x04:
            ds, si, cx = self.r(UC_X86_REG_DS), self.r(UC_X86_REG_SI), self.r(UC_X86_REG_CX)
            self.sent.append(self.mem(ds, si, cx))
            self.w(UC_X86_REG_ES, 0x7777)          # careless driver
            if self.clobber32:                     # a 386 driver that does not keep
                for r in (UC_X86_REG_EAX, UC_X86_REG_EBX, UC_X86_REG_ECX, UC_X86_REG_EDX,
                          UC_X86_REG_ESI, UC_X86_REG_EDI, UC_X86_REG_EBP):
                    self.mu.reg_write(r, (0xDEAD << 16) | (self.mu.reg_read(r) & 0xFFFF))
                self.w(UC_X86_REG_FS, 0x0BAD)
                self.w(UC_X86_REG_GS, 0x0BAD)
            self.set_cf(False)
        elif ah == 0x06:
            self.mu.mem_write(lin(self.r(UC_X86_REG_ES), self.r(UC_X86_REG_DI)), MYMAC)
            self.w(UC_X86_REG_CX, 6)
            self.set_cf(False)
        else:
            raise RuntimeError("unexpected packet driver call AH=%02X" % ah)

    # --- running code -----------------------------------------------------------
    def run_com(self, seg, cmdline, com=None):
        mu = self.mu
        mu.mem_write(lin(seg, 0), b"\xCD\x20" + b"\x00" * 0xFE)
        mu.mem_write(lin(seg, 0x2C), struct.pack("<H", ENV_SEG))
        mu.mem_write(lin(seg, 0x80), bytes([len(cmdline)]) + cmdline + b"\r")
        mu.mem_write(lin(seg, 0x100), open(com or COM, "rb").read())
        for reg in (UC_X86_REG_CS, UC_X86_REG_DS, UC_X86_REG_ES, UC_X86_REG_SS):
            self.w(reg, seg)
        self.w(UC_X86_REG_SP, 0xFFFE)
        self.out = bytearray()
        self.exit_code = None
        mu.emu_start(lin(seg, 0x100), 0xFFFFF, count=2000000)
        return self.exit_code

    def push(self, val):
        sp = (self.r(UC_X86_REG_SP) - 2) & 0xFFFF
        self.w(UC_X86_REG_SP, sp)
        self.mu.mem_write(lin(self.r(UC_X86_REG_SS), sp), struct.pack("<H", val))

    def call_far(self, seg, off, regs, interrupt=False):
        self.w(UC_X86_REG_SS, 0x3000)
        self.w(UC_X86_REG_SP, 0xFFF0)
        for reg, val in regs.items():
            self.w(reg, val)
        if interrupt:
            self.push(0x0202)
        self.push(STOP[0])
        self.push(STOP[1])
        self.w(UC_X86_REG_CS, seg)
        self.mu.emu_start(lin(seg, off), lin(*STOP), count=500000)
        ok = (self.r(UC_X86_REG_CS), self.r(UC_X86_REG_IP)) == STOP
        if not ok:
            raise RuntimeError("did not return to the stop address")

    def deliver(self, frame, handle):
        """Deliver a frame the way a packet driver does (two upcalls)."""
        t, seg, off, _ = self.handles[handle]
        self.call_far(seg, off, {UC_X86_REG_AX: 0, UC_X86_REG_BX: handle, UC_X86_REG_CX: len(frame),
                                 UC_X86_REG_DS: 0, UC_X86_REG_ES: 0x1234, UC_X86_REG_DI: 0x5678})
        es, di = self.r(UC_X86_REG_ES), self.r(UC_X86_REG_DI)
        if es == 0 and di == 0:
            return False
        self.mu.mem_write(lin(es, di), frame)
        self.call_far(seg, off, {UC_X86_REG_AX: 1, UC_X86_REG_BX: handle, UC_X86_REG_CX: len(frame),
                                 UC_X86_REG_DS: es, UC_X86_REG_SI: di})
        return True

    TICK_REGS = {UC_X86_REG_AX: 0x1111, UC_X86_REG_BX: 0x2222, UC_X86_REG_CX: 0x3333,
                 UC_X86_REG_DX: 0x6666, UC_X86_REG_SI: 0x7777, UC_X86_REG_DI: 0x8888,
                 UC_X86_REG_BP: 0x9999, UC_X86_REG_DS: 0x4444, UC_X86_REG_ES: 0x5555}

    def int28(self):
        seg, off = self.vectors[0x28]
        self.call_far(seg, off, {UC_X86_REG_DS: 0x4444}, interrupt=True)

    def tick(self):
        t = struct.unpack("<I", bytes(self.mu.mem_read(0x46C, 4)))[0] + 1
        self.mu.mem_write(0x46C, struct.pack("<I", t))      # as the BIOS does
        seg, off = self.vectors[0x08]
        self.call_far(seg, off, dict(self.TICK_REGS), interrupt=True)
        self.tick_regs_ok = all(self.r(reg) == val for reg, val in self.TICK_REGS.items()) \
            and self.r(UC_X86_REG_SS) == 0x3000 and self.r(UC_X86_REG_SP) == 0xFFF0


# --- frame builders -------------------------------------------------------------
def csum(b):
    if len(b) % 2:
        b += b"\0"
    s = sum(struct.unpack("!%dH" % (len(b) // 2), b))
    while s >> 16:
        s = (s & 0xFFFF) + (s >> 16)
    return (~s) & 0xFFFF


def eth(dst, src, typ, payload):
    return dst + src + struct.pack("!H", typ) + payload


def arp_request(target_ip):
    a = struct.pack("!HHBBH", 1, 0x0800, 6, 4, 1) + PCMAC + PCIP + b"\0" * 6 + target_ip
    return eth(b"\xff" * 6, PCMAC, 0x0806, a + b"\0" * 18)


def udp_frame(payload, dst_ip=AGIP, dst_mac=MYMAC, dport=6510, sport=40000, frag=0):
    udp = struct.pack("!HHHH", sport, dport, 8 + len(payload), 0) + payload
    ip = struct.pack("!BBHHHBBH4s4s", 0x45, 0, 20 + len(udp), 1, frag, 64, 17, 0, PCIP, dst_ip)
    ip = ip[:10] + struct.pack("!H", csum(ip)) + ip[12:]
    f = eth(dst_mac, PCMAC, 0x0800, ip + udp)
    if len(f) < 60:
        f += b"\0" * (60 - len(f))
    return f


def req(op, seq, args=b""):
    return b"ED" + bytes([1, op]) + struct.pack("<H", seq) + args


def parse_reply(frame):
    """Returns (ok, header fields, data) for a UDP reply frame from the agent."""
    if frame[0:6] != PCMAC or frame[6:12] != MYMAC or frame[12:14] != b"\x08\x00":
        return None
    ip = frame[14:34]
    if csum(ip) != 0:
        return None
    total = struct.unpack("!H", ip[2:4])[0]
    if ip[9] != 17 or ip[12:16] != AGIP or ip[16:20] != PCIP:
        return None
    sport, dport, ulen, _ = struct.unpack("!HHHH", frame[34:42])
    if sport != 6510 or dport != 40000 or ulen != total - 20:
        return None
    p = frame[42:42 + ulen - 8]
    if p[:3] != b"ED\x01":
        return None
    return p[3], struct.unpack("<H", p[4:6])[0], p[6], p[7:]


def main():
    cfg = (b"# mTCP\r\nPACKETINT 0x60\r\nipaddr 192.168.1.50\r\nNETMASK 255.255.255.0\r\n"
           b"HOSTNAME_ASSIGNED 86Box\r\nHOSTNAME retro486\r\n")
    m = Machine(cfg)
    code = m.run_com(PROG_SEG, b"")
    out = m.out.decode("latin-1")
    print(out)
    check("install: stays resident (AH=31h)", m.resident is not None and code == 0)
    check("install: resident size below 18 KB", m.resident is not None and m.resident * 16 < 18432)
    check("install: IP, port, name, INT from MTCP.CFG in the message",
          "192.168.1.50 UDP port 6510, name RETRO486, packet driver INT 60h" in out)
    check("install: INT 08h, 13h, 28h, 2Fh and the packet driver INT hooked",
          all(m.vectors[v][0] == PROG_SEG for v in (0x08, 0x13, 0x28, 0x2F, 0x60)))
    check("install: the agent's INT 60h looks like a packet driver",
          m.mem(m.vectors[0x60][0], m.vectors[0x60][1] + 3, 8) == b"PKT DRVR")
    types = sorted(v[0] for v in m.handles.values())
    check("install: IP and ARP types registered", types == [b"\x08\x00", b"\x08\x06"])
    check("install: environment freed", ENV_SEG in m.freed)
    check("install: packet driver memory untouched",
          bytes(m.mu.mem_read(lin(*PKTDRV), 0x40)) == m.pkt_before)
    h_ip = [h for h, v in m.handles.items() if v[0] == b"\x08\x00"][0]
    h_arp = [h for h, v in m.handles.items() if v[0] == b"\x08\x06"][0]

    # ARP
    m.sent.clear()
    check("ARP: frame accepted", m.deliver(arp_request(AGIP), h_arp))
    m.tick()
    ok = len(m.sent) == 1
    if ok:
        f = m.sent[0]
        ok = (len(f) == 60 and f[0:6] == PCMAC and f[6:12] == MYMAC and f[12:14] == b"\x08\x06"
              and f[20:22] == b"\x00\x02" and f[22:28] == MYMAC and f[28:32] == AGIP
              and f[32:38] == PCMAC and f[38:42] == PCIP)
    check("ARP: correct reply", ok)
    m.sent.clear()
    m.deliver(arp_request(bytes([192, 168, 1, 99])), h_arp)
    m.tick()
    check("ARP: request for another address ignored", len(m.sent) == 0)

    # HELLO, unicast
    m.sent.clear()
    m.deliver(udp_frame(req(1, 7)), h_ip)
    m.tick()
    rep = parse_reply(m.sent[0]) if len(m.sent) == 1 else None
    ok = rep is not None and rep[0] == 0x81 and rep[1] == 7 and rep[2] == 0
    if ok:
        d = rep[3]
        ok = d[0] == 1 and d[1] == 0 and d[2] == 4 and d[3] == 6 and d[4] == 22 and d[12:13] == b"\x08" \
            and d[13:21] == b"RETRO486"
    check("HELLO: reply with version, DOS 6.22 and name", ok)

    # HELLO, broadcast (discovery)
    m.sent.clear()
    m.deliver(udp_frame(req(1, 8), dst_ip=b"\xff" * 4, dst_mac=b"\xff" * 6), h_ip)
    m.tick()
    rep = parse_reply(m.sent[0]) if len(m.sent) == 1 else None
    check("HELLO: broadcast answered (discovery)", rep is not None and rep[1] == 8)

    # VIDEO
    m.sent.clear()
    m.deliver(udp_frame(req(2, 9)), h_ip)
    m.tick()
    rep = parse_reply(m.sent[0]) if len(m.sent) == 1 else None
    ok = rep is not None and rep[0] == 0x82
    if ok:
        mode, cols, rows, psize, poff, page, cur, crtc, shape = struct.unpack("<BHBHHBHHH", rep[3][:15])
        ok = (mode, cols, rows, psize, page, cur, crtc) == (3, 80, 24, 4000, 0, 0x0705, 0x3D4)
    check("VIDEO: mode 3, 80x25, cursor, CRTC 3D4h", ok)

    # PEEK the screen
    text = b"".join(bytes([c, 0x07]) for c in b"C:\\>DIR" + b" " * 73)
    m.mu.mem_write(lin(0xB800, 0), text)
    m.sent.clear()
    m.deliver(udp_frame(req(3, 10, struct.pack("<HHH", 0xB800, 0, 160))), h_ip)
    m.tick()
    rep = parse_reply(m.sent[0]) if len(m.sent) == 1 else None
    ok = rep is not None and rep[2] == 0 and rep[3][:6] == struct.pack("<HHH", 0xB800, 0, 160) and rep[3][6:] == text
    check("PEEK: first screen row read back", ok)
    m.sent.clear()
    m.deliver(udp_frame(req(3, 11, struct.pack("<HHH", 0xB800, 0, 1400))), h_ip)
    m.tick()
    rep = parse_reply(m.sent[0]) if len(m.sent) == 1 else None
    check("PEEK: 1400 bytes in one reply", rep is not None and rep[2] == 0 and len(rep[3]) == 1406
          and len(m.sent[0]) == 42 + 7 + 1406)
    m.sent.clear()
    m.deliver(udp_frame(req(3, 12, struct.pack("<HHH", 0xB800, 0, 1401))), h_ip)
    m.tick()
    rep = parse_reply(m.sent[0]) if len(m.sent) == 1 else None
    check("PEEK: 1401 bytes refused (status 2)", rep is not None and rep[2] == 2 and rep[3] == b"")
    m.sent.clear()
    m.deliver(udp_frame(req(3, 13, b"\x00\xb8")), h_ip)
    m.tick()
    rep = parse_reply(m.sent[0]) if len(m.sent) == 1 else None
    check("PEEK: short arguments refused (status 2)", rep is not None and rep[2] == 2)

    # KEYS
    keys = [0x2064, 0x1769, 0x1372, 0x1C0D]     # d i r Enter
    m.sent.clear()
    m.deliver(udp_frame(req(4, 14, bytes([len(keys)]) + b"".join(struct.pack("<H", k) for k in keys))), h_ip)
    m.tick()
    rep = parse_reply(m.sent[0]) if len(m.sent) == 1 else None
    head, tail = struct.unpack("<HH", m.mem(0x40, 0x1A, 4))
    buf = struct.unpack("<4H", m.mem(0x40, 0x1E, 8))
    check("KEYS: 4 keys stored in the BIOS buffer", rep is not None and rep[3] == b"\x04"
          and head == 0x1E and tail == 0x26 and list(buf) == keys)
    many = [0x1E61] * 20
    m.sent.clear()
    m.deliver(udp_frame(req(4, 15, bytes([20]) + b"".join(struct.pack("<H", k) for k in many))), h_ip)
    m.tick()
    rep = parse_reply(m.sent[0]) if len(m.sent) == 1 else None
    check("KEYS: full buffer stops at 15 keys in total (11 more)", rep is not None and rep[3] == bytes([11]))
    # XT BIOS: buffer pointers at 80h are garbage
    m.mu.mem_write(lin(0x40, 0x1A), struct.pack("<HH", 0x1E, 0x1E))
    m.mu.mem_write(lin(0x40, 0x80), struct.pack("<HH", 0, 0))
    m.sent.clear()
    m.deliver(udp_frame(req(4, 16, b"\x01" + struct.pack("<H", 0x1C0D))), h_ip)
    m.tick()
    check("KEYS: XT BIOS without buffer pointers uses 1Eh-3Eh",
          struct.unpack("<HH", m.mem(0x40, 0x1A, 4)) == (0x1E, 0x20) and m.mem(0x40, 0x1E, 2) == b"\x0d\x1c")

    # SCAN through the keyboard controller (AT: model byte FCh)
    rep = None
    m.sent.clear()
    m.deliver(udp_frame(req(1, 30)), h_ip)
    m.tick()
    rep = parse_reply(m.sent[0]) if len(m.sent) == 1 else None
    check("HELLO: flag bit 1 = keyboard controller present", rep is not None and rep[3][5] & 2 == 2)
    codes = bytes([0x2A, 0x23, 0xA3, 0xAA, 0x17, 0x97, 0xE0, 0x48, 0xE0, 0xC8, 0x1C, 0x9C])  # H i Up Enter
    m.sent.clear()
    m.injected.clear()
    m.deliver(udp_frame(req(6, 31, bytes([len(codes)]) + codes)), h_ip)
    m.tick()
    rep = parse_reply(m.sent[0]) if len(m.sent) == 1 else None
    check("SCAN: 12 codes queued, 115 free after", rep is not None and rep[2] == 0 and rep[3] == bytes([12, 115]))
    check("SCAN: fed to the 8042 with D2h in the same tick", bytes(m.injected) == codes and not m.kbc_other)
    m.injected.clear()
    m.tick()
    check("SCAN: nothing more on the next tick", m.injected == [])
    # a long burst: more than one tick's worth, and more than the queue holds
    burst = bytes([0x1E, 0x9E]) * 80
    m.sent.clear()
    m.deliver(udp_frame(req(6, 32, bytes([160]) + burst)), h_ip)
    m.kbc_stuck = True                 # INT 9 does not run yet: nothing may be lost
    m.kbc_obf = 1
    m.tick()
    rep = parse_reply(m.sent[0]) if len(m.sent) == 1 else None
    check("SCAN: queue takes 127 of 160 (host sends the rest later)", rep is not None and rep[3] == bytes([127, 0]))
    check("SCAN: busy controller: nothing written", m.injected == [])
    m.kbc_stuck = False
    m.kbc_obf = 0
    m.tick()
    check("SCAN: then 24 codes per tick", len(m.injected) == 24)
    for _ in range(6):
        m.tick()
    check("SCAN: all 127 delivered in order", bytes(m.injected) == burst[:127] and not m.kbc_other)
    # slow controller (86Box): the byte appears only after a few status reads
    m.kbc_lag = 5
    m.kbc_seen.clear()
    m.kbc_overrun = 0
    shifted = bytes([0x2A, 0x14, 0x94, 0xAA]) * 10   # "TTTTTTTTTT"
    m.deliver(udp_frame(req(6, 40, bytes([len(shifted)]) + shifted)), h_ip)
    for _ in range(4):
        m.tick()
    check("SCAN: slow controller: no byte overwritten, all reach INT 9 in order",
          m.kbc_overrun == 0 and bytes(m.kbc_seen) == shifted)
    m.kbc_lag = 0
    m.sent.clear()
    m.deliver(udp_frame(req(6, 33, b"\x05\x1e")), h_ip)
    m.tick()
    rep = parse_reply(m.sent[0]) if len(m.sent) == 1 else None
    check("SCAN: count larger than the data refused", rep is not None and rep[2] == 2)

    # ---- file operations -------------------------------------------------
    def fcall(op, args, seq, how="tick"):
        m.sent.clear()
        m.deliver(udp_frame(req(op, seq, args)), h_ip)
        if how == "tick":
            m.tick()
        elif how == "int28":
            m.int28()
        return parse_reply(m.sent[0]) if len(m.sent) == 1 else None

    def ivt(v):
        return m.mem(0, v * 4, 4)
    ivt23, ivt24 = ivt(0x23), ivt(0x24)
    m.psp, m.dta = 0x5000, (0x5000, 0x80)
    rep = fcall(1, b"", 49)
    check("files: HELLO flag bit 2 (DOS 6.22)", rep is not None and rep[3][5] & 4 == 4)

    rep = fcall(7, struct.pack("<HB", 0, 0x16) + b"C:\\*.*\0", 50)
    ents = []
    if rep and rep[2] == 0:
        n, more = rep[3][0], rep[3][1]
        for i in range(n):
            e = rep[3][2 + i * 22: 2 + (i + 1) * 22]
            ents.append((e[9:].split(b"\0")[0].decode(), e[0], struct.unpack("<I", e[5:9])[0]))
    check("LIST C:\\*.*: files with sizes and the EDA directory",
          ents == [("AUTOEXEC.BAT", 0x20, 24), ("CONFIG.SYS", 0x20, 22), ("EDA", 0x10, 0), ("MTCP", 0x10, 0)])
    check("files: PSP, DTA, INT 23h/24h of the program restored",
          m.psp == 0x5000 and m.dta == (0x5000, 0x80) and ivt(0x23) == ivt23 and ivt(0x24) == ivt24)

    rep = fcall(8, struct.pack("<IH", 0, 1400) + b"C:\\CONFIG.SYS\0", 51)
    ok = rep is not None and rep[2] == 0
    if ok:
        off, size, cnt = struct.unpack("<IIH", rep[3][:10])
        ok = off == 0 and size == 22 and cnt == 22 and rep[3][10:] == b"FILES=40\r\nBUFFERS=20\r\n"
    check("READ C:\\CONFIG.SYS: size and content", ok)
    rep = fcall(8, struct.pack("<IH", 6, 2) + b"c:\\config.sys\0", 52)
    check("READ at offset 6, 2 bytes", rep is not None and rep[3][8:10] == b"\x02\x00" and rep[3][10:] == b"40")
    rep = fcall(8, struct.pack("<IH", 0, 100) + b"C:\\NOPE.TXT\0", 53)
    check("READ missing file: status 5, DOS error 2", rep is not None and rep[2] == 5 and rep[3] == b"\x02")
    rep = fcall(8, struct.pack("<IH", 0, 100) + b"C:\\NOT_TERMINATED", 54)
    check("READ path without terminating 0: status 2", rep is not None and rep[2] == 2)

    rep = fcall(9, struct.pack("<IBH", 0, 1, 5) + b"hello" + b"C:\\NEW.TXT\0", 55)
    check("WRITE create C:\\NEW.TXT", rep is not None and rep[2] == 0 and rep[3] == b"\x05\x00"
          and m.files.get("C:\\NEW.TXT") == b"hello")
    rep = fcall(9, struct.pack("<IBH", 5, 0, 6) + b" world" + b"C:\\NEW.TXT\0", 56)
    check("WRITE append at offset 5", rep is not None and rep[2] == 0 and m.files["C:\\NEW.TXT"] == b"hello world")
    rep = fcall(9, struct.pack("<IBH", 0, 1, 3) + b"abc" + b"C:\\NODIR\\X.TXT\0", 57)
    check("WRITE into a missing directory: DOS error 3", rep is not None and rep[2] == 5 and rep[3] == b"\x03")
    rep = fcall(9, struct.pack("<IBH", 0, 1, 50) + b"abc" + b"C:\\X\0", 58)
    check("WRITE with a length past the end: status 2", rep is not None and rep[2] == 2)
    rep = fcall(11, b"C:\\TEST\0", 59)
    check("MKDIR C:\\TEST", rep is not None and rep[2] == 0 and "C:\\TEST" in m.dirs)
    rep = fcall(10, b"C:\\NEW.TXT\0", 60)
    check("DELETE C:\\NEW.TXT", rep is not None and rep[2] == 0 and "C:\\NEW.TXT" not in m.files)
    rep = fcall(10, b"C:\\NEW.TXT\0", 61)
    check("DELETE again: DOS error 2", rep is not None and rep[2] == 5 and rep[3] == b"\x02")

    # a file being read or written stays open between pieces, closed a second later
    def opens():
        return sum(1 for c in m.dos_calls if c in (0x3C, 0x3D))
    o0 = opens()
    fcall(9, struct.pack("<IBH", 0, 1, 4) + b"aaaa" + b"C:\\BIG.BIN\0", 150)
    fcall(9, struct.pack("<IBH", 4, 0, 4) + b"bbbb" + b"C:\\BIG.BIN\0", 151)
    rep = fcall(9, struct.pack("<IBH", 8, 0, 4) + b"cccc" + b"C:\\BIG.BIN\0", 152)
    check("WRITE in 3 pieces: opened once, kept open",
          rep is not None and rep[2] == 0 and opens() == o0 + 1 and len(m.handles_fs) == 1
          and m.files["C:\\BIG.BIN"] == b"aaaabbbbcccc")
    for _ in range(17):
        m.tick()
    still = len(m.handles_fs) == 1
    m.tick()
    check("kept file closed after 18 quiet ticks (not after 17)", still and len(m.handles_fs) == 0)
    fcall(9, struct.pack("<IBH", 12, 0, 2) + b"dd" + b"C:\\BIG.BIN\0", 153)
    rep = fcall(8, struct.pack("<IH", 0, 100) + b"C:\\BIG.BIN\0", 154)
    check("READ after WRITE: the write handle closed first, one open handle",
          rep is not None and rep[3][10:] == b"aaaabbbbccccdd" and len(m.handles_fs) == 1)
    o1 = opens()
    rep = fcall(8, struct.pack("<IH", 2, 3) + b"C:\\BIG.BIN\0", 155)
    check("READ again: the same handle, no new open",
          rep is not None and rep[3][10:] == b"aab" and opens() == o1)
    rep = fcall(8, struct.pack("<IH", 0, 5) + b"C:\\CONFIG.SYS\0", 156)
    check("READ another file: the first closed", rep is not None and len(m.handles_fs) == 1
          and list(m.handles_fs.values())[0][0] == "C:\\CONFIG.SYS")
    fcall(7, struct.pack("<HB", 0, 0) + b"C:\\*.*\0", 157)
    check("LIST closes a kept file first", len(m.handles_fs) == 0)
    fcall(9, struct.pack("<IBH", 0, 1, 1) + b"x" + b"C:\\BIG.BIN\0", 158)
    m.indos(1)
    for _ in range(25):
        m.tick()
    busy_open = len(m.handles_fs) == 1
    m.indos(0)
    m.tick()
    check("closing waits while DOS is busy, then closes", busy_open and len(m.handles_fs) == 0)
    check("PSP and DTA of the program still restored", m.psp == 0x5000 and m.dta == (0x5000, 0x80))
    m.files.pop("C:\\BIG.BIN", None)

    # many files: 60 per reply, then continue with skip
    for i in range(75):
        m.files["C:\\EDA\\F%02d.TXT" % i] = bytearray(b"x" * i)
    rep = fcall(7, struct.pack("<HB", 0, 0) + b"C:\\EDA\\*.TXT\0", 62)
    check("LIST 75 files: 60 and 'more'", rep is not None and rep[3][0] == 60 and rep[3][1] == 1)
    rep = fcall(7, struct.pack("<HB", 60, 0) + b"C:\\EDA\\*.TXT\0", 63)
    check("LIST with skip 60: the last 15", rep is not None and rep[3][0] == 15 and rep[3][1] == 0
          and rep[3][2 + 9:2 + 22].split(b"\0")[0] == b"F60.TXT")

    # DOS busy: the request waits, then runs at the next safe moment
    m.indos(1)
    rep = fcall(8, struct.pack("<IH", 0, 5) + b"C:\\CONFIG.SYS\0", 64)
    check("InDOS=1 on a timer tick: no reply yet", rep is None)
    calls = len(m.dos_calls)
    m.sent.clear()
    m.tick()
    check("still busy on the next tick: nothing touched", m.sent == [] and len(m.dos_calls) == calls)
    m.int28()                                       # DOS idle at the prompt (InDOS=1)
    rep = parse_reply(m.sent[0]) if len(m.sent) == 1 else None
    check("INT 28h with InDOS=1: request runs", rep is not None and rep[1] == 64 and rep[3][10:] == b"FILES")
    m.indos(2)
    rep = fcall(8, struct.pack("<IH", 0, 5) + b"C:\\CONFIG.SYS\0", 65, how="int28")
    check("INT 28h but InDOS=2: waits", rep is None)
    m.indos(0)
    m.sent.clear()
    m.tick()
    rep = parse_reply(m.sent[0]) if len(m.sent) == 1 else None
    check("then a tick with InDOS=0 runs it", rep is not None and rep[1] == 65)
    m.errmode(1)
    rep = fcall(8, struct.pack("<IH", 0, 5) + b"C:\\CONFIG.SYS\0", 66)
    check("critical error in progress: waits", rep is None)
    for _ in range(88):
        m.tick()
    check("... for 89 ticks", m.sent == [])
    m.tick()
    rep = parse_reply(m.sent[0]) if len(m.sent) == 1 else None
    check("after 90 ticks: status 4 (DOS busy)", rep is not None and rep[1] == 66 and rep[2] == 4)
    m.errmode(0)
    rep = fcall(1, b"", 67)
    check("agent free again afterwards", rep is not None and rep[1] == 67)
    check("INT 23h/24h still restored after all that", ivt(0x23) == ivt23 and ivt(0x24) == ivt24)

    # ---- sharing the packet driver with a network program (mTCP) -------------
    def tcp_frame(dport=21):
        tcp = struct.pack("!HHIIBBHHH", 1024, dport, 1, 0, 0x50, 0x02, 8192, 0, 0)
        ip = struct.pack("!BBHHHBBH4s4s", 0x45, 0, 20 + len(tcp), 7, 0, 64, 6, 0, PCIP, AGIP)
        ip = ip[:10] + struct.pack("!H", csum(ip)) + ip[12:]
        return eth(MYMAC, PCMAC, 0x0800, ip + tcp) + b"\0" * 6
    m.mu.mem_write(lin(0x6000, 0x2000), b"\x08\x00\x08\x06")
    ax, cf, _ = m.pktcall({UC_X86_REG_AX: 0x0201, UC_X86_REG_BX: 0xFFFF, UC_X86_REG_CX: 2,
                           UC_X86_REG_DS: 0x6000, UC_X86_REG_SI: 0x2000,
                           UC_X86_REG_ES: CLIENT[0], UC_X86_REG_DI: CLIENT[1]})
    check("sharing: a program gets a virtual IP handle", cf == 0 and ax == 0xED01)
    ax, cf, _ = m.pktcall({UC_X86_REG_AX: 0x0201, UC_X86_REG_BX: 0xFFFF, UC_X86_REG_CX: 2,
                           UC_X86_REG_DS: 0x6000, UC_X86_REG_SI: 0x2002,
                           UC_X86_REG_ES: CLIENT[0], UC_X86_REG_DI: CLIENT[1]})
    check("sharing: and a virtual ARP handle", cf == 0 and ax == 0xED02)
    ax, cf, dh = m.pktcall({UC_X86_REG_AX: 0x0201, UC_X86_REG_BX: 0xFFFF, UC_X86_REG_CX: 2,
                            UC_X86_REG_DS: 0x6000, UC_X86_REG_SI: 0x2000,
                            UC_X86_REG_ES: CLIENT[0], UC_X86_REG_DI: CLIENT[1]})
    check("sharing: a second program for IP: TYPE_INUSE", cf == 1 and dh == 10)
    m.mu.mem_write(lin(0x6000, 0x3000), b"\0" * 6)
    ax, cf, _ = m.pktcall({UC_X86_REG_AX: 0x0600, UC_X86_REG_BX: 0xED01, UC_X86_REG_CX: 6,
                           UC_X86_REG_ES: 0x6000, UC_X86_REG_DI: 0x3000})
    check("sharing: get_address on the virtual handle gives the card's MAC",
          cf == 0 and m.mem(0x6000, 0x3000, 6) == MYMAC)
    m.sent.clear()
    m.pktcall({UC_X86_REG_AX: 0x0400, UC_X86_REG_CX: 60, UC_X86_REG_DS: 0x6000, UC_X86_REG_SI: 0x2000})
    check("sharing: send_pkt goes straight to the driver", len(m.sent) == 1 and len(m.sent[0]) == 60)

    m.sent.clear()
    m.client_got.clear()
    tf = tcp_frame()
    m.deliver(tf, h_ip)
    check("sharing: a TCP frame goes to the program, unchanged",
          len(m.client_got) == 1 and m.client_got[0][0] == 0xED01 and m.client_got[0][2] == tf
          and m.client_got[0][1] == CLIENT_BUF)
    m.tick()
    check("sharing: the agent does not answer it", m.sent == [])
    m.client_got.clear()
    m.deliver(udp_frame(req(1, 80)), h_ip)
    m.tick()
    rep = parse_reply(m.sent[0]) if len(m.sent) == 1 else None
    check("sharing: UDP to the agent's port: agent answers, program gets nothing",
          rep is not None and rep[1] == 80 and m.client_got == [])
    m.sent.clear()
    m.deliver(arp_request(AGIP), h_arp)
    m.tick()
    check("sharing: ARP goes to both (agent answers, program gets a copy)",
          len(m.sent) == 1 and m.sent[0][12:14] == b"\x08\x06" and len(m.client_got) == 1
          and m.client_got[0][0] == 0xED02)
    # the agent waits for DOS with a file request: the program's traffic still flows
    m.indos(1)
    m.client_got.clear()
    m.sent.clear()
    m.deliver(udp_frame(req(8, 81, struct.pack("<IH", 0, 5) + b"C:\\CONFIG.SYS\0")), h_ip)
    m.tick()
    check("sharing: file request waiting for DOS", m.sent == [])
    m.deliver(tf, h_ip)
    check("sharing: meanwhile TCP goes straight into the program's buffer",
          len(m.client_got) == 1 and m.client_got[0][2] == tf)
    m.indos(0)
    m.tick()
    rep = parse_reply(m.sent[0]) if len(m.sent) == 1 else None
    check("sharing: the file request is answered afterwards", rep is not None and rep[1] == 81)
    m.client_full = True
    m.client_got.clear()
    m.deliver(tf, h_ip)
    m.tick()
    check("sharing: program without buffer space: frame dropped, agent fine", m.client_got == [])
    m.client_full = False
    rep = fcall(1, b"", 82)
    check("sharing: agent still answers", rep is not None and rep[1] == 82)

    # mTCP registers ONE handle for all types (typelen 0, DS:SI = 0)
    for h in (0xED01, 0xED02):
        m.pktcall({UC_X86_REG_AX: 0x0300, UC_X86_REG_BX: h})
    ax, cf, _ = m.pktcall({UC_X86_REG_AX: 0x0201, UC_X86_REG_BX: 0xFFFF, UC_X86_REG_CX: 0,
                           UC_X86_REG_DS: 0, UC_X86_REG_SI: 0,
                           UC_X86_REG_ES: CLIENT[0], UC_X86_REG_DI: CLIENT[1]})
    check("sharing like mTCP: one handle for all types", cf == 0 and ax == 0xED03)
    ax, cf, dh = m.pktcall({UC_X86_REG_AX: 0x0201, UC_X86_REG_BX: 0xFFFF, UC_X86_REG_CX: 0,
                            UC_X86_REG_DS: 0, UC_X86_REG_SI: 0,
                            UC_X86_REG_ES: CLIENT[0], UC_X86_REG_DI: CLIENT[1]})
    check("sharing like mTCP: a second all-types program: TYPE_INUSE", cf == 1 and dh == 10)
    m.client_got.clear()
    m.sent.clear()
    m.deliver(tf, h_ip)
    m.deliver(arp_request(AGIP), h_arp)
    m.tick()
    check("sharing like mTCP: TCP and ARP reach it (handle ED03h), agent answers ARP",
          [g[0] for g in m.client_got] == [0xED03, 0xED03] and m.client_got[0][2] == tf
          and len(m.sent) == 1 and m.sent[0][12:14] == b"\x08\x06")
    m.client_got.clear()
    m.deliver(udp_frame(req(1, 83)), h_ip)
    m.tick()
    check("sharing like mTCP: the agent's UDP stays with the agent", m.client_got == [])
    m.mu.mem_write(lin(0x6000, 0x3000), b"\0" * 6)
    ax, cf, _ = m.pktcall({UC_X86_REG_AX: 0x0600, UC_X86_REG_BX: 0xED03, UC_X86_REG_CX: 6,
                           UC_X86_REG_ES: 0x6000, UC_X86_REG_DI: 0x3000})
    check("sharing like mTCP: get_address on ED03h", cf == 0 and m.mem(0x6000, 0x3000, 6) == MYMAC)
    m.installed_seg = PROG_SEG
    code = m.run_com(0x2000, b" /u")
    check("/U refused while the mTCP program is registered", code == 1 and "still uses" in m.out.decode("latin-1"))
    m.installed_seg = None
    ax, cf, _ = m.pktcall({UC_X86_REG_AX: 0x0300, UC_X86_REG_BX: 0xED03})
    check("sharing like mTCP: release", cf == 0)
    m.client_got.clear()
    m.deliver(tf, h_ip)
    m.tick()
    check("sharing like mTCP: nothing after release", m.client_got == [])
    for h, typ in ((0xED01, 0x2000), (0xED02, 0x2002)):
        m.pktcall({UC_X86_REG_AX: 0x0201, UC_X86_REG_BX: 0xFFFF, UC_X86_REG_CX: 2,
                   UC_X86_REG_DS: 0x6000, UC_X86_REG_SI: typ, UC_X86_REG_ES: CLIENT[0], UC_X86_REG_DI: CLIENT[1]})

    # removal is refused while the program is registered
    m.installed_seg = PROG_SEG
    code = m.run_com(0x2000, b" /u")
    check("/U refused while a network program uses the driver",
          code == 1 and "still uses the packet driver" in m.out.decode("latin-1") and m.vectors[0x60][0] == PROG_SEG)
    m.installed_seg = None
    for h in (0xED01, 0xED02):
        ax, cf, _ = m.pktcall({UC_X86_REG_AX: 0x0300, UC_X86_REG_BX: h})
    check("sharing: the program releases its virtual handles", cf == 0)
    m.client_got.clear()
    m.deliver(tf, h_ip)
    m.tick()
    check("sharing: after release no more frames to the program", m.client_got == [])

    # ---- mailbox: CHAT.COM <-> AI -------------------------------------------
    rep = fcall(13, b"\x00", 100)
    check("MSGGET with nothing new: id 0, length 0", rep is not None and rep[3] == b"\x00\x00")
    m.mu.mem_write(lin(0x6000, 0x4000), b"Hello Claude, set up my sound card")
    seg, off = m.vectors[0x2F]
    m.call_far(seg, off, {UC_X86_REG_AX: 0xE701, UC_X86_REG_DS: 0x6000, UC_X86_REG_SI: 0x4000,
                          UC_X86_REG_CX: 34}, interrupt=True)
    rep = fcall(13, b"\x00", 101)
    check("CHAT puts a message (INT 2Fh AL=1), MSGGET returns it with id 1",
          rep is not None and rep[3] == b"\x01\x22Hello Claude, set up my sound card")
    rep = fcall(13, b"\x01", 102)
    check("MSGGET with last id 1: nothing new (safe to repeat)", rep is not None and rep[3] == b"\x01\x00")
    rep = fcall(13, b"\x00", 104)
    check("MSGGET from a restarted host (last id 0): the old message is not given again",
          rep is not None and rep[3] == b"\x01\x00")
    rep = fcall(13, b"\x00", 101)
    check("... but a retry of the request that took it gets it again",
          rep is not None and rep[3] == b"\x01\x22Hello Claude, set up my sound card")
    m.call_far(seg, off, {UC_X86_REG_AX: 0xE702, UC_X86_REG_ES: 0x6000, UC_X86_REG_DI: 0x5000}, interrupt=True)
    check("INT 2Fh AL=2 before any answer: AL=0", m.r(UC_X86_REG_AX) & 0xFF == 0)
    answer = b"Sure!\nFirst I look at CONFIG.SYS." * 20
    rep = fcall(14, answer[:1000], 103)
    check("MSGPUT: answer stored", rep is not None and rep[2] == 0)
    m.call_far(seg, off, {UC_X86_REG_AX: 0xE702, UC_X86_REG_ES: 0x6000, UC_X86_REG_DI: 0x5000}, interrupt=True)
    check("CHAT gets the answer (INT 2Fh AL=2): AL=1, CX=length, text",
          m.r(UC_X86_REG_AX) & 0xFF == 1 and m.r(UC_X86_REG_CX) == len(answer) and m.mem(0x6000, 0x5000, len(answer)) == answer)
    m.call_far(seg, off, {UC_X86_REG_AX: 0xE702, UC_X86_REG_ES: 0x6000, UC_X86_REG_DI: 0x5000}, interrupt=True)
    check("... only once", m.r(UC_X86_REG_AX) & 0xFF == 0)

    # ---- REBOOT ----------------------------------------------------------------
    m.dos_calls.clear()
    m.kbc_other.clear()
    m.smartdrv_commit = False
    rep = fcall(12, b"", 90)
    check("REBOOT: answered first, disk buffers flushed (DOS 0Dh, SMARTDRV)",
          rep is not None and rep[2] == 0 and 0x0D in m.dos_calls and m.smartdrv_commit)
    m.tick()
    check("REBOOT: nothing on the next tick", (0x64, 0xFE) not in m.kbc_other)
    m.tick()
    check("REBOOT: on the second tick: warm boot flag and 8042 reset (FEh)",
          (0x64, 0xFE) in m.kbc_other and m.mem(0x40, 0x72, 2) == b"\x34\x12")

    # unknown operation, ignored frames
    m.sent.clear()
    m.deliver(udp_frame(req(0x55, 17)), h_ip)
    m.tick()
    rep = parse_reply(m.sent[0]) if len(m.sent) == 1 else None
    check("unknown operation answered with status 1", rep is not None and rep[0] == 0xD5 and rep[2] == 1)
    for what, frame in (("other UDP port", udp_frame(req(1, 1), dport=53)),
                        ("other IP address", udp_frame(req(1, 1), dst_ip=bytes([192, 168, 1, 51]))),
                        ("fragment", udp_frame(req(1, 1), frag=0x2000)),
                        ("wrong magic", udp_frame(b"XX\x01\x01\x00\x00")),
                        ("wrong protocol version", udp_frame(b"ED\x02\x01\x00\x00"))):
        m.sent.clear()
        m.deliver(frame, h_ip)
        m.tick()
        check("ignored: " + what, len(m.sent) == 0)

    # timer must not process inside another interrupt
    m.sent.clear()
    m.deliver(udp_frame(req(1, 20)), h_ip)
    m.pic_isr = 0x20                       # IRQ 5 (network card) in service
    m.tick()
    check("timer: waits while another IRQ is in service", len(m.sent) == 0)
    check("upcall: second frame dropped while one is waiting", not m.deliver(udp_frame(req(1, 21)), h_ip))
    m.pic_isr = 0
    m.tick()
    rep = parse_reply(m.sent[0]) if len(m.sent) == 1 else None
    check("timer: processes it on the next tick", rep is not None and rep[1] == 20)
    check("timer: all registers and the stack of the program kept", m.tick_regs_ok)

    # installation check handler itself
    seg, off = m.vectors[0x2F]
    m.call_far(seg, off, {UC_X86_REG_AX: 0xE700, UC_X86_REG_BX: 0}, interrupt=True)
    check("INT 2Fh: installation check answers",
          m.r(UC_X86_REG_AX) & 0xFF == 0xFF and m.r(UC_X86_REG_BX) == 0x4144 and m.r(UC_X86_REG_ES) == PROG_SEG)

    # second copy refuses; /U removes
    m.installed_seg = PROG_SEG
    code = m.run_com(0x2000, b"")
    check("second copy refuses to install", code == 1 and "already installed" in m.out.decode("latin-1"))
    m.sent.clear()
    m.deliver(udp_frame(req(9, 300, struct.pack("<IBH", 0, 1, 2) + b"zz" + b"C:\\KEEP.TXT\0")), h_ip)
    m.tick()
    kept = len(m.handles_fs) == 1
    m.freed.clear()
    code = m.run_com(0x2000, b" /u")
    check("/U: exits with 0", code == 0 and "removed" in m.out.decode("latin-1"))
    check("/U: a file the agent kept open is closed", kept and len(m.handles_fs) == 0)
    def ivt(v):
        off, seg = struct.unpack("<HH", m.mem(0, v * 4, 4))
        return (seg, off)
    check("/U: INT 08h, 13h, 28h, 2Fh and the packet driver INT restored (by the resident itself)",
          ivt(0x08) == IRET08 and ivt(0x2F) == IRET2F and ivt(0x60) == PKTDRV
          and ivt(0x13) == (BIOS_SEG, 0x213) and ivt(0x28) == (BIOS_SEG, 0x228))
    check("/U: done through the stable detach call (no fixed offsets)", "early" not in m.out.decode("latin-1"))
    check("/U: both handles released", sorted(m.released) == sorted([h_ip, h_arp]))
    check("/U: resident memory freed", PROG_SEG in m.freed)

    # command line options, no config file
    m2 = Machine(None)
    code = m2.run_com(PROG_SEG, b" /ip:10.0.0.7 /name:xt /port:7000")
    out = m2.out.decode("latin-1")
    check("options: /IP /NAME /PORT used", code == 0 and "10.0.0.7 UDP port 7000, name XT," in out)
    m3 = Machine(None)
    code = m3.run_com(PROG_SEG, b"")
    check("no IP anywhere: clear error", code == 1 and "No IP address" in m3.out.decode("latin-1"))
    m4 = Machine(None)
    m4.set_vec(0x60, (BIOS_SEG, 0x0260))
    code = m4.run_com(PROG_SEG, b" /ip:10.0.0.7")
    check("no packet driver: clear error", code == 1 and "No packet driver" in m4.out.decode("latin-1"))
    long_cfg = b"".join(b"# comment line %05d with some text to make the file long\r\n" % i for i in range(400))
    long_cfg += b"PACKETINT 0x60\r\nIPADDR 10.1.2.3\r\n"
    m6 = Machine(long_cfg)
    code = m6.run_com(PROG_SEG, b"")
    check("long mTCP file (%d bytes): IPADDR at the end found" % len(long_cfg),
          code == 0 and "10.1.2.3 UDP" in m6.out.decode("latin-1"))
    m7 = Machine(b"IPADDR 10.9.9.9\r\n", envvar=b"MTCP_CFG")
    code = m7.run_com(PROG_SEG, b"")
    check("MTCP_CFG spelling accepted too", code == 0 and "10.9.9.9 UDP" in m7.out.decode("latin-1"))
    # call-home mode (NAT, 86Box SLiRP): ARP for the host, then beacons
    GW = bytes([10, 0, 2, 2])
    GWMAC = bytes.fromhex("525400123502")
    h = Machine(None)
    code = h.run_com(PROG_SEG, b" /ip:10.0.2.15 /name:r486 /host:10.0.2.2")
    out = h.out.decode("latin-1")
    check("call-home: installs and says so", code == 0 and "Calling home to 10.0.2.2" in out)
    hip = [k for k, v in h.handles.items() if v[0] == b"\x08\x00"][0]
    harp = [k for k, v in h.handles.items() if v[0] == b"\x08\x06"][0]
    h.sent.clear()
    h.tick()
    f = h.sent[0] if len(h.sent) == 1 else b""
    check("call-home: first tick sends an ARP request for the host",
          len(f) == 60 and f[0:6] == b"\xff" * 6 and f[12:14] == b"\x08\x06" and f[20:22] == b"\x00\x01"
          and f[28:32] == bytes([10, 0, 2, 15]) and f[38:42] == GW)
    h.sent.clear()
    for _ in range(17):
        h.tick()
    check("call-home: nothing more until the next second", len(h.sent) == 0)
    h.tick()
    check("call-home: ARP request repeated after 18 ticks", len(h.sent) == 1 and h.sent[0][12:14] == b"\x08\x06")
    reply = eth(MYMAC, GWMAC, 0x0806, struct.pack("!HHBBH", 1, 0x0800, 6, 4, 2) + GWMAC + GW + MYMAC
                + bytes([10, 0, 2, 15]) + b"\0" * 18)
    h.deliver(reply, harp)
    h.sent.clear()
    h.tick()                                # processes the ARP reply
    check("call-home: ARP reply learnt, nothing sent for it", len(h.sent) == 0)
    for _ in range(18):
        h.tick()
    beacons = [x for x in h.sent if x[12:14] == b"\x08\x00"]
    ok = len(beacons) == 1
    if ok:
        b = beacons[0]
        ip = b[14:34]
        sport, dport, ulen, _ = struct.unpack("!HHHH", b[34:42])
        p = b[42:42 + ulen - 8]
        ok = (b[0:6] == GWMAC and csum(ip) == 0 and ip[12:16] == bytes([10, 0, 2, 15]) and ip[16:20] == GW
              and sport == 6510 and dport == 6510 and p[:7] == b"ED\x01\x85\x00\x00\x00"
              and p[7 + 5] & 1 == 1 and p[7 + 13:7 + 17] == b"R486")
    check("call-home: BEACON with HELLO data to 10.0.2.2:6510 via the gateway MAC", ok)
    # the host answers through NAT: request comes from the gateway, reply goes back there
    h.sent.clear()
    udp = struct.pack("!HHHH", 6510, 6510, 8 + 6, 0) + req(2, 77)
    ipb = struct.pack("!BBHHHBBH4s4s", 0x45, 0, 20 + len(udp), 9, 0, 64, 17, 0, GW, bytes([10, 0, 2, 15]))
    ipb = ipb[:10] + struct.pack("!H", csum(ipb)) + ipb[12:]
    h.deliver(eth(MYMAC, GWMAC, 0x0800, ipb + udp), hip)
    h.tick()
    r = [x for x in h.sent if x[12:14] == b"\x08\x00"]
    check("call-home: request from the host answered through the gateway",
          len(r) == 1 and r[0][0:6] == GWMAC and r[0][30:34] == GW and r[0][45] == 0x82
          and struct.unpack("<H", r[0][46:48])[0] == 77)
    a = Machine(b"IPADDR 10.0.2.15\r\nHOSTNAME CRUSHINATOR\r\n")
    code = a.run_com(PROG_SEG, b"")
    check("SLiRP address 10.0.2.x: calls home to 10.0.2.2 by itself",
          code == 0 and "Calling home to 10.0.2.2" in a.out.decode("latin-1"))
    a = Machine(None)
    code = a.run_com(PROG_SEG, b" /ip:10.0.2.15 /host:10.0.2.15")
    check("/HOST: with the own address refused", code == 1 and "own address" in a.out.decode("latin-1")
          and a.resident is None and not a.handles)
    a = Machine(None)
    code = a.run_com(PROG_SEG, b" /ip:192.168.1.50")
    check("LAN address: no call-home unless asked", code == 0 and "Calling home" not in a.out.decode("latin-1"))
    for what, model, opt in (("XT (model FEh)", 0xFE, b""), ("/KBD:BIOS", 0xFC, b" /kbd:bios")):
        x = Machine(None, model=model)
        x.run_com(PROG_SEG, b" /ip:10.0.0.9" + opt)
        hx = [k for k, v in x.handles.items() if v[0] == b"\x08\x00"][0]
        x.deliver(udp_frame(req(6, 1, b"\x02\x1e\x9e"), dst_ip=bytes([10, 0, 0, 9])), hx)
        x.tick()
        p = x.sent[0][42:] if len(x.sent) == 1 else b""
        check("SCAN on " + what + ": status 3, nothing written", p[3:4] == b"\x86" and p[6] == 3
              and not x.injected and not x.kbc_other)
    old = Machine(None)
    old.dosver = 0x0003                             # DOS 3.00
    old.run_com(PROG_SEG, b" /ip:10.0.0.9")
    ho = [k for k, v in old.handles.items() if v[0] == b"\x08\x00"][0]
    old.dos_calls.clear()
    old.deliver(udp_frame(req(8, 1, struct.pack("<IH", 0, 5) + b"C:\\CONFIG.SYS\0"), dst_ip=bytes([10, 0, 0, 9])), ho)
    old.tick()
    p = old.sent[0][42:] if len(old.sent) == 1 else b""
    check("DOS 3.00: file operation answered with status 6", p[6:7] == b"\x06" and 0x3D not in old.dos_calls)
    # another build in memory: refuse /U and a second install, touch nothing
    ob = Machine(None)
    ob.installed_seg = 0x3000                      # pretend an old build lives there
    code = ob.run_com(PROG_SEG, b" /u")
    check("/U with an early build (no detach call) in memory: refused, says how",
          code == 1 and "early test version" in ob.out.decode("latin-1") and not ob.released and not ob.freed)
    code = ob.run_com(PROG_SEG, b" /ip:10.0.0.9")
    check("install with another build in memory: refused", code == 1 and "already installed" in ob.out.decode("latin-1"))
    xt = Machine(None, model=0xFE)
    xt.run_com(PROG_SEG, b" /ip:10.0.0.9")
    hx = [k for k, v in xt.handles.items() if v[0] == b"\x08\x00"][0]
    xt.deliver(udp_frame(req(12, 1), dst_ip=bytes([10, 0, 0, 9])), hx)
    xt.tick()
    xt.tick()
    xt.tick()
    check("REBOOT on an XT: jumps to FFFF:0, no keyboard controller command",
          (0x64, 0xFE) not in xt.kbc_other and xt.mem(0x40, 0x72, 2) == b"\x34\x12")
    m5 = Machine(None)
    code = m5.run_com(PROG_SEG, b" /bogus")
    check("bad option: usage shown", code == 1 and "Usage" in m5.out.decode("latin-1"))

    test_overlay()
    test_cross_build_remove()
    test_vga()
    test_extender_hold()
    test_mouse()
    test_shot()

    print("\n%d failure(s)" % failures)
    return failures


class FakeVGA:
    """VGA registers and four planes; the read map decides what A000h shows."""
    PORTS = {0x3C0, 0x3C1, 0x3C4, 0x3C5, 0x3C7, 0x3C8, 0x3C9, 0x3CC, 0x3CE, 0x3CF, 0x3D4, 0x3D5, 0x3DA}

    def __init__(self, mu):
        self.mu = mu
        self.misc = 0x63
        self.seq = [3, 1, 0x0F, 0, 6]
        self.gc = [0, 0, 0, 0, 0, 0, 5, 0x0F, 0xFF, 0, 0, 0]
        self.svga = None                    # SVGA memory behind GC 9 banks (4 KB units)
        self.crtc = [i * 3 & 0xFF for i in range(25)]
        self.atc = [i for i in range(16)] + [1, 0, 0x0F, 0, 0]
        self.dac = bytes((i * 5) & 0x3F for i in range(768))
        self.si = self.gi = self.ci = 0
        self.ai, self.aff = 0x20, 0        # attribute index (with PAS), flip-flop
        self.dac_state, self.dac_w, self.dac_r = 0, 0, 0
        self.planes = [bytes(((i * 7 + p * 50) & 0xFF) for i in range(65536)) for p in range(4)]
        self.show()

    def show(self):
        if self.seq[4] & 8:                 # chain 4: A000h is linear, the planes are not shown
            if self.svga is not None:
                b = self.gc[9] * 4096
                self.mu.mem_write(0xA0000, bytes(self.svga[b:b + 0x10000]).ljust(0x10000, b"\0"))
            return
        self.mu.mem_write(0xA0000, self.planes[self.gc[4] & 3])

    def inp(self, port):
        if port == 0x3C4: return self.si
        if port == 0x3C5: return self.seq[self.si] if self.si < 5 else 0
        if port == 0x3CE: return self.gi
        if port == 0x3CF: return self.gc[self.gi] if self.gi < 12 else 0
        if port == 0x3D4: return self.ci
        if port == 0x3D5: return self.crtc[self.ci] if self.ci < 25 else 0
        if port == 0x3CC: return self.misc
        if port == 0x3DA:
            self.aff = 0
            return 0
        if port == 0x3C0: return self.ai
        if port == 0x3C1: return self.atc[self.ai & 0x1F] if (self.ai & 0x1F) < 21 else 0
        if port == 0x3C7: return 3 if self.dac_state == 3 else 0
        if port == 0x3C8: return self.dac_w if self.dac_state == 0 else self.dac_r
        if port == 0x3C9:
            v = self.dac[self.dac_r * 3 + self.dac_c]
            self.dac_c += 1
            if self.dac_c == 3:
                self.dac_c, self.dac_r = 0, (self.dac_r + 1) & 0xFF
            return v
        return 0

    def outp(self, port, v):
        if port == 0x3C4: self.si = v
        elif port == 0x3C5: self.seq[self.si] = v
        elif port == 0x3CE: self.gi = v
        elif port == 0x3CF:
            if self.gi < 12:
                self.gc[self.gi] = v
            if self.gi in (4, 9):
                self.show()
        elif port == 0x3D4: self.ci = v
        elif port == 0x3D5: self.crtc[self.ci] = v
        elif port == 0x3C0:
            if self.aff == 0:
                self.ai = v
            else:
                self.atc[self.ai & 0x1F] = v
            self.aff ^= 1
        elif port == 0x3C7:
            self.dac_state, self.dac_r, self.dac_c = 3, v, 0
        elif port == 0x3C8:
            self.dac_state, self.dac_w = 0, v


def test_vga():
    """VGA state and plane reads (graphics screenshots); registers put back."""
    m = Machine(b"PACKETINT 0x60\r\nipaddr 192.168.1.50\r\nHOSTNAME x\r\n")
    m.run_com(PROG_SEG, b"")
    v = m.vga = FakeVGA(m.mu)
    m.mu.mem_write(0x449, b"\x12")
    v.si, v.gi, v.ci, v.ai = 2, 8, 0x0E, 0x31          # a program left these
    v.dac_state, v.dac_w = 0, 0x40
    hip = [k for k, h in m.handles.items() if h[0] == b"\x08\x00"][0]

    def call(args, seq):
        m.sent.clear()
        m.deliver(udp_frame(req(15, seq, args)), hip)
        m.tick()
        return parse_reply(m.sent[0]) if m.sent else None

    r = call(b"\x00", 900)
    d = r[3] if r else b""
    ok = (len(d) == 1 + 1 + 5 + 9 + 25 + 21 + 768 + 3 and d[0] == 0x12 and d[1] == 0x63
          and list(d[2:7]) == v.seq and list(d[7:16]) == v.gc[:9] and list(d[16:41]) == v.crtc
          and list(d[41:62]) == v.atc and d[62:830] == v.dac and list(d[830:]) == v.gc[9:12])
    check("VGA state: mode, misc, sequencer, GC, CRTC, attribute, DAC", ok)
    check("VGA state: index registers and DAC write index put back",
          (v.si, v.gi, v.ci, v.ai & 0x3F, v.aff, v.dac_state, v.dac_w) == (2, 8, 0x0E, 0x31, 0, 0, 0x40))
    v.gc[4], v.gc[5] = 1, 0x0A                          # read map 1, read mode 1
    v.show()
    r = call(b"\x01\x02" + struct.pack("<HH", 0x1000, 1000), 901)
    d = r[3] if r else b""
    check("VGA plane 2 read at A000:1000", d[4:] == v.planes[2][0x1000:0x1000 + 1000])
    check("VGA plane read: read map, read mode and GC index put back", (v.gc[4], v.gc[5], v.gi) == (1, 0x0A, 8))
    v.seq[4], v.gc[9] = 0x0E, 3                         # SVGA, chain 4; the game's bank is 3
    v.svga = bytes((i * 13 + i // 4096) & 0xFF for i in range(320 * 1024))
    v.show()
    r = call(b"\x01\xFF" + struct.pack("<HH", 0x100, 1200) + b"\x10", 903)
    d = r[3] if r else b""
    check("SVGA read through bank 16 (64 KB), GC 9 = 3 put back",
          d[4:] == v.svga[0x10000 + 0x100:0x10000 + 0x100 + 1200] and v.gc[9] == 3)
    r = call(b"\x02", 902)
    check("VGA unknown sub-operation: bad arguments", r is not None and r[2] == 2)


def test_shot():
    """EDA /SHOT: PrtSc copies the screen into XMS; SNAP reads it back."""
    cfg = b"PACKETINT 0x60\r\nipaddr 192.168.1.50\r\nHOSTNAME x\r\n"
    m = Machine(cfg)
    m.run_com(PROG_SEG, b" /SHOT")
    check("/SHOT without XMS: says so, INT 05h left alone",
          "no XMS memory" in m.out.decode("latin-1") and m.vectors[5][0] != PROG_SEG)
    hip = [k for k, h in m.handles.items() if h[0] == b"\x08\x00"][0]
    m.sent.clear()
    m.deliver(udp_frame(req(17, 1, b"\x00")), hip)
    m.tick()
    r = parse_reply(m.sent[0]) if m.sent else None
    check("SNAP 0 when off: flag 0", r is not None and r[2] == 0 and r[3][0] == 0)
    m.sent.clear()
    m.deliver(udp_frame(req(17, 2, b"\x01" + struct.pack("<IH", 0, 64))), hip)
    m.tick()
    r = parse_reply(m.sent[0]) if m.sent else None
    check("SNAP 1 when off: status 6", r is not None and r[2] == 6)

    m = Machine(cfg)
    m.xms, m.xms_free, m.xms_moves = {}, 3072, []
    m.mu.mem_write(lin(0xF000, 0x0300), b"\xCD\xF2\xCB")     # XMS entry: INT F2h, RETF
    m.run_com(PROG_SEG, b" /SHOT:400")
    out = m.out.decode("latin-1")
    check("/SHOT:400: 400 KB of XMS, PrtSc (INT 05h) hooked",
          "PrtSc, 400 KB" in out and [len(b) for b in m.xms.values()] == [400 * 1024]
          and m.vectors[5][0] == PROG_SEG)
    buf = list(m.xms.values())[0]
    hip = [k for k, h in m.handles.items() if h[0] == b"\x08\x00"][0]

    def call(args, seq):
        m.sent.clear()
        m.deliver(udp_frame(req(17, seq, args)), hip)
        m.tick()
        return parse_reply(m.sent[0]) if m.sent else None

    r = None
    m.sent.clear()
    m.deliver(udp_frame(req(1, 3)), hip)
    m.tick()
    r = parse_reply(m.sent[0]) if m.sent else None
    check("HELLO: screenshot key flag (bit 5)", r is not None and r[3][5] & 32)

    def prtsc():
        seg, off = m.vectors[5]
        m.call_far(seg, off, {}, interrupt=True)
        m.spk.clear()
        m.tick()

    v = m.vga = FakeVGA(m.mu)
    # text mode 3
    m.mu.mem_write(0x449, b"\x03")
    v.gc[6] = 0x0E
    text = bytes((0x41 + i % 26) if i % 2 == 0 else 0x1F for i in range(0x8000))
    m.mu.mem_write(lin(0xB800, 0), text)
    prtsc()
    hdr = bytes(buf[:64])
    check("PrtSc in text mode: header EDSH, kind 0, segment B800h, number 1",
          hdr[:4] == b"EDSH" and hdr[4] == 0 and hdr[12:14] == b"\x00\xB8" and hdr[6:8] == b"\x01\x00")
    check("... the BIOS data (mode 3) and the VGA state are in it",
          buf[16] == 3 and buf[64] == 3 and bytes(buf[64 + 62:64 + 830]) == v.dac)
    check("... 32 KB of text memory", bytes(buf[1024:1024 + 0x8000]) == text)
    check("... a beep on the speaker", (0x61, 3) in [(p, x & 3) for p, x in m.spk])
    for _ in range(3):
        m.tick()
    check("... and it stops after 3 ticks", m.spk and m.spk[-1][0] == 0x61 and m.spk[-1][1] & 3 == 0)
    # planar 16 colours, the program left read map 2 and read mode 1
    m.mu.mem_write(0x449, b"\x12")
    v.gc[6], v.gc[4], v.gc[5], v.gi = 5, 2, 0x0A, 7
    v.show()
    prtsc()
    check("PrtSc in mode 12h: kind 1, four planes", buf[4] == 1 and buf[5] == 4 and all(
        bytes(buf[1024 + p * 65536:1024 + (p + 1) * 65536]) == v.planes[p] for p in range(4)))
    check("... read map, read mode and GC index put back", (v.gc[4], v.gc[5], v.gi) == (2, 0x0A, 7))
    check("... XMS moved with interrupts on", m.xms_moves and all(x[5] for x in m.xms_moves))
    # SVGA 256 colours, chain 4, banks
    m.mu.mem_write(0x449, b"\x5F")
    v.seq[4], v.gc[5], v.gc[9], v.gc[11] = 0x0E, 0x40, 3, 0
    v.svga = bytes((i * 13 + i // 4096) & 0xFF for i in range(320 * 1024))
    v.show()
    prtsc()
    n = buf[5]
    check("PrtSc in SVGA mode 5Fh: kind 2, 6 windows of 64 KB (400 KB kept)", buf[4] == 2 and n == 6)
    check("... bank by bank as the CPU sees them",
          bytes(buf[1024:1024 + 320 * 1024]) == v.svga)
    check("... the program's bank (GC 9 = 3) put back", v.gc[9] == 3)
    # mode 13h: one window
    m.mu.mem_write(0x449, b"\x13")
    v.svga = None
    v.gc[9] = 0
    m.mu.mem_write(0xA0000, bytes((i * 3) & 0xFF for i in range(65536)))
    prtsc()
    check("PrtSc in mode 13h: one window", buf[4] == 2 and buf[5] == 1
          and bytes(buf[1024:1024 + 65536]) == bytes((i * 3) & 0xFF for i in range(65536)))

    r = call(b"\x00", 10)
    check("SNAP 0: on, 400 KB, 4 pictures", r is not None and r[3][:5] == b"\x01" + struct.pack("<HH", 400, 4))
    r = call(b"\x01" + struct.pack("<IH", 0, 64), 11)
    check("SNAP 1: the header", r is not None and r[2] == 0 and r[3][6:] == bytes(buf[:64])
          and r[3][:6] == struct.pack("<IH", 0, 64))
    r = call(b"\x01" + struct.pack("<IH", 1025, 1399), 12)
    check("SNAP 1: odd offset and length", r is not None and r[3][6:] == bytes(buf[1025:1025 + 1399]))
    r = call(b"\x01" + struct.pack("<IH", 400 * 1024 - 10, 100), 13)
    check("SNAP 1 past the end: status 5 with the XMS error", r is not None and r[2] == 5 and r[3] == b"\xA7")
    r = call(b"\x01" + struct.pack("<IH", 0, 1401), 14)
    check("SNAP 1 longer than a reply: bad arguments", r is not None and r[2] == 2)

    m.installed_seg = PROG_SEG
    code = m.run_com(0x2000, b" /u")
    check("/U: INT 05h put back, XMS given back",
          code == 0 and struct.unpack("<HH", m.mem(0, 5 * 4, 4))[1] != PROG_SEG and m.xms == {})


def test_extender_hold():
    """A DOS extender starting (VCPI DE01h, DPMI 1687h): the agent keeps quiet for 10 s."""
    m = Machine(b"PACKETINT 0x60\r\nipaddr 192.168.1.50\r\nHOSTNAME x\r\n")
    m.run_com(PROG_SEG, b"")
    check("INT 67h hooked (EMS/VCPI present)", m.vectors[0x67][0] == PROG_SEG)
    hip = [k for k, h in m.handles.items() if h[0] == b"\x08\x00"][0]
    seq = [700]

    def hello():
        seq[0] += 1
        m.sent.clear()
        m.deliver(udp_frame(req(1, seq[0], b"")), hip)
        m.tick()
        return parse_reply(m.sent[0]) if m.sent else None

    m.imr_log.clear()
    m.clobber32 = True
    for r, v in ((UC_X86_REG_EAX, 0x12340000), (UC_X86_REG_ESI, 0x56780000)):
        m.mu.reg_write(r, v)
    m.w(UC_X86_REG_FS, 0x1111)
    m.w(UC_X86_REG_GS, 0x2222)
    r0 = hello()
    keep = (m.mu.reg_read(UC_X86_REG_EAX) >> 16 == 0x1234 and m.mu.reg_read(UC_X86_REG_ESI) >> 16 == 0x5678
            and m.r(UC_X86_REG_FS) == 0x1111 and m.r(UC_X86_REG_GS) == 0x2222)
    check("a 386 driver clobbering 32-bit registers, FS, GS while sending: all kept", r0 is not None and keep)
    m.clobber32 = False
    m.imr_log.clear()
    check("before: HELLO answered", hello() is not None)
    check("sending: all IRQs masked at the PIC meanwhile, interrupts off, masks put back",
          m.imr_log[:2] == [(0xA1, 0xFF, 0), (0x21, 0xFF, 0)] and m.imr_log[-2:] == [(0xA1, 0xF3, 0), (0x21, 0xB8, 0)]
          and m.imr == [0xB8, 0xF3])
    for ax, vec, what in ((0xDE01, 0x67, "VCPI DE01h"), (0x1687, 0x2F, "DPMI 1687h")):
        seg, off = m.vectors[vec]
        m.call_far(seg, off, {UC_X86_REG_AX: ax}, interrupt=True)
        quiet = hello() is None
        for _ in range(170):
            m.tick()
        still = hello() is None
        for _ in range(15):
            m.tick()
        back = hello() is not None
        check("%s: quiet at once and after 9 s, answers after 10 s" % what, quiet and still and back)
        again = True
        for _ in range(15):                      # asked again while it runs, > 60 s
            m.call_far(seg, off, {UC_X86_REG_AX: ax}, interrupt=True)
            again = again and hello() is not None
            for _ in range(100):
                m.tick()
        check("%s asked again and again while the program runs (Settlers II): keeps answering" % what, again)
        for _ in range(1093):                    # a minute without calls: a new program may start
            m.tick()
    seg, off = m.vectors[0x67]
    m.call_far(seg, off, {UC_X86_REG_AX: 0xDE0C}, interrupt=True)
    check("other VCPI calls (DE0Ch, mode switches) do not make it quiet", hello() is not None)


def symbols():
    """Label offsets of EDA.ASM, from a NASM map file."""
    import subprocess, tempfile
    src = os.path.abspath(os.path.join(HERE, "..", "..", "agent", "EDA.ASM"))
    d = tempfile.mkdtemp()
    w = os.path.join(d, "w.asm")
    with open(w, "w") as f:
        f.write("[map symbols %s]\n%%include \"%s\"\n" % (os.path.join(d, "m.map"), src))
    subprocess.run(["nasm", "-f", "bin", w, "-o", os.path.join(d, "o.com")], check=True)
    sym = {}
    for line in open(os.path.join(d, "m.map")):
        p = line.split()
        if len(p) == 3 and all(c in "0123456789ABCDEFabcdef" for c in p[0]):
            sym[p[2]] = int(p[1], 16)
    return sym


def test_mouse():
    """MOUSE: state from INT 33h, PS/2 packets through the 8042 (D3h)."""
    m = Machine(b"PACKETINT 0x60\r\nipaddr 192.168.1.50\r\nHOSTNAME x\r\n")
    m.run_com(PROG_SEG, b"")
    hip = [k for k, h in m.handles.items() if h[0] == b"\x08\x00"][0]

    def call(args, seq):
        m.sent.clear()
        m.deliver(udp_frame(req(16, seq, args)), hip)
        m.tick()
        return parse_reply(m.sent[0]) if m.sent else None

    r = call(b"\x00", 900)
    check("MOUSE state, no driver, IRQ 12 masked: flags 0, position 0, 63 free",
          r is not None and r[2] == 0 and r[3] == b"\x00" + bytes(6) + b"\x3f")
    m.imr[1] = 0xE3                          # IRQ 12 open
    m.set_vec(0x33, (0xF000, 0x0200))
    m.mu.mem_write(lin(0xF000, 0x0200), b"\xcd\x33")   # not an IRET
    m.mouse = (320, 200, 1)
    r = call(b"\x00", 901)
    check("MOUSE state with a driver: flags 3, x 320, y 200, left button",
          r is not None and r[3] == bytes([3]) + struct.pack("<HHH", 320, 200, 1) + b"\x3f")
    pk = bytes([0x08, 10, 0, 0x09, 0, 0, 0x08, 0, 0])
    m.aux.clear()
    r = call(bytes([1, len(pk)]) + pk, 902)
    check("MOUSE: 9 bytes queued, 54 free", r is not None and r[3] == bytes([9, 54]))
    check("MOUSE: fed to the 8042 with D3h in the same tick", bytes(m.aux) == pk and not m.kbc_other)
    m.imr[1] = 0xF3                          # IRQ 12 masked: nobody reads, keep them
    m.aux.clear()
    call(bytes([1, 3]) + pk[:3], 903)
    check("MOUSE: IRQ 12 masked: nothing fed (would block the keyboard)", m.aux == [])
    m.imr[1] = 0xE3
    m.tick()
    check("MOUSE: fed when IRQ 12 opens", bytes(m.aux) == pk[:3])
    r = call(bytes([1, 5]) + pk[:3], 904)
    check("MOUSE: count larger than the data refused", r is not None and r[2] == 2)


def test_cross_build_remove():
    """EDA /U removes a resident build with a different memory layout (detach call)."""
    import subprocess, tempfile
    src = open(os.path.join(HERE, "..", "..", "agent", "EDA.ASM")).read()
    assert "sig       db    'EDA1'" in src
    src = src.replace("sig       db    'EDA1'", "sig       db    'EDA1'\npadtest   times 7 db 0", 1)
    d = tempfile.mkdtemp()
    open(os.path.join(d, "o.asm"), "w").write(src)
    other = os.path.join(d, "other.com")
    subprocess.run(["nasm", "-f", "bin", os.path.join(d, "o.asm"), "-o", other], check=True)
    m = Machine(b"PACKETINT 0x60\r\nipaddr 192.168.1.50\r\nHOSTNAME x\r\n")
    code = m.run_com(PROG_SEG, b"", com=other)
    m.installed_seg = PROG_SEG
    m.freed.clear()
    code2 = m.run_com(0x2000, b" /u")
    off, seg = struct.unpack("<HH", m.mem(0, 8 * 4, 4))
    check("EDA /U removes a build with another memory layout (stable detach call)",
          code == 0 and code2 == 0 and "removed" in m.out.decode("latin-1")
          and (seg, off) == IRET08 and PROG_SEG in m.freed)


def test_overlay():
    """The chat window: both Shift keys, typing, the answer, Esc."""
    sym = symbols()
    m = Machine(b"PACKETINT 0x60\r\nipaddr 192.168.1.50\r\nNETMASK 255.255.255.0\r\nHOSTNAME retro486\r\n")
    m.codepage, m.keyb = 852, True
    m.run_com(PROG_SEG, b"")
    check("overlay: resident code where the map says", m.vectors[0x08] == (PROG_SEG, sym["int08"]))
    hip = [k for k, v in m.handles.items() if v[0] == b"\x08\x00"][0]
    seq = [300]

    def fcall(op, args):
        seq[0] += 1
        m.sent.clear()
        m.deliver(udp_frame(req(op, seq[0], args)), hip)
        m.tick()
        return parse_reply(m.sent[0]) if m.sent else None

    rep = fcall(1, b"")
    check("HELLO: KEYB flag (bit 4) and code page 852 after the name",
          rep is not None and rep[3][5] & 16 and rep[3].endswith(b"RETRO486" + struct.pack("<H", 852)))

    screen = bytes((0x30 + (i // 2) % 40) if i % 2 == 0 else 0x07 for i in range(4000))
    m.mu.mem_write(lin(0xB800, 0), screen)
    m.mu.mem_write(0x449, b"\x03")
    m.mu.mem_write(0x44A, b"\x50\x00")
    m.mu.mem_write(0x44E, b"\x00\x00")
    m.mu.mem_write(0x484, b"\x18")
    m.mu.mem_write(0x460, b"\x07\x06")              # cursor lines 6-7
    m.mu.mem_write(0x463, b"\xD4\x03")              # CRTC at 3D4h
    m.mu.mem_write(0x41A, b"\x1E\x00\x1E\x00")
    snaps = {}

    def text(row):
        return m.mem(0xB800, row * 160, 160)[::2].decode("cp437")

    def snap(name):
        return lambda: snaps.__setitem__(name, [text(r) for r in range(25)])

    def answer():
        a = b"Hi! I am the AI on the PC.\nI can see your screen."
        m.mu.mem_write(lin(PROG_SEG, sym["out_text"]), a)
        m.mu.mem_write(lin(PROG_SEG, sym["out_len"]), struct.pack("<H", len(a)))

    script = [snap("open")] + [ord(c) for c in "hi!"] + [8, 13, snap("sent"), answer, None, snap("answer")]
    polls = [0]

    def on_poll(uc, addr, size, user):
        polls[0] += 1
        if polls[0] > 2000:
            uc.emu_stop()
            return
        head, tail = struct.unpack("<HH", bytes(uc.mem_read(0x41A, 4)))
        if head != tail:
            return
        item = script.pop(0) if script else 27
        if item is None:
            return
        if callable(item):
            item()
            return
        uc.mem_write(0x400 + tail, bytes([item, 0]))
        tail += 2
        if tail >= 0x3E:
            tail = 0x1E
        uc.mem_write(0x41C, struct.pack("<H", tail))

    a = lin(PROG_SEG, sym["ov_getkey"])
    bios9 = m.mem(0, 9 * 4, 4)
    edit9 = struct.pack("<HH", 0x0010, 0x7000)          # a program with its own INT 9 (EDIT)
    m.mu.mem_write(9 * 4, edit9)
    script.insert(0, lambda: snaps.__setitem__("ivt9", m.mem(0, 9 * 4, 4)))
    m.injected.clear()
    m.kbc_other.clear()
    h = m.mu.hook_add(UC_HOOK_CODE, on_poll, begin=a, end=a)
    m.mu.mem_write(0x417, b"\x03")                    # both Shift keys down
    m.tick()
    m.mu.hook_del(h)
    check("window open: keyboard interrupt goes to the BIOS/KEYB handler, not EDIT's",
          snaps.get("ivt9") == bios9)
    check("window closed: EDIT's keyboard handler is back", m.mem(0, 9 * 4, 4) == edit9)
    crtc = [v for p_, v in m.kbc_other if p_ in (0x3D4, 0x3D5)]
    check("hardware cursor hidden while open (CRTC 0Ah=20h), back to line 6 after",
          crtc[:2] == [0x0A, 0x20] and crtc[-2:] == [0x0A, 0x06])
    for _ in range(3):
        m.tick()
    check("... and it gets both Shift releases (AAh, B6h) through the 8042",
          bytes(m.injected)[-2:] == b"\xAA\xB6")
    m.mu.mem_write(9 * 4, bios9)
    o = snaps.get("open", [""] * 25)
    check("both Shifts: window drawn with frame and title",
          "\u2554" in o[2] and "chat with the AI" in o[2] and "\u255a" in o[22])
    check("outside the window the screen is untouched", o[0] == text(0) and o[24] == text(24) and o[5][:2] == text(5)[:2])
    check("empty window: hint shown", "Type a message" in o[3])
    check("nobody asked yet: 'AI is not listening' in the frame", "AI is not listening" in o[22])
    s1 = snaps.get("sent", [""] * 25)
    check("after Enter: 'You: hi' (backspace worked) and 'Waiting'",
          "You: hi" in s1[3] and "hi!" not in s1[3] and "Waiting" in s1[5])
    s2 = snaps.get("answer", [""] * 25)
    check("the answer appears in the window, line by line",
          "Hi! I am the AI on the PC." in s2[5] and "I can see your screen." in s2[6])
    check("Esc: the screen is restored exactly", m.mem(0xB800, 0, 4000) == screen)
    check("window closed, timer returned normally", m.tick_regs_ok and polls[0] < 2000)
    rep = fcall(13, b"\x00")
    check("the message went into the mailbox (MSGGET)", rep is not None and rep[3] == b"\x01\x02hi")
    long = "".join(chr(0x41 + i % 26) for i in range(120))
    script[:] = [ord(c) for c in long] + [snap("long"), lambda: snaps.__setitem__("attr", m.mem(0xB800, 21 * 160, 160)[1::2]), 13]
    polls[0] = 0
    m.mu.mem_write(0x417, b"\x00")
    m.tick()
    h = m.mu.hook_add(UC_HOOK_CODE, on_poll, begin=a, end=a)
    m.mu.mem_write(0x417, b"\x03")
    m.tick()
    m.mu.hook_del(h)
    ln = snaps.get("long", [""] * 25)[21]
    check("after MSGGET: 'AI is listening' in the frame",
          "AI is listening" in snaps.get("long", [""] * 25)[22])
    seg2f, off2f = m.vectors[0x2F]
    m.call_far(seg2f, off2f, {UC_X86_REG_AX: 0xE703}, interrupt=True)
    check("INT 2Fh AL=3: listening (AL=1)", m.r(UC_X86_REG_AX) & 0xFF == 1)
    for _ in range(370):
        m.mu.mem_write(0x46C, struct.pack("<I", struct.unpack("<I", m.mem(0, 0x46C, 4))[0] + 1))
    m.call_far(seg2f, off2f, {UC_X86_REG_AX: 0xE703}, interrupt=True)
    check("20 s without MSGGET: not listening (AL=0)", m.r(UC_X86_REG_AX) & 0xFF == 0)
    check("long message: the input line scrolls, the end stays visible", "> " + long[-69:] + "\u2588" in ln
          and set(snaps.get("attr", b"")[4:77]) == {0x1F})
    rep = fcall(13, b"\x01")
    check("long message: all 120 characters reach the mailbox", rep is not None and rep[3] == b"\x02\x78" + long.encode())
    m.mu.mem_write(0x449, b"\x12")                    # graphics: no window
    m.mu.mem_write(0x417, b"\x00")
    m.tick()
    m.mu.mem_write(0x417, b"\x03")
    m.tick()
    check("graphics mode: no window, nothing drawn", m.mem(0xB800, 0, 4000) == screen and m.tick_regs_ok)


if __name__ == "__main__":
    if len(sys.argv) > 1:
        COM = sys.argv[1]
    sys.exit(main())

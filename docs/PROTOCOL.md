# Easy DOS Agent protocol (version 1)

The host and the DOS agent (`EDA.COM`) talk over **UDP**, port **6510** by
default. The host always asks and the agent only answers, so the agent keeps no
state between requests. Lost packets are handled by the host: it sends the
request again (same operation, new sequence number).

The agent answers on its next timer tick, so a reply takes up to about 55 ms.

All numbers inside the payload are **little endian** (as in DOS memory).

## Request

| Offset | Size | Field |
| --- | --- | --- |
| 0 | 2 | `E` `D` |
| 2 | 1 | protocol version, 1 |
| 3 | 1 | operation |
| 4 | 2 | sequence number, copied into the reply |
| 6 | n | arguments |

## Reply

| Offset | Size | Field |
| --- | --- | --- |
| 0 | 2 | `E` `D` |
| 2 | 1 | protocol version, 1 |
| 3 | 1 | operation + 80h |
| 4 | 2 | sequence number of the request |
| 6 | 1 | status: 0 = OK, 1 = unknown operation, 2 = bad arguments, 3 = no keyboard controller |
| 7 | n | data (empty when the status is not 0) |

Frames that are not for the agent (other port, other address, IP fragments,
wrong magic or version) are ignored without an answer.

## Discovery

The host sends `HELLO` to the broadcast address (255.255.255.255 and the
broadcast address of each network). Every agent answers directly to the
sender with its `HELLO` reply. The agent accepts a request when the IP
destination is its own address or the Ethernet destination is broadcast.

## Call-home mode (beacons)

Started with `EDA /HOST:a.b.c.d`. The agent asks for the host's MAC address
with ARP (once a second until it gets an answer), then sends a **BEACON**
about once a second from its port to the host's port (both 6510 by default):
a reply-shaped packet with operation **85h**, sequence 0, status 0 and the
`HELLO` data. The host records the address the beacon came from and sends its
requests there; behind NAT (86Box SLiRP: host 10.0.2.2) the replies come back
through the same mapping. Bit 0 of the `HELLO` flags is set in this mode.

## Operations

### 1 HELLO

No arguments. Data:

| Offset | Size | Field |
| --- | --- | --- |
| 0 | 1 | protocol version |
| 1 | 1 | agent major version |
| 2 | 1 | agent minor version |
| 3 | 1 | DOS major version |
| 4 | 1 | DOS minor version |
| 5 | 1 | flags: bit 0 = call-home mode, bit 1 = `SCAN` available (AT keyboard controller) |
| 6 | 2 | frames received |
| 8 | 2 | frames dropped (busy or too long) |
| 10 | 2 | frames sent |
| 12 | 1 | name length (0-15) |
| 13 | n | name (from `/NAME:` or `HOSTNAME` in the mTCP configuration) |

### 2 VIDEO

No arguments. The screen state from the BIOS data area (segment 0040h):

| Offset | Size | Field | BIOS data |
| --- | --- | --- | --- |
| 0 | 1 | video mode | 49h |
| 1 | 2 | columns | 4Ah |
| 3 | 1 | rows - 1 (0 on old BIOSes: 25 rows) | 84h |
| 4 | 2 | page size in bytes | 4Ch |
| 6 | 2 | offset of the active page | 4Eh |
| 8 | 1 | active page | 62h |
| 9 | 1 | cursor column of the active page | 50h + 2*page |
| 10 | 1 | cursor row of the active page | 51h + 2*page |
| 11 | 2 | CRTC port: 3B4h monochrome, 3D4h colour | 63h |
| 13 | 2 | cursor shape | 60h |

Text memory is at B000h (mode 7 / CRTC 3B4h) or B800h, at the page offset.

### 3 PEEK

Arguments: segment (2), offset (2), length (2, at most 1400).
Data: segment, offset and length again, then the bytes. Read only.

### 4 KEYS

Arguments: count (1, at most 32), then count key codes (2 each:
ASCII in the low byte, scan code in the high byte, as INT 16h returns them).
Data: number of keys stored (1). The agent puts the keys into the BIOS
keyboard buffer (the AT buffer from 0040:0080/0082, or the classic
0040:001E-003E on an XT). The buffer holds 15 keys, so the host sends the rest
again when the program has read some.

### 6 SCAN

Arguments: count (1), then count scan codes (set 1, make and break codes,
E0 prefixes for the grey keys; a count of 0 only asks for the free space).
Data: number of codes queued (1), free space left in the queue (1).

The agent keeps a queue of 127 codes and, on each timer tick, gives up to 24
of them to the keyboard controller with command D2h ("write keyboard output
buffer"), waiting each time until INT 9 has read the previous one. Each code
raises IRQ 1 like a real key, so programs with their own keyboard handler
(menus, games) see it too. Only on AT-class machines (BIOS model byte not
FFh, FEh, FDh or FBh) and not with `/KBD:BIOS`; otherwise status 3.

## Planned

`SCREEN` for graphics modes, file reading and writing (through INT 28h and the
InDOS flag), `HOLD`, `POKE` and port access. A new operation never changes an
old one; an older agent answers status 1 to operations it does not know.

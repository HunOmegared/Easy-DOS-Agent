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
| 6 | 1 | status: 0 = OK, 1 = unknown operation, 2 = bad arguments, 3 = no keyboard controller, 4 = DOS stayed busy, 5 = DOS error (data: the error code, 1 byte), 6 = DOS older than 3.10 |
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
| 5 | 1 | flags: bit 0 = call-home mode, bit 1 = `SCAN` available (AT keyboard controller), bit 2 = file operations (DOS 3.10+), bit 3 = mailbox (`MSGGET`/`MSGPUT`), bit 4 = a keyboard driver (KEYB) was loaded when the agent started, bit 5 = screenshot key on (`EDA /SHOT`) |
| 6 | 2 | frames received |
| 8 | 2 | frames dropped (busy or too long) |
| 10 | 2 | frames sent |
| 12 | 1 | name length (0-15) |
| 13 | n | name (from `/NAME:` or `HOSTNAME` in the mTCP configuration) |
| 13+n | 2 | active code page when the agent started (INT 21h AX=6601h; 0 = unknown). Older agents end before this field. |

The host converts screen text, chat answers and text files with this code
page (437, 850 and 852 are known; others are treated as 437). With KEYB
loaded, scan codes would be translated with the local layout, so the host
types text through the BIOS buffer and only special keys (`{F10}`, `{UP}`,
`{ALT+F}`, ...) as scan codes.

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

### File operations (7-11)

File operations call DOS, which is not re-entrant, so the agent runs them only
when it is safe: from the timer when the InDOS flag and the critical error
flag are 0 and no INT 13h call is running, or from INT 28h (DOS waiting for a
key at the prompt; InDOS may be 1 there). Until then the request waits; after
about 5 seconds the answer is status 4. While working the agent uses its own
PSP, DTA and INT 23h/24h handlers (a critical error fails the call) and puts
the program's back afterwards. Every request names its file and offset, so
the operations are safe to repeat. The file of a READ or WRITE stays open for
the next request on the same path and use (no directory update for every
piece, which was slow on floppies and old disks); it is closed a second after
the last request, before any other file operation, and on `EDA /U`. Paths are
0-terminated, at most 128 bytes, and should be absolute (`C:\DIR\FILE.EXT`).

| Op | Arguments | Data |
| --- | --- | --- |
| 7 LIST | skip (2), attributes (1), pattern | count n (1), more (1), n entries of 22 bytes: attribute (1), time (2), date (2), size (4), name (13, 0-padded) |
| 8 READ | offset (4), length (2, at most 1400), path | offset (4), file size (4), count (2), bytes |
| 9 WRITE | offset (4), flags (1: bit 0 = create new), length (2), bytes, path | bytes written (2) |
| 10 DELETE | path | - |
| 11 MKDIR | path | - |
| 12 REBOOT | - | - |

REBOOT writes the DOS buffers (INT 21h/0Dh) and commits the SMARTDRV cache
(INT 2Fh AX=4A10h BX=1), answers, and restarts on the second timer tick from
then (warm boot flag 1234h; AT: keyboard controller reset FEh, else a jump to
FFFF:0000).

LIST returns at most 60 entries; when `more` is 1 the host asks again with
`skip` set to the number it already has.

### 13 MSGGET, 14 MSGPUT (chat with the DOS user)

`CHAT.COM` puts a line typed by the user into the agent's mailbox (INT 2Fh
AX=E701h, DS:SI text, CX length) and polls for the answer (AX=E702h, ES:DI
buffer of 1000 bytes; AL=1 and CX=length when one came). The chat window
(both Shift keys) uses the same mailbox.

### 15 VGA

Reads what a picture of a graphics screen needs. Registers are only read; every
index register touched is put back, interrupts are off meanwhile.

* `VGA 0`: reply = BIOS video mode (0040:0049), misc output (3CCh), sequencer
  0-4, graphics controller 0-8, CRTC 0-24, attribute controller 0-20, DAC
  palette (768 bytes, 6-bit values), then graphics controller 9-0Bh (the bank
  registers of Cirrus and Paradise SVGA cards). 833 bytes. Reading the DAC can disturb a
  palette change that a program makes at that moment.
* `VGA 1, plane, offset (word), length (word)[, bank]`: reply = offset,
  length, then `length` bytes (at most 1400) from A000:offset, with the read
  map set to `plane` (0-3) and read mode 0; plane FFh leaves the read map
  (chain-4 modes). `bank` (optional) is written to GC 9 meanwhile (SVGA bank,
  4 KB or 16 KB units); FFh or missing leaves it.

### 16 MOUSE

The mouse, through the AT keyboard controller like SCAN: the agent writes
PS/2 mouse bytes with command D3h ("write auxiliary output buffer"), so each
raises IRQ 12 as if the mouse had sent it. Mouse drivers (CTMOUSE) and games
that read the mouse themselves get it alike. Status 3: no keyboard controller.

* `MOUSE 0`: reply = flags (bit 0: IRQ 12 open at the PIC, bit 1: a mouse
  driver is loaded, INT 33h set and not an IRET), x, y, buttons (words, from
  INT 33h function 3; 0 without a driver), free bytes in the mouse queue (63
  when empty).
* `MOUSE 1, n, n bytes`: PS/2 bytes to feed (3-byte packets: buttons and
  signs, x, y; y grows upwards). Reply: bytes queued, free bytes. They are fed
  on the timer ticks, at most 24 a tick, and only while IRQ 12 is open: bytes
  that nobody reads would block the keyboard.

### 17 SNAP (the screenshot key)

With `EDA /SHOT[:kb]` the agent keeps that much XMS memory and hooks INT 05h:
PrtSc sets a flag, and on the next timer tick the agent copies the screen
into XMS (XMS function 0Bh, interrupts on) and beeps. Layout of the copy:

| Offset | Size | Field |
| --- | --- | --- |
| 0 | 4 | `EDSH` |
| 4 | 1 | kind: 0 = text or CGA (32 KB from the segment at 12), 1 = four planes of 64 KB (read map 0-3), 2 = windows of 64 KB of A000h as the CPU sees it (chain 4; on SVGA 256-colour modes bank by bank through GC 9) |
| 5 | 1 | planes or windows |
| 6 | 2 | number of the picture (since loading) |
| 8 | 4 | BIOS tick count (0040:006C) |
| 12 | 2 | segment (B800h, B000h or A000h) |
| 16 | 30 | BIOS data 0040:0049-0066 |
| 46 | 3 | BIOS data 0040:0084-0086 |
| 64 | 833 | the `VGA 0` reply |
| 1024 | | display memory |

* `SNAP 0`: reply = flags (bit 0: on), KB kept (2), pictures taken (2).
* `SNAP 1, offset (4), length (2, at most 1400)`: reply = offset, length,
  then the bytes from the copy. Status 6: the key is off; status 5 with the
  XMS error code when the driver refuses (e.g. past the end).

## INT 2Fh interface on the DOS machine (multiplex number E7h)

| AX | What |
| --- | --- |
| E700h | Installation check: AL=FFh, BX='DA', ES=agent segment, CX=build layout |
| E701h | Put a chat message: DS:SI text, CX length (at most 200) |
| E702h | Get the AI's answer: ES:DI buffer of 1000 bytes; AL=1 and CX=length when one came, else AL=0 |
| E703h | Is the AI listening (asked for messages in the last 20 s)? AL=1 yes, AL=0 no |
| E7FEh | **Detach** (stable in every version from 0.2 on): the agent restores its interrupt vectors and releases its packet driver handles itself. AL=0 done and ES=its segment (free it with INT 21h AH=49h); AL=1 another program hooked one of its interrupts after it; AL=2 a network program still uses the shared driver; AL=3 busy (chat window open). `EDA /U` uses it, so any later version removes any earlier one regardless of memory layout. A build that does not know the call leaves AL=FEh. |

Every MSGGET marks the AI as listening: for 20 seconds afterwards the chat
window shows "AI is listening", and INT 2Fh AX=E703h returns AL=1 (else AL=0;
older agents leave AL=3). `CHAT.COM` uses it to warn when nobody listens.

MSGGET: argument last id (1). Data: id of the newest message (1), length (1),
text; the length is 0 when the id equals the one given, so asking again is
harmless. MSGPUT: the answer text (at most 1000 bytes, in the machine's code
page, LF line ends).

## Planned

`POKE`, port access. A new operation never changes an
old one; an older agent answers status 1 to operations it does not know.

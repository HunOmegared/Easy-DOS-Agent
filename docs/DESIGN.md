# Easy DOS Agent - design

## Goal

Let an AI agent (or a person, or a script) use a real DOS PC the way a person
at its keyboard would: read the screen, type, and later move files and run
programs. It should cost nothing: the network card already in the machine, a
free packet driver, and an AI app the user already has. No API key, no extra
hardware.

## Shape

```
AI app (Claude Desktop, Claude Code, Codex, Cursor, a local model...)
   |  MCP (stdio)            or: command line, scripts
edahost  (Windows / Linux / macOS, Go, one executable)
   |  UDP, port 6510
EDA.COM  (DOS TSR, about 13 KB) + the card's packet driver
```

### Why a TSR without TCP/IP

A TSR can see and type while any program runs, which a foreground program
cannot. A full TCP/IP stack (mTCP) does not fit in a TSR and cannot run from an
interrupt, so the agent carries only what it needs: it answers ARP requests for
its address and handles UDP requests. Replies go back to the MAC and IP the
request came from, so the agent never has to look up an address itself.

The packet driver calls the agent's receiver at interrupt time. The receiver
only stores the frame (one buffer; while it is full, new frames are dropped and
the host repeats). The work is done on the next timer tick (INT 08h), after the
old timer handler, on the agent's own stack, and only when no other hardware
interrupt is in service (checked in the PIC), so the packet driver is never
entered twice.

### Safe and unsafe work

* **Safe at any time** (no DOS calls): reading memory and the screen, putting
  keys into the BIOS buffer, reading the BIOS data area. This is what version
  0.1 does.
* **Needs DOS** (files): only from INT 28h (DOS waiting at the prompt) or when
  the InDOS and critical error flags are clear and no INT 13h call runs.

### Sharing the packet driver

A packet driver hands each frame type (IP, ARP) to one program only, so with
the agent loaded mTCP programs could not start. The agent therefore hooks
the packet driver's interrupt and answers like a packet driver (`PKT DRVR`
signature): `access_type` for IP, for ARP, or for all types (type length 0,
which is how mTCP registers) gives a virtual handle, other calls go
to the real driver with virtual handles turned into the agent's own. In the
receiver, a frame for the agent's UDP port stays with the agent, ARP goes to
both, everything else to the program, through the same two upcalls a driver
makes. When the agent's buffer is busy (a file request waits for DOS), frames
go straight into the program's buffer, so its traffic never stops. The agent
calls the real driver with a far call, not through the interrupt.

### DOS extenders

Requests are handled from the timer interrupt. Under a DOS extender that
interrupt is reflected from protected mode to real mode, so the agent must not
let other interrupts nest into it: requests run with interrupts off (they are
enabled only for the chat window, which waits for keys, and while scan codes
are fed to the keyboard controller). While an extender starts, even sending a
reply crashed one (X32, Pirates! Gold, on an Am5x86 with an RTL8139): the
agent hooks INT 67h and INT 2Fh, and when a program asks VCPI for the
protected mode interface (DE01h) or DPMI for the mode switch entry (1687h) it
takes no frames and sends nothing for 10 seconds.

### Chat window

Both Shift keys held together (seen in the BIOS shift flags on the timer
tick, with a latch) ask for the window. It opens on the next moment when DOS
is not busy (timer with InDOS=0, or INT 28h at the prompt), so file requests
can still run while it is open. The window is a modal loop on the agent's own
stack with interrupts on: it saves the 80x25 text page, draws directly into
video memory (no BIOS video calls), takes keys straight from the BIOS buffer
(already translated by KEYB), serves incoming frames and beacons, and on Esc
puts the screen back. Graphics modes and other text sizes are left alone.
It shares the mailbox with `CHAT.COM`. About 4 KB of the resident size is the
saved screen.

### Configuration

Zero configuration on machines that already use mTCP: `EDA` reads `IPADDR`,
`HOSTNAME` and `PACKETINT` from the file in `MTCPCFG` (which mTCP's `DHCP`
fills in). Otherwise `/IP:`, `/NAME:`, `/INT:` and `/PORT:` on the command line.
The host finds agents by broadcast, so the user never types an address.

Behind NAT (86Box SLiRP, where the host cannot reach the guest) the agent
calls home: `/HOST:10.0.2.2` makes it send a beacon to the host once a
second, and the host sends its requests back to where the beacon came from.
This needs the host to listen on UDP 6510, so all agents share one socket in
the host.

### Host

One core, three ways in:

* **MCP over stdio** for AI apps. A small set of clearly described tools
  (`dos_list_agents`, `dos_info`, `dos_screen`, `dos_type`, `dos_peek`), text
  results, so smaller and local models can use them too.
* **Command line** (`edahost screen`, `edahost type "dir{ENTER}"`) for people,
  scripts and agents that run shell commands.
* **MCP over HTTP** for remote clients: planned.

Safety lives in the host, not in the model: logging of every action, and later
backups of changed files, a read-only mode and a hotkey on the DOS side that
releases the machine.

## Phases

1. **Base** (0.1, done): TSR install / remove, ARP, UDP, discovery, `HELLO`,
   host with command line and MCP.
2. **Eyes and hands** (0.1, done): text screen (`VIDEO` + `PEEK`), keys
   through the BIOS buffer, and (AT and newer) through the 8042 keyboard
   controller (command D2h), so menus and games with their own keyboard
   handler get them too.
3. **Files** (done): list, read, write, delete, mkdir through INT 28h /
   InDOS; the host saves the old version of every changed or deleted file on
   the PC and reads each written file back. Next: `EDA /RESUME` after a
   restart and a `RESTORE.BAT` on the DOS side.
4. **More**: graphics screenshots (13h first, then CGA, EGA/VGA planar,
   VESA), `HOLD` (freeze the program), memory watch and search, ports.
5. **Serial transport** for machines without a network card.

## Known limits

* A hard hang, POST and the BIOS setup are out of reach of any software. A
  hardware "retro KVM" (Pico keyboard emulator + video capture + reset) can
  cover them later and would use the same host.
* An XT has no 8042, so keys only reach programs that read the BIOS buffer.
* Programs that replace INT 08h without calling the old handler stop the agent
  while they run. Protected mode programs (DOS/4GW) probably work but are not
  tested; memory above 1 MB is out of reach.
* Keys are typed with the US layout.

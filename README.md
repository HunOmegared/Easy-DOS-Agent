# Easy DOS Agent

🇭🇺 **Magyar használati útmutató:** [docs/HASZNALAT.hu.md](docs/HASZNALAT.hu.md)

Lets an **AI agent** (or you, or a script) use a real **MS-DOS PC** over the
network: read its screen and type on its keyboard, while any text-mode program
runs. A tiny TSR on the DOS side (`EDA.COM`, about 15 KB in memory, runs on an 8088)
talks to the network card's packet driver directly; a small **host program** on
a modern PC (`edahost`) offers the DOS machine to AI apps through **MCP**, and
to people through the command line.

It costs nothing: the network card already in the machine, a free packet
driver, and the AI app you already use. No API key and no extra hardware.

> Status: **0.4**. Screen reading (text, and pictures of VGA graphics
> screens), running commands, typing, the mouse, files, restart and chatting
> with the AI from the DOS machine work; without a network card over a serial
> cable (SLIP), and machines without EDA through their serial console.
>
> **Tested on real hardware:** Amstrad Integra 486 (ECS UP8810 VIO board),
> Realtek RTL8139 network card with its packet driver, MS-DOS 6.22, on a home
> LAN with Claude Desktop over MCP: the chat window over Norton Commander and
> MS-DOS EDIT, copying and unpacking a game from the PC and installing it,
> changing CONFIG.SYS and AUTOEXEC.BAT on request.
>
> Also tried there: screenshots while games run, Pirates! Gold (SVGA
> 640x480, X32 DOS extender) and Aladdin (mode 13h, EMS).
>
> **Tested in 86Box 6.0** (486, MS-DOS 6.22, NE2000, SLiRP networking with
> call-home mode): screen reading, typing through the keyboard controller
> (including the menus of EDIT), files, restart with automatic reconnect,
> Hungarian keyboard and code page 852, Easy Commander and mTCP PING running
> next to the agent. Automated tests run the real `EDA.COM` on an emulated
> 8086.

<p align="center">
  <img src="docs/images/pirates-gold-title.png" width="400" alt="Pirates! Gold title screen, taken by dos_screenshot">
  <img src="docs/images/aladdin-game.png" width="400" alt="Aladdin in play, taken by dos_screenshot">
  <br><sub>Taken with <code>dos_screenshot</code> on the Amstrad Integra while the games ran.</sub>
</p>

## What you need

* **A DOS PC with a network card** (8088 and up, DOS 3.10 or newer for the
  file tools), or an emulator such as 86Box, and the card's **packet
  driver**. It usually comes on the card's driver disk, or from the
  Crynwr collection. Examples: `NE2000.COM` for NE2000 clones, Realtek's
  `RTSPKT.COM` for the RTL8139, `NE2000.COM` for the NE2000-compatible
  RTL8019 (set its I/O address and IRQ with `RSET8019.EXE` first).
* **mTCP** by M. Brutman (free, <https://www.brutman.com/mTCP/>): only its
  `DHCP` program and configuration file are needed, so that the DOS machine
  gets an IP address. Without mTCP, give the address with `/IP:`.
* **A Windows PC on the same network** with `edahost.exe` (from the
  [releases](https://github.com/HunOmegared/Easy-DOS-Agent/releases); for
  Linux and macOS build it from source, see *Building*).
* **An AI app that speaks MCP**, e.g. Claude Desktop. The command line works
  without one.

## Quick start

1. **DOS:** copy `EDA.COM` and `CHAT.COM` to `C:\EDA`. Create a small mTCP
   configuration file, e.g. `C:\MTCP\MTCP.CFG`:

   ```
   PACKETINT 0x60
   HOSTNAME RETRO486
   ```

   and load everything (put these lines at the end of `AUTOEXEC.BAT` so that
   it survives a restart):

   ```
   SET MTCPCFG=C:\MTCP\MTCP.CFG
   C:\DRIVERS\NE2000.COM 0x60 3 0x300
   C:\MTCP\DHCP.EXE
   C:\EDA\EDA.COM
   ```

   The packet driver line depends on your card; `0x60` must match
   `PACKETINT`. `EDA` prints `Listening on 192.168.x.y UDP port 6510, name
   RETRO486`.
2. **PC:** copy `edahost.exe` to e.g. `C:\EDA`, open a command prompt there
   and run `edahost list`. When Windows asks whether it may use the network,
   allow it for **private networks**. It should list your DOS machine.
3. **AI app:** add `edahost` as an MCP server (see *With an AI app* below),
   then **quit the app completely** (Claude Desktop: also from the tray icon)
   and start it again.
4. Ask: *"What is on the DOS machine's screen?"*, then try *"Watch the DOS
   machine"* and press **both Shift keys** on the DOS machine to chat.

## DOS side

1. Load the packet driver of your network card (e.g. `NE2000 0x60 3 0x300`).
2. Load the agent:

   ```
   EDA
   ```

   If you use mTCP (run `DHCP` first), `EDA` takes the IP address, the
   computer name and the packet driver interrupt from the mTCP configuration
   file (`MTCPCFG`). Otherwise give them:

   ```
   EDA /IP:192.168.1.50 /NAME:RETRO486
   ```

   Other network programs that use mTCP (Easy Commander, FTP, ...) keep
   working while the agent is loaded: the agent shares the packet driver with
   them (see below).

   Options: `/IP:a.b.c.d`, `/NAME:name` (up to 15 characters), `/PORT:n`
   (UDP, default 6510), `/INT:60` (packet driver interrupt, found
   automatically between 60h and 80h), `/HOST:a.b.c.d` (call-home mode, see
   below), `/KBD:BIOS` (never use the keyboard controller), `/SHOT` or
   `/SHOT:kb` (the screenshot key, see below), `/U` to remove the agent from
   memory.

   **Updating:** `EDA /U` removes the agent that is in memory, also when it
   is another version (from 0.2 on), then `EDA` loads the new one. An early
   test build from before 0.2 has to be removed once with its own `EDA.COM`.
   If you use KEYB, load `EDA` after it.

### The screenshot key (PrtSc)

Something on the screen worth keeping, gone in a second? Load the agent with
`EDA /SHOT`: it keeps 640 KB of XMS memory for one picture (`/SHOT:1024` for
1024x768 in 256 colours, at least 320; HIMEM.SYS is needed), and **PrtSc**
then copies the screen there at once, with a short beep: registers, palette
and display memory, in text, CGA, 16 and 256 colour modes, mode X and banked
SVGA. Ask the AI for the saved picture (`dos_screenshot` with `saved`), or
`edahost shot saved picture.png`; a text screen comes back as text. The next
PrtSc replaces it. The program running gets 640 KB less XMS, and PrtSc no
longer goes to the printer. It works where the BIOS sees the key: some games
read the keyboard themselves and never pass PrtSc on.

### Sharing the packet driver

A packet driver gives each frame type (IP, ARP) to one program only. So that
mTCP programs can still run, `EDA` takes over the packet driver's interrupt
and looks like a packet driver itself: a program that asks for IP or ARP, or
for all types at once as mTCP does, gets a virtual handle, frames for the agent's UDP port stay with the agent,
everything else goes to the program, and ARP goes to both. Load `EDA` first,
then the other programs; `EDA /U` waits until they have quit.

### Behind NAT (86Box SLiRP): call-home mode

With SLiRP networking the DOS machine sits behind a virtual router (it gets an
address like 10.0.2.15), so the PC cannot reach it. The agent then calls
home instead. With a 10.0.2.x address it does this by itself (in SLiRP the
PC is always 10.0.2.2), so a plain `EDA` is enough. Behind another NAT give
the PC's address:

```
EDA /HOST:192.168.0.10
```

The agent then sends a short beacon to the host about once a second, and the
host answers through the same path. `edahost` must be able to listen on UDP
port 6510 for this: only one `edahost` can do that at a time, so while your AI
app runs its own `edahost mcp`, a second one in a terminal cannot see agents
in call-home mode (it says so).

## Host side

```
edahost list                         find the DOS machines on the network
edahost info                         agent and DOS version
edahost screen                       print the text screen
edahost type "dir /w{ENTER}"         type on the DOS keyboard
edahost typebios "dir{ENTER}"        type through the BIOS buffer only
edahost run "dir /w"                 run a command at the prompt, print its output
edahost shot picture.png             save a picture of a graphics screen (VGA)
edahost shot saved picture.png       the picture taken with PrtSc (EDA /SHOT)
edahost mouse click 136 192          move the mouse there and click (driver coordinates)
edahost mouse state                  where the mouse pointer is
edahost peek 0040:0000 64            hex dump of DOS memory
edahost ls C:\                       list a directory
edahost cat C:\CONFIG.SYS            show a file
edahost put SB16.ZIP C:\SB16.ZIP     copy a file to DOS (old one backed up on the PC)
edahost get C:\AUTOEXEC.BAT a.bat    copy a file from DOS
edahost rm C:\OLD.TXT                delete (backed up on the PC first)
edahost mkdir C:\GAMES               create a directory
edahost reboot                       restart the DOS machine, wait for the agent
edahost -agent RETRO486 screen       pick a machine by name (or IP address)
edahost term COM3:9600               a terminal on a serial console (no EDA needed)
```

`type` puts text into the BIOS keyboard buffer and sends special keys
(`{F10}`, `{UP}`, `{ALT+F}`...) through the keyboard controller, so menus with
their own keyboard handler see them; `typekbd` sends everything through the
controller (for games that read the keyboard themselves), `typebios`
everything through the BIOS buffer (also the only way on an XT).

`mouse` moves the mouse and clicks as if a PS/2 mouse were used: the agent
feeds the mouse bytes through the keyboard controller (AT and newer with a
PS/2 mouse port; a mouse driver such as CTMOUSE or a program that reads the
mouse must be running). Actions: `state`, `move X Y`, `move_by DX DY`,
`click [X Y] [right|middle]`, `double_click [X Y]`, `down`, `up`, `drag X Y`,
`home`. X and Y are the mouse driver's coordinates, read back from INT 33h:
pixels in graphics modes, 8 per character in text mode. Some games draw their
own pointer from the raw movement and ignore the driver's position (The
Settlers II in SVGA): for those the AI uses `pointer: game`, which pushes the
pointer into the top left corner and then moves in small steps, so one step is
one pixel.

Special keys: `{ENTER} {ESC} {TAB} {BS} {UP} {DOWN} {LEFT} {RIGHT} {HOME}
{END} {PGUP} {PGDN} {INS} {DEL} {F1}..{F12} {CTRL+C} {ALT+F} {SHIFT+TAB}`,
`{{` and `}}` for braces. Without a keyboard driver the keys use the US
layout; with KEYB loaded, text goes through the BIOS buffer in the machine's
code page (so accented letters work) and only special keys as scan codes.

### With an AI app (MCP)

`edahost mcp` is an MCP server on stdin/stdout. Most MCP clients take a
configuration like this one. Claude Desktop on Windows keeps it in
`%APPDATA%\Claude\claude_desktop_config.json` (open it with
`notepad %APPDATA%\Claude\claude_desktop_config.json` from *Win+R*). In the
app: *Settings > Desktop app > Extensions*, section *Local MCP servers*,
button *Edit config*. The same place shows whether `easy-dos-agent` is
*Running*, and *View logs* shows why if it is not:

```json
{
  "mcpServers": {
    "easy-dos-agent": {
      "command": "C:\\EDA\\edahost.exe",
      "args": ["mcp"]
    }
  }
}
```

Write the path with doubled backslashes as above; a mistake in this file
keeps the app from starting the server. After saving, quit the app completely
and start it again; the Easy DOS Agent tools then appear among its tools.

With more than one DOS machine, add `"-agent", "RETRO486"` before `"mcp"`, or
let the AI pick one with the `agent` argument of each tool. Claude Code:
`claude mcp add easy-dos-agent -- C:\EDA\edahost.exe mcp`. Other clients
(Codex, Cursor, VS Code, LM Studio...) have a similar setting for stdio MCP
servers.

Tools: `dos_list_agents`, `dos_info`, `dos_screen`, `dos_screenshot`,
`dos_run`, `dos_type`, `dos_mouse`, `dos_peek`,
`dos_list_dir`, `dos_read_file`, `dos_write_file`, `dos_delete_file`,
`dos_make_dir`, `dos_copy_to_dos`, `dos_copy_from_dos`, `dos_reboot`,
`dos_wait_message`, `dos_reply`; for serial consoles `term_open`,
`term_send`, `term_send_file`, `term_read`, `term_screen`, `term_list`,
`term_close` (see below).

### No network card: the whole agent over a serial cable (SLIP)

A DOS machine without a network card can still run EDA, over a null-modem
cable: load the EtherSLIP packet driver (`ETHERSL.COM` from the Crynwr
collection, e.g. FreeDOS's `crynwr.zip`) on its serial port, give mTCP a
fixed address, load EDA, and let the host speak SLIP on the PC's serial port.
Every dos_* tool works then, just slower (about 800 bytes per second at 9600
baud).

On the DOS machine (COM1 at 3F8h, IRQ 4, 115200 baud here):

```
ETHERSL 0x61 4 0x3f8 115200
SET MTCPCFG=C:\MTCP\SLIP.CFG     (PACKETINT 0x61, IPADDR 192.168.99.2,
EDA                                NETMASK 255.255.255.0, GATEWAY 192.168.99.1)
```

On the PC: ask the AI to *"open SLIP on COM3 at 115200"* (`dos_slip_open`), or
start the host with `-slip COM3:115200` (in the MCP config: `"args": ["-slip",
"COM3:115200", "mcp"]`). Other addresses: `-slip
COM3:115200,10.9.0.1/24,10.9.0.2`. Tried in 86Box over a named pipe
(`pipe:86box_com1`) at 9600 baud: screen, commands, a 19 KB file copied back
byte for byte in about 24 seconds.

### Machines without EDA: the terminal agent

The host can also use any machine through its **serial console**, with
nothing running on the machine: the AI types and reads what comes back, as a
person at a terminal would. Good for machines without a network card or
without DOS: a DOS PC with `CTTY COM1`, minicomputers (it was tried on the
Centurion emulator: loading a program through the diagnostic monitor,
reading it back, running it), old Unix boxes, terminal servers.

Connect a serial port of the PC (or a USB serial adapter) to the machine's
console port, with a null-modem cable where needed, then ask the AI, e.g.
*"open COM3 at 9600 baud and see what the machine says"*. Targets:
`COM3:9600` (8N1 by default), `COM1:19200:7E1`, `COM4:9600:rtscts`,
`/dev/ttyUSB0:115200`, `tcp:host:port` for telnet consoles (emulators such
as the Centurion emulator's `-l`), or `pipe:NAME` for a Windows named pipe:
set an 86Box serial port to *Named Pipe* (server) and try it on a DOS machine
in 86Box with `CTTY COM1` (`MODE COM1:9600,N,8,1` first; DOS reads the port
without a buffer, so type slowly: `char_delay_ms` about 20). Everything that comes is also logged in `%AppData%\EasyDOSAgent\consoles\`.

Without an AI: `edahost term COM3:9600` is a simple terminal (`~.` quits).

**Example: a Centurion minicomputer** (or any machine with a monitor on its
console). Nothing is installed on the Centurion; connect its console port to
the PC and tell the AI what it is talking to, e.g. *"open COM3 at the
console's speed; this is a Centurion with its diagnostic monitor; here is the
monitor's manual: show me memory at 0100"*. The AI types the monitor's
commands, reads the answers, and can enter a small program byte by byte and
run it, as was tried on the Centurion emulator. `term_send_file` types a longer
listing line by line, waiting for the prompt after each.

The AI sees only what the machine sends on the line: no screen memory, no
files, unless the machine's own programs show them. On a machine nobody knows
well, give the AI the manuals, and expect it to ask before anything that
writes to disks.

### Chatting from the DOS machine

Ask the AI on the PC to listen to the DOS machine (it calls `dos_wait_message`
and answers with `dos_reply`), then press **both Shift keys** together on the
DOS machine: a chat window opens over the screen (text modes, 80x25), whatever
program is running. Type, press Enter, the answer appears in the window; Esc
closes it and puts the screen back. The program underneath waits meanwhile.
`CHAT` does the same from the command line. The bottom of the window shows
whether the AI is listening right now.

To start, tell the AI on the PC something like *"watch the DOS machine"*; to
stop, type `stop` in the chat window (the AI is asked to stop on `stop`,
`bye` or `vége`). Let only one AI chat listen at a time: a message goes to
whichever asks first.

The window opens only in 80x25 text mode (not in graphics modes or 43/50-line
modes). While it is open the agent takes the keyboard, also from programs with
their own keyboard handler, and hides the hardware cursor.

`dos_wait_message` waits at most 55 seconds per call (Claude Desktop stops a
tool call after about a minute); the AI simply calls it again. The AI can look at the machine and
change it while you talk.

The agent tells the host the active code page, so with `KEYB HU,852` the
screen, the answers and text files show Hungarian letters correctly, and
typing still works (text goes through the BIOS buffer, not as US scan codes).

To survive a restart (`dos_reboot`, or after changing `CONFIG.SYS`), load the
packet driver, DHCP and `EDA` at the end of `AUTOEXEC.BAT`, e.g.:

```
C:\NE2000.COM 0x60 3 0x300
C:\MTCP\DHCP.EXE
C:\EDA\EDA.COM
```

Before a DOS file is changed or deleted, `edahost` saves the old version on
the PC (`%AppData%\EasyDOSAgent\backups\<machine>\<date_time>\`, or the
folder given with `-backups`), and every written file is read back and
compared. File operations need DOS 3.10 or newer.

Windows may ask once whether `edahost` may use the network: allow it for
private networks.

## Troubleshooting

* **`edahost list` finds nothing:** check that `EDA` printed `Listening on`;
  allow `edahost` in the Windows firewall (private network); the PC and the
  DOS machine must be on the same network. 86Box with SLiRP networking: the
  agent calls home by itself (see *Behind NAT*).
* **`No packet driver found`:** load the card's packet driver first, with the
  same interrupt as `PACKETINT` (usually `0x60`).
* **The machine has a strange name such as `_ASSIGNED`:** an `EDA.COM` from
  before 0.2 misread the mTCP file; update it.
* **The AI app does not show the tools:** Claude Desktop shows under
  *Settings > Desktop app > Extensions > Local MCP servers* whether
  `easy-dos-agent` is running, and *View logs* tells why not. Check the JSON
  file (commas, doubled backslashes, the path of `edahost.exe`) and restart
  the app completely.
* **The antivirus program stops or checks `edahost.exe`:** it is new and not
  signed; add an exception for it. The source code is in this repository.
* **The chat window does not open:** text mode 80x25 only; some games and
  demos take the keyboard completely. The bottom line of the window says
  whether the AI is listening; if not, ask it on the PC.
* **No answer for a few seconds right after starting a game:** games with a
  DOS extender (DOS4GW, X32, ...) switch to protected mode at the start; the
  agent keeps quiet for 10 seconds then, on purpose. Ask again.
* **The machine hangs when a game starts:** update both `EDA.COM` and
  `edahost` to 0.3 or newer. If it still happens, please open an issue with
  the game, the network card and its packet driver; `dos_debug_vga` helps to
  narrow it down.
* **`EDA /U` says an early test version is in memory:** remove it once with
  the `EDA.COM` it was loaded from.

## Building

* Agent: `nasm -f bin EDA.ASM -o EDA.COM` (or `agent\BUILD.BAT`). NASM 2.x.
* Host: `go build` in `host\` (or `host\build-windows.bat`). Go 1.21 or newer,
  no other dependencies.

## Tests

* `python3 tests/agent/test_eda.py` runs the real `EDA.COM` on an emulated
  8086 (Unicorn: `pip install unicorn`) with a fake DOS and packet driver:
  installation, ARP, every operation, ignored frames, interrupt safety,
  removal.
* `go test` in `host\`: the host against a fake agent (packet loss, full
  keyboard buffer, discovery, MCP, command line).
* `sh tests/e2e.sh`: the real host against the real `EDA.COM` through a UDP
  bridge.

## License

GPL-3.0-or-later. Copyright (C) 2026 Daniel Szentmiklosi.

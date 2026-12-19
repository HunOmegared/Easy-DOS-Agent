# Easy DOS Agent

Lets an **AI agent** (or you, or a script) use a real **MS-DOS PC** over the
network: read its screen and type on its keyboard, while any text-mode program
runs. A tiny TSR on the DOS side (`EDA.COM`, about 13 KB, runs on an 8088)
talks to the network card's packet driver directly; a small **host program** on
a modern PC (`edahost`) offers the DOS machine to AI apps through **MCP**, and
to people through the command line.

It costs nothing: the network card already in the machine, a free packet
driver, and the AI app you already use. No API key and no extra hardware.

> Status: **0.2**. Screen reading, typing, files, restart and chatting with
> the AI from the DOS machine work; graphics screens are planned (see
> [docs/DESIGN.md](docs/DESIGN.md)).
>
> **Tested on real hardware:** Amstrad Integra 486 (ECS UP8810 VIO board),
> Realtek RTL8139 network card with its packet driver, MS-DOS 6.22, on a home
> LAN with Claude Desktop over MCP: the chat window over Norton Commander and
> MS-DOS EDIT, copying and unpacking a game from the PC and installing it,
> changing CONFIG.SYS and AUTOEXEC.BAT on request.
>
> **Tested in 86Box 6.0** (486, MS-DOS 6.22, NE2000, SLiRP networking with
> call-home mode): screen reading, typing through the keyboard controller
> (including the menus of EDIT), files, restart with automatic reconnect,
> Hungarian keyboard and code page 852, Easy Commander and mTCP PING running
> next to the agent. Automated tests run the real `EDA.COM` on an emulated
> 8086.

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
   below), `/KBD:BIOS` (never use the keyboard controller), `/U` to remove
   the agent from memory.

   **Updating:** `EDA /U` removes the agent that is in memory, also when it
   is another version (from 0.2 on), then `EDA` loads the new one. An early
   test build from before 0.2 has to be removed once with its own `EDA.COM`.
   If you use KEYB, load `EDA` after it.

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
edahost peek 0040:0000 64            hex dump of DOS memory
edahost ls C:\                       list a directory
edahost cat C:\CONFIG.SYS            show a file
edahost put SB16.ZIP C:\SB16.ZIP     copy a file to DOS (old one backed up on the PC)
edahost get C:\AUTOEXEC.BAT a.bat    copy a file from DOS
edahost rm C:\OLD.TXT                delete (backed up on the PC first)
edahost mkdir C:\GAMES               create a directory
edahost reboot                       restart the DOS machine, wait for the agent
edahost -agent RETRO486 screen       pick a machine by name (or IP address)
```

On AT and newer machines `type` goes through the keyboard controller, so
menus and games with their own keyboard handler see the keys too;
`typebios` uses the BIOS keyboard buffer only (also the only way on an XT).

Special keys: `{ENTER} {ESC} {TAB} {BS} {UP} {DOWN} {LEFT} {RIGHT} {HOME}
{END} {PGUP} {PGDN} {INS} {DEL} {F1}..{F12} {CTRL+C} {ALT+F} {SHIFT+TAB}`,
`{{` and `}}` for braces. Keys use the US layout.

### With an AI app (MCP)

`edahost mcp` is an MCP server on stdin/stdout. Most MCP clients take a
configuration like this one (Claude Desktop: *Settings > Developer > Edit
Config*, file `claude_desktop_config.json`):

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

With more than one DOS machine, add `"-agent", "RETRO486"` before `"mcp"`, or
let the AI pick one with the `agent` argument of each tool. Claude Code:
`claude mcp add easy-dos-agent -- C:\EDA\edahost.exe mcp`. Other clients
(Codex, Cursor, VS Code, LM Studio...) have a similar setting for stdio MCP
servers.

Tools: `dos_list_agents`, `dos_info`, `dos_screen`, `dos_type`, `dos_peek`,
`dos_list_dir`, `dos_read_file`, `dos_write_file`, `dos_delete_file`,
`dos_make_dir`, `dos_copy_to_dos`, `dos_copy_from_dos`, `dos_reboot`,
`dos_wait_message`, `dos_reply`.

### Chatting from the DOS machine

Ask the AI on the PC to listen to the DOS machine (it calls `dos_wait_message`
and answers with `dos_reply`), then press **both Shift keys** together on the
DOS machine: a chat window opens over the screen (text modes, 80x25), whatever
program is running. Type, press Enter, the answer appears in the window; Esc
closes it and puts the screen back. The program underneath waits meanwhile.
`CHAT` does the same from the command line. The bottom of the window shows
whether the AI is listening right now.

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

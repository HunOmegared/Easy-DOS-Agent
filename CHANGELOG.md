# Changelog

## 0.4 (2026-12-23)

* **Screenshot key:** `EDA /SHOT[:kb]` keeps XMS memory (640 KB by default)
  and hooks PrtSc: the screen is copied there at once with a short beep
  (registers, palette, display memory: text, CGA, 16 and 256 colours, mode X,
  banked SVGA), so a moment can be caught. `dos_screenshot` with `saved` (or
  `edahost shot saved`) fetches it later; a text screen comes back as text.
  New agent operation SNAP; HELLO flag bit 5.
* **Files on slow machines:** the file of a read or write stays open between
  the pieces of one copy and is closed a second after the last one (or
  before any other file request). Opening and closing for every 1400 bytes
  updated the directory each time: slow on floppies and old disks, and the
  program on the screen had to wait meanwhile (seen as lag when typing on a
  286 while a game was being copied).
* The resident part is about 1 KB larger (16.8 KB); its stack is larger too,
  for the XMS driver.
* Docs: a Centurion (or any console monitor) example for the terminal agent.
* **SLIP: the whole agent over a serial cable.** A DOS machine without a
  network card runs the EtherSLIP packet driver and EDA.COM as usual; the host
  speaks SLIP on its serial port (`dos_slip_open`, or `edahost -slip
  COM3:115200`), so every dos_* tool works through the cable, no Linux or
  network needed. Default addresses: PC 192.168.99.1, DOS machine
  192.168.99.2 (asked directly, as EtherSLIP may not pass broadcasts on).
  Longer timeouts on serial links. Tried in 86Box over a named pipe at 9600
  baud with EtherSLIP 11.7: screen, MEM /C, a 19 KB file copied byte for byte
  in about 24 seconds.
  On real hardware: a Sanyo LT17 laptop (286, 1 MB, booting from a floppy)
  with an FTDI USB serial adapter on the PC, 115200 baud, first try: a 19 KB
  file in about 10 seconds, byte for byte.
* `dos_run` with capture_to_file writes its temporary file on the prompt's
  drive, not always C: (a floppy-only machine has none).
* **Terminal agent:** `term_open`, `term_send`, `term_read`, `term_screen`,
  `term_list`, `term_close` let an AI use any machine through its serial
  console (COM ports on Windows, /dev/tty* on Linux, settings such as
  9600:7E1, RTS/CTS, XON/XOFF, serial break), a telnet console (emulators) or
a Windows named pipe (an 86Box serial port set to Named Pipe),
  with nothing running on the machine. Output is gathered in the background,
  cleaned (bit 7, CR/LF, ANSI sequences) and logged on the PC; term_send waits
  for a prompt, a regular expression or a quiet line. `edahost term TARGET`
  is a plain terminal. No new dependencies: the serial ports are driven with
  the Win32 and Linux calls directly (named pipes with overlapped I/O). Tried
  on the Centurion minicomputer emulator (a program typed into the diagnostic
  monitor, read back and run) and on MS-DOS 6.22 in 86Box with CTTY COM1 over
  a named pipe (DIR, a file written and read back, CTTY CON at the end).
* `term_send_file` types a text file line by line in the background, waiting
  for the prompt after each line. With it the 86Box machine's EDA 0.1 was
  updated over the serial console alone: EDA.COM and CHAT.COM typed into DEBUG
  as `E` lines (1202 lines, about 6 minutes), written with `W`, checked byte
  for byte, swapped and started.
* **Mouse:** `dos_mouse` / `edahost mouse` move the mouse and click, as if a
  PS/2 mouse were used: new agent operation MOUSE feeds PS/2 packets through
  the keyboard controller (command D3h, raises IRQ 12), so mouse drivers and
  games that read the mouse themselves get them alike. The position is read
  back from the driver (INT 33h) and corrected, because drivers speed up
  movement. For games with their own pointer (The Settlers II): `pointer:
  game`, from the top left corner in small steps. Buttons stay down 150 ms:
  Norton Commander missed instant clicks. Tried on the Amstrad Integra with
  CTMOUSE: Norton Commander (select, double click into a directory, the key
  bar) and The Settlers II menus at 640x480.
* Games with DOS extenders: the 10 s quiet starts only when no extender call
  came in the minute before. The Settlers II calls VCPI DE01h about 30 times
  a second while it runs, which kept the agent quiet for good.

## 0.3 (2026-12-20)

* **Pictures of graphics screens:** `dos_screenshot` / `edahost shot` (new
  agent operation VGA: registers, palette, display memory plane by plane).
  16-colour modes (0Dh, 0Eh, 10h, 12h), 256 colours (13h), unchained "mode X",
  CGA modes 4-6, and SVGA 256-colour screens larger than 64 KB (e.g. 640x480,
  mode 5Fh on Cirrus and Paradise cards, read bank by bank through GC 9; the
  program's bank is put back). The picture also goes to
  `%AppData%\EasyDOSAgent\screenshots\<machine>\`. Needs EDA.COM 0.3.
  Tried on the real Integra (Cirrus 5430) with Pirates! Gold (SVGA 640x480)
  and Aladdin (mode 13h).
* **`dos_run` / `edahost run`:** types a command at the prompt, waits for the
  prompt to come back and returns what the command printed; with
  `capture_to_file` the output is redirected to a file and read back.
* **Games with DOS extenders:** Pirates! Gold (X32 extender) crashed on the
  real Integra when the agent answered while the game started. Three
  changes, found step by step:
  * On a 386 or newer the agent keeps all 32-bit registers and FS/GS around
    the packet driver's send function. Realtek's RTSPKT (RTL8139) changed
    them; when the timer interrupt came while the extender was in real mode
    (loading from disk during the intro), the extender crashed. This was the
    main cause: with it, 200 requests during the intro were all answered.
  * Requests run with interrupts off (on only for the chat window and for
    typing scan codes), and all interrupts are masked at the PIC while a
    frame is sent.
  * When a program asks for protected mode (VCPI INT 67h DE01h, DPMI INT 2Fh
    1687h), the agent keeps quiet for 10 seconds while the extender starts.
    Requests in that time get no answer; the host says so.
* Host: `dos_type` (and `edahost type`) now types text through the BIOS
  keyboard buffer and only special keys ({F10}, {UP}, {ALT+F}...) through
  the keyboard controller. Text in the BIOS buffer arrives exactly as given
  (in the machine's code page, whatever the layout) and does not mix with
  keys a person presses at the same time, which happened on the real
  Integra. `method: keyboard` still sends everything as scan codes.
* Host: `dos_screenshot` has `pause_ms` for slower, gentler reading.
  `dos_debug_vga` is a diagnostic tool for troubleshooting (VGA state, single
  reads, junk broadcasts to test the network driver alone).

## 0.2 (2026-12-20)

First version for others to try. 0.1 was the internal development version;
this list covers everything up to 0.2.

* Tested on real hardware: Amstrad Integra 486, RTL8139, MS-DOS 6.22, home LAN.
* `EDA /U` removes any version from 0.2 on through a stable INT 2Fh call
  (AX=E7FEh, the agent detaches itself), so updating no longer needs the old
  `EDA.COM`.
* Backups of changed DOS files go into a folder named after the machine's
  current name (it was kept from the first contact).


* `EDA.COM`: TSR for DOS (8086 and up, about 13 KB resident). Own ARP / IPv4 /
  UDP on top of the packet driver; configuration from the mTCP file
  (`IPADDR`, `HOSTNAME`, `PACKETINT`) or from the command line; `/U` removes it.
  Operations: `HELLO`, `VIDEO`, `PEEK`, `KEYS`.
* Call-home mode (`EDA /HOST:a.b.c.d`) for agents behind NAT, e.g. 86Box
  SLiRP: ARP for the host, then a beacon once a second. Automatic with a
  10.0.2.x address (SLiRP, host 10.0.2.2); the own address is refused.
* mTCP file: keywords must be whole words, so `HOSTNAME_ASSIGNED` (written by
  the mTCP DHCP client) is not taken as `HOSTNAME` with the name `_ASSIGNED`.
* The mTCP file is found through `MTCPCFG` (and `MTCP_CFG`), read up to 32000 bytes.
* Packet driver calls keep DS and ES (`driver_info` returns DS:SI).
* The packet driver is shared: mTCP programs (Easy Commander, FTP, ...) run
  while the agent is loaded; `EDA /U` waits until they have quit.
* Files: list, read, write, delete, mkdir (DOS 3.10+), run only when DOS is
  safe to call (InDOS, critical error flag, INT 13h, INT 28h at the prompt);
  host tools and commands `ls`, `cat`, `get`, `put`, `rm`, `mkdir`, with a copy
  of every changed or deleted file saved on the PC and a read-back check.
* Chat: `CHAT.COM` on the DOS machine, mailbox in the agent (INT 2Fh,
  `MSGGET`/`MSGPUT`), host tools `dos_wait_message` and `dos_reply`.
* Chat window in the agent: both Shift keys open it over any text-mode
  program; the screen is saved and restored, the network is served while it
  is open, file requests still run.
* Chat window over programs with their own keyboard handler (EDIT, QBasic):
  while it is open, keys go to the handler that was there when the agent was
  loaded (BIOS, KEYB); afterwards the program gets its handler back and the
  Shift releases. Load EDA after KEYB. The hardware cursor is hidden while
  the window is open.
* The chat window shows whether the AI is listening (it asked for messages in
  the last 20 s); INT 2Fh AX=E703h for programs, `CHAT.COM` warns. Messages
  up to 200 characters, the input line scrolls.
* A chat message is given to the host only once (a restarted host does not
  get the old one again); `dos_wait_message` waits at most 55 s, because
  Claude Desktop stops a call after about a minute even with progress.
* MCP: progress notifications during long tool calls; `dos_list_dir` also
  takes a single file.
* Code pages: the agent reports the active code page and whether KEYB is
  loaded; the host converts screen text, chat answers and text files with it
  (437, 850, 852), and with KEYB types text through the BIOS buffer and only
  special keys as scan codes.
* The wait for a safe moment for file requests is measured with the BIOS
  clock (5 seconds), also when INT 28h tries more often.
* `REBOOT` (`dos_reboot`, `edahost reboot`): flushes the disk buffers,
  restarts, and the host waits until the agent is back.
* The host follows an agent that restarted behind NAT (new address, same name).
* `SCAN`: keys through the 8042 keyboard controller (D2h), so menus and games
  with their own INT 9 handler get them; `edahost type` uses it when the
  machine has a controller, `typebios` and `/KBD:BIOS` keep the BIOS buffer.
* `edahost`: command line (`list`, `info`, `screen`, `type`, `peek`) and MCP
  server over stdio (`dos_list_agents`, `dos_info`, `dos_screen`, `dos_type`,
  `dos_peek`). Finds agents by broadcast.

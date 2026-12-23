#!/bin/sh
# End-to-end: the real host against the real EDA.COM (emulated 8086) through a UDP bridge,
# first as on a LAN, then behind NAT in call-home mode (like 86Box SLiRP).
HERE=$(cd "$(dirname "$0")" && pwd)
ROOT="$HERE/.."
(cd "$ROOT/host" && go build -o /tmp/edahost-e2e .) || exit 1
fail=0

python3 "$HERE/agent/bridge.py" lan 6611 > /tmp/eda-bridge-lan.log 2>&1 &
BR=$!
sleep 2
E="/tmp/edahost-e2e -port 6612 -agent 127.0.0.1:6611"
$E info | grep -q "BRIDGE: Easy DOS Agent 0.4, DOS 6.22" || { echo "lan info FAIL"; fail=1; }
$E type "ver{ENTER}echo this line is longer than the fifteen key buffer{ENTER}" | grep -q "keyboard controller" || { echo "lan type method FAIL"; fail=1; }
$E screen > /tmp/eda-screen.txt
grep -q "^C:\\\\>echo this line is longer than the fifteen key buffer$" /tmp/eda-screen.txt || { echo "lan screen FAIL"; cat /tmp/eda-screen.txt; fail=1; }
grep -q "cursor at row 3 column 5" /tmp/eda-screen.txt || { echo "lan cursor FAIL"; fail=1; }
$E peek 0040:0049 2 | grep -q "03 50" || { echo "lan peek FAIL"; fail=1; }
$E typebios "echo through the BIOS buffer{ENTER}" | grep -q "Typed 29 keys" || { echo "lan typebios FAIL"; fail=1; }
$E screen | grep -q "^C:\\\\>echo through the BIOS buffer$" || { echo "lan typebios screen FAIL"; fail=1; }
printf '%s\n' '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}' \
  '{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"dos_info","arguments":{}}}' \
  | $E mcp 2>/dev/null | grep -q '"id":2,"result":{"content":\[{"text":"BRIDGE' || { echo "lan mcp FAIL"; fail=1; }
# files through the real TSR (fake DOS file system in the emulator)
E="$E -backups /tmp/eda-e2e-backups"
rm -rf /tmp/eda-e2e-backups /tmp/eda-e2e-back.bin
$E ls 'C:\\' | grep -q "CONFIG.SYS" || { echo "lan ls FAIL"; fail=1; }
$E cat 'C:\\CONFIG.SYS' | grep -q "^BUFFERS=20$" || { echo "lan cat FAIL"; fail=1; }
head -c 5000 /dev/urandom > /tmp/eda-e2e.bin
$E put /tmp/eda-e2e.bin 'C:\\EDA\\TEST.BIN' | grep -q "Wrote C:\\\\EDA\\\\TEST.BIN (5000 bytes, checked)" || { echo "lan put FAIL"; fail=1; }
$E put /tmp/eda-e2e.bin 'C:\\EDA\\TEST.BIN' | grep -q "old version is saved" || { echo "lan put backup FAIL"; fail=1; }
$E get 'C:\\EDA\\TEST.BIN' /tmp/eda-e2e-back.bin >/dev/null && cmp -s /tmp/eda-e2e.bin /tmp/eda-e2e-back.bin || { echo "lan get FAIL"; fail=1; }
$E rm 'C:\\EDA\\TEST.BIN' | grep -q "Deleted" || { echo "lan rm FAIL"; fail=1; }
$E cat 'C:\\EDA\\TEST.BIN' 2>&1 | grep -q "file not found" || { echo "lan rm check FAIL"; fail=1; }
kill $BR

python3 "$HERE/agent/bridge.py" nat 6613 > /tmp/eda-bridge-nat.log 2>&1 &
BR=$!
sleep 2
E="/tmp/edahost-e2e -port 6613"
$E list > /tmp/eda-list.txt
grep -q "R486: Easy DOS Agent 0.4" /tmp/eda-list.txt || { echo "nat list FAIL"; cat /tmp/eda-list.txt; fail=1; }
$E -agent r486 type "dir{ENTER}" >/dev/null || { echo "nat type FAIL"; fail=1; }
$E -agent r486 screen | grep -q "^C:\\\\>dir$" || { echo "nat screen FAIL"; fail=1; }
printf '%s\n' '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}' \
  '{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"dos_screen","arguments":{}}}' \
  | $E mcp 2>/dev/null | grep -qF 'u003edir' || { echo "nat mcp FAIL"; fail=1; }
kill $BR

# a graphics screenshot through the real TSR (fake VGA card in the emulator)
python3 "$HERE/agent/bridge.py" vga 6621 > /tmp/eda-bridge-vga.log 2>&1 &
BR=$!
sleep 2
E="/tmp/edahost-e2e -port 6622 -agent 127.0.0.1:6621"
rm -f /tmp/eda-shot.png
$E shot /tmp/eda-shot.png | grep -q "320x200, 256 colours" || { echo "vga shot FAIL"; fail=1; }
python3 - <<'PY' || { echo "vga png FAIL"; fail=1; }
import struct, zlib, sys
d = open("/tmp/eda-shot.png", "rb").read()
w, h = struct.unpack(">II", d[16:24])
sys.exit(0 if (w, h) == (640, 400) else 1)
PY
kill $BR

[ $fail = 0 ] && echo "e2e: all ok"
exit $fail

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
$E info | grep -q "BRIDGE: Easy DOS Agent 0.1, DOS 6.22" || { echo "lan info FAIL"; fail=1; }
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
kill $BR

python3 "$HERE/agent/bridge.py" nat 6613 > /tmp/eda-bridge-nat.log 2>&1 &
BR=$!
sleep 2
E="/tmp/edahost-e2e -port 6613"
$E list > /tmp/eda-list.txt
grep -q "R486: Easy DOS Agent 0.1" /tmp/eda-list.txt || { echo "nat list FAIL"; cat /tmp/eda-list.txt; fail=1; }
$E -agent r486 type "dir{ENTER}" >/dev/null || { echo "nat type FAIL"; fail=1; }
$E -agent r486 screen | grep -q "^C:\\\\>dir$" || { echo "nat screen FAIL"; fail=1; }
printf '%s\n' '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}' \
  '{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"dos_screen","arguments":{}}}' \
  | $E mcp 2>/dev/null | grep -qF 'u003edir' || { echo "nat mcp FAIL"; fail=1; }
kill $BR

[ $fail = 0 ] && echo "e2e: all ok"
exit $fail

#!/bin/sh
# End-to-end: the real host against the real EDA.COM (emulated 8086) through a UDP bridge.
set -e
HERE=$(cd "$(dirname "$0")" && pwd)
ROOT="$HERE/.."
PORT=6611
(cd "$ROOT/host" && go build -o /tmp/edahost-e2e .)
python3 "$HERE/agent/bridge.py" $PORT > /tmp/eda-bridge.log 2>&1 &
BR=$!
trap 'kill $BR 2>/dev/null' EXIT
sleep 2
E="/tmp/edahost-e2e -agent 127.0.0.1:$PORT"
fail=0
$E info | grep -q "BRIDGE: Easy DOS Agent 0.1, DOS 6.22" || { echo "info FAIL"; fail=1; }
$E type "ver{ENTER}echo this line is longer than the fifteen key buffer{ENTER}" >/dev/null
$E screen > /tmp/eda-screen.txt
grep -q "^C:\\\\>echo this line is longer than the fifteen key buffer$" /tmp/eda-screen.txt || { echo "screen FAIL"; cat /tmp/eda-screen.txt; fail=1; }
grep -q "cursor at row 3 column 5" /tmp/eda-screen.txt || { echo "cursor FAIL"; fail=1; }
$E peek 0040:0049 2 | grep -q "03 50" || { echo "peek FAIL"; fail=1; }
printf '%s\n' '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}' \
  '{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"dos_info","arguments":{}}}' \
  | $E mcp 2>/dev/null | grep -q '"id":2,"result":{"content":\[{"text":"BRIDGE' || { echo "mcp FAIL"; fail=1; }
[ $fail = 0 ] && echo "e2e: all ok"
exit $fail

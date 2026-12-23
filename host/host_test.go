package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"image/color"
	"image/png"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeAgent behaves like EDA.COM: memory, BIOS keyboard buffer (15 keys),
// optional packet loss.
type fakeAgent struct {
	conn    *net.UDPConn
	mu      sync.Mutex
	mem     []byte
	keys    []uint16
	dropOdd bool // drop every other request (packet loss)
	n       int
	status  byte // status of the reply being built (serve goroutine only)
	kbc     bool // pretend to have a keyboard controller (SCAN)
	scans   []byte
	files   map[string][]byte // nil = no file operations
	dirs    map[string]bool
	reboots int
	msgID   byte
	msg     string
	answer  string
	cp      uint16    // code page reported in HELLO (0: old agent, not reported)
	keyb    bool      // a keyboard driver is loaded
	name    string    // name in HELLO ("" = FAKE)
	drain   bool      // a program reads the BIOS buffer: no 15-key limit
	vga     []byte    // VGA 0 reply (state); nil: old agent
	planes  [4][]byte // display memory planes (64 KB each)
	svga    []byte    // SVGA memory behind GC 9 banks (4 KB units)
	mouse   *fakeMouse
	snap    []byte // XMS copy of the screenshot key; nil: off
	snapN   int    // pictures taken
}

// fakeMouse: a mouse driver behind the 8042, with its own speed (2 counts per
// pixel vertically) and acceleration (double above 20 counts per packet).
type fakeMouse struct {
	driver     bool
	x, y, btn  int
	ry         int // vertical counts left over
	pkt        []byte
	downs, ups int
	maxX, maxY int
}

func (m *fakeMouse) feed(b []byte) {
	for _, c := range b {
		m.pkt = append(m.pkt, c)
		if len(m.pkt) < 3 {
			continue
		}
		p := m.pkt
		m.pkt = nil
		dx, dy := int(int8(p[1])), -int(int8(p[2]))
		if dx > 20 || dx < -20 {
			dx *= 2
		}
		m.x += dx
		m.ry += dy
		m.y += m.ry / 2
		m.ry %= 2
		m.x = max(0, min(m.x, m.maxX))
		m.y = max(0, min(m.y, m.maxY))
		nb := int(p[0] & 7)
		if nb&^m.btn != 0 {
			m.downs++
		}
		if m.btn&^nb != 0 {
			m.ups++
		}
		m.btn = nb
	}
}

func newFakeAgent(t *testing.T) *fakeAgent {
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeAgent{conn: c, mem: make([]byte, 1<<20)}
	// BIOS data area: mode 3, 80 columns, 25 rows, cursor row 1 col 4
	f.mem[0x449] = 3
	binary.LittleEndian.PutUint16(f.mem[0x44A:], 80)
	f.mem[0x484] = 24
	binary.LittleEndian.PutUint16(f.mem[0x463:], 0x3D4)
	f.mem[0x450], f.mem[0x451] = 4, 1
	f.text(0, "C:\\>ver")
	f.text(1, "C:\\>")
	f.text(24, "╔═ end")
	go f.serve()
	t.Cleanup(func() { c.Close() })
	return f
}

func (f *fakeAgent) text(row int, s string) {
	col := 0
	for _, r := range s {
		var c byte = '?'
		for i, x := range cp437table {
			if x == r && i >= 0x20 {
				c = byte(i)
				break
			}
		}
		if r < 0x7F {
			c = byte(r)
		}
		o := 0xB8000 + (row*80+col)*2
		f.mem[o], f.mem[o+1] = c, 7
		col++
	}
}

func (f *fakeAgent) addr() *net.UDPAddr { return f.conn.LocalAddr().(*net.UDPAddr) }

func (f *fakeAgent) serve() {
	buf := make([]byte, 2048)
	for {
		n, from, err := f.conn.ReadFromUDP(buf)
		if err != nil {
			return
		}
		f.mu.Lock()
		f.n++
		drop := f.dropOdd && f.n%2 == 1
		f.mu.Unlock()
		if drop {
			continue
		}
		p := buf[:n]
		if n < 6 || p[0] != 'E' || p[1] != 'D' || p[2] != 1 {
			continue
		}
		op, args := p[3], p[6:]
		out := append([]byte{'E', 'D', 1, op | 0x80, p[4], p[5], 0}, f.handle(op, args)...)
		if f.status != 0 {
			out[6] = f.status
			if f.status != 5 { // a DOS error keeps its code
				out = out[:7]
			}
			f.status = 0
		}
		f.conn.WriteToUDP(out, from)
	}
}

func (f *fakeAgent) handle(op byte, a []byte) []byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch op {
	case opHello:
		var flags byte
		if f.kbc {
			flags = flagKBC
		}
		if f.files != nil {
			flags |= flagFiles
		}
		flags |= flagMailbox
		if f.keyb {
			flags |= flagKeyb
		}
		d := []byte{1, 0, 1, 6, 22, flags, 0, 0, 0, 0, 0, 0}
		name := f.name
		if name == "" {
			name = "FAKE"
		}
		d = append(append(d, byte(len(name))), name...)
		if f.cp != 0 {
			d = binary.LittleEndian.AppendUint16(d, f.cp)
		}
		return d
	case opVideo:
		m := f.mem[0x400:]
		d := []byte{m[0x49]}
		d = append(d, m[0x4A], m[0x4B], m[0x84], m[0x4C], m[0x4D], m[0x4E], m[0x4F], 0, m[0x50], m[0x51])
		return append(d, m[0x63], m[0x64], 7, 6)
	case opPeek:
		if len(a) < 6 {
			f.status = 2
			return nil
		}
		seg, off, n := binary.LittleEndian.Uint16(a), binary.LittleEndian.Uint16(a[2:]), int(binary.LittleEndian.Uint16(a[4:]))
		if n > maxPeek {
			f.status = 2
			return nil
		}
		lin := int(seg)<<4 + int(off)
		return append(append([]byte{}, a[:6]...), f.mem[lin:lin+n]...)
	case opScan:
		if !f.kbc {
			f.status = 3
			return nil
		}
		n := int(a[0])
		take := n
		if take > 50 { // small queue, so the host has to send the rest again
			take = 50
		}
		f.scans = append(f.scans, a[1:1+take]...)
		return []byte{byte(take), 127}
	case opMouse:
		if !f.kbc {
			f.status = 3
			return nil
		}
		m := f.mouse
		if a[0] == 1 {
			n := int(a[1])
			m.feed(a[2 : 2+n])
			return []byte{byte(n), mouseQueue}
		}
		var fl byte = 1
		if m.driver {
			fl |= 2
		} else {
			return []byte{fl, 0, 0, 0, 0, 0, 0, mouseQueue}
		}
		d := []byte{fl}
		d = binary.LittleEndian.AppendUint16(d, uint16(m.x))
		d = binary.LittleEndian.AppendUint16(d, uint16(m.y))
		d = binary.LittleEndian.AppendUint16(d, uint16(m.btn))
		return append(d, mouseQueue)
	case opMsgGet:
		if a[0] != f.msgID && f.msg != "" {
			return append([]byte{f.msgID, byte(len(f.msg))}, f.msg...)
		}
		return []byte{f.msgID, 0}
	case opMsgPut:
		f.answer = string(a)
		return nil
	case opReboot:
		if f.files == nil {
			f.status = 6
		}
		f.reboots++
		return nil
	case opList, opRead, opWrite, opDelete, opMkdir:
		return f.fileOp(op, a)
	case opSnap:
		if a[0] == 0 {
			on := byte(0)
			if f.snap != nil {
				on = 1
			}
			return []byte{on, byte(len(f.snap) / 1024), byte(len(f.snap) / 1024 >> 8), byte(f.snapN), 0}
		}
		if f.snap == nil {
			f.status = 6
			return nil
		}
		off, n := int(binary.LittleEndian.Uint32(a[1:])), int(binary.LittleEndian.Uint16(a[5:]))
		if off+n > len(f.snap) {
			f.status = 5
			return []byte{0xA7}
		}
		return append(append([]byte{}, a[1:7]...), f.snap[off:off+n]...)
	case opVGA:
		if f.vga == nil {
			f.status = 1
			return nil
		}
		if a[0] == 0 {
			return f.vga
		}
		plane, off, n := a[1], int(binary.LittleEndian.Uint16(a[2:])), int(binary.LittleEndian.Uint16(a[4:]))
		src := f.mem[0xA0000:0xB0000]
		if plane != 0xFF {
			src = f.planes[plane&3]
		}
		if len(a) >= 7 && a[6] != 0xFF && f.svga != nil {
			src = f.svga[int(a[6])*4096:]
		}
		return append(append([]byte{}, a[2:6]...), src[off:off+n]...)
	case opKeys:
		cnt := int(a[0])
		stored := 0
		for i := 0; i < cnt && (f.drain || len(f.keys) < 15); i++ {
			f.keys = append(f.keys, binary.LittleEndian.Uint16(a[1+2*i:]))
			stored++
		}
		return []byte{byte(stored)}
	}
	f.status = 1
	return nil
}

func (f *fakeAgent) readKeys(n int) []uint16 {
	f.mu.Lock()
	defer f.mu.Unlock()
	if n > len(f.keys) {
		n = len(f.keys)
	}
	k := f.keys[:n]
	f.keys = append([]uint16{}, f.keys[n:]...)
	return k
}

// testAgent gives an Agent for the fake, on its own transport.
func testAgent(t *testing.T, f *fakeAgent) *Agent {
	s := &Selector{Port: f.addr().Port, ListenPort: -1, Wait: 300 * time.Millisecond}
	t.Cleanup(s.Close)
	a, err := s.Get(f.addr().String())
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestHelloVideoScreen(t *testing.T) {
	f := newFakeAgent(t)
	a := testAgent(t, f)
	h, err := a.Hello()
	if err != nil || h.Name != "FAKE" || h.DOSMajor != 6 || h.DOSMinor != 22 {
		t.Fatalf("hello: %+v %v", h, err)
	}
	sc, err := a.ReadScreen()
	if err != nil {
		t.Fatal(err)
	}
	if len(sc.Lines) != 25 || sc.Lines[0] != "C:\\>ver" || sc.Lines[1] != "C:\\>" || sc.Lines[24] != "╔═ end" {
		t.Fatalf("screen lines: %q", sc.Lines)
	}
	if !strings.Contains(sc.String(), "cursor at row 2 column 5") {
		t.Fatalf("header: %s", sc.String())
	}
}

func TestPeekChunksAndLoss(t *testing.T) {
	f := newFakeAgent(t)
	f.dropOdd = true
	for i := 0; i < 5000; i++ {
		f.mem[0x20000+i] = byte(i * 7)
	}
	a := testAgent(t, f)
	a.Timeout = 50 * time.Millisecond
	d, err := a.Peek(0x2000, 0, 5000)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(d, f.mem[0x20000:0x20000+5000]) {
		t.Fatal("peek data differs")
	}
}

func TestKeysWaitForBuffer(t *testing.T) {
	f := newFakeAgent(t)
	a := testAgent(t, f)
	keys, err := ParseKeys("echo hello world, this is long{ENTER}")
	if err != nil {
		t.Fatal(err)
	}
	var got []uint16
	done := make(chan struct{})
	go func() { // the DOS program reads keys slowly
		for len(got) < len(keys) {
			time.Sleep(20 * time.Millisecond)
			got = append(got, f.readKeys(3)...)
		}
		close(done)
	}()
	if err := a.SendKeys(keys); err != nil {
		t.Fatal(err)
	}
	<-done
	if len(got) != len(keys) {
		t.Fatalf("got %d keys, want %d", len(got), len(keys))
	}
	for i := range keys {
		if got[i] != keys[i] {
			t.Fatalf("key %d: %04X want %04X", i, got[i], keys[i])
		}
	}
}

func TestParseKeys(t *testing.T) {
	k, err := ParseKeys("dA1!{enter}{F10}{ctrl+c}{alt+x}{{}}\n{alt+1}{ALT+0}")
	if err != nil {
		t.Fatal(err)
	}
	want := []uint16{0x2064, 0x1E41, 0x0231, 0x0221, 0x1C0D, 0x4400, 0x2E03, 0x2D00, 0x1A7B, 0x1B7D, 0x1C0D, 0x7800, 0x8100}
	if len(k) != len(want) {
		t.Fatalf("got %d keys %04X", len(k), k)
	}
	for i := range want {
		if k[i] != want[i] {
			t.Fatalf("key %d: %04X want %04X", i, k[i], want[i])
		}
	}
	for _, bad := range []string{"{NOPE}", "{ENTER", "ő"} {
		if _, err := ParseKeys(bad); err == nil {
			t.Fatalf("%q should fail", bad)
		}
	}
}

func TestDiscoveryAndSelector(t *testing.T) {
	f := newFakeAgent(t)
	targets := []*net.UDPAddr{f.addr()}
	s := &Selector{Port: f.addr().Port, ListenPort: -1, Targets: targets, Wait: 300 * time.Millisecond}
	defer s.Close()
	a, err := s.Get("")
	if err != nil || a.Addr.Port != f.addr().Port {
		t.Fatalf("only agent: %v %v", a, err)
	}
	if _, err := s.Get("fake"); err != nil {
		t.Fatalf("by name: %v", err)
	}
	if _, err := s.Get("OTHER"); err == nil || !strings.Contains(err.Error(), "FAKE") {
		t.Fatalf("unknown name: %v", err)
	}
	s2 := &Selector{Port: 1, ListenPort: -1, Targets: []*net.UDPAddr{{IP: net.IPv4(127, 0, 0, 1), Port: 1}}, Wait: 200 * time.Millisecond}
	if _, err := s2.Get(""); err == nil || !strings.Contains(err.Error(), "no DOS agent") {
		t.Fatalf("nobody: %v", err)
	}
}

func TestMCP(t *testing.T) {
	f := newFakeAgent(t)
	s := &Selector{Port: f.addr().Port, ListenPort: -1, Fixed: f.addr().String(), Wait: 300 * time.Millisecond}
	defer s.Close()
	in := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"dos_screen","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"dos_type","arguments":{"text":"dir{ENTER}","wait_ms":0}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"dos_peek","arguments":{"address":"zzz"}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"nope"}`,
	}, "\n") + "\n"
	var out, logs bytes.Buffer
	if err := serveMCP(s, strings.NewReader(in), &out, &logs); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 6 {
		t.Fatalf("want 6 responses (no reply to the notification), got %d:\n%s", len(lines), out.String())
	}
	var r []map[string]any
	for _, l := range lines {
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatal(err)
		}
		r = append(r, m)
	}
	res := func(i int) map[string]any { return r[i]["result"].(map[string]any) }
	if res(0)["protocolVersion"] != "2024-11-05" {
		t.Fatalf("initialize: %v", r[0])
	}
	if n := len(res(1)["tools"].([]any)); n != len(tools) {
		t.Fatalf("tools/list: %d tools", n)
	}
	text := func(i int) string {
		return res(i)["content"].([]any)[0].(map[string]any)["text"].(string)
	}
	if !strings.Contains(text(2), "C:\\>ver") {
		t.Fatalf("dos_screen: %s", text(2))
	}
	if text(3) != "Typed 4 keys." || len(f.readKeys(10)) != 4 {
		t.Fatalf("dos_type: %s", text(3))
	}
	if res(4)["isError"] != true || !strings.Contains(text(4), "segment:offset") {
		t.Fatalf("dos_peek error: %v", r[4])
	}
	if r[5]["error"].(map[string]any)["code"].(float64) != -32601 {
		t.Fatalf("unknown method: %v", r[5])
	}
}

func TestCLI(t *testing.T) {
	f := newFakeAgent(t)
	var out, errb bytes.Buffer
	code := run([]string{"-agent", f.addr().String(), "screen"}, nil, &out, &errb)
	if code != 0 || !strings.Contains(out.String(), "C:\\>ver") {
		t.Fatalf("screen: %d %s %s", code, out.String(), errb.String())
	}
	out.Reset()
	code = run([]string{"-agent", f.addr().String(), "peek", "0040:0049", "2"}, nil, &out, &errb)
	if code != 0 || !strings.Contains(out.String(), "03 50") {
		t.Fatalf("peek: %d %s", code, out.String())
	}
	if run([]string{"bogus"}, nil, &out, &errb) != 2 {
		t.Fatal("bogus command should give 2")
	}
}

// An agent in call-home mode (behind NAT) is found by its beacons, and the
// requests go back to the address the beacons came from.
func TestCallHome(t *testing.T) {
	f := newFakeAgent(t)
	free, _ := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	port := free.LocalAddr().(*net.UDPAddr).Port
	free.Close()
	s := &Selector{Port: port, Targets: []*net.UDPAddr{{IP: net.IPv4(127, 0, 0, 1), Port: 9}},
		Wait: 600 * time.Millisecond}
	defer s.Close()
	if _, err := s.transport(); err != nil || !s.tr.Listening {
		t.Fatalf("transport should listen on %d: %v", port, err)
	}
	stop := make(chan struct{})
	defer close(stop)
	go func() { // beacons every 100 ms, like EDA.COM every second
		hello := append([]byte{'E', 'D', 1, 0x85, 0, 0, 0, 1, 0, 1, 6, 22, 1, 0, 0, 0, 0, 0, 0, 4}, "NATD"...)
		to := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port}
		for {
			f.conn.WriteToUDP(hello, to)
			select {
			case <-stop:
				return
			case <-time.After(100 * time.Millisecond):
			}
		}
	}()
	found, err := s.Discover()
	if err != nil || len(found) != 1 || found[0].Hello.Name != "NATD" || found[0].Addr.Port != f.addr().Port {
		t.Fatalf("discover: %v %v", found, err)
	}
	a, err := s.Get("natd")
	if err != nil {
		t.Fatal(err)
	}
	sc, err := a.ReadScreen()
	if err != nil || sc.Lines[0] != "C:\\>ver" {
		t.Fatalf("screen through call-home: %v %v", sc.Lines, err)
	}
	// a second host on the same port falls back and says why it cannot see the agent
	s2 := &Selector{Port: port, Targets: []*net.UDPAddr{{IP: net.IPv4(127, 0, 0, 1), Port: 9}}, Wait: 300 * time.Millisecond}
	defer s2.Close()
	if _, err := s2.Get(""); err == nil || !strings.Contains(err.Error(), "used by another edahost") {
		t.Fatalf("second host: %v", err)
	}
}

func TestScanCodes(t *testing.T) {
	c, err := ParseScanCodes("aA{UP}{ALT+F}{CTRL+C}{ENTER}")
	if err != nil {
		t.Fatal(err)
	}
	want := []byte{
		0x1E, 0x9E, // a
		0x2A, 0x1E, 0x9E, 0xAA, // A with shift
		0xE0, 0x48, 0xE0, 0xC8, // grey Up
		0x38, 0x21, 0xA1, 0xB8, // Alt+F
		0x1D, 0x2E, 0xAE, 0x9D, // Ctrl+C
		0x1C, 0x9C, // Enter
	}
	if !bytes.Equal(c, want) {
		t.Fatalf("got % X\nwant % X", c, want)
	}
	if _, err := ParseScanCodes("{F13}"); err == nil {
		t.Fatal("{F13} should fail")
	}
}

func TestTypeMethodAuto(t *testing.T) {
	f := newFakeAgent(t)
	f.kbc, f.drain = true, true
	s := &Selector{Port: f.addr().Port, ListenPort: -1, Fixed: f.addr().String(), Wait: 300 * time.Millisecond}
	defer s.Close()
	text := "echo this is a long line typed{ENTER}{F10}"
	out, err := findTool("dos_type").Run(s, map[string]any{"text": text, "wait_ms": 0.0})
	if err != nil || !strings.Contains(out, "BIOS buffer") || !strings.Contains(out, "1 special key") {
		t.Fatalf("auto with controller: %q %v", out, err)
	}
	wantKeys, _ := ParseKeys("echo this is a long line typed{ENTER}")
	wantScan, _ := ParseScanCodes("{F10}")
	f.mu.Lock()
	gotKeys, gotScan := append([]uint16{}, f.keys...), append([]byte{}, f.scans...)
	f.keys, f.scans = nil, nil
	f.mu.Unlock()
	if len(gotKeys) != len(wantKeys) || !bytes.Equal(gotScan, wantScan) {
		t.Fatalf("auto: text should go to the BIOS buffer, {F10} as scan codes: %d keys, % X", len(gotKeys), gotScan)
	}
	out, err = findTool("dos_type").Run(s, map[string]any{"text": "dir{ENTER}", "wait_ms": 0.0, "method": "keyboard"})
	want, _ := ParseScanCodes("dir{ENTER}")
	f.mu.Lock()
	got := append([]byte{}, f.scans...)
	f.mu.Unlock()
	if err != nil || !bytes.Equal(got, want) || !strings.Contains(out, "scan codes") {
		t.Fatalf("keyboard: %q %v", out, err)
	}
	out, err = findTool("dos_type").Run(s, map[string]any{"text": "x", "wait_ms": 0.0, "method": "bios"})
	if err != nil || out != "Typed 1 keys." {
		t.Fatalf("bios: %q %v", out, err)
	}
	f2 := newFakeAgent(t) // no controller: auto falls back, keyboard says why
	s2 := &Selector{Port: f2.addr().Port, ListenPort: -1, Fixed: f2.addr().String(), Wait: 300 * time.Millisecond}
	defer s2.Close()
	if out, err := findTool("dos_type").Run(s2, map[string]any{"text": "x", "wait_ms": 0.0}); err != nil || out != "Typed 1 keys." {
		t.Fatalf("auto without controller: %q %v", out, err)
	}
	if _, err := findTool("dos_type").Run(s2, map[string]any{"text": "x", "wait_ms": 0.0, "method": "keyboard"}); err == nil ||
		!strings.Contains(err.Error(), "keyboard controller") {
		t.Fatalf("keyboard without controller: %v", err)
	}
}

func cstr(b []byte) string { return string(bytes.SplitN(b, []byte{0}, 2)[0]) }

func (f *fakeAgent) dosErr(code byte) []byte {
	f.status = 5
	return []byte{code}
}

// fileOp behaves like EDA.COM with a tiny DOS file system (called with f.mu held).
func (f *fakeAgent) fileOp(op byte, a []byte) []byte {
	switch op {
	case opList:
		skip := int(binary.LittleEndian.Uint16(a))
		pat := cstr(a[3:])
		dir := pat[:strings.LastIndex(pat, `\`)+1]
		var names []string
		for n := range f.files {
			if strings.HasPrefix(n, dir) && !strings.Contains(n[len(dir):], `\`) {
				names = append(names, n[len(dir):])
			}
		}
		sort.Strings(names)
		out := []byte{0, 0}
		for i := skip; i < len(names) && out[0] < 60; i++ {
			e := make([]byte, 22)
			e[0] = 0x20
			binary.LittleEndian.PutUint32(e[5:], uint32(len(f.files[dir+names[i]])))
			copy(e[9:], names[i])
			out = append(out, e...)
			out[0]++
			if out[0] == 60 && i+1 < len(names) {
				out[1] = 1
			}
		}
		return out
	case opRead:
		off := int(binary.LittleEndian.Uint32(a))
		n := int(binary.LittleEndian.Uint16(a[4:]))
		data, ok := f.files[cstr(a[6:])]
		if !ok {
			return f.dosErr(2)
		}
		end := off + n
		if end > len(data) {
			end = len(data)
		}
		if off > end {
			off = end
		}
		out := binary.LittleEndian.AppendUint32(nil, uint32(off))
		out = binary.LittleEndian.AppendUint32(out, uint32(len(data)))
		out = binary.LittleEndian.AppendUint16(out, uint16(end-off))
		return append(out, data[off:end]...)
	case opWrite:
		off := int(binary.LittleEndian.Uint32(a))
		n := int(binary.LittleEndian.Uint16(a[5:]))
		path := cstr(a[7+n:])
		data, ok := f.files[path]
		if a[4]&1 != 0 {
			data, ok = []byte{}, true
		}
		if !ok {
			return f.dosErr(2)
		}
		for len(data) < off {
			data = append(data, 0)
		}
		data = append(data[:off], append(append([]byte{}, a[7:7+n]...), data[min(off+n, len(data)):]...)...)
		f.files[path] = data
		return binary.LittleEndian.AppendUint16(nil, uint16(n))
	case opDelete:
		p := cstr(a)
		if _, ok := f.files[p]; !ok {
			return f.dosErr(2)
		}
		delete(f.files, p)
		return nil
	default:
		f.dirs[cstr(a)] = true
		return nil
	}
}

func TestDOSText(t *testing.T) {
	b, err := toDOSText("FILES=40\nDEVICE=C:\\DOS\\HIMEM.SYS\n╔═╗ é\n", codePage(437))
	if err != nil {
		t.Fatal(err)
	}
	want := []byte("FILES=40\r\nDEVICE=C:\\DOS\\HIMEM.SYS\r\n\xC9\xCD\xBB \x82\r\n")
	if !bytes.Equal(b, want) {
		t.Fatalf("toDOSText: % X", b)
	}
	back, ok := fromDOSText(append(b, 0x1A), codePage(437))
	if !ok || back != "FILES=40\nDEVICE=C:\\DOS\\HIMEM.SYS\n╔═╗ é\n" {
		t.Fatalf("fromDOSText: %q %v", back, ok)
	}
	if _, err := toDOSText("ő", codePage(437)); err == nil {
		t.Fatal("ő is not in code page 437")
	}
	if _, ok := fromDOSText([]byte{'M', 'Z', 0, 1}, codePage(437)); ok {
		t.Fatal("binary taken as text")
	}
	for _, p := range []string{`CONFIG.SYS`, `\DOS`, `C:DOS`, "C:\\\x01"} {
		if _, err := checkDOSPath(p); err == nil {
			t.Fatalf("%q should be refused", p)
		}
	}
	if p, err := checkDOSPath(`c:\\dos\\\himem.sys`); err != nil || p != `C:\DOS\HIMEM.SYS` {
		t.Fatalf("doubled backslashes: %q %v", p, err)
	}
	if p, err := checkDOSPath(`c:/dos/himem.sys`); err != nil || p != `C:\DOS\HIMEM.SYS` {
		t.Fatalf("path: %q %v", p, err)
	}
}

func TestFileTools(t *testing.T) {
	f := newFakeAgent(t)
	f.files = map[string][]byte{`C:\CONFIG.SYS`: []byte("FILES=20\r\n"), `C:\GAME.EXE`: {'M', 'Z', 0, 0, 1, 2}}
	f.dirs = map[string]bool{}
	BackupDir = t.TempDir()
	defer func() { BackupDir = "" }()
	s := &Selector{Port: f.addr().Port, ListenPort: -1, Fixed: f.addr().String(), Wait: 300 * time.Millisecond}
	defer s.Close()
	run := func(tool string, args map[string]any) string {
		t.Helper()
		out, err := findTool(tool).Run(s, args)
		if err != nil {
			t.Fatalf("%s: %v", tool, err)
		}
		return out
	}
	out := run("dos_list_dir", map[string]any{"path": `C:\`})
	if !strings.Contains(out, "C:\\*.*: 2 entries") || !strings.Contains(out, "CONFIG.SYS           10") {
		t.Fatalf("list:\n%s", out)
	}
	if out := run("dos_read_file", map[string]any{"path": `c:\config.sys`}); !strings.HasSuffix(out, ":\nFILES=20\n") {
		t.Fatalf("read: %q", out)
	}
	if out := run("dos_read_file", map[string]any{"path": `C:\GAME.EXE`}); !strings.Contains(out, "4d 5a 00 00 01 02") {
		t.Fatalf("binary read: %q", out)
	}
	big := strings.Repeat("REM a long line for chunking\n", 300) // > 3 chunks
	out = run("dos_write_file", map[string]any{"path": `C:\CONFIG.SYS`, "content": big})
	if !strings.Contains(out, "checked") || !strings.Contains(out, "old version is saved") {
		t.Fatalf("write: %s", out)
	}
	want, _ := toDOSText(big, codePage(437))
	if !bytes.Equal(f.files[`C:\CONFIG.SYS`], want) {
		t.Fatal("the file on the fake DOS differs")
	}
	saved := out[strings.Index(out, "saved on the PC: ")+len("saved on the PC: "):]
	if old, err := os.ReadFile(saved); err != nil || string(old) != "FILES=20\r\n" {
		t.Fatalf("backup %s: %q %v", saved, old, err)
	}
	f.mu.Lock()
	f.name = "RENAMED" // EDA reloaded with another name: backups follow it
	f.mu.Unlock()
	out = run("dos_write_file", map[string]any{"path": `C:\CONFIG.SYS`, "content": "FILES=30\n"})
	if !strings.Contains(out, string(filepath.Separator)+"RENAMED"+string(filepath.Separator)) {
		t.Fatalf("backup folder does not follow the new name: %s", out)
	}
	out = run("dos_write_file", map[string]any{"path": `C:\NEW.TXT`, "content": ""})
	if strings.Contains(out, "saved") || f.files[`C:\NEW.TXT`] == nil {
		t.Fatalf("new empty file: %s", out)
	}
	local := filepath.Join(t.TempDir(), "game.exe")
	run("dos_copy_from_dos", map[string]any{"path": `C:\GAME.EXE`, "local_path": local})
	if b, _ := os.ReadFile(local); !bytes.Equal(b, []byte{'M', 'Z', 0, 0, 1, 2}) {
		t.Fatal("copy from DOS differs")
	}
	if _, err := findTool("dos_copy_from_dos").Run(s, map[string]any{"path": `C:\GAME.EXE`, "local_path": local}); err == nil {
		t.Fatal("must not overwrite a PC file")
	}
	os.WriteFile(local, bytes.Repeat([]byte{0xAA, 0x55}, 3000), 0o644)
	run("dos_copy_to_dos", map[string]any{"local_path": local, "path": `C:\GAME2.EXE`})
	if !bytes.Equal(f.files[`C:\GAME2.EXE`], bytes.Repeat([]byte{0xAA, 0x55}, 3000)) {
		t.Fatal("copy to DOS differs")
	}
	run("dos_delete_file", map[string]any{"path": `C:\GAME2.EXE`})
	if _, ok := f.files[`C:\GAME2.EXE`]; ok {
		t.Fatal("not deleted")
	}
	if _, err := findTool("dos_read_file").Run(s, map[string]any{"path": `C:\NOPE.TXT`}); err == nil ||
		!strings.Contains(err.Error(), "DOS error 2: file not found") {
		t.Fatalf("missing file: %v", err)
	}
	run("dos_make_dir", map[string]any{"path": `C:\TEST`})
	if !f.dirs[`C:\TEST`] {
		t.Fatal("mkdir")
	}
}

// A machine behind NAT restarts: its beacons now come from a new address,
// and the host follows them instead of talking to the old one forever.
func TestCallHomeAfterRestart(t *testing.T) {
	free, _ := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	port := free.LocalAddr().(*net.UDPAddr).Port
	free.Close()
	s := &Selector{Port: port, Targets: []*net.UDPAddr{{IP: net.IPv4(127, 0, 0, 1), Port: 9}},
		Wait: 600 * time.Millisecond}
	defer s.Close()
	s.transport()
	beat := func(f *fakeAgent, stop chan struct{}) {
		hello := append([]byte{'E', 'D', 1, 0x85, 0, 0, 0, 1, 0, 1, 6, 22, 1, 0, 0, 0, 0, 0, 0, 4}, "NATD"...)
		to := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port}
		for {
			f.conn.WriteToUDP(hello, to)
			select {
			case <-stop:
				return
			case <-time.After(100 * time.Millisecond):
			}
		}
	}
	f1 := newFakeAgent(t)
	stop1 := make(chan struct{})
	go beat(f1, stop1)
	a, err := s.Get("")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Hello(); err != nil {
		t.Fatal(err)
	}
	close(stop1) // "restart": the old address goes silent
	f1.conn.Close()
	f2 := newFakeAgent(t)
	stop2 := make(chan struct{})
	defer close(stop2)
	go beat(f2, stop2)
	time.Sleep(300 * time.Millisecond)
	a.Timeout = 50 * time.Millisecond
	a.Retries = 2
	if _, err := a.Hello(); err != nil {
		t.Fatalf("after restart: %v", err)
	}
	if a.Addr.Port != f2.addr().Port {
		t.Fatalf("still at %v, new agent at %v", a.Addr, f2.addr())
	}
}

func TestReboot(t *testing.T) {
	f := newFakeAgent(t)
	f.files = map[string][]byte{}
	s := &Selector{Port: f.addr().Port, ListenPort: -1, Fixed: f.addr().String(), Wait: 300 * time.Millisecond}
	defer s.Close()
	out, err := findTool("dos_reboot").Run(s, map[string]any{"wait_s": 10.0})
	if err != nil || f.reboots != 1 || !strings.Contains(out, "agent was back after 5 seconds") {
		t.Fatalf("reboot: %q %v (%d)", out, err, f.reboots)
	}
}

func TestChat(t *testing.T) {
	f := newFakeAgent(t)
	s := &Selector{Port: f.addr().Port, ListenPort: -1, Fixed: f.addr().String(), Wait: 300 * time.Millisecond}
	defer s.Close()
	if out, _ := findTool("dos_wait_message").Run(s, map[string]any{"timeout_s": 1.0}); out != "No message yet." {
		t.Fatalf("empty: %q", out)
	}
	go func() {
		time.Sleep(300 * time.Millisecond)
		f.mu.Lock()
		f.msgID, f.msg = 1, "Hello Claude"
		f.mu.Unlock()
	}()
	out, err := findTool("dos_wait_message").Run(s, map[string]any{"timeout_s": 5.0})
	if err != nil || !strings.HasSuffix(out, ": Hello Claude") {
		t.Fatalf("message: %q %v", out, err)
	}
	if out, _ := findTool("dos_wait_message").Run(s, map[string]any{"timeout_s": 1.0}); out != "No message yet." {
		t.Fatalf("same message twice: %q", out)
	}
	if _, err := findTool("dos_reply").Run(s, map[string]any{"text": "Szia! Előbb megnézem.\n╔═╗"}); err != nil {
		t.Fatal(err)
	}
	if f.answer != "Szia! El\x94bb megn\x82zem.\n\xC9\xCD\xBB" {
		t.Fatalf("answer bytes: %q", f.answer)
	}
}

func TestCodePage852(t *testing.T) {
	cp := codePage(852)
	b, err := toDOSText("Árvíztűrő tükörfúrógép ╔═╗\n", cp)
	if err != nil {
		t.Fatal(err)
	}
	want := []byte("\xB5rv\xA1zt\xFBr\x8B t\x81k\x94rf\xA3r\xA2g\x82p \xC9\xCD\xBB\r\n")
	if !bytes.Equal(b, want) {
		t.Fatalf("toDOSText 852: % X", b)
	}
	back, ok := fromDOSText(b, cp)
	if !ok || back != "Árvíztűrő tükörfúrógép ╔═╗\n" {
		t.Fatalf("fromDOSText 852: %q", back)
	}
	if codePage(1234).Number != 437 || codePage(850).Rune(0x9B) != 'ø' {
		t.Fatal("fallback or 850 table wrong")
	}
	if l := textLines([]byte{0x8B, 7, 0xFB, 7}, 2, 1, cp); l[0] != "őű" {
		t.Fatalf("screen 852: %q", l[0])
	}
	if c, _ := chatText("Úgy működik.", cp); string(c) != "\xE9gy m\xFBk\x94dik." {
		t.Fatalf("chat 852: % X", c)
	}
	if c, _ := chatText("Úgy működik. – „ok”", codePage(437)); string(c) != "Ugy m\x81k\x94dik. - \"ok\"" {
		t.Fatalf("chat 437: %q", c)
	}
}

func TestHelloCodePage(t *testing.T) {
	f := newFakeAgent(t)
	f.cp, f.keyb = 852, true
	s := &Selector{Port: f.addr().Port, ListenPort: -1, Fixed: f.addr().String(), Wait: 300 * time.Millisecond}
	defer s.Close()
	a, err := s.Get("")
	if err != nil {
		t.Fatal(err)
	}
	h, err := a.Hello()
	if err != nil || h.CodePage != 852 || !strings.Contains(h.String(), "code page 852") || !strings.Contains(h.String(), "KEYB") {
		t.Fatalf("hello: %+v %v", h, err)
	}
	if a.CP().Number != 852 {
		t.Fatal("agent code page not taken from HELLO")
	}
	f2 := newFakeAgent(t) // an older agent says nothing: 437
	s2 := &Selector{Port: f2.addr().Port, ListenPort: -1, Fixed: f2.addr().String(), Wait: 300 * time.Millisecond}
	defer s2.Close()
	a2, _ := s2.Get("")
	if a2.CP().Number != 437 {
		t.Fatal("old agent: want 437")
	}
}

func TestSplitForKeyb(t *testing.T) {
	got := splitForKeyb("edit z.txt{ENTER}{ALT+F}{DOWN}x{{y}}{ESC}")
	want := []typingPart{{true, "edit z.txt{ENTER}"}, {false, "{ALT+F}{DOWN}"}, {true, "x{{y}}{ESC}"}}
	if len(got) != len(want) {
		t.Fatalf("parts: %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("part %d: %+v", i, got[i])
		}
	}
}

func TestTypeWithKeyb(t *testing.T) {
	f := newFakeAgent(t)
	f.kbc, f.keyb, f.cp = true, true, 852
	s := &Selector{Port: f.addr().Port, ListenPort: -1, Fixed: f.addr().String(), Wait: 300 * time.Millisecond}
	defer s.Close()
	out, err := findTool("dos_type").Run(s, map[string]any{"text": "zó{F10}", "wait_ms": 0.0})
	if err != nil || !strings.Contains(out, "BIOS buffer") {
		t.Fatalf("keyb typing: %q %v", out, err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.keys) != 2 || f.keys[0] != uint16(scanOf['z'])<<8|'z' || f.keys[1] != 0xA2 {
		t.Fatalf("BIOS keys: % X", f.keys)
	}
	want, _ := ParseScanCodes("{F10}")
	if !bytes.Equal(f.scans, want) {
		t.Fatalf("scan codes: % X", f.scans)
	}
}

func TestMCPProgress(t *testing.T) {
	f := newFakeAgent(t)
	s := &Selector{Port: f.addr().Port, ListenPort: -1, Fixed: f.addr().String(), Wait: 300 * time.Millisecond}
	defer s.Close()
	old := progressEvery
	progressEvery = 200 * time.Millisecond
	defer func() { progressEvery = old }()
	in := `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"dos_wait_message",` +
		`"arguments":{"timeout_s":1},"_meta":{"progressToken":"tok"}}}` + "\n" +
		`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"dos_wait_message","arguments":{"timeout_s":1}}}` + "\n"
	var out, logs bytes.Buffer
	if err := serveMCP(s, strings.NewReader(in), &out, &logs); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	progress, results := 0, 0
	for _, l := range lines {
		switch {
		case strings.Contains(l, `"notifications/progress"`) && strings.Contains(l, `"tok"`):
			progress++
		case strings.Contains(l, "No message yet"):
			results++
		}
	}
	if progress < 2 || results != 2 || len(lines) != progress+2 {
		t.Fatalf("progress %d, results %d:\n%s", progress, results, out.String())
	}
	if !strings.Contains(lines[len(lines)-1], `"id":8`) {
		t.Fatal("no progress expected without a token")
	}
}

func TestListSingleFile(t *testing.T) {
	f := newFakeAgent(t)
	f.files = map[string][]byte{`C:\DOS\EMM386.EXE`: make([]byte, 100)}
	f.dirs = map[string]bool{`C:\DOS`: true}
	s := &Selector{Port: f.addr().Port, ListenPort: -1, Fixed: f.addr().String(), Wait: 300 * time.Millisecond}
	defer s.Close()
	out, err := findTool("dos_list_dir").Run(s, map[string]any{"path": `C:\DOS\EMM386.EXE`})
	if err != nil || !strings.Contains(out, "EMM386.EXE") {
		t.Fatalf("single file: %q %v", out, err)
	}
}

// fakeShell lets the fake agent act like COMMAND.COM: keys typed into the
// BIOS buffer are echoed after the prompt; Enter prints the output of shell
// and a new prompt.
func (f *fakeAgent) startShell(t *testing.T, prompt string, shell func(cmd string) []string) {
	f.drain = true
	row := 0
	line := ""
	f.text(row, prompt)
	f.setCursor(row, len(prompt))
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	go func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(20 * time.Millisecond):
			}
			f.mu.Lock()
			keys := f.keys
			f.keys = nil
			for _, k := range keys {
				c := byte(k)
				if c != 13 {
					line += string(rune(c))
					f.textLocked(row, prompt+line)
					f.setCursorLocked(row, len(prompt)+len(line))
					continue
				}
				out := shell(line)
				line = ""
				for _, o := range out {
					row++
					f.textLocked(row, o)
				}
				row++
				f.textLocked(row, prompt)
				f.setCursorLocked(row, len(prompt))
			}
			f.mu.Unlock()
		}
	}()
}

func (f *fakeAgent) setCursor(row, col int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.setCursorLocked(row, col)
}

func (f *fakeAgent) setCursorLocked(row, col int) { f.mem[0x450], f.mem[0x451] = byte(col), byte(row) }

func (f *fakeAgent) textLocked(row int, s string) {
	for i := 0; i < 80; i++ {
		o := 0xB8000 + (row*80+i)*2
		f.mem[o], f.mem[o+1] = ' ', 7
	}
	for i, r := range []byte(s) {
		o := 0xB8000 + (row*80+i)*2
		f.mem[o] = r
	}
}

func TestDosRun(t *testing.T) {
	f := newFakeAgent(t)
	f.kbc = true
	for i := 0; i < 25; i++ {
		f.textLocked(i, "")
	}
	f.startShell(t, `C:\>`, func(cmd string) []string {
		if cmd == "ver" {
			return []string{"", "MS-DOS Version 6.22", ""}
		}
		return []string{"Bad command or file name"}
	})
	s := &Selector{Port: f.addr().Port, ListenPort: -1, Fixed: f.addr().String(), Wait: 300 * time.Millisecond}
	defer s.Close()
	out, err := findTool("dos_run").Run(s, map[string]any{"command": "ver", "timeout_s": 5.0})
	if err != nil || out != "MS-DOS Version 6.22" {
		t.Fatalf("dos_run ver: %q %v", out, err)
	}
	out, err = findTool("dos_run").Run(s, map[string]any{"command": "xyz", "timeout_s": 5.0})
	if err != nil || out != "Bad command or file name" {
		t.Fatalf("dos_run xyz: %q %v", out, err)
	}
	f.mu.Lock()
	f.textLocked(10, "  Easy DOS Agent - chat with the AI  ")
	f.mu.Unlock()
	if _, err := findTool("dos_run").Run(s, map[string]any{"command": "ver"}); err == nil ||
		!strings.Contains(err.Error(), "chat window") {
		t.Fatalf("chat window open: want an error, got %v", err)
	}
}

// vgaState builds a VGA 0 reply: BIOS mode, registers for the given mode and
// a palette where DAC entry i is (i, 63-i, i/2) & 63.
func vgaState(mode byte) []byte {
	seq := []byte{3, 1, 0x0F, 0, 6}
	gc := []byte{0, 0, 0, 0, 0, 0, 5, 0x0F, 0xFF}
	crtc := make([]byte, 25)
	atc := make([]byte, 21)
	for i := 0; i < 16; i++ {
		atc[i] = byte(i)
	}
	atc[0x10], atc[0x12] = 1, 0x0F
	switch mode {
	case 0x12: // 640x480x16
		// 479 = 1DFh: low 8 bits in 12h, bit 8 in CRTC 7 bit 1
		crtc[1], crtc[0x12], crtc[7], crtc[9], crtc[0x13], crtc[0x17] = 0x4F, 0xDF, 0x3E, 0x40, 0x28, 0xE3
	case 0x13: // 320x200x256 chain 4
		seq[4] = 0x0E
		gc[5] = 0x40
		crtc[1], crtc[0x12], crtc[7], crtc[9], crtc[0x13], crtc[0x14], crtc[0x17] = 0x4F, 0x8F, 0x1F, 0x41, 0x28, 0x40, 0xA3
		atc[0x10] = 0x41
	case 0x58: // "mode X" 320x240: unchained
		seq[4] = 0x06
		gc[5] = 0x40
		crtc[1], crtc[0x12], crtc[7], crtc[9], crtc[0x13], crtc[0x17] = 0x4F, 0xDF, 0x3E, 0x41, 0x28, 0xE3
		crtc[7] &^= 0x40
		atc[0x10] = 0x41
	case 4:
		atc[0], atc[1], atc[2], atc[3] = 0, 3, 5, 7
	case 0x5F: // Cirrus/Paradise 640x480x256, banked
		seq[4] = 0x0E
		gc[5] = 0x40
		crtc[1], crtc[0x12], crtc[7], crtc[9], crtc[0x13], crtc[0x14], crtc[0x17] = 0x4F, 0xDF, 0x3E, 0x40, 0x50, 0x40, 0xE3
		atc[0x10] = 0x41
	}
	d := []byte{mode, 0x63}
	d = append(d, seq...)
	d = append(d, gc...)
	d = append(d, crtc...)
	d = append(d, atc...)
	for i := 0; i < 256; i++ {
		d = append(d, byte(i)&63, byte(63-i)&63, byte(i/2)&63)
	}
	return append(d, 0, 0, 0) // GC 9-0Bh
}

func dacRGB(i int) color.RGBA {
	c := func(v int) uint8 { v &= 63; return uint8(v<<2 | v>>4) }
	return color.RGBA{c(i), c(63 - i), c(i / 2), 255}
}

func TestScreenshot(t *testing.T) {
	f := newFakeAgent(t)
	for p := 0; p < 4; p++ {
		f.planes[p] = make([]byte, 65536)
	}
	s := &Selector{Port: f.addr().Port, ListenPort: -1, Fixed: f.addr().String(), Wait: 300 * time.Millisecond}
	defer s.Close()
	a, err := s.Get("")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := a.Screenshot(); err == nil {
		t.Fatal("old agent without VGA: want an error")
	}

	// 640x480x16: pixel (9,1) colour 0b1010 = 10 -> attribute 10 -> DAC 10
	f.mu.Lock()
	f.vga = vgaState(0x12)
	f.planes[1][80+1] = 0x40 // x=9 -> byte 1, bit 6
	f.planes[3][80+1] = 0x40
	f.mu.Unlock()
	img, what, err := a.Screenshot()
	if err != nil || img.Bounds().Dx() != 640 || img.Bounds().Dy() != 480 {
		t.Fatalf("mode 12h: %v %v %v", img.Bounds(), what, err)
	}
	if img.RGBAAt(9, 1) != dacRGB(10) || img.RGBAAt(8, 1) != dacRGB(0) {
		t.Fatalf("mode 12h pixel: %v", img.RGBAAt(9, 1))
	}

	// 320x200x256 chain 4: linear, pixel (5,2) = 200
	f.mu.Lock()
	f.vga = vgaState(0x13)
	f.mem[0xA0000+2*320+5] = 200
	f.mu.Unlock()
	img, _, err = a.Screenshot()
	if err != nil || img.Bounds().Dx() != 320 || img.Bounds().Dy() != 200 || img.RGBAAt(5, 2) != dacRGB(200) {
		t.Fatalf("mode 13h: %v %v", img.Bounds(), err)
	}

	// mode X 320x240: pixel (6,3) is plane 2, byte 3*80+1
	f.mu.Lock()
	f.vga = vgaState(0x58)
	f.planes[2][3*80+1] = 77
	f.mu.Unlock()
	img, _, err = a.Screenshot()
	if err != nil || img.Bounds().Dy() != 240 || img.RGBAAt(6, 3) != dacRGB(77) {
		t.Fatalf("mode X: %v %v", img.Bounds(), err)
	}

	// CGA 320x200x4: odd line 1 at 2000h, pixel (1,1) = 2 -> attribute 5
	f.mu.Lock()
	f.vga = vgaState(4)
	f.mem[0xB8000+0x2000] = 0x20 // pixels 0..3 = 00 10 00 00
	f.mu.Unlock()
	img, _, err = a.Screenshot()
	if err != nil || img.Bounds().Dx() != 320 || img.RGBAAt(1, 1) != dacRGB(5) {
		t.Fatalf("CGA: %v %v", img.Bounds(), err)
	}

	// SVGA 640x480x256: 300 KB through 64 KB banks; pixel (7,400) is at 256007
	f.mu.Lock()
	f.vga = vgaState(0x5F)
	f.svga = make([]byte, 320*1024)
	f.svga[400*640+7] = 123
	f.mu.Unlock()
	img, what, err = a.Screenshot()
	if err != nil || img.Bounds().Dx() != 640 || img.Bounds().Dy() != 480 || img.RGBAAt(7, 400) != dacRGB(123) {
		t.Fatalf("SVGA 5Fh: %v %q %v", img.Bounds(), what, err)
	}

	// text mode: refused, and the MCP tool returns an image
	f.mu.Lock()
	f.vga = vgaState(3)
	f.mu.Unlock()
	if _, _, err := a.Screenshot(); err == nil {
		t.Fatal("text mode: want an error")
	}
	f.mu.Lock()
	f.vga = vgaState(0x13)
	f.mu.Unlock()
	old := os.Getenv("XDG_CONFIG_HOME")
	os.Setenv("XDG_CONFIG_HOME", t.TempDir())
	defer os.Setenv("XDG_CONFIG_HOME", old)
	pic, text, err := findTool("dos_screenshot").Image(s, map[string]any{})
	if err != nil || !bytes.HasPrefix(pic, []byte("\x89PNG")) || !strings.Contains(text, "320x200") ||
		!strings.Contains(text, "saved as") {
		t.Fatalf("tool: %q %v", text, err)
	}
	cfg, _ := png.DecodeConfig(bytes.NewReader(pic))
	if cfg.Width != 640 || cfg.Height != 400 {
		t.Fatalf("default scale 2: %dx%d", cfg.Width, cfg.Height)
	}
}

func TestMouse(t *testing.T) {
	f := newFakeAgent(t)
	f.kbc = true
	f.mouse = &fakeMouse{driver: true, x: 320, y: 100, maxX: 639, maxY: 199}
	s := &Selector{Port: f.addr().Port, ListenPort: -1, Fixed: f.addr().String(), Wait: 300 * time.Millisecond}
	tool := findTool("dos_mouse")
	out, err := tool.Run(s, map[string]any{"action": "move", "x": 37.0, "y": 180.0})
	if err != nil || f.mouse.x != 37 || f.mouse.y != 180 {
		t.Fatalf("move: %v %q at %d,%d", err, out, f.mouse.x, f.mouse.y)
	}
	out, err = tool.Run(s, map[string]any{"action": "click", "x": 600.0, "y": 5.0, "button": "right"})
	if err != nil || f.mouse.x != 600 || f.mouse.y != 5 || f.mouse.downs != 1 || f.mouse.ups != 1 || f.mouse.btn != 0 {
		t.Fatalf("click: %v %q %+v", err, out, *f.mouse)
	}
	out, err = tool.Run(s, map[string]any{"action": "drag", "x": 100.0, "y": 100.0})
	if err != nil || f.mouse.x != 100 || f.mouse.y != 100 || f.mouse.downs != 2 || f.mouse.btn != 0 {
		t.Fatalf("drag: %v %q %+v", err, out, *f.mouse)
	}
	out, err = tool.Run(s, map[string]any{"action": "move", "x": 900.0, "y": 100.0})
	if err != nil || !strings.Contains(out, "could not reach") || f.mouse.x != 639 {
		t.Fatalf("edge: %v %q %+v", err, out, *f.mouse)
	}
	f.mouse.driver = false
	if _, err = tool.Run(s, map[string]any{"action": "move", "x": 1.0, "y": 1.0}); err == nil {
		t.Fatal("move without a driver should fail")
	}
	x := f.mouse.x
	if _, err = tool.Run(s, map[string]any{"action": "move_by", "dx": -10.0, "dy": 0.0}); err != nil || f.mouse.x != x-10 {
		t.Fatalf("move_by: %v at %d", err, f.mouse.x)
	}
	f.mouse.driver = true
	out, err = tool.Run(s, map[string]any{"action": "click", "x": 200.0, "y": 50.0, "pointer": "game"})
	if err != nil || f.mouse.x != 200 || f.mouse.downs != 3 {
		t.Fatalf("game click: %v %q %+v", err, out, *f.mouse)
	}
	got := mousePackets(50, -3, btnLeft)
	want := []byte{0x09, 40, 3, 0x09, 10, 0}
	if string(got) != string(want) {
		t.Fatalf("packets % x, want % x", got, want)
	}
}

func TestParseTarget(t *testing.T) {
	sc, _, err := parseTarget("COM3:19200:7E1:rtscts")
	if err != nil || sc.Device != "COM3" || sc.Baud != 19200 || sc.DataBits != 7 || sc.Parity != 'E' || sc.StopBits != 1 || !sc.RTSCTS {
		t.Fatalf("%+v %v", sc, err)
	}
	sc, _, err = parseTarget("/dev/ttyUSB0")
	if err != nil || sc.Baud != 9600 || sc.Parity != 'N' {
		t.Fatalf("%+v %v", sc, err)
	}
	_, addr, err := parseTarget("tcp:127.0.0.1:2323")
	if err != nil || addr != "127.0.0.1:2323" {
		t.Fatalf("%q %v", addr, err)
	}
	if _, _, err := parseTarget("COM3:fast"); err == nil {
		t.Fatal("bad setting accepted")
	}
}

func TestCleaner(t *testing.T) {
	var c cleaner
	got := string(c.feed([]byte("\xc8\xe9\r\n\x1b[2Jok\x0cX\rY\n\rZ\x07ab\x08c")))
	want := "Hi\nok\n[clear screen]\nX\nY\nZ[bell]ac"
	if got != want {
		t.Fatalf("%q, want %q", got, want)
	}
}

// fakeConsole: a telnet server with a monitor-like prompt.
func fakeConsole(t *testing.T) string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		// telnet negotiation, then a banner with bit 7 set
		conn.Write([]byte{255, 251, 1, 255, 253, 24})
		conn.Write([]byte("\xd2\xc5\xc1\xc4\xd9\r\n> "))
		buf := make([]byte, 256)
		line := ""
		for {
			n, err := conn.Read(buf)
			if err != nil {
				return
			}
			for _, b := range buf[:n] {
				switch {
				case b == 255:
					continue
				case b == '\r':
					conn.Write([]byte("\r\n"))
					switch line {
					case "slow":
						time.Sleep(300 * time.Millisecond)
						conn.Write([]byte("part 1\r\n"))
						time.Sleep(300 * time.Millisecond)
						conn.Write([]byte("part 2\r\n> "))
					default:
						conn.Write([]byte("you said " + line + "\r\n> "))
					}
					line = ""
				case b == 3:
					conn.Write([]byte("^C\r\n> "))
				case b >= 32 && b < 127:
					line += string(b)
					conn.Write([]byte{b}) // echo
				}
			}
		}
	}()
	return l.Addr().String()
}

func TestTerm(t *testing.T) {
	addr := fakeConsole(t)
	s := &Selector{}
	call := func(name string, args map[string]any) string {
		t.Helper()
		out, err := findTool(name).Run(s, args)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return out
	}
	out := call("term_open", map[string]any{"target": "tcp:" + addr, "name": "fake", "wait_ms": 300.0})
	if !strings.Contains(out, "READY") {
		t.Fatalf("open: %q", out)
	}
	out = call("term_send", map[string]any{"text": "hello\n", "wait_for": "> "})
	if !strings.Contains(out, "you said hello") || strings.Contains(out, "\xff") {
		t.Fatalf("send: %q", out)
	}
	out = call("term_send", map[string]any{"text": "slow{ENTER}", "wait_for": `part 2\s*\n>`, "regex": true})
	if !strings.Contains(out, "part 1") || !strings.Contains(out, "part 2") {
		t.Fatalf("slow: %q", out)
	}
	out = call("term_send", map[string]any{"text": "{CTRL+C}", "idle_ms": 300.0})
	if !strings.Contains(out, "^C") {
		t.Fatalf("ctrl-c: %q", out)
	}
	out = call("term_read", map[string]any{})
	if out != "nothing new" {
		t.Fatalf("read: %q", out)
	}
	out = call("term_screen", map[string]any{"lines": 3.0})
	if !strings.Contains(out, "^C") {
		t.Fatalf("screen: %q", out)
	}
	out = call("term_send", map[string]any{"text": "x{ENTER}", "wait_for": "never", "timeout_s": 1.0})
	if !strings.Contains(out, "did not appear") {
		t.Fatalf("timeout: %q", out)
	}
	if _, err := findTool("term_send").Run(s, map[string]any{"text": "{NOPE}"}); err == nil {
		t.Fatal("unknown key accepted")
	}
	call("term_close", map[string]any{})
	if out := call("term_list", map[string]any{}); !strings.Contains(out, "no consoles") {
		t.Fatalf("list: %q", out)
	}
}

func TestTermSendFile(t *testing.T) {
	addr := fakeConsole(t)
	s := &Selector{}
	if _, err := findTool("term_open").Run(s, map[string]any{"target": "tcp:" + addr, "name": "file", "wait_ms": 300.0}); err != nil {
		t.Fatal(err)
	}
	defer findTool("term_close").Run(s, map[string]any{"console": "file"})
	f := filepath.Join(t.TempDir(), "lines.txt")
	os.WriteFile(f, []byte("one\r\ntwo\r\nthree\r\n"), 0o644)
	out, err := findTool("term_send_file").Run(s, map[string]any{"console": "file", "local_path": f, "line_wait_for": "> "})
	if err != nil || !strings.Contains(out, "3 lines") {
		t.Fatalf("%q %v", out, err)
	}
	for i := 0; i < 50; i++ {
		l, _ := findTool("term_list").Run(s, nil)
		if strings.Contains(l, "done lines.txt: 3 lines") {
			scr, _ := findTool("term_screen").Run(s, map[string]any{"console": "file"})
			if !strings.Contains(scr, "you said one") || !strings.Contains(scr, "you said three") {
				t.Fatalf("screen %q", scr)
			}
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	l, _ := findTool("term_list").Run(s, nil)
	t.Fatalf("not done: %q", l)
}

// fakeSlipLine: the far end of a serial cable with EtherSLIP and an agent on it.
func fakeSlipLine(t *testing.T, f *fakeAgent, dosIP net.IP) string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		var dec slipDecoder
		buf := make([]byte, 4096)
		for {
			n, err := conn.Read(buf)
			if err != nil {
				return
			}
			dec.feed(buf[:n], func(fr []byte) {
				src, dport, p, ok := parseUDP(fr)
				if !ok || dport != 6510 || len(p) < 6 || p[0] != 'E' || p[1] != 'D' {
					return
				}
				if !net.IP(fr[16:20]).Equal(dosIP) {
					return // EDA takes only packets for its own address
				}
				op, args := p[3], p[6:]
				out := append([]byte{'E', 'D', 1, op | 0x80, p[4], p[5], 0}, f.handle(op, args)...)
				if f.status != 0 {
					out[6] = f.status
					out = out[:7]
					f.status = 0
				}
				conn.Write(slipEncode(udpPacket(1, dosIP, src.IP, 6510, src.Port, out)))
			})
		}
	}()
	return l.Addr().String()
}

func TestSlip(t *testing.T) {
	f := newFakeAgent(t)
	f.name = "LAPTOP286"
	addr := fakeSlipLine(t, f, net.IPv4(10, 9, 0, 2))
	s := &Selector{Port: 6510, ListenPort: -1, Wait: 600 * time.Millisecond}
	defer s.Close()
	out, err := findTool("dos_slip_open").Run(s, map[string]any{"target": "tcp:" + addr, "host_ip": "10.9.0.1/24", "dos_ip": "10.9.0.2"})
	if err != nil || !strings.Contains(out, "LAPTOP286") {
		t.Fatalf("open: %q %v", out, err)
	}
	found, err := s.Discover()
	if err != nil || len(found) != 1 || found[0].Hello.Name != "LAPTOP286" {
		t.Fatalf("discover: %v %v", found, err)
	}
	out, err = findTool("dos_screen").Run(s, map[string]any{})
	if err != nil || !strings.Contains(out, "C:\\>ver") {
		t.Fatalf("screen: %q %v", out, err)
	}
	if _, err := findTool("dos_slip_open").Run(s, map[string]any{"target": "tcp:" + addr}); err == nil {
		t.Fatal("same target opened twice")
	}
	out, err = findTool("dos_slip_close").Run(s, map[string]any{})
	if err != nil || !strings.Contains(out, "closed") {
		t.Fatalf("close: %q %v", out, err)
	}
}

func TestSlipFraming(t *testing.T) {
	p := []byte{1, slipEnd, 2, slipEsc, 3}
	var got [][]byte
	var d slipDecoder
	enc := slipEncode(p)
	d.feed(enc[:3], func(b []byte) { got = append(got, append([]byte(nil), b...)) })
	d.feed(enc[3:], func(b []byte) { got = append(got, append([]byte(nil), b...)) })
	if len(got) != 1 || string(got[0]) != string(p) {
		t.Fatalf("% x -> %v", enc, got)
	}
	pkt := udpPacket(7, net.IPv4(1, 2, 3, 4), net.IPv4(5, 6, 7, 8), 1000, 6510, []byte("hi"))
	if ipChecksum(pkt[:20]) != 0 {
		t.Fatal("IP checksum")
	}
	src, dport, payload, ok := parseUDP(pkt)
	if !ok || src.String() != "1.2.3.4:1000" || dport != 6510 || string(payload) != "hi" {
		t.Fatalf("%v %d %q %v", src, dport, payload, ok)
	}
}

// snapOf builds the XMS copy the agent makes on PrtSc.
func snapOf(kb int, mode, kind byte, n int, mem []byte) []byte {
	b := make([]byte, kb*1024)
	copy(b, "EDSH")
	b[4], b[5], b[6] = kind, byte(n), 1
	binary.LittleEndian.PutUint32(b[8:], 852065) // 13:00:00
	seg := uint16(0xA000)
	if kind == 0 {
		seg = 0xB800
	}
	binary.LittleEndian.PutUint16(b[12:], seg)
	b[16] = mode                              // 40:49
	binary.LittleEndian.PutUint16(b[17:], 80) // 40:4A columns
	b[16+0x50-0x49], b[16+0x51-0x49] = 4, 1   // cursor of page 0
	binary.LittleEndian.PutUint16(b[16+0x63-0x49:], 0x3D4)
	b[46] = 24
	copy(b[64:], vgaState(mode))
	copy(b[1024:], mem)
	return b
}

func TestSnapshot(t *testing.T) {
	f := newFakeAgent(t)
	s := &Selector{Port: f.addr().Port, ListenPort: -1, Fixed: f.addr().String(), Wait: 300 * time.Millisecond}
	defer s.Close()
	old := os.Getenv("XDG_CONFIG_HOME")
	os.Setenv("XDG_CONFIG_HOME", t.TempDir())
	defer os.Setenv("XDG_CONFIG_HOME", old)
	tool := findTool("dos_screenshot")
	saved := map[string]any{"saved": true}
	if _, _, err := tool.Image(s, saved); err == nil || !strings.Contains(err.Error(), "/SHOT") {
		t.Fatalf("off: %v", err)
	}
	f.mu.Lock()
	f.snap = make([]byte, 640*1024)
	f.mu.Unlock()
	if _, _, err := tool.Image(s, saved); err == nil || !strings.Contains(err.Error(), "PrtSc") {
		t.Fatalf("no picture yet: %v", err)
	}
	// mode 13h: one window
	mem := make([]byte, 65536)
	mem[2*320+5] = 200
	f.mu.Lock()
	f.snap, f.snapN = snapOf(640, 0x13, 2, 1, mem), 1
	f.mu.Unlock()
	pic, text, err := tool.Image(s, map[string]any{"saved": true, "scale": 1.0})
	if err != nil || !strings.Contains(text, "Picture 1 taken with PrtSc at 13:0") || !strings.Contains(text, "320x200") {
		t.Fatalf("13h: %q %v", text, err)
	}
	img, _ := png.Decode(bytes.NewReader(pic))
	if c := color.RGBAModel.Convert(img.At(5, 2)).(color.RGBA); c != dacRGB(200) {
		t.Fatalf("13h pixel %v", c)
	}
	// SVGA 640x480: windows bank by bank
	mem = make([]byte, 6*65536)
	mem[400*640+7] = 123
	f.mu.Lock()
	f.snap = snapOf(640, 0x5F, 2, 6, mem)
	f.mu.Unlock()
	a, _ := s.Get("")
	snap, err := a.loadSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	im, what, err := shotFrom(snap)
	if err != nil || im.Bounds().Dx() != 640 || im.RGBAAt(7, 400) != dacRGB(123) {
		t.Fatalf("SVGA: %q %v", what, err)
	}
	// too few windows kept
	f.mu.Lock()
	f.snap = snapOf(320, 0x5F, 2, 4, mem)
	f.mu.Unlock()
	if _, _, err := tool.Image(s, saved); err == nil || !strings.Contains(err.Error(), "/SHOT:kb") {
		t.Fatalf("small: %v", err)
	}
	// planar 12h
	mem = make([]byte, 4*65536)
	mem[1*65536+80+1] = 0x40
	mem[3*65536+80+1] = 0x40
	f.mu.Lock()
	f.snap = snapOf(640, 0x12, 1, 4, mem)
	f.mu.Unlock()
	snap, _ = a.loadSnapshot()
	im, _, err = shotFrom(snap)
	if err != nil || im.RGBAAt(9, 1) != dacRGB(10) {
		t.Fatalf("12h: %v", err)
	}
	// text: comes back as text
	mem = make([]byte, 0x8000)
	for i := range mem {
		mem[i] = ' '
		if i%2 == 1 {
			mem[i] = 7
		}
	}
	for i, c := range "C:\\>DIR" {
		mem[160+i*2] = byte(c)
	}
	f.mu.Lock()
	f.snap = snapOf(640, 3, 0, 0, mem)
	f.mu.Unlock()
	pic, text, err = tool.Image(s, saved)
	if err != nil || pic != nil || !strings.Contains(text, "a text screen") || !strings.Contains(text, "\nC:\\>DIR\n") ||
		!strings.Contains(text, "cursor at row 2 column 5") {
		t.Fatalf("text: %v %q", err, text)
	}
}

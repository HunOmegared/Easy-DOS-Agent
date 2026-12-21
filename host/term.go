// Easy DOS Agent host - the terminal agent: an AI uses a machine through its
// serial console (or a telnet port, e.g. of an emulator), as a person at the
// terminal would. Nothing has to run on the machine itself, so it works with
// any computer that has a console: a DOS PC with CTTY COM1, a minicomputer
// such as the Centurion, an old Unix box.
//
// Copyright (C) 2026 Daniel Szentmiklosi. GPLv3, see LICENSE.

package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// serialPort is a serial line opened by openSerial (serial_*.go).
type serialPort interface {
	io.ReadWriteCloser
	Break() error
}

// SerialConfig: COM3:9600:8N1 and friends.
type SerialConfig struct {
	Device   string
	Baud     int
	DataBits int
	Parity   byte // N E O M S
	StopBits int
	RTSCTS   bool
	XonXoff  bool
}

// parseTarget understands COM3, COM3:9600, COM3:9600:7E1, /dev/ttyUSB0:19200,
// tcp:host:port and host:port (for telnet consoles, e.g. emulators).
func parseTarget(t string) (serial *SerialConfig, tcpAddr string, err error) {
	t = strings.TrimSpace(t)
	low := strings.ToLower(t)
	if strings.HasPrefix(low, "pipe:") {
		name := t[5:]
		name = strings.TrimPrefix(name, `\\.\pipe\`)
		if name == "" {
			return nil, "", fmt.Errorf("%q: give the pipe's name, e.g. pipe:86box_com1", t)
		}
		return nil, "pipe:" + name, nil
	}
	if strings.HasPrefix(low, "tcp:") || strings.HasPrefix(low, "telnet:") {
		addr := t[strings.Index(t, ":")+1:]
		addr = strings.TrimPrefix(addr, "//")
		if _, _, err := net.SplitHostPort(addr); err != nil {
			return nil, "", fmt.Errorf("%q: give host:port, e.g. tcp:127.0.0.1:2323", t)
		}
		return nil, addr, nil
	}
	parts := strings.Split(t, ":")
	dev := parts[0]
	isCom := strings.HasPrefix(strings.ToUpper(dev), "COM") || strings.HasPrefix(dev, `\\.\`)
	if !isCom && !strings.HasPrefix(dev, "/dev/") {
		if _, _, e := net.SplitHostPort(t); e == nil {
			return nil, t, nil // host:port
		}
		return nil, "", fmt.Errorf("%q: give a serial port (COM3:9600, /dev/ttyUSB0:9600) or tcp:host:port", t)
	}
	c := &SerialConfig{Device: dev, Baud: 9600, DataBits: 8, Parity: 'N', StopBits: 1}
	for _, p := range parts[1:] {
		up := strings.ToUpper(p)
		switch {
		case up == "RTSCTS" || up == "HW":
			c.RTSCTS = true
		case up == "XONXOFF" || up == "SW":
			c.XonXoff = true
		case len(up) == 3 && (up[0] == '7' || up[0] == '8') && strings.ContainsRune("NEOMS", rune(up[1])) && (up[2] == '1' || up[2] == '2'):
			c.DataBits = int(up[0] - '0')
			c.Parity = up[1]
			c.StopBits = int(up[2] - '0')
		default:
			n, e := strconv.Atoi(p)
			if e != nil || n < 50 || n > 1000000 {
				return nil, "", fmt.Errorf("%q: unknown setting %q (baud rate, 8N1/7E1..., rtscts or xonxoff)", t, p)
			}
			c.Baud = n
		}
	}
	return c, "", nil
}

// Console is one open terminal line.
type Console struct {
	Name   string
	Target string
	Enter  string // what {ENTER} and a newline send: "\r" (default), "\r\n" or "\n"
	Delay  time.Duration
	Bit7   bool // keep bit 7 of incoming bytes (default: strip it, many old systems set it)

	conn   io.ReadWriteCloser
	serial serialPort
	telnet bool

	mu      sync.Mutex
	out     []byte // cleaned output, the last maxConsoleText bytes
	base    int    // bytes dropped from the front of out
	readAt  int    // absolute position up to which term_read has returned
	lastRx  time.Time
	closed  bool
	err     error
	log     *os.File
	clean   cleaner
	job     string // what term_send_file is doing, for term_list
	stopJob bool
}

const maxConsoleText = 1 << 20

var (
	consolesMu sync.Mutex
	consoles   = map[string]*Console{}
)

func consoleLogDir() string {
	if d, err := os.UserConfigDir(); err == nil {
		return filepath.Join(d, "EasyDOSAgent", "consoles")
	}
	return "eda-consoles"
}

// OpenConsole opens a terminal line and starts reading it in the background.
func OpenConsole(name, target, enter string, delay time.Duration, bit7 bool) (*Console, error) {
	sc, addr, err := parseTarget(target)
	if err != nil {
		return nil, err
	}
	if name == "" {
		name = "console"
	}
	consolesMu.Lock()
	if old := consoles[name]; old != nil && !old.isClosed() {
		consolesMu.Unlock()
		return nil, fmt.Errorf("console %q is already open (%s); close it first or pick another name", name, old.Target)
	}
	consolesMu.Unlock()
	c := &Console{Name: name, Target: target, Enter: enter, Delay: delay, Bit7: bit7}
	if c.Enter == "" {
		c.Enter = "\r"
	}
	if sc != nil {
		p, err := openSerial(*sc)
		if err != nil {
			return nil, err
		}
		c.conn, c.serial = p, p
	} else if strings.HasPrefix(addr, "pipe:") {
		p, err := openPipe(addr[5:])
		if err != nil {
			return nil, err
		}
		c.conn = p
	} else {
		conn, err := net.DialTimeout("tcp", addr, 5*time.Second)
		if err != nil {
			return nil, fmt.Errorf("cannot connect to %s: %v", addr, err)
		}
		c.conn, c.telnet = conn, true
	}
	c.clean.bit7 = bit7
	if err := os.MkdirAll(consoleLogDir(), 0o755); err == nil {
		safe := strings.Map(func(r rune) rune {
			if r < 32 || strings.ContainsRune(`\/:*?"<>|`, r) {
				return '_'
			}
			return r
		}, name)
		c.log, _ = os.OpenFile(filepath.Join(consoleLogDir(), safe+".log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if c.log != nil {
			fmt.Fprintf(c.log, "\n===== %s opened %s =====\n", time.Now().Format("2006-01-02 15:04:05"), target)
		}
	}
	consolesMu.Lock()
	consoles[name] = c
	consolesMu.Unlock()
	go c.reader()
	return c, nil
}

func (c *Console) isClosed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closed
}

func (c *Console) reader() {
	buf := make([]byte, 4096)
	for {
		n, err := c.conn.Read(buf)
		if n > 0 {
			data := buf[:n]
			if c.telnet {
				data = c.telnetFilter(data)
			}
			text := c.clean.feed(data)
			c.mu.Lock()
			c.out = append(c.out, text...)
			if len(c.out) > maxConsoleText {
				cut := len(c.out) - maxConsoleText
				c.out = append([]byte{}, c.out[cut:]...)
				c.base += cut
			}
			c.lastRx = time.Now()
			if c.log != nil && len(text) > 0 {
				c.log.Write(text)
			}
			c.mu.Unlock()
		}
		if err != nil {
			c.mu.Lock()
			if !c.closed {
				c.err = err
				c.closed = true
			}
			c.mu.Unlock()
			return
		}
	}
}

// telnetFilter answers telnet option negotiation (no options, except that
// the other side may echo and suppress go-ahead) and removes it from the data.
func (c *Console) telnetFilter(b []byte) []byte {
	const iac, will, wont, do, dont, sb, se = 255, 251, 252, 253, 254, 250, 240
	var out, reply []byte
	for i := 0; i < len(b); i++ {
		if b[i] != iac || i+1 >= len(b) {
			out = append(out, b[i])
			continue
		}
		cmd := b[i+1]
		switch {
		case cmd == iac:
			out = append(out, iac)
			i++
		case cmd == do || cmd == dont || cmd == will || cmd == wont:
			if i+2 < len(b) {
				opt := b[i+2]
				switch cmd {
				case do:
					reply = append(reply, iac, wont, opt)
				case will:
					if opt == 1 || opt == 3 { // echo, suppress go-ahead
						reply = append(reply, iac, do, opt)
					} else {
						reply = append(reply, iac, dont, opt)
					}
				}
			}
			i += 2
		case cmd == sb:
			j := i + 2
			for j+1 < len(b) && !(b[j] == iac && b[j+1] == se) {
				j++
			}
			i = j + 1
		default:
			i++
		}
	}
	if len(reply) > 0 {
		c.conn.Write(reply)
	}
	return out
}

// cleaner turns terminal output into plain text: bit 7 stripped (unless kept),
// CR LF and LF CR into one newline, ANSI escape sequences and other control
// characters removed (a form feed or clear screen becomes a marked line).
type cleaner struct {
	bit7   bool
	lastCR bool // the last byte was a CR: a LF after it is the same line end
	lastLF bool // the last byte was a LF: a CR after it is the same line end
	esc    int  // 0 none, 1 after ESC, 2 in CSI
}

func (cl *cleaner) feed(in []byte) []byte {
	var out []byte
	for _, b := range in {
		if !cl.bit7 {
			b &= 0x7F
		}
		if cl.esc == 1 {
			if b == '[' {
				cl.esc = 2
			} else {
				cl.esc = 0 // ESC + one character
			}
			continue
		}
		if cl.esc == 2 {
			if b >= 0x40 && b <= 0x7E {
				cl.esc = 0
			}
			continue
		}
		switch {
		case b == 0x1B:
			cl.esc = 1
		case b == '\r':
			if !cl.lastLF {
				out = append(out, '\n')
			}
			cl.lastCR, cl.lastLF = !cl.lastLF, false
			continue
		case b == '\n':
			if !cl.lastCR {
				out = append(out, '\n')
			}
			cl.lastCR, cl.lastLF = false, !cl.lastCR
			continue
		case b == '\t':
			out = append(out, b)
		case b == 0x0C:
			out = append(out, "\n[clear screen]\n"...)
		case b == 0x08:
			if len(out) > 0 && out[len(out)-1] != '\n' {
				out = out[:len(out)-1]
			} else {
				out = append(out, "\b"...) // keep it: the text before was already handed out
			}
		case b == 0x07:
			out = append(out, "[bell]"...)
		case b < 0x20 || b == 0x7F:
			// other control characters: drop
		default:
			out = append(out, b)
		}
		cl.lastCR, cl.lastLF = false, false
	}
	return out
}

// textSince returns the output from absolute position pos on.
func (c *Console) textSince(pos int) (string, int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	end := c.base + len(c.out)
	if pos < c.base {
		pos = c.base
	}
	return string(c.out[pos-c.base:]), end
}

func (c *Console) endPos() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.base + len(c.out)
}

// encodeTerm turns text with {KEY} names into the bytes to send.
func (c *Console) encodeTerm(s string) ([]byte, []int, error) {
	var out []byte
	var breaks []int // positions where a BREAK goes
	for i := 0; i < len(s); i++ {
		ch := s[i]
		switch {
		case ch == '{' && i+1 < len(s) && s[i+1] == '{':
			out = append(out, '{')
			i++
		case ch == '}' && i+1 < len(s) && s[i+1] == '}':
			out = append(out, '}')
			i++
		case ch == '{':
			j := strings.IndexByte(s[i:], '}')
			if j < 0 {
				return nil, nil, fmt.Errorf("missing } after %q", s[i:])
			}
			name := strings.ToUpper(s[i+1 : i+j])
			i += j
			switch {
			case name == "ENTER" || name == "CR":
				out = append(out, c.Enter...)
			case name == "LF":
				out = append(out, '\n')
			case name == "ESC":
				out = append(out, 0x1B)
			case name == "TAB":
				out = append(out, '\t')
			case name == "BS" || name == "BACKSPACE":
				out = append(out, 0x08)
			case name == "DEL":
				out = append(out, 0x7F)
			case name == "SPACE":
				out = append(out, ' ')
			case name == "BREAK":
				breaks = append(breaks, len(out))
			case strings.HasPrefix(name, "CTRL+") && len(name) == 6 && name[5] >= '@' && name[5] <= '_':
				out = append(out, name[5]-'@')
			case strings.HasPrefix(name, "HEX:"):
				for _, h := range strings.Fields(strings.ReplaceAll(name[4:], ",", " ")) {
					v, err := strconv.ParseUint(h, 16, 8)
					if err != nil {
						return nil, nil, fmt.Errorf("{HEX:...}: %q is not a hex byte", h)
					}
					out = append(out, byte(v))
				}
			default:
				return nil, nil, fmt.Errorf("unknown key {%s}", name)
			}
		case ch == '\n':
			out = append(out, c.Enter...)
		case ch == '\r':
			// a pasted CR LF: the LF sends the line end
		default:
			out = append(out, ch)
		}
	}
	return out, breaks, nil
}

// Send writes the text (with {KEY} names) to the line.
func (c *Console) Send(s string) error {
	if c.isClosed() {
		return c.closedErr()
	}
	data, breaks, err := c.encodeTerm(s)
	if err != nil {
		return err
	}
	write := func(b []byte) error {
		if c.telnet {
			b = []byte(strings.ReplaceAll(string(b), "\xff", "\xff\xff"))
		}
		if c.Delay <= 0 {
			_, err := c.conn.Write(b)
			return err
		}
		for i := range b {
			if _, err := c.conn.Write(b[i : i+1]); err != nil {
				return err
			}
			time.Sleep(c.Delay)
		}
		return nil
	}
	pos := 0
	for _, bp := range breaks {
		if err := write(data[pos:bp]); err != nil {
			return err
		}
		if err := c.sendBreak(); err != nil {
			return err
		}
		pos = bp
	}
	return write(data[pos:])
}

func (c *Console) sendBreak() error {
	if c.serial != nil {
		return c.serial.Break()
	}
	_, err := c.conn.Write([]byte{255, 243}) // telnet BREAK
	return err
}

func (c *Console) closedErr() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil && !errors.Is(c.err, net.ErrClosed) && c.err != io.EOF {
		return fmt.Errorf("console %q is closed: %v", c.Name, c.err)
	}
	return fmt.Errorf("console %q is closed (the other side hung up?): open it again", c.Name)
}

// WaitOutput waits from position pos until the pattern appears (when given),
// or no new output came for idle, or timeout passed. It returns the text
// since pos and whether the pattern was found.
func (c *Console) WaitOutput(pos int, pattern *regexp.Regexp, idle, timeout time.Duration) (string, bool) {
	start := time.Now()
	for {
		text, _ := c.textSince(pos)
		if pattern != nil && pattern.MatchString(text) {
			return text, true
		}
		c.mu.Lock()
		last := c.lastRx
		closed := c.closed
		c.mu.Unlock()
		now := time.Now()
		if closed || now.Sub(start) >= timeout {
			return text, false
		}
		if pattern == nil {
			quietSince := last
			if quietSince.Before(start) {
				quietSince = start
			}
			if now.Sub(quietSince) >= idle {
				return text, false
			}
		}
		time.Sleep(30 * time.Millisecond)
	}
}

// Close ends the line.
func (c *Console) Close() {
	c.mu.Lock()
	already := c.closed
	c.closed = true
	if c.log != nil {
		fmt.Fprintf(c.log, "\n===== %s closed =====\n", time.Now().Format("2006-01-02 15:04:05"))
		c.log.Close()
		c.log = nil
	}
	c.mu.Unlock()
	if !already {
		go c.conn.Close() // a named pipe may take a moment to give up a waiting read
	}
}

func getConsole(name string) (*Console, error) {
	consolesMu.Lock()
	defer consolesMu.Unlock()
	if name != "" {
		c := consoles[name]
		if c == nil {
			return nil, fmt.Errorf("no console %q: open it with term_open", name)
		}
		return c, nil
	}
	var open []*Console
	for _, c := range consoles {
		if !c.isClosed() {
			open = append(open, c)
		}
	}
	switch len(open) {
	case 0:
		return nil, errors.New("no console is open: open one with term_open (e.g. COM3:9600 or tcp:127.0.0.1:2323)")
	case 1:
		return open[0], nil
	}
	return nil, errors.New("more than one console is open: give its name")
}

// tail returns the last n lines of s.
func tail(s string, n int) string {
	lines := strings.Split(s, "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// limitText keeps the end of a long output (the latest part matters most).
func limitText(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return fmt.Sprintf("[... %d earlier characters left out; term_screen shows more ...]\n", len(s)-max) + s[len(s)-max:]
}

const termHelp = `Keys in braces: {ENTER} (sends the line end set at term_open, CR by default), {LF}, {ESC}, {TAB}, {BS}, {DEL}, {SPACE}, {CTRL+C} (any letter), {BREAK} (serial break), {HEX:1B 5B} (raw bytes), {{ and }} for a brace. A newline in the text is the same as {ENTER}.`

var consoleParam = Param{Name: "console", Type: "string", Description: "Which console (the name given to term_open). Leave out when only one is open."}

func init() {
	tools = append(tools,
		Tool{
			Name: "term_open",
			Description: "Opens a machine's terminal line: a serial port of this PC, or a telnet port (an emulator, " +
				"a terminal server). Then term_send types on it and returns what the machine answers, as a person at a " +
				"terminal would. Nothing has to run on the machine. Examples: COM3:9600 (8N1), COM1:19200:7E1, " +
				"COM4:9600:rtscts, /dev/ttyUSB0:115200, tcp:127.0.0.1:2323, pipe:NAME (a Windows named pipe, e.g. an " +
				"86Box serial port set to Named Pipe). Everything that comes is also written to " +
				"%AppData%\\EasyDOSAgent\\consoles\\<name>.log on the PC. Old or unknown machines: read the manuals " +
				"first if you can, and ask the user before anything that writes to disks, formats or deletes.",
			Params: []Param{
				{Name: "target", Type: "string", Description: "Serial port with settings, or tcp:host:port.", Required: true},
				{Name: "name", Type: "string", Description: "A name for this console (default: console)."},
				{Name: "enter", Type: "string", Description: "What {ENTER} and a newline send: cr (default), crlf or lf."},
				{Name: "char_delay_ms", Type: "integer", Description: "Pause after each character sent (0-200, default 0). DOS with CTTY COM1 needs about 20: it reads the port without a buffer and answers a fast line with \"General failure reading device COM1\" (answer F). Slow old machines may need 5-20 too."},
				{Name: "keep_bit7", Type: "boolean", Description: "Keep bit 7 of what comes in (default: strip it; many old machines send it set)."},
				{Name: "wait_ms", Type: "integer", Description: "Wait this long for what the machine says first (default 1000)."}},
			Run: func(s *Selector, args map[string]any) (string, error) {
				enter := map[string]string{"": "\r", "cr": "\r", "crlf": "\r\n", "lf": "\n"}
				e, ok := enter[strings.ToLower(str(args, "enter"))]
				if !ok {
					return "", errors.New("enter must be cr, crlf or lf")
				}
				d, _ := num(args, "char_delay_ms")
				if d < 0 || d > 200 {
					return "", errors.New("char_delay_ms must be between 0 and 200")
				}
				bit7, _ := args["keep_bit7"].(bool)
				c, err := OpenConsole(str(args, "name"), str(args, "target"), e, time.Duration(d)*time.Millisecond, bit7)
				if err != nil {
					return "", err
				}
				wait := 1000
				if v, ok := num(args, "wait_ms"); ok {
					wait = v
				}
				time.Sleep(time.Duration(wait) * time.Millisecond)
				text, end := c.textSince(0)
				c.mu.Lock()
				c.readAt = end
				c.mu.Unlock()
				msg := fmt.Sprintf("console %q open on %s", c.Name, c.Target)
				if strings.TrimSpace(text) == "" {
					return msg + "; nothing came yet (many machines say something only after {ENTER})", nil
				}
				return msg + "; it said:\n" + limitText(text, 4000), nil
			},
		},
		Tool{
			Name: "term_send",
			Description: "Types on an open console and returns what the machine answers. It waits until wait_for " +
				"appears (text, or a regular expression with regex), or the machine is quiet for idle_ms, or " +
				"timeout_s passes. " + termHelp,
			Params: []Param{consoleParam,
				{Name: "text", Type: "string", Description: "What to type, with {KEY} names.", Required: true},
				{Name: "wait_for", Type: "string", Description: "Stop waiting when this appears in the answer (e.g. a prompt)."},
				{Name: "regex", Type: "boolean", Description: "wait_for is a regular expression."},
				{Name: "idle_ms", Type: "integer", Description: "Without wait_for: stop after this long without new output (default 800)."},
				{Name: "timeout_s", Type: "integer", Description: "Wait at most this long (1-120, default 10)."}},
			Run: func(s *Selector, args map[string]any) (string, error) {
				c, err := getConsole(str(args, "console"))
				if err != nil {
					return "", err
				}
				var re *regexp.Regexp
				if w := str(args, "wait_for"); w != "" {
					if b, _ := args["regex"].(bool); !b {
						w = regexp.QuoteMeta(w)
					}
					if re, err = regexp.Compile(w); err != nil {
						return "", fmt.Errorf("wait_for: %v", err)
					}
				}
				idle := 800
				if v, ok := num(args, "idle_ms"); ok && v > 0 {
					idle = v
				}
				timeout := 10
				if v, ok := num(args, "timeout_s"); ok {
					timeout = v
				}
				if timeout < 1 || timeout > 120 {
					return "", errors.New("timeout_s must be between 1 and 120")
				}
				pos := c.endPos()
				if err := c.Send(str(args, "text")); err != nil {
					return "", err
				}
				text, found := c.WaitOutput(pos, re, time.Duration(idle)*time.Millisecond, time.Duration(timeout)*time.Second)
				c.mu.Lock()
				if c.base+len(c.out) > c.readAt {
					c.readAt = c.base + len(c.out)
				}
				c.mu.Unlock()
				note := ""
				if re != nil && !found {
					note = fmt.Sprintf("\n[%q did not appear within %d s]", str(args, "wait_for"), timeout)
				}
				if c.isClosed() {
					note += "\n[" + c.closedErr().Error() + "]"
				}
				if strings.TrimSpace(text) == "" {
					return "sent; no answer" + note, nil
				}
				return limitText(text, 6000) + note, nil
			},
		},
		Tool{
			Name:        "term_read",
			Description: "Returns what came on a console since the last term_send or term_read (waiting up to wait_ms for more).",
			Params: []Param{consoleParam,
				{Name: "wait_ms", Type: "integer", Description: "Wait this long for output (0-60000, default 0)."}},
			Run: func(s *Selector, args map[string]any) (string, error) {
				c, err := getConsole(str(args, "console"))
				if err != nil {
					return "", err
				}
				c.mu.Lock()
				pos := c.readAt
				c.mu.Unlock()
				w, _ := num(args, "wait_ms")
				if w < 0 || w > 60000 {
					return "", errors.New("wait_ms must be between 0 and 60000")
				}
				text, end := c.textSince(pos)
				if w > 0 && text == "" {
					text, _ = c.WaitOutput(pos, regexp.MustCompile(`[\s\S]`), 0, time.Duration(w)*time.Millisecond)
					if text != "" {
						time.Sleep(300 * time.Millisecond) // let the rest of a burst come
					}
					text, end = c.textSince(pos)
				}
				c.mu.Lock()
				c.readAt = end
				c.mu.Unlock()
				if text == "" {
					if c.isClosed() {
						return "", c.closedErr()
					}
					return "nothing new", nil
				}
				return limitText(text, 6000), nil
			},
		},
		Tool{
			Name:        "term_screen",
			Description: "Shows the last lines that came on a console (like looking at the terminal).",
			Params: []Param{consoleParam,
				{Name: "lines", Type: "integer", Description: "How many lines (1-500, default 30)."}},
			Run: func(s *Selector, args map[string]any) (string, error) {
				c, err := getConsole(str(args, "console"))
				if err != nil {
					return "", err
				}
				n := 30
				if v, ok := num(args, "lines"); ok {
					n = v
				}
				if n < 1 || n > 500 {
					return "", errors.New("lines must be between 1 and 500")
				}
				text, _ := c.textSince(0)
				if strings.TrimSpace(text) == "" {
					return "nothing came on this console yet", nil
				}
				return tail(text, n), nil
			},
		},
		Tool{
			Name: "term_send_file",
			Description: "Types a text file from this PC on an open console, line by line, in the background (long " +
				"files take minutes; the call returns at once). Use it to enter a program or a DEBUG script on an " +
				"old machine. After each line it waits for line_wait_for (the program's prompt) before the next. " +
				"Follow it with term_list (progress) and term_read; stop: true stops it. Lines are sent as they " +
				"are, without {KEY} names.",
			Params: []Param{consoleParam,
				{Name: "local_path", Type: "string", Description: "The text file on this PC."},
				{Name: "line_wait_for", Type: "string", Description: "Wait for this after each line before the next (e.g. \"-\" for DEBUG); default: wait until the line is echoed back and the machine is quiet for 200 ms."},
				{Name: "line_timeout_s", Type: "integer", Description: "Give up when a line gets no answer for this long (1-120, default 15)."},
				{Name: "stop", Type: "boolean", Description: "Stop a file that is being sent."}},
			Run: func(s *Selector, args map[string]any) (string, error) {
				c, err := getConsole(str(args, "console"))
				if err != nil {
					return "", err
				}
				if b, _ := args["stop"].(bool); b {
					c.mu.Lock()
					c.stopJob = true
					c.mu.Unlock()
					return "stopping", nil
				}
				c.mu.Lock()
				busy := c.job != "" && !strings.HasPrefix(c.job, "done") && !strings.HasPrefix(c.job, "stopped") && !strings.HasPrefix(c.job, "failed")
				c.mu.Unlock()
				if busy {
					return "", errors.New("a file is being sent already (term_list shows it); stop it first")
				}
				data, err := os.ReadFile(str(args, "local_path"))
				if err != nil {
					return "", err
				}
				text := strings.ReplaceAll(string(data), "\r\n", "\n")
				lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
				wait := str(args, "line_wait_for")
				lt := 15
				if v, ok := num(args, "line_timeout_s"); ok {
					lt = v
				}
				if lt < 1 || lt > 120 {
					return "", errors.New("line_timeout_s must be between 1 and 120")
				}
				c.mu.Lock()
				c.stopJob = false
				c.job = fmt.Sprintf("sending %s: line 0 of %d", filepath.Base(str(args, "local_path")), len(lines))
				c.mu.Unlock()
				go c.sendLines(filepath.Base(str(args, "local_path")), lines, wait, time.Duration(lt)*time.Second)
				return fmt.Sprintf("sending %d lines in the background; term_list shows how far it is", len(lines)), nil
			},
		},
		Tool{
			Name:        "term_list",
			Description: "Lists the open consoles.",
			Run: func(s *Selector, args map[string]any) (string, error) {
				consolesMu.Lock()
				var names []string
				list := map[string]*Console{}
				for n, c := range consoles {
					names = append(names, n)
					list[n] = c
				}
				consolesMu.Unlock()
				sort.Strings(names)
				var b strings.Builder
				for _, n := range names {
					c := list[n]
					state := "open"
					if c.isClosed() {
						state = "closed"
					}
					c.mu.Lock()
					if c.job != "" {
						state += "; " + c.job
					}
					c.mu.Unlock()
					fmt.Fprintf(&b, "%s: %s (%s)\n", n, c.Target, state)
				}
				if b.Len() == 0 {
					return "no consoles; open one with term_open", nil
				}
				return b.String(), nil
			},
		},
		Tool{
			Name:        "term_close",
			Description: "Closes a console (the serial port is free again for other programs).",
			Params:      []Param{consoleParam},
			Run: func(s *Selector, args map[string]any) (string, error) {
				c, err := getConsole(str(args, "console"))
				if err != nil {
					return "", err
				}
				c.Close()
				consolesMu.Lock()
				delete(consoles, c.Name)
				consolesMu.Unlock()
				return fmt.Sprintf("console %q closed", c.Name), nil
			},
		},
	)
}

// sendLines is term_send_file's background part.
func (c *Console) sendLines(name string, lines []string, wait string, timeout time.Duration) {
	set := func(f string, a ...any) {
		c.mu.Lock()
		c.job = fmt.Sprintf(f, a...)
		c.mu.Unlock()
	}
	for i, line := range lines {
		c.mu.Lock()
		stop := c.stopJob
		c.mu.Unlock()
		if stop {
			set("stopped %s at line %d of %d", name, i, len(lines))
			return
		}
		pos := c.endPos()
		data := append([]byte(line), c.Enter...)
		if err := c.sendRaw(data); err != nil {
			set("failed %s at line %d of %d: %v", name, i+1, len(lines), err)
			return
		}
		var re *regexp.Regexp
		if wait != "" {
			re = regexp.MustCompile(regexp.QuoteMeta(wait))
		}
		got, found := c.WaitOutput(pos, re, 200*time.Millisecond, timeout)
		if (re != nil && !found) || (re == nil && strings.TrimSpace(got) == "") {
			set("failed %s at line %d of %d: no answer within %v", name, i+1, len(lines), timeout)
			return
		}
		set("sending %s: line %d of %d", name, i+1, len(lines))
	}
	set("done %s: %d lines", name, len(lines))
}

// sendRaw writes bytes as they are (no {KEY} names), with the character delay.
func (c *Console) sendRaw(b []byte) error {
	if c.isClosed() {
		return c.closedErr()
	}
	if c.telnet {
		b = []byte(strings.ReplaceAll(string(b), "\xff", "\xff\xff"))
	}
	if c.Delay <= 0 {
		_, err := c.conn.Write(b)
		return err
	}
	for i := range b {
		if _, err := c.conn.Write(b[i : i+1]); err != nil {
			return err
		}
		time.Sleep(c.Delay)
	}
	return nil
}

// runTerm is "edahost term": what the machine says is printed, each line
// typed is sent with the line end ({KEY} names work), ~. on a line quits.
func runTerm(target string, stdin io.Reader, stdout, stderr io.Writer) int {
	c, err := OpenConsole("term", target, "\r", 0, false)
	if err != nil {
		fmt.Fprintln(stderr, "edahost:", err)
		return 1
	}
	defer c.Close()
	fmt.Fprintf(stderr, "connected to %s; type ~. on a line of its own to quit\n", target)
	done := make(chan struct{})
	go func() {
		pos := 0
		for {
			select {
			case <-done:
				return
			case <-time.After(50 * time.Millisecond):
			}
			text, end := c.textSince(pos)
			if text != "" {
				fmt.Fprint(stdout, text)
				pos = end
			}
			if c.isClosed() {
				fmt.Fprintln(stderr, "\n"+c.closedErr().Error())
				return
			}
		}
	}()
	sc := bufio.NewScanner(stdin)
	for sc.Scan() {
		line := sc.Text()
		if line == "~." {
			break
		}
		if err := c.Send(line + "{ENTER}"); err != nil {
			fmt.Fprintln(stderr, "edahost:", err)
			break
		}
	}
	time.Sleep(300 * time.Millisecond)
	close(done)
	return 0
}

func sleepMs(ms int) { time.Sleep(time.Duration(ms) * time.Millisecond) }

// Easy DOS Agent host - protocol with the DOS agent (EDA.COM).
//
// Copyright (C) 2026 Daniel Szentmiklosi. GPLv3, see LICENSE.

package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"
)

const (
	protoVersion = 1
	defaultPort  = 6510
	maxPeek      = 1400
	maxKeys      = 32

	opHello = 1
	opVideo = 2
	opPeek  = 3
	opKeys  = 4

	opBeacon = 5 // sent by the agent in call-home mode (as 85h), never asked for
	opScan   = 6

	flagCallHome = 1
	flagKBC      = 2  // keyboard controller: SCAN works
	flagKeyb     = 16 // a keyboard driver (KEYB) is loaded: not the US layout
)

// Every request: 'E' 'D' version op seq(le16) args...
// Every reply:   'E' 'D' version op|80h seq(le16) status data...
func encodeRequest(op byte, seq uint16, args []byte) []byte {
	b := make([]byte, 6, 6+len(args))
	b[0], b[1], b[2], b[3] = 'E', 'D', protoVersion, op
	binary.LittleEndian.PutUint16(b[4:], seq)
	return append(b, args...)
}

type reply struct {
	op     byte
	seq    uint16
	status byte
	data   []byte
}

func decodeReply(b []byte) (reply, error) {
	if len(b) < 7 || b[0] != 'E' || b[1] != 'D' || b[2] != protoVersion || b[3]&0x80 == 0 {
		return reply{}, errors.New("not an agent reply")
	}
	return reply{op: b[3] &^ 0x80, seq: binary.LittleEndian.Uint16(b[4:]), status: b[6], data: b[7:]}, nil
}

// Hello is what the agent says about itself.
type Hello struct {
	Proto, Major, Minor byte
	DOSMajor, DOSMinor  byte
	Flags               byte
	RxCount, Drops      uint16
	TxCount             uint16
	Name                string
	CodePage            int // active code page on the DOS machine (0: not reported)
}

func parseHello(d []byte) (Hello, error) {
	if len(d) < 13 || len(d) < 13+int(d[12]) {
		return Hello{}, errors.New("short HELLO reply")
	}
	cp := 0
	if n := 13 + int(d[12]); len(d) >= n+2 { // newer agents add the code page
		cp = int(binary.LittleEndian.Uint16(d[n:]))
	}
	return Hello{
		CodePage: cp,
		Proto:    d[0], Major: d[1], Minor: d[2], DOSMajor: d[3], DOSMinor: d[4], Flags: d[5],
		RxCount: binary.LittleEndian.Uint16(d[6:]), Drops: binary.LittleEndian.Uint16(d[8:]),
		TxCount: binary.LittleEndian.Uint16(d[10:]), Name: string(d[13 : 13+int(d[12])]),
	}, nil
}

func (h Hello) String() string {
	s := fmt.Sprintf("%s: Easy DOS Agent %d.%d, DOS %d.%02d (received %d, dropped %d, sent %d)",
		h.Name, h.Major, h.Minor, h.DOSMajor, h.DOSMinor, h.RxCount, h.Drops, h.TxCount)
	if h.CodePage != 0 {
		s += fmt.Sprintf(", code page %d", h.CodePage)
	}
	if h.Flags&flagKeyb != 0 {
		s += ", keyboard driver (KEYB) loaded"
	}
	if h.Flags&32 != 0 {
		s += ", screenshot key on (PrtSc, fetch with dos_screenshot saved)"
	}
	return s
}

// Video is the screen state from the BIOS data area.
type Video struct {
	Mode       byte
	Cols       uint16
	RowsMinus1 byte
	PageSize   uint16
	PageOffset uint16
	Page       byte
	CursorCol  byte
	CursorRow  byte
	CRTC       uint16
	CursorType uint16
}

func parseVideo(d []byte) (Video, error) {
	if len(d) < 15 {
		return Video{}, errors.New("short VIDEO reply")
	}
	return Video{
		Mode: d[0], Cols: binary.LittleEndian.Uint16(d[1:]), RowsMinus1: d[3],
		PageSize: binary.LittleEndian.Uint16(d[4:]), PageOffset: binary.LittleEndian.Uint16(d[6:]),
		Page: d[8], CursorCol: d[9], CursorRow: d[10],
		CRTC: binary.LittleEndian.Uint16(d[11:]), CursorType: binary.LittleEndian.Uint16(d[13:]),
	}, nil
}

// Rows returns the number of text rows (old BIOSes leave the field at 0: 25 rows).
func (v Video) Rows() int {
	if v.RowsMinus1 == 0 {
		return 25
	}
	return int(v.RowsMinus1) + 1
}

// TextMode reports whether the mode is a text mode the agent can read as text.
func (v Video) TextMode() bool {
	return v.Mode <= 3 || v.Mode == 7
}

// Segment is the video memory segment for text modes.
func (v Video) Segment() uint16 {
	if v.Mode == 7 || v.CRTC == 0x3B4 {
		return 0xB000
	}
	return 0xB800
}

// Agent is one DOS machine running EDA.COM.
type Agent struct {
	Addr    *net.UDPAddr
	Timeout time.Duration
	Retries int
	tr      *Transport

	flags    byte
	flagsSet bool
	name     string
	cp       *CodePage
	lastMsg  byte          // number of the last CHAT message seen
	vgaPause time.Duration // pause between VGA reads (gentler screenshots)
}

// Flags returns the HELLO flags (asked once).
func (a *Agent) Flags() (byte, error) {
	if !a.flagsSet {
		h, err := a.Hello()
		if err != nil {
			return 0, err
		}
		a.flags, a.flagsSet, a.name, a.cp = h.Flags, true, h.Name, codePage(h.CodePage)
	}
	return a.flags, nil
}

// CP returns the code page of the DOS machine (437 if it cannot be asked).
func (a *Agent) CP() *CodePage {
	if _, err := a.Flags(); err != nil || a.cp == nil {
		return codePages[437]
	}
	return a.cp
}

func (a *Agent) Close() {}

// call sends one request and waits for the matching reply, retrying on loss.
// The agent answers on its next timer tick (up to 55 ms), so the wait is generous.
func (a *Agent) call(op byte, args []byte) (reply, error) {
	r, err := a.callOnce(op, args)
	if err != nil && errors.Is(err, errNoAnswer) && a.relocate() {
		return a.callOnce(op, args) // the machine restarted and calls home from a new address
	}
	return r, err
}

var errNoAnswer = errors.New("no answer")

// relocate moves the agent to the address its beacons come from now (after a
// restart behind NAT the address changes). It reports whether it moved.
func (a *Agent) relocate() bool {
	if a.name == "" {
		return false
	}
	for _, f := range a.tr.recentBeacons(5 * time.Second) {
		if strings.EqualFold(f.Hello.Name, a.name) && f.Addr.String() != a.Addr.String() {
			a.Addr = f.Addr
			return true
		}
	}
	return false
}

func (a *Agent) callOnce(op byte, args []byte) (reply, error) {
	seq, ch := a.tr.wait()
	defer a.tr.unwait(seq)
	pkt := encodeRequest(op, seq, args)
	for try := 0; try <= a.Retries; try++ {
		if err := a.tr.send(pkt, a.Addr); err != nil {
			return reply{}, err
		}
		timer := time.NewTimer(a.Timeout)
	inner:
		for {
			select {
			case in := <-ch:
				if !in.from.IP.Equal(a.Addr.IP) || in.r.op != op {
					continue
				}
				timer.Stop()
				switch in.r.status {
				case 0:
					return in.r, nil
				case 1:
					return in.r, fmt.Errorf("the agent does not know operation %d (older EDA.COM?)", op)
				case 3:
					return in.r, errNoKBC
				case 4:
					return in.r, errDOSBusy
				case 5:
					if len(in.r.data) > 0 {
						return in.r, DOSError(in.r.data[0])
					}
					return in.r, errors.New("DOS error")
				case 6:
					return in.r, errOldDOS
				default:
					return in.r, fmt.Errorf("the agent refused the arguments (status %d)", in.r.status)
				}
			case <-timer.C:
				break inner
			}
		}
	}
	return reply{}, fmt.Errorf("%w from the agent at %s (if a program was just started on the DOS machine, "+
		"the agent keeps quiet for 10 seconds while a DOS extender starts; try again then)", errNoAnswer, a.Addr)
}

func (a *Agent) Hello() (Hello, error) {
	r, err := a.call(opHello, nil)
	if err != nil {
		return Hello{}, err
	}
	return parseHello(r.data)
}

func (a *Agent) Video() (Video, error) {
	r, err := a.call(opVideo, nil)
	if err != nil {
		return Video{}, err
	}
	return parseVideo(r.data)
}

// Peek reads memory below 1 MB, in as many requests as needed.
func (a *Agent) Peek(seg, off uint16, n int) ([]byte, error) {
	out := make([]byte, 0, n)
	for len(out) < n {
		chunk := n - len(out)
		if chunk > maxPeek {
			chunk = maxPeek
		}
		args := make([]byte, 6)
		binary.LittleEndian.PutUint16(args[0:], seg)
		binary.LittleEndian.PutUint16(args[2:], off)
		binary.LittleEndian.PutUint16(args[4:], uint16(chunk))
		r, err := a.call(opPeek, args)
		if err != nil {
			return nil, err
		}
		if len(r.data) != 6+chunk {
			return nil, errors.New("short PEEK reply")
		}
		out = append(out, r.data[6:]...)
		// advance seg:off, keeping the offset small
		lin := uint32(seg)<<4 + uint32(off) + uint32(chunk)
		seg, off = uint16(lin>>4), uint16(lin&15)
	}
	return out, nil
}

// SendKeys puts BIOS key codes (scan<<8 | ascii) into the keyboard buffer.
// The buffer holds 15 keys, so it waits while the program on the DOS side reads them.
func (a *Agent) SendKeys(keys []uint16) error {
	stalls := 0
	for len(keys) > 0 {
		n := len(keys)
		if n > maxKeys {
			n = maxKeys
		}
		args := []byte{byte(n)}
		for _, k := range keys[:n] {
			args = binary.LittleEndian.AppendUint16(args, k)
		}
		r, err := a.call(opKeys, args)
		if err != nil {
			return err
		}
		if len(r.data) < 1 {
			return errors.New("short KEYS reply")
		}
		done := int(r.data[0])
		keys = keys[done:]
		if done == 0 {
			stalls++
			if stalls > 50 {
				return fmt.Errorf("the keyboard buffer stays full: the program is not reading keys (%d keys not sent)", len(keys))
			}
			time.Sleep(100 * time.Millisecond)
		} else {
			stalls = 0
		}
	}
	return nil
}

var errNoKBC = errors.New("this machine has no AT keyboard controller (or EDA runs with /KBD:BIOS)")

// SendScanCodes types through the keyboard controller. The agent queues up to
// 127 bytes and feeds them on its timer ticks; the rest is sent again when
// there is room.
func (a *Agent) SendScanCodes(codes []byte) error {
	stalls := 0
	for len(codes) > 0 {
		n := len(codes)
		if n > 200 {
			n = 200
		}
		r, err := a.call(opScan, append([]byte{byte(n)}, codes[:n]...))
		if err != nil {
			return err
		}
		if len(r.data) < 2 {
			return errors.New("short SCAN reply")
		}
		done := int(r.data[0])
		codes = codes[done:]
		if done == 0 {
			stalls++
			if stalls > 60 {
				return fmt.Errorf("the keyboard queue stays full: is the machine hanging? (%d codes not sent)", len(codes))
			}
		} else {
			stalls = 0
		}
		if len(codes) > 0 {
			time.Sleep(150 * time.Millisecond)
		}
	}
	return nil
}

// WaitBIOSBuffer waits until the program has read every key from the BIOS
// keyboard buffer (head = tail at 0040:001A).
func (a *Agent) WaitBIOSBuffer(max time.Duration) {
	end := time.Now().Add(max)
	for time.Now().Before(end) {
		b, err := a.Peek(0x40, 0x1A, 4)
		if err != nil || len(b) < 4 || b[0] == b[2] && b[1] == b[3] {
			return
		}
		time.Sleep(60 * time.Millisecond)
	}
}

// WaitScanQueue waits until the agent has fed its whole queue (an empty SCAN
// request answers with the free space).
func (a *Agent) WaitScanQueue(max time.Duration) {
	end := time.Now().Add(max)
	for time.Now().Before(end) {
		r, err := a.call(opScan, []byte{0})
		if err != nil || len(r.data) < 2 || r.data[1] >= 127 {
			return
		}
		time.Sleep(60 * time.Millisecond)
	}
}

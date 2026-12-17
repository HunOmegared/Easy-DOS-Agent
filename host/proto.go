// Easy DOS Agent host - protocol with the DOS agent (EDA.COM).
//
// Copyright (C) 2026 Daniel Szentmiklosi. GPLv3, see LICENSE.

package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math/rand"
	"net"
	"sync"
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
}

func parseHello(d []byte) (Hello, error) {
	if len(d) < 13 || len(d) < 13+int(d[12]) {
		return Hello{}, errors.New("short HELLO reply")
	}
	return Hello{
		Proto: d[0], Major: d[1], Minor: d[2], DOSMajor: d[3], DOSMinor: d[4], Flags: d[5],
		RxCount: binary.LittleEndian.Uint16(d[6:]), Drops: binary.LittleEndian.Uint16(d[8:]),
		TxCount: binary.LittleEndian.Uint16(d[10:]), Name: string(d[13 : 13+int(d[12])]),
	}, nil
}

func (h Hello) String() string {
	return fmt.Sprintf("%s: Easy DOS Agent %d.%d, DOS %d.%02d (received %d, dropped %d, sent %d)",
		h.Name, h.Major, h.Minor, h.DOSMajor, h.DOSMinor, h.RxCount, h.Drops, h.TxCount)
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

	mu   sync.Mutex
	conn *net.UDPConn
	seq  uint16
}

func NewAgent(addr *net.UDPAddr) *Agent {
	return &Agent{Addr: addr, Timeout: 400 * time.Millisecond, Retries: 5, seq: uint16(rand.Intn(65536))}
}

func (a *Agent) Close() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.conn != nil {
		a.conn.Close()
		a.conn = nil
	}
}

// call sends one request and waits for the matching reply, retrying on loss.
// The agent answers on its next timer tick (up to 55 ms), so the wait is generous.
func (a *Agent) call(op byte, args []byte) (reply, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.conn == nil {
		c, err := net.ListenUDP("udp4", nil)
		if err != nil {
			return reply{}, err
		}
		a.conn = c
	}
	a.seq++
	seq := a.seq
	pkt := encodeRequest(op, seq, args)
	buf := make([]byte, 2048)
	for try := 0; try <= a.Retries; try++ {
		if _, err := a.conn.WriteToUDP(pkt, a.Addr); err != nil {
			return reply{}, err
		}
		deadline := time.Now().Add(a.Timeout)
		for {
			a.conn.SetReadDeadline(deadline)
			n, from, err := a.conn.ReadFromUDP(buf)
			if err != nil {
				var ne net.Error
				if errors.As(err, &ne) && ne.Timeout() {
					break
				}
				return reply{}, err
			}
			if !from.IP.Equal(a.Addr.IP) {
				continue
			}
			r, err := decodeReply(buf[:n])
			if err != nil || r.seq != seq || r.op != op {
				continue // late reply to an earlier try
			}
			switch r.status {
			case 0:
				return r, nil
			case 1:
				return r, fmt.Errorf("the agent does not know operation %d (older EDA.COM?)", op)
			default:
				return r, fmt.Errorf("the agent refused the arguments (status %d)", r.status)
			}
		}
	}
	return reply{}, fmt.Errorf("no answer from the agent at %s", a.Addr)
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

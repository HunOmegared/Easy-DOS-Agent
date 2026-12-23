// Easy DOS Agent host - the picture taken with the screenshot key.
//
// EDA /SHOT keeps some XMS memory; PrtSc on the DOS machine copies the
// screen there at once (registers, palette and display memory). The host
// reads it later with SNAP and turns it into a PNG (or text) the same way
// as a live screenshot.
//
// Copyright (C) 2026 Daniel Szentmiklosi. GPLv3, see LICENSE.

package main

import (
	"encoding/binary"
	"errors"
	"fmt"
)

const (
	opSnap  = 17
	snapHdr = 1024 // header and VGA state; the display memory follows
)

// SnapInfo is what SNAP 0 says.
type SnapInfo struct {
	On    bool
	KB    int
	Count int // pictures taken since EDA.COM was loaded
}

func (a *Agent) SnapInfo() (SnapInfo, error) {
	r, err := a.call(opSnap, []byte{0})
	if err != nil {
		if r.status == 1 {
			return SnapInfo{}, errors.New("this EDA.COM has no screenshot key; update it to 0.4")
		}
		return SnapInfo{}, err
	}
	if len(r.data) < 5 {
		return SnapInfo{}, errors.New("short SNAP reply")
	}
	return SnapInfo{On: r.data[0]&1 != 0, KB: int(binary.LittleEndian.Uint16(r.data[1:])),
		Count: int(binary.LittleEndian.Uint16(r.data[3:]))}, nil
}

// snapRead reads n bytes of the copy in XMS from offset off.
func (a *Agent) snapRead(off, n int) ([]byte, error) {
	out := make([]byte, 0, n)
	for n > 0 {
		c := n
		if c > maxPeek {
			c = maxPeek
		}
		args := []byte{1}
		args = binary.LittleEndian.AppendUint32(args, uint32(off))
		args = binary.LittleEndian.AppendUint16(args, uint16(c))
		r, err := a.call(opSnap, args)
		if err != nil {
			if r.status == 5 && len(r.data) > 0 {
				return nil, fmt.Errorf("the XMS driver refused to read the picture (error %02Xh)", r.data[0])
			}
			return nil, err
		}
		if len(r.data) < 6+c {
			return nil, errors.New("short SNAP reply")
		}
		out = append(out, r.data[6:6+c]...)
		off += c
		n -= c
	}
	return out, nil
}

// snapshot is a picture taken with the screenshot key, read on demand.
type snapshot struct {
	a      *Agent
	hdr    []byte
	st     VGAState
	kind   byte // 0 text/CGA, 1 planes, 2 windows as the CPU sees A000h
	n      int  // planes or windows in the copy
	number int
	seg    uint16
	kb     int
}

func (a *Agent) loadSnapshot() (*snapshot, error) {
	info, err := a.SnapInfo()
	if err != nil {
		return nil, err
	}
	if !info.On {
		return nil, errors.New("the screenshot key is off: load the agent with EDA /SHOT (needs HIMEM.SYS)")
	}
	if info.Count == 0 {
		return nil, errors.New("no picture yet: press PrtSc (Print Screen) on the DOS machine first")
	}
	hdr, err := a.snapRead(0, snapHdr)
	if err != nil {
		return nil, err
	}
	if string(hdr[:4]) != "EDSH" {
		return nil, errors.New("the copy in XMS is not a picture (damaged?)")
	}
	st, err := parseVGAState(hdr[64 : 64+833])
	if err != nil {
		return nil, err
	}
	return &snapshot{a: a, hdr: hdr, st: st, kind: hdr[4], n: int(hdr[5]),
		number: int(binary.LittleEndian.Uint16(hdr[6:])), seg: binary.LittleEndian.Uint16(hdr[12:]),
		kb: info.KB}, nil
}

func (s *snapshot) state() (VGAState, error) { return s.st, nil }

func (s *snapshot) read(plane, bank byte, off, n int) ([]byte, error) {
	if off+n > 0x10000 {
		return nil, errors.New("read past 64 KB")
	}
	switch s.kind {
	case 1:
		if plane > 3 {
			return nil, errors.New("this picture was taken plane by plane")
		}
		return s.a.snapRead(snapHdr+int(plane)*0x10000+off, n)
	case 2:
		w := 0
		if bank != 0xFF {
			gran := 4096
			if s.st.Ext[2]&0x20 != 0 && s.st.Ext[2] != 0xFF {
				gran = 16384
			}
			w = int(bank) * gran / 0x10000
		}
		if w >= s.n {
			return nil, fmt.Errorf("the picture is larger than the %d KB kept for it: load EDA with a larger /SHOT:kb", s.kb)
		}
		return s.a.snapRead(snapHdr+w*0x10000+off, n)
	}
	return nil, errors.New("this picture holds a text or CGA screen")
}

func (s *snapshot) peek(seg, off uint16, n int) ([]byte, error) {
	if s.kind != 0 || seg != s.seg || int(off)+n > 0x8000 {
		return nil, errors.New("not in the picture")
	}
	return s.a.snapRead(snapHdr+int(off), n)
}

// video is the BIOS view of the screen when the picture was taken.
func (s *snapshot) video() Video {
	b := s.hdr[16:] // 40:49h onwards
	page := b[0x62-0x49] & 7
	cur := 0x50 - 0x49 + int(page)*2
	return Video{Mode: b[0], Cols: binary.LittleEndian.Uint16(b[1:]), RowsMinus1: s.hdr[46],
		PageSize: binary.LittleEndian.Uint16(b[3:]), PageOffset: binary.LittleEndian.Uint16(b[5:]),
		Page: page, CursorCol: b[cur], CursorRow: b[cur+1],
		CRTC: binary.LittleEndian.Uint16(b[0x63-0x49:]), CursorType: binary.LittleEndian.Uint16(b[0x60-0x49:])}
}

// when gives the DOS clock time of the picture.
func (s *snapshot) when() string {
	t := int(float64(binary.LittleEndian.Uint32(s.hdr[8:])) / 18.2065)
	return fmt.Sprintf("%02d:%02d:%02d", t/3600%24, t/60%60, t%60)
}

// textScreen reads a text screen from the picture.
func (s *snapshot) textScreen() (Screen, error) {
	v := s.video()
	cols, rows := int(v.Cols), v.Rows()
	if cols < 20 || cols > 132 || rows > 60 || int(v.PageOffset)+cols*rows*2 > 0x8000 {
		return Screen{Video: v}, fmt.Errorf("unusual text screen size %dx%d", cols, rows)
	}
	raw, err := s.peek(s.seg, v.PageOffset, cols*rows*2)
	if err != nil {
		return Screen{Video: v}, err
	}
	return Screen{Video: v, Lines: textLines(raw, cols, rows, s.a.CP())}, nil
}

// Easy DOS Agent host - screenshots of graphics screens (VGA).
//
// The agent reads the VGA registers, the DAC palette and the display memory
// plane by plane (operation VGA); this file turns that into a PNG for the
// usual modes: 16-colour planar (0Dh, 0Eh, 10h, 12h), 256-colour chain-4
// (13h), unchained 256-colour ("mode X") and the CGA modes 4, 5 and 6.
//
// Copyright (C) 2026 Daniel Szentmiklosi. GPLv3, see LICENSE.

package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"time"
)

const opVGA = 15

// VGAState is what VGA 0 returns.
type VGAState struct {
	Mode   byte // BIOS video mode (0040:0049)
	Misc   byte
	Seq    [5]byte
	GC     [9]byte
	CRTC   [25]byte
	ATC    [21]byte
	DAC    [768]byte
	Ext    [3]byte // GC 9-0Bh: SVGA bank registers on Cirrus and Paradise (newer agents only)
	HasExt bool
}

// VGAState reads the VGA registers and the palette.
func (a *Agent) VGAState() (VGAState, error) {
	r, err := a.call(opVGA, []byte{0})
	if err != nil {
		return VGAState{}, err
	}
	return parseVGAState(r.data)
}

func parseVGAState(d []byte) (VGAState, error) {
	var st VGAState
	if len(d) < 1+1+5+9+25+21+768 {
		return st, errors.New("short VGA reply (agent older than 0.3?)")
	}
	st.Mode, st.Misc = d[0], d[1]
	d = d[2:]
	d = d[copy(st.Seq[:], d):]
	d = d[copy(st.GC[:], d):]
	d = d[copy(st.CRTC[:], d):]
	d = d[copy(st.ATC[:], d):]
	d = d[copy(st.DAC[:], d):]
	if len(d) >= 3 {
		copy(st.Ext[:], d)
		st.HasExt = true
	}
	return st, nil
}

// VGARead reads n bytes of display memory from A000:off, from one plane
// (0-3) or as the CPU sees it (plane 0xFF).
func (a *Agent) VGARead(plane byte, off, n int) ([]byte, error) {
	return a.vgaRead(plane, 0xFF, off, n)
}

// vgaRead is VGARead with an SVGA bank (GC 9; 0xFF: leave it as it is).
func (a *Agent) vgaRead(plane, bank byte, off, n int) ([]byte, error) {
	out := make([]byte, 0, n)
	for n > 0 {
		c := n
		if c > maxPeek {
			c = maxPeek
		}
		if off+c > 0x10000 {
			c = 0x10000 - off
		}
		if c <= 0 {
			break
		}
		args := []byte{1, plane}
		args = binary.LittleEndian.AppendUint16(args, uint16(off))
		args = binary.LittleEndian.AppendUint16(args, uint16(c))
		if bank != 0xFF {
			args = append(args, bank)
		}
		r, err := a.call(opVGA, args)
		if err != nil {
			return nil, err
		}
		if len(r.data) < 4+c {
			return nil, errors.New("short VGA plane reply")
		}
		out = append(out, r.data[4:4+c]...)
		off += c
		n -= c
		if a.vgaPause > 0 && n > 0 {
			time.Sleep(a.vgaPause)
		}
	}
	return out, nil
}

// geometry of the visible picture from the CRTC
func (st VGAState) geometry() (w, h, stride, start int) {
	c := st.CRTC
	w = (int(c[1]) + 1) * 8
	if st.GC[5]&0x40 != 0 { // 256 colours: two dots per pixel
		w /= 2
	}
	vde := int(c[0x12]) | int(c[7]&0x02)<<7 | int(c[7]&0x40)<<3
	lines := vde + 1
	lines /= int(c[9]&0x1F) + 1
	if c[9]&0x80 != 0 {
		lines /= 2
	}
	h = lines
	switch {
	case c[0x14]&0x40 != 0:
		stride = int(c[0x13]) * 8
	case c[0x17]&0x40 != 0:
		stride = int(c[0x13]) * 2
	default:
		stride = int(c[0x13]) * 4
	}
	start = int(c[0x0C])<<8 | int(c[0x0D])
	return
}

// palette entry through the attribute controller, for 16-colour (and CGA) modes
func (st VGAState) attrColor(i byte) color.RGBA {
	i &= st.ATC[0x12] & 0x0F
	v := st.ATC[i&0x0F]
	var idx int
	if st.ATC[0x10]&0x80 != 0 {
		idx = int(st.ATC[0x14]&0x0C)<<4 | int(st.ATC[0x14]&0x03)<<4 | int(v&0x0F)
	} else {
		idx = int(st.ATC[0x14]&0x0C)<<4 | int(v&0x3F)
	}
	return st.dacColor(idx)
}

func (st VGAState) dacColor(idx int) color.RGBA {
	c6 := func(v byte) uint8 { v &= 0x3F; return v<<2 | v>>4 }
	return color.RGBA{c6(st.DAC[idx*3]), c6(st.DAC[idx*3+1]), c6(st.DAC[idx*3+2]), 255}
}

// vgaSource is where a picture is read from: the live VGA through the agent,
// or a copy taken with the screenshot key (snapshot).
type vgaSource interface {
	state() (VGAState, error)
	read(plane, bank byte, off, n int) ([]byte, error)
	peek(seg, off uint16, n int) ([]byte, error)
}

type liveVGA struct{ a *Agent }

func (l liveVGA) state() (VGAState, error) { return l.a.VGAState() }
func (l liveVGA) read(plane, bank byte, off, n int) ([]byte, error) {
	return l.a.vgaRead(plane, bank, off, n)
}
func (l liveVGA) peek(seg, off uint16, n int) ([]byte, error) { return l.a.Peek(seg, off, n) }

// Screenshot reads a graphics screen and returns it as an image.
func (a *Agent) Screenshot() (*image.RGBA, string, error) {
	return shotFrom(liveVGA{a})
}

func shotFrom(src vgaSource) (*image.RGBA, string, error) {
	st, err := src.state()
	if err != nil {
		return nil, "", err
	}
	if st.Mode <= 3 || st.Mode == 7 {
		return nil, "", errors.New("the screen is in text mode: use dos_screen to read it")
	}
	if st.ATC[0x10]&1 == 0 && st.GC[6]&1 == 0 {
		return nil, "", errors.New("the VGA is in a text mode: use dos_screen to read it")
	}
	switch st.Mode {
	case 4, 5, 6:
		return cgaShot(src, st)
	}
	w, h, stride, start := st.geometry()
	svga := st.Mode > 0x13 && st.GC[5]&0x40 != 0 && st.Seq[4]&0x08 != 0
	if svga { // SVGA 256 colours: one dot is one pixel, lines can be longer than 64 KB allows
		w *= 2
		if stride < w {
			stride = w
		}
	}
	if w <= 0 || h <= 0 || w > 1024 || h > 768 || stride <= 0 {
		return nil, "", fmt.Errorf("unusual video mode %02Xh (%dx%d), cannot read it", st.Mode, w, h)
	}
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	switch {
	case svga:
		total := (h-1)*stride + w
		if total > 0x10000 && !st.HasExt {
			return nil, "", errors.New("this SVGA screen is larger than 64 KB and this EDA.COM cannot switch banks yet; update it")
		}
		gran := 4096 // bank unit of GC 9: 4 KB, or 16 KB on Cirrus when GC 0Bh bit 5 is set
		if st.Ext[2]&0x20 != 0 && st.Ext[2] != 0xFF {
			gran = 16384
		}
		mem := make([]byte, 0, total)
		for pos := 0; pos < total; pos += 0x10000 {
			n := total - pos
			if n > 0x10000 {
				n = 0x10000
			}
			bank := byte(0xFF)
			if total > 0x10000 {
				bank = byte(pos / gran)
			}
			b, err := src.read(0xFF, bank, 0, n)
			if err != nil {
				return nil, "", err
			}
			mem = append(mem, b...)
		}
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				if i := y*stride + x; i < len(mem) {
					img.SetRGBA(x, y, st.dacColor(int(mem[i])))
				}
			}
		}
		return img, fmt.Sprintf("SVGA mode %02Xh, %dx%d, 256 colours", st.Mode, w, h), nil
	case st.GC[5]&0x40 != 0 && st.Seq[4]&0x08 != 0: // 256 colours, chain 4 (mode 13h)
		base := start * 4
		mem, err := src.read(0xFF, 0xFF, base, (h-1)*stride+w)
		if err != nil {
			return nil, "", err
		}
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				if i := y*stride + x; i < len(mem) {
					img.SetRGBA(x, y, st.dacColor(int(mem[i])))
				}
			}
		}
		return img, fmt.Sprintf("mode %02Xh, %dx%d, 256 colours", st.Mode, w, h), nil
	case st.GC[5]&0x40 != 0: // 256 colours unchained (mode X)
		var planes [4][]byte
		n := (h-1)*stride + (w+3)/4
		for p := 0; p < 4; p++ {
			if planes[p], err = src.read(byte(p), 0xFF, start, n); err != nil {
				return nil, "", err
			}
		}
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				if i := y*stride + x/4; i < len(planes[x&3]) {
					img.SetRGBA(x, y, st.dacColor(int(planes[x&3][i])))
				}
			}
		}
		return img, fmt.Sprintf("mode %02Xh (unchained), %dx%d, 256 colours", st.Mode, w, h), nil
	default: // 16 colours, planar
		var planes [4][]byte
		n := (h-1)*stride + (w+7)/8
		for p := 0; p < 4; p++ {
			if planes[p], err = src.read(byte(p), 0xFF, start, n); err != nil {
				return nil, "", err
			}
		}
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				i, bit := y*stride+x/8, uint(7-x&7)
				var v byte
				for p := 0; p < 4; p++ {
					if i < len(planes[p]) {
						v |= (planes[p][i] >> bit & 1) << p
					}
				}
				img.SetRGBA(x, y, st.attrColor(v))
			}
		}
		return img, fmt.Sprintf("mode %02Xh, %dx%d, 16 colours", st.Mode, w, h), nil
	}
}

// CGA modes: B800h, even lines at 0, odd lines at 2000h, 80 bytes a line
func cgaShot(src vgaSource, st VGAState) (*image.RGBA, string, error) {
	mem := make([]byte, 0, 0x4000)
	for off := 0; off < 0x4000; off += maxPeek {
		n := maxPeek
		if off+n > 0x4000 {
			n = 0x4000 - off
		}
		b, err := src.peek(0xB800, uint16(off), n)
		if err != nil {
			return nil, "", err
		}
		mem = append(mem, b...)
	}
	w, bits := 320, 2
	if st.Mode == 6 {
		w, bits = 640, 1
	}
	img := image.NewRGBA(image.Rect(0, 0, w, 200))
	for y := 0; y < 200; y++ {
		row := (y&1)*0x2000 + (y>>1)*80
		for x := 0; x < w; x++ {
			b := mem[row+x*bits/8]
			shift := uint(8 - bits - (x*bits)%8)
			v := b >> shift & byte(1<<bits-1)
			img.SetRGBA(x, y, st.attrColor(v))
		}
	}
	return img, fmt.Sprintf("CGA mode %02Xh, %dx200", st.Mode, w), nil
}

// scaled makes small pictures bigger (nearest neighbour), so they are easy to see.
func scaled(src *image.RGBA, f int) *image.RGBA {
	if f <= 1 {
		return src
	}
	b := src.Bounds()
	dst := image.NewRGBA(image.Rect(0, 0, b.Dx()*f, b.Dy()*f))
	for y := 0; y < dst.Bounds().Dy(); y++ {
		for x := 0; x < dst.Bounds().Dx(); x++ {
			dst.SetRGBA(x, y, src.RGBAAt(x/f, y/f))
		}
	}
	return dst
}

func screenshotRoot() string {
	if d, err := os.UserConfigDir(); err == nil {
		return filepath.Join(d, "EasyDOSAgent", "screenshots")
	}
	return "eda-screenshots"
}

// takeScreenshot makes the PNG, saves a copy on the PC and returns both.
// saved: the picture taken with PrtSc (EDA /SHOT); a text screen in it comes
// back as text (no PNG).
func (a *Agent) takeScreenshot(scale int, saved bool) ([]byte, string, error) {
	var img *image.RGBA
	var what, suffix string
	var err error
	if saved {
		snap, err := a.loadSnapshot()
		if err != nil {
			return nil, "", err
		}
		head := fmt.Sprintf("Picture %d taken with PrtSc at %s (DOS clock)", snap.number, snap.when())
		if snap.kind == 0 && snap.st.Mode != 4 && snap.st.Mode != 5 && snap.st.Mode != 6 {
			scr, err := snap.textScreen()
			if err != nil {
				return nil, "", err
			}
			return nil, head + ", a text screen:\n" + scr.String(), nil
		}
		img, what, err = shotFrom(snap)
		if err != nil {
			return nil, "", err
		}
		what = head + ": " + what
		suffix = fmt.Sprintf("_prtsc%d", snap.number)
	} else if img, what, err = a.Screenshot(); err != nil {
		return nil, "", err
	}
	if scale == 0 {
		scale = 1
		if img.Bounds().Dx() <= 320 {
			scale = 2
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, scaled(img, scale)); err != nil {
		return nil, "", err
	}
	name := a.name
	if h, err := a.Hello(); err == nil && h.Name != "" {
		name = h.Name
	}
	if name == "" {
		name = a.Addr.IP.String()
	}
	dir := filepath.Join(screenshotRoot(), name)
	path := filepath.Join(dir, time.Now().Format("2006-01-02_150405")+suffix+".png")
	if err := os.MkdirAll(dir, 0o755); err == nil {
		if os.WriteFile(path, buf.Bytes(), 0o644) == nil {
			what += ", saved as " + path
		}
	}
	return buf.Bytes(), what, nil
}

func init() {
	tools = append(tools, Tool{
		Name: "dos_screenshot",
		Description: "Takes a picture of the DOS machine's graphics screen (VGA: 16 and 256 colour modes, mode X, CGA " +
			"modes) and returns it as an image; a copy is saved on the PC. For text screens use dos_screen. With saved: the " +
			"picture the user took with PrtSc. Reading " +
			"the palette can disturb a palette fade that runs at that moment for a frame.",
		Params: []Param{agentParam,
			{Name: "saved", Type: "boolean", Description: "Instead of the screen now, the picture the user took on " +
				"the DOS machine with PrtSc (needs EDA /SHOT). A text screen comes back as text."},
			{Name: "scale", Type: "integer", Description: "Enlarge 1-4 times (default: 2 for 320-pixel modes, else 1)."},
			{Name: "pause_ms", Type: "integer", Description: "Pause between the requests (0-200 ms, default 0); " +
				"slower but gentler on the DOS machine."}},
		Image: func(s *Selector, args map[string]any) ([]byte, string, error) {
			scale := 0
			if v, ok := num(args, "scale"); ok {
				if v < 1 || v > 4 {
					return nil, "", errors.New("scale must be between 1 and 4")
				}
				scale = v
			}
			pause := 0
			if v, ok := num(args, "pause_ms"); ok {
				if v < 0 || v > 200 {
					return nil, "", errors.New("pause_ms must be between 0 and 200")
				}
				pause = v
			}
			a, err := s.Get(str(args, "agent"))
			if err != nil {
				return nil, "", err
			}
			a.vgaPause = time.Duration(pause) * time.Millisecond
			defer func() { a.vgaPause = 0 }()
			saved, _ := args["saved"].(bool)
			return a.takeScreenshot(scale, saved)
		},
	})
}

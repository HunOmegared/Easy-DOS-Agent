// Easy DOS Agent host - text to keyboard scan codes (set 1, US layout), for
// typing through the keyboard controller (SCAN): make and break codes, Shift,
// Ctrl and Alt held around the key, E0 prefix for the grey keys.
//
// Copyright (C) 2026 Daniel Szentmiklosi. GPLv3, see LICENSE.

package main

import (
	"fmt"
	"strings"
)

const (
	scLShift = 0x2A
	scCtrl   = 0x1D
	scAlt    = 0x38
)

// shifted characters on the US keyboard
const shiftedChars = "!@#$%^&*()_+QWERTYUIOP{}ASDFGHJKL:\"~|ZXCVBNM<>?"

type stroke struct {
	scan     byte
	extended bool // E0 prefix (grey arrows, Home, End, ...)
	shift    bool
	ctrl     bool
	alt      bool
}

var namedStrokes = map[string]stroke{
	"ENTER": {scan: 0x1C}, "ESC": {scan: 0x01}, "TAB": {scan: 0x0F}, "BS": {scan: 0x0E}, "BACKSPACE": {scan: 0x0E},
	"SPACE": {scan: 0x39},
	"UP":    {scan: 0x48, extended: true}, "DOWN": {scan: 0x50, extended: true},
	"LEFT": {scan: 0x4B, extended: true}, "RIGHT": {scan: 0x4D, extended: true},
	"HOME": {scan: 0x47, extended: true}, "END": {scan: 0x4F, extended: true},
	"PGUP": {scan: 0x49, extended: true}, "PGDN": {scan: 0x51, extended: true},
	"INS": {scan: 0x52, extended: true}, "DEL": {scan: 0x53, extended: true},
	"F1": {scan: 0x3B}, "F2": {scan: 0x3C}, "F3": {scan: 0x3D}, "F4": {scan: 0x3E}, "F5": {scan: 0x3F},
	"F6": {scan: 0x40}, "F7": {scan: 0x41}, "F8": {scan: 0x42}, "F9": {scan: 0x43}, "F10": {scan: 0x44},
	"F11": {scan: 0x57}, "F12": {scan: 0x58},
	"SHIFT+TAB": {scan: 0x0F, shift: true},
}

// ParseScanCodes turns the same text as ParseKeys into scan codes.
func ParseScanCodes(s string) ([]byte, error) {
	var out []byte
	add := func(k stroke) {
		if k.ctrl {
			out = append(out, scCtrl)
		}
		if k.alt {
			out = append(out, scAlt)
		}
		if k.shift {
			out = append(out, scLShift)
		}
		if k.extended {
			out = append(out, 0xE0)
		}
		out = append(out, k.scan)
		if k.extended {
			out = append(out, 0xE0)
		}
		out = append(out, k.scan|0x80)
		if k.shift {
			out = append(out, scLShift|0x80)
		}
		if k.alt {
			out = append(out, scAlt|0x80)
		}
		if k.ctrl {
			out = append(out, scCtrl|0x80)
		}
	}
	char := func(c byte) stroke {
		return stroke{scan: scanOf[c], shift: strings.IndexByte(shiftedChars, c) >= 0}
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '{' && i+1 < len(s) && s[i+1] == '{':
			add(char('{'))
			i++
		case c == '}' && i+1 < len(s) && s[i+1] == '}':
			add(char('}'))
			i++
		case c == '{':
			end := strings.IndexByte(s[i:], '}')
			if end < 0 {
				return nil, fmt.Errorf("missing } after %q", s[i:])
			}
			k, err := namedStroke(strings.ToUpper(s[i+1 : i+end]))
			if err != nil {
				return nil, err
			}
			add(k)
			i += end
		case c == '\n':
			add(namedStrokes["ENTER"])
		case c == '\r':
		case c == '\t':
			add(namedStrokes["TAB"])
		case c >= 0x20 && c < 0x7F:
			add(char(c))
		default:
			return nil, fmt.Errorf("character %q cannot be typed (US keyboard, ASCII only)", rune(c))
		}
	}
	return out, nil
}

func namedStroke(n string) (stroke, error) {
	if k, ok := namedStrokes[n]; ok {
		return k, nil
	}
	if strings.HasPrefix(n, "CTRL+") && len(n) == 6 && n[5] >= 'A' && n[5] <= 'Z' {
		return stroke{scan: scanOf[n[5]+'a'-'A'], ctrl: true}, nil
	}
	if strings.HasPrefix(n, "ALT+") && len(n) == 5 {
		c := n[4]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if sc, ok := scanOf[c]; ok && (c >= 'a' && c <= 'z' || c >= '0' && c <= '9') {
			return stroke{scan: sc, alt: true}, nil
		}
	}
	return stroke{}, fmt.Errorf("unknown key {%s} (or not available through the keyboard controller)", n)
}

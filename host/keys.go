// Easy DOS Agent host - turning text into BIOS key codes (US layout).
//
// Copyright (C) 2026 Daniel Szentmiklosi. GPLv3, see LICENSE.

package main

import (
	"fmt"
	"strconv"
	"strings"
)

// scan codes of the US keyboard for printable characters: unshifted, shifted
var scanOf = map[byte]byte{}

func init() {
	rows := []struct {
		first byte
		plain string
		shift string
	}{
		{0x02, "1234567890-=", "!@#$%^&*()_+"},
		{0x10, "qwertyuiop[]", "QWERTYUIOP{}"},
		{0x1E, "asdfghjkl;'`", "ASDFGHJKL:\"~"},
		{0x2B, "\\zxcvbnm,./", "|ZXCVBNM<>?"},
	}
	for _, r := range rows {
		for i := 0; i < len(r.plain); i++ {
			scanOf[r.plain[i]] = r.first + byte(i)
			scanOf[r.shift[i]] = r.first + byte(i)
		}
	}
	scanOf[' '] = 0x39
}

// named keys: {ENTER}, {F1} ... and the codes the BIOS puts into its buffer
var namedKeys = map[string]uint16{
	"ENTER": 0x1C0D, "ESC": 0x011B, "TAB": 0x0F09, "BS": 0x0E08, "BACKSPACE": 0x0E08,
	"SPACE": 0x3920,
	"UP":    0x4800, "DOWN": 0x5000, "LEFT": 0x4B00, "RIGHT": 0x4D00,
	"HOME": 0x4700, "END": 0x4F00, "PGUP": 0x4900, "PGDN": 0x5100,
	"INS": 0x5200, "DEL": 0x5300,
	"F1": 0x3B00, "F2": 0x3C00, "F3": 0x3D00, "F4": 0x3E00, "F5": 0x3F00,
	"F6": 0x4000, "F7": 0x4100, "F8": 0x4200, "F9": 0x4300, "F10": 0x4400,
	"F11": 0x8500, "F12": 0x8600,
	"SHIFT+TAB": 0x0F00,
}

// KeyHelp is shown to people and to AI agents.
const KeyHelp = `Text is typed as it is. Special keys go in braces: {ENTER} {ESC} {TAB} {BS} {SPACE}
{UP} {DOWN} {LEFT} {RIGHT} {HOME} {END} {PGUP} {PGDN} {INS} {DEL} {F1}..{F12}
{CTRL+C} (any letter), {ALT+F} (any letter or digit), {SHIFT+TAB}, {{ and }} for a brace.
A newline in the text is the same as {ENTER}.`

// ParseKeys turns text with {KEY} names into BIOS key codes.
func ParseKeys(s string) ([]uint16, error) {
	var out []uint16
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '{' && i+1 < len(s) && s[i+1] == '{':
			out = append(out, uint16(scanOf['['])<<8|'{')
			i++
		case c == '}' && i+1 < len(s) && s[i+1] == '}':
			out = append(out, uint16(scanOf[']'])<<8|'}')
			i++
		case c == '{':
			end := strings.IndexByte(s[i:], '}')
			if end < 0 {
				return nil, fmt.Errorf("missing } after %q", s[i:])
			}
			k, err := namedKey(strings.ToUpper(s[i+1 : i+end]))
			if err != nil {
				return nil, err
			}
			out = append(out, k)
			i += end
		case c == '\n':
			out = append(out, namedKeys["ENTER"])
		case c == '\r':
			// ignore, "\r\n" is one Enter
		case c == '\t':
			out = append(out, namedKeys["TAB"])
		case c >= 0x20 && c < 0x7F:
			out = append(out, uint16(scanOf[c])<<8|uint16(c))
		default:
			return nil, fmt.Errorf("character %q cannot be typed (US keyboard, ASCII only)", rune(c))
		}
	}
	return out, nil
}

func namedKey(n string) (uint16, error) {
	if k, ok := namedKeys[n]; ok {
		return k, nil
	}
	if strings.HasPrefix(n, "CTRL+") && len(n) == 6 && n[5] >= 'A' && n[5] <= 'Z' {
		l := n[5] + 'a' - 'A'
		return uint16(scanOf[l])<<8 | uint16(n[5]-'A'+1), nil
	}
	if strings.HasPrefix(n, "ALT+") && len(n) == 5 {
		c := n[4]
		if c >= 'A' && c <= 'Z' {
			return uint16(scanOf[c+'a'-'A']) << 8, nil
		}
		if c >= '1' && c <= '9' {
			return uint16(0x78+c-'1') << 8, nil
		}
		if c == '0' {
			return 0x8100, nil
		}
	}
	if strings.HasPrefix(n, "CODE:") { // raw code for the brave: {CODE:1C0D}
		v, err := strconv.ParseUint(n[5:], 16, 16)
		if err == nil {
			return uint16(v), nil
		}
	}
	return 0, fmt.Errorf("unknown key {%s}", n)
}

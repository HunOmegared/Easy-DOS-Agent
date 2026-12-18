// Easy DOS Agent host - turning text into BIOS key codes (US layout).
//
// Copyright (C) 2026 Daniel Szentmiklosi. GPLv3, see LICENSE.

package main

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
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
func ParseKeys(s string) ([]uint16, error) { return parseKeysCP(s, codePages[437]) }

// parseKeysCP is ParseKeys for a machine with code page cp: letters like é or ő
// go into the BIOS buffer as their byte in that code page.
func parseKeysCP(s string, cp *CodePage) ([]uint16, error) {
	var out []uint16
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 0x80 {
			r, size := utf8.DecodeRuneInString(s[i:])
			b, ok := cp.Byte(r)
			if !ok || b < 0x80 {
				return nil, fmt.Errorf("character %q cannot be typed (not in the DOS machine's code page %d)", r, cp.Number)
			}
			out = append(out, uint16(b))
			i += size - 1
			continue
		}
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
			return nil, fmt.Errorf("character %q cannot be typed", rune(c))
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

// typingPart is a piece of text typed one way: through the BIOS buffer
// (bios=true) or as scan codes through the keyboard controller.
type typingPart struct {
	bios bool
	text string
}

// keys whose BIOS code does not depend on the keyboard layout
var biosSafeKeys = map[string]bool{"ENTER": true, "ESC": true, "TAB": true, "BS": true,
	"BACKSPACE": true, "SPACE": true}

// splitForKeyb splits text for a machine with a keyboard driver (KEYB): scan
// codes would be translated with the local layout (on a Hungarian keyboard Y
// and Z swap and most symbols move), so text goes into the BIOS buffer as it
// is, and only keys like {F10}, {UP} or {ALT+F} go through the controller,
// where programs with their own keyboard handler (menus) see them.
func splitForKeyb(s string) []typingPart {
	var parts []typingPart
	add := func(bios bool, t string) {
		if n := len(parts); n > 0 && parts[n-1].bios == bios {
			parts[n-1].text += t
			return
		}
		parts = append(parts, typingPart{bios, t})
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '{' && i+1 < len(s) && s[i+1] == '{' {
			add(true, "{{")
			i++
			continue
		}
		if c == '{' {
			end := strings.IndexByte(s[i:], '}')
			if end > 0 {
				name := strings.ToUpper(s[i+1 : i+end])
				add(biosSafeKeys[name], s[i:i+end+1])
				i += end
				continue
			}
		}
		add(true, s[i:i+1]) // bytes, so UTF-8 letters stay whole
	}
	return parts
}

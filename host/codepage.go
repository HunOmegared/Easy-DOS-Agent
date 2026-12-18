// Easy DOS Agent host - which code page the DOS machine uses.
//
// The agent reports the active code page in HELLO (after the name). Screen
// text, chat answers and text files are converted with it, so that for
// example Hungarian letters (code page 852) come out right.
//
// Copyright (C) 2026 Daniel Szentmiklosi. GPLv3, see LICENSE.

package main

import "fmt"

// CodePage maps the bytes of one DOS code page to Unicode and back.
type CodePage struct {
	Number  int
	table   [256]rune
	reverse map[rune]byte
}

var codePages = map[int]*CodePage{}

func init() {
	codePages[437] = newCodePage(437, cp437table)
	for n, up := range cpUpper {
		t := cp437table // control-character glyphs are the same everywhere
		copy(t[0x80:], up[:])
		codePages[n] = newCodePage(n, t)
	}
}

func newCodePage(n int, t [256]rune) *CodePage {
	cp := &CodePage{Number: n, table: t, reverse: map[rune]byte{}}
	for i := 0x80; i < 0x100; i++ {
		cp.reverse[t[i]] = byte(i)
	}
	return cp
}

// codePage gives the table for a code page number; unknown ones fall back to 437.
func codePage(n int) *CodePage {
	if cp, ok := codePages[n]; ok {
		return cp
	}
	return codePages[437]
}

// Rune maps a byte (a screen character or a byte of a text file) to Unicode.
func (cp *CodePage) Rune(c byte) rune {
	if c >= 0x20 && c < 0x7F {
		return rune(c)
	}
	if c == 0 {
		return ' '
	}
	return cp.table[c]
}

// Byte maps a Unicode character to this code page.
func (cp *CodePage) Byte(r rune) (byte, bool) {
	if r < 0x80 {
		return byte(r), true
	}
	b, ok := cp.reverse[r]
	return b, ok
}

func (cp *CodePage) String() string { return fmt.Sprintf("code page %d", cp.Number) }

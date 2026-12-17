// Easy DOS Agent host - reading the text screen.
//
// Copyright (C) 2026 Daniel Szentmiklosi. GPLv3, see LICENSE.

package main

import (
	"fmt"
	"strings"
)

// Screen is a text screen as read from the DOS machine.
type Screen struct {
	Video Video
	Lines []string // without trailing spaces
}

// String gives a header line and the screen with a frame, so an AI can see
// where empty lines and the cursor are.
func (s Screen) String() string {
	var b strings.Builder
	v := s.Video
	fmt.Fprintf(&b, "Text mode %d, %dx%d, cursor at row %d column %d (counted from 1)\n",
		v.Mode, v.Cols, v.Rows(), int(v.CursorRow)+1, int(v.CursorCol)+1)
	for _, l := range s.Lines {
		b.WriteString(l)
		b.WriteByte('\n')
	}
	return b.String()
}

// ReadScreen reads the visible text page.
func (a *Agent) ReadScreen() (Screen, error) {
	v, err := a.Video()
	if err != nil {
		return Screen{}, err
	}
	if !v.TextMode() {
		return Screen{Video: v}, fmt.Errorf("the screen is in graphics mode %02Xh; reading graphics is not supported yet", v.Mode)
	}
	cols, rows := int(v.Cols), v.Rows()
	if cols < 20 || cols > 132 || rows > 60 {
		return Screen{Video: v}, fmt.Errorf("unusual text screen size %dx%d", cols, rows)
	}
	raw, err := a.Peek(v.Segment(), v.PageOffset, cols*rows*2)
	if err != nil {
		return Screen{Video: v}, err
	}
	return Screen{Video: v, Lines: textLines(raw, cols, rows)}, nil
}

func textLines(raw []byte, cols, rows int) []string {
	lines := make([]string, rows)
	for r := 0; r < rows; r++ {
		var b strings.Builder
		for c := 0; c < cols; c++ {
			b.WriteRune(cp437(raw[(r*cols+c)*2]))
		}
		lines[r] = strings.TrimRight(b.String(), " ")
	}
	return lines
}

// cp437 maps a screen character to Unicode, so box drawing shows correctly.
func cp437(c byte) rune {
	if c >= 0x20 && c < 0x7F {
		return rune(c)
	}
	if c == 0 {
		return ' '
	}
	return cp437table[c]
}

var cp437table = [256]rune{
	' ', '☺', '☻', '♥', '♦', '♣', '♠', '•', '◘', '○', '◙', '♂', '♀', '♪', '♫', '☼',
	'►', '◄', '↕', '‼', '¶', '§', '▬', '↨', '↑', '↓', '→', '←', '∟', '↔', '▲', '▼',
	' ', '!', '"', '#', '$', '%', '&', '\'', '(', ')', '*', '+', ',', '-', '.', '/',
	'0', '1', '2', '3', '4', '5', '6', '7', '8', '9', ':', ';', '<', '=', '>', '?',
	'@', 'A', 'B', 'C', 'D', 'E', 'F', 'G', 'H', 'I', 'J', 'K', 'L', 'M', 'N', 'O',
	'P', 'Q', 'R', 'S', 'T', 'U', 'V', 'W', 'X', 'Y', 'Z', '[', '\\', ']', '^', '_',
	'`', 'a', 'b', 'c', 'd', 'e', 'f', 'g', 'h', 'i', 'j', 'k', 'l', 'm', 'n', 'o',
	'p', 'q', 'r', 's', 't', 'u', 'v', 'w', 'x', 'y', 'z', '{', '|', '}', '~', '⌂',
	'Ç', 'ü', 'é', 'â', 'ä', 'à', 'å', 'ç', 'ê', 'ë', 'è', 'ï', 'î', 'ì', 'Ä', 'Å',
	'É', 'æ', 'Æ', 'ô', 'ö', 'ò', 'û', 'ù', 'ÿ', 'Ö', 'Ü', '¢', '£', '¥', '₧', 'ƒ',
	'á', 'í', 'ó', 'ú', 'ñ', 'Ñ', 'ª', 'º', '¿', '⌐', '¬', '½', '¼', '¡', '«', '»',
	'░', '▒', '▓', '│', '┤', '╡', '╢', '╖', '╕', '╣', '║', '╗', '╝', '╜', '╛', '┐',
	'└', '┴', '┬', '├', '─', '┼', '╞', '╟', '╚', '╔', '╩', '╦', '╠', '═', '╬', '╧',
	'╨', '╤', '╥', '╙', '╘', '╒', '╓', '╫', '╪', '┘', '┌', '█', '▄', '▌', '▐', '▀',
	'α', 'ß', 'Γ', 'π', 'Σ', 'σ', 'µ', 'τ', 'Φ', 'Θ', 'Ω', 'δ', '∞', 'φ', 'ε', '∩',
	'≡', '±', '≥', '≤', '⌠', '⌡', '÷', '≈', '°', '∙', '·', '√', 'ⁿ', '²', '■', ' ',
}

package main

import (
	"io"
	"os"
	"strings"
	"unicode"
)

// screen is where text goes and what it can show there.
type screen struct {
	w     io.Writer
	width int
	// live means that a line can be overwritten in place, color that escape codes
	// for colour are welcome. Neither is true for a file or a CI log.
	live, color bool
}

const (
	defaultWidth = 80
	minWidth     = 40
)

func screenOf(f *os.File) screen {
	s := screen{w: f, width: defaultWidth}
	columns, tty := terminalSize(f)
	if !tty || os.Getenv("TERM") == "dumb" {
		return s
	}
	if columns > 0 {
		s.width = max(columns, minWidth)
	}
	s.live = true
	s.color = os.Getenv("NO_COLOR") == ""
	return s
}

// style is an ANSI code. Whatever is coloured also says it in words.
type style string

const (
	plain  style = ""
	bold   style = "1"
	faint  style = "2"
	red    style = "31"
	green  style = "32"
	yellow style = "33"
)

func (s screen) paint(st style, text string) string {
	if !s.color || st == plain || text == "" {
		return text
	}
	return "\x1b[" + string(st) + "m" + text + "\x1b[0m"
}

// cells is how many columns a text takes in a terminal, where Hangul and other
// East Asian characters take two.
func cells(text string) int {
	n := 0
	for _, r := range text {
		n += runeCells(r)
	}
	return n
}

// wide lists the characters a terminal draws two columns wide, from Unicode's East
// Asian Width table (W and F), in ranges as coarse as terminals treat them.
var wide = []struct{ from, to rune }{
	{0x1100, 0x115F},   // Hangul Jamo
	{0x2E80, 0x303E},   // CJK radicals and punctuation
	{0x3041, 0xA4CF},   // kana, CJK ideographs, Yi
	{0xA960, 0xA97F},   // Hangul Jamo Extended-A
	{0xAC00, 0xD7A3},   // Hangul syllables
	{0xF900, 0xFAFF},   // CJK compatibility ideographs
	{0xFE30, 0xFE6F},   // CJK compatibility forms
	{0xFF00, 0xFF60},   // fullwidth forms
	{0xFFE0, 0xFFE6},   // fullwidth signs
	{0x1F300, 0x1F64F}, // pictographs
	{0x20000, 0x3FFFD}, // more CJK ideographs
}

func runeCells(r rune) int {
	if unicode.In(r, unicode.Mn, unicode.Cf, unicode.Cc) {
		return 0 // combining marks and control characters
	}
	for _, w := range wide {
		if r >= w.from && r <= w.to {
			return 2
		}
	}
	return 1
}

func padRight(text string, width int) string {
	return text + strings.Repeat(" ", max(width-cells(text), 0))
}

func padLeft(text string, width int) string {
	return strings.Repeat(" ", max(width-cells(text), 0)) + text
}

// clip cuts a text to the given number of columns.
func clip(text string, width int) string {
	n := 0
	for i, r := range text {
		if n += runeCells(r); n > width {
			return text[:i]
		}
	}
	return text
}

// wrap breaks a text between words into lines of at most width columns. A word
// longer than a line stays in one piece: half an address helps nobody.
func wrap(text string, width int) []string {
	var lines []string
	line, used := "", 0
	for _, word := range strings.Fields(text) {
		n := cells(word)
		if line != "" && used+1+n > width {
			lines = append(lines, line)
			line, used = "", 0
		}
		if line != "" {
			line += " "
			used++
		}
		line += word
		used += n
	}
	if line != "" {
		lines = append(lines, line)
	}
	return lines
}

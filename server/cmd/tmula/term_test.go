package main

import (
	"bytes"
	"strings"
	"testing"
)

// TestCells: Hangul takes two columns. Counting runes or bytes instead is what makes
// Korean tables fall apart.
func TestCells(t *testing.T) {
	for text, want := range map[string]int{
		"":             0,
		"GET /cart":    9,
		"단계":           4,
		"초당 36건":       9,
		"4.8×":         4, // the multiplication sign is narrow
		"ｆｕｌｌ":         8,
		"e\u0301":      1, // a combining accent sits on the letter before it
		"tmula 를 열었어요": 17,
	} {
		if got := cells(text); got != want {
			t.Errorf("cells(%q) = %d, want %d", text, got, want)
		}
	}
	if got := clip("가나다", 5); got != "가나" {
		t.Errorf("clip = %q, want two whole characters: half a syllable cannot be drawn", got)
	}
}

func TestWrap(t *testing.T) {
	text := "From about 42 requests/s on, 5 in 10 requests failed, mostly with 503."
	lines := wrap(text, 30)
	for _, line := range lines {
		if cells(line) > 30 {
			t.Errorf("line %q is wider than 30 columns", line)
		}
	}
	if got := strings.Join(lines, " "); got != text {
		t.Errorf("wrapping changed the words:\n%s\n%s", got, text)
	}
	long := "/api/v1/accounts/very/long/address/that/does/not/fit"
	if got := wrap("see "+long, 20); len(got) != 2 || got[1] != long {
		t.Errorf("wrap = %q, want the address in one piece on its own line", got)
	}
}

// TestTableLinesUpInKorean: the columns of a table start at the same place in every
// row, whatever mix of Hangul and Latin stands before them.
func TestTableLinesUpInKorean(t *testing.T) {
	var out bytes.Buffer
	printTable(screen{w: &out, width: 80},
		[]string{"단계", "실패", "혼자 -> 여럿", "혼자 성공", "결과"},
		[][]string{
			{"GET /browse", "0/265", "8 ms -> 7 ms", "12/12", "끝까지 괜찮아요"},
			{"결제", "51/141", "703 ms -> 1.2초", "10/10", "초당 43건에서 무너졌어요"},
			{"POST /cart", none, none, none, "여기까지 온 방문자가 없어요"},
		}, make([]style, 3), make([]string, 3))
	lines := strings.Split(strings.TrimRight(out.String(), "\n"), "\n")
	var starts []int
	for _, phrase := range []string{"결과", "끝까지", "초당", "여기까지"} {
		found := false
		for _, line := range lines {
			if i := strings.Index(line, phrase); i >= 0 {
				starts, found = append(starts, cells(line[:i])), true
				break
			}
		}
		if !found {
			t.Fatalf("%q is missing:\n%s", phrase, out.String())
		}
	}
	for _, s := range starts {
		if s != starts[0] {
			t.Errorf("the last column starts at %v, want one place for all rows:\n%s", starts, out.String())
			break
		}
	}
	for _, line := range lines {
		if cells(line) > 80 {
			t.Errorf("line is %d columns wide, want at most 80: %q", cells(line), line)
		}
	}
}

// TestTableNarrow: on a narrow terminal, a long name moves to a line of its own rather
// than squeezing the result into a column of three letters.
func TestTableNarrow(t *testing.T) {
	var out bytes.Buffer
	name := "GET /api/v2/organizations/{id}/members/{id}/permissions"
	printTable(screen{w: &out, width: 60}, []string{"Step", "Failed", "Result"},
		[][]string{{name, "3 of 120", "fails about 1 in 40 times, even alone"}, {"GET /", "0 of 9", "fine all the way"}},
		make([]style, 2), make([]string, 2))
	lines := strings.Split(out.String(), "\n")
	if strings.TrimSpace(lines[1]) != name {
		t.Errorf("second line = %q, want the long name alone", lines[1])
	}
	for i, line := range lines {
		if i != 1 && cells(line) > 60 {
			t.Errorf("line is %d columns wide, want at most 60: %q", cells(line), line)
		}
	}
}

// TestTableNotes: a note stands below its row, and a row without a phrase is still a
// row.
func TestTableNotes(t *testing.T) {
	var out bytes.Buffer
	printTable(screen{w: &out, width: 40}, []string{"Step", "Visitors", ""},
		[][]string{{"GET /a", "100%", ""}, {"POST /b", "59%", "goes out empty"}},
		make([]style, 2), []string{"", `e.g. 15:04:05 POST /b -> 500 "no stock left"`})
	want := "  Step     Visitors\n" +
		"  GET /a       100%\n" +
		"  POST /b       59%  goes out empty\n" +
		"    e.g. 15:04:05 POST /b -> 500 \"no\n" +
		"    stock left\"\n"
	if out.String() != want {
		t.Errorf("table:\n%s\nwant:\n%s", out.String(), want)
	}
}

// TestPaint: colour is an extra. Without it the text is the same, letter by letter.
func TestPaint(t *testing.T) {
	if got := (screen{}).paint(red, "broke"); got != "broke" {
		t.Errorf("without colour paint = %q, want the bare word", got)
	}
	if got := (screen{color: true}).paint(red, "broke"); got != "\x1b[31mbroke\x1b[0m" {
		t.Errorf("paint = %q, want the word between escape codes", got)
	}
}

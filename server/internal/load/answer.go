package load

import (
	"encoding/json"
	"errors"
	"html"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/chordpli/tmula/server/internal/mask"
)

// maxAnswer is how many characters of a refusal are kept: enough for an error
// message, little enough to keep one for every failed request.
const maxAnswer = 200

var (
	pageTitle = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)
	// longWord matches what no error message is made of: tokens, request ids, hashes.
	longWord = regexp.MustCompile(`[A-Za-z0-9_\-+/=.]{16,}`)
)

// Answer is what the server wrote when it refused the request, in one line. Nothing
// says sooner why a request failed. It is empty for a request that went through and
// for an answer that is not text; of an HTML error page only the title is left. Of an
// answer that lacks a value for the next steps it has the names of what is there.
//
// The line ends up in results that are kept and passed on. So whatever tells who somebody
// is, what the server repeats of the secrets it was sent, anything else that has the name of
// one, and words that look like tokens or ids are cut out of it.
func (sr StepResult) Answer() string {
	if errors.Is(sr.Err, errIncomplete) {
		var root any
		if json.Unmarshal(sr.Resp.Body, &root) != nil {
			return ""
		}
		return "{" + strings.Join(fieldNames(root), ", ") + "}"
	}
	if sr.Resp.StatusCode < 400 || len(sr.Resp.Body) == 0 {
		return ""
	}
	// Cleaning goes first: cutting at the end could leave a piece of a token that no
	// longer looks like one. A few times the length kept is enough to look at.
	raw := sr.Resp.Body[:min(len(sr.Resp.Body), 16*maxAnswer)]
	for i := 0; i < utf8.UTFMax && !utf8.Valid(raw) && len(raw) > 0; i++ {
		raw = raw[:len(raw)-1] // the cut went through a character
	}
	if !utf8.Valid(raw) {
		return ""
	}
	text := strings.TrimSpace(string(raw))
	if strings.HasPrefix(text, "<") {
		title := pageTitle.FindStringSubmatch(text)
		if title == nil {
			return ""
		}
		text = html.UnescapeString(title[1])
	}
	if strings.ContainsFunc(text, func(r rune) bool { return unicode.IsControl(r) && !unicode.IsSpace(r) }) {
		return ""
	}
	text = withoutRepeated(text, sr.Resp.secrets, len(raw) < len(sr.Resp.Body))
	text = withoutNamed(mask.People(readable(text)))
	text = longWord.ReplaceAllStringFunc(text, func(word string) string {
		// A long plain word, a path or a sentence without spaces has no digits in it.
		if !strings.ContainsAny(word, "0123456789") {
			return word
		}
		return "…"
	})
	text = strings.Join(strings.Fields(text), " ")
	if n := []rune(text); len(n) > maxAnswer {
		text = strings.TrimSpace(string(n[:maxAnswer])) + "…"
	}
	return text
}

// withoutNamed cuts out the values of what has the name of a secret, whoever they belong to.
// A "code" is what went wrong here.
func withoutNamed(text string) string {
	var b strings.Builder
	from := 0
	for _, f := range mask.InText(text) {
		if !strings.EqualFold(f.Name, "code") {
			b.WriteString(text[from:f.From] + "…")
			from = f.To
		}
	}
	return b.String() + text[from:]
}

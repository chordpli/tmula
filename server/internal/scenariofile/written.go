package scenariofile

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"regexp"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v2"

	"github.com/chordpli/tmula/server/internal/domain"
)

// written is a part of a scenario the way it stands in the file. YAML has ideas of its own
// about values without quotes: it takes 0042 for 34, 1.10 for 1.1 and NO for false. So a
// value stays a text until it is known what it is for.
type written struct {
	kind   kind
	fields map[string]written
	list   []written
	text   string
	// bare is what YAML makes of a text without quotes: a bool or a number. It is nil if
	// that is a text to YAML, too.
	bare any
}

type kind int

const (
	nothing kind = iota // "key:", "key: ~" and "key: null"
	text
	list
	fields
)

// UnmarshalYAML keeps the value and what it was written like.
func (w *written) UnmarshalYAML(read func(any) error) error {
	var v any
	if err := read(&v); err != nil {
		return err
	}
	switch v.(type) {
	case nil:
		return nil
	case map[any]any:
		w.kind = fields
		return read(&w.fields)
	case []any:
		w.kind = list
		return read(&w.list)
	case string:
	default:
		w.bare = v
	}
	w.kind = text
	return read(&w.text)
}

// UnmarshalText is asked for "null" and "~" in quotes, which UnmarshalYAML never sees.
func (w *written) UnmarshalText(raw []byte) error {
	w.kind, w.text = text, string(raw)
	return nil
}

// readDocument reads the one document a file has.
func readDocument(data []byte) (written, error) {
	d := yaml.NewDecoder(bytes.NewReader(data))
	d.SetStrict(true)
	var doc written
	for {
		var next written
		switch err := d.Decode(&next); {
		case errors.Is(err, io.EOF):
			return doc, nil
		case err != nil:
			return written{}, err
		case next.kind == nothing:
		case doc.kind != nothing:
			// Only one of them would run, and nobody would notice.
			return written{}, domain.Tell(
				"there is a second scenario after a line with ---. Put it into a file of its own",
				"--- 줄 뒤에 시나리오가 하나 더 있어요. 파일을 나눠 주세요")
		default:
			doc = next
		}
	}
}

// value is what w means where anything may stand, such as in a body. A bare value is a
// number, true or false only if JSON has it that way. The others were meant as a text: the
// phone number 01012345678, the country NO.
func (w written) value() any {
	switch w.kind {
	case nothing:
		return nil
	case list:
		out := make([]any, len(w.list))
		for i, v := range w.list {
			out[i] = v.value()
		}
		return out
	case fields:
		out := make(map[string]any, len(w.fields))
		for k, v := range w.fields {
			out[k] = v.value()
		}
		return out
	}
	switch bare := w.bare.(type) {
	case nil:
	case bool:
		if strings.EqualFold(w.text, strconv.FormatBool(bare)) {
			return bare
		}
	default:
		if json.Valid([]byte(w.text)) {
			return json.Number(w.text) // with all its digits
		}
		if n, err := strconv.ParseFloat(w.text, 64); err == nil && looseDecimalRE.MatchString(w.text) {
			return n
		}
	}
	return w.text
}

var (
	// looseDecimalRE is a number that lacks a digit JSON insists on: .5 or 5.
	looseDecimalRE = regexp.MustCompile(`^-?(\.[0-9]+|[1-9][0-9]*\.|0\.)$`)
	wholeRE        = regexp.MustCompile(`^([-+]?)0*([0-9]+)$`)
)

// number is what w means where a number belongs. Zeros in front change nothing about it.
func (w written) number() (float64, bool) {
	if wholeRE.MatchString(w.text) && w.bare != nil {
		n, err := strconv.ParseFloat(w.text, 64)
		return n, err == nil
	}
	switch n := w.bare.(type) {
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case uint64:
		return float64(n), true
	case float64:
		return n, !math.IsInf(n, 0) && !math.IsNaN(n)
	}
	return 0, false
}

// whole is number for one without a fraction, with all its digits.
func (w written) whole() (int64, bool) {
	if m := wholeRE.FindStringSubmatch(w.text); m != nil && w.bare != nil {
		n, err := strconv.ParseInt(m[1]+m[2], 10, 64)
		return n, err == nil
	}
	n, ok := w.number()
	return int64(n), ok && n == math.Trunc(n) && math.Abs(n) < 1<<63
}

// String is for messages about a value that is out of place.
func (w written) String() string {
	switch {
	case w.kind == nothing:
		return "nothing"
	case w.kind == list:
		return "a list"
	case w.kind == fields:
		return "keys and values"
	case w.bare == nil:
		return fmt.Sprintf("%q", w.text)
	}
	return w.text
}

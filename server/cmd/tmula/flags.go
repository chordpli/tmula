package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"time"
)

// newFlags starts the flag set of a command. All commands take --lang.
func newFlags(name string, l lang) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	// Help and complaints are ours: Go's would list every flag from A to Z.
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}
	fs.Func("lang", l.say("`language`, en or ko (default: the one of your terminal)", "`언어`. en 또는 ko(기본값: 터미널 언어)"),
		func(v string) error {
			if v != string(english) && v != string(korean) {
				return errors.New(l.say("choose en or ko", "en이나 ko를 고르세요"))
			}
			return nil
		})
	return fs
}

// lengthFlag adds a flag for a length of time, in whole seconds: 40, 40s or 2m.
func lengthFlag(fs *flag.FlagSet, seconds *int, name, usage string, l lang) {
	fs.Func(name, usage, func(v string) error {
		length, err := time.ParseDuration(v)
		if n, noUnit := strconv.ParseUint(v, 10, 31); noUnit == nil {
			length, err = time.Duration(n)*time.Second, nil
		}
		if err != nil || length < time.Second {
			return errors.New(l.say("write a time of at least a second, like 40, 40s or 2m", "40, 40s, 2m처럼 1초 이상으로 써 주세요"))
		}
		*seconds = int(math.Ceil(length.Seconds()))
		return nil
	})
}

// otherNames is what other load testing tools call flags of ours.
var otherNames = map[string]string{
	"duration": "for", "time": "for", "vus": "users", "concurrency": "users", "connections": "users",
	"rps": "peak", "qps": "peak", "rate": "peak", "url": "target", "host": "target",
}

// parseFlags reads the flags wherever they stand and returns the other arguments.
// Go's flag package stops at the first argument that is not a flag, so in
// `tmula run access.log --peak 120` it would never see the peak.
func parseFlags(fs *flag.FlagSet, args []string, l lang) ([]string, error) {
	var rest []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, flagError(fs, err, l)
		}
		if fs.NArg() == 0 {
			return rest, nil
		}
		rest = append(rest, fs.Arg(0))
		args = fs.Args()[1:]
	}
}

// errHelpAll asks for the help with every flag in it.
var errHelpAll = fmt.Errorf("%w: all of it", flag.ErrHelp)

// flagError puts the flag package's complaints into words that say what to do.
func flagError(fs *flag.FlagSet, err error, l lang) error {
	if errors.Is(err, flag.ErrHelp) {
		return err
	}
	text := err.Error()
	if name, ok := strings.CutPrefix(text, "flag provided but not defined: -"); ok {
		if name == "help-all" {
			return errHelpAll
		}
		var known []string
		fs.VisitAll(func(f *flag.Flag) {
			if f.Usage != "" { // else it is a former name, and nobody should learn it
				known = append(known, f.Name)
			}
		})
		hit := otherNames[name]
		if fs.Lookup(hit) == nil {
			hit = nearest(name, known)
		}
		if hit != "" {
			return l.fail(
				fmt.Sprintf("unknown flag --%s. Did you mean --%s?", name, hit),
				fmt.Sprintf("--%s 플래그는 없어요. 혹시 --%s인가요?", name, hit))
		}
		return l.fail(
			fmt.Sprintf("unknown flag --%s. All flags: %s --help", name, fs.Name()),
			fmt.Sprintf("--%s 플래그는 없어요. 쓸 수 있는 플래그는 %s --help로 볼 수 있어요", name, fs.Name()))
	}
	if name, ok := strings.CutPrefix(text, "flag needs an argument: -"); ok {
		return l.fail(fmt.Sprintf("--%s needs a value", name), fmt.Sprintf("--%s 뒤에 값이 필요해요", name))
	}
	// invalid value "x" for flag -peak: parse error
	// invalid boolean value "x" for -yes: parse error
	var value string
	text = strings.Replace(strings.Replace(text, "boolean value", "value", 1), "for flag -", "for -", 1)
	if _, scanErr := fmt.Sscanf(text, "invalid value %q", &value); scanErr != nil {
		return err
	}
	_, text, _ = strings.Cut(text, fmt.Sprintf("%q for -", value))
	name, reason, _ := strings.Cut(text, ": ")
	if f := fs.Lookup(name); f != nil && (reason == "parse error" || reason == "value out of range") {
		switch f.Value.(flag.Getter).Get().(type) {
		case time.Duration:
			reason = l.say("write it like 90s or 10m", "90s나 10m처럼 써 주세요")
		case bool:
			reason = l.say("it stands alone, without a value", "값 없이 혼자 쓰는 플래그예요")
		default:
			reason = l.say("it takes a number", "숫자를 써 주세요")
		}
	}
	return l.fail(
		fmt.Sprintf("--%s %s does not work: %s", name, value, reason),
		fmt.Sprintf("--%s %s 부분이 잘못됐어요. %s", name, value, reason))
}

// unexpected is the answer to a word a command has no use for.
func unexpected(l lang, fs *flag.FlagSet, word string) error {
	return l.fail(
		fmt.Sprintf("%s has no use for %q. What it takes: %s --help", fs.Name(), word, fs.Name()),
		fmt.Sprintf("%s 뒤에 %q는 쓸 수 없어요. 쓸 수 있는 것은 %s --help로 볼 수 있어요", fs.Name(), word, fs.Name()))
}

// given reports which flags stand on the command line, whatever their value.
func given(fs *flag.FlagSet) map[string]bool {
	out := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) { out[f.Name] = true })
	return out
}

// nearest returns the word that was most likely meant by a mistyped or shortened
// one, or "".
func nearest(word string, known []string) string {
	best, limit := "", 3
	if len(word) <= 3 {
		limit = 2 // two changes turn any short word into any other
	}
	for _, k := range known {
		if len(word) >= 2 && strings.HasPrefix(k, word) {
			return k
		}
		if d := typos(word, k); d < limit {
			best, limit = k, d
		}
	}
	return best
}

// typos counts the slips between two words: a letter missing, added, replaced or
// swapped with its neighbor.
func typos(a, b string) int {
	d := make([][]int, len(a)+1)
	for i := range d {
		d[i] = make([]int, len(b)+1)
		d[i][0] = i
	}
	for j := range d[0] {
		d[0][j] = j
	}
	for i := 1; i <= len(a); i++ {
		for j := 1; j <= len(b); j++ {
			change := 1
			if a[i-1] == b[j-1] {
				change = 0
			}
			d[i][j] = min(d[i-1][j]+1, d[i][j-1]+1, d[i-1][j-1]+change)
			if i > 1 && j > 1 && a[i-1] == b[j-2] && a[i-2] == b[j-1] {
				d[i][j] = min(d[i][j], d[i-2][j-2]+1)
			}
		}
	}
	return d[len(a)][len(b)]
}

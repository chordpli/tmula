package main

import (
	"errors"
	"os"
	"strings"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/verdict"
)

// lang is the language the command talks in. Commands, flags and numbers are the
// same in both.
type lang string

const (
	english = lang(verdict.LangEnglish)
	korean  = lang(verdict.LangKorean)
)

// say picks the phrase for a language. Having the pair side by side is what makes a
// missing translation impossible; internal/verdict does it the same way.
func (l lang) say(en, ko string) string {
	if l == korean {
		return ko
	}
	return en
}

// fail is say for errors.
func (l lang) fail(en, ko string) error { return errors.New(l.say(en, ko)) }

// words is what an error has to say to the user. Those that were not made for them say it
// in English.
func (l lang) words(err error) string {
	if text := domain.InWords(err); text != nil {
		return text[string(l)]
	}
	return packageRE.ReplaceAllString(err.Error(), "$1")
}

// about puts the name of a file in front of what is wrong with it.
func (l lang) about(file string, err error) error { return errors.New(file + ": " + l.words(err)) }

// langOf finds the language before any flag is parsed, because the answer to a
// mistyped flag has to be readable too: --lang, else the locale of the terminal.
func langOf(args []string) lang {
	for i, a := range args {
		name, value, joined := strings.Cut(strings.TrimLeft(a, "-"), "=")
		if name != "lang" || !strings.HasPrefix(a, "-") {
			continue
		}
		if !joined && i+1 < len(args) {
			value = args[i+1]
		}
		return localeLang(value)
	}
	for _, name := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		if v := os.Getenv(name); v != "" {
			return localeLang(v)
		}
	}
	return english
}

func localeLang(locale string) lang {
	if strings.HasPrefix(strings.ToLower(locale), "ko") {
		return korean
	}
	return english
}

package domain

import "errors"

// told is an error for the person in front of the screen. It says in each language what
// is wrong, and what to do about it if that is not obvious.
type told struct {
	text  Text
	cause error
}

func (e *told) Error() string { return e.text[English] }
func (e *told) Unwrap() error { return e.cause }

// Tell makes an error that says the same in English and in Korean. Errors that only a
// developer of tmula can do something about don't need it.
func Tell(en, ko string) error { return &told{text: Text{English: en, Korean: ko}} }

// TellWhy makes an error of what did not work, in both languages, followed by why.
func TellWhy(en, ko string, why error) error {
	words := InAnyWords(why)
	return &told{Text{English: en + words[English], Korean: ko + words[Korean]}, why}
}

// InWords is what an error has to say to a person, in every language there is, or nil if
// it was not made for one. What was put in front of it on the way up is for developers
// and gets lost.
func InWords(err error) Text {
	var t *told
	if errors.As(err, &t) {
		return t.text
	}
	return nil
}

// InAnyWords is InWords, or the bare error in place of a translation.
func InAnyWords(err error) Text {
	if words := InWords(err); words != nil {
		return words
	}
	return Text{English: err.Error(), Korean: err.Error()}
}

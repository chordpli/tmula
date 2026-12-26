package domain

import (
	"errors"
	"fmt"
	"testing"
)

func TestAnErrorInWords(t *testing.T) {
	err := fmt.Errorf("importer: read: %w", Tell("the file is empty", "파일이 비어 있어요"))
	if got := InWords(err); got[English] != "the file is empty" || got[Korean] != "파일이 비어 있어요" {
		t.Errorf("got %v, want both languages without what is in front", got)
	}
	if err.Error() != "importer: read: the file is empty" {
		t.Errorf("a developer still gets all of it, not %q", err)
	}
	cause := errors.New("EOF")
	err = TellWhy("signing in failed: ", "로그인하지 못했어요. ", fmt.Errorf("x: %w", cause))
	if got := InWords(err); got[English] != "signing in failed: x: EOF" || got[Korean] != "로그인하지 못했어요. x: EOF" || !errors.Is(err, cause) {
		t.Errorf("got %v for an error with a cause", got)
	}
	err = TellWhy("signing in failed: ", "로그인하지 못했어요. ", Tell("no answer", "답이 없어요"))
	if got := InWords(err); got[English] != "signing in failed: no answer" || got[Korean] != "로그인하지 못했어요. 답이 없어요" {
		t.Errorf("got %v for an error whose cause has words, too", got)
	}
	if got := InWords(cause); got != nil {
		t.Errorf("got %v for an error that was not made for a person", got)
	}
}

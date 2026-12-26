package load

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestAnswerIsTheServersOwnReason(t *testing.T) {
	long := strings.Repeat("가나다라 ", 200)
	for name, c := range map[string]struct {
		status int
		body   string
		want   string
	}{
		"json":                        {400, "{\n  \"error\": \"sku is required\"\n}", `{ "error": "sku is required" }`},
		"plain text":                  {503, "  pool exhausted\n", "pool exhausted"},
		"an error page":               {502, "<html>\r\n<head><title>502 Bad Gateway</title></head><body>…", "502 Bad Gateway"},
		"a page without title":        {500, "<p>oops</p>", ""},
		"a token":                     {401, `{"error":"bad token eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.abc"}`, `{"error":"bad token …"}`},
		"a request id":                {500, `{"message":"boom","requestId":"3f2b8c1e-77aa-4b1e-9c1d-1234567890ab"}`, `{"message":"boom","requestId":"…"}`},
		"an e-mail address":           {404, "no user kim.min@example.co.kr here", "no user {email} here"},
		"what it was sent, as JSON":   {422, `{"detail":[{"msg":"Field required","input":{"email":"a@b.co","password":"J1pw!x","n":1}}]}`, `{"detail":[{"msg":"Field required","input":{"email":"…","password":"…","n":1}}]}`},
		"what it was sent, as text":   {401, `{"error":"wrong","got":"{\"password\":\"M1pw!q\",\"user\":\"kim\"}"}`, `{"error":"wrong","got":"{\"password\":\"…\",\"user\":\"kim\"}"}`},
		"what it was sent, as a form": {422, "bad form: password=J3pw!y&user=kim", "bad form: password=…&user=kim"},
		"what it was sent, in Go":     {400, "bad login {User:kim Password:J1pw!x}", "bad login {User:kim Password:…}"},
		"what it was sent, in Ruby":   {400, `bad login {:password=>"J1pw!x", :user=>"kim"}`, `bad login {:password=>"…", :user=>"kim"}`},
		"a sentence about a password": {400, "password: must have at least 8 characters", "password: must have at least 8 characters"},
		"what is wrong with it":       {422, `{"password":["must be longer"]}`, `{"password":["must be longer"]}`},
		"what is escaped":             {400, `{"message":"\uc11c\ubc84 \uc624\ub958 \ud83d\ude00","\ube44\ubc00\ubc88\ud638":"J1pw"}`, `{"message":"서버 오류 😀","비밀번호":"…"}`},
		"the code of an error":        {409, `{"code":"OUT_OF_STOCK","status":409}`, `{"code":"OUT_OF_STOCK","status":409}`},
		"long but only words":         {500, "InsufficientStockException", "InsufficientStockException"},
		"an answer that worked":       {200, "hello", ""},
		"not text":                    {500, "\x00\x01\x02", ""},
		"not UTF-8":                   {500, "\xff\xfe abc", ""},
		"nothing":                     {500, "", ""},
	} {
		got := StepResult{Resp: Response{StatusCode: c.status, Body: []byte(c.body)}}.Answer()
		if got != c.want {
			t.Errorf("%s: got %q, want %q", name, got, c.want)
		}
	}

	got := StepResult{Resp: Response{StatusCode: 500, Body: []byte(long)}}.Answer()
	if n := utf8.RuneCountInString(got); n > maxAnswer+1 || n < maxAnswer-5 || !strings.HasSuffix(got, "…") || !utf8.ValidString(got) {
		t.Errorf("a long answer gives %d characters: %q", n, got)
	}
}

// Whoever has to correct "extract" wants to know what the server sends instead.
func TestAnswerNamesWhatIsThere(t *testing.T) {
	sr := StepResult{Err: fmt.Errorf("%w: x", errIncomplete), Resp: Response{StatusCode: 200, Body: []byte(`{"data":{"id":7,"token":"s3cret"},"ok":true}`)}}
	if got := sr.Answer(); got != "{data.id, data.token, ok}" {
		t.Errorf("got %q, want the names and nothing else", got)
	}
}

// A cut in the middle must not leave the beginning of a token behind.
func TestAnswerDoesNotLeaveHalfAToken(t *testing.T) {
	body := strings.Repeat("x ", 95) + "Zx9" + strings.Repeat("Q7", 40)
	got := StepResult{Resp: Response{StatusCode: 401, Body: []byte(body)}}.Answer()
	if strings.Contains(got, "Zx9") {
		t.Errorf("a piece of the token is left: %q", got)
	}
}

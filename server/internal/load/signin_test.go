package load

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/chordpli/tmula/server/internal/domain"
)

// TestNoToken: somebody has signed in, or up, and tmula has nothing to go on with. What to do
// about it depends on what the server has answered.
func TestNoToken(t *testing.T) {
	for name, c := range map[string]struct {
		signup       bool
		asked, old   string
		body, en, ko string
	}{
		"a page": {false, "", "", "<html>welcome</html>",
			"signing in worked, but the answer has neither a token nor a cookie for the login, and it is no JSON. The visitors have nothing",
			"로그인은 됐는데 응답에 토큰도 로그인 쿠키도 없고, JSON도 아니에요. 방문자가 누구인지"},
		"nothing in it": {true, "", "", "{}",
			"signing up worked, but the answer has neither a token nor a cookie for the login. The visitors have nothing",
			"가입은 됐는데 응답에 토큰도 로그인 쿠키도 없어요. 방문자가 누구인지"},
		"no names": {false, "", "", `"ok"`,
			"nor a cookie for the login. The visitors", "로그인 쿠키도 없어요. 방문자가"},
		"something else": {false, "", "", `{"key":"k-1","user":{"id":7}}`,
			"but tmula sees no token in the answer, which has key, user.id. Name it in the scenario: extract: { token: <name> } in the step, and capture: { token: token } in auth.login",
			"응답에 있는 것: key, user.id. 무엇이 토큰인지"},
		"a list": {false, "", "", `{"tags":["a"],"users":[{"id":7,"email":"kim@corp.example"},{"other":1}]}`,
			"which has tags, users.0.email, users.0.id. Name it", "응답에 있는 것: tags, users.0.email, users.0.id. 무엇이"},
		"another name": {true, "accessToken", "", "{}",
			`signing up worked, but "accessToken", which auth.signup.capture.token names, is empty`,
			`가입은 됐는데 auth.signup.capture.token에 적은 "accessToken" 값이 비어 있어요`},
		"the session of somebody": {false, "", "JSESSIONID", "{}",
			"The request has one in it already (the cookie JSESSIONID), and everybody would share that",
			"요청에 이미 다른 세션이 적혀 있어서(JSESSIONID 쿠키)"},
	} {
		said := domain.InWords(NoToken(c.signup, c.asked, c.old, []byte(c.body)))
		if !strings.Contains(said["en"], c.en) || !strings.Contains(said["ko"], c.ko) {
			t.Errorf("%s: %q", name, said)
		}
	}
}

// TestNoAnswerInTime: "context deadline exceeded" says nothing to anybody.
func TestNoAnswerInTime(t *testing.T) {
	over := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-over }))
	defer srv.Close()
	defer close(over)
	graph, steps := stepsOf([]string{"DELETE /users/{{.subject}}"})
	for name, r := range map[string]*Runner{
		"the visitor gives up": NewRunner(NewRESTAdapter(5*time.Second), srv.URL, nil, WithPatience(50*time.Millisecond)),
		"the browser does":     NewRunner(NewRESTAdapter(50*time.Millisecond), srv.URL, nil),
	} {
		err := r.Teardown(context.Background(), graph, steps, "s0", 1, VirtualUser{Cred: domain.Credential{Subject: "7"}}, 1)
		if said := domain.InWords(err); said["en"] != "DELETE /users/{subject}: no answer in time" || said["ko"] != "DELETE /users/{subject}: 제때 답이 오지 않았어요" || !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("%s: %q, %v", name, said, err)
		}
	}
}

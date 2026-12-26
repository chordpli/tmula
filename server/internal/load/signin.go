package load

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/chordpli/tmula/server/internal/domain"
)

// arrival is a visitor on the way in, see SigningIn.
type arrival struct {
	runner  *Runner // plays the journey that follows
	visitor string
	saw     func(StepResult)
}

type arrivalKey struct{}

// SigningIn makes a login or a sign-up walked under ctx the beginning of a visit that r
// is about to play. Its requests carry the visitor's id, they show in r's live view, and
// saw gets them like the ones of the journey. Without it nobody hears of them, which is
// right for accounts a run gets ready beforehand. What visitors send while the crowd is
// there tells as much about the target as anything they send later.
func (r *Runner) SigningIn(ctx context.Context, visitor string, saw func(StepResult)) context.Context {
	return context.WithValue(ctx, arrivalKey{}, arrival{r, visitor, saw})
}

// signIn sends one request of a login, or of a sign-up if signUp is set.
func (r *Runner) signIn(ctx context.Context, step domain.ID, req RenderedRequest, signUp bool) (Response, error) {
	req.SkipTLSVerify, req.Whole = r.skipTLSVerify, true
	a, watched := ctx.Value(arrivalKey{}).(arrival)
	if watched {
		req.Correlation = RequestCorrelation{
			RunID: a.runner.runID, ScenarioID: a.runner.scenarioID, NodeID: step, SessionID: a.visitor,
		}
	}
	resp, err := r.send(ctx, nil, req)
	if err == nil && resp.Login != "" {
		err = errLogin
	}
	if watched && ctx.Err() == nil {
		sr := StepResult{
			UserID: a.visitor, NodeID: step, Resp: resp, Err: err,
			URL: strings.TrimPrefix(req.URL, strings.TrimRight(r.baseURL, "/")),
		}
		if signUp && err == nil && resp.StatusCode == http.StatusConflict {
			sr.Err = errThere
		}
		a.runner.show(sr, "")
		a.saw(sr)
	}
	return resp, err
}

// at tells at which request of a login or a sign-up something went wrong.
func at(tmpl domain.APITemplate, err error) error {
	if errors.Is(err, context.DeadlineExceeded) && domain.InWords(err) == nil {
		err = late{domain.Tell("no answer in time", "제때 답이 오지 않았어요")}
	}
	return domain.TellWhy(tmpl.Name()+": ", tmpl.Name()+": ", err)
}

// late says in words that somebody has waited long enough.
type late struct{ error }

func (e late) Unwrap() []error { return []error{e.error, context.DeadlineExceeded} }

// Refusal is the error of a request of a login or a sign-up that was turned down.
type Refusal struct {
	error
	Status int
}

func (e Refusal) Unwrap() error { return e.error }

// refused tells which request of a login or a sign-up was turned down, and what the server
// had to say about it.
func refused(tmpl domain.APITemplate, resp Response) error {
	said := StepResult{Resp: resp}.Answer()
	en := fmt.Sprintf("%s answered %d: %s", tmpl.Name(), resp.StatusCode, said)
	ko := fmt.Sprintf("%s 요청에 서버가 이렇게 답했어요: %d %s", tmpl.Name(), resp.StatusCode, said)
	return Refusal{domain.Tell(strings.TrimRight(en, ": "), strings.TrimSpace(ko)), resp.StatusCode}
}

// NoToken is the error of a login, or of a sign-up, that the target took without giving
// anything back to go on with. asked is the variable that should have had the token, if
// one was named, and old the session that was written in the request, see Own.
func NoToken(signup bool, asked, old string, body []byte) error {
	en, ko, block := "signing in worked", "로그인은 됐는데", "auth.login"
	if signup {
		en, ko, block = "signing up worked", "가입은 됐는데", "auth.signup"
	}
	if asked != "" {
		return domain.Tell(
			fmt.Sprintf("%s, but %q, which %s.capture.token names, is empty", en, asked, block),
			fmt.Sprintf("%s %s.capture.token에 적은 %q 값이 비어 있어요", ko, block, asked))
	}
	if old != "" {
		return domain.Tell(
			fmt.Sprintf("%s, but the visitor got no session of their own. The request has one in it already (the cookie %s), "+
				"and everybody would share that. Take only that cookie out of the request under %s", en, old, block),
			fmt.Sprintf("%s 방문자가 자기 세션을 받지 못했어요. 요청에 이미 다른 세션이 적혀 있어서(%s 쿠키), "+
				"이대로면 모두가 그 세션을 함께 써요. %s에 적은 요청에서 그 쿠키만 지우세요", ko, old, block))
	}
	var root any
	noJSON := json.Unmarshal(body, &root) != nil // only JSON has values with a name
	names := strings.Join(fieldNames(root), ", ")
	if names == "" {
		and, andKo := "", "없어요"
		if noJSON {
			and, andKo = ", and it is no JSON", "없고, JSON도 아니에요"
		}
		return domain.Tell(
			fmt.Sprintf("%s, but the answer has neither a token nor a cookie for the login%s. "+
				"The visitors have nothing to show who they are. Check the address of the request", en, and),
			fmt.Sprintf("%s 응답에 토큰도 로그인 쿠키도 %s. "+
				"방문자가 누구인지 보여 줄 것이 없어요. 요청 주소가 맞는지 확인하세요", ko, andKo))
	}
	return domain.Tell(
		fmt.Sprintf("%s, but tmula sees no token in the answer, which has %s. "+
			"Name it in the scenario: extract: { token: <name> } in the step, and capture: { token: token } in %s", en, names, block),
		fmt.Sprintf("%s 응답에서 토큰을 찾지 못했어요. 응답에 있는 것: %s. "+
			"무엇이 토큰인지 시나리오에 적어 주세요. 그 단계에 extract: { token: <이름> }, %s에 capture: { token: token }", ko, names, block))
}

// mostNames is how many names of an answer an error shows.
const mostNames = 12

// fieldNames lists what a JSON answer has, such as data.user.id. These are only the
// names: the values may be secrets. A list has those of its first entry: 0.id.
func fieldNames(root any) []string {
	var names []string
	var walk func(name string, v any)
	walk = func(name string, v any) {
		fields, ok := v.(map[string]any)
		if list, is := v.([]any); is && len(list) > 0 {
			if _, is = list[0].(map[string]any); is {
				fields, ok = map[string]any{"0": list[0]}, true
			}
		}
		if !ok || len(fields) == 0 {
			if name != "" {
				names = append(names, name)
			}
			return
		}
		for _, k := range slices.Sorted(maps.Keys(fields)) {
			walk(strings.TrimPrefix(name+"."+k, "."), fields[k])
		}
	}
	walk("", root)
	if len(names) > mostNames {
		names = append(names[:mostNames:mostNames], "...")
	}
	return names
}

package runspec

import (
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"text/template"
	"text/template/parse"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/load"
)

// check finds what would keep a step from ever being sent: a placeholder nobody can read, a
// value no step provides, a step that waits for a later one. Such a run sends less than it
// was asked to or nothing at all, and that used to look like a server that held, or like
// one that doesn't answer.
func (r *RunSpec) check() error {
	always := map[string]bool{"subject": true, "token": true, load.VisitorVar: true}
	for _, u := range r.Users {
		for name := range u.Vars {
			always[name] = true
		}
	}
	providers, leftOut := make(map[string][]domain.ID), make(map[string]*domain.APITemplate)
	for _, t := range r.Templates {
		for name := range t.Extract {
			leftOut[strings.TrimSpace(name)] = &t
		}
	}
	for _, n := range r.Graph.Nodes {
		for name := range r.Templates[n.APITemplateID].Extract {
			name = strings.TrimSpace(name)
			providers[name] = append(providers[name], n.ID)
			delete(leftOut, name)
		}
	}
	known := maps.Clone(always)
	for name := range providers {
		known[name] = true
	}

	for _, n := range r.Graph.Nodes {
		where := step{fmt.Sprintf("step %q", n.ID), fmt.Sprintf("%q 단계", n.ID)}
		for _, text := range texts(r.Templates[n.APITemplateID]) {
			names, err := placeholders(text, known, where)
			if err != nil {
				return err
			}
			for _, name := range names {
				switch from := providers[name]; {
				case always[name]:
				case leftOut[name] != nil:
					en := fmt.Sprintf(" needs {{.%s}}, and the step that provides it is left out. Leave this one out, too, or take the other off the list under skip", name)
					ko := fmt.Sprintf("에 필요한 {{.%s}} 값은 skip으로 뺀 단계에서 받아요. 이 단계도 함께 빼거나, 그 단계를 skip 목록에서 지워 주세요", name)
					if t := *leftOut[name]; r.CredentialPool != nil && (load.SignsIn(t) || load.MaySignInAsOne(t)) {
						en += ". If it is the id of the visitor, write {{.subject}} instead, and take it out of the answer to the login under auth"
						ko += ". 방문자의 id라면 {{.subject}}로 바꿔 쓰고, auth의 로그인 단계가 답에서 그 값을 꺼내게 하세요"
					}
					return where.says(en, ko)
				case len(from) == 0:
					return where.says(unknownValue(name, known))
				case r.reached(n.ID) && !slices.ContainsFunc(from, func(id domain.ID) bool { return r.before(id, n.ID) }):
					return where.says(
						fmt.Sprintf(" needs {{.%s}}, but no visit gets it before: step %q provides it. Move that step to the front, or take the value out of an earlier answer", name, from[0]),
						fmt.Sprintf("에 필요한 {{.%s}} 값을 먼저 받을 길이 없어요. 그 값은 %q 단계에서 받아요. 그 단계를 앞으로 옮기거나, 앞 단계의 응답에서 값을 받아 주세요", name, from[0]))
				}
			}
		}
	}
	for _, e := range r.Graph.Edges {
		if e.Dependency && r.reached(e.To) && !r.before(e.From, e.To) {
			return step{fmt.Sprintf("step %q", e.To), fmt.Sprintf("%q 단계", e.To)}.says(
				fmt.Sprintf(" depends on step %q, but no visit can get there first. Let it depend on an earlier step, or on none", e.From),
				fmt.Sprintf("는 %q 단계를 거쳐야 하는데, 거기에 먼저 갈 길이 없어요. 앞에 오는 단계로 바꾸거나 이 조건을 지워 주세요", e.From))
		}
	}
	return r.checkSignIn()
}

// checkSignIn looks at the requests that get visitors an account or a login.
func (r *RunSpec) checkSignIn() error {
	see := func(en, ko string, id domain.ID, texts []string) error {
		for _, text := range texts {
			if _, err := placeholders(text, nil, step{fmt.Sprintf("%s step %q", en, id), fmt.Sprintf("%s %q 단계", ko, id)}); err != nil {
				return err
			}
		}
		return nil
	}
	if f := r.LoginFlow; f != nil {
		for _, n := range f.Graph.Nodes {
			if err := see("login", "로그인", n.ID, texts(f.Templates[n.APITemplateID])); err != nil {
				return err
			}
		}
		if err := see("login", "로그인", "refresh", []string{f.RefreshRequest, f.RefreshBody}); err != nil {
			return err
		}
	}
	if r.CredentialPool == nil || r.CredentialPool.SignupFlow == nil {
		return nil
	}
	f := r.CredentialPool.SignupFlow
	for _, s := range f.Steps {
		if err := see("sign-up", "가입", s.ID, texts(requestOf(s))); err != nil {
			return err
		}
	}
	for _, s := range f.Teardown {
		if err := see("teardown", "계정 삭제", s.ID, texts(requestOf(s))); err != nil {
			return err
		}
	}
	known := map[string]bool{"userIndex": true, load.VisitorVar: true}
	if name, s := unprovided(f.Steps, known, f.Capture.Token == ""); name != "" {
		return step{fmt.Sprintf("sign-up step %q", s.ID), fmt.Sprintf("가입 %q 단계", s.ID)}.says(unknownValue(name, known))
	}
	known = map[string]bool{"userIndex": true, load.VisitorVar: true, "subject": true, "token": true}
	if name, s := unprovided(f.Teardown, known, false); name != "" && !r.CredentialPool.KeepAccounts {
		return teardown(s).says(
			fmt.Sprintf(" needs {{.%s}}, but only {{.subject}} and {{.token}} get there from the sign-up. Take it out of the answer to an earlier step under teardown. If it is the token of an admin, log them in there once more", name),
			fmt.Sprintf("에 쓴 {{.%s}} 값이 없어요. 가입에서 꺼낸 값은 {{.subject}}와 {{.token}}만 teardown으로 넘어가요. teardown의 앞 단계가 받은 답에서 꺼내세요. 관리자의 토큰이라면 teardown에서 관리자로 한 번 더 로그인하세요", name))
	}
	return r.checkAccounts(f)
}

// unprovided finds a value that a step needs and that none before it takes out of an answer. known
// are those that are there from the beginning. With finds, tmula looks for the token itself, and has
// it from the second step on.
func unprovided(steps []domain.SignupStep, known map[string]bool, finds bool) (name string, in domain.SignupStep) {
	for _, s := range steps {
		for _, name := range slices.Sorted(maps.Keys(Needs(requestOf(s)))) {
			if !known[name] {
				return name, s
			}
		}
		for name := range s.Extract {
			known[strings.TrimSpace(name)] = true
		}
		known["token"] = known["token"] || finds
	}
	return "", domain.SignupStep{}
}

func requestOf(s domain.SignupStep) domain.APITemplate {
	return domain.APITemplate{Method: s.Method, Path: s.Path, PayloadTemplate: s.Body, Headers: s.Headers, Extract: s.Extract}
}

// checkAccounts makes sure that it is known what the accounts are called that a run signs
// up. {{.subject}} would be empty otherwise, and a DELETE /users/ may do anything.
func (r *RunSpec) checkAccounts(f *domain.SignupFlow) error {
	extracted := make(map[string]bool)
	for _, s := range f.Steps {
		for name := range s.Extract {
			extracted[strings.TrimSpace(name)] = true
		}
	}
	for _, c := range []struct{ what, name string }{{"token", f.Capture.Token}, {"subject", f.Capture.Subject}} {
		if c.name != "" && !extracted[c.name] {
			return domain.Tell(
				fmt.Sprintf("auth.signup.capture.%s names %q, but no step under auth.signup.flow extracts it. Write extract: { %s: id } on the step that gets it", c.what, c.name, c.name),
				fmt.Sprintf("auth.signup.capture.%s에 적은 %q 값을 꺼내는 단계가 auth.signup.flow에 없어요. 그 값을 받는 단계에 extract: { %s: id }처럼 적어 주세요", c.what, c.name, c.name))
		}
	}
	if f.HasTeardown() && !r.CredentialPool.KeepAccounts {
		if err := onlyOurs(f); err != nil {
			return err
		}
	}
	if f.Capture.Subject != "" {
		return nil
	}
	missing := func(en, ko string, id domain.ID) error {
		return step{fmt.Sprintf("%sstep %q", en, id), fmt.Sprintf("%s%q 단계", ko, id)}.says(
			" needs {{.subject}}, but nothing says which account the sign-up has made. Write extract: { account: id } on the step under auth.signup.flow that makes it, and capture: { subject: account } below the flow",
			"에 {{.subject}}가 필요한데, 가입으로 어느 계정이 생겼는지 적혀 있지 않아요. auth.signup.flow에서 계정을 만드는 단계에 extract: { account: id }를, flow 아래에 capture: { subject: account }를 적어 주세요")
	}
	for _, s := range f.Teardown {
		if Needs(requestOf(s))["subject"] {
			return missing("teardown ", "계정 삭제 ", s.ID)
		}
	}
	for _, n := range r.Graph.Nodes {
		if Needs(r.Templates[n.APITemplateID])["subject"] {
			return missing("", "", n.ID)
		}
	}
	return nil
}

// onlyOurs makes sure that a run can tell the accounts it makes from those that were there
// before, because it deletes them in the end. A name like user{{.userIndex}} may be anybody's,
// and a login that is written in the file belongs to somebody. Whatever only the server knows
// is asked during the teardown, see load.Runner.Teardown.
func onlyOurs(f *domain.SignupFlow) error {
	gate := "" // the password of the whole site, if it takes one to sign up
	for _, s := range f.Steps {
		t := requestOf(s)
		if sent := header(t, authorization); strings.HasPrefix(sent, "Basic ") {
			gate = sent
		}
		if name := load.Numbered(t); name != "" {
			return step{fmt.Sprintf("sign-up step %q", s.ID), fmt.Sprintf("가입 %q 단계", s.ID)}.says(
				": "+name+" comes out the same in every run, so there may be an account with it already, and nobody could tell which ones the run has made and may delete. Write {{.visitor}} instead, which is new in every run. If the server doesn't take that, for a phone number say, leave the accounts there with --keep-accounts",
				"에 쓴 값("+name+")은 실행할 때마다 똑같아서 이미 있는 계정과 겹칠 수 있어요. 그러면 실행이 끝난 뒤 어느 계정을 지워도 되는지 알 수 없어요. 실행할 때마다 새 값이 되는 {{.visitor}}를 대신 쓰세요. 전화번호처럼 서버가 그 값을 받지 않는 칸이라면 --keep-accounts를 붙여 계정을 남겨 두세요")
		}
	}
	var steps []domain.APITemplate
	for _, s := range f.Teardown {
		steps = append(steps, requestOf(s))
	}
	deletes := false
	for i, s := range f.Teardown {
		if name := load.Numbered(steps[i]); name != "" {
			return aboutOthers(s, name)
		}
		if load.Helps(steps[i], steps[i+1:]) {
			continue
		}
		deletes = true
		if err := onlyTheirs(s, gate); err != nil {
			return err
		}
	}
	if !deletes {
		return domain.Tell(
			"auth.signup.teardown only logs in or looks at something, so the accounts would stay there. Add the request that deletes one, such as DELETE /users/{{.subject}}, or leave them there with --keep-accounts",
			"auth.signup.teardown에는 로그인하거나 보기만 하는 단계뿐이라 계정이 지워지지 않아요. DELETE /users/{{.subject}}처럼 계정을 지우는 요청을 넣거나, --keep-accounts를 붙여 계정을 남겨 두세요")
	}
	return nil
}

// has reports whether one of these values is filled in somewhere in a text.
func has(text string, values map[string]bool) bool {
	return slices.ContainsFunc(slices.Collect(maps.Keys(Needs(domain.APITemplate{Path: text}))), func(name string) bool { return values[name] })
}

func aboutOthers(s domain.SignupStep, name string) error {
	return teardown(s).says(
		": "+name+" may be somebody who was there before the run. Write {{.subject}} or {{.visitor}} instead, which only its own accounts have, or leave the accounts there with --keep-accounts",
		"가 고르는 계정("+name+")은 전부터 있던 계정일 수 있어요. 이번에 만든 계정만 가리키는 {{.subject}}나 {{.visitor}}를 대신 쓰세요. 계정을 남겨 두려면 --keep-accounts를 붙이세요")
}

func teardown(s domain.SignupStep) step {
	return step{fmt.Sprintf("teardown step %q", s.ID), fmt.Sprintf("계정 삭제 %q 단계", s.ID)}
}

// onlyTheirs makes sure that a request of the teardown isn't about somebody whom the file names. The
// address or the body says whose account it is, or it is that of whoever sends the request: a
// DELETE /me that somebody has copied out of a browser would delete the account of that person.
func onlyTheirs(s domain.SignupStep, gate string) error {
	t, own := requestOf(s), map[string]bool{"subject": true, "token": true, load.VisitorVar: true}
	if has(t.Path, own) || has(t.PayloadTemplate, own) {
		return nil
	}
	if name := load.WrittenOut(t); name != "" {
		return aboutOthers(s, name)
	}
	for name := range Needs(t) {
		if load.CalledBy(t, name) {
			return nil // whose id that is, the answer has to show
		}
	}
	mine := len(sharedIn(t, nil, func(value string) bool { return has(value, own) })) > 0
	in := slices.DeleteFunc(sharedIn(t, nil, func(value string) bool {
		return !strings.Contains(value, "{{") && value != gate
	}), func(place string) bool {
		_, header := t.Headers[place]
		return mine && header && !load.HoldsLogin(place) // X-Account-Type next to {{.token}}
	})
	if len(in) == 0 {
		return nil
	}
	places := strings.Join(in, ", ")
	does, doesKo := "may change or delete", "바꾸거나 지울 수 있어요"
	if load.SaysDelete(t.Method, t.Path) {
		does, doesKo = "would delete", "지워요"
	}
	return teardown(s).says(
		": the login in "+places+" is the same for every visitor, so "+t.Name()+" "+does+" the account of whoever that is. Write {{.token}} there instead, or take it out if your server knows people by a cookie, which goes along by itself. To leave the accounts there, use --keep-accounts",
		"에 적힌 로그인("+places+")은 누구에게나 같아요. 이대로면 "+t.Name()+" 요청이 그 로그인 주인의 계정을 "+doesKo+". 그 자리에 {{.token}}을 쓰세요. 서버가 쿠키로 사람을 알아본다면 이 로그인을 빼기만 하세요. 방문자의 쿠키가 저절로 함께 가요. 계정을 남겨 두려면 --keep-accounts를 붙이세요")
}

// Needs lists the values that requests are filled in with, such as "orderId" in
// "/orders/{{.orderId}}".
func Needs(requests ...domain.APITemplate) map[string]bool {
	out := make(map[string]bool)
	for _, t := range requests {
		for _, text := range texts(t) {
			names, _ := placeholders(text, nil, step{})
			for _, name := range names {
				out[name] = true
			}
		}
	}
	return out
}

// texts are the parts of a request that may hold placeholders.
func texts(t domain.APITemplate) []string {
	out := []string{t.Path, t.PayloadTemplate}
	for _, name := range slices.Sorted(maps.Keys(t.Headers)) {
		out = append(out, t.Headers[name])
	}
	return out
}

// step names a step in both languages.
type step struct{ en, ko string }

func (s step) says(en, ko string) error { return domain.Tell(s.en+en, s.ko+ko) }

// starts are the steps a visit can begin at.
func (r *RunSpec) starts() []domain.ID {
	out := []domain.ID{r.Start}
	for _, s := range r.Segments {
		if s.Start != "" {
			out = append(out, s.Start)
		}
	}
	return out
}

// reached says whether any visit gets to a step, if nothing on the way stops it.
func (r *RunSpec) reached(id domain.ID) bool {
	return slices.ContainsFunc(r.starts(), func(start domain.ID) bool { return start == id || r.path(start, id, "") })
}

// before says whether a visit can have been at one step when it gets to the other for the
// first time.
func (r *RunSpec) before(first, then domain.ID) bool {
	return first != then && r.path(first, then, "") &&
		slices.ContainsFunc(r.starts(), func(start domain.ID) bool {
			return start != then && (start == first || r.path(start, first, then))
		})
}

// path says whether visits get from one step to another without passing a third one.
func (r *RunSpec) path(from, to, around domain.ID) bool {
	seen := map[domain.ID]bool{from: true, around: true}
	for queue := []domain.ID{from}; len(queue) > 0; queue = queue[1:] {
		for _, e := range r.Graph.Edges {
			if e.From != queue[0] || e.Weight <= 0 {
				continue
			}
			if e.To == to {
				return true
			}
			if !seen[e.To] {
				seen[e.To] = true
				queue = append(queue, e.To)
			}
		}
	}
	return false
}

// placeholders lists the values a text needs, such as "orderId" in "/orders/{{.orderId}}".
// One that can't be read is an error that says what to write instead.
func placeholders(text string, known map[string]bool, where step) ([]string, error) {
	if !strings.Contains(text, "{{") {
		return nil, nil
	}
	t, err := parseText(text)
	if err != nil {
		bad := unreadable(text)
		if bad == "" {
			bad = "{{…}}"
		}
		en, ko := insteadOf(bad, known)
		return nil, where.says(": "+bad+" can't be filled in. "+en, "의 "+bad+" 자리를 채울 수 없어요. "+ko)
	}
	var names []string
	var visit func(parse.Node) error
	all := func(nodes ...parse.Node) error {
		for _, n := range nodes {
			if err := visit(n); err != nil {
				return err
			}
		}
		return nil
	}
	value := func(path []string) error {
		if len(path) > 1 {
			joined := path[0] + strings.ToUpper(path[1][:1]) + path[1][1:]
			return where.says(
				fmt.Sprintf(": {{.%s}} can't be filled in, because a name has no dots. Write extract: { %s: %s } on the step that gets it, and {{.%s}} here", strings.Join(path, "."), joined, strings.Join(path, "."), joined),
				fmt.Sprintf("의 {{.%s}} 자리를 채울 수 없어요. 이름에는 점을 쓸 수 없어요. 그 값을 받는 단계에 extract: { %s: %s }처럼 적고, 여기에는 {{.%s}}로 써 주세요", strings.Join(path, "."), joined, strings.Join(path, "."), joined))
		}
		names = append(names, path[0])
		return nil
	}
	visit = func(n parse.Node) error {
		switch n := n.(type) {
		case *parse.ListNode:
			if n != nil {
				return all(n.Nodes...)
			}
		case *parse.ActionNode:
			return visit(n.Pipe)
		case *parse.IfNode:
			return all(n.Pipe, n.List, n.ElseList)
		case *parse.WithNode: // inside, the dot is something else
			return all(n.Pipe, n.ElseList)
		case *parse.RangeNode:
			return all(n.Pipe, n.ElseList)
		case *parse.PipeNode:
			for _, c := range n.Cmds {
				if err := all(c.Args...); err != nil {
					return err
				}
			}
		case *parse.FieldNode:
			return value(n.Ident)
		case *parse.VariableNode:
			if n.Ident[0] == "$" && len(n.Ident) > 1 {
				return value(n.Ident[1:])
			}
		}
		return nil
	}
	return names, visit(t.Root)
}

// parseText reads a text the way the run will.
func parseText(text string) (*parse.Tree, error) {
	t, err := template.New("").Funcs(load.TemplateFuncs()).Parse(text)
	if err != nil {
		return nil, err
	}
	return t.Tree, nil
}

var (
	// placeholderRE is a name in braces, whatever there is of a sign and closing braces.
	placeholderRE = regexp.MustCompile(`^\{\{-?\s*([.$]?)([\pL_][\pL\pN_-]*)\s*-?(\}{0,2})`)
	// controlRE is half of something, and no mistake by itself.
	controlRE = regexp.MustCompile(`^\{\{-?\s*(if|else|end|with|range|define|block|template|break|continue)\b`)
	// newIDRE is what other tools call a new id.
	newIDRE = regexp.MustCompile(`(?i)^(random)?_?(guid|uuid)`)
)

// unreadable is the first placeholder of a text that makes no sense by itself.
func unreadable(text string) string {
	for {
		i := strings.Index(text, "{{")
		if i < 0 {
			return ""
		}
		text = text[i:]
		end := strings.Index(text, "}}")
		if end >= 0 {
			one := text[:end+2]
			if _, err := parseText(one); err == nil || controlRE.MatchString(one) {
				text = text[end+2:]
				continue
			}
			if !strings.Contains(one[2:], "{{") {
				return excerpt(one)
			}
		}
		if name := placeholderRE.FindString(text); name != "" {
			return name
		}
		return excerpt(text)
	}
}

func excerpt(text string) string {
	if r := []rune(text); len(r) > 40 {
		return string(r[:40]) + "…"
	}
	return text
}

// insteadOf says what to write in place of a placeholder that can't be read.
func insteadOf(bad string, known map[string]bool) (en, ko string) {
	m := placeholderRE.FindStringSubmatch(bad)
	if m == nil {
		m = make([]string, 4)
	}
	sign, name, closed := m[1], m[2], m[3] == "}}"
	_, function := load.TemplateFuncs()[name]
	right := "{{." + name + "}}"
	if sign == "" && function {
		right = "{{" + name + "}}"
	}
	switch {
	case name == "" || closed && (sign == "." || function) && !strings.Contains(name, "-"):
		// With quotes instead, it would not survive in a body of keys and values, which
		// becomes JSON first.
		return "Between the braces goes .name for a value from an earlier answer, or uuid for a new id. To send two braces as they are, write {{`{{`}}",
			"괄호 안에는 앞 단계의 응답에서 받은 값의 .이름이나 uuid(새 ID)를 써요. 괄호 두 개를 글자 그대로 보내려면 {{`{{`}}로 써 주세요"
	case strings.Contains(name, "-"):
		return "A name has only letters, digits and _, so call it something else under extract, too",
			"이름에는 글자, 숫자, _만 쓸 수 있어요. extract에 적은 이름도 함께 바꿔 주세요"
	case sign != "." && newIDRE.MatchString(name) && !function:
		return "For a new id in every request write {{uuid}}", "요청마다 새 ID를 넣으려면 {{uuid}}로 써 주세요"
	case !closed:
		return "Write " + right + ", with two braces on both sides", "괄호를 양쪽에 두 개씩 써 주세요: " + right
	case known[name] || known == nil:
		return "Write " + right + ", with a dot", "점을 붙여 " + right + "로 써 주세요"
	case sign == "$":
		return "For something new in every request write {{uuid}}, for a name no other visitor has {{.visitor}}",
			"요청마다 새 값은 {{uuid}}, 방문자마다 다른 이름은 {{.visitor}}로 써 주세요"
	}
	return fmt.Sprintf("Write %s, with a dot, and take the value out of an earlier answer, in a scenario file with extract: { %s: id }", right, name),
		fmt.Sprintf("점을 붙여 %s로 쓰고, 앞 단계에서 값을 받아 주세요. 시나리오 파일에 extract: { %s: id }처럼 적으면 돼요", right, name)
}

// unknownValue says where a value could come from that no step provides.
func unknownValue(name string, known map[string]bool) (en, ko string) {
	if name == "userIndex" {
		return " can't use {{.userIndex}}, which counts the accounts under auth, from 0. For a name no other visitor has write {{.visitor}}",
			"에서는 {{.userIndex}}를 쓸 수 없어요. auth의 계정을 0부터 세는 번호예요. 방문자마다 다른 이름은 {{.visitor}}로 써 주세요"
	}
	en = fmt.Sprintf(" needs {{.%s}}, but no step provides it", name)
	ko = fmt.Sprintf("에 필요한 {{.%s}} 값을 주는 단계가 없어요", name)
	same := func(s string) string { return strings.ToLower(strings.ReplaceAll(s, "_", "")) }
	for _, other := range slices.Sorted(maps.Keys(known)) {
		if same(other) == same(name) {
			return en + ". Did you mean {{." + other + "}}?", ko + ". 혹시 {{." + other + "}}인가요?"
		}
	}
	return en + fmt.Sprintf(". Take it out of an earlier answer, in a scenario file with extract: { %s: id }", name),
		ko + fmt.Sprintf(". 앞 단계의 응답에서 받아 주세요. 시나리오 파일에 extract: { %s: id }처럼 적으면 돼요", name)
}

// dropDoubledPath takes the path off the target if every step brings it along. The steps
// of an API description begin with /api/v3 when its servers do, and people copy
// http://localhost:3000/api/v3 all the same.
func (r *RunSpec) dropDoubledPath() {
	target, err := url.Parse(r.TargetEnv.BaseURL)
	if err != nil {
		return
	}
	base := strings.TrimRight(target.EscapedPath(), "/")
	if base == "" {
		return
	}
	sends := false
	for _, n := range r.Graph.Nodes {
		t, ok := r.Templates[n.APITemplateID]
		if !ok {
			continue
		}
		sends = true
		for path := range maps.Keys(t.Seen) {
			if !below(base, path) {
				return
			}
		}
		if !below(base, t.Path) {
			return
		}
	}
	if sends {
		target.Path, target.RawPath = "", ""
		r.TargetEnv.BaseURL = target.String()
	}
}

func below(base, path string) bool {
	rest, ok := strings.CutPrefix(path, base)
	return ok && (rest == "" || strings.ContainsAny(rest[:1], "/?"))
}

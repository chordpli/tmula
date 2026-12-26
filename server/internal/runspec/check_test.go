package runspec

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/load"
)

// journey is a chain of steps, each with its path and what it takes out of its answer.
func journey(steps ...[3]string) RunSpec {
	r := RunSpec{TargetEnv: domain.TargetEnv{BaseURL: "http://localhost:3000"}, Templates: map[domain.ID]domain.APITemplate{}}
	for i, s := range steps {
		id := domain.ID(s[0])
		t := domain.APITemplate{ID: id, Protocol: domain.ProtocolREST, Method: "GET", Path: s[1]}
		if s[2] != "" {
			t.Extract = map[string]string{s[2]: "id"}
		}
		r.Templates[id] = t
		r.Graph.Nodes = append(r.Graph.Nodes, domain.Node{ID: id, APITemplateID: id})
		if i == 0 {
			r.Start = id
		} else {
			r.Graph.Edges = append(r.Graph.Edges, domain.Edge{From: domain.ID(steps[i-1][0]), To: id, Weight: 1})
		}
	}
	return r
}

// TestPlaceholdersAreReadBeforeTheRun: a step with one that can't be read was never sent.
// Alone it looked like a server that doesn't answer; in front of a step that broke, like
// one that held.
func TestPlaceholdersAreReadBeforeTheRun(t *testing.T) {
	for path, want := range map[string]string{
		"/x/{{productId}}":          `step "product": {{productId}} can't be filled in. Write {{.productId}}, with a dot`,
		"/x/{{ productId }}":        `{{ productId }} can't be filled in. Write {{.productId}}, with a dot`,
		"/x/{{$productId}}":         `Write {{.productId}}, with a dot`,
		"/x/{{token}}":              `Write {{.token}}, with a dot`,
		"/x/{{cartId}}":             `Write {{.cartId}}, with a dot, and take the value out of an earlier answer, in a scenario file with extract: { cartId: id }`,
		"/x/{{.productId}":          `step "product": {{.productId} can't be filled in. Write {{.productId}}, with two braces on both sides`,
		"/x/{{.productId":           `Write {{.productId}}, with two braces on both sides`,
		"/x/{{productId}":           `Write {{.productId}}, with two braces on both sides`,
		"/x/{{uuid}":                `Write {{uuid}}, with two braces on both sides`,
		"/x/{{.productId}/{{uuid}}": `{{.productId} can't be filled in`,
		"/x/{{uuid}}/{{guid}}":      `{{guid}} can't be filled in. For a new id in every request write {{uuid}}`,
		"/x/{{$guid}}":              `For a new id in every request write {{uuid}}`,
		"/x/{{$randomUUID}}":        `For a new id in every request write {{uuid}}`,
		"/x/{{$timestamp}}":         `For something new in every request write {{uuid}}, for a name no other visitor has {{.visitor}}`,
		"/x/{{.product-id}}":        `A name has only letters, digits and _`,
		"/x/{{.product.id}}":        `Write extract: { productId: product.id } on the step that gets it, and {{.productId}} here`,
		"/x/{{ }}":                  "To send two braces as they are, write {{`{{`}}",
		"/x/{{if .productId}}y":     `{{…}} can't be filled in`,
		"/x/{{.prodctId}}":          `step "product" needs {{.prodctId}}, but no step provides it. Take it out of an earlier answer, in a scenario file with extract: { prodctId: id }`,
		"/x/{{.product_id}}":        `no step provides it. Did you mean {{.productId}}?`,
		"/x/{{if .cart}}y{{end}}":   `needs {{.cart}}`,
		"/x/{{.userIndex}}":         `counts the accounts under auth, from 0. For a name no other visitor has write {{.visitor}}`,
		"/x/{{.order}}":             `step "product" needs {{.order}}, but no visit gets it before: step "pay" provides it`,
		"/x/{{.self}}":              `no visit gets it before: step "product" provides it`,

		"/x/{{.productId}}":   "",
		"/x/{{ .productId }}": "",
		"/x/{{$.productId}}":  "",
		"/x/{{uuid}}/{{.visitor}}/{{.token}}/{{.subject}}":   "",
		`/x/{{"{{"}}productId}}`:                             "",
		"/x/{{`{{`}}productId}}":                             "",
		`/x/{{.productId | printf "%s"}}`:                    "",
		"/x/{{if .productId}}{{.productId}}{{else}}0{{end}}": "",
		"/x/{productId}":                                     "",
	} {
		r := journey([3]string{"list", "/items", "productId"}, [3]string{"product", path, "self"}, [3]string{"pay", "/pay", "order"})
		_, err := r.Ready()
		if want == "" {
			if err != nil {
				t.Errorf("%s is fine, but: %v", path, err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s:\n got %v\nwant %s", path, err, want)
			continue
		}
		ko := domain.InWords(err)[domain.Korean]
		if !strings.HasPrefix(ko, `"product" 단계`) || strings.HasSuffix(ko, ".") {
			t.Errorf("%s in Korean: %s", path, ko)
		}
	}
}

func TestNamesInATemplate(t *testing.T) {
	for text, want := range map[string][]string{
		"/orders/7":                             nil,
		"/orders/{{.orderId}}?u={{ .user }}":    {"orderId", "user"},
		`Basic {{basicAuth .subject .token}}`:   {"subject", "token"},
		"{{uuid}}":                              nil,
		`{"a":"{{printf "%s-%s" .first .last}}`: {"first", "last"},
		"{{if .a}}{{.b}}{{else}}{{.c}}{{end}}":  {"a", "b", "c"},
		"{{with .a}}{{.b}}{{end}}":              {"a"},
	} {
		if got, err := placeholders(text, nil, step{}); err != nil || !slices.Equal(got, want) {
			t.Errorf("%s: %q, %v, want %q", text, got, err, want)
		}
	}
}

// Wherever the mistake is, it keeps the step from being sent.
func TestPlaceholdersInEveryPartOfARequest(t *testing.T) {
	bad := domain.APITemplate{ID: "t", Protocol: domain.ProtocolREST, Method: "POST", Path: "/x", PayloadTemplate: `{"id": "{{productId}}"}`}
	header := domain.APITemplate{ID: "t", Protocol: domain.ProtocolREST, Method: "POST", Path: "/x", Headers: map[string]string{"X-A": "a", "X-Id": "{{guid}}"}}
	pool := func(f domain.SignupFlow) *domain.CredentialPool {
		return &domain.CredentialPool{Strategy: domain.CredBootstrapSignup, SignupFlow: &f}
	}
	login := func(t domain.APITemplate) *LoginFlowSpec {
		return &LoginFlowSpec{Graph: domain.ScenarioGraph{Nodes: []domain.Node{{ID: "in", APITemplateID: "t"}}}, Templates: map[domain.ID]domain.APITemplate{"t": t}, Start: "in"}
	}
	for name, c := range map[string]struct {
		change func(*RunSpec)
		want   string
	}{
		"a body":   {func(r *RunSpec) { r.Templates["home"] = bad }, `step "home": {{productId}}`},
		"a header": {func(r *RunSpec) { r.Templates["home"] = header }, `step "home": {{guid}}`},
		"a login":  {func(r *RunSpec) { r.LoginFlow = login(bad) }, `login step "in": {{productId}} can't be filled in. Write {{.productId}}, with a dot`},
		"a refresh": {func(r *RunSpec) {
			r.LoginFlow = login(domain.APITemplate{Path: "/in"})
			r.LoginFlow.RefreshBody = "t={{refreshToken}}"
		}, `login step "refresh": {{refreshToken}}`},
		"a sign-up": {func(r *RunSpec) {
			r.CredentialPool = pool(domain.SignupFlow{Steps: []domain.SignupStep{{ID: "up", Path: "/up/{{guid}}"}}})
		}, `sign-up step "up": {{guid}}`},
		"a teardown": {func(r *RunSpec) {
			r.CredentialPool = pool(domain.SignupFlow{Teardown: []domain.SignupStep{{ID: "bye", Path: "/{{subject}}"}}})
		}, `teardown step "bye": {{subject}}`},
		"a good sign-up": {func(r *RunSpec) {
			r.CredentialPool = pool(domain.SignupFlow{Steps: []domain.SignupStep{{ID: "up", Path: "/up/{{.userIndex}}/{{.visitor}}"}}})
		}, ""},
	} {
		r := journey([3]string{"home", "/", ""})
		c.change(&r)
		err := r.check()
		if (err != nil) != (c.want != "") || err != nil && !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
}

// TestAccountsHaveAName: a run deletes the accounts it has made by what the sign-up says
// they are called. Nobody guesses that, and DELETE /users/ may do anything.
func TestAccountsHaveAName(t *testing.T) {
	flow := func(extract, token, subject, remove string) domain.SignupFlow {
		f := domain.SignupFlow{
			Steps:    []domain.SignupStep{{ID: "up", Method: "POST", Path: "/users"}},
			Capture:  domain.SignupCapture{Token: token, Subject: subject},
			Teardown: []domain.SignupStep{{ID: "bye", Method: "DELETE", Path: remove}},
		}
		if extract != "" {
			f.Steps[0].Extract = map[string]string{extract: "id"}
		}
		return f
	}
	called := func(name, header string) domain.SignupFlow {
		f := flow("account", "", "account", "/users/{{.subject}}")
		f.Steps[0].Body = `{"name":"` + name + `"}`
		if name, value, any := strings.Cut(header, ": "); any {
			f.Steps[0].Headers = map[string]string{name: value}
		}
		return f
	}
	then := func(token, sends string) domain.SignupFlow {
		f := flow("account", token, "account", "/users/{{.subject}}")
		f.Steps = append(f.Steps, domain.SignupStep{ID: "me", Method: "GET", Path: "/me", Headers: map[string]string{"Authorization": "Bearer {{." + sends + "}}"}})
		return f
	}
	for name, c := range map[string]struct {
		flow    domain.SignupFlow
		journey string // what the step of the journey asks for
		en, ko  string // what it says, "" if all is well
	}{
		"named":          {flow("account", "", "account", "/users/{{.subject}}"), "/{{.subject}}", "", ""},
		"by the visitor": {flow("", "", "", "/users/{{.visitor}}"), "/", "", ""},
		"nobody says": {flow("account", "", "", "/users/{{.subject}}"), "/",
			`teardown step "bye" needs {{.subject}}, but nothing says which account`, `계정 삭제 "bye" 단계에 {{.subject}}가 필요한데`},
		"the journey asks": {flow("", "", "", "/users/{{.visitor}}"), "/me/{{.subject}}",
			`step "home" needs {{.subject}}`, `"home" 단계에 {{.subject}}가 필요한데`},
		"nobody extracts it": {flow("id", "", "account", "/users/{{.subject}}"), "/",
			`auth.signup.capture.subject names "account", but no step`, `auth.signup.capture.subject에 적은 "account" 값을 꺼내는 단계가`},
		"nobody extracts the token": {flow("id", "token", "id", "/users/{{.subject}}"), "/",
			`auth.signup.capture.token names "token", but no step`, `auth.signup.capture.token에 적은 "token" 값을 꺼내는 단계가`},
		"by a number": {called("user{{.userIndex}}", ""), "/",
			`sign-up step "up": user{{.userIndex}} comes out the same in every run`, `가입 "up" 단계에 쓴 값(user{{.userIndex}})은 실행할 때마다 똑같아서`},
		"by a number and the visitor": {called("{{.visitor}}-{{ .userIndex }}", ""), "/", "", ""},
		"by a number, and the visitor is in a header": {called("user{{.userIndex}}", "X-From: {{.visitor}}"), "/",
			`sign-up step "up": user{{.userIndex}} comes out the same`, `가입 "up" 단계에 쓴 값(user{{.userIndex}})은`},
		"by a number, and the visitor is a nickname": {called(`010{{.userIndex}}","nick":"{{.visitor}}`, ""), "/",
			`sign-up step "up": 010{{.userIndex}} comes out the same`, `가입 "up" 단계에 쓴 값(010{{.userIndex}})은`},
		"the password is a number": {called(`{{.visitor}}","password":"pw-{{.userIndex}}`, ""), "/", "", ""},
		"a value of the sign-up in the teardown": {flow("account", "", "account", "/users/{{.account}}"), "/",
			`teardown step "bye" needs {{.account}}, but only {{.subject}} and {{.token}} get there from the sign-up`, `계정 삭제 "bye" 단계에 쓴 {{.account}} 값이 없어요. 가입에서 꺼낸 값은 {{.subject}}와 {{.token}}만`},
		"a value that no sign-up step has": {called("{{.visitor}}-{{.coupon}}", ""), "/",
			`sign-up step "up" needs {{.coupon}}, but no step provides it`, `가입 "up" 단계에 필요한 {{.coupon}} 값을 주는 단계가 없어요`},
		"a token before there is one": {called("{{.visitor}}-{{.token}}", ""), "/", `sign-up step "up" needs {{.token}}`, `가입 "up" 단계에 필요한 {{.token}} 값`},
		"a token that nobody names":   {then("", "token"), "/", "", ""},
		"a token that is named":       {then("account", "token"), "/", `sign-up step "me" needs {{.token}}`, `가입 "me" 단계에 필요한 {{.token}} 값`},
		"a value of the step before":  {then("account", "account"), "/", "", ""},
		"by a number in the teardown": {flow("account", "", "account", "/users/by-mail/user{{.userIndex}}@example.com?who={{.visitor}}"), "/",
			`teardown step "bye": user{{.userIndex}}@example.com may be somebody who was there before the run`,
			`계정 삭제 "bye" 단계가 고르는 계정(user{{.userIndex}}@example.com)은 전부터 있던 계정일 수 있어요`},
		"by a number in a header of the teardown": {func() domain.SignupFlow {
			f := flow("account", "", "account", "/me")
			f.Teardown[0].Headers = map[string]string{"X-User": "{{.userIndex}}"}
			return f
		}(), "/", `teardown step "bye": {{.userIndex}} may be somebody`, `계정 삭제 "bye" 단계가 고르는 계정({{.userIndex}})은`},
		"by a number in a header": {called(`","nickname":"{{.visitor}}`, "X-User-Id: {{.userIndex}}"), "/",
			`sign-up step "up": {{.userIndex}} comes out the same`, `가입 "up" 단계에 쓴 값({{.userIndex}})은`},
		"by a number that is a PIN": {called(`","device":"{{.visitor}}","pin":"10{{.userIndex}}`, ""), "/",
			`sign-up step "up": 10{{.userIndex}} comes out the same`, `가입 "up" 단계에 쓴 값(10{{.userIndex}})은`},
		"only a header has a number": {called("", "X-Forwarded-For: 10.0.0.{{.userIndex}}"), "/", "", ""},
		"the teardown sends the password": {func() domain.SignupFlow {
			f := flow("account", "", "account", "/users/{{.subject}}")
			f.Teardown[0].Body = `{"password":"pw-{{.userIndex}}"}`
			return f
		}(), "/", "", ""},
		"by a number, and they stay": {func() domain.SignupFlow {
			f := called("user{{.userIndex}}", "")
			f.Teardown = nil
			return f
		}(), "/", "", ""},
	} {
		r := journey([3]string{"home", c.journey, ""})
		r.CredentialPool = &domain.CredentialPool{Strategy: domain.CredBootstrapSignup, SignupFlow: &c.flow}
		err := r.check()
		if strings.HasPrefix(name, "by a number") || strings.HasPrefix(name, "a value of the sign-up") {
			r.CredentialPool.KeepAccounts = true
			if err := r.check(); err != nil {
				t.Errorf("%s, and all of them stay: %v", name, err)
			}
		}
		if c.en == "" {
			if err != nil {
				t.Errorf("%s: %v", name, err)
			}
			continue
		}
		if err == nil {
			t.Errorf("%s: nothing is said", name)
			continue
		}
		if said := domain.InWords(err); !strings.HasPrefix(said["en"], c.en) || !strings.HasPrefix(said["ko"], c.ko) {
			t.Errorf("%s: %v", name, said)
		}
	}
}

// TestWhoseAccountIsDeleted: a DELETE /me deletes whoever sends it. With the token or the
// session that somebody had copied along with it, their own account was gone after the run, and
// those of the visitors were still there. What the file doesn't show is found out during the
// teardown, see TestNobodyElseIsDeleted.
func TestWhoseAccountIsDeleted(t *testing.T) {
	const (
		admin = `POST /admin/login {"username":"admin","password":"pw-1"} -> adminToken`
		basic = "Authorization: Basic c2l0ZTpwdw=="
		// They are written out, so they are somebody's.
		jwt     = "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.c2ln"
		refresh = `{"refresh":"` + jwt + `"}`
	)
	for name, c := range map[string]struct {
		signUp string // a header of the sign-up
		steps  []string
		en, ko string // what it says, "" if all is well
	}{
		"by the id, as an admin":        {"", []string{"DELETE /users/{{.subject}} | Authorization: Bearer t-admin"}, "", ""},
		"by the name in the body":       {"", []string{`POST /users/delete {"email":"{{.visitor}}@example.com"} | Cookie: sid=s-admin`}, "", ""},
		"their own token":               {"", []string{"DELETE /me | Authorization: Bearer {{.token}}"}, "", ""},
		"their own token as a cookie":   {"", []string{"DELETE /me | Cookie: lang=ko; sid={{.token}}"}, "", ""},
		"their own cookie":              {"", []string{"DELETE /me"}, "", ""},
		"what says no more about it":    {"", []string{`POST /me/leave {"password":"pw-1","reason":"no use 4 it"} | X-Api-Key: k-1`}, "", ""},
		"as an admin who logs in first": {"", []string{admin, "DELETE /users/{{.subject}} | Authorization: Bearer {{.adminToken}}"}, "", ""},
		"as a program that does":        {"", []string{"POST /oauth/token grant_type=client_credentials&client_id=web&client_secret=s-1 -> adminToken", "DELETE /users/{{.subject}} | Authorization: Bearer {{.adminToken}}"}, "", ""},
		"with a value of their own":     {"", []string{"GET /me | Authorization: Bearer {{.token}} -> me", "DELETE /users/{{.me}} | Authorization: Bearer t-admin"}, "", ""},
		"behind the door of the site":   {basic, []string{"DELETE /me | " + basic}, "", ""},
		"by a page that only looks":     {"", []string{"GET /users/leave?id={{.subject}} | Cookie: sid=s-admin"}, "", ""},
		"an admin has a last word":      {"", []string{"DELETE /users/{{.subject}} | Authorization: Bearer t-admin", "POST /admin/logout | Authorization: Bearer t-admin"}, "", ""},
		"an admin needs a token first":  {"", []string{"POST /admin/form | Authorization: Bearer t-admin -> csrf", "POST /admin/users/{{.subject}}/delete csrf={{.csrf}} | Authorization: Bearer t-admin"}, "", ""},
		"an admin looks around":         {"", []string{`POST /admin/login {"username":"admin","password":"pw-1"}`, "GET /admin/home", "DELETE /users/{{.subject}}"}, "", ""},
		"what a browser sends as well":  {"", []string{"DELETE /me | Authorization: Bearer {{.token}} | X-User-Type: MEMBER | X-Account-Id: a-1 | X-Site-Token: s-1 | Cookie: _uetsid=ab12; user_lang=ko"}, "", ""},
		"they log in once more":         {"", []string{`POST /login {"email":"{{.visitor}}@example.com","password":"pw-1"}`, `POST /me/leave {"password":"pw-1"}`}, "", ""},
		"after an admin, as themselves": {"", []string{admin, `POST /login {"email":"{{.visitor}}@example.com","password":"pw-1"}`, "DELETE /me"}, "", ""},
		"after an admin, by a header":   {"", []string{admin, "DELETE /me | Authorization: Bearer {{.token}}"}, "", ""},
		"after an admin, by a cookie":   {"", []string{admin, "DELETE /me | Cookie: sid={{.token}}"}, "", ""},
		"out of the account of a firm":  {"", []string{"DELETE /accounts/7/members/{{.subject}} | X-Api-Key: k-1"}, "", ""},
		"by a link, as an admin":        {"", []string{admin, "GET /admin/users/delete?id={{.subject}}"}, "", ""},
		"a new token of their own":      {"", []string{`POST /login {"email":"{{.visitor}}@example.com","password":"pw-1"} -> token`, "DELETE /me | Authorization: Bearer {{.token}}"}, "", ""},
		"nothing deletes them": {"", []string{admin, "GET /me | Authorization: Bearer {{.token}}", "POST /auth/logout"},
			"auth.signup.teardown only logs in or looks at something, so the accounts would stay there. Add the request that deletes one, such as DELETE /users/{{.subject}}",
			"auth.signup.teardown에는 로그인하거나 보기만 하는 단계뿐이라 계정이 지워지지 않아요. DELETE /users/{{.subject}}처럼"},
		"a page that may do it": {"", []string{"GET /member/bye.do"}, "", ""},
		"the token of one": {"", []string{"DELETE /me | Authorization: Bearer t-me"},
			"teardown step \"d0\": the login in Authorization is the same for every visitor, so DELETE /me would delete the account of whoever that is. Write {{.token}} there instead",
			"계정 삭제 \"d0\" 단계에 적힌 로그인(Authorization)은 누구에게나 같아요. 이대로면 DELETE /me 요청이 그 로그인 주인의 계정을 지워요. 그 자리에 {{.token}}을 쓰세요"},
		"the session of one, too": {"", []string{"DELETE /me | Authorization: Bearer {{.token}} | Cookie: lang=ko; JSESSIONID=s-me"},
			`teardown step "d0": the login in Cookie (JSESSIONID) is the same`, `계정 삭제 "d0" 단계에 적힌 로그인(Cookie (JSESSIONID))은 누구에게나 같아요`},
		"the token and the session": {"", []string{"DELETE /me | Authorization: Bearer t-me | Cookie: sid=s-me; accessToken=t-me"},
			`teardown step "d0": the login in Authorization, Cookie (sid), Cookie (accessToken) is the same`, `계정 삭제 "d0" 단계에 적힌 로그인(Authorization, Cookie (sid), Cookie (accessToken))은`},
		"the id of one in a header":     {"", []string{"DELETE /me | X-User-Id: 7"}, `teardown step "d0": the login in X-User-Id is`, `계정 삭제 "d0" 단계에 적힌 로그인(X-User-Id)은`},
		"the password of one":           {"", []string{"DELETE /me | " + basic}, `teardown step "d0": the login in Authorization is`, `계정 삭제 "d0" 단계에 적힌 로그인(Authorization)은`},
		"the token of one in both":      {"Authorization: Bearer t-me", []string{"DELETE /me | Authorization: Bearer t-me"}, `teardown step "d0": the login in Authorization is`, `계정 삭제 "d0" 단계에 적힌 로그인(Authorization)은`},
		"the id of one":                 {"", []string{"DELETE /users/7 | Authorization: Bearer {{.token}}"}, `teardown step "d0": 7 may be somebody who was there`, `계정 삭제 "d0" 단계가 고르는 계정(7)은`},
		"the name of one":               {"", []string{`POST /auth/withdraw {"email":"me@corp.example","password":"pw-1"}`}, `teardown step "d0": me@corp.example may be`, `계정 삭제 "d0" 단계가 고르는 계정(me@corp.example)은`},
		"by another word":               {"", []string{"POST /me/leave | Authorization: Bearer t-me"}, `teardown step "d0": the login in Authorization is the same for every visitor, so POST /me/leave would delete`, `계정 삭제 "d0" 단계에 적힌 로그인(Authorization)은`},
		"by another word, after a look": {"", []string{"GET /me | Authorization: Bearer {{.token}}", "POST /me/leave | Authorization: Bearer t-me"}, `teardown step "d1": the login in`, `계정 삭제 "d1" 단계에`},
		"one of two":                    {"", []string{"DELETE /users/{{.subject}} | Authorization: Bearer t-admin", "DELETE /me | Authorization: Bearer t-admin"}, `teardown step "d1": the login in`, `계정 삭제 "d1" 단계에`},
		// Only one of the steps was put right after the first error.
		"after a check of their own": {"", []string{`POST /me/check {"password":"pw-1"} | Authorization: Bearer {{.token}}`, `PUT /me {"status":"left"} | Authorization: Bearer t-me`},
			`teardown step "d1": the login in Authorization is the same for every visitor, so PUT /me may change or delete the account of whoever that is. Write {{.token}}`,
			`계정 삭제 "d1" 단계에 적힌 로그인(Authorization)은 누구에게나 같아요. 이대로면 PUT /me 요청이 그 로그인 주인의 계정을 바꾸거나 지울 수 있어요. 그 자리에 {{.token}}을`},
		"in one word for it": {"", []string{"POST /closeAccount | Authorization: Bearer t-me"},
			`teardown step "d0": the login in Authorization is the same for every visitor, so POST /closeAccount would delete`, `계정 삭제 "d0" 단계에 적힌 로그인(Authorization)은`},
		"after a login of their own": {"", []string{`POST /login {"email":"{{.visitor}}@example.com","password":"pw-1"}`, "POST /member/withdraw.do | Cookie: JSESSIONID=s-me"},
			`teardown step "d1": the login in Cookie (JSESSIONID) is`, `계정 삭제 "d1" 단계에 적힌 로그인(Cookie (JSESSIONID))은`},
		"another is changed":            {"", []string{"DELETE /me", `PUT /users/7 {"status":"withdrawn"} | Authorization: Bearer t-admin`}, `teardown step "d1": 7 may be`, `계정 삭제 "d1" 단계가 고르는 계정(7)은`},
		"by a page, too":                {"", []string{"DELETE /me", "GET /member/leaveProc.do?memberNo=1024"}, `teardown step "d1": 1024 may be`, `계정 삭제 "d1" 단계가 고르는 계정(1024)은`},
		"by a page as an admin":         {"", []string{"DELETE /me", "GET /member/bye.do | Cookie: sid=s-me"}, `teardown step "d1": the login in Cookie (sid) is`, `계정 삭제 "d1" 단계에 적힌 로그인(Cookie (sid))은`},
		"that brings what nobody needs": {"", []string{"POST /me/close | Authorization: Bearer t-me -> done", "DELETE /users/{{.subject}} | Authorization: Bearer t-admin"}, `teardown step "d0": the login in Authorization is`, `계정 삭제 "d0" 단계에 적힌`},
		"and only a look after it":      {"", []string{"POST /me/close | Authorization: Bearer t-me -> done", "GET /bye?x={{.done}}"}, `teardown step "d0": the login in Authorization is`, `계정 삭제 "d0" 단계에 적힌`},
		"next to a token of their own":  {"", []string{"DELETE /me | X-Auth-Token: {{.token}} | Authorization: Bearer t-me"}, `teardown step "d0": the login in Authorization is`, `계정 삭제 "d0" 단계에 적힌 로그인(Authorization)은`},
		"next to a login of one":        {"", []string{"GET /test/token?user=me -> token", "DELETE /me | X-CSRF-Token: {{.token}} | Authorization: Bearer t-me"}, `teardown step "d1": the login in Authorization is the same`, `계정 삭제 "d1" 단계에 적힌 로그인(Authorization)은`},
		"a number that is no key":       {"", []string{`POST /start {"key":"12"} -> token`, "DELETE /me | Authorization: Bearer {{.token}}"}, "", ""},
		"a key, and who they are":       {"", []string{`POST /auth/token {"apiKey":"k-1","email":"{{.visitor}}@example.com"} -> token`, "DELETE /me | Authorization: Bearer {{.token}}"}, "", ""},
		"their own refresh token":       {"", []string{`POST /api/token/refresh/ {"refreshToken":"{{.token}}"} -> token`, "DELETE /me | Authorization: Bearer {{.token}}"}, "", ""},
		"or whoever has the cookie":     {"", []string{"POST /auth/refresh | X-Api-Key: k-1 -> token", "DELETE /me | Authorization: Bearer {{.token}}"}, "", ""},
		"nothing but a fresh look":      {"", []string{`POST /me/cache {"refresh":"true"} -> token`, "DELETE /me | Authorization: Bearer {{.token}}"}, "", ""},
		"their password once more":      {"", []string{`POST /me/check {"password":"pw-1"} -> token`, "DELETE /me | Authorization: Bearer {{.token}}"}, "", ""},
		"and at such an address":        {"", []string{`POST /login {"password":"pw-1"} | Authorization: Bearer {{.token}} -> token`, "DELETE /me | Authorization: Bearer {{.token}}"}, "", ""},
		"a code that all of them get":   {"", []string{`POST /me/leave/code {"authCode":"abcdefgh"} -> token`, "DELETE /me | Authorization: Bearer {{.token}}"}, "", ""},
		"the password of the site":      {"", []string{`POST /gate/login {"password":"staging"} -> gate`, "DELETE /me | X-Gate: {{.gate}} | Authorization: Bearer {{.token}}"}, "", ""},
		"out, and out once more":        {"", []string{"POST /auth/logout " + refresh, "DELETE /me"}, "", ""},
		"by the id with that token":     {"", []string{"POST /reissue " + refresh + " -> adm", "DELETE /users/{{.subject}} | Authorization: Bearer {{.adm}}"}, "", ""},
		"a key and their own token":     {"", []string{`POST /auth/token {"apiKey":"k-1"} | Authorization: Bearer {{.token}} -> token`, "DELETE /me | Authorization: Bearer {{.token}}"}, "", ""},
		"or theirs in the body":         {"", []string{`POST /auth/token {"apiKey":"k-1","token":"{{.token}}"} -> token`, "DELETE /me | Authorization: Bearer {{.token}}"}, "", ""},
		"their password, for a ticket":  {"", []string{`POST /me/login {"password":"pw-1"} -> ticket`, `POST /me/withdraw {"ticket":"{{.ticket}}"}`}, "", ""},
		"the site's, next to a login":   {"", []string{`POST /gate/login {"password":"staging"}`, "DELETE /me | Authorization: Bearer t-me"}, `teardown step "d1": the login in Authorization is the same`, `계정 삭제 "d1" 단계에 적힌 로그인(Authorization)은`},
		"a login in two steps":          {"", []string{admin, `POST /login/id {"username":"{{.visitor}}"}`, `POST /login {"password":"pw-1"}`, "DELETE /me"}, "", ""},
		"and a code after it":           {"", []string{`POST /login {"email":"{{.visitor}}@example.com","password":"pw-1"}`, `POST /login {"otp":"000000"}`, "DELETE /me"}, "", ""},
		"their password, to be sure":    {"", []string{`POST /password/verify {"password":"pw-1"}`, "DELETE /me"}, "", ""},
		"what isn't about anybody":      {"", []string{"GET /admin/reasons | Authorization: Bearer t-admin -> why", "DELETE /me?reason={{.why}} | Authorization: Bearer {{.token}}"}, "", ""},
		// It looks like a login, and is what deletes the account.
		"after their own, somebody's": {"", []string{"DELETE /me", `POST /auth/unregister {"email":"me@corp.example","password":"pw-1"}`, "POST /admin/cache/clear"}, `teardown step "d1": me@corp.example may be`, `계정 삭제 "d1" 단계가 고르는 계정(me@corp.example)은`},
		"in words of its own":         {"", []string{"DELETE /me", `POST /auth/account/close {"email":"me@corp.example","password":"pw-1"}`, "POST /auth/logout", "GET /me"}, `teardown step "d1": me@corp.example may be`, `계정 삭제 "d1" 단계가 고르는 계정(me@corp.example)은`},
		"that brings something":       {"", []string{"POST /me/leave | Authorization: Bearer t-me -> done", "DELETE /me?after={{.done}}"}, `teardown step "d0": the login in Authorization is`, `계정 삭제 "d0" 단계에 적힌`},
	} {
		f := domain.SignupFlow{
			Steps:   []domain.SignupStep{{ID: "up", Method: "POST", Path: "/users", Extract: map[string]string{"account": "id"}}},
			Capture: domain.SignupCapture{Subject: "account"},
		}
		if name, value, any := strings.Cut(c.signUp, ": "); any {
			f.Steps[0].Headers = map[string]string{name: value}
		}
		for i, line := range c.steps {
			s := domain.SignupStep{ID: domain.ID(fmt.Sprintf("d%d", i)), Headers: map[string]string{"Accept": "*/*"}}
			line, brings, any := strings.Cut(line, " -> ")
			if any {
				s.Extract = map[string]string{brings: brings}
			}
			parts := strings.Split(line, " | ")
			request := strings.SplitN(parts[0], " ", 3)
			if s.Method, s.Path = request[0], request[1]; len(request) == 3 {
				s.Body = request[2]
			}
			for _, h := range parts[1:] {
				name, value, _ := strings.Cut(h, ": ")
				s.Headers[name] = value
			}
			f.Teardown = append(f.Teardown, s)
		}
		r := journey([3]string{"home", "/", ""})
		r.CredentialPool = &domain.CredentialPool{Strategy: domain.CredBootstrapSignup, SignupFlow: &f}
		err := r.check()
		if err == nil && c.en != "" || err != nil && c.en == "" {
			t.Errorf("%s: %v, want %q", name, err, c.en)
			continue
		}
		if err == nil {
			continue
		}
		if said := domain.InWords(err); !strings.HasPrefix(said["en"], c.en) || !strings.HasPrefix(said["ko"], c.ko) ||
			!strings.Contains(said["en"], "--keep-accounts") || !strings.Contains(said["ko"], "--keep-accounts") {
			t.Errorf("%s: %v", name, said)
		}
		r.CredentialPool.KeepAccounts = true
		if err := r.check(); err != nil {
			t.Errorf("%s, and all of them stay: %v", name, err)
		}
	}
}

// TestStepsThatWaitForLaterOnes: they were never sent, and the run said that the server
// doesn't answer.
func TestStepsThatWaitForLaterOnes(t *testing.T) {
	abc := func(deps ...[2]string) RunSpec {
		r := journey([3]string{"a", "/a", ""}, [3]string{"b", "/b", ""}, [3]string{"c", "/c", ""})
		for _, d := range deps {
			r.Graph.Edges = append(r.Graph.Edges, domain.Edge{From: domain.ID(d[0]), To: domain.ID(d[1]), Dependency: true})
		}
		return r
	}
	for name, c := range map[string]struct {
		spec RunSpec
		want string
	}{
		"the first waits":  {abc([2]string{"b", "a"}), `step "a" depends on step "b", but no visit can get there first`},
		"a middle one":     {abc([2]string{"c", "b"}), `step "b" depends on step "c"`},
		"an earlier step":  {abc([2]string{"a", "c"}), ""},
		"two earlier ones": {abc([2]string{"a", "c"}, [2]string{"b", "c"}), ""},
		"never reached": {func() RunSpec {
			r := abc([2]string{"c", "b"})
			r.Graph.Edges[0].Weight = 0
			return r
		}(), ""},
		"a detour": {func() RunSpec { // some visits take a, c, b
			r := abc([2]string{"c", "b"})
			r.Graph.Edges = append(r.Graph.Edges, domain.Edge{From: "a", To: "c", Weight: 0.5}, domain.Edge{From: "c", To: "b", Weight: 1})
			return r
		}(), ""},
		"another start": {func() RunSpec {
			r := abc([2]string{"c", "b"})
			r.Graph.Edges = append(r.Graph.Edges, domain.Edge{From: "c", To: "b", Weight: 1})
			r.Segments = []domain.Segment{{Name: "s", Weight: 1, Start: "c"}}
			return r
		}(), ""},
	} {
		_, err := c.spec.Ready()
		if (err != nil) != (c.want != "") || err != nil && !strings.HasPrefix(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
		if err != nil && !strings.Contains(domain.InWords(err)[domain.Korean], "먼저 갈 길이 없어요") {
			t.Errorf("%s: not said in Korean", name)
		}
	}
}

// A value can go missing because its step was left out, and that is what has to be said.
func TestAValueFromAStepThatIsLeftOut(t *testing.T) {
	r := journey([3]string{"home", "/", ""}, [3]string{"list", "/items", "id"}, [3]string{"item", "/items/{{.id}}", ""})
	r.Skip = []domain.ID{"list"}
	if _, err := r.Ready(); err == nil || !strings.Contains(err.Error(), `step "item" needs {{.id}}, and the step that provides it is left out`) {
		t.Errorf("got %v", err)
	}
	r.Skip = []domain.ID{"list", "item"}
	if _, err := r.Ready(); err != nil {
		t.Errorf("without both of them: %v", err)
	}

	// It may be the login that somebody has left out, because everybody was the same person.
	e := journey([3]string{"home", "/", ""}, [3]string{"enter", "/v1/enter", "uid"}, [3]string{"orders", "/users/{{.uid}}/orders", ""})
	in := e.Templates["enter"]
	in.Method, in.PayloadTemplate = "POST", `{"email":"me@corp.example","password":"pw-1"}`
	e.Templates["enter"], e.Skip = in, []domain.ID{"enter"}
	for own, pool := range map[bool]*domain.CredentialPool{false: nil, true: {Strategy: domain.CredPool, Entries: []domain.Credential{{Subject: "kim", Secret: "t-kim"}}}} {
		e.CredentialPool = pool
		_, err := e.Ready()
		if said := domain.InWords(err); strings.Contains(said["en"], "write {{.subject}} instead") != own || strings.Contains(said["ko"], "{{.subject}}로 바꿔 쓰고") != own {
			t.Errorf("accounts of their own %v: %v", own, said)
		}
	}
	r.Skip, r.Users = []domain.ID{"list"}, []load.VirtualUser{{ID: "u", Vars: map[string]string{"id": "7"}}}
	if _, err := r.Ready(); err != nil {
		t.Errorf("the visitor brings it along: %v", err)
	}
}

// TestTheTargetsPathIsNotDoubled: the steps of an API description come with the path of its
// servers, and a target like http://localhost:3000/api/v3 has it, too.
func TestTheTargetsPathIsNotDoubled(t *testing.T) {
	for _, c := range []struct {
		target string
		paths  []string
		want   string
	}{
		{"http://h:1/api/v3", []string{"/api/v3/pets", "/api/v3/pets?limit=2"}, "http://h:1"},
		{"http://h:1/api/v3", []string{"/pets"}, "http://h:1/api/v3"},
		{"http://h:1/api", []string{"/api/a", "/login"}, "http://h:1/api"},
		{"http://h:1/api", []string{"/apis"}, "http://h:1/api"},
		{"http://h:1/api", []string{"/api"}, "http://h:1"},
		{"http://h:1", []string{"/api/a"}, "http://h:1"},
	} {
		steps := make([][3]string, len(c.paths))
		for i, p := range c.paths {
			steps[i] = [3]string{string(rune('a' + i)), p, ""}
		}
		r := journey(steps...)
		r.TargetEnv.BaseURL = c.target
		got, err := r.Ready()
		if err != nil || got.TargetEnv.BaseURL != c.want {
			t.Errorf("%s with %v: %s, %v, want %s", c.target, c.paths, got.TargetEnv.BaseURL, err, c.want)
		}
	}
	r := journey([3]string{"a", "/api/a", ""})
	t1 := r.Templates["a"]
	t1.Seen = map[string]int{"/api/a": 3, "/a": 1}
	r.Templates["a"], r.TargetEnv.BaseURL = t1, "http://h:1/api"
	if got, err := r.Ready(); err != nil || got.TargetEnv.BaseURL != "http://h:1/api" {
		t.Errorf("one address without the path is enough to keep it: %s, %v", got.TargetEnv.BaseURL, err)
	}
}

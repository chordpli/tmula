package load

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/chordpli/tmula/server/internal/domain"
	"github.com/chordpli/tmula/server/internal/obs"
)

func TestDoors(t *testing.T) {
	for path, want := range map[string]bool{
		"/login": true, "/users/sign_in": true, "/signIn": true, "/wp-login.php": true, "/session/new": true,
		"/oauth2/v2.0/authorize": true, "/auth/realms/shop/protocol/openid-connect/auth": true, "/로그인": true, "/userLogin": true,
		"/accounts/login/": true, "/api/auth/signin": true, "/account/log-on": true, "/sessions/New": true,
		"/member/loginForm.do": true, "/loginPage": true, "/loginform.php": true, "/LoginServlet": true, "/signInForm": true, "/LogOn": true, "/SAML/redirect": true,
		"/memberlogin.asp": true, "/logon.do": true, "/sso/start": true,
		"/": false, "/bloginfo": false, "/design/in-store": false, "/sessions/12": false, "/authors": false, "/catalog/index": false,
		"/assign/on-call": false, "/dashboard": false, "/cases": false, "/designIndex": false, "/document/signing": false, "/signInfo": false,
		"/authorizeCard":       false,
		"/member/login_ps.php": true, "/member/loginCheck.do": true, "/egovLoginUsr.do": true, "/loginFail.do": true, "/login-required": true,
		"/mypage/loginHistory.do": false, "/mypage/login-history": false, "/common/getLoginInfo.do": false, "/api/login-info": false,
		"/member/isLogin.do": false, "/loginSuccess.do": false, "/login_ok.php": false, "/loginComplete": false, "/main/loginMain.do": false,
		"/event/loginEvent.do": false, "/api/users/me/last-login": false, "/admin/logins": false, "/board/login-notice": false,
		"/signinHistory": false, "/api/sign-in/history": true, "/auth.do": true, "/cas.html": true, "/author.do": false,
		// What stands behind the question mark is about something else.
		"/member/login.do?returnUrl=%2Forder%2ForderList.do": true, "/login?menuId=100": true, "/Account/Login?ReturnUrl=%2FHome": true,
		"/orders?next=/login": false,
	} {
		if got := isDoor(path); got != want {
			t.Errorf("isDoor(%q) = %v, want %v", path, got, want)
		}
	}
}

// TestLoginPages: what a page that visitors are sent to may be called, or one that they open.
func TestLoginPages(t *testing.T) {
	for want, paths := range map[bool]string{
		true: `/login /member/loginMain.do /loginMain?menuNo=1 /member/login_main.jsp /member/loginHome.do /user/mainLogin.do
			/member/getLoginForm.do /common/getLoginPage.do /member/login_id.php /member/idLogin.do /userLoginMain
			/getMyLoginView.do /member/login.do?returnUrl=%2Forder%2ForderList.do`,
		false: `/ /main.do /main/index.do /member/loginInfo.do /common/getLoginInfo.do /member/isLogin.do /login_ok.php
			/member/loginIdCheck.do /common/loginUserId.do /member/getLoginId.do /member/myLogin.do /mypage/loginHistoryView.do
			/loginSuccessPage /home?from=loginMain.do`,
	} {
		for _, path := range strings.Fields(paths) {
			if got := isPage(path); got != want {
				t.Errorf("isPage(%q) = %v, want %v", path, got, want)
			}
		}
	}
}

// TestIsLogin: with which requests visitors sign in. A request like that further on in a visit
// excuses that the steps before it end at the login page.
func TestIsLogin(t *testing.T) {
	for want, requests := range map[bool]string{
		true: `POST /login|POST /member/loginProc.do|POST /member/login_ok.php|POST /member/loginOk.do|POST /member/getLogin.do|POST /member/idLogin.do|
			POST /member/login.do?returnUrl=%2Forder%2ForderList.do|POST /login/check|POST /login/loginMain.do|POST /users/sign_in|POST /session|POST /api/session|
			POST /sessions|POST /auth/login|POST /api/auth/callback/credentials|POST /auth/kakao|POST /oauth/token|POST /j_spring_security_check|POST /login/otp|POST /login/password|POST /auth/sign-in/password`,
		false: `GET /login|PUT /login|POST /logout|POST /auth/logout|POST /api/auth/signout|POST /member/logoutProc.do|POST /sso/logout|DELETE /session|
			POST /auth/refresh|POST /auth/token/refresh|POST /oauth/revoke|POST /api/auth/session|POST /api/auth/_log|POST /auth/me|POST /auth/withdraw|
			POST /auth/check|POST /auth/password|POST /login/password/reset|POST /auth/signup|POST /payments/authorize|POST /payments/auth|POST /orders/7/auth|POST /log/login|
			POST /member/loginHistory.do|POST /common/getLoginInfo.do|POST /loginMain/notices|POST /orders|POST /`,
	} {
		for _, request := range strings.Split(requests, "|") {
			method, path, _ := strings.Cut(strings.TrimSpace(request), " ")
			if got := isLogin(method, path); got != want {
				t.Errorf("isLogin(%s) = %v, want %v", request, got, want)
			}
		}
	}
}

// TestIsLoginByWhatItSays: at an address that doesn't tell, a name and a password do.
func TestIsLoginByWhatItSays(t *testing.T) {
	for want, steps := range map[bool][]domain.APITemplate{
		true: {
			{Method: "POST", Path: "/login"},
			{Method: "POST", Path: "/enter", PayloadTemplate: `{"email":"kim@example.com","password":"pw-1"}`},
		},
		false: {
			{Method: "POST", Path: "/enter"},
			{Method: "POST", Path: "/orders", PayloadTemplate: `{"email":"kim@example.com","sku":"A-1"}`},
			{Method: "POST", Path: "/signup", PayloadTemplate: `{"email":"kim@example.com","password":"pw-1"}`},
		},
	} {
		for _, step := range steps {
			if got := IsLogin(step); got != want {
				t.Errorf("IsLogin(%s %s) = %v, want %v", step.Path, step.PayloadTemplate, got, want)
			}
		}
	}
}

// TestSignsOut: and whoever leaves for good does something else.
func TestSignsOut(t *testing.T) {
	for want, paths := range map[bool]string{
		true:  "/logout /auth/logOut /member/logoutProc.do /users/sign_out /sign-out /api/auth/signout /user/log-off /로그아웃",
		false: "/check-out /checkout /me/leave /login?next=/logout /blog/out-of-office /about",
	} {
		for _, path := range strings.Fields(paths) {
			if got := SignsOut(path); got != want {
				t.Errorf("SignsOut(%q) = %v, want %v", path, got, want)
			}
		}
	}
	for want, paths := range map[bool]string{
		true:  "/me/leave /member/leaveProc.do /api/auth/withdraw?by=me /user/withdrawal /회원/탈퇴 /auth/unregister /member/delete.do",
		false: "/me /logout /leaves /member/save.do?next=/me/leave /close /orders/7/close",
	} {
		for _, path := range strings.Fields(paths) {
			if got := SaysDelete("POST", path); got != want {
				t.Errorf("SaysDelete(%q) = %v, want %v", path, got, want)
			}
		}
	}
	if !SaysDelete("DELETE", "/me") || SaysDelete("GET", "/me") {
		t.Error("the method says it, too")
	}
}

// TestDeletes: a run sent the POST /me/withdraw of a log with the login that somebody had pasted,
// and their account was gone.
func TestDeletes(t *testing.T) {
	for want, requests := range map[bool]string{
		true: `DELETE /items/7|POST /account/delete|POST /me/withdraw|post /me/withdraw|PATCH /users/7/withdraw|POST /member/withdraw.do|POST /auth/withdraw|
			POST /api/v1/members/me/leave|POST /member/leaveProc.do|POST /bbs/member_leave.php|POST /uss/umt/EgovMberWithdraw.do|POST /secession.do|
			POST /mypage/withdrawal|POST /my/leave|POST /settings/account/deactivate|PUT /users/{id}/deactivate|POST /회원/탈퇴|POST /members/7/status withdrawMember|
			POST /items/7 deleteItem|POST /account/close|POST /closeAccount|POST /users/close-account|POST /me/close|POST /api/v1/accounts/7/close|
			POST /member/closeProc.do|POST /users/{id}/close|PUT /users/me/closeAccount|POST /members/7/status closeAccount|POST /admin/users/7/close`,
		false: `GET /member/leave.do|GET /me/withdraw|POST /wallet/withdraw|POST /accounts/7/withdraw|POST /rooms/7/leave|POST /coupons/7/deactivate|
			POST /leave-requests|POST /me/orders|POST /members/7/status updateMember|POST /rooms/7 leaveRoom|GET /me withdrawMember|POST /me?from=leave|
			POST /orders/7/close|POST /me/orders/7/close|POST /accounts/7/positions/close|POST /user/popup/close|POST /auth/session/close|POST /me/notifications/close|
			GET /account/close|POST /close|POST /tickets/7 closeTicket`,
	} {
		for _, r := range strings.Split(requests, "|") {
			parts := strings.SplitN(strings.TrimSpace(r)+" ", " ", 3)
			if got := Deletes(parts[0], parts[1], strings.TrimSpace(parts[2])); got != want {
				t.Errorf("Deletes(%q) = %v, want %v", r, got, want)
			}
		}
	}
}

// wall is a site that shows nothing to those who are not signed in, the way most web
// frameworks do it: they are sent to the login page.
func wall(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	guarded := func(w http.ResponseWriter, r *http.Request) {
		if c, err := r.Cookie("sid"); (err != nil || c.Value != "ok") && r.Header.Get("Authorization") != "Bearer ok" {
			http.Redirect(w, r, "/login?next="+r.URL.Path, http.StatusFound)
			return
		}
		fmt.Fprint(w, "welcome")
	}
	mux.HandleFunc("GET /dashboard", guarded)
	mux.HandleFunc("GET /orders", guarded)
	mux.HandleFunc("GET /{$}", guarded)
	mux.HandleFunc("GET /moved", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/new-home", http.StatusFound) })
	mux.HandleFunc("GET /new-home", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "here now") })
	mux.HandleFunc("GET /partner", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://sso.example.test/start", http.StatusFound)
	})
	mux.HandleFunc("GET /shop-elsewhere", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://www.example.test/start", http.StatusFound)
	})
	mux.HandleFunc("GET /login", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "<html>please sign in</html>") })
	mux.HandleFunc("GET /api/auth/session", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "null") })
	mux.HandleFunc("POST /login", func(w http.ResponseWriter, r *http.Request) {
		if r.FormValue("password") != "right" {
			http.Redirect(w, r, "/login?error", http.StatusFound)
			return
		}
		http.SetCookie(w, &http.Cookie{Name: "sid", Value: "ok", Path: "/"})
		http.Redirect(w, r, "/dashboard", http.StatusFound)
	})
	mux.HandleFunc("POST /logout", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/login", http.StatusFound) })
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

// TestSentToTheLoginPage: the login page comes with a 200, so a site that showed nothing
// but that page was said to have held.
func TestSentToTheLoginPage(t *testing.T) {
	srv := wall(t)
	form := map[string]string{"Content-Type": "application/x-www-form-urlencoded"}
	journey := func(cred domain.Credential, most int, steps ...domain.APITemplate) string {
		var g domain.ScenarioGraph
		tmpls := make(map[domain.ID]domain.APITemplate)
		for i := range steps {
			id := domain.ID(fmt.Sprint(i))
			steps[i].ID = id
			tmpls[id] = steps[i]
			g.Nodes = append(g.Nodes, domain.Node{ID: id, APITemplateID: id})
			if i > 0 {
				g.Edges = append(g.Edges, domain.Edge{From: domain.ID(fmt.Sprint(i - 1)), To: id, Weight: 1})
			}
		}
		var got []string
		r := NewRunner(NewRESTAdapter(5*time.Second), srv.URL, tmpls)
		err := r.Walk(context.Background(), Session{Graph: g, Start: "0", MaxSteps: most, User: VirtualUser{ID: "u", Cred: cred}, Seed: 1}, func(sr StepResult) {
			if class := sr.Class(); class != "" {
				got = append(got, class)
			} else {
				got = append(got, fmt.Sprint(sr.Resp.StatusCode))
			}
		})
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(got, " ")
	}
	get := func(path string) domain.APITemplate { return domain.APITemplate{Method: "GET", Path: path} }
	login := func(password string) domain.APITemplate {
		return domain.APITemplate{Method: "POST", Path: "/login", Headers: form, PayloadTemplate: "password=" + password}
	}
	nobody := domain.Credential{}
	for _, c := range []struct {
		name  string
		cred  domain.Credential
		steps []domain.APITemplate
		want  string
	}{
		{"nobody signed in", nobody, []domain.APITemplate{get("/dashboard"), get("/orders")}, "login login"},
		{"a token that is accepted", domain.Credential{Secret: "ok"}, []domain.APITemplate{{Method: "GET", Path: "/orders", Headers: map[string]string{"Authorization": "Bearer {{.token}}"}}}, "200"},
		{"one that is not", domain.Credential{Secret: "old"}, []domain.APITemplate{{Method: "GET", Path: "/orders", Headers: map[string]string{"Authorization": "Bearer {{.token}}"}}}, "login"},
		{"the login of another host", nobody, []domain.APITemplate{get("/partner")}, "login"},
		{"another redirect", nobody, []domain.APITemplate{get("/moved"), get("/shop-elsewhere")}, "200 302"},
		// Visitors of this one start outside, are sent to the login page, which is their next
		// step, and sign in there.
		{"a journey with a login", nobody, []domain.APITemplate{get("/"), get("/login"), login("right"), get("/orders"), {Method: "POST", Path: "/logout"}}, "302 200 200 200 200"},
		{"whoever has a login has come in", domain.Credential{Secret: "old"}, []domain.APITemplate{get("/dashboard"), login("right"), get("/orders")}, "login 200 200"},
		{"a login that is turned down", nobody, []domain.APITemplate{get("/"), login("wrong"), get("/orders")}, "200 login login"},
		// Each page asks who is there, and nobody gets to see the login page or signs in.
		{"a question about the login", nobody, []domain.APITemplate{get("/dashboard"), get("/api/auth/session"), get("/orders"), get("/api/auth/session")}, "login 200 login 200"},
	} {
		if got := journey(c.cred, 10, c.steps...); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
	// A visit that is cut off would have seen the login page next.
	if got := journey(nobody, 1, get("/orders"), get("/dashboard"), get("/login")); got != "200 200" {
		t.Errorf("a visit of two steps before the login page: %s", got)
	}
	if got := journey(nobody, 1, get("/orders"), get("/dashboard"), get("/orders")); got != "login login" {
		t.Errorf("a visit of two steps before another one: %s", got)
	}
	// The address of another host may end where that begins.
	away := &http.Response{StatusCode: http.StatusFound, Header: http.Header{"Location": {"https://login.example.test?next=/orders"}}, Request: httptest.NewRequest(http.MethodGet, srv.URL+"/orders", nil)}
	if page := sentToLogin(away.Request, away); page != "/" {
		t.Errorf("sent to the login page %q of another host, want /", page)
	}
	if sr := (StepResult{Err: errLogin, Resp: Response{StatusCode: 200, Body: []byte("<html>please sign in</html>")}}); sr.Class() != obs.LoginClass || sr.Answer() != "" {
		t.Errorf("class %q, answer %q", sr.Class(), sr.Answer())
	}
}

// TestWhoIsSentToTheLoginPage: a customer's account and the checkout are what people have to
// sign in for, so ending at the login page is a failure there. Signing out ends there, too,
// and all is well.
func TestWhoIsSentToTheLoginPage(t *testing.T) {
	for _, c := range []struct {
		request, landed string
		want            bool
	}{
		{"GET /account", "/login", true},
		{"GET /accounts/12", "/login", true},
		{"PUT /account", "/login", true},
		{"GET /sessions/12", "/login", true},
		{"GET /check-out", "/login", true},
		{"POST /orders/confirm", "/login", true},
		{"POST /payments/verify", "/login", true},
		{"POST /groups/7/join", "/login", true},
		{"GET /", "/login", true},
		{"POST /sessions", "/sessions/new", true}, // a login that was turned down
		{"POST /login", "/login", true},
		{"POST /login", "/login?error", true},
		{"GET /logout", "/login?next=/logout", true}, // one has to be signed in for it
		{"GET /mypage/main.do", "/member/loginForm.do", true},
		{"POST /order/orderProc.do", "/loginPage", true},
		{"POST /product/registerProduct", "/loginForm", true},
		{"GET /member/changePassword", "/loginForm", true},
		{"POST /team/updateUser", "/loginForm", true},
		{"POST /member/loginProc.do", "/member/loginForm.do", true}, // turned down, too
		{"POST /login", "/login-page", true},
		{"POST /j_spring_security_check", "/loginForm.do", true},
		{"POST /loginProc", "/loginFail.do", true},
		{"GET /mypage/loginHistory.do", "/member/login.do", true},
		{"POST /user/cart/add", "/loginForm", true},
		{"POST /member/product/save", "/loginForm", true},
		{"POST /write.do", "/loginForm", true},
		{"GET /member/insertMember.do", "/loginForm", true},
		{"POST /member/update.do", "/loginForm", true},
		{"POST /groups/join/12345", "/loginForm", true},
		{"POST /my/accounts", "/loginForm", true},
		{"GET /mypage", "/auth.do", true},
		{"GET /", "/loginMain.do", true}, // nobody has signed in
		{"GET /mypage.do", "/member/loginMain.do", true},
		{"GET /order/orderList.do", "/member/getLoginForm.do", true},
		{"GET /mypage.php", "/member/login_id.php", true},
		{"GET /main/loginMain.do", "/member/login.do", true}, // that isn't what they ask for
		{"POST /mail/write.do", "/login", true},
		{"POST /account/withdraw", "/login", true},
		{"POST /accounts/withdrawal", "/login", true},
		{"POST /auth/refresh", "/login", true},
		{"POST /payments/auth", "/login", true},
		{"POST /auth/logout", "/login?next=/auth/logout", true},
		{"POST /member/loginProc.do", "/member/login.do", true}, // and once more
		{"POST /member/loginProc.do", "/member/loginProc.do", true},
		{"POST /member/login_ok.php", "/member/login.php", true},
		{"POST /login/password", "/login", true},
		{"POST /accounts/login/", "/accounts/login", true},

		{"POST /joinProc", "/loginForm", false},
		{"POST /join_proc.php", "/login_form.php", false},
		{"POST /join/step/3", "/loginForm", false},
		{"POST /join/step3", "/loginForm", false},
		{"POST /member/insertMember.do", "/member/loginForm.do", false},
		{"POST /member/memberJoin.do", "/member/loginForm.do", false},
		{"POST /user/userRegist.do", "/loginForm", false},
		{"POST /user/insert", "/user/loginForm", false},
		{"POST /member/save.do", "/member/loginForm.do", false},
		{"POST /member/updatePw.do", "/member/loginForm.do", false},
		{"POST /member/findPw.do", "/member/loginForm.do", false},
		{"POST /member/leave.do", "/member/loginForm.do", false},
		{"GET /member/emailAuth.do", "/member/loginForm.do", false},
		{"POST /j_spring_security_check", "/loginSuccess.do", false},
		{"POST /member/check.do", "/member/loginComplete.do", false},
		{"POST /login", "/loginMain.do", false},
		{"POST /member/login_ok.php", "/member/loginMain.do", false},
		{"POST /j_spring_security_check", "/loginMain.do", false},
		{"POST /auth/logout", "/member/loginForm.do", false},
		{"POST /account/create", "/login", false},
		{"POST /mber/insertMber.do", "/loginForm", false},
		{"POST /login", "/login/otpForm", false},
		{"POST /login", "/auth/myPage", false},
		{"POST /loginProc", "/sso/landingPage", false},
		{"GET /logout", "/login", false},
		{"GET /sign-out", "/login", false},
		{"POST /users/sign_out", "/login", false},
		{"DELETE /session", "/login", false},
		{"POST /register", "/login", false},
		{"POST /sign-up", "/login", false},
		{"POST /users", "/login", false},
		{"POST /join", "/login", false},
		{"GET /users/confirm", "/login", false},
		{"GET /verify-email", "/login?verified=1", false},
		{"POST /password/reset", "/login", false},
		{"POST /member/joinProc.do", "/member/loginForm.do", false},
		{"POST /user/registerUser", "/loginForm", false},
		{"POST /member/changePassword.do", "/loginForm", false},
		{"GET /member/logoutProc.do", "/member/loginForm.do", false},
		{"POST /signupProc", "/loginForm", false},
		{"GET /login.do", "/loginForm.do", false},
		{"GET /login", "/login/", false},
		{"POST /login/email", "/login/password", false},
		{"GET /account", "/account/home", false},
	} {
		method, path, _ := strings.Cut(c.request, " ")
		req := httptest.NewRequest(method, "http://shop.test"+path, nil)
		second := httptest.NewRequest(http.MethodGet, "http://shop.test"+c.landed, nil)
		second.Response = &http.Response{Request: req, StatusCode: http.StatusFound}
		page := ""
		if c.want {
			page, _, _ = strings.Cut(c.landed, "?")
		}
		if got := sentToLogin(req, &http.Response{StatusCode: 200, Request: second}); got != page {
			t.Errorf("%s that ends at %s: sent to the login page %q, want %q", c.request, c.landed, got, page)
		}
	}
}

// TestWhoIsStillOutside: half of the visits ended at a page called loginHistory, or at the login
// page, and so all the others who only got to see the login page were excused as well. Then it was
// enough that a page asked for /api/auth/session or /common/loginCheck.do: nobody had signed in,
// and everything had held.
func TestWhoIsStillOutside(t *testing.T) {
	steps := make(map[domain.ID]domain.APITemplate)
	for id, request := range map[domain.ID]string{
		"mypage": "GET /mypage", "orders": "GET /orders", "history": "GET /mypage/loginHistory.do", "page": "GET /member/login.do",
		"in": "POST /member/loginProc.do", "session": "POST /sessions", "join": "POST /joinProc", "out": "POST /auth/logout",
		"asks": "GET /member/login.do?returnUrl=%2Forder%2ForderList.do", "main": "GET /member/loginMain.do", "cart": "GET /cart", "refresh": "POST /auth/refresh",
		"session?": "GET /api/auth/session", "check?": "GET /common/loginCheck.do", "with": "GET /auth/login/{provider}", "home": "GET /",
		"again": "POST /member/login.do",
	} {
		method, path, _ := strings.Cut(request, " ")
		steps[id] = domain.APITemplate{Method: method, Path: path}
	}
	for visit, want := range map[string]string{ // where all is well, with another login page than /member/login.do in front
		"mypage orders":                                   "",
		"mypage orders history":                           "",
		"mypage join orders":                              "",
		"mypage page in orders":                           "mypage page",
		"orders mypage in":                                "orders mypage",
		"mypage session orders":                           "mypage",
		"mypage in orders in orders":                      "mypage",
		"orders mypage page":                              "orders mypage",
		"mypage page orders":                              "mypage",
		"mypage start page exit":                          "mypage start",
		"mypage exit":                                     "",
		"orders asks":                                     "orders",
		"/member/loginMain.do: orders main":               "orders",
		"orders main":                                     "", // they see /member/login.do, so this one comes after a login
		"/en/member/login.do: mypage page":                "mypage",
		"/member/login.do;jsessionid=8F3A9C: mypage page": "mypage",
		"/Member/Login.do: mypage page":                   "mypage",
		"/en/member/login.do: mypage asks":                "mypage",
		"again orders again":                              "", // they had signed in
		"/auth/login/kakao: mypage with":                  "mypage",
		"/: mypage home":                                  "", // of another host
		"mypage session? orders session? cart":            "",
		"mypage check? orders":                            "",
		"mypage session? page":                            "mypage session?",
		"mypage orders cart page":                         "mypage orders cart", // a page has asked for all of them at once
		"mypage orders cart orders page":                  "orders cart orders",
		"mypage out page orders":                          "out",
		"mypage orders out":                               "",
		"mypage orders refresh":                           "",
		"mypage orders last":                              "mypage orders last", // it is cut off, and others go to the login page from there
		"mypage orders cart orders last":                  "orders cart orders last",
		"mypage last orders":                              "",
	} {
		login, sees, other := strings.Cut(visit, ": ")
		if !other {
			login, sees = "/member/login.do", visit
		}
		var path []domain.ID
		for _, id := range strings.Fields(sees) {
			path = append(path, domain.ID(id))
		}
		outside := beforeLogin(path, steps, []domain.Edge{{From: "last", To: "orders"}, {From: "last", To: "page"}, {From: "orders", To: "cart"}})
		var got []string
		for i, id := range path {
			if outside(i, login) {
				got = append(got, string(id))
			}
		}
		if strings.Join(got, " ") != want {
			t.Errorf("%s: %q, want %q", visit, got, want)
		}
	}
}

// TestALoginSentBackToItsPage: with a login of its own the run would go on as nobody.
func TestALoginSentBackToItsPage(t *testing.T) {
	srv := wall(t)
	r := NewRunner(NewRESTAdapter(5*time.Second), srv.URL, nil)
	g := domain.ScenarioGraph{Nodes: []domain.Node{{ID: "in", APITemplateID: "in"}}}
	flow := func(password string) error {
		_, _, err := r.RunOnceCapture(context.Background(), g, map[domain.ID]domain.APITemplate{"in": {
			ID: "in", Method: "POST", Path: "/login", PayloadTemplate: "password=" + password,
			Headers: map[string]string{"Content-Type": "application/x-www-form-urlencoded"},
		}}, "in", 5, VirtualUser{ID: "u"}, 1)
		return err
	}
	if err := flow("right"); err != nil {
		t.Errorf("the right password: %v", err)
	}
	err := flow("wrong")
	if !errors.Is(err, errLogin) || err.Error() != "POST /login: the server sent the visitor to its login page" {
		t.Errorf("the wrong password: %v", err)
	}
	if ko := domain.InWords(err)[domain.Korean]; ko != "POST /login: 서버가 로그인 화면으로 돌려보냈어요" {
		t.Errorf("in Korean: %q", ko)
	}
}

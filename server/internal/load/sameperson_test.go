package load

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chordpli/tmula/server/internal/domain"
)

// TestSignsInAsOne: which steps of a journey make everybody the same person. Whatever is taken
// for one by mistake is left out of the test, or is sent as if nobody had logged in.
func TestSignsInAsOne(t *testing.T) {
	const person = `{"email":"me@corp.example","password":"pw-1"}`
	theirs := []domain.APITemplate{
		{Method: "POST", Path: "/v1/enter", PayloadTemplate: `{"userId":"{{.username}}","password":"{{.password}}"}`},
		{Method: "POST", Path: "/v2/sessions?web=1"}, {Method: "POST", Path: "/graphql"}, {Method: "GET", Path: "/v1/profile"},
		{Method: "POST", Path: "/v1/sessions/create"},
		{Method: "POST", Path: "/api/members/social", PayloadTemplate: `{"token":"kakao-{{.userIndex}}","provider":"KAKAO"}`},
	}
	for want, requests := range map[bool][]string{
		true: {
			`POST /login ` + person,
			`POST /api/session ` + person,
			`POST /v1/enter {"userId":"kim","password":"pw-1"}`, // as they do it themselves
			`POST /v1/enter`,
			`POST /api/members/social {"provider":"KAKAO","token":"k-1"}`,
			`POST /graphql {"query":"mutation($e: String!, $p: String!) { login(e: $e, p: $p) { token } }","variables":{"email":"me@corp.example","password":"pw-1"}}`,
			`POST /oauth/token grant_type=password&username=kim&password=pw-1`,
			`POST /oauth/token grant_type=client_credentials&client_id=web&client_secret=s-1`,
			`POST /oauth/token grant_type=refresh_token&refresh_token=r-1`,
			`POST /login/kakao {"accessToken":"k-1"}`,
			`POST /identity/connect/token grant_type=password&username=kim&password=pw-1&client_id=web`,
			`POST /auth/v1/token?grant_type=password ` + person,
			`POST /login?user=kim&password=pw-1`,
			`POST /login session%5Bemail%5D=me%40corp.example&session%5Bpassword%5D=pw-1`,
			`POST /auth {"user_session":{"email":"me@corp.example","password":"pw-1"}}`,
			`POST /auth/sign-in/email ` + person, // and not an address to be changed
			`POST /api/login {"username":"kim"}`,
			`POST /auth/social {"provider":"kakao","accessToken":"k-1"}`,
			`POST /auth/refresh {"refreshToken":"r-1"}`,
			`POST /auth/naver {"naverId":"4711"}`,
			`POST /auth {"id":"kim","pw":"pw-1"}`,
			`POST /shop/auth {"id":"kim","pw":"pw-1"}`,
			`POST /users/sign_in user%5Bemail%5D=me%40corp.example&user%5Bpassword%5D=pw-1`,
			`POST /ko/signIn ` + person,
			`POST /member/loginProc.do userId=kim&userPw=pw-1`,
			`POST /bbs/login_check.php mb_id=kim&mb_password=pw-1`,
			`POST /j_spring_security_check j_username=kim&j_password=pw-1`,
			`POST /api/token/ {"username":"kim","password":"pw-1"}`,
			`POST /user/authenticate {"username":"kim","password":"pw-1"}`,
			`POST /api/authorize {"username":"kim","password":"pw-1"}`,
			`POST /api/auth/callback/credentials csrfToken=abc&username=kim&password=pw-1&json=true`,
			`POST /v1/accounts:signInWithPassword?key=AIza {"email":"me@corp.example","password":"pw-1","returnSecureToken":true}`,
			`POST /v1/enter {"phone":"01012345678","code":"123456"}`,
			`POST /v1/enter {"userId":"kim","password":"pw-1","csrf":"{{.csrf}}","items":[7]}`,
			`POST /v1/sessions/create ` + person,
			`POST /login _csrf={{.csrf}}&username=kim&password=pw-1`,
			`POST /api/login {"email":"me@corp.example","password":"pw-1","deviceId":"{{uuid}}"}`,
			`POST /j_security_check j_username=kim&j_password=pw-1`,
			`POST /shop/j_spring_security_check j_username=kim&j_password=pw-1`,
			`POST /member/auth.do userId=kim&userPw=pw-1`,
			`POST /auth.php id=kim&pw=pw-1`,
			`POST /api/v1/sessions.json {"username":"kim","password":"pw-1"}`,
			`POST /api/kakaoLogin {"kakaoId":"4711"}`,
			`POST /api/kakaoLogin {"accessToken":"k-1"}`,
			`POST /login/member ` + person,
			`POST /login/password ` + person,
			`POST /member/login_ok.php id=kim&pw=pw-1&gubun=1`,
			`POST /shop/member/loginOk.do id=kim&pw=pw-1`,
			`POST /member/loginMain.do userId=kim&userPw=pw-1`,
			`POST /member/login.do?returnUrl=%2Forder%2ForderList.do userId=kim&userPw=pw-1`,
			`POST /order/guestLogin.do id=kim&password=pw-1`,
			`POST /j_security_check`,
			`POST /member/memberLoginProc.do`,
			`POST /uat/uia/actionLogin.do`,
			`POST /login`, // as a log has it
			`POST /shop/login/`,
			`POST /users/sign_in`,
			`POST /v2/sessions`,
		},
		false: {
			`POST /login {"email":"{{.subject}}","password":"{{.token}}"}`,
			`POST /login {"email":"user-{{.visitor}}@corp.example","password":"pw-1"}`,
			`POST /auth/refresh {"refreshToken":"{{.refresh}}"}`,
			`POST /login {"lang":"ko"}`,
			`POST /gate/login {"password":"staging"}`, // which lets everybody in, whoever they are
			`POST /auth/reauth {"password":"pw-1"}`,
			`POST /enter ` + person,
			`PUT /login ` + person,
			`GET /login`,
			`POST /logout`,
			`POST /signup ` + person,
			`POST /users ` + person,
			`POST /api/join ` + person,
			`POST /api/createUser ` + person,
			`POST /auth/register ` + person,
			`POST /auth/create ` + person,
			`POST /v1/profile ` + person,
			`POST /password ` + person,
			`POST /auth/check-email {"email":"me@corp.example"}`,
			`POST /login/history {"userId":7}`,
			`POST /contact {"email":"me@corp.example","text":"hello"}`,
			`POST /coupons/redeem {"email":"me@corp.example","code":"SUMMER"}`,
			`POST /orders {"name":"Kim","phone":"01012345678","password":"1234","items":[7]}`,
			`POST /boards/7/posts {"nickname":"kim","password":"1234","title":"hi"}`,
			`POST /transfers {"accountNo":"110123456","amount":1000,"pin":"1234"}`,
			`POST /payments/authorize {"amount":1000,"cardToken":"c-1","email":"me@corp.example","password":"12"}`,
			`POST /payments/auth {"amount":1000,"cardToken":"c-1"}`,
			`POST /api/authorize {"amount":1000,"cardToken":"c-1"}`,
			`POST /session/checkout {"items":[7],"cardToken":"c-1"}`,
			`POST /checkout/sessions {"items":[7],"email":"me@corp.example"}`,
			`POST /v1/games/7/sessions {"userId":7}`,
			`POST /events/7/sign-in {"email":"me@corp.example"}`,
			`POST /push/token {"userId":7,"token":"p-1"}`,
			`POST /session/likes {"item":7}`,
			`POST /graphql {"query":"mutation($n: String!) { order(n: $n) { id } }","variables":{"email":"me@corp.example"}}`,
			`POST /auth/pin {"pin":"1234"}`, // for a payment
			`POST /auth/otp/verify {"code":"000000"}`,
			`POST /auth/link/kakao {"accessToken":"k-1"}`,
			`POST /oauth/revoke token=r-1`,
			`POST /oauth/token grant_type=authorization_code&code={{.code}}&client_id=web&client_secret=s-1`,
			`POST /v1/enter {"userId":"{{.subject}}","password":"pw-1"}`,
			`POST /payments/auth {"cardNo":"4111111111111111","password":"12","birth":"900101"}`,
			`POST /pay/auth {"userId":"kim","payPassword":"123456","amount":1000}`,
			`POST /posts/how-to-login/comments {"nickname":"kim","password":"1234","content":"hi"}`,
			`POST /mypage/loginHistory.do {"userId":"kim","page":1}`,
			`POST /events/loginBonus {"userId":7}`,
			`POST /member/checkLoginId {"loginId":"kim"}`,
			`POST /member/getLoginId.do {"loginId":"kim"}`,
			`POST /main/loginMain.do menuNo=100`,
			`POST /log/login ` + person,
			`POST /auth/withdraw {"password":"pw-1","reason":"etc"}`,
			`POST /auth/leave ` + person,
			`POST /common/getLoginInfo.do`,
			`POST /api/getLoginUserInfo`,
			`POST /member/isLogin.do`,
			`POST /member/loginCheck.do`, // it may ask whether somebody is signed in
			`POST /member/loginExtend.do`,
			`POST /api/users/me/last-login`,
			`POST /api/login-devices`,
			`POST /admin/stats/logins`,
			`POST /rewards/daily-login`,
			`POST /loginReward.do`, // nobody knows what that is
			`POST /payments/authorize`,
			`POST /checkout/sessions`,
			`POST /attendance/sign-in`,
			`POST /session`, // for a guest
			`POST /auth/refresh`,
			`POST /guest`,
			`POST /graphql`,
			`POST /auth/verify-code {"phone":"01012345678","code":"123456"}`, // see TestMaySignInAsOne
			`POST /auth/pass/result {"token":"p-1"}`,
			`POST /auth/device-token {"token":"p-1"}`,
			`POST /track/login {"userId":7}`,
			`POST /api/logs/login`,
			`POST /api/members/social {"provider":"KAKAO","token":"{{.kakao}}"}`,
			`POST /api/members/social {"provider":"KAKAO"}`,
			`POST /api/members/social {"token":"k-1"}`,
			`POST /api/members/social {"provider":"KAKAO","token":"k-1","password":"pw-1"}`,
			`POST /api/members/social {"provider":"KAKAO","token":"k-1","item":7}`,
		},
	} {
		for _, r := range requests {
			parts := strings.SplitN(r+"  ", " ", 3)
			step := domain.APITemplate{Method: parts[0], Path: parts[1], PayloadTemplate: strings.TrimSpace(parts[2])}
			if !strings.HasPrefix(step.PayloadTemplate, "{") {
				step.Headers = map[string]string{"Content-Type": "application/x-www-form-urlencoded"}
			}
			if got := SignsInAsOne(step, theirs...); got != want {
				t.Errorf("%s: %v, want %v", r, got, want)
			}
			// Who asks makes no difference.
			step.Headers = map[string]string{"Authorization": "Bearer {{.token}}", "Content-Type": step.Headers["Content-Type"]}
			if got := SignsInAsOne(step, theirs...); got != want {
				t.Errorf("%s: %v for whoever has a login, want %v", r, got, want)
			}
		}
	}
	if SignsInAsOne(domain.APITemplate{Method: "POST", Path: "/v1/enter", PayloadTemplate: `{"userId":"kim","password":"pw-1"}`}) {
		t.Error("nobody has said that people sign in at /v1/enter")
	}
}

func TestSignsIn(t *testing.T) {
	for want, requests := range map[bool]string{
		true: `POST /v1/enter {"userId":"{{.username}}","password":"{{.password}}"}|POST /sms/check {"phone":"010{{.userIndex}}","code":"000000"}|POST /login|
			POST /auth/kakao {"token":"{{.kakao}}"}|POST /v1/enter {"session":{"password":"pw-1"}}|POST /member/login_ok.php`,
		false: `POST /addresses {"name":"{{.visitor}}","phone":"010{{.userIndex}}"}|POST /cart {"item":7}|POST /v1/enter {"name":"{{.visitor}}"}|GET /users|GET /csrf|
			POST /users {"email":"{{.visitor}}@corp.example","password":"pw-1"}|POST /auth/signup {"email":"{{.visitor}}@corp.example"}`,
	} {
		for _, r := range strings.Split(requests, "|") {
			parts := strings.SplitN(strings.TrimSpace(r)+"  ", " ", 3)
			if got := SignsIn(domain.APITemplate{Method: parts[0], Path: parts[1], PayloadTemplate: strings.TrimSpace(parts[2])}); got != want {
				t.Errorf("%s: %v, want %v", r, got, want)
			}
		}
	}
}

// TestMaySignInAsOne: nobody can tell what these are, and whoever has made the file should
// hear of it. Whatever says by its address that it is something else is none of them.
func TestMaySignInAsOne(t *testing.T) {
	for want, requests := range map[bool][]string{
		true: {
			`POST /v1/enter {"userId":"kim","password":"pw-1"}`,
			`POST /v1/enter {"email":"me@corp.example","password":"pw-1","csrf":"{{.csrf}}"}`,
			`POST /orders/lookup {"name":"Kim","phone":"01012345678","password":"1234"}`,
			`POST /auth/verify-code {"phone":"01012345678","code":"123456"}`,
			`POST /auth/email {"email":"me@corp.example","password":"pw-1"}`,
			`POST /api/collections/users/auth-with-password {"identity":"me@corp.example","password":"pw-1"}`,
			`POST /v1/account/sessions/email {"email":"me@corp.example","password":"pw-1"}`,
			`POST /web/session/authenticate {"jsonrpc":"2.0","params":{"db":"x","login":"kim","password":"pw-1"}}`,
			`POST /user_sessions user_session%5Bemail%5D=me%40corp.example&user_session%5Bpassword%5D=pw-1`,
			`POST /my-account/ username=kim&password=pw-1&woocommerce-login-nonce=abc&login=Log+in`,
			`POST /cmd?do=enter&user=kim&password=pw-1`,
			`POST /index.php act=procMemberLogin&user_id=kim&password=pw-1`,
			`POST /shop/member.html type=login&id=kim&passwd=pw-1`,
			`POST /v1/enter userid=kim&userpw=pw-1&x=10&y=11&referer=%2F&idsave=on&ssl=1&gubun=1`,
			`POST /v1/enter compCd=1000&siteCd=A01&domain=corp&chk_id=Y&id=kim&pw=pw-1`,
			`POST /realms/shop/protocol/openid-connect/token grant_type=password&client_id=web&username=kim&password=pw-1`,
			`POST /graphql {"query":"mutation($e: String!, $p: String!) { tokenCreate(email: $e, password: $p) { token } }","variables":{"email":"me@corp.example","password":"pw-1"}}`,
			`POST /graphql {"operationName":"Login","variables":{"input":{"username":"kim","password":"pw-1"}},"query":"mutation Login($input: LoginInput!) { login(input: $input) { ok } }"}`,
			`POST /login {"payload":"U2FsdGVkX19abcdef0123456789"}`, // encrypted
			`POST /member/loginProc.do securedUsername=3f2a99c1&securedPassword=8b1cd0e2`,
			`POST /login U2FsdGVkX19abcdef0123456789`,
		},
		false: {
			`POST /graphql {"operationName":"DeleteAccount","variables":{"email":"me@corp.example","password":"pw-1"},"query":"mutation DeleteAccount($password: String!) { deleteAccount(password: $password) { ok } }"}`,
			`POST /v1/enter`,
			`POST /v1/enter {"userId":"{{.subject}}","password":"{{.token}}"}`,
			`POST /v1/enter {"userId":"kim"}`,
			`POST /gate {"password":"staging"}`,
			`PUT /me {"userId":"kim","password":"pw-1"}`,
			`POST /signup {"email":"me@corp.example","password":"pw-1"}`,
			`POST /users {"email":"me@corp.example","password":"pw-1"}`,
			`POST /auth/register {"email":"me@corp.example","password":"pw-1"}`,
			`POST /member/insertMember.do userId=kim&userPw=pw-1`,
			`POST /coupons/redeem {"email":"me@corp.example","code":"SUMMER"}`,
			`POST /orders {"items":[7]}`,
			`POST /orders {"name":"Kim","phone":"01012345678","password":"1234","items":[7]}`,
			`POST /payments {"cardNo":"4111111111111111","password":"12","birth":"900101"}`,
			`POST /pay/auth {"userId":"kim","payPassword":"123456","amount":1000}`,
			`POST /boards/7/posts {"nickname":"kim","password":"1234","title":"hi"}`,
			`POST /auth/unregister {"email":"me@corp.example","password":"pw-1"}`, // that deletes the account
			`POST /member/withdraw.do {"id":"me","password":"pw-1"}`,
			`POST /login`, // nothing is in it, see SignsInAsOne
			`POST /login {"payload":"{{.sealed}}"}`,
			`POST /login {"payload":""}`,
			`POST /login {"password":"staging"}`,
			`POST /login {"otp":"123456"}`,
			`POST /login {"remember":true,"grant_type":"guest"}`,
			`POST /login?locale=ko {"password":"staging"}`,
			`POST /notes {"payload":"U2FsdGVkX19abcdef0123456789"}`,
			`POST /auth/check {"payload":"U2FsdGVkX19abcdef0123456789"}`,
		},
	} {
		for _, r := range requests {
			parts := strings.SplitN(r+"  ", " ", 3)
			step := domain.APITemplate{Method: parts[0], Path: parts[1], PayloadTemplate: strings.TrimSpace(parts[2]), Headers: map[string]string{"X-User-Id": "7"}}
			if !strings.HasPrefix(step.PayloadTemplate, "{") {
				step.Headers["Content-Type"] = "application/x-www-form-urlencoded"
			}
			if got := MaySignInAsOne(step); got != want {
				t.Errorf("%s: %v, want %v", r, got, want)
			}
		}
	}
}

func TestLoginsIn(t *testing.T) {
	for request, want := range map[string]string{
		"/orders?access_token=t-1&page=2":                                           "?access_token=t-1",
		"/ws?token={{.token}}":                                                      "?token={{.token}}",
		"/ws?token={{ .token }}&v=1":                                                "?token={{ .token }}",
		"/a.php?PHPSESSID=s-1":                                                      "?PHPSESSID=s-1",
		"/a?sessionId=s-1&chatSessionId=c-1":                                        "?sessionId=s-1",
		"/a?access_token=":                                                          "",
		"/a?userId=7&account=1&csrf_token=c-1":                                      "",
		`/a {"accessToken":"t-1","item":7}`:                                         "accessToken=t-1",
		`/a {"auth": {"access_token" : "{{.access}}"}, "token": "tok_visa"}`:        "access_token={{.access}}",
		`/a access_token=t-1&item=7`:                                                "access_token=t-1",
		`/a {"query":"{ me(sessionId: \"s-1\") { id } }"}`:                          "sessionId=s-1",
		`/a {"cardToken":"c-1","pushToken":"p-1","refreshToken":"r-1","user":"me"}`: "",
	} {
		path, body, _ := strings.Cut(request, " ")
		if strings.HasPrefix(request, "/ws?token={{ ") {
			path, body = request, ""
		}
		var got []string
		for name, value := range LoginsIn(domain.APITemplate{Path: path, PayloadTemplate: body, Headers: map[string]string{"Authorization": "Bearer t-1"}}) {
			got = append(got, name+"="+value)
		}
		if strings.Join(got, " ") != want {
			t.Errorf("%s: %q, want %q", request, got, want)
		}
	}
}

func TestSaysWho(t *testing.T) {
	for want, names := range map[bool]string{
		true: `Authorization Proxy-Session X-Auth-Token X-Access-Token accessToken jwt X-User X-User-Id X-Member-No X-Session-Id
			sid connect.sid SESSION sessionid session_id JSESSIONID JSESSIONIDSSO PHPSESSID ASP.NET_SessionId ASPSESSIONIDQQABCD
			laravel_session _myapp_session app_session api.sid koa.sess ci_session next-auth.session-token SSOSESSION .AspNetCore.Session
			X-Auth X-Shop-Access-Token cart_token SSID X-Customer-Id uid .ASPXAUTH .AspNetCore.Cookies .AspNetCore.Identity.Application
			.AspNet.ApplicationCookie remember-me remember_web_59ba36addc2b KEYCLOAK_IDENTITY LtpaToken2 wordpress_logged_in_0a1b
			_platform_session language_school_session _country_club_session_id X-Platform-Session shop_ab_session`,
		false: `Accept Cookie lang theme X-Api-Key X-Api-Token X-Client-Token X-App-Auth User-Agent X-Device-Token Proxy-Authorization
			csrftoken XSRF-TOKEN X-CSRF-Token csrf_session _csrf captcha_token sidebar_state inside assessment_id assess possession
			_ga _gid ai_session ai_user ajs_user_id _hjSession_123 _hjSessionUser_123 optimizelyEndUserId intercom-session-abc AWSALB
			_uetsid __stripe_sid analytics_session_id airbridge_user ab.storage.sessionId.k1 braze_session X-Datadog-Session-Id
			X-User-Type X-Auth-Provider X-User-Country X-Member-Grade X-Login-Type login_type user_lang X-Session-Type session_lang _ - x`,
	} {
		for _, name := range strings.Fields(names) {
			if SaysWho(name) != want {
				t.Errorf("%s: %v, want %v", name, !want, want)
			}
		}
	}
}

// TestHoldsLogin: which headers count next to a login of the visitor's own.
func TestHoldsLogin(t *testing.T) {
	for want, names := range map[bool]string{
		true:  "Authorization authorization X-Auth-Token X-Access-Token Session-Id",
		false: "X-Account-Id X-Session-Id X-User-Id X-Site-Token X-Shopify-Storefront-Access-Token X-Request-Token",
	} {
		for _, name := range strings.Fields(names) {
			if HoldsLogin(name) != want {
				t.Errorf("%s: %v, want %v", name, !want, want)
			}
		}
	}
}

// TestSameForAll: a login that is written out in full is that of one person, unless there is
// nothing in it that could say who.
func TestSameForAll(t *testing.T) {
	for name, c := range map[string]struct {
		login []domain.APITemplate
		want  bool
	}{
		"a body":            {[]domain.APITemplate{{Path: "/login", PayloadTemplate: `{"user":"me"}`}}, true},
		"in the address":    {[]domain.APITemplate{{Path: "/login?user=me"}}, true},
		"a header":          {[]domain.APITemplate{{Path: "/login", Headers: map[string]string{"Authorization": "Basic bWU6cHc="}}}, true},
		"a guest":           {[]domain.APITemplate{{Path: "/guest", Headers: map[string]string{"Accept": "x/y"}}}, false},
		"each their own":    {[]domain.APITemplate{{Path: "/login", PayloadTemplate: `{"user":"{{.username}}"}`}}, false},
		"by their header":   {[]domain.APITemplate{{Path: "/login", Headers: map[string]string{"X-User": "{{.username}}"}}}, false},
		"in the second one": {[]domain.APITemplate{{Path: "/start", PayloadTemplate: `{"app":"web"}`}, {Path: "/login", PayloadTemplate: `{"user":"{{.username}}"}`}}, false},
	} {
		if got := SameForAll(c.login...); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}

// TestWithTheirOwnToken: it takes the place of the login that is the same for all, in the form
// that the server wants, unless somebody has none.
func TestWithTheirOwnToken(t *testing.T) {
	theirs, bearer := domain.Credential{Secret: "t-kim"}, map[string]string{"Authorization": "Bearer {{.token}}"}
	for name, c := range map[string]struct {
		headers map[string]string
		own     map[string]string
		cred    domain.Credential
		want    string
	}{
		"nothing written":     {own: bearer, cred: theirs, want: "Authorization=Bearer t-kim"},
		"another's":           {map[string]string{"Authorization": "Bearer t-me", "Accept": "x/y"}, bearer, theirs, "Accept=x/y Authorization=Bearer t-kim"},
		"in small letters":    {map[string]string{"authorization": "Token t-me"}, map[string]string{"Authorization": "Token {{.token}}"}, theirs, "Authorization=Token t-kim"},
		"in another header":   {map[string]string{"X-Auth-Token": "t-me", "Accept": "x/y"}, map[string]string{"Authorization": "Bearer {{.token}}", "X-Auth-Token": "{{.token}}"}, theirs, "Accept=x/y Authorization=Bearer t-kim X-Auth-Token=t-kim"},
		"nobody says where":   {map[string]string{"Authorization": "Bearer t-me"}, nil, theirs, "Authorization=Bearer t-me"},
		"nobody's":            {map[string]string{"Authorization": "Bearer t-me"}, bearer, domain.Credential{}, "Authorization=Bearer t-me"},
		"it is in the cookie": {map[string]string{"Authorization": "Bearer t-me", "Accept": "x/y"}, bearer, domain.Credential{Secret: "s1", InCookie: true}, "Accept=x/y"},
		"and in a line of them": {map[string]string{"Cookie": "lang=ko; token=t-me"}, map[string]string{"Authorization": "Bearer {{.token}}", "Cookie": "lang=ko; token={{.token}}"},
			domain.Credential{Secret: "s1", InCookie: true}, "Cookie=lang=ko; token=s1"},
	} {
		req, err := Render(domain.APITemplate{Method: "GET", Path: "/", Headers: c.headers, OwnLogin: c.own}, "http://t", c.cred, nil)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for k, v := range req.Headers {
			got = append(got, k+"="+v)
		}
		slices.Sort(got)
		if strings.Join(got, " ") != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
		if len(c.headers) > 0 && c.headers["Accept"] == "" && len(c.headers) != 1 {
			t.Errorf("%s: the step itself changed: %v", name, c.headers)
		}
	}
}

// club knows its members by a cookie, which it hands out at the login for so many requests.
// It writes down who came as whom.
type club struct {
	mu    sync.Mutex
	turns int            // 0: for ever
	left  map[string]int // by session
	came  []string       // "kim GET /me"
	carts []string       // the requests that came with the cart that GET /a hands out
}

func (c *club) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	defer c.mu.Unlock()
	sid, _ := r.Cookie("sid")
	who := "nobody"
	if sid != nil && c.left[sid.Value] != 0 {
		c.left[sid.Value]--
		who, _, _ = strings.Cut(sid.Value, "-")
	}
	if len(r.CookiesNamed("sid")) > 1 {
		who += " and somebody else"
	}
	c.came = append(c.came, who+" "+r.Method+" "+r.URL.Path+" "+r.Header.Get("Authorization"))
	if _, err := r.Cookie("cart"); err == nil {
		c.carts = append(c.carts, r.URL.Path)
	}
	switch {
	case r.URL.Path == "/login":
		id := fmt.Sprintf("%s-%d", r.FormValue("user"), len(c.left))
		c.left[id] = c.turns
		if c.turns == 0 {
			c.left[id] = -1
		}
		// The session comes with the page that the login leads to, as in many a web shop.
		http.SetCookie(w, &http.Cookie{Name: "sid", Value: id, Path: "/", HttpOnly: true, Secure: true})
		http.Redirect(w, r, "/welcome", http.StatusSeeOther)
	case r.URL.Path == "/welcome":
		http.SetCookie(w, &http.Cookie{Name: "theme", Value: "dark", Path: "/"})
	case who == "nobody":
		w.WriteHeader(http.StatusUnauthorized)
	case r.URL.Path == "/a":
		http.SetCookie(w, &http.Cookie{Name: "cart", Value: "7", Path: "/"})
	}
}

func (c *club) saw(t *testing.T, want ...string) {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	var got []string
	for _, one := range c.came {
		got = append(got, strings.TrimSpace(one))
	}
	if !slices.Equal(got, want) {
		t.Errorf("the server saw\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
	c.came = nil
}

func (c *club) signIn(t *testing.T, r *Runner, user string) domain.Credential {
	t.Helper()
	steps := map[domain.ID]domain.APITemplate{"login": {Method: "POST", Path: "/login?user=" + user}}
	g := domain.ScenarioGraph{ID: "login", Nodes: []domain.Node{{ID: "login", APITemplateID: "login"}}}
	_, final, err := r.RunOnceCapture(context.Background(), g, steps, "login", 1, VirtualUser{ID: user}, 1)
	if err != nil {
		t.Fatal(err)
	}
	token, _, source := DetectCredentialSource(final.Body, final.SetCookie)
	return domain.Credential{Secret: token, Cookies: final.Cookies, InCookie: FromCookie(source)}
}

// journey goes from one step to the next.
func journey(steps ...domain.APITemplate) (domain.ScenarioGraph, map[domain.ID]domain.APITemplate) {
	g, all := domain.ScenarioGraph{ID: "journey"}, make(map[domain.ID]domain.APITemplate)
	for i, t := range steps {
		id := domain.ID(fmt.Sprintf("s%d", i+1))
		t.ID = id
		all[id] = t
		g.Nodes = append(g.Nodes, domain.Node{ID: id, APITemplateID: id})
		if i > 0 {
			g.Edges = append(g.Edges, domain.Edge{From: g.Nodes[i-1].ID, To: id, Weight: 1})
		}
	}
	return g, all
}

// TestAVisitGoesOnAsWhoeverSignedIn: what the login had the browser keep is there when the
// visit begins, for each their own, in place of what is written in the steps.
func TestAVisitGoesOnAsWhoeverSignedIn(t *testing.T) {
	c := &club{left: make(map[string]int)}
	srv := httptest.NewServer(c)
	t.Cleanup(srv.Close)
	copied := map[string]string{"Cookie": "sid=me-yesterday; lang=ko", "Authorization": "Bearer t-me"}
	g, steps := journey(
		domain.APITemplate{Method: "GET", Path: "/", Headers: copied, OwnLogin: map[string]string{"Authorization": "Bearer {{.token}}"}},
		domain.APITemplate{Method: "GET", Path: "/me", Headers: copied, OwnLogin: map[string]string{"Authorization": "Bearer {{.token}}"}})
	r := NewRunner(NewRESTAdapter(5*time.Second), srv.URL, steps)
	kim, lee := c.signIn(t, r, "kim"), c.signIn(t, r, "lee")
	c.saw(t, "nobody POST /login", "kim GET /welcome", "nobody POST /login", "lee GET /welcome")
	for _, cred := range []domain.Credential{kim, lee, kim} {
		if _, err := r.RunSession(context.Background(), g, "s1", 5, VirtualUser{ID: "u", Cred: cred}, 1, nil); err != nil {
			t.Fatal(err)
		}
	}
	c.saw(t, "kim GET /", "kim GET /me", "lee GET /", "lee GET /me", "kim GET /", "kim GET /me")

	// Many visits at once may begin with the same login, see domain.LoginShared.
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			_, _ = r.RunSession(context.Background(), g, "s1", 5, VirtualUser{ID: "u", Cred: kim}, 1, nil)
		})
	}
	wg.Wait()
	if n := len(c.came); n != 40 || slices.ContainsFunc(c.came, func(s string) bool { return !strings.HasPrefix(s, "kim ") }) {
		t.Errorf("%d requests: %v", n, c.came)
	}
}

// TestANewLoginAfterTheOldOneHasRunOut: its cookies take the place of the old ones, and
// nobody loses their cart over it.
func TestANewLoginAfterTheOldOneHasRunOut(t *testing.T) {
	c := &club{left: make(map[string]int), turns: 2} // one of them for the welcome page
	srv := httptest.NewServer(c)
	t.Cleanup(srv.Close)
	g, steps := journey(domain.APITemplate{Method: "GET", Path: "/a"}, domain.APITemplate{Method: "GET", Path: "/b"})
	r := NewRunner(NewRESTAdapter(5*time.Second), srv.URL, steps)
	holder := NewCredentialHolder(c.signIn(t, r, "kim"))
	user := VirtualUser{ID: "u", Holder: holder, Refresh: func(context.Context) error {
		holder.Set(c.signIn(t, r, "kim"))
		return nil
	}}
	res, err := r.RunSession(context.Background(), g, "s1", 5, user, 1, nil)
	if err != nil || len(res) != 2 || res[1].Resp.StatusCode != http.StatusOK {
		t.Fatalf("%+v (%v)", res, err)
	}
	c.saw(t, "nobody POST /login", "kim GET /welcome", "kim GET /a", "nobody GET /b",
		"nobody POST /login", "kim GET /welcome", "kim GET /b")
	if !slices.Equal(c.carts, []string{"/b", "/b"}) {
		t.Errorf("the cart went along to %v, want both requests after it was filled", c.carts)
	}
}

// TestSomebodyElseIsTurnedDown: that says nothing about the login of the visitor, which is
// good as long as the server takes it.
func TestSomebodyElseIsTurnedDown(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/login" {
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	t.Cleanup(srv.Close)
	for _, else_ := range []bool{true, false} {
		renewed := 0
		g, steps := journey(domain.APITemplate{Method: "POST", Path: "/login", SomebodyElse: else_})
		user := VirtualUser{ID: "u", Cred: domain.Credential{Secret: "t"}, Refresh: func(context.Context) error { renewed++; return nil }}
		if _, err := NewRunner(NewRESTAdapter(5*time.Second), srv.URL, steps).RunSession(context.Background(), g, "s1", 5, user, 1, nil); err != nil {
			t.Fatal(err)
		}
		if (renewed == 0) != else_ {
			t.Errorf("somebody else: %v, but the login was renewed %d times", else_, renewed)
		}
	}
}

// TestSigningInAsSomebodyElse: a step that signs everybody in as the same person is sent for
// the load it makes. It has nothing of the visitors, and they stay who they are.
func TestSigningInAsSomebodyElse(t *testing.T) {
	for name, else_ := range map[string]bool{"as the journey says": false, "stays the same": true} {
		c := &club{left: make(map[string]int)}
		srv := httptest.NewServer(c)
		t.Cleanup(srv.Close)
		g, steps := journey(
			domain.APITemplate{Method: "GET", Path: "/a"},
			domain.APITemplate{Method: "POST", Path: "/login?user=me", SomebodyElse: else_},
			domain.APITemplate{Method: "GET", Path: "/b"})
		r := NewRunner(NewRESTAdapter(5*time.Second), srv.URL, steps)
		kim := c.signIn(t, r, "kim")
		c.came = nil
		if _, err := r.RunSession(context.Background(), g, "s1", 5, VirtualUser{ID: "u", Cred: kim}, 1, nil); err != nil {
			t.Fatal(err)
		}
		asks, then := "kim", "me GET /b"
		if else_ {
			asks, then = "nobody", "kim GET /b"
		}
		t.Log(name)
		c.saw(t, "kim GET /a", asks+" POST /login", "me GET /welcome", then)
	}
}

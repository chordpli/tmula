package load

import (
	"strings"
	"testing"

	"github.com/chordpli/tmula/server/internal/domain"
)

// TestWhomARequestIsAbout: an account is safe to delete if nobody can have had its name
// before. A new nickname says nothing about the address next to it, and neither does a new
// device: whoever took them for names deleted people who had been there for years.
func TestWhomARequestIsAbout(t *testing.T) {
	for text, want := range map[string]called{
		// What somebody signs in with, whatever the field is called.
		`{"email":"{{.visitor}}@example.com","password":"pw"}`:                                                                newcomer,
		`{"contact":"{{.visitor}}@example.com"}`:                                                                              newcomer,
		`{"email":"{{uuid}}@example.com"}`:                                                                                    newcomer,
		`{"username":"{{.visitor}}","password":"pw"}`:                                                                         newcomer,
		`{"id":"{{.visitor}}","pw":"1234","name":"Load tester"}`:                                                              newcomer,
		`{"userId":"{{.visitor}}","phone":"01012345678","password":"pw"}`:                                                     newcomer,
		`{"email":"{{.visitor}}@example.com","phone":"01012345678"}`:                                                          newcomer,
		`{"email":"{{.visitor}}@example.com","username":"load-test"}`:                                                         newcomer,
		`{"email":"{{.visitor}}@example.com","planId":3,"accountType":"b"}`:                                                   newcomer,
		`{"email":"{{.visitor}}@example.com","recommenderEmail":"qa@corp.example","inviteToken":"abc"}`:                       newcomer,
		`{"provider":"kakao","providerId":"{{.visitor}}","nickname":"kim"}`:                                                   newcomer,
		`{"loginName":"{{.visitor}}","nickname":"tester"}`:                                                                    newcomer,
		`{"userId":"{{.visitor}}","username":"tester","password":"pw"}`:                                                       newcomer,
		`{"user":{"email":"{{.visitor}}@example.com","name":"Kim"}}`:                                                          newcomer,
		`{"user":{"id":"{{.visitor}}"}}`:                                                                                      newcomer,
		`{"data":{"id":"{{.visitor}}"}}`:                                                                                      newcomer,
		`{"data":{"attributes":{"login":"{{.visitor}}"}}}`:                                                                    newcomer,
		`user[email]={{.visitor}}%40example.com&user[name]=Kim`:                                                               newcomer,
		`<user><mail>{{.visitor}}@example.com</mail></user>`:                                                                  newcomer,
		`{"query":"mutation { join(mail: \"{{.visitor}}@a.example\") { id } }"}`:                                              newcomer,
		`{"query":"mutation($i: New!) { join(i: $i) { user { id } } }","variables":{"i":{"email":"{{.visitor}}@a.example"}}}`: newcomer,
		`{"아이디":"{{.visitor}}","비밀번호":"pw"}`:                                                                                  newcomer,
		// The plain name, the phone number and the city of somebody new are the same every time.
		`mb_id={{.visitor}}&mb_password=pw&mb_name=Kim&mb_nick=tester&mb_hp=010-1234-5678`:                                    newcomer,
		`{"mberId":"{{.visitor}}","password":"pw","mberNm":"Kim","moblphonNo":"01012345678","sexdstnCode":"M"}`:               newcomer,
		`{"user_id":"{{.visitor}}","user_pw":"pw","user_name":"Kim","user_phone":"01012345678","user_city":"Seoul"}`:          newcomer,
		`{"memberNo":"{{.visitor}}","memberName":"Kim","memberBirth":"19900101"}`:                                             newcomer,
		`{"username":"{{.visitor}}","enabled":true,"credentials":[{"type":"password","value":"pw","temporary":false}]}`:       newcomer,
		`{"customer":{"first_name":"Kim","email":"{{.visitor}}@a.example","phone":"+15142546011","addresses":[{"zip":"1"}]}}`: newcomer,
		`username={{.visitor}}&password1=pw&password2=pw&csrfmiddlewaretoken=abc`:                                             newcomer,
		`{"아이디":"{{.visitor}}","비밀번호":"pw","이름":"김","휴대폰":"01012345678"}`:                                                     newcomer,
		`{"userPhone":"{{.visitor}}","userCity":"Seoul"}`:                                                                     newcomer,
		// Nothing but a name.
		`{"name":"{{.visitor}}"}`:                                 newcomer,
		`{"userName":"{{.visitor}}"}`:                             newcomer,
		`{"firstName":"{{.visitor}}","lastName":"Tester"}`:        newcomer,
		`{"input":{"name":"{{.visitor}}"}}`:                       newcomer,
		`{"name":"{{.visitor}}","birth":"19900101","gender":"M"}`: newcomer,
		`user[name]={{.visitor}}&agree=1`:                         newcomer,
		// Next to a password anything may be the login, the likeliest first.
		`{"name":"{{.visitor}}","password":"pw"}`:                                        newcomer,
		`{"input":{"name":"{{.visitor}}","pw":"pw"}}`:                                    newcomer,
		`{"userName":"{{.visitor}}","name":"Kim","password":"pw","phone":"01012345678"}`: newcomer,
		`{"username":"{{.visitor}}","password":"pw","phone":"01012345678"}`:              newcomer,
		`{"mail":"{{.visitor}}@example.com","pin":"1234"}`:                               newcomer,
		`{"client":{"email":"{{.visitor}}@example.com"},"password":"pw"}`:                newcomer,
		`{"email":"{{.visitor}}@example.com","password":"pw","token":"abc"}`:             newcomer,
		`{"badge":"{{.visitor}}","pw":"1234"}`:                                           newcomer,
		`{"nickname":"{{.visitor}}","password":"pw"}`:                                    newcomer,

		// The same in every run, and with it whatever else is new.
		`{"email":"qa@corp.example","password":"pw","deviceId":"{{.visitor}}"}`: somebody,
		`{"email":"user{{.userIndex}}@corp.example","nickname":"{{.visitor}}"}`: somebody,
		`{"email":"kim@example.com","password":"pw-{{.visitor}}"}`:              somebody,
		`{"phone":"010{{.userIndex}}","nick":"{{.visitor}}"}`:                   somebody,
		`{"hp":"010-1234-5678","nick":"{{.visitor}}"}`:                          somebody,
		`{"phone":"01012345678","name":"{{.visitor}}"}`:                         somebody,
		`{"phone":"01012345678","userName":"{{.visitor}}"}`:                     somebody,
		`{"code":"000000","name":"{{.visitor}}"}`:                               somebody,
		`{"phone":"01012345678","code":"000000","userName":"{{.visitor}}"}`:     somebody,
		`{"provider":"kakao","providerId":"test","name":"{{.visitor}}"}`:        somebody,
		`{"userName":"kim","deviceId":"{{.visitor}}"}`:                          somebody,
		`{"userId":"kim","username":"{{.visitor}}","password":"pw"}`:            somebody,
		`{"userId":7,"nickname":"{{.visitor}}"}`:                                somebody,
		`{"username":"kim","nickName":"{{.visitor}}"}`:                          somebody,
		`{"name":"kim","password":"pw"}`:                                        somebody,
		`{"badge":"123","pw":"1234","device":"{{.visitor}}"}`:                   somebody,
		`{"userId":"kim","userName":"{{.visitor}}"}`:                            somebody,
		`mb_id=admin&mb_password=pw&mb_nick={{.visitor}}`:                       somebody,
		`{"userSeq":7,"nickname":"{{.visitor}}"}`:                               somebody,
		`{"userRef":7,"nickname":"{{.visitor}}"}`:                               somebody,
		`{"pin":"10{{.userIndex}}","device":"{{.visitor}}"}`:                    somebody,
		`{"pin":1000,"device":"{{.visitor}}"}`:                                  somebody,
		`{"provider":"kakao","accessToken":"abc","name":"{{.visitor}}"}`:        somebody,
		`{"account":{"id":7},"nickname":"{{.visitor}}"}`:                        somebody,
		`mail=kim%40example.com&nick={{.visitor}}`:                              somebody,

		// Nobody, or it isn't clear whom.
		``:                                               nobody,
		`{}`:                                             nobody,
		`{"nickname":"{{.visitor}}"}`:                    nobody,
		`{"userNickname":"{{.visitor}}"}`:                nobody,
		`{"holder":"{{.visitor}}"}`:                      nobody,
		`{"deviceId":"{{.visitor}}"}`:                    nobody,
		`{"device":{"id":"{{.visitor}}"}}`:               nobody,
		`{"room":{"id":"{{.visitor}}"}}`:                 nobody,
		`{"room":{"name":"{{.visitor}}"}}`:               nobody,
		`{"inviterEmail":"kim@example.com"}`:             nobody,
		`{"name":"Guest"}`:                               nobody,
		`{"kind":"guest","agree":true}`:                  nobody,
		`{"code":"{{.code}}","nickname":"{{.visitor}}"}`: nobody,
		`{"captchaToken":"x"}`:                           nobody,
		// A plain name may be on show only.
		`{"cardNo":"1234","name":"{{.visitor}}"}`:     nobody,
		`{"badge":"123","name":"{{.visitor}}"}`:       nobody,
		`{"cardNo":"1234","userName":"{{.visitor}}"}`: nobody,
		`{"code":"{{.code}}","name":"{{.visitor}}"}`:  nobody,
		// Which of the two counts is up to the server.
		`{"kakaoEmail":"kim@example.com","username":"{{.visitor}}","password":"pw"}`: nobody,
		`{"id":"{{.visitor}}","email":"test@example.com","password":"pw"}`:           nobody,
		`{"email":"kim@example.com","backupEmail":"{{.visitor}}@example.com"}`:       nobody,
		`{"nickname":"{{.visitor}}","room":7,"password":"pw"}`:                       nobody,
		`{"userId":7,"email":"{{.visitor}}@example.com","password":"pw"}`:            nobody,
		`{"phone":"01012345678","login":"{{.visitor}}"}`:                             nobody,
		`{"userNickname":"tester"}`:                                                  nobody,
		`{"userComment":"{{.visitor}}"}`:                                             nobody,

		// Without a password, what proves who somebody is goes before everything new.
		`{"provider":"kakao","providerId":"1001","email":"{{.visitor}}@example.com"}`:                         somebody,
		`{"socialType":"KAKAO","socialId":"test","email":"{{.visitor}}@a.example","nickname":"{{.visitor}}"}`: somebody,
		`{"kakaoEmail":"kim@example.com","name":"{{.visitor}}"}`:                                              somebody,
		`{"kakaoId":1001,"email":"{{.visitor}}@example.com","nickname":"tester"}`:                             somebody,
		`{"kakao":{"id":1001},"email":"{{.visitor}}@example.com"}`:                                            somebody,
		`{"provider":"google","id":"1001","email":"{{.visitor}}@example.com"}`:                                somebody,
		`{"provider":"kakao","providerId":"1001","userId":"{{.visitor}}"}`:                                    somebody,
		`{"provider":"kakao","accessToken":"test","email":"{{.visitor}}@example.com"}`:                        somebody,
		`{"idToken":"test","email":"{{.visitor}}@example.com","name":"{{.visitor}}"}`:                         somebody,
		`{"phone":"01012345678","code":"000000","email":"{{.visitor}}@example.com"}`:                          somebody,
		`{"phoneNumber":"01012345678","authNo":"0000","userId":"{{.visitor}}"}`:                               somebody,
		`{"phone":"01012345678","verificationCode":"000000","login":"{{.visitor}}"}`:                          somebody,
		`{"provider":"kakao","code":"test-code","name":"{{.visitor}}"}`:                                       somebody,
		`{"provider":"kakao","code":"test-code","userName":"{{.visitor}}"}`:                                   somebody,
		`{"ci":"AbCdEf==","name":"Kim","email":"{{.visitor}}@example.com"}`:                                   somebody,
		`{"id":"{{.visitor}}","email":"test@example.com"}`:                                                    somebody,
		`{"email":"qa@corp.example","username":"{{.visitor}}"}`:                                               somebody,
		`{"userId":7,"email":"{{.visitor}}@example.com"}`:                                                     somebody,
		`{"socialUid":"1001","email":"{{.visitor}}@example.com"}`:                                             somebody,
		`{"kakaoAccount":"1001","email":"{{.visitor}}@example.com"}`:                                          somebody,
		`{"openid":"o6_bmjrPTlm6","email":"{{.visitor}}@example.com"}`:                                        somebody,
		`{"sub":"1001","email":"{{.visitor}}@example.com","name":"Kim"}`:                                      somebody,
		`{"user_openid":"o6_bmjrPTlm6","email":"{{.visitor}}@example.com"}`:                                   somebody,
		`{"deviceId":"qa-device"}`:                                somebody,
		`{"deviceId":"qa-device","name":"{{.visitor}}"}`:          somebody,
		`{"device":{"id":"qa-device"},"nickname":"{{.visitor}}"}`: somebody,
		`{"pushToken":"abc","name":"{{.visitor}}"}`:               somebody,
		// Unless that is new as well, or has nothing to do with it.
		`{"provider":"kakao","providerId":"{{.visitor}}","email":"{{.visitor}}@example.com"}`:      newcomer,
		`{"provider":"kakao","email":"{{.visitor}}@example.com"}`:                                  newcomer,
		`{"socialType":"NV","email":"{{.visitor}}@example.com"}`:                                   newcomer,
		`{"provider":"kakao","providerId":"{{uuid}}","name":"Kim"}`:                                newcomer,
		`{"email":"{{.visitor}}@example.com","code":"000000"}`:                                     newcomer,
		`{"email":"{{.visitor}}@example.com","code":"000000","password":"pw"}`:                     newcomer,
		`{"email":"{{.visitor}}@example.com","phone":"01012345678","name":"Kim"}`:                  newcomer,
		`{"email":"{{.visitor}}@example.com","turnstileToken":"XXXX.DUMMY"}`:                       newcomer,
		`{"deviceId":"{{uuid}}","name":"{{.visitor}}"}`:                                            newcomer,
		`{"deviceType":"ios","email":"{{.visitor}}@example.com"}`:                                  newcomer,
		`{"deviceModel":"iPhone","name":"{{.visitor}}"}`:                                           newcomer,
		`{"device":{"model":"iPhone"},"name":"{{.visitor}}"}`:                                      newcomer,
		`{"phone":"01012345678","code":"000000","email":"{{.visitor}}@a.example","password":"pw"}`: newcomer,
		`{"id":0,"username":"{{.visitor}}","password":"pw","phone":"12345","userStatus":0}`:        newcomer,
		`{"id":0,"email":"{{.visitor}}@example.com"}`:                                              newcomer,

		// Every service calls such an id something else, and so does every server the code that went
		// to a phone. What the code is says nothing: a test server takes any.
		`{"platform":"KAKAO","platformId":"1001","email":"{{.visitor}}@example.com"}`:       somebody,
		`{"authType":"KAKAO","authId":"1001","email":"{{.visitor}}@example.com"}`:           somebody,
		`{"loginType":"KAKAO","uniqueId":"1001","email":"{{.visitor}}@example.com"}`:        somebody,
		`{"githubId":1001,"email":"{{.visitor}}@example.com","name":"Kim"}`:                 somebody,
		`{"lineUserId":"U1001","email":"{{.visitor}}@example.com","displayName":"Kim"}`:     somebody,
		`{"steamId":"7656","username":"{{.visitor}}"}`:                                      somebody,
		`{"external_user_id":"1001","email":"{{.visitor}}@example.com"}`:                    somebody,
		`{"kakaoCode":"test","email":"{{.visitor}}@example.com"}`:                           somebody,
		`{"provider":"kakao","code":"test","email":"{{.visitor}}@example.com"}`:             somebody,
		`{"phone":"01012345678","confirmCode":"000000","email":"{{.visitor}}@example.com"}`: somebody,
		`{"phone":"01012345678","pinCode":"0000","email":"{{.visitor}}@example.com"}`:       somebody,
		`{"smsPhone":"01012345678","smsCode":"0000","email":"{{.visitor}}@example.com"}`:    somebody,
		`{"certPhone":"4155550123","certNo":"0000","email":"{{.visitor}}@example.com"}`:     somebody,
		`{"phone":"01012345678","code":"{{.code}}","email":"{{.visitor}}@example.com"}`:     somebody,
		`{"phone":"01012345678","code":"{{.visitor}}","email":"{{.visitor}}@example.com"}`:  somebody,
		`{"phone":"01012345678","otp":"{{.otp}}","name":"{{.visitor}}"}`:                    somebody,
		`{"deviceUuid":"qa-device","name":"{{.visitor}}"}`:                                  somebody,
		`{"device_serial":"qa-device","name":"{{.visitor}}"}`:                               somebody,
		// Nobody knows what that is an id of, and it is the same in every run.
		`{"deviceId":"qa-device","email":"{{.visitor}}@example.com"}`:                      nobody,
		`{"deviceId":"qa-device","username":"{{.visitor}}"}`:                               nobody,
		`{"uuid":"qa-device","email":"{{.visitor}}@example.com"}`:                          nobody,
		`{"badgeKey":"1001","email":"{{.visitor}}@example.com"}`:                           nobody,
		`{"memberRef":"1001","email":"{{.visitor}}@example.com"}`:                          nobody,
		`{"provider":"github","profile":{"id":"1001","email":"{{.visitor}}@example.com"}}`: nobody,
		`{"authorizationCode":"test","email":"{{.visitor}}@example.com"}`:                  nobody,
		// Unless there is a password, or it is an id of something else, or says how they sign in.
		`{"badgeKey":"1001","email":"{{.visitor}}@example.com","password":"pw"}`:              newcomer,
		`{"deviceId":"qa-device","email":"{{.visitor}}@example.com","password":"pw"}`:         newcomer,
		`{"badgeKey":"{{uuid}}","email":"{{.visitor}}@example.com"}`:                          newcomer,
		`{"tenantId":"acme","storeNo":12,"email":"{{.visitor}}@example.com"}`:                 newcomer,
		`{"promoCode":"SUMMER","email":"{{.visitor}}@example.com"}`:                           newcomer,
		`{"joinPathCode":"A","email":"{{.visitor}}@example.com"}`:                             newcomer,
		`{"categoryId":3,"addressNo":"12","email":"{{.visitor}}@example.com"}`:                newcomer,
		`{"socialCode":"KAKAO","socialId":"{{.visitor}}","email":"{{.visitor}}@example.com"}`: newcomer,
		`{"provider":"local","code":"000000","email":"{{.visitor}}@example.com"}`:             newcomer,
		// A code to the new address says nothing about the phone, and a new phone is as good.
		`{"email":"{{.visitor}}@example.com","emailCode":"000000","phone":"01012345678"}`:               newcomer,
		`{"email":"{{.visitor}}@example.com","emailOtp":"000000","phone":"01012345678"}`:                newcomer,
		`{"email":"{{.visitor}}@example.com","emailAuthNo":"000000","phone":"01012345678"}`:             newcomer,
		`{"email":"{{.visitor}}@example.com","email_verification_code":"000000","phone":"01012345678"}`: newcomer,
		`{"phone":"010{{.visitor}}","code":"000000"}`:                                                   newcomer,
		`{"phone":"010{{.visitor}}","code":"000000","name":"Tester"}`:                                   newcomer,

		// Whoever an earlier answer was about.
		`{"requestId":"{{.request}}","code":"000000","name":"{{.visitor}}"}`:              answered,
		`{"requestId":"{{.request}}","code":"000000","email":"{{.visitor}}@example.com"}`: answered,
		`{"email":"{{.address}}"}`:                                       answered,
		`{"email":"{{.address}}","password":"pw","name":"{{.visitor}}"}`: answered,
	} {
		if got := about(domain.APITemplate{Path: "/users", PayloadTemplate: text}); got != want {
			t.Errorf("%s: %d, want %d", text, got, want)
		}
	}
	for path, want := range map[string]called{
		"/users/{{.visitor}}":                            newcomer,
		"/users/by-mail/{{.visitor}}@example.com":        newcomer,
		"/register?email={{.visitor}}%40a.example":       newcomer,
		"/users/7/sessions":                              somebody,
		"/users/7{{.userIndex}}/names?nick={{.visitor}}": somebody,
		"/login?user=kim":                                somebody,
		"/v1/users/signup":                               nobody,
		"/users/new?page=1":                              nobody,
		"/devices/{{.visitor}}":                          nobody,
		"/users/{{.id}}":                                 answered,
		"/member/v1/join":                                nobody,
		"/member/v1/join?mberId={{.visitor}}":            newcomer,
		"/users/7/email?to={{.visitor}}@example.com":     somebody,
	} {
		if got := about(domain.APITemplate{Path: path}); got != want {
			t.Errorf("%s: %d, want %d", path, got, want)
		}
	}
	for _, c := range []struct {
		header, value, body string
		want                called
	}{
		{"X-User-Id", "7", `{"nickname":"{{.visitor}}"}`, somebody},
		{"X-User-Id", "{{.userIndex}}", ``, somebody},
		{"X-User-Id", "{{.visitor}}", ``, newcomer},
		// Is that who asks, or whom it is about?
		{"X-User-Id", "7", `{"email":"{{.visitor}}@example.com"}`, nobody},
		{"X-User-Id", "7", `{"username":"{{.visitor}}"}`, nobody},
		{"X-User-Id", "7", `{"username":"{{.visitor}}","password":"pw"}`, newcomer},
		{"X-Auth-User-Id", "7", `{"nickname":"{{.visitor}}"}`, somebody},
		{"X-Forwarded-User", "kim", `{"nickname":"{{.visitor}}"}`, somebody},
		{"X-Forwarded-For", "10.0.0.7", `{"nickname":"{{.visitor}}"}`, nobody},
		{"Authorization", "Basic a2ltOnB3", ``, somebody},
		{"Authorization", `Basic {{basicAuth .visitor "pw"}}`, ``, newcomer},
		{"Authorization", "Bearer abc", `{"nickname":"{{.visitor}}"}`, nobody},
		{"Authorization", "Bearer {{.token}}", `{"name":"{{.visitor}}"}`, nobody},
		{"Authorization", "Bearer {{.token}}", `{"email":"{{.visitor}}@example.com"}`, newcomer},
		{"X-Trace-Id", "{{.visitor}}", ``, nobody},
		{"Authorization", "Bearer abc", `{"email":"{{.visitor}}@example.com"}`, newcomer}, // the admin makes accounts
		{"Authorization", "Bearer abc", `{"provider":"kakao","email":"{{.visitor}}@example.com"}`, somebody},
		{"Authorization", "Bearer abc", `{"socialType":"KAKAO","email":"{{.visitor}}@example.com"}`, somebody},
		{"Authorization", "Bearer abc", `{"name":"{{.visitor}}"}`, nobody},
		{"Cookie", "sid=abc", `{"name":"{{.visitor}}"}`, nobody},
		{"X-Device-Id", "qa-device", `{"name":"{{.visitor}}"}`, somebody},
		{"X-Device-Id", "qa-device", `{"email":"{{.visitor}}@example.com"}`, nobody},
		{"X-Device-UUID", "qa-device", `{"name":"{{.visitor}}"}`, somebody},
		{"Accept", "application/json", `{"name":"{{.visitor}}"}`, newcomer},
		{"User-Agent", "kim", ``, nobody},
	} {
		if got := about(domain.APITemplate{Path: "/", PayloadTemplate: c.body, Headers: map[string]string{c.header: c.value}}); got != c.want {
			t.Errorf("%s: %s with %q: %d, want %d", c.header, c.value, c.body, got, c.want)
		}
	}
}

func TestCalledBy(t *testing.T) {
	for path, want := range map[string]string{
		"/users/{{.who}}?reason={{.why}}":  "who",
		"/users/7?reason={{.why}}":         "", // it is called 7
		"/things/{{.thing}}/users/{{.id}}": "id",
	} {
		called := ""
		for _, name := range []string{"who", "why", "thing", "id"} {
			if CalledBy(domain.APITemplate{Method: "DELETE", Path: path}, name) {
				called += name
			}
		}
		if called != want {
			t.Errorf("%s calls somebody by %q, want %q", path, called, want)
		}
	}
}

func TestWrittenOut(t *testing.T) {
	for request, want := range map[string]string{
		"/users/7":                                       "7",
		"/v2/accounts/a-4711/close":                      "a-4711",
		"/users/by-mail/kim%40example.com":               "kim@example.com",
		"/leave?userId=kim":                              "kim",
		`/leave {"email":"kim@example.com"}`:             "kim@example.com",
		`/leave {"phone":"01012345678"}`:                 "01012345678",
		`/leave id=kim&password=pw-1`:                    "kim",
		`/users/delete {"idx":7}`:                        "7",
		`/users/delete {"seqs":["7"]}`:                   "7",
		`/users/delete {"user":{"idx":7}}`:               "7",
		`/users/delete {"data":{"seq":7}}`:               "7",
		`/users/delete {"list":[{"idx":7}]}`:             "7",
		`/users/delete {"items":[{"idx":7}]}`:            "7",
		`/users/delete {"item":{"idx":7}}`:               "7",
		`/users/delete {"target":{"seq":7}}`:             "7",
		`/users/delete {"where":{"id":7}}`:               "7",
		`/users/delete {"filter":{"id":7}}`:              "7",
		`/users/delete {"param":{"no":7}}`:               "7",
		`/users/delete {"req":{"idx":7}}`:                "7",
		`/users/delete {"dto":{"idx":7}}`:                "7",
		`/users/delete {"memberSearch":{"idx":7}}`:       "7",
		`/users/delete {"whatever":{"idx":7}}`:           "7",
		`/users/delete {"answers":[{"id":7}]}`:           "",
		`/users/delete {"coupons":[{"id":7}]}`:           "",
		`/users/delete {"items":[{"id":7}]}`:             "7",
		`/users/delete {"class":{"id":7}}`:               "",
		`/users/delete {"reason":{"id":7}}`:              "",
		`/users/delete {"coupon":{"id":7}}`:              "",
		"/users/idx/7":                                   "7",
		"/member/deleteProc.do?no=7":                     "7",
		"/me":                                            "",
		"/v2/me":                                         "",
		"/tenants/12/me":                                 "",
		"/users/{{.subject}}":                            "",
		"/users/{{uuid}}":                                "",
		"/leave?userId=":                                 "",
		"/leave?userId=0":                                "",
		"/leave?key=7&reasonNo=7&step=7":                 "",
		`/leave {"query":"mutation { leave(step: 7) }"}`: "",
		`/leave {"password":"pw-1","why":"no use 4 it","agree":true,"type":"member"}`: "",
	} {
		path, body, _ := strings.Cut(request, " ")
		if got := WrittenOut(domain.APITemplate{Path: path, PayloadTemplate: body, Headers: map[string]string{"X-User-Id": "7"}}); got != want {
			t.Errorf("%s: %q, want %q", request, got, want)
		}
	}
}

// TestNumbered: a name that only counts comes out the same in the next run.
func TestNumbered(t *testing.T) {
	const number = "{{.userIndex}}"
	for text, want := range map[string]string{
		`{"mail":"user{{.userIndex}}@example.com"}`:                                     "user{{.userIndex}}@example.com",
		`{"phone":"010{{.userIndex}}","nick":"{{.visitor}}"}`:                           "010{{.userIndex}}",
		`{"n":{{.userIndex}},"nick":"{{.visitor}}"}`:                                    number,
		`{"phone":"010{{ printf "%08s" .userIndex }}","mail":"{{.visitor}}@a.example"}`: "010{{.userIndex}}",
		`mail=user{{.userIndex}}%40example.com&nick={{.visitor}}`:                       "user{{.userIndex}}@example.com",
		`<mail>user{{.userIndex}}</mail><nick>{{.visitor}}</nick>`:                      "user{{.userIndex}}",
		`{"query":"{ join(mail: \"u{{.userIndex}}\", as: \"{{.visitor}}\") }"}`:         "u{{.userIndex}}",
		`{"mail":"user{{.userIndex}}","password":"{{.visitor}}"}`:                       "user{{.userIndex}}",
		`{"pin":"10{{.userIndex}}","device":"{{.visitor}}"}`:                            "10{{.userIndex}}",
		`{"password":"pw{{.userIndex}}"}`:                                               "pw{{.userIndex}}",
		`{"user":"{{.team}}-{{.userIndex}}"}`:                                           "…-{{.userIndex}}",

		`{"name":"{{.visitor}}-{{ .userIndex }}"}`:                                                "",
		`{"name":"{{ printf "%s-%s" .userIndex .visitor }}"}`:                                     "",
		`{"name":"Load tester {{.userIndex}} ({{.visitor}})"}`:                                    "",
		`{"mail":"{{.visitor}}@example.com","userPw":"pw{{.userIndex}}"}`:                         "",
		`mail={{.visitor}}&password=pw-{{.userIndex}}&pin={{.userIndex}}`:                         "",
		`{"pin":{{.userIndex}},"mail":"{{.visitor}}"}`:                                            "",
		`{"code":"{{.code}}","password":"pw-{{.userIndex}}"}`:                                     "",
		`{"code":"{{.code}}","badge":"{{.userIndex}}"}`:                                           number,
		`{"mail":"{{.visitor}}@example.com","name":"Tester {{.userIndex}}","age":{{.userIndex}}}`: "",
		`{"mail":"kim@example.com"}`:                                                              "",
		"":                                                                                        "",
	} {
		if got := Numbered(domain.APITemplate{PayloadTemplate: text}); got != want {
			t.Errorf("%s: %q, want %q", text, got, want)
		}
	}
	if got := Numbered(domain.APITemplate{Path: "/users/7{{.userIndex}}/names/{{.visitor}}?n=1"}); got != "7{{.userIndex}}" {
		t.Errorf("a path: %q", got)
	}
	const address = `{"mail":"{{.visitor}}@example.com"}`
	for _, c := range []struct{ header, body, want string }{
		{"X-User-Id", "", number},
		{"X-User-Id", address, number},
		{"X-Badge", `{"nickname":"{{.visitor}}"}`, number},
		{"X-Badge", address, ""},
		{"X-Badge", `{"account":"{{.subject}}"}`, ""},
		{"X-Forwarded-For", "", ""},
	} {
		if got := Numbered(domain.APITemplate{Path: "/", PayloadTemplate: c.body, Headers: map[string]string{c.header: number}}); got != c.want {
			t.Errorf("%s with %q: %q, want %q", c.header, c.body, got, c.want)
		}
	}
}

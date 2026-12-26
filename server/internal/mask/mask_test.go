package mask

import (
	"strings"
	"testing"
)

func TestSensitive(t *testing.T) {
	for _, name := range strings.Fields(`password passphrase userToken Authorization email phoneNumber jwt sessionId private_key
		signature cookie user_pin cardNumber card ssn otp_code accountIban PIN pw userPw pwd pass passcode code auth.code sig sid
		X-Auth cvc SAMLResponse userpw loginpwd MEMBERPW 비밀번호 새비밀번호`) {
		if !Sensitive(name) {
			t.Errorf("%q should be hidden", name)
		}
	}
	for _, name := range strings.Fields(`name quantity status id shipping_address shoppingCart discard_changes spinner mapping
		monkey standard author country_code promoCode error_code zipcode design passenger compass 이름`) {
		if Sensitive(name) {
			t.Errorf("%q should not be hidden", name)
		}
	}
}

// TestIsPassword: a password says nothing about who somebody is, and an address does.
func TestIsPassword(t *testing.T) {
	for _, name := range strings.Fields(`password Password userPw pw pwd new_password password2 passwd pass passcode pinCode PIN
		client_secret userpw loginpwd mbpw 비밀번호 새비밀번호`) {
		if !IsPassword(name) {
			t.Errorf("%q holds a password", name)
		}
	}
	for _, name := range strings.Fields(`email phone name token id passport shipping deviceId 이름`) {
		if IsPassword(name) {
			t.Errorf("%q holds no password", name)
		}
	}
}

func TestAddress(t *testing.T) {
	long := strings.Repeat("gH3kL5", 8)
	for target, want := range map[string]string{
		"/items/57?page=2&sort=price":                              "/items/57?page=2&sort=price",
		"/items/2024-01-05/12345678":                               "/items/2024-01-05/12345678",
		"/items/9f86d081-884c-7d65-9a2f-eaa0c55ad015":              "/items/9f86d081-884c-7d65-9a2f-eaa0c55ad015",
		"/posts/how-to-build-a-house-in-10-easy-steps-for-you-all": "/posts/how-to-build-a-house-in-10-easy-steps-for-you-all",

		"/users/kim31@corp.example/orders":           "/users/{email}/orders",
		"/users/kim31%40corp.example/orders":         "/users/{email}/orders",
		"/users/010-1234-5678":                       "/users/{phone}",
		"/search?q=name2+010-1234-1002&page=1":       "/search?q=***&page=1",
		"/search?q=%2B82+10-1234-1002":               "/search?q=***",
		"/search?q=kim%40corp.example":               "/search?q=***",
		"/cb?pass=x&code=1&pw=2&sig=3&token=4&ok=5":  "/cb?pass=***&code=***&pw=***&sig=***&token=***&ok=5",
		"/reset-password/Zx81-reset-5c9e4f2a7b1d":    "/reset-password/{token}",
		"/share/" + long + "?x=" + long:              "/share/{token}?x=***",
		"/magic/eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiI0M7": "/magic/{token}",
		"/sso?ticket=ST-1-aB3;page=2;code=7":         "/sso?ticket=***;page=2;code=***",
		"/seats?ticket=57&ticketId=9":                "/seats?ticket=57&ticketId=9",
		"/cart;jsessionid=8F3A;v=2/pay":              "/cart;jsessionid=***;v=2/pay",
		"/unsubscribe?kim%40corp.example&all":        "/unsubscribe?***&all",
		"/unsubscribe?kim@corp.example=":             "/unsubscribe?***",
		"/open?" + long + "=&lang=ko":                "/open?***&lang=ko",
		"/open;v=2;" + long + "=/x?token&code=":      "/{token}/x?token&code=",

		// People read it, so words are words, whatever language they are in.
		"/%EA%B2%B0%EC%A0%9C":               "/결제",
		"/%ea%b2%b0%ec%a0%9c/1?q=%EC%9A%B0": "/결제/1?q=우",
		"/caf%C3%A9/%E0%A4%B9%E0%A4%BF":     "/café/हि",
		"/rain%20jacket":                    "/rain jacket",
		// What would mean something else stays as it was sent.
		"/a%2Fb/50%25?x=1%262&y=%EA%B2&z=%0A": "/a%2Fb/50%25?x=1%262&y=%EA%B2&z=%0A",
	} {
		if got := Address(target); got != want {
			t.Errorf("Address(%q) = %q, want %q", target, got, want)
		}
	}
}

func TestPeople(t *testing.T) {
	for text, want := range map[string]string{
		"no user kim.min@example.co.kr here":     "no user {email} here",
		"GET /users/kim%40example.com/orders":    "GET /users/{email}/orders",
		"call +1 (555) 123-4567 or 555-123-4567": "call {phone} or {phone}",
		"01012345678, 02-123-4567":               "{phone}, {phone}",
		"order 20240105-1234 of 3 items at 5":    "order 20240105-1234 of 3 items at 5",
	} {
		if got := People(text); got != want {
			t.Errorf("People(%q) = %q, want %q", text, got, want)
		}
	}
	for text, want := range map[string]bool{
		"kim.min@example.co.kr": true, "kim%40example.com": true, "555-123-4567": true,
		"kim@example.com 1": false, "": false, "J1pw!x9Qz": false,
		strings.Repeat("x", 300) + "@example.com": false,
	} {
		if got := IsPerson(text); got != want {
			t.Errorf("IsPerson(%q) = %v", text, got)
		}
	}
}

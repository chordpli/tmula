package load

import (
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"slices"
	"strings"

	"github.com/chordpli/tmula/server/internal/domain"
)

// cookies is what one visitor's browser remembers during a visit. Without it a
// site that keeps the cart in a session would see every request as somebody new,
// and the checkout would fail for a reason no real visitor ever meets.
type cookies struct{ *cookiejar.Jar }

// newCookies is a jar that has what a login brought, if there was one.
func newCookies(login []domain.SetCookies) cookies {
	// New only fails for options we do not pass.
	jar, _ := cookiejar.New(nil)
	c := cookies{jar}
	c.add(login)
	return c
}

// add keeps what a login brought. Whatever has the same name makes way for it, and the rest
// stays, such as a cart that was filled before.
func (c cookies) add(login []domain.SetCookies) {
	for _, answer := range login {
		c.SetCookies(answer.From, answer.Set)
	}
}

// SetCookies keeps what a response sets. Browsers trust http://localhost with a
// Secure cookie, and a site in production mode on a laptop relies on it; the
// standard jar does not.
func (c cookies) SetCookies(u *url.URL, set []*http.Cookie) {
	if u.Scheme == "http" && isLoopback(u.Hostname()) {
		set = slices.Clone(set)
		for i, ck := range set { // several visits may begin with the same ones
			trusted := *ck
			trusted.Secure = false
			set[i] = &trusted
		}
	}
	c.Jar.SetCookies(u, set)
}

// loginCookies is the jar of a login. It also knows what it was given, so that the visit
// can go on with it.
type loginCookies struct {
	cookies
	given []domain.SetCookies
}

func newLoginCookies(before []domain.SetCookies) *loginCookies {
	return &loginCookies{newCookies(before), slices.Clone(before)}
}

func (c *loginCookies) SetCookies(u *url.URL, set []*http.Cookie) {
	c.given = append(c.given, domain.SetCookies{From: u, Set: set})
	c.cookies.SetCookies(u, set)
}

// Own is what a login has brought that is the visitor's alone. login are its requests. If a
// session is written in one of them, it was copied along with the request and is the same for
// everybody. A server that sends it back, or no other one, goes on with it, and old is its name
// then.
func (s ResponseSnapshot) Own(login ...domain.APITemplate) (own ResponseSnapshot, old string) {
	var copied []*http.Cookie
	for _, t := range login {
		for _, ck := range writtenIn(t.Headers) {
			if SaysWho(ck.Name) && ck.Value != "" && !strings.Contains(ck.Value, "{{") {
				copied = append(copied, ck)
			}
		}
	}
	if len(copied) == 0 {
		return s, ""
	}
	isCopied := func(ck *http.Cookie) bool {
		return slices.ContainsFunc(copied, func(c *http.Cookie) bool { return c.Name == ck.Name && c.Value == ck.Value })
	}
	own, own.Cookies = s, nil
	own.SetCookie = slices.DeleteFunc(slices.Clone(s.SetCookie), func(raw string) bool { return isCopied(parseCookie(raw)) })
	for _, answer := range s.Cookies {
		if answer.Set = slices.DeleteFunc(slices.Clone(answer.Set), isCopied); len(answer.Set) > 0 {
			own.Cookies = append(own.Cookies, answer)
		}
	}
	for _, ck := range copied {
		if !domain.HasCookie(own.Cookies, ck.Name) {
			return own, ck.Name
		}
	}
	return own, ""
}

// writtenIn lists the cookies that are written in the headers of a request, also those that
// are filled in later.
func writtenIn(headers map[string]string) (out []*http.Cookie) {
	for name, line := range headers {
		if !strings.EqualFold(name, "Cookie") {
			continue
		}
		for _, pair := range strings.Split(line, ";") {
			name, value, _ := strings.Cut(pair, "=")
			out = append(out, &http.Cookie{Name: strings.TrimSpace(name), Value: strings.Trim(value, `" `)})
		}
	}
	return out
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// dropReplaced removes the cookies written in the request that the server has set
// anew for this visitor, such as the session of their login. The client adds the
// visitor's own.
func dropReplaced(jar http.CookieJar, req *http.Request) {
	line, set := req.Header.Get("Cookie"), jar.Cookies(req.URL)
	if line == "" || len(set) == 0 {
		return
	}
	written, err := http.ParseCookie(line)
	if err != nil {
		return // not a list of cookies as we know it: the target gets it as written
	}
	req.Header.Del("Cookie")
	for _, ck := range written {
		if !slices.ContainsFunc(set, func(s *http.Cookie) bool { return s.Name == ck.Name }) {
			req.AddCookie(ck)
		}
	}
}

package api

import (
	"fmt"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/chordpli/tmula/server/internal/domain"
)

// WithAllowedHosts names the hosts the console is opened under when that is neither
// localhost nor an IP address, for example tmula.example.com behind a proxy.
func WithAllowedHosts(hosts []string) Option {
	return func(s *Server) {
		for _, h := range hosts {
			s.allowedHosts = append(s.allowedHosts, strings.ToLower(strings.TrimSpace(h)))
		}
	}
}

// guardBrowser keeps other web sites from driving the engine through the user's
// browser. The engine has no login, because it is meant to listen on the user's own
// machine — but every page the user has open can send requests there too, and could
// start a load test against anything the engine reaches. Two checks close that:
//
//   - A request that changes something must come from the console itself. Browsers
//     say where it comes from (Origin on every POST, Sec-Fetch-Site in addition).
//   - The host name must be ours. A page of evil.example whose name is pointed at
//     127.0.0.1 looks like the console in every other respect (DNS rebinding).
//
// Command-line clients send neither header and talk to an address, so they notice
// nothing.
func (s *Server) guardBrowser(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin, site := r.Header.Get("Origin"), r.Header.Get("Sec-Fetch-Site")
		if !s.ours(r.Host) {
			name := hostname(r.Host)
			writeErr(w, http.StatusForbidden, domain.Tell(
				fmt.Sprintf("tmula does not answer to the name %q. Open it as localhost or by its IP address, or start it with --allow-host %s", name, name),
				fmt.Sprintf("tmula는 %q 이름으로는 열리지 않아요. localhost나 IP 주소로 열거나, --allow-host %s를 붙여 다시 켜세요", name, name)))
			return
		}
		reads := r.Method == http.MethodGet || r.Method == http.MethodHead
		if !reads && (elsewhere(site) || (origin != "" && !s.sameOrigin(origin, r.Host))) {
			writeErr(w, http.StatusForbidden, domain.Tell(
				fmt.Sprintf("this request comes from another web site (%s), not from tmula", origin),
				fmt.Sprintf("tmula가 아니라 다른 웹사이트(%s)에서 온 요청이에요", origin)))
			return
		}
		next.ServeHTTP(w, r)
	})
}

// elsewhere reads Sec-Fetch-Site. "none" is the user typing the address.
func elsewhere(site string) bool {
	return site != "" && site != "same-origin" && site != "none"
}

func (s *Server) sameOrigin(origin, host string) bool {
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" { // "null" comes from a sandboxed frame or a file
		return false
	}
	// Behind a proxy the browser knows the engine by a name, and the proxy by its
	// address.
	return strings.EqualFold(u.Host, host) || slices.Contains(s.allowedHosts, strings.ToLower(u.Hostname()))
}

// ours reports whether a request may be meant for this engine by the name it asks for. A
// web site can point its own name at this machine, but not one without a dot: those only
// exist inside a network, like the service names of Docker Compose.
func (s *Server) ours(host string) bool {
	name := hostname(host)
	return !strings.Contains(name, ".") || strings.HasSuffix(name, ".localhost") || net.ParseIP(name) != nil ||
		slices.Contains(s.allowedHosts, name)
}

func hostname(host string) string {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return strings.ToLower(strings.Trim(host, "[]"))
}

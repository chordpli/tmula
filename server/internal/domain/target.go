package domain

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// ParseTarget reads the address of a system under test the way people type it:
// "localhost:3000" is as good as "http://localhost:3000/", and so is "3000".
func ParseTarget(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	full := raw
	if port := strings.TrimPrefix(raw, ":"); isPort(port) {
		full = "localhost:" + port
	}
	if raw != "" && !strings.Contains(raw, "://") {
		full = "http://" + full
	}
	u, err := url.Parse(full)
	if err != nil {
		return nil, err
	}
	number := strings.Trim(u.Host, "0123456789") == "" // it would be an IP address written in an odd way
	if u.Hostname() == "" || number || u.Port() != "" && !isPort(u.Port()) || u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("%q is not an address like http://localhost:3000", raw)
	}
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawQuery, u.Fragment = "", ""
	return u, nil
}

func isPort(s string) bool {
	n, err := strconv.ParseUint(s, 10, 16)
	return err == nil && n > 0
}

// WithoutLogin returns an address the way it may be shown and stored: without the
// user:password@ that the requests are sent with.
func WithoutLogin(address string) string {
	u, err := url.Parse(address)
	if err != nil || u.User == nil {
		return address
	}
	u.User = nil
	return u.String()
}

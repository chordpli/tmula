package domain

import (
	"regexp"
	"strings"
)

var formBody = regexp.MustCompile(`^[\w.%+\-\[\]]+=[^\n]*$`)

// ContentType is what kind of body a request has: what its headers say or, when they
// say nothing, what the body looks like. Most servers read a body only when they are
// told what it is. "" means that it cannot be told.
func ContentType(headers map[string]string, body string) string {
	for name, value := range headers {
		if strings.EqualFold(name, "Content-Type") {
			return value
		}
	}
	switch b := strings.TrimSpace(body); {
	case strings.HasPrefix(b, "{{"): // a placeholder, not an object
		return ""
	case strings.HasPrefix(b, "{"), strings.HasPrefix(b, "["):
		return "application/json"
	case formBody.MatchString(b):
		return "application/x-www-form-urlencoded"
	}
	return ""
}

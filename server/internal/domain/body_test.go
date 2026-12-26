package domain

import "testing"

func TestContentType(t *testing.T) {
	const (
		json = "application/json"
		form = "application/x-www-form-urlencoded"
	)
	for _, c := range []struct {
		headers map[string]string
		body    string
		want    string
	}{
		{nil, `{"sku":"{{.sku}}"}`, json},
		{nil, "\n  [1, 2]", json},
		{nil, "grant_type=password&username={{.username}}&password={{.password | urlquery}}", form},
		{nil, "items[0]=7", form},
		{map[string]string{"X-Id": "1"}, `{"a":1}`, json},
		{map[string]string{"content-type": "application/vnd.shop+json"}, `{"a":1}`, "application/vnd.shop+json"},
		{map[string]string{"Content-Type": "text/plain"}, "a=1", "text/plain"},
		{nil, "{{.payload}}", ""},
		{nil, "<order id=\"7\"/>", ""},
		{nil, "hello there", ""},
		{nil, "", ""},
	} {
		if got := ContentType(c.headers, c.body); got != c.want {
			t.Errorf("%v %q: got %q, want %q", c.headers, c.body, got, c.want)
		}
	}
}

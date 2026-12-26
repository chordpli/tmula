package domain

import "testing"

func TestParseTarget(t *testing.T) {
	for raw, want := range map[string]string{
		"http://localhost:3000":            "http://localhost:3000",
		" localhost:3000/ ":                "http://localhost:3000",
		"127.0.0.1:8080":                   "http://127.0.0.1:8080",
		"https://api.test/v2/?debug=1#top": "https://api.test/v2",
		"":                                 "",
		"/items":                           "",
		"ftp://files.test":                 "",
		"http://":                          "",
		"localhost:port":                   "",
		"3000":                             "http://localhost:3000",
		":3000":                            "http://localhost:3000",
		"99999":                            "",
		"http://localhost:99999":           "",
		"http://18481":                     "",
		"[::1]:3000":                       "http://[::1]:3000",
	} {
		u, err := ParseTarget(raw)
		if (err != nil) != (want == "") {
			t.Errorf("%q: error %v", raw, err)
		}
		if err == nil && u.String() != want {
			t.Errorf("%q: got %q, want %q", raw, u, want)
		}
	}
}

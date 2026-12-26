package load

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
)

// TestDetectCredentialSourceLabelsOrigin: the log says where a token was found. A token of
// the body reports its JSON key, one of a cookie the name of the cookie.
func TestDetectCredentialSourceLabelsOrigin(t *testing.T) {
	tok, _, src := DetectCredentialSource([]byte(`{"access_token":"eyJreal","user":"alice"}`), nil)
	if tok != "eyJreal" {
		t.Fatalf("token = %q, want eyJreal", tok)
	}
	if src != "body:access_token" {
		t.Errorf("source = %q, want body:access_token", src)
	}

	// No body token: a credential-shaped Set-Cookie is the fallback source.
	tok, _, src = DetectCredentialSource([]byte(`{"ok":true}`), []string{"session=abc123; Path=/; HttpOnly"})
	if tok != "abc123" {
		t.Fatalf("cookie token = %q, want abc123", tok)
	}
	if src != "cookie:session" {
		t.Errorf("source = %q, want cookie:session", src)
	}

	// A non-JSON body with a cookie still resolves the cookie source.
	tok, _, src = DetectCredentialSource([]byte(`<html>error</html>`), []string{"authToken=zzz; Path=/"})
	if tok != "zzz" || src != "cookie:authToken" {
		t.Errorf("non-JSON cookie: token=%q source=%q, want zzz / cookie:authToken", tok, src)
	}
}

// TestLogAutoCaptureSourceNamesSourceNotValue proves the auto-capture log names WHERE
// the token came from and NEVER the token value, for both the body-key and cookie cases,
// and that the cookie line says that nobody has to do anything with it.
func TestLogAutoCaptureSourceNamesSourceNotValue(t *testing.T) {
	restore := slog.Default()
	defer slog.SetDefault(restore)

	logOf := func(source string) string {
		var buf bytes.Buffer
		loggedSources.Clear() // every source is logged once only
		slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo})))
		LogAutoCaptureSource(source)
		return buf.String()
	}

	// Body key: the message names the response-body key, never the secret.
	body := logOf("body:access_token")
	if !strings.Contains(body, `auth: token auto-detected from response body key`) || !strings.Contains(body, "access_token") {
		t.Errorf("body log should name the body key, got %q", body)
	}

	// Cookie: the message names the cookie, and the visit sends it back by itself.
	cookie := logOf("cookie:session")
	if !strings.Contains(cookie, `Set-Cookie`) || !strings.Contains(cookie, "session") {
		t.Errorf("cookie log should name the Set-Cookie source, got %q", cookie)
	}
	if !strings.Contains(cookie, "goes along as a cookie") {
		t.Errorf("cookie log should say what becomes of it, got %q", cookie)
	}

	// The value must never be logged: the source label is a name, not the token.
	valueBearing := logOf("body:access_token")
	if strings.Contains(valueBearing, "eyJreal") {
		t.Errorf("the log must never contain a token value, got %q", valueBearing)
	}

	// An empty source (an explicit capture won) logs nothing.
	if got := logOf(""); got != "" {
		t.Errorf("an empty source should log nothing, got %q", got)
	}
}

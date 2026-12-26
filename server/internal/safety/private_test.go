package safety

import (
	"context"
	"testing"
)

func TestPrivate(t *testing.T) {
	for host, want := range map[string]bool{
		"localhost": true, "LOCALHOST": true, "app.localhost": true, "127.0.0.1": true, "::1": true, "[::1]": true,
		"0.0.0.0": true, "10.1.2.3": true, "172.20.0.5": true, "192.168.0.10": true, "fd00::1": true, "169.254.10.1": true,
		"web": true, // a Docker Compose service
		// 203.0.113.5, the way the system reads numbers.
		"3405803781": false, "0xCB007105": false, "0xcb007105": false, "031300070405": false,
		"8.8.8.8": false, "172.32.0.1": false, "2001:4860:4860::8888": false, "": false,
		"no-such-name.invalid": false, // cannot be looked up: ask rather than assume
	} {
		if got := Private(context.Background(), host); got != want {
			t.Errorf("Private(%q) = %v, want %v", host, got, want)
		}
	}
}

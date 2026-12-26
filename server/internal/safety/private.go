package safety

import (
	"context"
	"net"
	"strconv"
	"strings"
	"time"
)

// lookupLimit bounds the name lookup in Private. A name that takes longer is
// treated as unknown.
const lookupLimit = 2 * time.Second

// Private reports whether host is this machine or part of a private network,
// where a load test cannot meet customers by accident. When in doubt it says no,
// so that the user is asked rather than surprised.
func Private(ctx context.Context, host string) bool {
	host = strings.ToLower(strings.Trim(host, "[]"))
	if ip := net.ParseIP(host); ip != nil {
		return privateIP(ip)
	}
	// 3405803781 and 0xCB007105 are 203.0.113.5 to the system's resolver.
	if _, err := strconv.ParseUint(host, 0, 64); err == nil {
		return false
	}
	// A name without a dot only exists inside a network: a Docker Compose service,
	// a machine on the office LAN.
	if host == "" || !strings.Contains(host, ".") || strings.HasSuffix(host, ".localhost") {
		return host != ""
	}
	ctx, cancel := context.WithTimeout(ctx, lookupLimit)
	defer cancel()
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil || len(addrs) == 0 {
		return false
	}
	for _, a := range addrs {
		if !privateIP(a.IP) {
			return false
		}
	}
	return true
}

func privateIP(ip net.IP) bool {
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsUnspecified()
}

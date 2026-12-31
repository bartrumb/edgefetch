package hubauth

import (
	"net"
	"testing"
)

func TestClassifyRemoteAddrGroupsIPv6ByPrefix(t *testing.T) {
	k1, loop1 := classifyRemoteAddr(&net.TCPAddr{IP: net.ParseIP("2001:db8:1:2::11"), Port: 10001})
	k2, loop2 := classifyRemoteAddr(&net.TCPAddr{IP: net.ParseIP("2001:db8:1:2::99"), Port: 10002})
	if loop1 || loop2 {
		t.Fatalf("expected non-loopback IPv6 addresses, got loop1=%v loop2=%v", loop1, loop2)
	}
	if k1 != k2 || k1 != "2001:db8:1:2::" {
		t.Fatalf("expected matching /64 prefix key, got k1=%q k2=%q", k1, k2)
	}
	kLoop, isLoop := classifyRemoteAddr(&net.TCPAddr{IP: net.ParseIP("::1"), Port: 10003})
	if !isLoop || kLoop == "" {
		t.Fatalf("expected loopback IPv6 key, got k=%q isLoop=%v", kLoop, isLoop)
	}
}

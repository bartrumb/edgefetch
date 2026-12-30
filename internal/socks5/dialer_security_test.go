package socks5

import (
	"context"
	"net"
	"net/netip"
	"strings"
	"testing"
)

func TestDialerRejectsSelfTunnelDNSZonedIPv6AndBadAuthVersion(t *testing.T) {
	proxy, err := Parse("socks5://user:pass@198.51.100.10:1080")
	if err != nil {
		t.Fatal(err)
	}
	d := NewDialer(proxy, Options{
		LookupNetIP: func(_ context.Context, _, host string) ([]netip.Addr, error) {
			if host == "evil-alias.example" {
				return []netip.Addr{netip.MustParseAddr("198.51.100.10")}, nil
			}
			return []netip.Addr{netip.MustParseAddr("fe80::1%eth0")}, nil
		},
		ProxyDial: func(context.Context, string, string) (net.Conn, error) {
			t.Fatal("ProxyDial must not be called for self-tunnel or zoned IPv6")
			return nil, nil
		},
	})
	if _, err := d.DialContext(context.Background(), "tcp", "evil-alias.example:1080"); err == nil || !strings.Contains(err.Error(), "proxy's own address") {
		t.Fatalf("expected self-tunnel refusal via DNS, got %v", err)
	}
	if _, err := d.DialContext(context.Background(), "tcp", "zoned.example:443"); err == nil || !strings.Contains(err.Error(), "zoned") {
		t.Fatalf("expected zoned IPv6 refusal via DNS, got %v", err)
	}

	// RFC 1929 auth reply with wrong version byte (0x02 instead of 0x01) must fail.
	c1, c2 := net.Pipe()
	defer func() { _ = c1.Close(); _ = c2.Close() }()
	go func() {
		buf := make([]byte, 64)
		_, _ = c2.Read(buf)                 // greeting
		_, _ = c2.Write([]byte{0x05, 0x02}) // user/pass
		_, _ = c2.Read(buf)                 // creds
		_, _ = c2.Write([]byte{0x02, 0x00}) // bad RFC 1929 version byte
	}()
	if err := d.handshake(c1, "93.184.216.34", 443); err == nil || !strings.Contains(err.Error(), "auth version") {
		t.Fatalf("expected RFC 1929 auth version error, got %v", err)
	}
}

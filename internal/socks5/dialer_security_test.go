package socks5

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"strings"
	"syscall"
	"testing"
	"time"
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

func TestDialerBlocksCloudMetadataUnconditionally(t *testing.T) {
	allowAllControl := func(string, string, syscall.RawConn) error { return nil }
	neverDial := func(context.Context, string, string) (net.Conn, error) {
		t.Fatal("ProxyDial must not be called for cloud metadata targets")
		return nil, nil
	}

	pLocal, err := Parse("socks5://10.0.0.2:1080")
	if err != nil {
		t.Fatal(err)
	}
	dLocal := NewDialer(pLocal, Options{
		TargetControl:       allowAllControl,
		AllowLocalHostnames: true,
		ProxyDial:           neverDial,
		LookupNetIP: func(_ context.Context, _, host string) ([]netip.Addr, error) {
			switch host {
			case "nat64-imds.example":
				return []netip.Addr{netip.MustParseAddr("64:ff9b::169.254.169.254")}, nil
			case "imds6.example":
				return []netip.Addr{netip.MustParseAddr("fd00:ec2::254")}, nil
			default:
				return []netip.Addr{netip.MustParseAddr("169.254.169.254")}, nil
			}
		},
	})
	for _, target := range []string{
		"169.254.169.254:80",
		"[::ffff:169.254.169.254]:80",
		"[64:ff9b::169.254.169.254]:80",
		"[2002:a9fe:a9fe::1]:80",
		"[fd00:ec2::254]:80",
		"[fe80::a9fe:a9fe]:80",
		"100.100.100.200:80",
		"168.63.129.16:80",
		"nat64-imds.example:80",
		"imds6.example:80",
		"rebind-imds.example:80",
	} {
		if _, err := dLocal.DialContext(context.Background(), "tcp", target); err == nil || !strings.Contains(err.Error(), "cloud metadata") {
			t.Errorf("socks5 DialContext(%q) = %v, want cloud metadata refusal", target, err)
		}
	}

	pRemote, err := Parse("socks5h://10.0.0.2:1080")
	if err != nil {
		t.Fatal(err)
	}
	dRemote := NewDialer(pRemote, Options{
		TargetControl:       allowAllControl,
		AllowLocalHostnames: true,
		ProxyDial:           neverDial,
	})
	for _, target := range []string{
		"metadata.google.internal:80",
		"v1.metadata.google.internal:80",
		"metadata.goog:80",
		"instance-data:80",
		"instance-data.ec2.internal:80",
		"metadata.tencentyun.com:80",
		"metadata.azure.internal:80",
		"0xa9fea9fe:80",
		"2852039166:80",
	} {
		if _, err := dRemote.DialContext(context.Background(), "tcp", target); err == nil || !strings.Contains(err.Error(), "cloud metadata") {
			t.Errorf("socks5h DialContext(%q) = %v, want cloud metadata refusal", target, err)
		}
	}

	if _, err := Parse("socks5://169.254.169.254:1080"); err == nil {
		t.Fatal("Parse must reject cloud metadata proxy IP")
	}
	if _, err := Parse("socks5h://metadata.google.internal:1080"); err == nil {
		t.Fatal("Parse must reject cloud metadata proxy hostname")
	}
}

type peerCheckConn struct {
	net.Conn
	remote  net.Addr
	closed  bool
	failErr error
}

func (c *peerCheckConn) RemoteAddr() net.Addr             { return c.remote }
func (c *peerCheckConn) Close() error                     { c.closed = true; return c.failErr }
func (c *peerCheckConn) SetDeadline(time.Time) error      { return c.failErr }
func (c *peerCheckConn) SetReadDeadline(time.Time) error  { return c.failErr }
func (c *peerCheckConn) SetWriteDeadline(time.Time) error { return c.failErr }

func TestConnectRejectsResolvedProxyPeerAndHidesProxyAddrs(t *testing.T) {
	proxy, err := Parse("socks5://proxy.lan:1080")
	if err != nil {
		t.Fatal(err)
	}
	fakeConn := &peerCheckConn{remote: &net.TCPAddr{IP: net.ParseIP("10.1.2.3"), Port: 1080}}
	d := NewDialer(proxy, Options{
		TargetControl: func(string, string, syscall.RawConn) error { return nil },
		ProxyDial: func(context.Context, string, string) (net.Conn, error) {
			return fakeConn, nil
		},
	})
	if _, err := d.DialContext(context.Background(), "tcp", "10.1.2.3:1080"); err == nil || !strings.Contains(err.Error(), "proxy's own address") {
		t.Fatalf("expected resolved peer self-tunnel refusal, got %v", err)
	}
	if !fakeConn.closed {
		t.Fatal("expected proxy conn to be closed on resolved peer self-tunnel refusal")
	}

	proxyAddr := "10.99.88.77:1080"
	leakingOp := &net.OpError{
		Op:   "setdeadline",
		Net:  "tcp",
		Addr: &net.TCPAddr{IP: net.ParseIP("10.99.88.77"), Port: 1080},
		Err:  &net.AddrError{Err: "missing port in address", Addr: proxyAddr},
	}
	tc := &tunnelConn{
		Conn:   &peerCheckConn{failErr: leakingOp},
		target: targetAddr("93.184.216.34:443"),
	}
	for name, callErr := range map[string]error{
		"Close":            tc.Close(),
		"SetDeadline":      tc.SetDeadline(time.Now()),
		"SetReadDeadline":  tc.SetReadDeadline(time.Now()),
		"SetWriteDeadline": tc.SetWriteDeadline(time.Now()),
		"CloseWrite":       tc.CloseWrite(),
	} {
		if callErr == nil {
			t.Fatalf("%s: expected error", name)
		}
		if strings.Contains(callErr.Error(), "10.99.88.77") {
			t.Fatalf("%s leaked proxy address in error: %v", name, callErr)
		}
	}

	addrErr := &net.AddrError{Err: "too many colons", Addr: "10.99.88.77:1080:extra"}
	stripped := withoutAddr(addrErr)
	if strings.Contains(stripped.Error(), "10.99.88.77") || !errors.Is(stripped, stripped) {
		t.Fatalf("withoutAddr leaked proxy addr: %v", stripped)
	}
}

func TestDialerRejectsLegacyIPv4SelfTunnel(t *testing.T) {
	allowAllControl := func(string, string, syscall.RawConn) error { return nil }
	neverDial := func(context.Context, string, string) (net.Conn, error) {
		t.Fatal("ProxyDial must not be called for legacy IPv4 self-tunnel targets")
		return nil, nil
	}
	for _, proxyURL := range []string{"socks5://127.0.0.1:1080", "socks5h://127.0.0.1:1080"} {
		proxy, err := Parse(proxyURL)
		if err != nil {
			t.Fatalf("Parse(%q): %v", proxyURL, err)
		}
		d := NewDialer(proxy, Options{
			TargetControl:       allowAllControl,
			AllowLocalHostnames: true,
			ProxyDial:           neverDial,
		})
		for _, target := range []string{"127.1:1080", "0x7f000001:1080", "0177.0.0.1:1080", "2130706433:1080"} {
			if _, err := d.DialContext(context.Background(), "tcp", target); err == nil || !strings.Contains(err.Error(), "proxy's own address") {
				t.Errorf("%s DialContext(%q) = %v, want proxy self-tunnel refusal", proxyURL, target, err)
			}
		}
	}
}

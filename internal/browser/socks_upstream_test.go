package browser

import (
	"bufio"
	"net"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/socks5"
	"github.com/bartrumb/edgefetch/v2/internal/socks5/socks5test"
)

// TestSSRFProxyThroughSOCKS5Upstream checks that the browser's loopback CONNECT tunnel can be routed through a SOCKS5
// egress dialer, and that the dialer still refuses private targets before they reach the SOCKS proxy.
func TestSSRFProxyThroughSOCKS5Upstream(t *testing.T) {
	t.Parallel()
	srv := &socks5test.Server{Reply: 0x05} // record requests, never relay
	srv.Start(t)
	p, err := socks5.Parse("socks5h://" + srv.Addr())
	if err != nil {
		t.Fatal(err)
	}

	r := NewRenderer("", func(*url.URL) error { return nil }, "", 1, nil)
	dial := socks5.NewDialer(p, socks5.Options{}).DialContext
	r.SetUpstreamDial(dial)
	r.mu.Lock()
	got := r.proxyDial
	r.mu.Unlock()
	if got == nil {
		t.Fatal("SetUpstreamDial did not install the dialer")
	}

	tunnel, err := NewSSRFProxy(r.allow, got)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tunnel.Close() }()

	connect := func(authority string) int {
		t.Helper()
		c, err := net.DialTimeout("tcp", tunnel.Addr(), 5*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = c.Close() }()
		_ = c.SetDeadline(time.Now().Add(10 * time.Second))
		if _, err := c.Write([]byte("CONNECT " + authority + " HTTP/1.1\r\nHost: " + authority + "\r\n\r\n")); err != nil {
			t.Fatal(err)
		}
		resp, err := http.ReadResponse(bufio.NewReader(c), &http.Request{Method: http.MethodConnect})
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}

	if code := connect("127.0.0.1:443"); code != http.StatusBadGateway {
		t.Fatalf("loopback CONNECT: status %d, want 502", code)
	}
	if code := connect("printer.local:443"); code != http.StatusBadGateway {
		t.Fatalf("local-only hostname CONNECT: status %d, want 502", code)
	}
	if n := srv.Accepts(); n != 0 {
		t.Fatalf("SECURITY: %d rejected browser tunnel(s) reached the SOCKS proxy", n)
	}
	// A public hostname is handed to the SOCKS proxy as a domain (socks5h); the test proxy refuses it.
	if code := connect("www.example.com:443"); code != http.StatusBadGateway {
		t.Fatalf("public CONNECT through refusing proxy: status %d, want 502", code)
	}
	if reqs := srv.Requests(); len(reqs) != 1 || !reqs[0].Domain || reqs[0].Host != "www.example.com" || reqs[0].Port != 443 {
		t.Fatalf("browser tunnel did not go through the SOCKS proxy as expected: %+v", reqs)
	}

	r.SetUpstreamDial(nil)
	r.mu.Lock()
	reset := r.proxyDial == nil
	r.mu.Unlock()
	if !reset {
		t.Fatal("SetUpstreamDial(nil) must restore the default dialer")
	}
}

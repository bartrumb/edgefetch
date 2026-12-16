package browser

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/identity"
	"github.com/bartrumb/edgefetch/v2/internal/politeness"
)

func TestResolvePublicTarget(t *testing.T) {
	ctx := context.Background()
	// Public IP literal resolves without DNS and must pass.
	if err := resolvePublicTarget(ctx, "8.8.8.8"); err != nil {
		t.Fatalf("expected public 8.8.8.8 to pass, got %v", err)
	}
	// Loopback and link-local must be refused.
	if err := resolvePublicTarget(ctx, "127.0.0.1"); err == nil || !errors.Is(err, politeness.ErrNonPublicPeer) {
		t.Fatalf("expected ErrNonPublicPeer for loopback, got %v", err)
	}
	if err := resolvePublicTarget(ctx, "169.254.169.254"); err == nil || !errors.Is(err, politeness.ErrNonPublicPeer) {
		t.Fatalf("expected ErrNonPublicPeer for link-local, got %v", err)
	}
}

func TestDialHTTPConnectProxy(t *testing.T) {
	// Local CONNECT proxy that records the request and echoes tunnel bytes.
	var gotRequest string
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		br := bufio.NewReader(conn)
		var sb strings.Builder
		for {
			line, err := br.ReadString('\n')
			if err != nil {
				return
			}
			sb.WriteString(line)
			if line == "\r\n" {
				break
			}
		}
		gotRequest = sb.String()
		_, _ = io.WriteString(conn, "HTTP/1.1 200 Connection Established\r\n\r\n")
		// Echo one byte to prove the tunnel is live.
		b := make([]byte, 1)
		if _, err := br.Read(b); err == nil {
			_, _ = conn.Write(b)
		}
	}()

	origDial := egressProxyDial
	egressProxyDial = func(ctx context.Context, network, addr string) (net.Conn, error) {
		return (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, network, addr)
	}
	defer func() { egressProxyDial = origDial }()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := dialHTTPConnectProxy(ctx, identity.Proxy{URL: "http://" + ln.Addr().String(), User: "u", Pass: "p"}, "example.com", "443")
	if err != nil {
		t.Fatalf("dialHTTPConnectProxy: %v", err)
	}
	defer conn.Close()
	if _, err := conn.Write([]byte("x")); err != nil {
		t.Fatalf("write through tunnel: %v", err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	b := make([]byte, 1)
	if _, err := conn.Read(b); err != nil || b[0] != 'x' {
		t.Fatalf("expected echoed byte 'x', got %q err=%v", b, err)
	}
	<-done
	if !strings.Contains(gotRequest, "CONNECT example.com:443 HTTP/1.1") {
		t.Fatalf("missing CONNECT line: %q", gotRequest)
	}
	if !strings.Contains(gotRequest, "Proxy-Authorization: Basic ") {
		t.Fatalf("missing Proxy-Authorization header: %q", gotRequest)
	}
}

func TestDialHTTPConnectProxyUnsupportedScheme(t *testing.T) {
	_, err := dialHTTPConnectProxy(context.Background(), identity.Proxy{URL: "socks5://h:1080"}, "example.com", "443")
	if err == nil || !strings.Contains(err.Error(), "unsupported egress proxy scheme") {
		t.Fatalf("expected unsupported scheme error, got %v", err)
	}
}

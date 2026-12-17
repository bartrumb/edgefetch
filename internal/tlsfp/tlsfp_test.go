package tlsfp

import (
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	utls "github.com/refraction-networking/utls"
)

func TestClientHelloIDMapping(t *testing.T) {
	cases := map[string]string{
		"chrome_133":  "Chrome",
		"chrome_131":  "Chrome",
		"firefox_120": "Firefox",
		"safari_16":   "Safari",
		"unknown":     "Chrome", // fallback to Chrome_Auto
		"":            "Chrome",
	}
	for profile, wantClient := range cases {
		got := ClientHelloID(profile)
		// Note: utls.ClientHelloID.IsSet() is inverted (true when BOTH fields are empty); check Client directly.
		if got.Client == "" {
			t.Fatalf("profile %q: empty client (unset ClientHelloID)", profile)
		}
		if got.Client != wantClient {
			t.Fatalf("profile %q: client = %q, want %q", profile, got.Client, wantClient)
		}
	}
	// Pinned Chrome profiles must resolve to a specific (non-auto) version.
	if got := ClientHelloID("chrome_133"); got.Version != "133" {
		t.Fatalf("chrome_133 should pin to version 133, got %q", got.Version)
	}
	// Unknown profiles must fall back to the auto (track-latest) Chrome profile.
	if got := ClientHelloID("nope"); got != utls.HelloChrome_Auto {
		t.Fatalf("unknown profile should fall back to Chrome auto, got %+v", got)
	}
	// Determinism.
	if ClientHelloID("chrome_133") != utls.HelloChrome_133 {
		t.Fatalf("chrome_133 mapping must be HelloChrome_133")
	}
}

func TestHandshakeCompletes(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()
	addr := srv.Listener.Addr().String()

	origDial := tlsfpDial
	tlsfpDial = func(ctx context.Context, network, addr string) (net.Conn, error) {
		return (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, network, addr)
	}
	defer func() { tlsfpDial = origDial }()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := handshake(ctx, "tcp", addr, "chrome_133", &tls.Config{InsecureSkipVerify: true})
	if err != nil {
		t.Fatalf("handshake: %v", err)
	}
	defer conn.Close()

	if _, ok := conn.(*utls.UConn); !ok {
		t.Fatalf("expected *utls.UConn, got %T", conn)
	}
	// The negotiated connection state must be present (proves the handshake finished and reported).
	cs := conn.(*utls.UConn).ConnectionState()
	if !cs.HandshakeComplete {
		t.Fatalf("handshake not marked complete")
	}
}

func TestDialTLSContextPreservesSSRF(t *testing.T) {
	// The default dialer must reject a loopback dial (RejectNonPublicPeer) — the SSRF guard is the
	// whole point of the custom dial path.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, err := DialTLSContext("chrome_133")(ctx, "tcp", "127.0.0.1:443")
	if err == nil || !strings.Contains(err.Error(), "non-public") {
		t.Fatalf("expected RejectNonPublicPeer refusal for loopback, got %v", err)
	}
}

func TestHTTP1OverUtls(t *testing.T) {
	// The crawler runs the spoofed transport over HTTP/1.1 (ForceAttemptHTTP2=false), because Go's
	// http2 SETTINGS frame would leak a Go fingerprint. Verify a full GET works end-to-end.
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("h1 ok"))
	}))
	defer srv.Close()

	origDial := tlsfpDial
	tlsfpDial = func(ctx context.Context, network, addr string) (net.Conn, error) {
		return (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, network, addr)
	}
	defer func() { tlsfpDial = origDial }()

	tr := &http.Transport{
		DialTLSContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			return handshake(ctx, network, addr, "chrome_133", &tls.Config{InsecureSkipVerify: true})
		},
		ForceAttemptHTTP2: false,
	}
	client := &http.Client{Transport: tr, Timeout: 5 * time.Second}
	resp, err := client.Get(srv.URL)
	if err != nil {
		t.Fatalf("http1 GET over utls: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}
	body := make([]byte, 8)
	if _, err := resp.Body.Read(body); err != nil && err != io.EOF {
		t.Fatalf("read body: %v", err)
	}
}

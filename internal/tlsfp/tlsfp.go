// Package tlsfp maps an identity's TLS profile name onto a browser ClientHello fingerprint and
// provides a net/http Transport dialer that presents that fingerprint instead of Go's default.
//
// # Maintenance model
//
// ClientHello fingerprints are sourced from github.com/refraction-networking/utls. Pinned profiles
// (HelloChrome_133, …) are kept coherent with the User-Agent in internal/identity/profiles.go; when
// utls prunes an old profile the build fails, which is the signal to refresh both the UA and this
// mapping together. Unknown profiles fall back to utls.HelloChrome_Auto, which tracks the latest
// browser known to the currently-pinned utls version.
//
// This package is imported only by the native worker binary (internal/crawl), never by
// cmd/edgefetch-wasm, so it does not affect the Cloudflare Workers WASM budget.
package tlsfp

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/politeness"
	utls "github.com/refraction-networking/utls"
)

// tlsfpDial is a package-level seam so tests can route to a loopback TLS server, which
// politeness.RejectNonPublicPeer would otherwise refuse. It is the dial-time SSRF guard for the
// spoofed transport.
var tlsfpDial = func(ctx context.Context, network, addr string) (net.Conn, error) {
	d := &net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
		Control:   politeness.RejectNonPublicPeer,
	}
	return d.DialContext(ctx, network, addr)
}

// ClientHelloID resolves an identity TLS profile name to a utls.ClientHelloID. It is deterministic
// and never errors: unknown profiles fall back to the latest Chrome fingerprint.
func ClientHelloID(profile string) utls.ClientHelloID {
	switch profile {
	case "chrome_133":
		return utls.HelloChrome_133
	case "chrome_131":
		return utls.HelloChrome_131
	case "chrome_120":
		return utls.HelloChrome_120
	case "firefox_135":
		return utls.HelloFirefox_Auto // no Firefox_135 in utls; track latest
	case "firefox_120":
		return utls.HelloFirefox_120
	case "edge_133":
		return utls.HelloEdge_Auto // no Edge_133 in utls; track latest
	case "safari_17":
		return utls.HelloSafari_Auto // no Safari_17 in utls; track latest
	case "safari_16":
		return utls.HelloSafari_16_0
	default:
		return utls.HelloChrome_Auto
	}
}

// DialTLSContext returns a net/http Transport DialTLSContext that dials TCP through the SSRF guard
// and completes a browser-profiled TLS handshake. The returned conn is a *utls.UConn whose
// ClientHello matches the requested profile instead of Go's default fingerprint.
//
// Callers should run this over HTTP/1.1 (ForceAttemptHTTP2 = false): Go's http2 client emits a
// distinctive SETTINGS frame that utls does not spoof, so HTTP/2 would leak a Go fingerprint even
// with a browser ClientHello.
func DialTLSContext(profile string) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		return handshake(ctx, network, addr, profile, nil)
	}
}

// handshake dials and completes a profiled TLS handshake. base, when non-nil, supplies verification
// settings (RootCAs / InsecureSkipVerify) used by tests against locally-issued certificates.
func handshake(ctx context.Context, network, addr, profile string, base *tls.Config) (net.Conn, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("split hostport %q: %w", addr, err)
	}
	raw, err := tlsfpDial(ctx, network, addr)
	if err != nil {
		return nil, err
	}
	cfg := &utls.Config{
		ServerName: host,
		MinVersion: tls.VersionTLS12,
		// Advertise h2 + http/1.1 so the transport keeps HTTP/2 (Chrome's ALPN order). Without this,
		// utls would omit ALPN and the crawler would silently downgrade to HTTP/1.1.
		NextProtos: []string{"h2", "http/1.1"},
	}
	if base != nil {
		cfg.InsecureSkipVerify = base.InsecureSkipVerify
		cfg.RootCAs = base.RootCAs
	}
	uconn := utls.UClient(raw, cfg, ClientHelloID(profile))
	if err := uconn.HandshakeContext(ctx); err != nil {
		_ = raw.Close()
		return nil, fmt.Errorf("utls handshake: %w", err)
	}
	return uconn, nil
}

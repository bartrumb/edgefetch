package ws

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/coder/websocket"
)

const (
	MaxMessageBytes = 1 << 20 // 1 MiB ceiling on Hub control-plane frames
	dialTimeout     = 15 * time.Second
	writeTimeout    = 15 * time.Second
)

// ClassicTLSConfig pins ECDHE curves (`X25519`, `P-256`, `P-384`) so post-quantum hybrid key shares do not push
// TLS `ClientHello` packets past PPPoE, WireGuard, or VM NAT bridge MTU limits.
func ClassicTLSConfig() *tls.Config {
	return &tls.Config{
		MinVersion:       tls.VersionTLS12,
		CurvePreferences: []tls.CurveID{tls.X25519, tls.CurveP256, tls.CurveP384},
	}
}

// Conn wraps an active outbound client WebSocket connection.
type Conn struct {
	conn *websocket.Conn
}

// DialOptions allows tests to supply custom TLS root CAs while preserving all transport hardening invariants.
type DialOptions struct {
	TLSConfig *tls.Config
}

// Dial opens an outbound HTTP/1.1 WebSocket connection (`wss://`, `https://`, `ws://`, or `http://`).
func Dial(ctx context.Context, rawURL, userAgent string, extraHeaders map[string]string) (*Conn, error) {
	return DialWithOptions(ctx, rawURL, userAgent, extraHeaders, DialOptions{})
}

// DialWithOptions opens an outbound WebSocket connection with optional TLS root CA overrides for local TLS tests.
func DialWithOptions(ctx context.Context, rawURL, userAgent string, extraHeaders map[string]string, opts DialOptions) (*Conn, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("parse ws url: %w", err)
	}

	switch strings.ToLower(u.Scheme) {
	case "wss", "https":
		u.Scheme = "wss"
	case "ws", "http":
		u.Scheme = "ws"
	default:
		return nil, fmt.Errorf("unsupported websocket scheme %q", u.Scheme)
	}

	tlsCfg := ClassicTLSConfig()
	if opts.TLSConfig != nil {
		tlsCfg = opts.TLSConfig.Clone()
		if tlsCfg.MinVersion < tls.VersionTLS12 {
			tlsCfg.MinVersion = tls.VersionTLS12
		}
		if len(tlsCfg.CurvePreferences) == 0 {
			tlsCfg.CurvePreferences = []tls.CurveID{tls.X25519, tls.CurveP256, tls.CurveP384}
		}
	}
	// RFC 6455 Upgrade requires HTTP/1.1; ForceAttemptHTTP2 must stay false so ALPN never negotiates h2.
	tlsCfg.NextProtos = []string{"http/1.1"}

	tr := &http.Transport{
		Proxy: nil, // Never inherit ambient HTTP_PROXY / HTTPS_PROXY environment variables.
		DialContext: (&net.Dialer{
			Timeout:   dialTimeout,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		TLSHandshakeTimeout: dialTimeout,
		ForceAttemptHTTP2:   false,
		TLSClientConfig:     tlsCfg,
	}
	httpClient := &http.Client{
		Transport: tr,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			// Never follow redirects on /agent/ws so Authorization: Bearer <agent_token> cannot leak off-origin.
			return http.ErrUseLastResponse
		},
	}

	hdr := make(http.Header)
	if userAgent != "" && !strings.ContainsAny(userAgent, "\r\n") {
		hdr.Set("User-Agent", userAgent)
	}
	for k, v := range extraHeaders {
		if !strings.ContainsAny(k+v, "\r\n") {
			hdr.Set(k, v)
		}
	}

	dctx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()

	c, resp, err := websocket.Dial(dctx, u.String(), &websocket.DialOptions{
		HTTPClient:      httpClient,
		HTTPHeader:      hdr,
		CompressionMode: websocket.CompressionDisabled,
	})
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		tr.CloseIdleConnections()
		return nil, err
	}

	c.SetReadLimit(MaxMessageBytes)
	return &Conn{conn: c}, nil
}

// WriteText sends a UTF-8 text message (preserving Cloudflare's Hibernating WebSocket `"ping"` -> `"pong"` auto-response).
func (c *Conn) WriteText(s string) error {
	ctx, cancel := context.WithTimeout(context.Background(), writeTimeout)
	defer cancel()
	return c.conn.Write(ctx, websocket.MessageText, []byte(s))
}

// ErrPolicyViolation is wrapped by CloseError when the remote closes the WebSocket with RFC 6455 status 1008.
var ErrPolicyViolation = errors.New("websocket closed with policy violation (1008)")

// CloseError preserves a non-normal WebSocket close status code and reason from the peer.
type CloseError struct {
	Code   websocket.StatusCode
	Reason string
}

func (e *CloseError) Error() string {
	if e.Reason != "" {
		return fmt.Sprintf("websocket closed (%d): %s", e.Code, e.Reason)
	}
	return fmt.Sprintf("websocket closed (%d)", e.Code)
}

func (e *CloseError) Unwrap() error {
	if e.Code == websocket.StatusPolicyViolation {
		return ErrPolicyViolation
	}
	return nil
}

// IsPolicyViolation reports whether err represents an RFC 6455 1008 Policy Violation close.
func IsPolicyViolation(err error) bool {
	return errors.Is(err, ErrPolicyViolation)
}

// ReconnectBackoff computes a bounded reconnect delay, applying a much longer cooldown on permanent
// auth/policy rejections (WebSocket 1008) instead of tight-loop reconnecting.
func ReconnectBackoff(attempt int, err error) time.Duration {
	if attempt < 0 {
		attempt = 0
	}
	shift := min(attempt, 6)
	if IsPolicyViolation(err) {
		return min(5*time.Minute, 30*time.Second<<shift)
	}
	return min(30*time.Second, time.Second<<shift)
}

// ReadText reads the next message with `readTimeout`, mapping normal peer close frames to `io.EOF` while
// preserving RFC 6455 `1008` policy-violation close codes so callers can back off cleanly.
func (c *Conn) ReadText(readTimeout time.Duration) (string, error) {
	ctx := context.Background()
	var cancel context.CancelFunc
	if readTimeout > 0 {
		ctx, cancel = context.WithTimeout(ctx, readTimeout)
		defer cancel()
	}
	_, data, err := c.conn.Read(ctx)
	if err != nil {
		if code := websocket.CloseStatus(err); code != -1 {
			if code == websocket.StatusPolicyViolation {
				var ce websocket.CloseError
				reason := ""
				if errors.As(err, &ce) {
					reason = ce.Reason
				}
				return "", &CloseError{Code: code, Reason: reason}
			}
			return "", io.EOF
		}
		if errors.Is(err, io.EOF) {
			return "", io.EOF
		}
		return "", err
	}
	return string(data), nil
}

// CloseCleanly sends an RFC 6455 `1000` normal closure frame and closes the underlying connection.
func (c *Conn) CloseCleanly() error {
	return c.conn.Close(websocket.StatusNormalClosure, "")
}

// CloseNow closes the underlying TCP/TLS socket immediately without waiting for a close handshake.
func (c *Conn) CloseNow() error {
	return c.conn.CloseNow()
}

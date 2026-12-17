package browser

import (
	"bufio"
	"context"
	"encoding/base64"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/identity"
	"github.com/bartrumb/edgefetch/v2/internal/politeness"
)

// dialTarget dials the validated CONNECT target, routing through the opt-in egress proxy pool when
// one is configured. It never bypasses SSRF validation: the target is validated against `allow`
// (in serveHTTP) and, on the egress path, additionally resolved and required to be public before the
// egress proxy is dialed — because routing through a third-party proxy skips the direct-dial
// RejectNonPublicPeer Control hook.
func (p *SSRFProxy) dialTarget(ctx context.Context, host, port string) (net.Conn, error) {
	egress := p.egress.Load()
	if egress == nil {
		return p.dial(ctx, "tcp", net.JoinHostPort(host, port))
	}
	if err := resolvePublicTarget(ctx, host); err != nil {
		return nil, err
	}
	pr, err := egress.Next()
	if err != nil {
		return nil, err
	}
	conn, err := dialHTTPConnectProxy(ctx, pr, host, port)
	if err != nil {
		egress.ReportFailure(pr.URL)
		return nil, err
	}
	return conn, nil
}

// resolvePublicTarget resolves host and requires every resolved address to be public. It fails closed
// on any non-public IP, mirroring RejectNonPublicPeer for the case where the TCP dial itself is
// performed by an upstream proxy rather than by us.
func resolvePublicTarget(ctx context.Context, host string) error {
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return fmt.Errorf("resolve egress target: %w", err)
	}
	if len(ips) == 0 {
		return fmt.Errorf("egress target %q resolved to no addresses", host)
	}
	for _, ip := range ips {
		if !politeness.IsPublicIP(ip.IP) {
			return fmt.Errorf("%w: refusing egress to non-public IP %s for %s", politeness.ErrNonPublicPeer, ip.IP, host)
		}
	}
	return nil
}

// egressProxyDial dials the egress proxy itself. It is a package-level seam so tests can point it at
// a loopback CONNECT proxy (which RejectNonPublicPeer would otherwise refuse).
var egressProxyDial = func(ctx context.Context, network, addr string) (net.Conn, error) {
	d := &net.Dialer{
		Timeout:   12 * time.Second,
		KeepAlive: 30 * time.Second,
		Control:   politeness.RejectNonPublicPeer,
	}
	return d.DialContext(ctx, network, addr)
}

// dialHTTPConnectProxy dials an HTTP CONNECT proxy and establishes a tunnel to host:port. Only
// http/https proxy URLs are supported; SOCKS5 would require an external dependency and is therefore
// intentionally unsupported (returned as a clear error rather than silently misrouted).
func dialHTTPConnectProxy(ctx context.Context, pr identity.Proxy, host, port string) (net.Conn, error) {
	u, err := url.Parse(pr.URL)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("invalid egress proxy URL %q", pr.URL)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, fmt.Errorf("unsupported egress proxy scheme %q (only http/https CONNECT proxies are supported)", u.Scheme)
	}
	conn, err := egressProxyDial(ctx, "tcp", u.Host)
	if err != nil {
		return nil, fmt.Errorf("dial egress proxy: %w", err)
	}
	authority := net.JoinHostPort(host, port)
	var req strings.Builder
	req.WriteString("CONNECT " + authority + " HTTP/1.1\r\n")
	req.WriteString("Host: " + authority + "\r\n")
	if pr.User != "" {
		req.WriteString("Proxy-Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte(pr.User+":"+pr.Pass)) + "\r\n")
	}
	req.WriteString("\r\n")

	if err := conn.SetDeadline(time.Now().Add(15 * time.Second)); err != nil {
		_ = conn.Close()
		return nil, err
	}
	if _, err := conn.Write([]byte(req.String())); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("write CONNECT: %w", err)
	}
	br := bufio.NewReader(conn)
	statusLine, err := br.ReadString('\n')
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("read CONNECT status: %w", err)
	}
	// Parse the 3-digit status code from "HTTP/1.1 200 Connection Established".
	code := 0
	if fields := strings.Fields(statusLine); len(fields) >= 2 {
		_, _ = fmt.Sscanf(fields[1], "%d", &code)
	}
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			_ = conn.Close()
			return nil, fmt.Errorf("read CONNECT headers: %w", err)
		}
		if line == "\r\n" || line == "\n" {
			break
		}
	}
	if code < 200 || code >= 300 {
		_ = conn.Close()
		return nil, fmt.Errorf("egress proxy refused CONNECT (status %d)", code)
	}
	_ = conn.SetDeadline(time.Time{})
	return &bufConn{Conn: conn, r: br}, nil
}

// bufConn replays any bytes a bufio.Reader read ahead of the established tunnel before delegating
// to the underlying socket.
type bufConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *bufConn) Read(p []byte) (int, error) { return c.r.Read(p) }

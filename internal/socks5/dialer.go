package socks5

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/politeness"
	"github.com/bartrumb/edgefetch/v2/internal/publichost"
)

// DefaultHandshakeTimeout bounds the SOCKS greeting, authentication and CONNECT exchange when the caller's context
// carries no earlier deadline.
const DefaultHandshakeTimeout = 10 * time.Second

// maxResolvedAttempts caps how many resolved public addresses a local-DNS (`socks5`) dial tries through the proxy.
const maxResolvedAttempts = 3

// ErrLocalHostname is returned when a `socks5h` dial targets a name that only resolves inside a private network
// (`localhost`, `*.local`, `*.internal`, `*.home.arpa`, single-label names).
var ErrLocalHostname = errors.New("refusing remote-DNS dial to a local-only hostname")

// Options tunes a Dialer. The zero value applies the strict public-only target policy.
type Options struct {
	// TargetControl validates every target `ip:port` BEFORE it is handed to the proxy. It has the
	// `net.Dialer.Control` signature (the RawConn argument is always nil) so the exact hook used for direct dials,
	// such as `politeness.RejectNonPublicPeer`, can be reused. Nil means `politeness.RejectNonPublicPeer`.
	TargetControl func(network, address string, c syscall.RawConn) error

	// AllowLocalHostnames turns off the `socks5h` refusal of local-only hostnames. Use it only with
	// `--allow-private`, where LAN targets are allowed on purpose.
	AllowLocalHostnames bool

	// LookupNetIP resolves target hostnames for `socks5` (local DNS). Nil means `net.DefaultResolver.LookupNetIP`.
	LookupNetIP func(ctx context.Context, network, host string) ([]netip.Addr, error)

	// ProxyDial opens the TCP connection to the proxy itself. It carries no public-peer check, because the proxy is
	// operator configuration and may sit on the LAN or loopback. Nil means a `net.Dialer` with a 10s timeout.
	ProxyDial func(ctx context.Context, network, address string) (net.Conn, error)

	// HandshakeTimeout bounds the SOCKS exchange. Zero means DefaultHandshakeTimeout.
	HandshakeTimeout time.Duration
}

// Dialer tunnels TCP connections through one SOCKS5 proxy while keeping EdgeFetch's dial-time SSRF guarantees.
//
// The proxy is the TCP peer, so `net.Dialer.Control` would only ever see the proxy's IP. Dialer therefore moves the
// target check above the proxy:
//   - `socks5`: resolve the target locally, run TargetControl on each `ip:port`, and send the proxy the exact IP that
//     passed (ATYP IPv4/IPv6). There is no rebinding window, because the proxy never resolves anything.
//   - `socks5h`: IP-literal targets still pass TargetControl; hostnames are sent as ATYP DOMAINNAME after a
//     local-only-name check. The proxy resolves them, so the final IP is the proxy operator's responsibility.
//
// The only non-public peer Dialer ever connects to is the configured proxy address, and the only bytes it sends there
// are a SOCKS handshake. A target equal to the proxy's own authority is refused.
type Dialer struct {
	proxy *Proxy
	opts  Options
}

// NewDialer returns a Dialer for p. It panics if p is nil (a configuration bug, never request-controlled).
func NewDialer(p *Proxy, opts Options) *Dialer {
	if p == nil {
		panic("socks5: NewDialer with nil proxy")
	}
	if opts.TargetControl == nil {
		opts.TargetControl = politeness.RejectNonPublicPeer
	}
	if opts.LookupNetIP == nil {
		opts.LookupNetIP = net.DefaultResolver.LookupNetIP
	}
	if opts.ProxyDial == nil {
		d := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
		opts.ProxyDial = d.DialContext
	}
	if opts.HandshakeTimeout <= 0 {
		opts.HandshakeTimeout = DefaultHandshakeTimeout
	}
	return &Dialer{proxy: p, opts: opts}
}

// DialContext connects to address (`host:port`) through the proxy. Its signature matches `http.Transport.DialContext`.
func (d *Dialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	switch network {
	case "tcp", "tcp4", "tcp6":
	default:
		return nil, fmt.Errorf("socks5: unsupported network %q", network)
	}
	host, portStr, err := net.SplitHostPort(address)
	if err != nil {
		return nil, fmt.Errorf("socks5: invalid target address: %w", err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return nil, fmt.Errorf("socks5: invalid target port %q", portStr)
	}
	if d.isProxyAuthority(host, portStr) {
		return nil, errors.New("socks5: refusing to tunnel to the proxy's own address")
	}

	if ip, perr := netip.ParseAddr(host); perr == nil {
		if ip.Zone() != "" {
			return nil, fmt.Errorf("%w: refusing zoned IPv6 target %s", politeness.ErrNonPublicPeer, host)
		}
		ip = ip.Unmap()
		if publichost.IsCloudMetadataAddr(ip) {
			return nil, fmt.Errorf("%w: refusing dial to cloud metadata address", politeness.ErrNonPublicPeer)
		}
		if err := d.checkTarget(network, ip, port); err != nil {
			return nil, err
		}
		return d.connect(ctx, ip.String(), port)
	}

	name := strings.TrimSuffix(strings.ToLower(host), ".")
	if name == "" || len(name) > 253 {
		return nil, fmt.Errorf("socks5: invalid target hostname length")
	}
	if publichost.IsCloudMetadataHost(name) {
		if d.proxy.remoteDNS {
			return nil, fmt.Errorf("%w: %w: refusing dial to cloud metadata host", ErrLocalHostname, politeness.ErrNonPublicPeer)
		}
		return nil, fmt.Errorf("%w: refusing dial to cloud metadata host", politeness.ErrNonPublicPeer)
	}
	if d.proxy.remoteDNS {
		// The URL rules refuse these names before a connection is tried; the proxy would look them up in its own network.
		if !d.opts.AllowLocalHostnames && !publichost.Name(name) {
			return nil, fmt.Errorf("%w: %q", ErrLocalHostname, name)
		}
		return d.connect(ctx, name, port)
	}
	return d.dialResolved(ctx, network, name, port)
}

func (d *Dialer) dialResolved(ctx context.Context, network, name string, port int) (net.Conn, error) {
	lookupNet := "ip"
	switch network {
	case "tcp4":
		lookupNet = "ip4"
	case "tcp6":
		lookupNet = "ip6"
	}
	addrs, err := d.opts.LookupNetIP(ctx, lookupNet, name)
	if err != nil {
		return nil, fmt.Errorf("socks5: resolve %s: %w", name, err)
	}
	var (
		firstReject error
		dialErrs    []error
		attempts    int
	)
	for _, a := range addrs {
		if a.Zone() != "" {
			if firstReject == nil {
				firstReject = fmt.Errorf("%w: refusing zoned IPv6 target %s", politeness.ErrNonPublicPeer, a)
			}
			continue
		}
		a = a.Unmap()
		if publichost.IsCloudMetadataAddr(a) {
			if firstReject == nil {
				firstReject = fmt.Errorf("%w: refusing dial to cloud metadata address", politeness.ErrNonPublicPeer)
			}
			continue
		}
		if d.isProxyAuthority(a.String(), strconv.Itoa(port)) {
			if firstReject == nil {
				firstReject = errors.New("socks5: refusing to tunnel to the proxy's own address")
			}
			continue
		}
		if err := d.checkTarget(network, a, port); err != nil {
			if firstReject == nil {
				firstReject = err
			}
			continue
		}
		if attempts >= maxResolvedAttempts {
			break
		}
		attempts++
		conn, err := d.connect(ctx, a.String(), port)
		if err == nil {
			return conn, nil
		}
		dialErrs = append(dialErrs, err)
		if ctx.Err() != nil {
			break
		}
	}
	if len(dialErrs) > 0 {
		return nil, errors.Join(dialErrs...)
	}
	if firstReject != nil {
		return nil, firstReject
	}
	return nil, fmt.Errorf("socks5: no addresses for %s", name)
}

func (d *Dialer) checkTarget(network string, ip netip.Addr, port int) error {
	return d.opts.TargetControl(network, net.JoinHostPort(ip.String(), strconv.Itoa(port)), nil)
}

func sameNormalizedHost(a, b string) bool {
	norm := func(h string) string {
		if ip, ok := publichost.ParseAddrOrLegacy(h); ok {
			return ip.String()
		}
		return publichost.Canonical(h)
	}
	na, nb := norm(a), norm(b)
	return na != "" && na == nb
}

func (d *Dialer) isProxyAuthority(host, port string) bool {
	pHost, pPort, err := net.SplitHostPort(d.proxy.addr)
	if err != nil || port != pPort {
		return false
	}
	return sameNormalizedHost(host, pHost)
}

// connect opens a proxy connection and performs the RFC 1928 / RFC 1929 handshake for host (an IP literal or, for
// socks5h, a domain name) and port.
func (d *Dialer) connect(ctx context.Context, host string, port int) (net.Conn, error) {
	conn, err := d.opts.ProxyDial(ctx, "tcp", d.proxy.addr)
	if err != nil {
		return nil, &proxyDialError{err}
	}
	if conn.RemoteAddr() != nil {
		if rHost, rPort, splitErr := net.SplitHostPort(conn.RemoteAddr().String()); splitErr == nil && rPort == strconv.Itoa(port) && sameNormalizedHost(host, rHost) {
			_ = conn.Close()
			return nil, errors.New("socks5: refusing to tunnel to the proxy's own address")
		}
	}
	deadline := time.Now().Add(d.opts.HandshakeTimeout)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	_ = conn.SetDeadline(deadline)
	// Cancelling ctx mid-handshake unblocks the reads below by moving the deadline into the past.
	stop := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Unix(1, 0)) })
	herr := d.handshake(conn, host, port)
	if !stop() {
		// ctx was cancelled and the deadline poisoned; report the cancellation, not the resulting I/O timeout.
		_ = conn.Close()
		return nil, fmt.Errorf("socks5: proxy handshake: %w", context.Cause(ctx))
	}
	if herr != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("socks5: proxy handshake: %w", withoutAddr(herr))
	}
	_ = conn.SetDeadline(time.Time{})
	return &tunnelConn{Conn: conn, target: targetAddr(net.JoinHostPort(host, strconv.Itoa(port)))}, nil
}

// The proxy address is operator configuration, often on a private network. Connections and errors reach callers (as
// `timing.remoteAddr` and `problem`), so neither may name it.

// tunnelConn reports the tunnelled target as its peer instead of the proxy.
type tunnelConn struct {
	net.Conn
	target targetAddr
}

func (c *tunnelConn) RemoteAddr() net.Addr { return c.target }

func (c *tunnelConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	return n, c.hideProxy(err)
}

func (c *tunnelConn) Write(b []byte) (int, error) {
	n, err := c.Conn.Write(b)
	return n, c.hideProxy(err)
}

func (c *tunnelConn) Close() error {
	return c.hideProxy(c.Conn.Close())
}

func (c *tunnelConn) SetDeadline(t time.Time) error {
	return c.hideProxy(c.Conn.SetDeadline(t))
}

func (c *tunnelConn) SetReadDeadline(t time.Time) error {
	return c.hideProxy(c.Conn.SetReadDeadline(t))
}

func (c *tunnelConn) SetWriteDeadline(t time.Time) error {
	return c.hideProxy(c.Conn.SetWriteDeadline(t))
}

// hideProxy replaces both socket addresses in a read or write error with the target.
func (c *tunnelConn) hideProxy(err error) error {
	if err == nil || errors.Is(err, io.EOF) {
		return err
	}
	var op *net.OpError
	if errors.As(err, &op) {
		return &net.OpError{Op: op.Op, Net: op.Net, Addr: c.target, Err: withoutAddr(op.Err)}
	}
	return withoutAddr(err)
}

// CloseWrite half-closes the connection when the underlying one can.
func (c *tunnelConn) CloseWrite() error {
	if hc, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return c.hideProxy(hc.CloseWrite())
	}
	return c.Close()
}

type targetAddr string

func (targetAddr) Network() string  { return "tcp" }
func (a targetAddr) String() string { return string(a) }

// proxyDialError hides the proxy address in its text and still unwraps to the original error.
type proxyDialError struct{ err error }

func (e *proxyDialError) Error() string { return "socks5: dial proxy: " + withoutAddr(e.err).Error() }
func (e *proxyDialError) Unwrap() error { return e.err }

// withoutAddr returns the cause inside a net.OpError, DNS error, or AddrError, whose own text names the proxy.
func withoutAddr(err error) error {
	var op *net.OpError
	if errors.As(err, &op) && op.Err != nil {
		err = op.Err
	}
	var dns *net.DNSError
	if errors.As(err, &dns) {
		return errors.New("proxy hostname lookup failed")
	}
	var ae *net.AddrError
	if errors.As(err, &ae) {
		if ae.Err != "" {
			return errors.New(ae.Err)
		}
		return errors.New("invalid proxy address")
	}
	return err
}

const (
	socksVersion       = 0x05
	methodNoAuth       = 0x00
	methodUserPass     = 0x02
	methodNoAcceptable = 0xFF
	userPassVersion    = 0x01
	cmdConnect         = 0x01
	atypIPv4           = 0x01
	atypDomain         = 0x03
	atypIPv6           = 0x04
)

func (d *Dialer) handshake(conn net.Conn, host string, port int) error {
	method := byte(methodNoAuth)
	if d.proxy.hasAuth {
		method = methodUserPass
	}
	if _, err := conn.Write([]byte{socksVersion, 1, method}); err != nil {
		return fmt.Errorf("write greeting: %w", err)
	}
	var reply [2]byte
	if _, err := io.ReadFull(conn, reply[:]); err != nil {
		return fmt.Errorf("read method selection: %w", err)
	}
	if reply[0] != socksVersion {
		return fmt.Errorf("proxy answered with SOCKS version %d", reply[0])
	}
	switch reply[1] {
	case methodNoAcceptable:
		if d.proxy.hasAuth {
			return errors.New("proxy rejected username/password authentication method")
		}
		return errors.New("proxy requires authentication; add user:pass@ to the proxy URL")
	case method:
	default:
		return fmt.Errorf("proxy selected unoffered auth method 0x%02x", reply[1])
	}
	if method == methodUserPass {
		msg := make([]byte, 0, 3+len(d.proxy.user)+len(d.proxy.pass))
		msg = append(msg, userPassVersion, byte(len(d.proxy.user)))
		msg = append(msg, d.proxy.user...)
		msg = append(msg, byte(len(d.proxy.pass)))
		msg = append(msg, d.proxy.pass...)
		_, err := conn.Write(msg)
		clear(msg)
		if err != nil {
			return fmt.Errorf("write credentials: %w", err)
		}
		if _, err := io.ReadFull(conn, reply[:]); err != nil {
			return fmt.Errorf("read auth status: %w", err)
		}
		if reply[0] != userPassVersion {
			return fmt.Errorf("proxy answered with auth version %d", reply[0])
		}
		if reply[1] != 0x00 {
			// Never echo the credentials.
			return errors.New("proxy authentication failed")
		}
	}

	req := []byte{socksVersion, cmdConnect, 0x00}
	if ip, err := netip.ParseAddr(host); err == nil {
		if ip.Is4() {
			req = append(req, atypIPv4)
		} else {
			req = append(req, atypIPv6)
		}
		req = append(req, ip.AsSlice()...)
	} else {
		if len(host) > 255 {
			return errors.New("target hostname too long for SOCKS5")
		}
		req = append(req, atypDomain, byte(len(host)))
		req = append(req, host...)
	}
	req = append(req, byte(port>>8), byte(port))
	if _, err := conn.Write(req); err != nil {
		return fmt.Errorf("write connect request: %w", err)
	}

	var hdr [4]byte
	if _, err := io.ReadFull(conn, hdr[:]); err != nil {
		return fmt.Errorf("read connect reply: %w", err)
	}
	if hdr[0] != socksVersion {
		return fmt.Errorf("proxy answered with SOCKS version %d", hdr[0])
	}
	if hdr[1] != 0x00 {
		return fmt.Errorf("proxy refused CONNECT: %s", replyText(hdr[1]))
	}
	var skip int
	switch hdr[3] {
	case atypIPv4:
		skip = 4
	case atypIPv6:
		skip = 16
	case atypDomain:
		var l [1]byte
		if _, err := io.ReadFull(conn, l[:]); err != nil {
			return fmt.Errorf("read bound address: %w", err)
		}
		skip = int(l[0])
	default:
		return fmt.Errorf("proxy returned unknown address type 0x%02x", hdr[3])
	}
	// Bound address + 2-byte port. Discard it: it is the proxy's outbound socket, not the target.
	if _, err := io.CopyN(io.Discard, conn, int64(skip+2)); err != nil {
		return fmt.Errorf("read bound address: %w", err)
	}
	return nil
}

func replyText(code byte) string {
	switch code {
	case 0x01:
		return "general SOCKS server failure"
	case 0x02:
		return "connection not allowed by ruleset"
	case 0x03:
		return "network unreachable"
	case 0x04:
		return "host unreachable"
	case 0x05:
		return "connection refused"
	case 0x06:
		return "TTL expired"
	case 0x07:
		return "command not supported"
	case 0x08:
		return "address type not supported"
	default:
		return fmt.Sprintf("reply code 0x%02x", code)
	}
}

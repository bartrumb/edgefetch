// Package socks5 is EdgeFetch's in-repo SOCKS5 egress client (RFC 1928 CONNECT with RFC 1929 username/password
// authentication). It exists so crawl traffic can leave through an operator's SOCKS proxy without weakening the
// dial-time SSRF guard and without adding `golang.org/x/net/proxy` to `go.mod`.
//
// # Why not net/http's built-in SOCKS support
//
// `http.Transport.Proxy` with a `socks5://` URL treats `socks5` exactly like `socks5h`: it always sends the hostname
// to the proxy. The `net.Dialer.Control` hook (`politeness.RejectNonPublicPeer`) then only sees the proxy's IP, so
// the target is never checked, and a LAN or loopback proxy would itself be refused. EdgeFetch transports therefore
// keep `Proxy: nil` and use [Dialer.DialContext] as their `DialContext` instead.
//
// # SSRF model
//
//   - `socks5://` resolves the target locally, runs the target policy on each `ip:port`, and sends the proxy the
//     exact IP that passed. The proxy never resolves anything, so there is no rebinding window.
//   - `socks5h://` sends hostnames to the proxy (no local DNS lookup or leak). IP-literal targets are still checked,
//     and local-only names (`localhost`, `*.local`, `*.internal`, `*.home.arpa`, single-label) are refused, but a
//     public name that resolves to a private address at the proxy cannot be detected by EdgeFetch. Pair `socks5h`
//     with egress filtering on the proxy host, or use `socks5` where SSRF guarantees matter most.
//   - The proxy address is operator configuration and is dialed without the public-peer check, so it may be on the
//     LAN or loopback. Only SOCKS handshakes are sent to it, and a target equal to its own authority is refused.
//
// [Proxy] masks credentials in every formatting path (String, GoString, LogValue), and parse errors never echo the
// input URL.
package socks5

// Package socks5 implements an in-repo SOCKS5 egress client (RFC 1928 CONNECT with RFC 1929
// username/password authentication) so crawl traffic can leave through an operator's SOCKS proxy
// without weakening the dial-time address check or adding external dependencies.
//
// # Why not net/http's built-in SOCKS support
//
// `http.Transport.Proxy` with a `socks5://` URL sends the hostname straight to the proxy, just
// like `socks5h://`. The `net.Dialer.Control` hook (`politeness.RejectNonPublicPeer`) then sees
// only the proxy's IP, so the target address is never checked and a LAN or loopback proxy would
// be refused. EdgeFetch transports therefore keep `Proxy: nil` and pass [Dialer.DialContext] as
// their `DialContext`.
//
// # Address checks
//
//   - `socks5://` resolves the target locally, checks each resolved `ip:port` against the target
//     policy, and sends the proxy the approved IP. The proxy never resolves the name, leaving no
//     DNS-rebinding window.
//   - `socks5h://` sends the hostname to the proxy so no local DNS lookup leaks. IP literals and
//     local names (`localhost`, `*.local`, `*.internal`, `*.home.arpa`, single-label hosts) are
//     still refused, but EdgeFetch cannot inspect the IP resolved at the proxy; pair `socks5h`
//     with egress filtering on the proxy host, or use `socks5` when local checks matter most.
//   - The proxy address comes from operator config and skips the public-peer check so LAN and
//     loopback proxies work. Only SOCKS handshakes go to it, and targeting the proxy's own
//     authority is refused.
//
// [Proxy] masks credentials in `String`, `GoString`, and `LogValue`, and parse errors never echo
// the raw URL.
package socks5

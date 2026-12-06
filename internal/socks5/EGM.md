# socks5

## Overview
Package `socks5` is a small RFC 1928 / RFC 1929 SOCKS5 CONNECT client used as the crawl transport's `DialContext` when an egress proxy is configured (`--proxy=` / `EDGEFETCH_PROXY_URL`). It keeps the dial-time SSRF guard by checking every target before it is handed to the proxy.

## Interface
- `[proxy.go:Parse]`: `func Parse(raw string) (*Proxy, error)` — accepts `socks5://` and `socks5h://` with optional `user[:pass]@` and default port `1080`; rejects other schemes, paths, queries and fragments.
- `[proxy.go:Proxy]`: `RemoteDNS`, `Addr`, `HasAuth`, `Scheme`, `Redacted`, `String`, `GoString`, `LogValue`.
- `[dialer.go:Options]`, `[dialer.go:NewDialer]`, `[dialer.go:Dialer.DialContext]`: `http.Transport.DialContext`-compatible tunnelling dialer. `Options.TargetControl` reuses a `net.Dialer.Control` hook (default `politeness.RejectNonPublicPeer`).
- `[dialer.go:ErrLocalHostname]`: returned when `socks5h` targets a local-only hostname.
- `[socks5test/server.go:Server]`: in-process SOCKS5 server for tests (records CONNECT requests; optional auth, fixed reply code, stall).

## Invariants
- `[dialer.go:Dialer.DialContext]`: every IP-literal target, and every locally resolved address for `socks5`, passes `TargetControl` before any byte reaches the proxy; `socks5` sends the proxy the checked IP (ATYP IPv4/IPv6), never the hostname.
- `[dialer.go:isLocalOnlyHostname]`: `socks5h` refuses `localhost`, `*.localhost`, `*.local`, `*.internal`, `*.home.arpa`, `*.lan`, `*.intranet`, `*.localdomain` and single-label names unless `Options.AllowLocalHostnames` is set (`--allow-private`).
- `[dialer.go:Dialer.isProxyAuthority]`: a target equal to the proxy's own `host:port` is refused.
- `[dialer.go:Dialer.connect]`: the handshake is bounded by `HandshakeTimeout` (default 10s) and the caller's context; cancellation is reported as the context error.
- `[proxy.go:Parse]`, `[proxy.go:Proxy.redacted]`, `[dialer.go:Dialer.handshake]`: credentials never appear in errors, logs or `fmt` output; the RFC 1929 request buffer is cleared after it is written.

## Side Effects
- `[dialer.go:Dialer.connect]`: opens one TCP connection to the configured proxy per dial.
- `[dialer.go:Dialer.dialResolved]`: performs a local DNS lookup for `socks5` (not `socks5h`) and tries at most 3 public addresses.

## Verification
- Run: `go test -race ./internal/socks5/... ./cmd/edgefetch -run 'Proxy|Egress|SOCKS' ./internal/browser -run SOCKS5`

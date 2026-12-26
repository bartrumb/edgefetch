// Package ws wraps `github.com/coder/websocket` (EdgeFetch's sole external Go dependency) in a
// hardened outbound WebSocket client for worker nodes.
//
//   - Pins ALPN to `http/1.1` because RFC 6455 `Upgrade: websocket` handshakes do not run over
//     HTTP/2.
//   - Pins classic ECDHE curves ([ClassicTLSConfig]) so oversized post-quantum `ClientHello`
//     packets do not split across packets and get dropped by residential routers or tunnels.
//   - Ignores ambient `HTTP_PROXY` / `HTTPS_PROXY` variables (`Proxy: nil`) and refuses HTTP
//     redirects so `Authorization: Bearer` tokens cannot leak to another host.
//   - Disables `permessage-deflate` compression (`CompressionDisabled`) to avoid per-connection
//     decompression memory and amplification risk, and caps inbound frames at 1 MiB.
package ws

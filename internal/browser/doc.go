// Package browser drives a headless Chromium process over the Chrome DevTools Protocol (CDP)
// while routing every subresource TCP socket through a loopback CONNECT proxy that blocks
// non-public addresses.
//
// # OS Process Sandbox
//
// Chromium's OS sandbox (AppContainer on Windows, Seatbelt on macOS, and namespaces with
// seccomp-bpf on Linux) is enabled by default. On Linux, [Renderer.ProbeStartup] and
// `ensureBrowser` check whether the host allows the sandbox first. When container profiles,
// `NO_NEW_PRIVS`, or restricted user namespaces block it, rendering stays off
// (`Available() == false`) unless `EDGEFETCH_ALLOW_NO_SANDBOX=1` permits running without it;
// `EDGEFETCH_REQUIRE_BROWSER_SANDBOX` overrides that opt-out. [Renderer.BrowserInfo] reports the
// browser version and sandbox state (`"on"`, `"off"`, or `"unknown"`).
//
// # Cookie Consent Banners
//
// After a page loads (and only when it is not a challenge page), the renderer closes a cookie
// consent banner the privacy-preserving way: it presses the "reject" or "necessary only" control
// of a known consent tool (OneTrust, Cookiebot, Didomi, Quantcast, Usercentrics, and others) or
// a generic one inside a cookie/consent container. It never presses an "accept" control; a
// banner with no reject control has its container removed instead, which gives no consent
// either. Set `EDGEFETCH_CONSENT_BANNERS=off` at startup to leave banners alone.
//
// # Network Isolation
//
// Page JavaScript can try to reach private addresses, cloud metadata endpoints
// (`169.254.169.254`), or DNS-rebinding hosts. EdgeFetch starts Chromium with
// `--proxy-server=http://127.0.0.1:<port>`, `--proxy-bypass-list=<-loopback>`, and
// `--host-resolver-rules="MAP * ~NOTFOUND , EXCLUDE 127.0.0.1"`, disabling Chromium's built-in
// DNS so every connection goes through [SSRFProxy]:
//
//  1. Plain-HTTP proxy requests (`GET http://...`) get `403 Forbidden`; only `CONNECT host:443`
//     tunnels are allowed.
//  2. Target hosts are checked against the caller's URL policy, refusing non-443 ports, IP
//     literals, and the node's own hub.
//  3. Outbound TCP dials attach `politeness.RejectNonPublicPeer` (`net.Dialer.Control`) so
//     private, loopback, link-local, CGNAT, NAT64, and IPv6 transition targets fail before SYN.
//  4. Challenge documents are refused at the response stage before page scripts run, and rendered
//     DOMs are checked via `extract.DetectRenderedChallenge`; CAPTCHAs and bot checks return
//     [ErrChallengeDetected] immediately and are never clicked through or waited out.
package browser

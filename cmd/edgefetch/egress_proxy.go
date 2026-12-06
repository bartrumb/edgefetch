package main

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"strings"
	"syscall"

	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/politeness"
	"github.com/bartrumb/edgefetch/v2/internal/socks5"
)

// Egress SOCKS5 proxy configuration.
//
// `--proxy=socks5h://user:pass@host:1080` (or EDGEFETCH_PROXY_URL) tunnels origin fetches and headless-browser
// tunnels through one SOCKS5 proxy. The flag wins over the env var. Only crawl egress is proxied: Hub WebSockets,
// OTLP export, update checks and MCP federation keep dialing directly.
const (
	proxyFlagPrefix = "--proxy="
	proxyEnvVar     = "EDGEFETCH_PROXY_URL"
)

// splitProxyFlag removes every `--proxy=URL` argument from args (so subcommand parsers never see it) and returns the
// last value given. The input slice is not modified.
func splitProxyFlag(args []string) ([]string, string) {
	var (
		out []string
		val string
		hit bool
	)
	for i, a := range args {
		if strings.HasPrefix(a, proxyFlagPrefix) {
			if !hit {
				out = append(make([]string, 0, len(args)), args[:i]...)
				hit = true
			}
			val = strings.TrimSpace(strings.TrimPrefix(a, proxyFlagPrefix))
			continue
		}
		if hit {
			out = append(out, a)
		}
	}
	if !hit {
		return args, ""
	}
	return out, val
}

// resolveEgressProxy parses the proxy from flagVal, falling back to EDGEFETCH_PROXY_URL. It returns (nil, nil) when
// neither is set. Errors name the source but never echo the URL, which may hold credentials.
func resolveEgressProxy(flagVal string, getenv func(string) string) (*socks5.Proxy, error) {
	raw, src := strings.TrimSpace(flagVal), "--proxy"
	if raw == "" && getenv != nil {
		raw, src = strings.TrimSpace(getenv(proxyEnvVar)), proxyEnvVar
	}
	if raw == "" {
		return nil, nil
	}
	p, err := socks5.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", src, err)
	}
	return p, nil
}

// egressTargetControl returns the same dial-time target policy the direct transport would attach to
// `net.Dialer.Control`: strict public-only by default, or the hub-authority block list under --allow-private.
func egressTargetControl(allowPrivate bool, hubURLs []string) func(network, address string, c syscall.RawConn) error {
	if allowPrivate {
		return newAgentPrivateControl(hubURLs)
	}
	return politeness.RejectNonPublicPeer
}

// applyEgressProxy rewires tr to tunnel every crawl dial through p. The target policy is unchanged: each target is
// checked by egressTargetControl before the proxy is asked to reach it. A nil p or tr leaves tr untouched.
func applyEgressProxy(tr *http.Transport, p *socks5.Proxy, allowPrivate bool, hubURLs []string) {
	if tr == nil || p == nil {
		return
	}
	d := socks5.NewDialer(p, socks5.Options{
		TargetControl:       egressTargetControl(allowPrivate, hubURLs),
		AllowLocalHostnames: allowPrivate,
	})
	tr.Proxy = nil // Never combine with net/http's own proxy support; it would bypass the target check.
	tr.DialContext = d.DialContext
}

// browserEgressDial returns the upstream dialer for the headless browser's loopback CONNECT tunnel, or nil for the
// default direct dialer. The browser stays public-only even under --allow-private, as it does without a proxy.
func browserEgressDial(p *socks5.Proxy) func(ctx context.Context, network, addr string) (net.Conn, error) {
	if p == nil {
		return nil
	}
	return socks5.NewDialer(p, socks5.Options{}).DialContext
}

// attachBrowserEgress points c's headless browser at p (no-op when p is nil).
func attachBrowserEgress(c *crawl.Crawler, p *socks5.Proxy) {
	if c == nil || p == nil {
		return
	}
	c.SetBrowserUpstreamDial(browserEgressDial(p))
}

// egressProxyLabel is the log-safe description of the egress path.
func egressProxyLabel(p *socks5.Proxy) string {
	if p == nil {
		return "direct"
	}
	return p.Redacted()
}

// resolveProxy fills d.proxy once from flagVal or the environment.
func (d *cliDeps) resolveProxy(flagVal string) error {
	if d.proxyResolved {
		return nil
	}
	p, err := resolveEgressProxy(flagVal, d.getenv)
	if err != nil {
		return err
	}
	d.proxy, d.proxyResolved = p, true
	return nil
}

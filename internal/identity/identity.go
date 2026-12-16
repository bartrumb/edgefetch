// Package identity defines the coherent per-request fingerprint bundle shared by the headless browser
// renderer, the WAF/rate-limit retry loop, and the egress proxy pool.
//
// A bot detector correlates everything it can observe across requests: the network exit, the TLS
// stack, the User-Agent, the language, the viewport, and the deterministic noise used for canvas/font
// reads. Rotating only one of these (e.g. swapping the IP while keeping the same UA and TLS profile)
// is itself a detection signal. Identity is therefore treated as an indivisible unit: every field must
// rotate together.
//
// # Opt-in gate
//
// Identity rotation and proxy egress are anti-bot *evasion* and are therefore gated behind an explicit
// operator opt-in (EDGEFETCH_EVASION=1, off by default). Nothing in this package performs evasion on its
// own; it only provides the rotation primitives the crawl layer drives once the operator has opted in.
// It must never bypass robots.txt, Content-Signal, HTTP 402 non-payment, or the SSRF target allowlist:
// the egress proxy is a transport *upstream* of the SSRF target check, never a replacement for it.
package identity

import (
	"math/rand"
	"sync"
)

// Proxy is a single egress proxy exit. URL is "http://host:port" or "socks5://host:port".
// User/Pass are optional credentials for authenticated proxies.
type Proxy struct {
	URL  string
	User string
	Pass string
}

// Identity is a coherent fingerprint bundle. Everything a detector can correlate across requests
// lives here: network exit, TLS stack, User-Agent, language, viewport, and the seed used for
// deterministic canvas/font noise.
type Identity struct {
	Name           string
	UserAgent      string
	AcceptLanguage string
	TLSProfile     string // e.g. "chrome_133", "firefox_135" — maps to a real browser ClientHello profile
	Platform       string // "Win32", "MacIntel", "Linux x86_64"
	ViewportWidth  int
	ViewportHeight int
	CanvasSeed     string // deterministic per identity; never randomized per page
	Proxy          Proxy
}

// Defaults fills unset optional fields so an Identity is always internally consistent. It never
// mutates explicitly-set values, so callers control UA/language/platform/viewport precisely.
func (id Identity) Defaults() Identity {
	out := id
	if out.Name == "" {
		out.Name = out.UserAgent
	}
	if out.AcceptLanguage == "" {
		out.AcceptLanguage = "en-US,en;q=0.9"
	}
	if out.Platform == "" {
		out.Platform = "Win32"
	}
	if out.ViewportWidth <= 0 {
		out.ViewportWidth = 1920
	}
	if out.ViewportHeight <= 0 {
		out.ViewportHeight = 1080
	}
	if out.CanvasSeed == "" {
		out.CanvasSeed = out.Name
	}
	return out
}

// Pool is a simple round-robin identity pool. Callers that need weighted or health-aware selection
// should wrap Next rather than mutate the pool.
type Pool struct {
	mu         sync.Mutex
	identities []Identity
	idx        int
}

// NewPool builds a pool from the given identities. Empty identities are dropped.
func NewPool(ids ...Identity) *Pool {
	p := &Pool{}
	for _, id := range ids {
		if id.Name == "" && id.UserAgent == "" {
			continue
		}
		p.identities = append(p.identities, id)
	}
	return p
}

// Next returns the next identity in round-robin order. When the pool is empty it returns a zero
// Identity so callers can branch on pool availability without panicking.
func (p *Pool) Next() Identity {
	if p == nil {
		return Identity{}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.identities) == 0 {
		return Identity{}
	}
	id := p.identities[p.idx%len(p.identities)]
	p.idx++
	return id
}

// Peek returns the next identity without advancing the round-robin cursor. It is useful for reading
// a stable default (e.g. the TLS profile) without disturbing the rotation sequence.
func (p *Pool) Peek() Identity {
	if p == nil {
		return Identity{}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.identities) == 0 {
		return Identity{}
	}
	return p.identities[p.idx%len(p.identities)]
}

// Len reports the number of identities in the pool.
func (p *Pool) Len() int {
	if p == nil {
		return 0
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.identities)
}

// RandJitter returns a duration in [base, base*1.5) for exponential-backoff jitter. A non-positive
// base returns 0.
func RandJitter(base int64) int64 {
	if base <= 0 {
		return 0
	}
	return base + rand.Int63n(base/2+1)
}

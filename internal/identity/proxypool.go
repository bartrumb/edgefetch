package identity

import (
	"errors"
	"sync"
	"time"
)

// ProxyPool tracks egress-proxy health so a dead or burned exit is not handed out again until its
// cooldown elapses. It is rotation-only: it has no opinion about whether a request succeeded beyond
// the ReportSuccess/ReportFailure feedback the caller supplies.
type ProxyPool struct {
	mu      sync.Mutex
	proxies []Proxy
	health  map[string]proxyHealth
	cursor  int
}

type proxyHealth struct {
	failures int
	until    time.Time // cooldown deadline; zero when healthy
}

// NewProxyPool builds a pool from the given proxies. Empty URLs are dropped.
func NewProxyPool(proxies ...Proxy) *ProxyPool {
	p := &ProxyPool{health: make(map[string]proxyHealth)}
	for _, pr := range proxies {
		if pr.URL == "" {
			continue
		}
		p.proxies = append(p.proxies, pr)
	}
	return p
}

// ErrNoHealthyProxy is returned when every proxy in the pool is in cooldown or the pool is empty.
var ErrNoHealthyProxy = errors.New("no healthy proxy available")

// Len reports the number of proxies in the pool.
func (p *ProxyPool) Len() int {
	if p == nil {
		return 0
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.proxies)
}

// Next returns the next proxy not in cooldown. It advances the cursor even when it skips a burned
// exit so successive calls distribute across distinct proxies.
func (p *ProxyPool) Next() (Proxy, error) {
	if p == nil {
		return Proxy{}, ErrNoHealthyProxy
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.proxies) == 0 {
		return Proxy{}, ErrNoHealthyProxy
	}
	now := time.Now()
	for i := 0; i < len(p.proxies); i++ {
		idx := (p.cursor + i) % len(p.proxies)
		pr := p.proxies[idx]
		if p.health[pr.URL].until.After(now) {
			continue
		}
		p.cursor = (idx + 1) % len(p.proxies)
		return pr, nil
	}
	return Proxy{}, ErrNoHealthyProxy
}

// ReportFailure puts a proxy into cooldown. Cooldown scales with consecutive failures: 30s, 60s,
// 120s, capped at 10m.
func (p *ProxyPool) ReportFailure(proxyURL string) {
	if p == nil || proxyURL == "" {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	h := p.health[proxyURL]
	h.failures++
	cooldown := time.Duration(30<<uint(h.failures-1)) * time.Second
	if cooldown > 10*time.Minute {
		cooldown = 10 * time.Minute
	}
	h.until = time.Now().Add(cooldown)
	p.health[proxyURL] = h
}

// ReportSuccess clears a proxy's failure streak and cooldown.
func (p *ProxyPool) ReportSuccess(proxyURL string) {
	if p == nil || proxyURL == "" {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.health, proxyURL)
}

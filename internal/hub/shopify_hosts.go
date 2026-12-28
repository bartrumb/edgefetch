package hub

import (
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

const (
	maxLearnedShopifyHosts = 2048
	learnedShopifyHostTTL  = 24 * time.Hour
)

type learnedShopifyHostEntry struct {
	preferredHost string
	expiresAt     time.Time
}

// shopifyHostCache remembers custom-domain storefronts already confirmed to run Shopify so subsequent
// product and collection scrapes on the same warm node/hub resolve directly via 1-hop .js/.json twins.
type shopifyHostCache struct {
	mu      sync.Mutex
	entries map[string]learnedShopifyHostEntry
	max     int
	ttl     time.Duration
}

func newShopifyHostCache() *shopifyHostCache {
	return &shopifyHostCache{
		entries: make(map[string]learnedShopifyHostEntry),
		max:     maxLearnedShopifyHosts,
		ttl:     learnedShopifyHostTTL,
	}
}

func (c *shopifyHostCache) remember(rawHost string, now time.Time) {
	if c == nil {
		return
	}
	host := strings.TrimRight(strings.ToLower(strings.TrimSpace(rawHost)), ".")
	canon := extract.CanonicalShopHost(host)
	if canon == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.entries[canon]; !exists && len(c.entries) >= c.max {
		for k, v := range c.entries {
			if !now.Before(v.expiresAt) {
				delete(c.entries, k)
			}
		}
		for len(c.entries) >= c.max {
			var oldestKey string
			var oldestExp time.Time
			for k, v := range c.entries {
				if oldestKey == "" || v.expiresAt.Before(oldestExp) {
					oldestKey, oldestExp = k, v.expiresAt
				}
			}
			if oldestKey == "" {
				break
			}
			delete(c.entries, oldestKey)
		}
	}
	c.entries[canon] = learnedShopifyHostEntry{
		preferredHost: host,
		expiresAt:     now.Add(c.ttl),
	}
}

func (c *shopifyHostCache) preferredHost(rawHost string, now time.Time) (string, bool) {
	if c == nil {
		return "", false
	}
	canon := extract.CanonicalShopHost(rawHost)
	if canon == "" {
		return "", false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[canon]
	if !ok {
		return "", false
	}
	if !now.Before(entry.expiresAt) {
		delete(c.entries, canon)
		return "", false
	}
	return entry.preferredHost, true
}

func (h *RouteHandler) rememberShopifyURL(rawURL string) {
	if h == nil || h.shopHosts == nil {
		return
	}
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Scheme != "https" {
		return
	}
	h.shopHosts.remember(u.Hostname(), h.now())
}

func (h *RouteHandler) learnedShopifyPreferredHost(rawURL string) (string, bool) {
	if h == nil || h.shopHosts == nil {
		return "", false
	}
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Scheme != "https" {
		return "", false
	}
	return h.shopHosts.preferredHost(u.Hostname(), h.now())
}

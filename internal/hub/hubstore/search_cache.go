package hubstore

import (
	"sync"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/websearch"
)

// searchCacheMaxEntries bounds the self-hosted hub's in-memory provider-list cache.
const searchCacheMaxEntries = 2_000

type cachedList struct {
	items   []websearch.Item
	created time.Time
	expires time.Time
}

// searchCache keeps each provider's list per cache identity (websearch.CacheMaterial) until its class lifetime ends.
var searchCache = struct {
	mu      sync.Mutex
	entries map[string]cachedList
}{entries: map[string]cachedList{}}

// cacheGet returns a provider list no older than maxAge and not expired.
func cacheGet(key string, maxAge time.Duration, now time.Time) ([]websearch.Item, bool) {
	searchCache.mu.Lock()
	defer searchCache.mu.Unlock()
	e, ok := searchCache.entries[key]
	if !ok || now.After(e.expires) || now.Sub(e.created) > maxAge {
		return nil, false
	}
	return e.items, true
}

type cachedFused struct {
	snapshot websearch.FusedCacheSnapshot
	created  time.Time
	expires  time.Time
}

// fusedSearchCache keeps post-rerank fused snapshots until their class lifetime ends.
var fusedSearchCache = struct {
	mu      sync.Mutex
	entries map[string]cachedFused
}{entries: map[string]cachedFused{}}

func fusedCacheGet(key string, maxAge time.Duration, now time.Time) (*websearch.FusedCacheSnapshot, bool) {
	fusedSearchCache.mu.Lock()
	defer fusedSearchCache.mu.Unlock()
	e, ok := fusedSearchCache.entries[key]
	if !ok || now.After(e.expires) || now.Sub(e.created) > maxAge {
		return nil, false
	}
	cp := e.snapshot
	return &cp, true
}

func fusedCachePut(key string, snap websearch.FusedCacheSnapshot, ttl time.Duration, now time.Time) {
	if ttl <= 0 {
		return
	}
	fusedSearchCache.mu.Lock()
	defer fusedSearchCache.mu.Unlock()
	if _, exists := fusedSearchCache.entries[key]; !exists && len(fusedSearchCache.entries) >= searchCacheMaxEntries {
		var oldest string
		var oldestAt time.Time
		for k, e := range fusedSearchCache.entries {
			if oldest == "" || e.expires.Before(oldestAt) {
				oldest, oldestAt = k, e.expires
			}
		}
		delete(fusedSearchCache.entries, oldest)
	}
	fusedSearchCache.entries[key] = cachedFused{snapshot: snap, created: now, expires: now.Add(ttl)}
}

// cachePut stores a list, evicting the entry closest to expiry when full.
func cachePut(key string, items []websearch.Item, ttl time.Duration, now time.Time) {
	if ttl <= 0 {
		return
	}
	searchCache.mu.Lock()
	defer searchCache.mu.Unlock()
	if _, exists := searchCache.entries[key]; !exists && len(searchCache.entries) >= searchCacheMaxEntries {
		var oldest string
		var oldestAt time.Time
		for k, e := range searchCache.entries {
			if oldest == "" || e.expires.Before(oldestAt) {
				oldest, oldestAt = k, e.expires
			}
		}
		delete(searchCache.entries, oldest)
	}
	searchCache.entries[key] = cachedList{items: items, created: now, expires: now.Add(ttl)}
}

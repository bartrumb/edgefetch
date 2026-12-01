package hubstore

import (
	"sync"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/websearch"
)

// searchCacheMaxEntries bounds the self-hosted hub's in-memory provider-list cache.
const searchCacheMaxEntries = 2_000

type cachedList struct {
	hits    []websearch.Hit
	created time.Time
	expires time.Time
}

// searchCache keeps each provider's list per cache identity (websearch.CacheMaterial) until its class lifetime ends.
var searchCache = struct {
	mu      sync.Mutex
	entries map[string]cachedList
}{entries: map[string]cachedList{}}

// cacheGet returns a provider list no older than maxAge and not expired.
func cacheGet(key string, maxAge time.Duration, now time.Time) ([]websearch.Hit, bool) {
	searchCache.mu.Lock()
	defer searchCache.mu.Unlock()
	e, ok := searchCache.entries[key]
	if !ok || now.After(e.expires) || now.Sub(e.created) > maxAge {
		return nil, false
	}
	return e.hits, true
}

// cachePut stores a list, evicting the entry closest to expiry when full.
func cachePut(key string, hits []websearch.Hit, ttl time.Duration, now time.Time) {
	if ttl <= 0 || len(hits) == 0 {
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
	searchCache.entries[key] = cachedList{hits: hits, created: now, expires: now.Add(ttl)}
}

// resetSearchCacheForTests empties the cache.
func resetSearchCacheForTests() {
	searchCache.mu.Lock()
	defer searchCache.mu.Unlock()
	searchCache.entries = map[string]cachedList{}
}

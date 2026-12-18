package hubstore

// resetSearchCacheForTests empties the cache.
func resetSearchCacheForTests() {
	searchCache.mu.Lock()
	defer searchCache.mu.Unlock()
	searchCache.entries = map[string]cachedList{}
}

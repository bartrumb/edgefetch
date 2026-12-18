package websearch

// LoadError reports a broken embedded manifest file (tests assert it is nil).
func LoadError() error {
	loadOnce.Do(load)
	return loadErr
}

package websearch

import (
	"regexp"
	"sync"
)

// lazyRegexp compiles a pattern on first use. The WASM engine has a fixed memory budget at startup
// (hub/test/wasm-memory-budget.test.ts), so package-level regexes must not compile during _initialize.
func lazyRegexp(pattern string) func() *regexp.Regexp {
	return sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(pattern) })
}

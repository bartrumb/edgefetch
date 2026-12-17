// Package all provides the static, init()-free formatter lookup table for site adapter
// and shared formatter sub-packages (`LAYOUT-RFC` §3.1).
//
// Do NOT add `func init()` registration anywhere in this package or its sub-packages:
// WASM startup linear memory operates under a strict 16.00 MiB ceiling, and static map
// literals avoid eager startup heap allocations and keep unused packages linker-prunable.
package all

// FormatterEntry binds a `formatters[].uses` identifier (`shared/<name>` or `self/<fn>`)
// to its compiled Go entry points without `init()` side effects.
type FormatterEntry struct {
	// Uses is the canonical identifier (`shared/<name>`, `engines/<name>`, or `self/<fn>`).
	Uses string
	// PackagePath is the repository-relative directory of the Go package.
	PackagePath string
	// Symbol is the exported Go function name.
	Symbol string
}

// staticRegistry is populated deterministically as shared/self formatter sub-packages are extracted.
var staticRegistry = map[string]FormatterEntry{}

// Lookup returns the registered FormatterEntry for a `uses:` identifier in O(1) time.
func Lookup(uses string) (FormatterEntry, bool) {
	entry, ok := staticRegistry[uses]
	return entry, ok
}

// Len returns the number of statically wired sub-package formatters.
func Len() int {
	return len(staticRegistry)
}

package dsl

import "strings"

// Batch 41 `HTMLTableSpec` multi-table (`allTables`) and spacer-tolerant KV (`slidingPairs`) validation.
const (
	HTMLTableErrSlidingRequiresKV = "slidingPairs requires mode \"kv\""
	HTMLTableErrCSSInvalid        = "css is not a supported CSS selector"
)

// ValidateHTMLTableExt checks `allTables`, `slidingPairs`, and non-empty `css` syntax on an `HTMLTableSpec` (`""` when valid).
// Mirrored by validateHtmlTableExtV2 in hub/scripts/adapter-schema-and-docs.mjs.
func ValidateHTMLTableExt(tb HTMLTableSpec) string {
	if tb.SlidingPairs && tb.Mode != "kv" {
		return HTMLTableErrSlidingRequiresKV
	}
	if s := strings.TrimSpace(tb.CSS); s != "" {
		if len(tb.CSS) > MaxCSSHTMLToMdExcludeSelectorBytes {
			return "css must be <= 256 bytes"
		}
		if _, ok := parseSelectorDOM(tb.CSS); !ok {
			return HTMLTableErrCSSInvalid
		}
	}
	return ""
}

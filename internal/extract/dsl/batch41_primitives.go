package dsl

import "strings"

// Batch 41 & Batch 44 `HTMLTableSpec` multi-table (`allTables`), spacer-tolerant KV (`slidingPairs`),
// minimum column count (`minCols`), per-row first link capture (`rowHrefField`), and `css` syntax validation.
const (
	HTMLTableErrSlidingRequiresKV = "slidingPairs requires mode \"kv\""
	HTMLTableErrMinColsRange      = "minCols must be 0..32"
	HTMLTableErrMinColsKV         = "minCols is not valid with mode \"kv\""
	HTMLTableErrRowHrefKV         = "rowHrefField is not valid with mode \"kv\""
	HTMLTableErrRowHrefIdent      = "rowHrefField must be a 1..64-char ASCII identifier"
	HTMLTableErrCSSInvalid        = "css is not a supported CSS selector"
	HTMLTableErrMinRowsRange      = "minRows must be 0..10"
	HTMLTableErrNthRange          = "nth must be 0..10"
	HTMLTableErrNthAllTables      = "nth cannot be combined with allTables"
	HTMLTableErrWithinFirst       = "withinFirst must list at most 12 supported CSS selectors of 1..256 bytes"
)

// ValidateHTMLTableExt checks `allTables`, `slidingPairs`, `minCols`, `rowHrefField`, and non-empty `css` syntax
// on an `HTMLTableSpec` (`""` when valid). Mirrored by validateHtmlTableExtV2 in hub/scripts/adapter-schema-and-docs.mjs.
func ValidateHTMLTableExt(tb HTMLTableSpec) string {
	if tb.SlidingPairs && tb.Mode != "kv" {
		return HTMLTableErrSlidingRequiresKV
	}
	if tb.MinCols < 0 || tb.MinCols > MaxTableCols {
		return HTMLTableErrMinColsRange
	}
	if tb.MinCols > 0 && tb.Mode == "kv" {
		return HTMLTableErrMinColsKV
	}
	if tb.RowHrefField != "" {
		if tb.Mode == "kv" {
			return HTMLTableErrRowHrefKV
		}
		if !isValidDSLFieldIdent64(tb.RowHrefField) {
			return HTMLTableErrRowHrefIdent
		}
	}
	if tb.MinRows < 0 || tb.MinRows > 10 {
		return HTMLTableErrMinRowsRange
	}
	if tb.Nth < 0 || tb.Nth > 10 {
		return HTMLTableErrNthRange
	}
	if tb.Nth > 0 && tb.AllTables {
		return HTMLTableErrNthAllTables
	}
	if len(tb.WithinFirst) > 12 {
		return HTMLTableErrWithinFirst
	}
	for _, sel := range tb.WithinFirst {
		if strings.TrimSpace(sel) == "" || len(sel) > MaxCSSHTMLToMdExcludeSelectorBytes {
			return HTMLTableErrWithinFirst
		}
		if _, ok := parseSelectorDOM(sel); !ok {
			return HTMLTableErrWithinFirst
		}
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

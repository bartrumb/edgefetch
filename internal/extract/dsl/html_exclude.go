package dsl

import "strconv"

// `cssHtmlToMdExclude`: selectors whose matches are dropped from the `cssHtmlToMd` container before the Markdown
// conversion (readers_html.go innerHTMLExcluding). It lets an adapter keep a broad container such as `main` while
// leaving out the in-page chrome a site puts inside it: "Jump To" menus, share bars, related-link rails.
//
// hub/scripts/adapter-schema-and-docs.mjs mirrors these rules.

const (
	// MaxCSSHTMLToMdExclude bounds how many exclude selectors one var may list.
	MaxCSSHTMLToMdExclude = 16
	// MaxCSSHTMLToMdExcludeSelectorBytes bounds each exclude selector.
	MaxCSSHTMLToMdExcludeSelectorBytes = 256
	// CSSHTMLToMdExcludeErrNoSource rejects `cssHtmlToMdExclude` on a var that converts no HTML container.
	CSSHTMLToMdExcludeErrNoSource = "requires cssHtmlToMd"
)

// ValidateCSSHTMLToMdExclude reports the rule for a var's `cssHtmlToMdExclude`, or "" when it is valid or absent.
func ValidateCSSHTMLToMdExclude(v VarSpec) string {
	return validateHTMLToMdExclude(v.CSSHTMLToMd, v.CSSHTMLToMdExclude)
}

// validateHTMLToMdExclude holds the rule for vars and, since batch 53, for `selectAll` fields.
func validateHTMLToMdExclude(containers, exclude []string) string {
	if exclude == nil {
		return ""
	}
	if len(containers) == 0 {
		return "cssHtmlToMdExclude " + CSSHTMLToMdExcludeErrNoSource
	}
	if len(exclude) == 0 || len(exclude) > MaxCSSHTMLToMdExclude {
		return "cssHtmlToMdExclude must list 1.." + strconv.Itoa(MaxCSSHTMLToMdExclude) + " selectors"
	}
	for i, sel := range exclude {
		if sel == "" || len(sel) > MaxCSSHTMLToMdExcludeSelectorBytes {
			return "cssHtmlToMdExclude[" + strconv.Itoa(i) + "] must be 1.." + strconv.Itoa(MaxCSSHTMLToMdExcludeSelectorBytes) + " bytes"
		}
		if _, ok := parseSelectorDOM(sel); !ok {
			return "cssHtmlToMdExclude[" + strconv.Itoa(i) + "] is not a supported CSS selector"
		}
	}
	return ""
}

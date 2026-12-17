package dsl

import "strings"

// Batch 25 `preferWhere` extension (`when` condition + `fallbackFirst`) shared validation messages.
const (
	PreferWhereErrMatcher      = "requires either when or both path and equals"
	PreferWhereErrWhenConflict = "when cannot be combined with path, equals or fallbackEquals"
	PreferWhereErrFallback     = "fallbackFirst cannot be combined with fallbackEquals or fallbackLast"
)

// ValidatePreferWhere checks a var's `preferWhere` spec and returns "" when valid.
// Mirrored by validatePreferWhereV2 in hub/scripts/adapter-schema-and-docs.mjs.
func ValidatePreferWhere(pw *PreferWhereSpec) string {
	if pw == nil {
		return ""
	}
	if pw.FallbackFirst && (pw.FallbackEquals != "" || pw.FallbackLast) {
		return "preferWhere: " + PreferWhereErrFallback
	}
	if pw.When != nil {
		if pw.Path != "" || pw.Equals != "" || pw.FallbackEquals != "" {
			return "preferWhere: " + PreferWhereErrWhenConflict
		}
		if err := ValidateConditionTree(*pw.When, true); err != nil {
			return "preferWhere.when: " + err.Error()
		}
		return ""
	}
	if strings.TrimSpace(pw.Path) == "" || pw.Equals == "" {
		return "preferWhere: " + PreferWhereErrMatcher
	}
	return ""
}

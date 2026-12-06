package dsl

import (
	"strconv"
	"strings"
)

// MaxPlainFieldChars caps the P29 `plainField` step's maxChars.
const MaxPlainFieldChars = 32_000

// evalPlainFieldStep runs the P29 `plainField` step: SanitizerHooks.SanitizePlainField when wired, else the DSL's
// own tag strip + entity decode + whitespace collapse, capped at maxChars runes.
func evalPlainFieldStep(in string, maxChars int, hooks *SanitizerHooks) string {
	if strings.TrimSpace(in) == "" {
		return ""
	}
	if maxChars <= 0 || maxChars > MaxPlainFieldChars {
		maxChars = MaxPlainFieldChars
	}
	if hooks != nil && hooks.SanitizePlainField != nil {
		return hooks.SanitizePlainField(in, maxChars)
	}
	s := stripTagsInlineLinear(stripInvisibleSmugglingChars(in))
	if r := []rune(s); len(r) > maxChars {
		s = strings.TrimSpace(string(r[:maxChars]))
	}
	return s
}

// ValidateTextSanitizeStep checks the P29 step options and returns "" or a short reason.
func ValidateTextSanitizeStep(st StepSpec) string {
	if st.NoImages && st.Op != "htmlToMd" {
		return "noImages applies only to op htmlToMd"
	}
	if st.Op == "plainField" && (st.MaxChars < 1 || st.MaxChars > MaxPlainFieldChars) {
		return "plainField requires maxChars 1.." + strconv.Itoa(MaxPlainFieldChars)
	}
	return ""
}

// ValidateFallbackUnlessVars checks P27 `guard.fallbackUnlessVars`: the spec must declare a fallback and every
// listed var, and a name may appear once. It returns "" or a short reason.
func ValidateFallbackUnlessVars(spec Spec) string {
	if spec.Guard == nil || len(spec.Guard.FallbackUnlessVars) == 0 {
		return ""
	}
	if spec.Fallback == nil {
		return "guard.fallbackUnlessVars requires a fallback"
	}
	if len(spec.Guard.FallbackUnlessVars) > 16 {
		return "guard.fallbackUnlessVars allows at most 16 vars"
	}
	seen := make(map[string]bool, len(spec.Guard.FallbackUnlessVars))
	for _, name := range spec.Guard.FallbackUnlessVars {
		if _, ok := spec.Vars[name]; !ok {
			return "guard.fallbackUnlessVars names undeclared var " + strconv.Quote(name)
		}
		if seen[name] {
			return "guard.fallbackUnlessVars repeats " + strconv.Quote(name)
		}
		seen[name] = true
	}
	return ""
}

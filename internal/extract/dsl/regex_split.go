package dsl

import (
	"strconv"
	"strings"
)

// PRIMITIVES-RFC P33 `regexSplit` bounds.
const (
	// MaxRegexSplitParts caps `regexSplit.limit`, the most parts one split yields.
	MaxRegexSplitParts = 64
	// MaxRegexSplitInputBytes caps the expanded template a split reads; a longer value splits into nothing.
	MaxRegexSplitInputBytes = MaxRegexInputBytes
	// MaxRegexSplitTemplateBytes caps the `regexSplit.template` source.
	MaxRegexSplitTemplateBytes = 512
)

// RegexSplitSpec (PRIMITIVES-RFC P33) is a `VarSpec` element source for `each`: Template is expanded against the
// vars, then split on the RE2 separator Pattern into at most Limit parts, exactly as Go's regexp.Split(s, Limit)
// does (the last part keeps the unsplit rest). Each part is one `each` element, exposed as `_value`.
type RegexSplitSpec struct {
	Template string `json:"template"`
	Pattern  string `json:"pattern"`
	Limit    int    `json:"limit"`
}

// evalRegexSplit returns the parts of spec's expanded template as an `each` element list. A blank expansion, an
// expansion over MaxRegexSplitInputBytes or an invalid pattern yields nil. RE2 matching is linear in the input
// and the part count is capped, so one split costs O(len(input)).
func evalRegexSplit(spec RegexSplitSpec, varLookup func(string) string) []any {
	in := expandPlainTemplate(spec.Template, varLookup)
	if in == "" || len(in) > MaxRegexSplitInputBytes {
		return nil
	}
	re, err := compileStepRegex(spec.Pattern, false)
	if err != nil {
		return nil
	}
	lim := spec.Limit
	if lim < 1 || lim > MaxRegexSplitParts {
		lim = MaxRegexSplitParts
	}
	parts := re.Split(in, lim)
	out := make([]any, len(parts))
	for i, p := range parts {
		out[i] = p
	}
	return out
}

// ValidateRegexSplit checks the P33 rules of a var and returns "" or a short reason: a non-blank template of at
// most MaxRegexSplitTemplateBytes, a compilable pattern of 1..MaxRegexPatternBytes bytes that does not match the
// empty string, limit 1..MaxRegexSplitParts, a required `each`, and no other value selector on the same var.
func ValidateRegexSplit(v VarSpec) string {
	rs := v.RegexSplit
	if rs == nil {
		return ""
	}
	if strings.TrimSpace(rs.Template) == "" {
		return "regexSplit.template is required"
	}
	if len(rs.Template) > MaxRegexSplitTemplateBytes {
		return "regexSplit.template must be <= " + strconv.Itoa(MaxRegexSplitTemplateBytes) + " bytes"
	}
	re, err := compileStepRegex(rs.Pattern, false)
	if err != nil {
		return "regexSplit.pattern: " + err.Error()
	}
	if re.MatchString("") {
		return "regexSplit.pattern must not match the empty string"
	}
	if rs.Limit < 1 || rs.Limit > MaxRegexSplitParts {
		return "regexSplit.limit must be 1.." + strconv.Itoa(MaxRegexSplitParts)
	}
	if v.Each == nil {
		return "regexSplit requires each"
	}
	if len(v.Paths) > 0 || len(v.EmbeddedPaths) > 0 || len(v.JSONLdPaths) > 0 || v.Template != "" || v.Literal != "" ||
		v.LenOf != "" || len(v.CoalesceVars) > 0 {
		return "regexSplit cannot be combined with paths, embeddedPaths, jsonLdPaths, template, literal, lenOf or coalesceVars"
	}
	return ""
}

package dsl

import (
	"reflect"
	"strings"
)

// rawRequiredVarBlank reports whether an HTML route is certain to reject body because a `guard.requireVars` entry is
// blank whatever else the page holds. A spec with a fallback or cleanPreset can still emit without its requireVars, so
// those always take the normal path.
func rawRequiredVarBlank(spec *Spec, body string) bool {
	if spec.Guard == nil || spec.Source.Kind != "html" || spec.Fallback != nil ||
		(spec.Source.HTML != nil && spec.Source.HTML.CleanPreset != "") {
		return false
	}
	if len(body) > MaxHTMLBytes {
		body = body[:MaxHTMLBytes]
	}
	for _, name := range spec.Guard.RequireVars {
		if certainlyBlankVar(spec.Vars, name, body, 0) {
			return true
		}
	}
	return false
}

// certainlyBlankVar reports whether a var must evaluate to blank, judging only by raw-body regexes. It understands a
// bare raw regexExtract, a bare coalesceVars, and a literal behind whenVars; any other shape or extra option (steps,
// default, fallbackVar, ...) may read more than the body, so the answer is then false, meaning "not known".
func certainlyBlankVar(vars map[string]VarSpec, name, body string, depth int) bool {
	v, ok := vars[name]
	if !ok || depth > 4 {
		return false
	}
	rest := v
	switch {
	case v.RegexExtract != nil:
		rest.RegexExtract = nil
		if v.RegexExtract.Source != "raw" || !reflect.ValueOf(rest).IsZero() {
			return false
		}
		val, _ := evalCachedLinearRegexSubmatch(v.RegexExtract.Pattern, body, v.RegexExtract.Group)
		return strings.TrimSpace(val) == ""
	case len(v.CoalesceVars) > 0:
		rest.CoalesceVars = nil
		if !reflect.ValueOf(rest).IsZero() {
			return false
		}
		for _, dep := range v.CoalesceVars {
			if !certainlyBlankVar(vars, dep, body, depth+1) {
				return false
			}
		}
		return true
	case len(v.WhenVars) > 0:
		rest.WhenVars, rest.Literal = nil, ""
		if !reflect.ValueOf(rest).IsZero() {
			return false
		}
		for _, dep := range v.WhenVars {
			if certainlyBlankVar(vars, dep, body, depth+1) {
				return true
			}
		}
	}
	return false
}

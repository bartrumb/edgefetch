package dsl

import (
	"reflect"
	"strings"
)

// rawRequiredVarBlank reports whether an HTML route is certain to reject body because a `guard.requireVars` entry is
// blank whatever else the page holds. A cleanPreset spec, or one whose post-parse guard can hand the page to a fallback,
// can still emit without its requireVars, so those always take the normal path.
func rawRequiredVarBlank(spec *Spec, body string, params map[string]string) bool {
	if spec.Guard == nil || spec.Source.Kind != "html" || (spec.Fallback != nil && hasPostParseGuard(spec.Guard)) ||
		(spec.Source.HTML != nil && spec.Source.HTML.CleanPreset != "") {
		return false
	}
	if len(body) > MaxHTMLBytes {
		body = body[:MaxHTMLBytes]
	}
	for _, name := range spec.Guard.RequireVars {
		if certainlyBlankVar(spec.Vars, name, body, params, 0) {
			return true
		}
	}
	return false
}

// hasPostParseGuard reports whether g sets any check that runs between parsing and the vars (evalPostParseGuard).
func hasPostParseGuard(g *GuardSpec) bool {
	return g.RejectJSONError || g.RejectStrictJSONError || g.RejectIfFieldTruthy != "" || len(g.RejectIfAnyFieldTruthy) > 0 ||
		g.RequireFieldEquals != nil || g.RequireArrayItemField != nil || len(g.RequireFields) > 0 || len(g.RequireAnyFields) > 0 ||
		len(g.RejectWhen) > 0 || len(g.RequireWhen) > 0
}

// certainlyBlankVar reports whether a var must evaluate to blank, judging only by raw-body regexes and the page's
// address. It understands a bare raw or markup regexExtract, a bare coalesceVars, a literal behind whenVars, and a `{host}` or
// `{requestUrl}` template followed by one regex match step; any other shape or extra option (default, fallbackVar, ...)
// may read more, so the answer is then false, meaning "not known".
func certainlyBlankVar(vars map[string]VarSpec, name, body string, params map[string]string, depth int) bool {
	v, ok := vars[name]
	if !ok || depth > 4 {
		return false
	}
	rest := v
	switch {
	case v.RegexExtract != nil:
		rest.RegexExtract = nil
		if (v.RegexExtract.Source != "raw" && v.RegexExtract.Source != "markup") || !reflect.ValueOf(rest).IsZero() {
			return false
		}
		val, _ := evalRegexExtractOnPage(v.RegexExtract, body, params["requestUrl"])
		return strings.TrimSpace(val) == ""
	case len(v.CoalesceVars) > 0:
		rest.CoalesceVars = nil
		if !reflect.ValueOf(rest).IsZero() {
			return false
		}
		for _, dep := range v.CoalesceVars {
			if !certainlyBlankVar(vars, dep, body, params, depth+1) {
				return false
			}
		}
		return true
	case v.Template == "{host}" || v.Template == "{requestUrl}":
		rest.Template, rest.Steps = "", nil
		param := strings.Trim(v.Template, "{}")
		if _, shadowed := vars[param]; shadowed || !reflect.ValueOf(rest).IsZero() || len(v.Steps) != 1 ||
			v.Steps[0].Op != "regex" || v.Steps[0].Mode != "match" {
			return false
		}
		return strings.TrimSpace(evalRegexStep(params[param], v.Steps[0])) == ""
	case len(v.WhenVars) > 0:
		rest.WhenVars, rest.Literal = nil, ""
		if !reflect.ValueOf(rest).IsZero() {
			return false
		}
		for _, dep := range v.WhenVars {
			if certainlyBlankVar(vars, dep, body, params, depth+1) {
				return true
			}
		}
	}
	return false
}

package dsl

import "strings"

// RejectsPage reports whether Execute is certain to reject an HTML page before reading it, judged by the same two
// checks Execute starts with (rawRequiredVarBlank and evalPreParseGuard). It answers from a small part of the spec that
// stays in memory, so a route that is not for this page costs no decode and no slot in the decoded-spec LRU.
//
// Routes without a host are offered every page. Once there were more of them than LRU slots, each page evicted and
// decoded all of them again.
//
// passed reports that the checks ran and let the page through; set ExecuteOptions.PageScreened to it so Execute does not
// repeat them. When both results are false the screen cannot judge this spec, and Execute runs the checks itself.
func (l *LazySpec) RejectsPage(input Input) (rejected, passed bool) {
	if l == nil {
		return false, false
	}
	l.screenOnce.Do(func() {
		if s, err := l.Get(); err == nil {
			l.screen = newPageScreen(s)
		}
	})
	s := l.screen
	if s == nil {
		return false, false
	}
	input.Params = paramsWithPageAddress(input)
	if IsNeverGuard(s.Guard) || rawRequiredVarBlank(s, input.Body, input.Params) {
		return true, false
	}
	ok := evalPreParseGuard(input, s.Guard, s.Source.Kind, &variantEvalCache{input: input})
	return !ok, ok
}

// newPageScreen copies the parts of spec that Execute's first checks read. It returns nil for a spec with variants,
// whose branches have guards of their own, and for a spec without a guard, which rejects nothing early.
func newPageScreen(spec *Spec) *Spec {
	if spec == nil || spec.Guard == nil || len(spec.Variants) > 0 {
		return nil
	}
	out := &Spec{Guard: spec.Guard, Source: SourceSpec{Kind: spec.Source.Kind}}
	if spec.Fallback != nil {
		out.Fallback = &Spec{} // rawRequiredVarBlank only asks whether there is one
	}
	if spec.Source.HTML != nil && spec.Source.HTML.CleanPreset != "" {
		out.Source.HTML = &HTMLSourceSpec{CleanPreset: spec.Source.HTML.CleanPreset}
		return out
	}
	out.Vars = make(map[string]VarSpec)
	var keep func(name string, depth int)
	keep = func(name string, depth int) {
		v, ok := spec.Vars[name]
		if _, done := out.Vars[name]; done || !ok || depth > 4 {
			return
		}
		address := v.Template == "{host}" || v.Template == "{requestUrl}"
		if _, shadowed := spec.Vars[strings.Trim(v.Template, "{}")]; address && shadowed {
			return // a var of that name replaces the page's address, so certainlyBlankVar answers false
		}
		if v.RegexExtract == nil && len(v.CoalesceVars) == 0 && len(v.WhenVars) == 0 && !address {
			return // certainlyBlankVar answers false for any other shape, as it does for a missing var
		}
		out.Vars[name] = v
		for _, dep := range v.CoalesceVars {
			keep(dep, depth+1)
		}
		for _, dep := range v.WhenVars {
			keep(dep, depth+1)
		}
	}
	for _, name := range spec.Guard.RequireVars {
		keep(name, 0)
	}
	return out
}

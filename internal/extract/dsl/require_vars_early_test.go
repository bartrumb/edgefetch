package dsl

import "testing"

func TestCertainlyBlankVar(t *testing.T) {
	raw := func(p string) *RegexExtractSpec { return &RegexExtractSpec{Source: "raw", Pattern: p, Group: 1} }
	vars := map[string]VarSpec{
		"hit":         {RegexExtract: raw("(?i)(marker)")},
		"miss":        {RegexExtract: raw("(?i)(absent)")},
		"missDefault": {RegexExtract: raw("(?i)(absent)"), Default: "d"},
		"missClean":   {RegexExtract: &RegexExtractSpec{Pattern: "(absent)", Group: 1}},
		"meta":        {MetaKeys: []string{"og:title"}},
		"anyHit":      {CoalesceVars: []string{"miss", "hit"}},
		"anyMiss":     {CoalesceVars: []string{"miss", "miss"}},
		"anyUnknown":  {CoalesceVars: []string{"miss", "meta"}},
		"anyParam":    {CoalesceVars: []string{"miss", "urlParam"}},
		"bothHit":     {WhenVars: []string{"hit", "hit"}, Literal: "1"},
		"oneMiss":     {WhenVars: []string{"meta", "miss"}, Literal: "1"},
		"missElse":    {WhenVars: []string{"miss"}, Literal: "1", FallbackVar: "meta"},
		"nested":      {CoalesceVars: []string{"oneMiss", "anyMiss"}},
		"cycle":       {CoalesceVars: []string{"cycle"}},
		"hostHit":     {Template: "{host}", Steps: []StepSpec{{Op: "regex", Mode: "match", Pattern: `example\.com$`}}},
		"hostMiss":    {Template: "{host}", Steps: []StepSpec{{Op: "regex", Mode: "match", Pattern: `example\.org$`}}},
		"urlMiss":     {Template: "{requestUrl}", Steps: []StepSpec{{Op: "regex", Mode: "match", Pattern: `/jobs/`}}},
		"hostDefault": {Template: "{host}", Default: "d", Steps: []StepSpec{{Op: "regex", Mode: "match", Pattern: `example\.org$`}}},
		"hostReplace": {Template: "{host}", Steps: []StepSpec{{Op: "regex", Mode: "replace", Pattern: `.*`}}},
		"anyAddress":  {CoalesceVars: []string{"miss", "hostMiss"}},
	}
	want := map[string]bool{"miss": true, "anyMiss": true, "oneMiss": true, "nested": true, "hostMiss": true, "urlMiss": true, "anyAddress": true}
	for name := range vars {
		if got := certainlyBlankVar(vars, name, "<p>MARKER</p>", map[string]string{"host": "jobs.example.com", "requestUrl": "https://jobs.example.com/a"}, 0); got != want[name] {
			t.Errorf("certainlyBlankVar(%q) = %v, want %v", name, got, want[name])
		}
	}
	if vars["miss"].RegexExtract == nil || len(vars["anyMiss"].CoalesceVars) != 2 || len(vars["oneMiss"].WhenVars) != 2 {
		t.Error("certainlyBlankVar must not modify the spec")
	}
}

func TestRawRequiredVarBlankKeepsFallbackAndPreset(t *testing.T) {
	base := Spec{
		Source: SourceSpec{Kind: "html", HTML: &HTMLSourceSpec{}},
		Guard:  &GuardSpec{RequireVars: []string{"mine"}},
		Vars:   map[string]VarSpec{"mine": {RegexExtract: &RegexExtractSpec{Source: "raw", Pattern: "(?i)(marker)", Group: 1}}},
	}
	if !rawRequiredVarBlank(&base, "<p>other</p>", nil) || rawRequiredVarBlank(&base, "<p>MARKER</p>", nil) {
		t.Error("want rejection only without the marker")
	}
	withFallback := base
	withFallback.Fallback = &Spec{}
	if !rawRequiredVarBlank(&withFallback, "<p>other</p>", nil) {
		t.Error("requireVars fail the whole chain, so a fallback alone must not cost a parse")
	}
	withFallback.Guard = &GuardSpec{RequireVars: base.Guard.RequireVars, RequireFields: []string{"a"}}
	withPreset := base
	withPreset.Source.HTML = &HTMLSourceSpec{CleanPreset: "x"}
	if rawRequiredVarBlank(&withFallback, "<p>other</p>", nil) || rawRequiredVarBlank(&withPreset, "<p>other</p>", nil) {
		t.Error("a post-parse fallback or cleanPreset spec can still emit and must take the normal path")
	}
}

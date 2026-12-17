package main

import "testing"

func TestJobsPlanDetailEnrichmentWasmOp(t *testing.T) {
	out := callSalaryEfCall(t, `{"op":"jobs_plan_detail_enrichment","payload":{"query":"Staff Platform Engineer","limit":20,"minBaseSet":true,"candidates":[`+
		`{"group":"sr","kind":"smartrecruiters","url":"https://sr.example.test/a/1","title":"Staff Platform Engineer","company":"Synthetic Co","payMissing":true,"passesFilters":false},`+
		`{"group":"sr","kind":"smartrecruiters","url":"https://sr.example.test/a/2","title":"Staff Platform Engineer","company":"Synthetic Co","payMissing":true,"passesFilters":true}]}}`)
	enrich, _ := out["enrich"].([]any)
	if len(enrich) != 2 || enrich[0] != float64(1) {
		t.Fatalf("enrich = %v, want the filter-passing match (index 1) first", out["enrich"])
	}
	if unv, _ := out["unverified"].([]any); len(unv) != 0 {
		t.Fatalf("unverified = %v, want empty", unv)
	}
}

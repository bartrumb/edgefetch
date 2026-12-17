package main

import "testing"

func TestJobsCoverageWasmOp(t *testing.T) {
	out := callSalaryEfCall(t, `{"op":"jobs_coverage","payload":{"postingsEvaluated":0,"candidatesChecked":1,"boardStatuses":["not_found"]}}`)
	if out["coverage"] != "none" || out["complete"] != false {
		t.Fatalf("not_found board: got %v, want coverage none / complete false", out)
	}
	out = callSalaryEfCall(t, `{"op":"jobs_coverage","payload":{"postingsEvaluated":40,"candidatesChecked":6,"remainingCandidates":22}}`)
	if out["coverage"] != "partial" || out["complete"] != false {
		t.Fatalf("remaining candidates: got %v, want coverage partial / complete false", out)
	}
	out = callSalaryEfCall(t, `{"op":"jobs_coverage","payload":{"postingsEvaluated":11,"candidatesChecked":1,"boardStatuses":["ok"]}}`)
	if out["coverage"] != "full" || out["complete"] != true {
		t.Fatalf("ok board: got %v, want coverage full / complete true", out)
	}
	out = callSalaryEfCall(t, `{"op":"jobs_coverage","payload":{"searchBackendUnavailable":true}}`)
	failure, _ := out["failure"].(map[string]any)
	if failure == nil || failure["ok"] != false || failure["error"] != "search_backend_unavailable" || failure["retryable"] != true {
		t.Fatalf("search backend down: got %v, want failure ok:false search_backend_unavailable retryable:true", out)
	}
	out = callSalaryEfCall(t, `{"op":"jobs_coverage","payload":{"postingsEvaluated":1,"candidatesChecked":1,"boardStatuses":["ok"],"boardSource":"guess"}}`)
	if out["coverage"] != "none" || out["complete"] != false {
		t.Fatalf("guessed board with 1 posting: got %v, want coverage none / complete false", out)
	}
}

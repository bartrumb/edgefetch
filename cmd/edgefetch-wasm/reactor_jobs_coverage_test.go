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
}

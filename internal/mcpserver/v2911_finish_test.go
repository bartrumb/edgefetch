package mcpserver

import (
	"encoding/json"
	"testing"
)

func TestV2911JobsStrictPayUnverifiedMarksIncomplete(t *testing.T) {
	call := State{Name: "jobs", ID: json.RawMessage(`1`)}
	raw := json.RawMessage(`{"ok":true,"strictPay":true,"payUnverifiedCount":4,"coverage":"full","complete":true}`)
	ans := Finish(call, Outcome{Status: 200}, raw)
	if ans.Set["payUnknownExcludedCount"] != 0 {
		t.Fatalf("expected payUnknownExcludedCount=0, got %+v", ans.Set)
	}
	if ans.Set["payEnrichmentIncomplete"] != true {
		t.Fatalf("expected payEnrichmentIncomplete=true, got %+v", ans.Set)
	}
	if ans.Set["complete"] != false {
		t.Fatalf("expected complete=false, got %+v", ans.Set)
	}
	if ans.Set["coverage"] != "partial" {
		t.Fatalf("expected coverage=partial, got %+v", ans.Set)
	}
}

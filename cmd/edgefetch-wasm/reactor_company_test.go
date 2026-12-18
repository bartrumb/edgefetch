package main

import (
	"encoding/json"
	"testing"
)

func callCompanyOp(t *testing.T, op string, payload any) map[string]any {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"op": op, "payload": payload})
	if err != nil {
		t.Fatal(err)
	}
	_ = efInPtr(uint32(len(raw)))
	copy(wasmInBuf, raw)
	n := efCall(uint32(len(raw)))
	var out map[string]any
	if err := json.Unmarshal(wasmOutBuf[:n], &out); err != nil {
		t.Fatalf("%s: bad json %q", op, string(wasmOutBuf[:n]))
	}
	return out
}

func TestCompanyWasmOpsRoundTrip(t *testing.T) {
	plan := callCompanyOp(t, "company_plan", map[string]any{"name": "Acme Widgets", "domain": "https://www.acmewidgets.com/"})
	reqs, _ := plan["requests"].([]any)
	if plan["domain"] != "acmewidgets.com" || len(reqs) != 4 {
		t.Fatalf("plan %+v", plan)
	}

	if bad := callCompanyOp(t, "company_plan", map[string]any{}); bad["error"] == nil {
		t.Fatalf("expected error for empty plan, got %+v", bad)
	}

	q := callCompanyOp(t, "company_places_query", map[string]any{"name": "Acme Widgets", "hqHint": "Springfield"})
	if q["query"] != "Acme Widgets headquarters Springfield" {
		t.Fatalf("places query %+v", q)
	}
}

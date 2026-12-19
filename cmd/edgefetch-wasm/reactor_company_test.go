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

func TestCompanyPlacesOps(t *testing.T) {
	asked := callCompanyOp(t, "company_places_request", map[string]any{"name": "Acme Widgets", "domain": "https://www.acmewidgets.com/"})
	request, _ := asked["request"].(map[string]any)
	if asked["server"] != "google-maps" || request["query"] != "Acme Widgets headquarters" || request["url"] != "https://places.googleapis.com/v1/places:searchText" {
		t.Fatalf("request %+v", asked)
	}
	if none := callCompanyOp(t, "company_places_request", map[string]any{"name": 7}); none["request"] != nil {
		t.Fatalf("no company: %+v", none)
	}
	tools := []map[string]any{{"name": "search_places", "inputSchema": map[string]any{"type": "object"}}}
	found := callCompanyOp(t, "company_places_call", map[string]any{"tools": tools, "query": "Acme"})
	if call, _ := found["call"].(map[string]any); call["tool"] != "search_places" || call["action"] != "call_tool" {
		t.Fatalf("call %+v", found)
	}
}

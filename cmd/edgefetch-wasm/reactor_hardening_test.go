package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestEfCallRawStrReturnsErrorSentinelWithMessage(t *testing.T) {
	// Unknown op must return wasmRawStrError and write the error message to wasmOutBuf.
	head := []byte(`{"op":"unknown_raw_str_op","meta":{}}`)
	body := []byte("hello world")
	total := uint32(len(head) + len(body))
	_ = efInPtr(total)
	copy(wasmInBuf, head)
	copy(wasmInBuf[len(head):], body)

	gotLen := efCallRawStr(uint32(len(head)), total)
	if gotLen != wasmRawStrError {
		t.Fatalf("expected wasmRawStrError (0x%x), got 0x%x", wasmRawStrError, gotLen)
	}
	if efOutLen() == 0 || !strings.Contains(string(wasmOutBuf), "unknown raw_str op") {
		t.Fatalf("expected error message in wasmOutBuf, got len=%d buf=%q", efOutLen(), string(wasmOutBuf))
	}

	// Invalid input lengths must also return wasmRawStrError.
	gotLen = efCallRawStr(100, 10)
	if gotLen != wasmRawStrError || string(wasmOutBuf) != "invalid_input_length" {
		t.Fatalf("expected invalid_input_length error sentinel, got len=0x%x buf=%q", gotLen, string(wasmOutBuf))
	}

	// Unchanged input still returns wasmRawStrUnchanged.
	okHead := []byte(`{"op":"strip_invisible","meta":{}}`)
	okBody := []byte("plain ascii text")
	okTotal := uint32(len(okHead) + len(okBody))
	_ = efInPtr(okTotal)
	copy(wasmInBuf, okHead)
	copy(wasmInBuf[len(okHead):], okBody)
	if got := efCallRawStr(uint32(len(okHead)), okTotal); got != wasmRawStrUnchanged {
		t.Fatalf("expected wasmRawStrUnchanged, got 0x%x", got)
	}
}

func TestDispatchWasmRawRPCWithDiagnosticsPopulatesEvalAdapterFixture(t *testing.T) {
	twinYAML := `
id: diag-demo
name: Diagnostics Demo
category: developer
dsl: 2
description: Demo adapter that rejects JSON error payloads with diagnostics.
domains:
  - diag.example.com
exampleUrls:
  - https://diag.example.com/items/1
match:
  pathPrefix: /items/
twin:
  fetchUrl: https://diag.example.com/api/item.json
  kind: json
  accept: application/json
dslV2:
  guard:
    rejectJsonError: true
    requireFields: [name]
  source:
    kind: json
  vars:
    name:
      paths: [name]
  emit:
    titleTemplate: "{name}"
`
	meta, err := json.Marshal(map[string]any{
		"op":          "eval_adapter_fixture",
		"diagnostics": true,
		"meta": map[string]any{
			"manifestYaml": twinYAML,
			"url":          "https://diag.example.com/items/1",
			"contentType":  "application/json",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := dispatchWasmRawRPCWithDiagnostics(meta, `{"error":"not found"}`)
	if err != nil {
		t.Fatalf("dispatchWasmRawRPCWithDiagnostics error: %v", err)
	}
	out, ok := resp.(adapterFixtureEvalOutput)
	if !ok {
		t.Fatalf("expected adapterFixtureEvalOutput, got %T", resp)
	}
	if len(out.AdapterDiagnostics) == 0 {
		t.Fatalf("expected AdapterDiagnostics populated on eval_adapter_fixture, got empty: %+v", out)
	}
}

func TestMCPMetaUnmarshalErrorsAreReturned(t *testing.T) {
	cases := []struct {
		op   string
		meta string
		raw  string
	}{
		{"mcp_fed_sanitize_structured", `{"applyRedact":"not-a-bool"}`, `{"ok":true}`},
		{"mcp_fed_parse_sse_rpc", `{"ended":"not-a-bool"}`, "data: {}\n\n"},
		{"mcp_fed_parse_remote_rpc", `{"contentType":123}`, `{}`},
		{"mcp_server_sse_endpoint", `{"ended":"not-a-bool"}`, "event: endpoint\ndata: /rpc\n\n"},
		{"slice_checkpoints", `{"stepChars":"not-a-number"}`, "hello"},
	}
	for _, tc := range cases {
		head, _ := json.Marshal(map[string]any{
			"op":   tc.op,
			"meta": json.RawMessage(tc.meta),
		})
		if _, err := dispatchWasmRawRPC(head, tc.raw); err == nil {
			t.Errorf("%s: expected error for malformed meta %s, got nil", tc.op, tc.meta)
		}
	}
}

func TestArtifactRequestLimitZeroUsesDefaultLimit(t *testing.T) {
	req, err := json.Marshal(map[string]any{
		"op": "artifact_request",
		"payload": map[string]any{
			"id":    "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
			"limit": 0,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := dispatchWasmRPC(req)
	if err != nil {
		t.Fatalf("artifact_request error: %v", err)
	}
	m, ok := resp.(map[string]any)
	if !ok {
		t.Fatalf("expected map reply, got %T", resp)
	}
	if m["limit"] != 65536 {
		t.Fatalf("expected explicit limit: 0 to yield default 65536, got %v", m["limit"])
	}
}

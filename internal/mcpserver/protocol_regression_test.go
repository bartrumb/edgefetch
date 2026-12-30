package mcpserver

import (
	"encoding/json"
	"math"
	"testing"
)

func TestBatchRejectedInModernProtocolVersion(t *testing.T) {
	batchBody := []byte(`[{"jsonrpc":"2.0","id":1,"method":"ping"}]`)

	modernPlan := Open(requestFrom(fullScopes, map[string]string{"version": "2026-07-28"}), batchBody)
	if modernPlan.Status != 400 || codeOf(modernPlan.Problem) != codeInvalidRequest {
		t.Fatalf("modern batch: status=%d code=%d problem=%v", modernPlan.Status, codeOf(modernPlan.Problem), modernPlan.Problem)
	}

	unknownPlan := Open(requestFrom(fullScopes, map[string]string{"version": "2099-01-01"}), batchBody)
	if unknownPlan.Status != 400 || codeOf(unknownPlan.Problem) != codeVersion {
		t.Fatalf("unknown version batch: status=%d code=%d problem=%v", unknownPlan.Status, codeOf(unknownPlan.Problem), unknownPlan.Problem)
	}

	legacyPlan := Open(requestFrom(fullScopes, map[string]string{"version": "2025-11-25"}), batchBody)
	if legacyPlan.Status != 200 || !legacyPlan.Batch || legacyPlan.Version != "2025-11-25" || len(legacyPlan.Steps) != 1 {
		t.Fatalf("legacy batch: status=%d batch=%v version=%q steps=%d", legacyPlan.Status, legacyPlan.Batch, legacyPlan.Version, len(legacyPlan.Steps))
	}
}

func TestWholeOfClampsToInt32Bounds(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want int
	}{
		{"normal", "42.9", 42},
		{"negative", "-7.1", -8},
		{"overflow_positive", "3000000000", math.MaxInt32},
		{"overflow_negative", "-3000000000", math.MinInt32},
		{"beyond_2_52", "1e20", 0},
		{"non_number", `"abc"`, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := wholeOf(json.RawMessage(tc.raw)); got != tc.want {
				t.Fatalf("wholeOf(%s) = %d, want %d", tc.raw, got, tc.want)
			}
		})
	}
}

func TestFinishFailureEnvelopeUpdatesStructuredContent(t *testing.T) {
	f := &finishing{
		State:      State{ID: json.RawMessage(`1`), Name: "scrape", Principal: "owner", AuthType: "bearer_token"},
		body:       object{"error": "upstream_failed"},
		failed:     true,
		replaced:   true,
		structured: object{"error": "upstream_failed"},
	}
	ans := f.answer(42)
	res, _ := ans.Reply["result"].(object)
	if res == nil {
		t.Fatalf("missing result in reply: %+v", ans.Reply)
	}
	content, _ := res["content"].([]object)
	if len(content) == 0 {
		t.Fatalf("missing content in result: %+v", res)
	}
	var textEnvelope map[string]any
	if err := json.Unmarshal([]byte(content[0]["text"].(string)), &textEnvelope); err != nil {
		t.Fatalf("unmarshal content[0].text: %v", err)
	}
	sc, ok := res["structuredContent"].(object)
	if !ok {
		t.Fatalf("missing structuredContent in result: %+v", res)
	}
	if sc["ok"] != false || sc["via"] != "hub" || sc["retryable"] != false || sc["durationMs"] != int64(42) {
		t.Fatalf("structuredContent missing patched failure fields: %+v", sc)
	}
	scJSON, _ := json.Marshal(sc)
	textJSON, _ := json.Marshal(textEnvelope)
	if string(scJSON) != string(textJSON) {
		t.Fatalf("structuredContent %s != content[0].text %s", scJSON, textJSON)
	}
}

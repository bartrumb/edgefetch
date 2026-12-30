package mcpserver

import (
	"encoding/json"
	"testing"
)

func TestHTTP503WAFChallengeNotRetryable(t *testing.T) {
	for _, tc := range []struct {
		name      string
		body      object
		wantRetry bool
	}{
		{
			name:      "503 challenge outcome is non-retryable",
			body:      object{"ok": false, "error": "bot_challenge", "outcome": "challenge", "status": 503},
			wantRetry: false,
		},
		{
			name:      "503 with waf object is non-retryable",
			body:      object{"ok": false, "error": "origin_blocked", "status": 503, "waf": object{"vendor": "cloudflare", "type": "managed_challenge"}},
			wantRetry: false,
		},
		{
			name:      "plain 503 outage remains retryable",
			body:      object{"ok": false, "error": "origin_error", "outcome": "error", "status": 503},
			wantRetry: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			step := Open(requestFrom(fullScopes, nil), []byte(callOf("scrape", `{"url":"https://example.com"}`))).Steps[0]
			if step.Call == nil {
				t.Fatalf("expected call, got %+v", step)
			}
			ans := Finish(step.Call.State, Outcome{Status: 503}, step.Call.Body(tc.body))
			ans.FillIn(tc.body)
			var parsed map[string]any
			if err := json.Unmarshal([]byte(textIn(ans.Reply)), &parsed); err != nil {
				t.Fatalf("unmarshal text: %v (raw=%q)", err, textIn(ans.Reply))
			}
			got, _ := parsed["retryable"].(bool)
			if got != tc.wantRetry {
				t.Fatalf("retryable = %v, want %v (payload: %v)", got, tc.wantRetry, parsed)
			}
		})
	}
}

func TestFinishStripsInternalFieldsWhilePreservingImageBlock(t *testing.T) {
	step := Open(requestFrom(fullScopes, nil), []byte(callOf("read_artifact", `{"artifactId":"abc"}`))).Steps[0]
	if step.Call == nil {
		t.Fatalf("expected call, got %+v", step)
	}
	body := object{
		"ok":                true,
		"artifactId":        "abc",
		"format":            "image",
		"_etag":             "W/1",
		"_raw":              "secret",
		"_internalNote":     "x",
		"_mcpImageData":     "iVBORw0KGgo=",
		"_mcpImageMimeType": "image/png",
	}
	ans := Finish(step.Call.State, Outcome{Status: 200}, step.Call.Body(body))
	ans.FillIn(body)
	result := ans.Reply["result"].(object)
	content := result["content"].([]object)
	if len(content) != 2 {
		t.Fatalf("expected 2 content blocks (text + image), got %d: %+v", len(content), content)
	}
	if content[1]["type"] != "image" || content[1]["data"] != "iVBORw0KGgo=" || content[1]["mimeType"] != "image/png" {
		t.Fatalf("unexpected image block: %+v", content[1])
	}
	var textJSON map[string]any
	if err := json.Unmarshal([]byte(content[0]["text"].(string)), &textJSON); err != nil {
		t.Fatalf("unmarshal text block: %v", err)
	}
	for _, forbidden := range []string{"_etag", "_raw", "_internalNote", "_mcpImageData", "_mcpImageMimeType"} {
		if _, found := textJSON[forbidden]; found {
			t.Fatalf("internal key %q leaked into MCP text payload: %v", forbidden, textJSON)
		}
	}
}

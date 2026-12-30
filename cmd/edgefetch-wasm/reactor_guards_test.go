package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/artifactset"
	"github.com/bartrumb/edgefetch/v2/internal/ingest"
)

func TestReactorGuardsInt32ClampingAndDiagnosticsWhitespace(t *testing.T) {
	// 1. Diagnostics flag with whitespace after colon is recognized.
	meta := []byte(`{"op": "slice_checkpoints", "meta": {"stepChars": 99999999999}, "diagnostics" : true}`)
	out, err := dispatchWasmRawRPCWithDiagnostics(meta, "# Title\n\nBody text\n")
	if err != nil {
		t.Fatalf("dispatchWasmRawRPCWithDiagnostics failed: %v", err)
	}
	if _, ok := out.(map[string]any)["checkpoints"]; !ok {
		t.Fatalf("expected checkpoints in reply, got %+v", out)
	}

	// 2. sanitizeSlice clamps 64-bit safeOffset without unmarshal failure.
	res, err := sanitizeSlice([]byte(`{"fullMd":"hello world","safeOffset":9007199254740991,"sliceInput":"world"}`))
	if err != nil {
		t.Fatalf("sanitizeSlice huge offset failed: %v", err)
	}
	if _, ok := res.(map[string]any)["out"]; !ok {
		t.Fatalf("unexpected sanitizeSlice response: %+v", res)
	}

	// 3. artifact_set_page clamps 64-bit offset/limit without int32 overflow.
	sha := strings.Repeat("a", 64)
	idx := artifactset.Index{
		Type:        artifactset.Type,
		V:           artifactset.Version,
		ContentType: "text/plain",
		SHA256:      sha,
		Bytes:       100,
		Chars:       100,
		Lines:       1,
		Blocks:      []artifactset.Block{{Blob: sha, Content: sha, Bytes: 100, Chars: 100, Lines: 1}},
	}
	rawIdx, _ := json.Marshal(idx)
	pageOut, handled, err := handleArtifactSetRawRPC(
		"artifact_set_page",
		[]byte(`{"offset": 5000000000, "limit": 9000000000}`),
		string(rawIdx),
	)
	if err != nil || !handled {
		t.Fatalf("artifact_set_page huge numbers failed: handled=%v err=%v", handled, err)
	}
	if pageOut.(map[string]any)["ok"] != true {
		t.Fatalf("artifact_set_page reply=%+v", pageOut)
	}

	// 4. ingest_judge with explicit reason preserves already-verified blobs.
	judgeOut, handled, err := handleIngestRPC("ingest_judge", []byte(`{
		"claimed": {"sha256":"`+sha+`"},
		"recorded": {"sha256":"`+sha+`","verified":true},
		"reason": "corrupt_gzip"
	}`))
	if err != nil || !handled {
		t.Fatalf("ingest_judge failed: handled=%v err=%v", handled, err)
	}
	v := judgeOut.(ingest.Verdict)
	if v.Status != "rejected" || v.Delete {
		t.Fatalf("expected already-verified blob preserved (Delete=false), got %+v", v)
	}

	// 5. official_api_decision with blockedBy=robots_page forces refusal even when adapter has a page.
	apiOut, handled, err := handleOfficialAPIRPC("official_api_decision", []byte(`{
		"phase": "fetch",
		"adapterId": "github",
		"apiUrl": "https://api.github.com/repos/org/repo",
		"pageUrl": "https://github.com/org/repo",
		"status": 422,
		"error": "robots_page_disallowed",
		"message": "robots.txt disallowed page",
		"blockedBy": "robots_page"
	}`))
	if err != nil || !handled {
		t.Fatalf("official_api_decision failed: handled=%v err=%v", handled, err)
	}
	rawAPI, _ := json.Marshal(apiOut)
	var apiDec struct {
		Refuse bool           `json:"refuse"`
		Status int            `json:"status"`
		Body   map[string]any `json:"body"`
	}
	_ = json.Unmarshal(rawAPI, &apiDec)
	if !apiDec.Refuse || apiDec.Status != 422 || apiDec.Body["blockedBy"] != "robots_page" {
		t.Fatalf("expected robots_page refusal, got %+v", apiDec)
	}

	// 6. crawl_step, crawl_status, crawl_start_reply, and crawl_mcp_plan propagate structured blocked metadata and clamp int64 inputs.
	stepOut, handled, err := handleCrawlRPC("crawl_step", []byte(`{
		"progress": {"discovered": 1, "fetched": 0, "failed": 0, "done": false, "trace": []},
		"answer": {
			"status": 200,
			"pages": 0,
			"reply": {
				"ok": true,
				"done": true,
				"total": 1,
				"errors": [{"url":"https://blocked.example/","status":403,"outcome":"blocked","blocked":{"reason":"bot_gate","vendor":"cloudflare"}}],
				"trace": []
			}
		}
	}`))
	if err != nil || !handled {
		t.Fatalf("crawl_step failed: handled=%v err=%v", handled, err)
	}
	stepMap := stepOut.(map[string]any)
	progMap := stepMap["progress"].(map[string]any)
	if blk, ok := progMap["blocked"].(map[string]any); !ok || blk["reason"] != "bot_gate" {
		t.Fatalf("expected blocked metadata in crawl_step progress, got %+v", stepMap)
	}

	statusOut, _, err := handleCrawlRPC("crawl_status", []byte(`{
		"record": {"id":"crw_1","userId":"owner","rootUrl":"https://blocked.example/","status":"failed","limit":5,"counts":{"discovered":1,"fetched":0,"failed":1},"createdAt":1,"updatedAt":2},
		"optionsJson": "{\"limit\":5,\"blocked\":{\"reason\":\"bot_gate\",\"vendor\":\"cloudflare\"}}",
		"stored": {"fetched":0,"failed":1,"lastFetchedAt":2},
		"now": 3
	}`))
	if err != nil {
		t.Fatalf("crawl_status failed: %v", err)
	}
	replyMap := statusOut.(map[string]any)["reply"].(map[string]any)
	if blk, ok := replyMap["blocked"].(map[string]any); !ok || blk["vendor"] != "cloudflare" {
		t.Fatalf("expected blocked metadata in crawl_status reply, got %+v", replyMap)
	}

	startOut, _, err := handleCrawlRPC("crawl_start_reply", []byte(`{
		"crawlId": "crw_1",
		"origin": "https://hub.example",
		"collection": "default",
		"finished": {"status":"failed","fetchedCount":0,"error":"blocked","blocked":{"reason":"bot_gate"}}
	}`))
	if err != nil {
		t.Fatalf("crawl_start_reply failed: %v", err)
	}
	startBody := startOut.(map[string]any)["body"].(map[string]any)
	if blk, ok := startBody["blocked"].(map[string]any); !ok || blk["reason"] != "bot_gate" {
		t.Fatalf("expected blocked metadata in crawl_start_reply body, got %+v", startBody)
	}

	mcpOut, _, err := handleCrawlRPC("crawl_mcp_plan", []byte(`{
		"action": "sync_done",
		"crawlStatus": "failed",
		"fetchedCount": 0,
		"limit": 5000000000,
		"blocked": {"reason":"bot_gate"}
	}`))
	if err != nil {
		t.Fatalf("crawl_mcp_plan failed: %v", err)
	}
	if blk, ok := mcpOut.(map[string]any)["blocked"].(map[string]any); !ok || blk["reason"] != "bot_gate" {
		t.Fatalf("expected blocked metadata in crawl_mcp_plan sync_done, got %+v", mcpOut)
	}
}

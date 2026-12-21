package main

import (
	"encoding/json"
	"math"
	"testing"
)

func TestCrawlStatusAndArtifactRequestClampLargeOffsetsFor32Bit(t *testing.T) {
	raw, err := crawlStatus(json.RawMessage(`{"record":{"id":"crw_1","userId":"owner","status":"completed","limit":10},"stored":{"fetched":2},"offset":3000000000,"limit":3000000000,"now":1000}`))
	if err != nil {
		t.Fatalf("crawlStatus with 3e9 offset/limit failed: %v", err)
	}
	m := raw.(map[string]any)
	if got := m["offset"].(int); got > math.MaxInt32 {
		t.Fatalf("crawlStatus offset = %d, exceeds MaxInt32", got)
	}
	if got := m["limit"].(int); got != 50 {
		t.Fatalf("crawlStatus limit = %d, want 50", got)
	}
	reply := m["reply"].(map[string]any)
	if reply["hasMore"] != false || reply["nextOffset"] != nil {
		t.Fatalf("crawlStatus reply wrapped: %+v", reply)
	}

	rawNear, err := crawlStatus(json.RawMessage(`{"record":{"id":"crw_1","userId":"owner","status":"completed","limit":10},"stored":{"fetched":2},"offset":2147483640,"limit":25,"now":1000}`))
	if err != nil {
		t.Fatalf("crawlStatus near MaxInt32 failed: %v", err)
	}
	replyNear := rawNear.(map[string]any)["reply"].(map[string]any)
	if replyNear["hasMore"] != false || replyNear["nextOffset"] != nil {
		t.Fatalf("crawlStatus near MaxInt32 wrapped: %+v", replyNear)
	}

	art, ok, err := handleArtifactSearchRPC("artifact_request", json.RawMessage(`{"id":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","offset":3000000000,"limit":3000000000}`))
	if err != nil || !ok {
		t.Fatalf("artifact_request failed: ok=%v err=%v", ok, err)
	}
	am := art.(map[string]any)
	if got := am["offset"].(int); got > math.MaxInt32 {
		t.Fatalf("artifact_request offset = %d, exceeds MaxInt32", got)
	}
	if got := am["limit"].(int); got <= 0 || got > 1<<20 {
		t.Fatalf("artifact_request limit = %d, want clamped positive limit", got)
	}
}

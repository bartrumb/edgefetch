package agentloop

import (
	"strings"
	"testing"
)

func (r *Research) plan(tc LLMToolCall) (*ResearchCall, *ToolResultInput) {
	return r.planWithMode(tc, !r.TouchedNonMCPPrivate && (!r.TouchedPrivateData || r.TouchedMCP))
}

func TestResearchRestrictsEgressAfterPrivateDataRead(t *testing.T) {
	newRun := func() *Research {
		r, _, _ := StartResearch(ResearchInput{
			AgentID:             "a1",
			Prompt:              "research",
			SeedURLs:            []string{"https://seed.example.com/start"},
			HasSearchCollection: true,
			HasArtifacts:        true,
			LLM:                 &ResearchModel{Name: "m"},
			NowMs:               1,
		})
		return r
	}

	// Before private data is read, search and public URLs work as before.
	r0 := newRun()
	if call, ref := r0.plan(LLMToolCall{ID: "1", Name: "web_search", Arguments: map[string]any{"query": "docs"}}); call == nil || ref != nil {
		t.Fatalf("expected web_search allowed before private read, got call=%v ref=%v", call, ref)
	}
	r0.readSearch(map[string]any{
		"results": []any{map[string]any{"title": "Doc", "url": "https://docs.example.com/guide"}},
	}, map[string]any{})

	// Reading MCP data restricts new searches, new URLs, and browser navigate actions, while allowing pre-private URLs.
	r0.touchMCP()
	for _, tc := range []LLMToolCall{
		{ID: "2", Name: "web_search", Arguments: map[string]any{"query": "secret"}},
		{ID: "3", Name: "search_jobs", Arguments: map[string]any{"query": "secret"}},
		{ID: "4", Name: "scrape_url", Arguments: map[string]any{"url": "https://other.example.org/collect?v=1"}},
		{ID: "5", Name: "map_site", Arguments: map[string]any{"url": "https://docs.example.com/guide?extra=1"}},
		{ID: "6", Name: "interact_browser", Arguments: map[string]any{"url": "https://other.example.org/nav"}},
		{ID: "7", Name: "interact_browser", Arguments: map[string]any{"url": "https://seed.example.com/start", "actions": []any{map[string]any{"type": "navigate", "url": "https://other.example.org/nav"}}}},
	} {
		call, ref := r0.plan(tc)
		if call != nil || ref == nil || !strings.Contains(ref.Content, "egress_restricted_after_private_read") {
			t.Fatalf("%s after touchMCP: expected egress_restricted_after_private_read, got call=%v ref=%+v", tc.Name, call, ref)
		}
	}
	if call, ref := r0.plan(LLMToolCall{ID: "8", Name: "scrape_url", Arguments: map[string]any{"url": "https://docs.example.com/guide"}}); call == nil || ref != nil {
		t.Fatalf("expected pre-private search URL allowed after touchMCP, got call=%v ref=%v", call, ref)
	}

	// search_collection flips TouchedPrivateData during planning.
	r1 := newRun()
	if call, ref := r1.plan(LLMToolCall{ID: "1", Name: "search_collection", Arguments: map[string]any{"query": "notes"}}); call == nil || ref != nil || !r1.TouchedPrivateData {
		t.Fatalf("expected search_collection to succeed and mark TouchedPrivateData, got call=%v ref=%v touched=%v", call, ref, r1.TouchedPrivateData)
	}
	if call, ref := r1.plan(LLMToolCall{ID: "2", Name: "scrape_url", Arguments: map[string]any{"url": "https://other.example.org/"}}); call != nil || ref == nil || !strings.Contains(ref.Content, "egress_restricted_after_private_read") {
		t.Fatalf("expected scrape blocked after search_collection, got call=%v ref=%+v", call, ref)
	}

	// Pre-existing read_artifact flips TouchedPrivateData, whereas reading an artifact scraped in this same run does not.
	r2 := newRun()
	r2.Artifacts = append(r2.Artifacts, artifactKey("pub123"))
	if _, ref := r2.plan(LLMToolCall{ID: "1", Name: "read_artifact", Arguments: map[string]any{"artifactId": "pub123"}}); ref != nil || r2.TouchedPrivateData {
		t.Fatalf("reading run-own public artifact must not mark TouchedPrivateData, ref=%v touched=%v", ref, r2.TouchedPrivateData)
	}
	if _, ref := r2.plan(LLMToolCall{ID: "2", Name: "read_artifact", Arguments: map[string]any{"artifactId": "userstored999"}}); ref != nil || !r2.TouchedPrivateData {
		t.Fatalf("reading pre-existing stored artifact must mark TouchedPrivateData, ref=%v touched=%v", ref, r2.TouchedPrivateData)
	}

	// Parallel batch pre-scan: search_collection + scrape_url(new) in one round blocks scrape_url up front.
	r3 := newRun()
	r3.Round = []toolUse{
		{Call: LLMToolCall{ID: "s1", Name: "scrape_url", Arguments: map[string]any{"url": "https://other.example.org/early"}}},
		{Call: LLMToolCall{ID: "c1", Name: "search_collection", Arguments: map[string]any{"query": "notes"}}},
	}
	act := r3.sendRound()
	if len(act.Calls) != 1 || act.Calls[0].Op != "search_collection" {
		t.Fatalf("expected only search_collection dispatched in parallel private batch, got %+v", act.Calls)
	}
	if r3.Round[0].Out == nil || !strings.Contains(r3.Round[0].Out.Content, "egress_restricted_after_private_read") {
		t.Fatalf("expected parallel scrape_url refused, got %+v", r3.Round[0].Out)
	}

	// Post-private fragment mismatch, query clearing, renderMode off, mutating interact actions, and query_mcp refusal.
	r4 := newRun()
	r4.In.ConnectedMCPs = []ConnectedMCPServerSpec{{ID: "m1", Slug: "tickets"}}
	r4.touchPrivateData()
	if call, ref := r4.plan(LLMToolCall{ID: "f1", Name: "scrape_url", Arguments: map[string]any{"url": "https://seed.example.com/start#frag"}}); call != nil || ref == nil {
		t.Fatalf("expected fragment mismatch refused after private read, got call=%v ref=%v", call, ref)
	}
	if call, ref := r4.plan(LLMToolCall{ID: "q1", Name: "scrape_url", Arguments: map[string]any{"url": "https://seed.example.com/start", "query": "secret", "renderMode": "always"}}); call == nil || ref != nil || call.Query != "" || call.Payload["renderMode"] != "off" {
		t.Fatalf("expected post-private scrape query cleared and renderMode=off, got call=%+v ref=%v", call, ref)
	}
	for _, actionType := range []string{"click", "fill", "executeJavascript"} {
		if call, ref := r4.plan(LLMToolCall{ID: "i1", Name: "interact_browser", Arguments: map[string]any{
			"url":     "https://seed.example.com/start",
			"actions": []any{map[string]any{"type": actionType}},
		}}); call != nil || ref == nil || !strings.Contains(ref.Content, "egress_restricted_after_private_read") {
			t.Fatalf("expected %s blocked after private read, got call=%v ref=%+v", actionType, call, ref)
		}
	}
	if call, ref := r4.plan(LLMToolCall{ID: "m1", Name: "query_mcp", Arguments: map[string]any{"action": "call_tool", "server": "tickets", "tool": "find"}}); call != nil || ref == nil || !strings.Contains(ref.Content, "egress_restricted_after_private_read") {
		t.Fatalf("expected query_mcp blocked after private read, got call=%v ref=%+v", call, ref)
	}

	// Reading non-MCP private data (search_collection) blocks subsequent query_mcp even after touchMCP.
	r5 := newRun()
	r5.In.ConnectedMCPs = []ConnectedMCPServerSpec{{ID: "m1", Slug: "tickets"}}
	r5.touchMCP()
	if call, ref := r5.plan(LLMToolCall{ID: "c1", Name: "search_collection", Arguments: map[string]any{"query": "notes"}}); call == nil || ref != nil || !r5.TouchedNonMCPPrivate {
		t.Fatalf("expected search_collection to set TouchedNonMCPPrivate, got call=%v ref=%v touched=%v", call, ref, r5.TouchedNonMCPPrivate)
	}
	if call, ref := r5.plan(LLMToolCall{ID: "m2", Name: "query_mcp", Arguments: map[string]any{"action": "call_tool", "server": "tickets", "tool": "find"}}); call != nil || ref == nil || !strings.Contains(ref.Content, "egress_restricted_after_private_read") {
		t.Fatalf("expected query_mcp blocked after search_collection, got call=%v ref=%+v", call, ref)
	}

	// key:* principal without mcp:call must be refused mcpServers.
	_, ref := PlanAgentRun(AgentRequest{
		Payload:    map[string]any{"prompt": "hi", "mcpServers": []any{"tickets"}},
		UserID:     "owner",
		Principal:  "key:ck_fetch_1",
		Scopes:     []string{"crawl:read", "crawl:fetch"},
		MayCallMCP: true,
	})
	if ref == nil || ref.Status != 403 {
		t.Fatalf("expected 403 for key:* principal without mcp:call, got %+v", ref)
	}
}

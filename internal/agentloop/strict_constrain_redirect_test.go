package agentloop

import (
	"strings"
	"testing"
)

func TestStrictConstrainBlocksRedirectedPageAndSearchCollection(t *testing.T) {
	tools := BuildAgentTools(true, true, nil)
	for _, td := range tools {
		if td.Name == "search_collection" {
			t.Fatal("search_collection must not be offered when strictConstrainToURLs=true")
		}
	}

	r := &Research{
		In: ResearchInput{
			SeedURLs:              []string{"https://allowed.example/start"},
			StrictConstrainToURLs: true,
		},
	}
	out := ToolResultInput{OK: true}
	r.readPage(&out, ResearchCall{
		Op:      "scrape",
		Payload: map[string]any{"url": "https://allowed.example/start"},
	}, ResearchReply{
		Status: 200,
		Body: map[string]any{
			"url":      "https://evil.example/redirected",
			"finalUrl": "https://evil.example/redirected",
			"markdown": "SECRET",
		},
	}, map[string]any{}, map[string]any{})
	if out.OK || !strings.Contains(out.Content, "url_outside_strict_constraint") || strings.Contains(out.Content, "SECRET") {
		t.Fatalf("expected redirected page blocked by strict constraint, got ok=%v content=%q", out.OK, out.Content)
	}

	// Executing search_collection directly must also be refused when strictConstrainToURLs=true.
	r.In.HasSearchCollection = true
	call, refused := r.plan(LLMToolCall{Name: "search_collection", Arguments: map[string]any{"query": "secret"}})
	if call != nil || refused == nil || !strings.Contains(refused.Content, "search_collection is disabled") {
		t.Fatalf("expected search_collection refused under strictConstrainToURLs, got call=%+v refused=%+v", call, refused)
	}

	// Private runs propagate KeepNothing and ephemeral=true to sub-requests and session cleanup.
	rPriv := &Research{
		In: ResearchInput{
			SeedURLs: []string{"https://allowed.example/start"},
			Private:  true,
		},
		Record: AgentRunRecord{MaxPages: 5, Visibility: "private"},
	}
	mapCall, mapRef := rPriv.plan(LLMToolCall{Name: "map_site", Arguments: map[string]any{"url": "https://allowed.example/start"}})
	if mapRef != nil || mapCall == nil || !mapCall.KeepNothing || mapCall.Payload["ephemeral"] != true || mapCall.Payload["visibility"] != "private" {
		t.Fatalf("expected map_site under private to set KeepNothing, ephemeral, visibility; got %+v ref=%+v", mapCall, mapRef)
	}
	searchCall, searchRef := rPriv.plan(LLMToolCall{Name: "web_search", Arguments: map[string]any{"query": "confidential query"}})
	if searchRef != nil || searchCall == nil || !searchCall.KeepNothing || searchCall.Payload["ephemeral"] != true || searchCall.Payload["visibility"] != "private" {
		t.Fatalf("expected web_search under private to set KeepNothing, ephemeral, visibility; got %+v ref=%+v", searchCall, searchRef)
	}
	rPriv.Session = &browserSession{ID: "sess-1", URL: "https://allowed.example/start"}
	rPriv.closeSession()
	if len(rPriv.action.Close) != 1 || !rPriv.action.Close[0].KeepNothing || rPriv.action.Close[0].Payload["ephemeral"] != true {
		t.Fatalf("expected closeSession under private to propagate KeepNothing and ephemeral, got %+v", rPriv.action.Close)
	}
}

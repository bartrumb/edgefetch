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
}

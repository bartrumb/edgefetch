package agentloop

import (
	"slices"
	"testing"
)

func TestMidRunSearchHitsPopulateCandidateAdapters(t *testing.T) {
	t.Parallel()
	r := &Research{
		In: ResearchInput{
			Prompt: "find recent papers",
		},
		Record: AgentRunRecord{
			RoutedAdapters:    []string{},
			CandidateAdapters: []string{},
		},
	}
	preview := map[string]any{}
	r.readSearch(map[string]any{
		"results": []any{
			map[string]any{
				"title":   "Paper",
				"url":     "https://arxiv.org/abs/2401.00001",
				"content": "Sample snippet",
			},
		},
	}, preview)

	if !slices.Contains(r.Record.RoutedAdapters, "arxiv") {
		t.Fatalf("expected RoutedAdapters to contain arxiv, got %v", r.Record.RoutedAdapters)
	}
	if !slices.Contains(r.Record.CandidateAdapters, "arxiv") {
		t.Fatalf("expected mid-run search hits to populate CandidateAdapters with arxiv, got %v", r.Record.CandidateAdapters)
	}

	r.findExtractors(map[string]any{"query": "arxiv"})
	if !slices.Contains(r.Record.CandidateAdapters, "arxiv") {
		t.Fatalf("expected findExtractors to populate CandidateAdapters with arxiv, got %v", r.Record.CandidateAdapters)
	}
}

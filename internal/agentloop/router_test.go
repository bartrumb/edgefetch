package agentloop

import (
	"strings"
	"testing"
)

// A live run once routed six unrelated adapters (readthedocs-sphinx, tmdb, weather-gov, used-bikes-shopify, ...)
// for a plain "what version / how many are listed on this site" prompt: filler words such as "version", "site",
// "total" and "listed" substring-matched adapter names and their weak hits summed past every real signal.
func TestFindRelevantAdaptersRoutingIgnoresFillerWords(t *testing.T) {
	prompt := "What is the latest version of EdgeFetch listed on the site, and what is the total number of adapters listed?"
	got := FindRelevantAdapters(FindRelevantAdaptersInput{Query: prompt, URLs: []string{"https://edgefetch.dev/"}, Limit: 8, Routing: true})
	if len(got) != 0 {
		t.Fatalf("expected zero routed adapters for a filler-word prompt on an unindexed host, got %+v", got)
	}

	// A seed URL on an adapter's host is routed first, even when the prompt is all filler.
	byHost := FindRelevantAdapters(FindRelevantAdaptersInput{
		Query:   prompt,
		URLs:    []string{"https://arxiv.org/abs/2401.00001"},
		Limit:   8,
		Routing: true,
	})
	if len(byHost) == 0 || byHost[0].ID != "arxiv" {
		t.Fatalf("expected the URL-host adapter first, got %+v", byHost)
	}
	for _, m := range byHost[1:] {
		hostMatch := false
		for _, d := range m.Domains {
			d = strings.TrimPrefix(strings.TrimPrefix(d, "*."), "www.")
			if d == "arxiv.org" || strings.HasSuffix("arxiv.org", "."+d) {
				hostMatch = true
			}
		}
		if !hostMatch {
			t.Errorf("unexpected keyword-routed adapter %q (score %.1f) next to the URL-host match", m.ID, m.Score)
		}
	}

	// Real intent still routes on keywords alone.
	for q, want := range map[string]string{
		"Retrieve 10-K SEC EDGAR filings for CIK 0000320193":   "sec-edgar",
		"Check NIST NVD CVE-2025-12345 vulnerability severity": "nist-nvd",
	} {
		ms := FindRelevantAdapters(FindRelevantAdaptersInput{Query: q, Limit: 8, Routing: true})
		if len(ms) == 0 || ms[0].ID != want {
			t.Fatalf("%q: expected %s first, got %+v", q, want, ms)
		}
	}
}

func TestFindRelevantAdaptersShortTokenBoundaryMatching(t *testing.T) {
	matches := FindRelevantAdapters(FindRelevantAdaptersInput{
		Query: "yc hn",
		Limit: 10,
	})
	if len(matches) < 2 {
		t.Fatalf("expected at least 2 matches for 'yc hn', got %+v", matches)
	}

	topTwo := map[string]bool{
		matches[0].ID: true,
		matches[1].ID: true,
	}
	if !topTwo["ycombinator"] || !topTwo["hackernews"] {
		t.Fatalf("expected ycombinator and hackernews as top 2 matches for 'yc hn', got top2=[%s, %s] all=%+v", matches[0].ID, matches[1].ID, matches)
	}

	for _, m := range matches {
		switch m.ID {
		case "bicycle-tire-specs", "wheel-hub-specs", "sheldon-brown", "specialized", "sram-docs", "bicycle-blue-book", "used-bikes-shopify":
			t.Fatalf("short-token query 'yc hn' must not pad cycling/unrelated adapter %q (score=%.1f)", m.ID, m.Score)
		}
	}

	ycOnly := FindRelevantAdapters(FindRelevantAdaptersInput{Query: "yc", Limit: 5})
	if len(ycOnly) == 0 || ycOnly[0].ID != "ycombinator" {
		t.Fatalf("expected ycombinator #1 for 'yc', got %+v", ycOnly)
	}

	hnOnly := FindRelevantAdapters(FindRelevantAdaptersInput{Query: "hn", Limit: 5})
	if len(hnOnly) == 0 || hnOnly[0].ID != "hackernews" {
		t.Fatalf("expected hackernews #1 for 'hn', got %+v", hnOnly)
	}

	unlistedShort := FindRelevantAdapters(FindRelevantAdaptersInput{Query: "ab", Limit: 5})
	if len(unlistedShort) != 0 {
		t.Fatalf("expected 0 matches for unlisted 2-char token 'ab', got %+v", unlistedShort)
	}
}

func TestFindRelevantAdaptersThreeCharTokenBoundaryMatching(t *testing.T) {
	matches := FindRelevantAdapters(FindRelevantAdaptersInput{
		Query: "SEC 10-K",
		Limit: 10,
	})
	if len(matches) == 0 || !strings.HasPrefix(matches[0].ID, "sec-edgar") {
		t.Fatalf("expected sec-edgar adapter first for 'SEC 10-K', got %+v", matches)
	}
	for _, m := range matches {
		switch m.ID {
		case "cisa-advisories", "osv-ghsa", "schema-org-restaurant-menu":
			t.Fatalf("3-char query 'SEC 10-K' must not match substring %q (score=%.1f)", m.ID, m.Score)
		}
	}

	for query, wantSub := range map[string]string{
		"FDA": "fda",
		"CVE": "nvd",
		"NPM": "npm",
		"8-K": "sec-edgar",
	} {
		ms := FindRelevantAdapters(FindRelevantAdaptersInput{Query: query, Limit: 10})
		found := false
		for _, m := range ms {
			if strings.Contains(m.ID, wantSub) {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("%q: expected an adapter containing %q in top 10, got %+v", query, wantSub, ms)
		}
	}
}

func TestFindRelevantAdaptersRoutingRejectsSubstringAndOffHostNoise(t *testing.T) {
	// Prompt shape from live ChatGPT MCP test against EdgeFetch's own docs:
	// contains words like "only", "forms", "without", "metadata", "stdio", "remote", "schema"
	// which previously substring-matched "klaviyo-attentive-forms" ("Klaviyo & Attentive Onsite Forms (Read-Only)").
	docsPrompt := "Read only these two official EdgeFetch documentation pages without guessing, extract the supported MCP client names and JSON schema metadata, and distinguish local stdio transport forms from remote HTTP hub connections."
	withSeedURLs := FindRelevantAdapters(FindRelevantAdaptersInput{
		Query:   docsPrompt,
		URLs:    []string{"https://edgefetch.dev/start/quickstart/", "https://edgefetch.dev/start/mcp-clients/"},
		Limit:   8,
		Routing: true,
	})
	if len(withSeedURLs) != 0 {
		t.Fatalf("expected 0 routed adapters for docs prompt on unindexed edgefetch.dev seed URLs, got %+v", withSeedURLs)
	}

	withoutSeedURLs := FindRelevantAdapters(FindRelevantAdaptersInput{
		Query:   docsPrompt,
		Limit:   8,
		Routing: true,
	})
	if len(withoutSeedURLs) != 0 {
		t.Fatalf("expected 0 routed adapters for generic docs prompt without seed URLs, got %+v", withoutSeedURLs)
	}

	// Explicit mention of Klaviyo / klaviyo.com still routes klaviyo-attentive-forms.
	explicit := FindRelevantAdapters(FindRelevantAdaptersInput{
		Query:   "Inspect klaviyo attentive signup forms on klaviyo.com",
		Limit:   8,
		Routing: true,
	})
	foundKlaviyo := false
	for _, m := range explicit {
		if m.ID == "klaviyo-attentive-forms" {
			foundKlaviyo = true
			break
		}
	}
	if !foundKlaviyo {
		t.Fatalf("expected explicit klaviyo.com query to route klaviyo-attentive-forms, got %+v", explicit)
	}
}

func TestFormatPublicAgentResponseSeparatesUsedAndCandidateAdapters(t *testing.T) {
	// Case 1: Generic HTML/Markdown sources with a pre-fetch candidate adapter that was never used.
	recUnused := AgentRunRecord{
		ID:                "agt_diag_1",
		ThreadID:          "agt_diag_1",
		Status:            StatusCompleted,
		Effort:            EffortLow,
		MaxSteps:          4,
		MaxPages:          4,
		CandidateAdapters: []string{"arxiv"},
		RoutedAdapters:    []string{"arxiv"},
		Sources: []AgentSourceRef{
			{URL: "https://edgefetch.dev/start/quickstart/", Title: "Quick start", Via: "agent:site-x86"},
		},
		CreatedAt: 1700000000000,
		UpdatedAt: 1700000001000,
		ExpiresAt: 1700003600000,
	}
	outUnused := FormatPublicAgentResponse(recUnused, false)
	usedUnused, ok := outUnused["usedAdapters"].([]string)
	if !ok {
		t.Fatalf("expected usedAdapters []string in response, got %T (%v)", outUnused["usedAdapters"], outUnused["usedAdapters"])
	}
	if len(usedUnused) != 0 {
		t.Fatalf("expected empty usedAdapters when no source used an adapter, got %v", usedUnused)
	}
	candUnused, ok := outUnused["candidateAdapters"].([]string)
	if !ok || len(candUnused) != 1 || candUnused[0] != "arxiv" {
		t.Fatalf("expected candidateAdapters=[arxiv], got %T (%v)", outUnused["candidateAdapters"], outUnused["candidateAdapters"])
	}

	// Case 2: Sources actually extracted by adapters / MCP connectors appear deduplicated in usedAdapters.
	recUsed := AgentRunRecord{
		ID:                "agt_diag_2",
		ThreadID:          "agt_diag_2",
		Status:            StatusCompleted,
		Effort:            EffortLow,
		MaxSteps:          4,
		MaxPages:          4,
		CandidateAdapters: []string{"mcp:linear"},
		RoutedAdapters:    []string{"mcp:linear", "arxiv"},
		Sources: []AgentSourceRef{
			{URL: "https://arxiv.org/abs/2401.00001", ExtractorID: "arxiv"},
			{URL: "https://arxiv.org/abs/2401.00002", ExtractorID: "arxiv"},
			{URL: "mcp://linear/ENG-101", ExtractorID: "mcp:linear"},
		},
		Trace: []AgentTraceSpan{
			{Sequence: 1, Kind: "tool_call", Name: "scrape_url", Status: "ok", Input: map[string]any{"url": "https://arxiv.org/abs/2401.00001?token=secret"}},
			{Sequence: 2, Kind: "synthesis", Name: "final_answer", Status: "ok"},
		},
		CreatedAt: 1700000000000,
		UpdatedAt: 1700000001000,
		ExpiresAt: 1700003600000,
	}
	outUsed := FormatPublicAgentResponse(recUsed, false)
	used, ok := outUsed["usedAdapters"].([]string)
	if !ok || len(used) != 2 || used[0] != "arxiv" || used[1] != "mcp:linear" {
		t.Fatalf("expected usedAdapters=[arxiv mcp:linear], got %T (%v)", outUsed["usedAdapters"], outUsed["usedAdapters"])
	}
	steps, ok := outUsed["stepsSummary"].([]string)
	if !ok || len(steps) != 2 || steps[0] != "scrape_url arxiv.org/abs/2401.00001" || steps[1] != "final_answer" {
		t.Fatalf("expected secret-free stepsSummary even when includeTrace=false, got %#v", outUsed["stepsSummary"])
	}
}

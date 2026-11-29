package agentloop

import "testing"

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

package agentloop

import "testing"

func TestFindRelevantAdaptersRankingNoiseCut(t *testing.T) {
	hn := FindRelevantAdapters(FindRelevantAdaptersInput{Query: "Hacker News", Limit: 15})
	if len(hn) == 0 || hn[0].ID != "hackernews" {
		t.Fatalf("expected hackernews #1 for 'Hacker News', got %+v", hn)
	}
	if len(hn) > 3 {
		t.Fatalf("expected weak single-word 'news' hits cut for 'Hacker News', got %d matches: %+v", len(hn), hn)
	}

	gh := FindRelevantAdapters(FindRelevantAdaptersInput{
		Query: "github",
		Limit: 15,
		Adapters: []AdapterCatalogItem{
			{ID: "github-gist", Name: "GitHub Gists", Category: "developer", Domains: []string{"gist.github.com"}},
			{ID: "google-shopping-feed", Name: "Google Shopping Feed", Category: "commerce-social", Domains: []string{"merchants.google.com"}, ExampleURLs: []string{"https://raw.githubusercontent.com/example/feed.xml"}},
		},
	})
	for _, m := range gh {
		if m.ID == "google-shopping-feed" {
			t.Fatalf("google-shopping-feed must not match 'github' via raw.githubusercontent.com exampleUrl")
		}
	}
}

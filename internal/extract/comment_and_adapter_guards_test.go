package extract

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestHackerNewsCommentBreaksAndTruncationNotice(t *testing.T) {
	// Build a story with 71 comments (including <p> tags) to verify:
	// 1. <p> / </p> tags never jam adjacent sentences together.
	// 2. All 71 comments render without hitting the old hidden 60-comment clamp.
	children := make([]map[string]any, 0, 71)
	for i := 0; i < 71; i++ {
		text := fmt.Sprintf("Comment %d sentence one.<p>Sentence two.", i+1)
		children = append(children, map[string]any{
			"id":       1000 + i,
			"author":   fmt.Sprintf("user%d", i+1),
			"text":     text,
			"children": []any{},
		})
	}
	payload, err := json.Marshal(map[string]any{
		"id":         8863,
		"title":      "My YC app: Dropbox - Throw away your USB drive",
		"author":     "dhouston",
		"points":     100,
		"created_at": "2007-04-04T19:16:40.000Z",
		"url":        "http://www.getdropbox.com/u/2/screencast.html",
		"children":   children,
	})
	if err != nil {
		t.Fatalf("marshal fixture: %v", err)
	}
	doc, ok := FormatDeclarativeTwinByURL("https://news.ycombinator.com/item?id=8863", string(payload), "https://news.ycombinator.com/item?id=8863")
	if !ok || doc == nil {
		t.Fatalf("hackernews adapter did not format 71-comment payload")
	}
	if strings.Contains(doc.Markdown, "one.Sentence") {
		t.Fatalf("expected <p> break to separate sentences:\n%s", doc.Markdown)
	}
	if !strings.Contains(doc.Markdown, "Comment 71 sentence one. Sentence two.") {
		t.Fatalf("expected all 71 comments to render (no silent 60-comment clamp)")
	}
	if strings.Contains(doc.Markdown, "truncated by adapter limit") {
		t.Fatalf("unexpected truncation notice when all 71 comments fit")
	}

	// Build 300 comments to verify the explicit truncation notice fires at maxItems=250.
	many := make([]map[string]any, 0, 300)
	for i := 0; i < 300; i++ {
		many = append(many, map[string]any{
			"id":       2000 + i,
			"author":   fmt.Sprintf("u%d", i+1),
			"text":     fmt.Sprintf("Item %d", i+1),
			"children": []any{},
		})
	}
	manyPayload, err := json.Marshal(map[string]any{
		"id":       9999,
		"title":    "Busy Thread",
		"children": many,
	})
	if err != nil {
		t.Fatalf("marshal 300-comment fixture: %v", err)
	}
	docMany, okMany := FormatDeclarativeTwinByURL("https://news.ycombinator.com/item?id=9999", string(manyPayload), "https://news.ycombinator.com/item?id=9999")
	if !okMany || docMany == nil {
		t.Fatalf("hackernews adapter did not format 300-comment payload")
	}
	if !strings.Contains(docMany.Markdown, "_Showing 250 of 300 comments (truncated by adapter limit)._") {
		t.Fatalf("missing explicit truncation notice on 300-comment thread:\n%s", docMany.Markdown[max(0, len(docMany.Markdown)-300):])
	}
}

func TestEBikeStateLawsRejectsUnrelatedStatute(t *testing.T) {
	murderHTML := `<!doctype html><html><head><title>Sec. 609.185 MN Statutes</title></head><body><main><h1>609.185 MURDER IN THE FIRST DEGREE.</h1><p>Subdivision 1. Whoever does any of the following is guilty of murder in the first degree and shall be sentenced to imprisonment for life.</p></main></body></html>`
	if got := ApplyAdapterDSLV2HTML("e-bike-state-laws", murderHTML, "https://www.revisor.mn.gov/statutes/cite/609.185"); got != nil {
		t.Fatalf("e-bike-state-laws must NOT match unrelated MN criminal statute, got %+v", got)
	}
}

func TestArcXPDoesNotClaimDirectoryProse(t *testing.T) {
	dirHTML := `<!doctype html><html><head><title>Adapter Directory | EdgeFetch</title></head><body><main><h1>Adapter Directory</h1><p>Extracts Arc XP /pf/api/v3/content/fetch ANS JSON twins and inline Fusion.globalContent publisher articles from supported sites.</p></main></body></html>`
	if got := ApplyAdapterDSLV2HTML("arc-xp", dirHTML, "https://edgefetch.dev/adapters/directory/"); got != nil {
		t.Fatalf("arc-xp must NOT claim prose mentioning Fusion.globalContent, got %+v", got)
	}
}

func TestFindDeclarativeAdaptersRankingCleanliness(t *testing.T) {
	hn := FindDeclarativeAdapters("Hacker News", "", 15)
	if len(hn) == 0 || hn[0].ID != "hackernews" {
		t.Fatalf("expected hackernews #1 for 'Hacker News', got %+v", hn)
	}
	if len(hn) > 3 {
		t.Fatalf("expected generic 'news' outlets dropped for 'Hacker News', got %d results: %+v", len(hn), hn)
	}
	gh := FindDeclarativeAdapters("github", "", 15)
	for _, m := range gh {
		if m.ID == "google-shopping-feed" {
			t.Fatalf("google-shopping-feed must not match 'github'")
		}
	}
}

func TestAllowPageKeyTwinsDefaultOff(t *testing.T) {
	if allowPageKeyTwinsEnabled(nil) {
		t.Fatalf("allowPageKeyTwinsEnabled(nil) must default to false (opt-in)")
	}
	if allowPageKeyTwinsEnabled(BoolPtr(false)) {
		t.Fatalf("allowPageKeyTwinsEnabled(false) must be false")
	}
	if !allowPageKeyTwinsEnabled(BoolPtr(true)) {
		t.Fatalf("allowPageKeyTwinsEnabled(true) must be true")
	}
}

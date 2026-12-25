package docformat

import (
	"fmt"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/jobs"
)

func TestRenderPicksTheFormatterLikeTheHub(t *testing.T) {
	feed := `<?xml version="1.0"?><rss version="2.0"><channel><title>Feed</title><link>https://ex.com/</link><description>D</description>` +
		`<item><title>Post</title><link>https://ex.com/p</link><description>Body.</description></item></channel></rss>`
	cases := []struct {
		name  string
		in    Input
		kind  string
		title string
		has   string
	}{
		{"rss feed", Input{Body: feed, ContentType: "application/rss+xml", URL: "https://ex.com/feed.xml"}, KindFeed, "Feed", "## [Post](https://ex.com/p)"},
		{"feed with a BOM", Input{Body: string(rune(0xFEFF)) + feed, URL: "https://ex.com/feed"}, KindFeed, "Feed", "Post"},
		{"json document", Input{Body: `{"name":"parity","items":[1,2]}`, ContentType: "application/json", URL: "https://ex.com/d.json"}, KindJSON, "parity", "```json"},
		{"json by url", Input{Body: `{"name":"x"}`, ContentType: "text/plain", URL: "https://ex.com/d.json"}, KindJSON, "x", "```json"},
		{"json records", Input{Body: `[{"id":1,"title":"One"},{"id":2,"title":"Two"}]`, ContentType: "application/json", URL: "https://ex.com/r.json", ChunkRecords: true}, KindJSONRecords, "", "One"},
		{"records not chunked when off", Input{Body: `[{"id":1,"title":"One"}]`, ContentType: "application/json", URL: "https://ex.com/r.json"}, KindJSON, "", "One"},
		{"csv by content type", Input{Body: "a,b\n1,2\n", ContentType: "text/csv", URL: "https://ex.com/download"}, KindCSV, "", "| a | b |"},
		{"tsv by url", Input{Body: "a\tb\n1\t2\n", URL: "https://ex.com/t.tsv"}, KindCSV, "", "| a | b |"},
		{"vcard", Input{Body: "BEGIN:VCARD\nVERSION:4.0\nFN:Ada Lovelace\nEND:VCARD\n", ContentType: "text/vcard"}, KindVCard, "Ada Lovelace", "Ada Lovelace"},
		{"icalendar", Input{Body: "BEGIN:VCALENDAR\nVERSION:2.0\nBEGIN:VEVENT\nSUMMARY:Launch\nDTSTART:20261201T100000Z\nEND:VEVENT\nEND:VCALENDAR\n", ContentType: "text/calendar"}, KindICalendar, "", "Launch"},
		{"unified diff", Input{Body: "diff --git a/x.go b/x.go\n--- a/x.go\n+++ b/x.go\n@@ -1 +1 @@\n-a\n+b\n", ContentType: "text/plain", URL: "https://ex.com/c"}, KindPatch, "", "x.go"},
		{"source file", Input{Body: "package main\n\nfunc main() {}\n", ContentType: "text/plain", URL: "https://ex.com/main.go"}, KindSource, "main.go", "```go"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			doc := Render(c.in)
			if doc == nil {
				t.Fatalf("Render returned nil")
			}
			if doc.Kind != c.kind {
				t.Fatalf("kind %q, want %q (markdown %.120q)", doc.Kind, c.kind, doc.Markdown)
			}
			if c.title != "" && doc.Title != c.title {
				t.Errorf("title %q, want %q", doc.Title, c.title)
			}
			if !strings.Contains(doc.Markdown, c.has) {
				t.Errorf("markdown lacks %q:\n%s", c.has, doc.Markdown)
			}
		})
	}
}

func TestRenderFeedReturnsItemLinks(t *testing.T) {
	doc := Render(Input{Body: `<rss version="2.0"><channel><title>F</title><item><title>P</title><link>https://ex.com/p</link></item></channel></rss>`, URL: "https://ex.com/f"})
	if doc == nil || doc.Kind != KindFeed || len(doc.Links) == 0 || doc.Links[0] != "https://ex.com/p" {
		t.Fatalf("feed links: %+v", doc)
	}
}

func TestRenderRecordsCarryTheirChunks(t *testing.T) {
	doc := Render(Input{Body: `[{"id":1,"title":"One"},{"id":2,"title":"Two"},{"id":3,"title":"Three"}]`, ContentType: "application/json", URL: "https://ex.com/r", ChunkRecords: true, JSONFilter: "title=Two"})
	if doc == nil || doc.Kind != KindJSONRecords || doc.Records == nil {
		t.Fatalf("records: %+v", doc)
	}
	if doc.Records.TotalRecords != 3 || doc.Records.MatchedRecords != 1 || len(doc.Records.Chunks) != 1 {
		t.Fatalf("filter: total %d matched %d chunks %d", doc.Records.TotalRecords, doc.Records.MatchedRecords, len(doc.Records.Chunks))
	}
}

func TestRenderLeavesOtherBodiesToTheCaller(t *testing.T) {
	for name, in := range map[string]Input{
		"empty":                    {},
		"plain text":               {Body: "Plain notes.\nSecond line.\n", ContentType: "text/plain", URL: "https://ex.com/notes.txt"},
		"json without a json hint": {Body: `{"a":1}`, ContentType: "text/plain", URL: "https://ex.com/a"},
		"invalid json":             {Body: `{"a":`, ContentType: "application/json", URL: "https://ex.com/a.json"},
		"csv without a csv hint":   {Body: "a,b\n1,2\n", ContentType: "text/plain", URL: "https://ex.com/a"},
	} {
		if doc := Render(in); doc != nil {
			t.Errorf("%s: Render claimed it as %q", name, doc.Kind)
		}
	}
}

func TestRenderVCardAlwaysAnswers(t *testing.T) {
	doc := Render(Input{Body: "not really a card", ContentType: "text/vcard"})
	if doc == nil || doc.Kind != KindVCard || doc.Markdown == "" {
		t.Fatalf("vcard fallback: %+v", doc)
	}
}

func TestLooksLikeHTML(t *testing.T) {
	for body, want := range map[string]bool{
		"<!DOCTYPE html><p>x":         true,
		"  <html><body>x":             true,
		"intro <main>x</main>":        true,
		`<?xml version="1.0"?><rss/>`: false,
		`{"a":"<b>"}`:                 false,
	} {
		if got := LooksLikeHTML(body, ""); got != want {
			t.Errorf("LooksLikeHTML(%q) = %v, want %v", body, got, want)
		}
	}
	if !LooksLikeHTML("{}", "text/html; charset=utf-8") {
		t.Error("an html content type is HTML whatever the body")
	}
}

func TestRenderFallsBackToJSONForLargeRecordArrays(t *testing.T) {
	var many strings.Builder
	many.WriteByte('[')
	for i := 0; i <= jobs.MaxChunkJSONRecords; i++ {
		if i > 0 {
			many.WriteByte(',')
		}
		fmt.Fprintf(&many, `{"id":%d,"title":"t"}`, i)
	}
	many.WriteByte(']')
	doc := Render(Input{
		Body:         many.String(),
		ContentType:  "application/json",
		URL:          "https://ex.com/many.json",
		ChunkRecords: true,
	})
	if doc == nil || doc.Kind != KindJSON {
		t.Fatalf("expected fallback KindJSON for >MaxChunkJSONRecords array, got %+v", doc)
	}
}

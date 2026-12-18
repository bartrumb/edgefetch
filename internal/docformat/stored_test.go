package docformat

import (
	"strings"
	"testing"
)

func TestRenderStored(t *testing.T) {
	const page = "https://shop.example.com/post"
	for _, tc := range []struct {
		name         string
		in           StoredInput
		title, state string
		has, hasNot  string
	}{
		{"html", StoredInput{Body: `<html lang="en"><title>Trail guide</title><body><nav>Menu entry</nav><main><h1>Trail guide</h1><p>` + strings.Repeat("Ride the ridge at dawn. ", 20) + `</p></main></body></html>`, ContentType: "text/html", URL: page}, "Trail guide", "active", "Ride the ridge", "Menu entry"},
		{"html without a content type", StoredInput{Body: "<!doctype html><title>A</title><body><p>Some words here</p></body>", URL: page}, "A", "", "Some words here", "<p>"},
		{"own title wins", StoredInput{Body: "# From page\n\nText", ContentType: "text/markdown", URL: page, Title: "From <b>tab</b>"}, "From &lt;b>tab&lt;/b>", "", "Text", ""},
		{"markdown front matter", StoredInput{Body: "---\ntitle: Release notes\n---\n\nFixed a bug.", ContentType: "text/markdown", URL: page}, "Release notes", "", "Fixed a bug.", "title:"},
		{"markdown heading", StoredInput{Body: "# Setup\n\nRun it.", ContentType: "text/markdown", URL: page}, "Setup", "", "Run it.", ""},
		{"feed", StoredInput{Body: `<?xml version="1.0"?><rss version="2.0"><channel><title>News</title><item><title>First story</title><link>https://example.com/1</link></item></channel></rss>`, ContentType: "application/rss+xml", URL: page}, "News", "", "First story", "<item>"},
		{"table", StoredInput{Body: "name,price\nBell,12\n", ContentType: "text/csv", URL: "https://example.com/parts.csv"}, "parts.csv", "", "| Bell | 12 |", ""},
		{"script in markdown", StoredInput{Body: "Hello <script>alert(1)</script> [x](javascript:alert(1))", ContentType: "text/markdown", URL: page}, "", "", "Hello", "](javascript:"},
		{"missing page", StoredInput{Body: "# Page not found\n\nThe page you are looking for does not exist.", ContentType: "text/markdown", URL: page}, "Page not found", "soft_404", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := RenderStored(tc.in)
			if got == nil {
				t.Fatal("nil document")
			}
			if got.Title != tc.title {
				t.Errorf("title = %q, want %q", got.Title, tc.title)
			}
			if tc.state != "" && got.State != tc.state {
				t.Errorf("state = %q, want %q", got.State, tc.state)
			}
			if !strings.Contains(got.Markdown, tc.has) {
				t.Errorf("markdown lacks %q:\n%s", tc.has, got.Markdown)
			}
			if tc.hasNot != "" && strings.Contains(got.Markdown, tc.hasNot) {
				t.Errorf("markdown has %q:\n%s", tc.hasNot, got.Markdown)
			}
			if strings.Contains(got.Markdown, "<script") {
				t.Errorf("markup left in:\n%s", got.Markdown)
			}
		})
	}
}

func TestRenderStoredRefusesBinary(t *testing.T) {
	for name, in := range map[string]StoredInput{
		"pdf":                {Body: "%PDF-1.7\n...", ContentType: "text/html"},
		"png":                {Body: "\x89PNG\r\n\x1a\n" + strings.Repeat("\x00", 64), ContentType: "text/plain"},
		"image content type": {Body: "words", ContentType: "image/webp"},
		"zip content type":   {Body: "words", ContentType: "application/zip"},
	} {
		if got := RenderStored(in); got != nil {
			t.Errorf("%s: got %+v, want nil", name, got)
		}
	}
}

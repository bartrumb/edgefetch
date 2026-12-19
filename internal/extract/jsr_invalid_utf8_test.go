package extract

import (
	"strings"
	"testing"
)

// Invalid UTF-8 grows when it is lower-cased as Unicode, so an offset found in that copy pointed past the page.
func TestJSRPageSurvivesInvalidUTF8(t *testing.T) {
	page := strings.Repeat("\xff", 400) + "\nSkip to main content\n# @std/path\nText about paths."
	doc := runMarkdownCleanPresetDeclHTML("jsr_io", &htmlExtractContextDeclHTML{currentMD: page, currentMDReady: true}, "jsr-io")
	if doc == nil || !strings.Contains(doc.Markdown, "Text about paths.") || strings.Contains(doc.Markdown, "Skip to main") {
		t.Fatalf("got %+v", doc)
	}
}

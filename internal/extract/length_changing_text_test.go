package extract

import (
	"strings"
	"testing"
)

// strings.ToLower makes these longer or shorter, so a position found in a lowered page is wrong in the page itself.
var lengthChangingText = []string{strings.Repeat("\xff", 400), strings.Repeat("\u0130", 400), strings.Repeat("\u212a", 400)}

func TestLengthChangingTextDoesNotPanic(t *testing.T) {
	for _, odd := range lengthChangingText {
		for _, page := range []string{
			`<html><body><p>` + odd + `</p><div class="loading_container"></div></body></html>`,
			`<html><body><p>` + odd + `</p><div id="root"></div></body></html>`,
			`<html><body><p>` + odd + `</p><app-root></app-root></body></html>`,
		} {
			if !IsObviousUnhydratedCSRShell(page) {
				t.Errorf("empty app shell not recognised behind %q", odd[:4])
			}
			ExtractHTMLDocumentFull(page, FullExtractOptions{BaseURL: "https://example.com/", OnlyMainContent: true})
		}
		ics := "BEGIN:VCALENDAR\r\nX-WR-CALDESC:" + odd + "\r\nBEGIN:VEVENT\r\nSUMMARY:Spring ride\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"
		if doc := FormatICalendarToMarkdown(ics); doc == nil || !strings.Contains(doc.Markdown, "Spring ride") {
			t.Errorf("calendar event lost behind %q", odd[:4])
		}
	}
}

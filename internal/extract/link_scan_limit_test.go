package extract

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

var (
	linkScanRE = regexp.MustCompile(`(?m)^ +(\w+):\n +css: ([^\n]*)\n +maxItems: (\d+)`)
	bareLinkRE = regexp.MustCompile(`(^|[ ,"])a\[href\]"?$`)
)

// A list of all links that is filtered afterwards must not be cut short first: menus alone can hold 150 links, and the
// wanted ones then never reach the filter.
func TestFilteredLinkListsScanEnoughLinks(t *testing.T) {
	files, err := filepath.Glob("adapters/*/*/adapter.yaml")
	if err != nil || len(files) < 400 {
		t.Fatalf("found %d adapters, err %v", len(files), err)
	}
	seen := 0
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		spec := strings.ReplaceAll(string(b), "\r\n", "\n")
		for _, m := range linkScanRE.FindAllStringSubmatch(spec, -1) {
			if !bareLinkRE.MatchString(strings.TrimSpace(m[2])) ||
				!regexp.MustCompile(`arrayPath: `+m[1]+`\n +filter:`).MatchString(spec) {
				continue
			}
			seen++
			if n, _ := strconv.Atoi(m[3]); n < 500 {
				t.Errorf("%s: %s keeps only the first %d links before filtering; use maxItems: 500", f, m[1], n)
			}
		}
	}
	if seen < 30 {
		t.Fatalf("checked only %d link lists; the spec layout changed and this test no longer sees them", seen)
	}
}

func TestFinalsiteCalendarBelowALongMenu(t *testing.T) {
	var b strings.Builder
	b.WriteString(`<!doctype html><html><head><title>Calendar - Example Public Schools</title></head><body><nav class="fsElement fsNavigation">`)
	for i := range 200 {
		fmt.Fprintf(&b, `<a href="/menu/%d">Menu %d</a>`, i, i)
	}
	b.WriteString(`</nav><main><h1>Calendar</h1><div class="fsElement fsCalendar">`)
	for i := range 12 {
		fmt.Fprintf(&b, `<a class="fsCalendarEventLink" href="/calendar/event-details/~occur-id/%d">School Event %d</a>`, i, i)
	}
	b.WriteString(`</div></main></body></html>`)
	doc := ExtractHTMLDocumentFull(b.String(), FullExtractOptions{BaseURL: "https://www.example.org/calendar", OnlyMainContent: true})
	if doc.ExtractorID != "finalsite" || strings.Count(doc.Markdown, "/calendar/event-details/") < 12 {
		t.Fatalf("extractor = %q, Markdown:\n%s", doc.ExtractorID, doc.Markdown)
	}
}

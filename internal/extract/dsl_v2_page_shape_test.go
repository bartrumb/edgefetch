package extract

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// These pages have the shapes that tidy fixtures miss: no <main>, a search form and a layout table ahead of the content,
// and a service notice on a long page. Each one made a migrated spec return worse output than the Go code it replaced.
func TestDSLV2SpecsOnUntidyPages(t *testing.T) {
	filler := strings.Repeat(`<p>Background paragraph about the record on this page.</p>`, 400)
	for _, c := range []struct {
		name, id, url, page string
		want, reject        []string
	}{
		{
			name: "menus are dropped when the page has no main element",
			id:   "exploit-db",
			url:  "https://www.exploit-db.com/exploits/51000",
			page: `<html><head><title>Example Server 3.0 - Remote Code Execution - Multiple webapps Exploit</title></head><body>` +
				`<nav class="sidebar"><ul><li><a href="/google-hacking-database">Menu Google Hacking</a></li><li><a href="/papers">Menu Papers</a></li></ul></nav>` +
				`<div class="content"><h1>Example Server 3.0 - Remote Code Execution</h1><p>EDB-ID: 51000</p><pre><code># Exploit Title: Example Server 3.0
# Platform: multiple</code></pre>` + filler + `</div><footer>Menu Footer</footer></body></html>`,
			want:   []string{"Example Server 3.0", "Platform: multiple"},
			reject: []string{"Menu Google Hacking", "Menu Papers", "Menu Footer"},
		},
		{
			name: "the case number comes from the record, not the search hint",
			id:   "nlrb-cases",
			url:  "https://www.nlrb.gov/case/13-CA-394913",
			page: `<html><head><title>Example Stores | National Labor Relations Board</title></head><body>` +
				`<form><b>Case Number:</b> e.g. 22-CA-029179</form><table><tr><td>Layout</td><td>Help</td></tr></table>` +
				`<main><div id="block-mainpagecontent"><h1>Example Stores</h1><p><b>Case Number:</b> 13-CA-394913</p><p><b>Status:</b> Open</p>` +
				`<table><tr><th>Date</th><th>Document</th></tr><tr><td>2026-09-15</td><td>Charge</td></tr></table>` +
				`<table><tr><td>Charged Party</td><td>Example Stores Inc.</td></tr></table></div></main></body></html>`,
			want:   []string{"13-CA-394913", "Charge", "Example Stores Inc."},
			reject: []string{"22-CA-029179", "Layout"},
		},
		{
			name: "paragraph breaks survive",
			id:   "wild-apricot",
			url:  "https://www.example.org/event-6925405",
			page: string(wildApricotTwoParagraphs(t)),
			want: []string{"pharmacy residents.\n\nAlpha paragraph describes the first topic in enough detail to count.\n\nBravo paragraph"},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			doc := ExtractHTMLDocumentFull(c.page, FullExtractOptions{BaseURL: c.url, OnlyMainContent: true})
			if doc.ExtractorID != c.id {
				t.Fatalf("extractor = %q, want %q", doc.ExtractorID, c.id)
			}
			for _, w := range c.want {
				if !strings.Contains(doc.Markdown, w) {
					t.Errorf("missing %q in:\n%s", w, doc.Markdown)
				}
			}
			for _, r := range c.reject {
				if strings.Contains(doc.Markdown, r) {
					t.Errorf("unexpected %q in:\n%s", r, doc.Markdown)
				}
			}
		})
	}
}

func wildApricotTwoParagraphs(t *testing.T) []byte {
	t.Helper()
	raw, err := os.ReadFile("adapters/commerce-social/wild-apricot/fixtures/default.json")
	if err != nil {
		t.Fatal(err)
	}
	var fx struct {
		MockPayload string `json:"mockPayload"`
	}
	if err := json.Unmarshal(raw, &fx); err != nil {
		t.Fatal(err)
	}
	extra := "</p><p>Alpha paragraph describes the first topic in enough detail to count.</p><p>Bravo paragraph describes the second topic in enough detail to count.</p>"
	return []byte(strings.Replace(fx.MockPayload, "</p>", extra, 1))
}

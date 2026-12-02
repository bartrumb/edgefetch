package extract

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func loadRecordsFixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "records", name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return string(b)
}

func countListRecordsDeep(recs []ListRecord) (n, maxDepth int) {
	for _, r := range recs {
		n++
		if r.Depth > maxDepth {
			maxDepth = r.Depth
		}
		cn, cd := countListRecordsDeep(r.Children)
		n += cn
		if cd > maxDepth {
			maxDepth = cd
		}
	}
	return n, maxDepth
}

func TestExtractListRecordsFixtures(t *testing.T) {
	tests := []struct {
		name    string
		fixture string
		base    string
		check   func(t *testing.T, recs []ListRecord)
	}{
		{
			name: "search results", fixture: "search_results.html", base: "https://find.example/search?q=widgets",
			check: func(t *testing.T, recs []ListRecord) {
				if len(recs) != 4 {
					t.Fatalf("want 4 results, got %d: %+v", len(recs), recs)
				}
				r := recs[0]
				if r.Title != "Alpha Widgets: the complete guide to widget design" || r.URL != "https://alpha.example/widgets" {
					t.Errorf("first result title/url = %q %q", r.Title, r.URL)
				}
				if !strings.HasPrefix(r.Text, "Everything you need to know") {
					t.Errorf("snippet = %q", r.Text)
				}
				if recs[1].URL != "https://find.example/r?u=beta" {
					t.Errorf("relative url not resolved: %q", recs[1].URL)
				}
				if len(recs[3].Fields) != 0 {
					t.Errorf("title text must not become a label:value field: %v", recs[3].Fields)
				}
				if recs[1].Date != "Mar 3, 2026" {
					t.Errorf("date = %q", recs[1].Date)
				}
			},
		},
		{
			name: "product grid", fixture: "product_grid.html", base: "https://shop.example/c/kettles",
			check: func(t *testing.T, recs []ListRecord) {
				if len(recs) != 4 {
					t.Fatalf("want 4 products, got %d: %+v", len(recs), recs)
				}
				want := []struct{ title, price, url, image string }{
					{"Copperline Stovetop Kettle 2L", "$49.99", "https://shop.example/p/101", "https://shop.example/img/101.jpg"},
					{"Northwind Electric Kettle 1.7L", "$34.00", "https://shop.example/p/102", "https://shop.example/img/102.jpg"},
					{"Pebble Glass Kettle with Infuser", "€27,50", "https://shop.example/p/103", "https://shop.example/img/103.jpg"},
					{"Fieldstone Camping Kettle", "$19.95", "https://shop.example/p/104", "https://shop.example/img/104.jpg"},
				}
				for i, w := range want {
					r := recs[i]
					if r.Title != w.title || r.Price != w.price || r.URL != w.url || r.Image != w.image {
						t.Errorf("product %d = %+v, want %+v", i, r, w)
					}
				}
				if recs[0].Rating == "" || !strings.Contains(recs[0].Rating, "★") && !strings.Contains(recs[0].Rating, "4.5") {
					t.Errorf("rating = %q", recs[0].Rating)
				}
				if recs[0].Counts["reviews"] != "128 reviews" {
					t.Errorf("counts = %v", recs[0].Counts)
				}
			},
		},
		{
			name: "job list", fixture: "job_list.html", base: "https://jobs.example/",
			check: func(t *testing.T, recs []ListRecord) {
				if len(recs) != 3 {
					t.Fatalf("want 3 jobs, got %d", len(recs))
				}
				r := recs[0]
				if r.Title != "Senior Backend Engineer" || r.URL != "https://jobs.example/jobs/1842" {
					t.Errorf("job title/url = %q %q", r.Title, r.URL)
				}
				if r.Fields["company"] != "Orchardly" || r.Fields["location"] != "Remote (EU)" || r.Fields["salary"] != "€80k–€95k" {
					t.Errorf("job fields = %v", r.Fields)
				}
				if r.Price != "" {
					t.Errorf("salary must not be duplicated into price: %q", r.Price)
				}
				if r.Date != "Posted 2 days ago" {
					t.Errorf("date = %q", r.Date)
				}
				if !strings.HasPrefix(r.Text, "Build the order pipeline") {
					t.Errorf("text = %q", r.Text)
				}
				if recs[1].Fields["Team"] != "Growth" {
					t.Errorf("dt/dd field missing: %v", recs[1].Fields)
				}
				if recs[2].Fields["Type"] != "Full-time" {
					t.Errorf("label:value field missing: %v", recs[2].Fields)
				}
			},
		},
		{
			name: "nested comment thread", fixture: "comment_thread.html", base: "https://threads.example/item?id=9",
			check: func(t *testing.T, recs []ListRecord) {
				if len(recs) != 3 {
					t.Fatalf("want 3 top-level comments, got %d: %+v", len(recs), recs)
				}
				c := recs[0]
				if c.Author != "marlow" || c.Date != "4 hours ago" || c.Score != "42 points" || c.Depth != 0 {
					t.Errorf("top comment = %+v", c)
				}
				if !strings.HasPrefix(c.Text, "I have used the same modal editor") {
					t.Errorf("comment text = %q", c.Text)
				}
				if len(c.Children) != 1 || c.Children[0].Author != "tansy" || c.Children[0].Depth != 1 {
					t.Fatalf("children = %+v", c.Children)
				}
				d3 := c.Children[0].Children[0].Children[0]
				if d3.Depth != 3 || d3.Author != "orrin" || len(d3.Children) != 0 {
					t.Errorf("depth-3 reply = %+v (deeper levels must be dropped)", d3)
				}
				if len(recs[1].Children) != 0 || len(recs[2].Children) != 1 {
					t.Errorf("sibling children counts = %d %d", len(recs[1].Children), len(recs[2].Children))
				}
				n, maxDepth := countListRecordsDeep(recs)
				if n != 7 || maxDepth != MaxListRecordDepth {
					t.Errorf("total=%d maxDepth=%d", n, maxDepth)
				}
			},
		},
		{
			name: "plain article", fixture: "article.html", base: "https://journal.example/repot",
			check: func(t *testing.T, recs []ListRecord) {
				if recs != nil {
					t.Fatalf("article must yield no records, got %+v", recs)
				}
			},
		},
		{
			name: "nav menu plus real list", fixture: "nav_and_list.html", base: "https://rentals.example/",
			check: func(t *testing.T, recs []ListRecord) {
				if len(recs) != 3 {
					t.Fatalf("want the 3 listings, got %d: %+v", len(recs), recs)
				}
				r := recs[0]
				if r.Title != "Bright two-bedroom flat by the marina" || r.Price != "£1,450 pcm" || r.Address != "14 Quay Street, Harborview" || r.Phone != "01234 567890" {
					t.Errorf("listing = %+v", r)
				}
				if r.URL != "https://rentals.example/l/77" {
					t.Errorf("url = %q", r.URL)
				}
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			recs := ExtractListRecords(loadRecordsFixture(t, tc.fixture), tc.base)
			tc.check(t, recs)
			if os.Getenv("EF_DUMP_RECORDS") != "" {
				b, _ := json.MarshalIndent(recs, "", "  ")
				t.Logf("%s", b)
			}
		})
	}
}

// Regressions found by running the extractor on real list pages (link aggregator, encyclopedia article, hosted job
// board, quote list, utility-class storefront, book grid). Fixtures reproduce each page's shape with invented names.
func TestExtractListRecordsRealShapeRegressions(t *testing.T) {
	tests := []struct {
		name, fixture, base string
		check               func(t *testing.T, recs []ListRecord)
	}{
		{
			// Records split over a title row + meta row + spacer in a headerless layout table; a "title" cell that only
			// holds the rank; the author link has no class and follows a bare "by".
			name: "layout table split rows", fixture: "layout_table_rows.html", base: "https://linkpile.example/",
			check: func(t *testing.T, recs []ListRecord) {
				if len(recs) != 3 {
					t.Fatalf("want 3 stories, got %d: %+v", len(recs), recs)
				}
				r := recs[0]
				if r.Title != "Rebuilding a kettle controller from scratch" || r.URL != "https://kettleworks.example/post" {
					t.Errorf("title/url = %q %q", r.Title, r.URL)
				}
				if r.Score != "212 points" || r.Author != "quillon" || r.Date != "3 hours ago" || r.Counts["comments"] != "88 comments" {
					t.Errorf("meta row not merged: %+v", r)
				}
				if r.Fields["source"] != "kettleworks.example" {
					t.Errorf("source = %q", r.Fields["source"])
				}
				if recs[2].URL != "https://linkpile.example/item?id=103" {
					t.Errorf("self post url = %q", recs[2].URL)
				}
			},
		},
		{
			// Article sections (heading + several paragraphs) repeat and carry links, but are prose.
			name: "article sections are not records", fixture: "article_sections.html", base: "https://openpedia.example/wiki/Kettle",
			check: func(t *testing.T, recs []ListRecord) {
				if recs != nil {
					t.Fatalf("want nil, got %+v", recs)
				}
			},
		},
		{
			// Job rows nested inside department blocks become the department's children; a link wrapping several
			// blocks takes its title from the first block only.
			name: "department blocks with job rows", fixture: "department_jobs.html", base: "https://boards.example/tallowbrook",
			check: func(t *testing.T, recs []ListRecord) {
				if len(recs) != 3 || recs[0].Title != "Engineering" || len(recs[0].Children) != 2 {
					t.Fatalf("departments = %+v", recs)
				}
				j := recs[0].Children[0]
				if j.Title != "Backend Engineer, Payments" || j.URL != "https://boards.example/tallowbrook/jobs/501" || j.Depth != 1 || j.Fields["location"] != "Remote, Canada" {
					t.Errorf("job = %+v", j)
				}
				if recs[0].Children[1].Fields["location"] != "Remote, Europe" {
					t.Errorf("short metadata location missing: %+v", recs[0].Children[1])
				}
				if n, _ := countListRecordsDeep(recs); n != 9 {
					t.Errorf("total records = %d", n)
				}
			},
		},
		{
			// No title: a tag link is never promoted to title; the quote span is the text without the byline;
			// "Tags:" is a label and repeated tag links are joined.
			name: "quote cards", fixture: "quote_cards.html", base: "https://sayings.example/",
			check: func(t *testing.T, recs []ListRecord) {
				if len(recs) != 3 {
					t.Fatalf("want 3 quotes, got %d", len(recs))
				}
				r := recs[2]
				if r.Title != "" {
					t.Errorf("tag link became title: %q", r.Title)
				}
				if r.Text != "“Every map is wrong somewhere; the useful ones admit where.”" || r.Author != "Ines Marchetti" {
					t.Errorf("text/author = %q / %q", r.Text, r.Author)
				}
				if r.Fields["tags"] != "maps, honesty-in-practice" {
					t.Errorf("tags = %q", r.Fields["tags"])
				}
			},
		},
		{
			// Utility classes (flex, relative, ...) shared by inner elements must not turn them into child records.
			name: "utility class cards", fixture: "utility_class_cards.html", base: "https://larchmere.example/collections/boots",
			check: func(t *testing.T, recs []ListRecord) {
				if len(recs) != 3 {
					t.Fatalf("want 3 cards, got %d: %+v", len(recs), recs)
				}
				r := recs[0]
				if r.Title != "Trail Boot Mid" || r.Price != "$129" || r.URL != "https://larchmere.example/products/trail-boot-moss" || len(r.Children) != 0 {
					t.Errorf("card = %+v", r)
				}
				if r.Image != "https://larchmere.example/img/trail-moss.jpg" || r.Fields["color"] != "Moss Green" {
					t.Errorf("image/color = %q / %v", r.Image, r.Fields)
				}
			},
		},
		{
			// Truncated link text is expanded from the link's title attribute; a rating shown only as a class token.
			name: "book grid", fixture: "book_grid.html", base: "https://paperlane.example/",
			check: func(t *testing.T, recs []ListRecord) {
				if len(recs) != 3 {
					t.Fatalf("want 3 books, got %d", len(recs))
				}
				if recs[0].Title != "The Lantern Keeper's Almanac" || recs[0].Rating != "Four" || recs[0].Price != "£23.10" {
					t.Errorf("book = %+v", recs[0])
				}
				if recs[0].Fields["availability"] != "In stock" {
					t.Errorf("availability = %v", recs[0].Fields)
				}
				if recs[1].Title != "Salt and Cedar" || recs[2].Title != "A Short History of Rope" {
					t.Errorf("titles = %q %q", recs[1].Title, recs[2].Title)
				}
			},
		},
		{
			// Short (< 25 char) colourway, variant, and tag slots under the title are kept instead of dropped.
			name: "short colour, variant and tag slots", fixture: "short_field_slots.html", base: "https://meadowlark.example/collections/shoes",
			check: func(t *testing.T, recs []ListRecord) {
				if len(recs) != 3 {
					t.Fatalf("want 3 products, got %d: %+v", len(recs), recs)
				}
				if recs[0].Title != "Wool Strider" || recs[0].Price != "$110" || recs[0].Fields["color"] != "Natural Black" || recs[0].Fields["variant"] != "Regular Fit" || recs[0].Fields["tags"] != "Merino" {
					t.Errorf("product 0 = %+v", recs[0])
				}
				if recs[1].Fields["color"] != "Mist Grey" || recs[1].Fields["variant"] != "Wide Fit" || recs[2].Fields["color"] != "Cedar Bark" {
					t.Errorf("products 1..2 = %+v %+v", recs[1], recs[2])
				}
			},
		},
		{
			// Consistent "Department • Workplace/Location" meta line across all job records splits into fields.department and fields.location.
			name: "job meta separator split", fixture: "job_meta_separator.html", base: "https://careers.hearthstone.example/positions/",
			check: func(t *testing.T, recs []ListRecord) {
				if len(recs) != 3 {
					t.Fatalf("want 3 positions, got %d: %+v", len(recs), recs)
				}
				if recs[0].Fields["department"] != "Account Management" || recs[0].Fields["location"] != "Hybrid - Be close to an office" {
					t.Errorf("position 0 fields = %v", recs[0].Fields)
				}
				if recs[1].Fields["department"] != "Early Career Program: Intern" || recs[1].Fields["location"] != "Hybrid - Be close to an office" {
					t.Errorf("position 1 fields = %v", recs[1].Fields)
				}
				if _, bogus := recs[1].Fields["Early Career Program"]; bogus {
					t.Errorf("colon inside department segment must not create bogus label field: %v", recs[1].Fields)
				}
				if recs[2].Fields["department"] != "Platform Trust" || recs[2].Fields["location"] != "Live and Work Anywhere" {
					t.Errorf("position 2 fields = %v", recs[2].Fields)
				}
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tc.check(t, ExtractListRecords(loadRecordsFixture(t, tc.fixture), tc.base))
		})
	}
}

// A short span next to a longer sibling text must not replace the parent's fuller text ("Department • Location").
func TestExtractListRecordsSnippetKeepsParentTextOverShortSpan(t *testing.T) {
	var b strings.Builder
	b.WriteString("<html><body><main><ul>")
	for _, j := range [][2]string{{"Field Technician", "Installations"}, {"Route Planner", "Logistics Planning"}, {"Warehouse Lead", "Fulfilment Centre"}} {
		b.WriteString(`<li class="role"><a href="/roles/` + strings.ReplaceAll(strings.ToLower(j[0]), " ", "-") + `">` + j[0] +
			`</a><div><span>` + j[1] + `</span> • <span>Hybrid - close to an office</span></div></li>`)
	}
	b.WriteString("</ul></main></body></html>")
	recs := ExtractListRecords(b.String(), "https://roles.example/")
	if len(recs) != 3 {
		t.Fatalf("want 3 roles, got %d", len(recs))
	}
	if recs[0].Text != "Installations • Hybrid - close to an office" {
		t.Errorf("text = %q", recs[0].Text)
	}
	if recs[0].Fields["department"] != "Installations" || recs[0].Fields["location"] != "Hybrid - close to an office" {
		t.Errorf("expected consistent meta split into department/location, got %v", recs[0].Fields)
	}

	// When the separator pattern is NOT consistent across all records, no department/location split is invented.
	inconsistent := strings.Replace(b.String(), "<span>Warehouse Lead", "<span>Warehouse", 1)
	inconsistent = strings.Replace(inconsistent, "<span>Fulfilment Centre</span> • <span>Hybrid - close to an office</span>", "<span>Join our fulfilment warehouse shift operations team</span>", 1)
	recsInconsistent := ExtractListRecords(inconsistent, "https://roles.example/")
	if len(recsInconsistent) != 3 || len(recsInconsistent[0].Fields) != 0 {
		t.Errorf("inconsistent separator must not split into department/location: %+v", recsInconsistent)
	}
}

func TestExtractListRecordsTableWithHeader(t *testing.T) {
	html := `<html><body><main><table><thead><tr><th>Package</th><th>Version</th><th>Downloads</th></tr></thead><tbody>
<tr><td><a href="/pkg/lumen">lumen</a></td><td>2.4.1</td><td>1,204,330</td></tr>
<tr><td><a href="/pkg/quill-core">quill-core</a></td><td>0.9.0</td><td>88,410</td></tr>
<tr><td><a href="/pkg/sparrowdb">sparrowdb</a></td><td>5.0.2</td><td>530,002</td></tr>
</tbody></table></main></body></html>`
	recs := ExtractListRecords(html, "https://registry.example/")
	if len(recs) != 3 {
		t.Fatalf("want 3 rows, got %d: %+v", len(recs), recs)
	}
	if recs[0].Title != "lumen" || recs[0].URL != "https://registry.example/pkg/lumen" || recs[0].Fields["Version"] != "2.4.1" || recs[0].Fields["Downloads"] != "1,204,330" {
		t.Errorf("row = %+v", recs[0])
	}
	noHeader := strings.NewReplacer("<thead><tr><th>Package</th><th>Version</th><th>Downloads</th></tr></thead>", "").Replace(html)
	// Without a header row the rows are a layout table: they still qualify through the regular list rules (linked,
	// substantive rows), but no header-keyed fields are invented.
	got := ExtractListRecords(noHeader, "https://registry.example/")
	if len(got) != 3 || got[0].Title != "lumen" || len(got[0].Fields) != 0 {
		t.Errorf("headerless table rows = %+v", got)
	}
}

func TestExtractListRecordsCustomElementAttributes(t *testing.T) {
	var b strings.Builder
	b.WriteString("<html><body><main>")
	for i, title := range []string{"Weekend hike photos from the ridge", "Ask: best budget tent?", "Trail conditions update"} {
		b.WriteString(`<trail-post post-title="` + title + `" permalink="/t/` + string(rune('a'+i)) + `" score="` + string(rune('1'+i)) + `0" comment-count="` + string(rune('3'+i)) + `" author="hiker` + string(rune('a'+i)) + `" flair="Photos"></trail-post>`)
	}
	b.WriteString("</main></body></html>")
	recs := ExtractListRecords(b.String(), "https://trails.example/")
	if len(recs) != 3 {
		t.Fatalf("want 3 custom-element records, got %d", len(recs))
	}
	r := recs[0]
	if r.Title != "Weekend hike photos from the ridge" || r.URL != "https://trails.example/t/a" || r.Score != "10" || r.Counts["comments"] != "3" || r.Author != "hikera" || r.Fields["flair"] != "Photos" {
		t.Errorf("custom record = %+v", r)
	}
}

func TestExtractListRecordsPathologicalInputStaysBounded(t *testing.T) {
	cases := map[string]string{
		"100k repeated items": "<html><body><main><div class=\"list\">" +
			strings.Repeat(`<div class="item"><a href="/x">A reasonably long item title here</a> <span>12 comments</span></div>`, 100_000) +
			"</div></main></body></html>",
		"100k nested divs":   strings.Repeat(`<div class="item">`, 100_000) + "text" + strings.Repeat("</div>", 100_000),
		"100k unclosed tags": strings.Repeat(`<li class="x"><a href="/y">some link text that is long`, 100_000),
		"100k empty tags":    strings.Repeat(`<span></span>`, 100_000),
	}
	for name, input := range cases {
		t.Run(name, func(t *testing.T) {
			start := time.Now()
			recs := ExtractListRecords(input, "https://big.example/")
			elapsed := time.Since(start)
			if limit := 3 * time.Second * extractRaceSlowdown; elapsed > limit {
				t.Fatalf("took %v (limit %v)", elapsed, limit)
			}
			n, depth := countListRecordsDeep(recs)
			if n > MaxListRecords || depth > MaxListRecordDepth {
				t.Fatalf("caps exceeded: n=%d depth=%d", n, depth)
			}
			if name == "100k repeated items" && n != MaxListRecords {
				t.Fatalf("repeated items should fill the %d-record cap, got %d", MaxListRecords, n)
			}
			b, _ := json.Marshal(recs)
			if len(b) > 2*maxListRecordsOutBytes {
				t.Fatalf("output %d bytes exceeds bound", len(b))
			}
		})
	}
}

func BenchmarkExtractListRecordsProductGrid(b *testing.B) {
	raw, err := os.ReadFile(filepath.Join("testdata", "records", "product_grid.html"))
	if err != nil {
		b.Fatal(err)
	}
	html := string(raw)
	for i := 0; i < b.N; i++ {
		_ = ExtractListRecords(html, "https://shop.example/")
	}
}

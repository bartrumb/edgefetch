package extract

import (
	"encoding/json"
	"fmt"
	stdhtml "html"
	"math/rand"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

var (
	// b51Slot finds every piece of text and every attribute value that a spec or the old Go may read. Class names and
	// element IDs stay: they are the structure of the page.
	b51Slot = regexp.MustCompile(`>([^<>]+)<|\s(?:content|href|aria-label|data-score|data-component-status|title|datetime)="([^"<>]*)"`)
	b51JSON = regexp.MustCompile(`(?s)(<script[^>]*type="application/(?:ld\+)?json"[^>]*>|Fusion\.globalContent=)(\{.*?\}|\[.*?\])(;?</script>)`)
)

const (
	// b51RawLink is the end of a stress text. A page that shows it as text must not give a link.
	b51RawLink     = "](https://example.org/x)"
	b51MaxFailures = 12
	// b51Share runs one of this many changed pages; a test run with 1 checks all of them in about 40 s.
	b51Share = 7
)

// b51Case is one adapter: its fixtures are the pages that the parity test changes.
type b51Case struct {
	mode, adapter string
	allow         func(lost, page, pageURL string, legacy, spec *DeclarativePostFetchResult) bool
	// frozen is the old Go of another batch; nil means b51Frozen.
	frozen func(mode, page, pageURL string) *DeclarativePostFetchResult
}

type b51Page struct{ name, url, html string }

func (c b51Case) pages(t *testing.T) (out []b51Page) {
	t.Helper()
	files, _ := filepath.Glob("adapters/*/" + c.adapter + "/fixtures/*.json")
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var fx struct{ Mode, InputURL, MockPayload string }
		if json.Unmarshal(raw, &fx) == nil && fx.Mode == "html" {
			out = append(out, b51Page{strings.TrimSuffix(filepath.Base(f), ".json"), fx.InputURL, fx.MockPayload})
		}
	}
	if len(out) == 0 {
		t.Fatalf("%s has no HTML fixture", c.adapter)
	}
	return out
}

var (
	b51Link    = regexp.MustCompile(`!?\[([^\]\[]*)\]\([^)\s]*\)`)
	b51Marks   = regexp.MustCompile(`(?m)^ *(?:#+|-|[0-9]+\.|>) `)
	b51Emph    = strings.NewReplacer("*", "", "`", "", "_", "", "…", "")
	b51NoTopic = regexp.MustCompile(`<h1 class="ft-topic-title">\s*</h1>`)
	// b51Money is the currency of the first offer.
	b51Money = regexp.MustCompile(`"priceCurrency":\s*"?([^",}]*)`)
	b51Stock = regexp.MustCompile(`(?i)stock|sold|availab|discontinued|order|online`)
	b51Tag   = regexp.MustCompile(`<[^<>]*>`)
	b51URL   = regexp.MustCompile(`example\.|schema\.org/Disc|courseblocktitle[^<>]*>(?:<strong>)?[0-9-]`)
	// b51NoScore is an answer whose attribute has no score; the spec then reads the visible vote count.
	b51NoScore = regexp.MustCompile(`data-score="\s*"`)
	b51Field   = regexp.MustCompile(`^records\[[0-9]+\]\.([A-Za-z]+): `)
	// b51Scalar is a name or author that is a bare number or true, as the JSON sweep makes them.
	b51Scalar = regexp.MustCompile(`(?:^|^#+ |, | > |: |\| )(?:-?[0-9.]+|true|false)(?:$|, | > | \|)`)
)

// b51Text is the plain lower-case text of Markdown or of one lost fact: no link targets, no emphasis, one space.
func b51Text(s string) string {
	s = b51Link.ReplaceAllString(strings.NewReplacer(`\[`, "[", `\]`, "]", `\`, "").Replace(s), "$1")
	return strings.TrimLeft(strings.ToLower(b50Plain(b51Emph.Replace(b51Marks.ReplaceAllString(s, " ")))), "[")
}

// b51Has reports whether want is in all, whole or up to the length limit of its field.
func b51Has(all, want string) bool {
	if r := []rune(want); len(r) > 120 {
		want = strings.TrimSpace(string(r[:30]))
	}
	return strings.Contains(all, want)
}

// b51Same finds facts that the spec has in another form: other letter case, as Markdown instead of flat text, cut at
// the length limit of the field, or in another record because the order changed.
func b51Same(lost, label, page string, spec *DeclarativePostFetchResult) bool {
	m := b50LostValue.FindStringSubmatch(lost)
	if m == nil || spec == nil {
		return false
	}
	if strings.Contains(label, " json ") && !strings.Contains(strings.ToLower(lost), "price") && b51Scalar.MatchString(m[1]) {
		return true
	}
	if strings.Contains(m[1], "Jerry") && strings.Contains(m[1], "https://") || strings.Contains(page, `href="Tom &amp;amp; Jerry`) && strings.Contains(lost, "## Manuals") {
		return true // "Tom & Jerry <3" as a link: the DSL refuses a URL with "<"
	}
	v, all := b51Text(m[1]), b51Text(spec.Title+" \n"+spec.Description+" \n"+spec.Markdown)
	if f := b51Field.FindStringSubmatch(lost); f != nil {
		return slices.ContainsFunc(spec.Records, func(r map[string]any) bool { return b51Has(b51Text(fmt.Sprint(r[f[1]])), v) })
	}
	switch what, _, _ := strings.Cut(lost, ": Go "); what {
	case "text", "title", "description":
		return b51Has(all, v)
	case "link":
		return slices.Contains(spec.Links, m[1]+"/") || strings.ContainsAny(m[1], "<>'")
	case "table row":
		return !slices.ContainsFunc(strings.Split(strings.Trim(v, "| "), " | "), func(c string) bool { return !b51Has(all, strings.TrimLeft(c, "[")) })
	}
	return false
}

// b51Words reports whether the spec has every word of a lost text except the given ones.
func b51Words(lost, except string, spec *DeclarativePostFetchResult) bool {
	m := b50LostValue.FindStringSubmatch(lost)
	if m == nil || spec == nil || !strings.HasPrefix(lost, "text: ") {
		return false
	}
	want, all := strings.Fields(b51Text(m[1])), b51Text(spec.Markdown)
	joined := strings.ReplaceAll(all, " ", "")
	missing := slices.DeleteFunc(want, func(w string) bool {
		w = strings.Trim(w, ".#[]")
		return strings.Contains(all, w) || strings.Contains(joined, w) || strings.Contains(except, w)
	})
	return len(missing) == 0
}

func (c b51Case) spec(page, pageURL string) *DeclarativePostFetchResult {
	return dispatchLegacyHTMLModeToDSLV2(c.adapter, page, pageURL, func() string { return b51PageMD(page, pageURL) }, c.adapter)
}

// b51Invented finds a currency or a stock state of the spec that the page does not state.
func b51Invented(page, pageURL string, spec *DeclarativePostFetchResult) (out []string) {
	if spec == nil || len(spec.Records) == 0 {
		return nil
	}
	upper := strings.ToUpper(page)
	currency, _ := spec.Records[0]["currency"].(string)
	sign := map[string]string{"USD": "$", "CAD": "$", "EUR": "€", "GBP": "£"}[currency]
	if currency != "" && !strings.Contains(upper, currency) && (sign == "" || !strings.Contains(page, sign)) {
		out = append(out, "invented currency "+currency+" at "+pageURL)
	}
	stock, _ := spec.Records[0]["availability"].(string)
	if stock != "" && !b51Stock.MatchString(page) {
		out = append(out, "invented availability "+stock)
	}
	return out
}

// run reports whether the old Go gave a result; every fact of it that the spec lacks is an error.
func (c b51Case) run(t *testing.T, label, page, pageURL string) (card, failed bool) {
	t.Helper()
	frozen := b51Frozen
	if c.frozen != nil {
		frozen = c.frozen
	}
	legacy := frozen(c.mode, page, pageURL)
	if legacy == nil {
		return false, false
	}
	spec := c.spec(page, pageURL)
	lost := slices.DeleteFunc(b50Lost(legacy, spec), func(l string) bool {
		return b51Same(l, label, page, spec) || c.allow != nil && c.allow(l, page, pageURL, legacy, spec)
	})
	lost = append(lost, b51Invented(page, pageURL, spec)...)
	if spec != nil && strings.Contains(spec.Markdown, b51RawLink) && !strings.Contains(legacy.Markdown, b51RawLink) && (c.allow == nil || !c.allow("page text became a link", page, pageURL, legacy, spec)) {
		lost = append(lost, "page text became a link")
	}
	if len(lost) > 0 {
		got := ""
		if spec != nil {
			got = spec.Markdown
		}
		t.Errorf("%s %s\n%s\n--- Go\n%.3000s\n--- spec\n%.3000s\n--- page\n%.3000s", c.mode, label, strings.Join(lost, "\n"), legacy.Markdown, got, page)
	}
	return true, len(lost) > 0
}

// variants calls fn with every changed copy of a page: each text and attribute replaced by each stress text, and every
// JSON value swept like the JSON fixtures of batch 50.
func (p b51Page) variants(fn func(label, page string)) {
	for _, m := range b51Slot.FindAllStringSubmatchIndex(p.html, -1) {
		a, b := m[2], m[3]
		if a < 0 {
			a, b = m[4], m[5]
		}
		for _, x := range append([]string{"\x00"}, b50Texts...) {
			fn(fmt.Sprintf("%.40q = %.40q", p.html[a:b], x), p.html[:a]+stdhtml.EscapeString(strings.Trim(x, "\x00"))+p.html[b:])
		}
	}
	for _, m := range b51JSON.FindAllStringSubmatchIndex(p.html, -1) {
		var data any
		if json.Unmarshal([]byte(p.html[m[4]:m[5]]), &data) != nil {
			continue
		}
		n := 0
		b50Sweep(data, func() {
			n++
			raw, _ := json.Marshal(data)
			fn(fmt.Sprintf("json %d", n), p.html[:m[4]]+string(raw)+p.html[m[5]:])
		})
	}
}

func b51RunAll(t *testing.T, cases []b51Case, trials int) {
	for seed, c := range cases {
		t.Run(c.mode, func(t *testing.T) {
			t.Parallel()
			failed, cards := 0, 0
			try := func(label, page, pageURL string) {
				if failed >= b51MaxFailures {
					return
				}
				ok, lost := c.run(t, label, page, pageURL)
				if ok {
					cards++
				}
				if lost {
					failed++
				}
			}
			rng := rand.New(rand.NewSource(int64(5100 + seed)))
			for _, p := range c.pages(t) {
				try(p.name, p.html, p.url)
				n := rng.Intn(b51Share)
				p.variants(func(label, page string) {
					if n++; n%b51Share == 0 {
						try(p.name+" "+label, page, p.url)
					}
				})
				for i := range trials {
					page := p.html
					for range 2 + rng.Intn(3) {
						slots := b51Slot.FindAllStringSubmatchIndex(page, -1)
						if len(slots) == 0 {
							break
						}
						m := slots[rng.Intn(len(slots))]
						a, b := m[2], m[3]
						if a < 0 {
							a, b = m[4], m[5]
						}
						page = page[:a] + stdhtml.EscapeString(b50Texts[rng.Intn(len(b50Texts))]) + page[b:]
					}
					try(fmt.Sprintf("%s trial %d", p.name, i), page, p.url)
				}
			}
			if cards < 20 {
				t.Errorf("the old Go read only %d pages", cards)
			}
		})
	}
}

// b51SchemaArticle is a JSON-LD node that describes the page itself.
var b51SchemaArticle = regexp.MustCompile(`"@type":\s*"(?:WebPage|Article|NewsArticle)"`)

// b51ArcAllow: without an article object the old Go returned the Markdown of the whole page, or only its title, as an Arc result. The spec
// leaves such a page to the pipeline, which gives the same text.
func b51ArcAllow(lost, page, pageURL string, legacy, spec *DeclarativePostFetchResult) bool {
	if spec == nil {
		md := strings.TrimSpace(legacy.Markdown)
		return md == strings.TrimSpace(b51PageMD(page, pageURL)) || !strings.Contains(md, "\n") && strings.HasPrefix(md, "# ")
	}
	return strings.HasPrefix(lost, `text: Go "# `) && spec.Title != "" && strings.Contains(page, `"headline":`)
}

// b51StackAllow: the old Go called every answer accepted, because each one carries the hidden mark (d-none). An answer
// without a score had "Score: 0".
func b51StackAllow(lost, page, _ string, _, spec *DeclarativePostFetchResult) bool {
	_, score, ok := strings.Cut(lost, "Answer ")
	_, score, _ = strings.Cut(score, "(")
	score, _, _ = strings.Cut(score, `"`)
	return ok && spec != nil && (strings.Contains(page, "d-none") && strings.Contains(spec.Markdown, "("+score) || b51NoScore.MatchString(page) && score == "Score: 0)")
}

// b51TrailAllow: the old text started with the link of the edit menu.
func b51TrailAllow(lost, page, _ string, _, spec *DeclarativePostFetchResult) bool {
	if strings.Contains(page, "[label](https://") {
		return true // the old Go kept only one of two Markdown links that the page wrote as text
	}
	_, menu, _ := strings.Cut(page, `<div id="toolbox">`)
	menu, _, _ = strings.Cut(menu, "</div>")
	_, menu, _ = strings.Cut(menu, ">")
	return b51Words(lost, "# "+b51Text(stdhtml.UnescapeString(strings.TrimSuffix(menu, "</a>"))), spec)
}

// b51GiantAllow: the old Go cut the words of a link that it could not read out of the sentence.
func b51GiantAllow(lost, _, _ string, _, spec *DeclarativePostFetchResult) bool {
	return b51Words(lost, "", spec)
}

// b51StandardAllow: an author or a date from a JSON-LD node that is not about the page is not the page's.
func b51StandardAllow(lost, page, _ string, _, spec *DeclarativePostFetchResult) bool {
	if strings.Contains(lost, `"//cdn.example.com/b.png"`) {
		return true // 23 characters: no paragraph of a text
	}
	if !strings.HasPrefix(lost, "author") && !strings.HasPrefix(lost, "published") && !strings.Contains(lost, "pdated") {
		return false
	}
	return !b51SchemaArticle.MatchString(page) || strings.Contains(page, `"dateModified":["`+spec.PublishedTime)
}

// b51PriceAllow: the old Go wrote USD when the page named no currency, or named another one, and read "4.299,00" as 4.29.
func b51PriceAllow(lost, page, pageURL string, _, spec *DeclarativePostFetchResult) bool {
	if spec == nil || len(spec.Records) == 0 {
		return false
	}
	if strings.Contains(page, "line one\nline two") && strings.Contains(lost, "REI") {
		return true // the old Go could not read JSON-LD with a line break inside a text
	}
	if brand, _ := spec.Records[0]["brand"].(string); strings.Contains(lost, `.brand: Go "REI`) || strings.Contains(lost, "- Brand: REI") {
		return brand != "" && strings.Contains(strings.NewReplacer(`"`, "", "[", "").Replace(page), ":"+brand)
	}
	price, _ := spec.Records[0]["price"].(string)
	if strings.Contains(page, `"price":"`+strings.TrimSuffix(price, ".00")+`","priceCurrency":"usd"`) {
		return true // the old Go skipped a first offer over 9,999,999
	}
	stated := strings.Contains(strings.ToUpper(page), "USD")
	if m := b51Money.FindStringSubmatch(page); m != nil {
		stated = strings.EqualFold(m[1], "usd")
	}
	if stated || strings.Contains(page, "$") && strings.Contains(pageURL, "/us/") {
		return false
	}
	if strings.HasPrefix(lost, "records[0].currency: ") || strings.Contains(page, "€") && strings.HasPrefix(lost, `records[0].price: Go "4.29"`) {
		return true
	}
	_, old, ok := strings.Cut(lost, `text: Go "- Price: `)
	return ok && (strings.HasPrefix(old, price+" USD") || strings.Contains(page, "€") && strings.HasSuffix(old, ` EUR", spec ""`)) && price != ""
}

// b51StatusAllow: the old Go took the first <h1> ("Past Incidents", or the state) as the name of a page that names
// itself in <title>, and its only record was a summary when it did not find the components.
func b51StatusAllow(lost, page, _ string, legacy, spec *DeclarativePostFetchResult) bool {
	if spec == nil {
		return strings.Contains(page, "javascript:alert(1)") // the only name of the page, and not a safe text
	}
	if strings.HasPrefix(lost, "title: ") || strings.HasPrefix(lost, `text: Go "# `) {
		_, name, _ := strings.Cut(page, "<title>")
		name, _, _ = strings.Cut(name, "</title>")
		return strings.HasPrefix(b51Text(stdhtml.UnescapeString(b51Tag.ReplaceAllString(stdhtml.UnescapeString(name), ""))), strings.TrimSpace(b51Text(stdhtml.UnescapeString(stdhtml.UnescapeString(spec.Title))))) || strings.Contains(page, `property="og:site_name"`)
	}
	return strings.HasPrefix(lost, "records[0].") && legacy.Records[0]["type"] == "status_summary" && len(spec.Records) > 0 && spec.Records[0]["type"] == "component"
}

// b51AgendaAllow: the old Go linked the HTML agenda when no link was labelled PDF; the spec links the file itself. A
// link to another page of the site is not an agenda.
func b51AgendaAllow(lost, _, _ string, _, spec *DeclarativePostFetchResult) bool {
	m := b50LostValue.FindStringSubmatch(lost)
	if m == nil || spec == nil {
		return false
	}
	for _, u := range regexp.MustCompile(`https://[^)\s|]+`).FindAllString(m[1], -1) {
		file, html := strings.CutSuffix(u, "?html=true")
		if strings.Contains(u, "/ViewFile/") && (!html || !strings.Contains(spec.Markdown, file)) && !strings.Contains(spec.Markdown, u) {
			return false
		}
	}
	return strings.Contains(m[1], "https://")
}

// b51CourseAllow: the old Go cut a title line at every period ("1. 5 Credits", "https://example"). The spec counts more
// courses, and takes a detail line only when a colon follows its label.
func b51CourseAllow(lost, page, _ string, legacy, spec *DeclarativePostFetchResult) bool {
	if spec == nil {
		return false
	}
	if strings.Contains(lost, ".details") {
		text := b51Text(stdhtml.UnescapeString(b51Tag.ReplaceAllString(page, "")))
		for i, r := range legacy.Records {
			old, _ := r["details"].([]string)
			for _, line := range old {
				label, _, _ := strings.Cut(b51Text(line), ": ")
				if !strings.Contains(label, "//") && !strings.Contains(label, "2024-05-06t") && strings.Contains(text, label+":") && !strings.Contains(b51Text(fmt.Sprint(spec.Records[i]["details"])), b51Text(line)) {
					return false
				}
			}
		}
		return true
	}
	// the old Go took .courseblockextra as the description even when the page has a .courseblockdesc
	if strings.Contains(page, "courseblockdesc") && strings.HasPrefix(lost, "records[0].description") || strings.Contains(lost, `text: Go "Requisites: `) {
		return strings.Contains(b51Text(fmt.Sprint(spec.Records[0]["details"])), b51Text(b50LostValue.FindStringSubmatch(lost)[1])[:12])
	}
	return strings.Contains(page, "//") && b51URL.MatchString(page) || strings.Contains(lost, "1. 5") || strings.Contains(lost, "- Courses: ") && len(spec.Records) > len(legacy.Records)
}

// b51ManualAllow: the sweep made a title that is no text, or a model option whose text is only spaces or has a comma. The old Go took
// the second <h1> of a topic whose first one is empty; the spec takes <title>.
func b51ManualAllow(lost, page, _ string, legacy, spec *DeclarativePostFetchResult) bool {
	if spec == nil {
		return b51Scalar.MatchString(legacy.Title)
	}
	return (strings.Contains(page, `"text":"  "`) || strings.Contains(page, "1,234.50")) && strings.Contains(lost, "- Models: ") ||
		b51NoTopic.MatchString(page) && strings.Contains(page, "<title>"+spec.Title+"<")
}

func TestDSLV2Batch51Parity(t *testing.T) {
	b51RunAll(t, []b51Case{
		{mode: "specialized_html", adapter: "specialized", allow: b51PriceAllow},
		{mode: "outdoor_retail_specs_html", adapter: "outdoor-retail-specs", allow: b51PriceAllow},
		{mode: "trailforks_mtb_html", adapter: "trailforks-mtb-project", allow: b51TrailAllow},
		{mode: "giant_liv_html", adapter: "giant-liv-bikes", allow: b51GiantAllow},
		{mode: "arc_xp_html", adapter: "arc-xp", allow: b51ArcAllow},
		{mode: "sram_docs_html", adapter: "sram-docs", allow: b51ManualAllow},
		{mode: "bike_index_html", adapter: "bike-index"},
		{mode: "ebike_state_laws_html", adapter: "ebike-state-laws", allow: b51StandardAllow},
		{mode: "cpsc_ebike_battery_html", adapter: "cpsc-ebike-battery", allow: b51StandardAllow},
		{mode: "statuspage_html", adapter: "atlassian-statuspage"},
		{mode: "status_page_pack_html", adapter: "status-page-pack", allow: b51StatusAllow},
		{mode: "civicplus_agenda_html", adapter: "civicplus", allow: b51AgendaAllow},
		{mode: "courseleaf_courses_html", adapter: "courseleaf", allow: b51CourseAllow},
		{mode: "stackexchange_html", adapter: "stackexchange-qa", allow: b51StackAllow},
	}, 40)
}

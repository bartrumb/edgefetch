package extract

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
)

type b46Seed struct {
	ld  string // JSON-LD document
	url string
}

type b46Mode struct {
	mode, adapterDir string
	seeds            []b46Seed
	pages            [][2]string // whole pages {HTML, URL} that the JSON-LD seeds cannot express
}

func b46Page(title, ld, body string) string {
	return `<!doctype html><html lang="en"><head><title>` + title + `</title><script type="application/ld+json">` + ld + `</script></head><body>` + body + `</body></html>`
}

func b46Result(res *DeclarativePostFetchResult) string {
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return ""
	}
	res = sanitizePostFetchResultDeclHTML(res)
	raw, err := json.Marshal(map[string]any{
		"id": res.ExtractorID, "title": res.Title, "description": res.Description, "author": res.Author,
		"published": res.PublishedTime, "markdown": res.Markdown, "links": append([]string{}, res.Links...), "records": append([]map[string]any{}, res.Records...),
		"total": res.Total, "returned": res.Returned, "truncated": res.Truncated, "nextCursor": res.NextCursor,
	})
	if err != nil {
		panic(err)
	}
	var out bytes.Buffer
	if json.Indent(&out, raw, "", " ") != nil {
		return string(raw)
	}
	return strings.ReplaceAll(out.String(), `\n`, "\n")
}

func (m b46Mode) compare(t *testing.T, label, page, pageURL string) bool {
	t.Helper()
	want := b46Result(b46LegacyRun(m.mode, page, pageURL))
	got := b46Result(dispatchLegacyHTMLModeToDSLV2(filepath.Base(m.adapterDir), page, pageURL, nil, ""))
	if want != got {
		page = strings.NewReplacer(".a{color:red}\n", "", "<p>Filler text for a long page.</p>\n", "").Replace(page)
		if len(page) > 6000 {
			page = page[:3000] + " ... " + page[len(page)-3000:]
		}
		t.Fatalf("%s %s (%s): output differs\n%s\n--- page\n%s", m.mode, label, pageURL, b46Diff(want, got), page)
	}
	return want != ""
}

// b46Diff shows the first lines that differ.
func b46Diff(want, got string) string {
	if want == "" || got == "" {
		return fmt.Sprintf("--- legacy\n%.1500s\n--- dslV2\n%.1500s", want, got)
	}
	w, g := strings.Split(want, "\n"), strings.Split(got, "\n")
	var sb strings.Builder
	for i, shown := 0, 0; i < max(len(w), len(g)) && shown < 4; i++ {
		var a, b string
		if i < len(w) {
			a = w[i]
		}
		if i < len(g) {
			b = g[i]
		}
		if a != b {
			fmt.Fprintf(&sb, "line %d legacy: %.600s\nline %d dslV2:  %.600s\n", i, a, i, b)
			shown++
		}
	}
	return sb.String()
}

func b46LegacyRun(mode, page, pageURL string) *DeclarativePostFetchResult {
	switch mode {
	case "schema_event_html", "schema_localbusiness_html":
		return b46LegacyRound2RunHTML(mode, page, pageURL, "")
	}
	return b46LegacyRunHTML(mode, page, pageURL, "")
}

func b46Fixtures(t *testing.T, adapterDir string) (pages [][2]string) {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join("adapters", adapterDir, "fixtures", "*.json"))
	sort.Strings(files)
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var fx struct {
			InputURL    string `json:"inputUrl"`
			MockPayload string `json:"mockPayload"`
			Negatives   []struct {
				FinalURL string `json:"finalUrl"`
				Payload  string `json:"payload"`
			} `json:"negativeCases"`
		}
		if err := json.Unmarshal(raw, &fx); err != nil {
			t.Fatal(err)
		}
		pages = append(pages, [2]string{fx.MockPayload, fx.InputURL})
		for _, n := range fx.Negatives {
			u := n.FinalURL
			if u == "" {
				u = fx.InputURL
			}
			pages = append(pages, [2]string{n.Payload, u})
		}
	}
	return pages
}

// b46Texts are field values that stress escaping, caps and fallbacks.
var b46Texts = []any{
	"", "  ", "plain text", "a | b", "[label](https://example.org/x)", "# not a heading", "- dash", "1. one", "*star* _under_ `tick`",
	"<p>First <b>bold</b></p><p>Second</p><ul><li>one</li><li>two</li></ul>", "Tom &amp; Jerry &lt;3", "line one\nline two\n\n\nline three", "x\\[y\\]",
	strings.Repeat("long words here ", 900), strings.Repeat("é", 290), "http://insecure.example.com/a", "https://example.com", "https://Example.COM/a (1).pdf",
	"/files/my data.csv", "//cdn.example.org/x[1].zip", "https://127.0.0.1/x", "Data: a field guide", "{name}", "{{x}}", "\u200bzero\u200bwidth", "<script>alert(1)</script>",
	json.Number("4.50"), json.Number("0"), json.Number("12"), json.Number("1e3"), true, false, nil,
	[]any{}, map[string]any{}, []any{"one", "two", "two", "", json.Number("3")}, map[string]any{"name": "Object name"}, map[string]any{"name": "", "value": "v", "text": "t"},
	[]any{map[string]any{"name": "A"}, map[string]any{"text": "B"}, map[string]any{"value": "C"}, "D", "A"}, map[string]any{"@id": "#person"}, []any{map[string]any{"@id": "#person"}, map[string]any{"@id": "#none"}},
}

func b46MutateLD(rng *rand.Rand, v any, depth int) any {
	switch t := v.(type) {
	case map[string]any:
		keys := b46SortedKeys(t)
		for _, k := range keys {
			switch r := rng.Intn(14); {
			case r == 0 && k != "@type":
				delete(t, k)
			case r <= 2 && k != "@type" && k != "@graph":
				t[k] = cloneJSONValue(b46Texts[rng.Intn(len(b46Texts))])
			default:
				t[k] = b46MutateLD(rng, t[k], depth+1)
			}
		}
	case []any:
		for i := range t {
			t[i] = b46MutateLD(rng, t[i], depth+1)
		}
		if len(t) > 0 {
			switch rng.Intn(12) {
			case 0:
				return append(t, cloneJSONValue(t[rng.Intn(len(t))]))
			case 1:
				for range 30 {
					t = append(t, b46MutateLD(rng, cloneJSONValue(t[rng.Intn(len(t))]), depth+1))
				}
				return t
			case 2:
				return append(t, cloneJSONValue(b46Texts[rng.Intn(len(b46Texts))]))
			case 3:
				rng.Shuffle(len(t), func(i, j int) { t[i], t[j] = t[j], t[i] })
			case 4:
				return t[0]
			}
		}
	}
	return v
}

var (
	b46Titles = []string{"Example page", "Home", "Search", "Sign in", "Login | Example", "404 Page Not Found", "Area 406 guide", "Server Error", "Widget - Error", "Forbidden City tours",
		"Scheduled Maintenance", "Understanding service unavailable responses", "Just a moment...", "", "Attention required at crossings", "Trial and error in science", "Security check basics", "Tom &amp; Jerry"}
	b46Bodies = []string{"<main><h1>Example</h1><p>Text</p></main>", "", `<div id="root"></div>`, `<div id="root"></div><h1>Rendered</h1>`, "<p>The service is temporarily unavailable.</p>",
		"<h1>Page not found</h1>", "<h1>Forbidden</h1>", "<p>Please sign in to continue</p>", `<div class="cf-turnstile"></div><p>short</p>`, "<article>" + strings.Repeat("<p>Real prose about maintenance. </p>", 60) + "</article>",
		"<p>This page was down for maintenance in 2019.</p>" + strings.Repeat("<p>Filler text for a long page.</p>\n", 1700), `<script src="https://cdn.shopify.com/s/a.js"></script>`,
		`<script src="/cdn-cgi/challenge-platform/scripts/x.js"></script><h1>Real</h1>`, "<ui-view></ui-view>", `<script>window.KPSDK={}</script>`}
	b46URLs = []string{"", "https://www.example.com/404", "https://www.example.com/docs/error/codes", "https://www.example.com/error.html", "https://www.example.com/login", "https://www.example.com/a?error=1",
		"https://www.example.com/terror", "https://www.example.com/site/maintenance", "https://www.example.com/x/404.php", "http://www.example.com/plain"}
)

// b46ManyNames is longer than every list cap in the migrated specs.
func b46ManyNames() []any {
	out := make([]any, 70)
	for i := range out {
		out[i] = map[string]any{"name": fmt.Sprintf("Name %d", i)}
	}
	return out
}

// b46SweepLD puts every stress value into every field of the seed, one at a time.
func b46SweepLD(v any, emit func()) {
	switch t := v.(type) {
	case map[string]any:
		for _, k := range b46SortedKeys(t) {
			old := t[k]
			if k != "@type" && k != "@graph" {
				for _, x := range append(slices.Clip(b46Texts), b46ManyNames(), []any{old, old}) {
					t[k] = x
					emit()
				}
				delete(t, k)
				emit()
			}
			t[k] = old
			b46SweepLD(old, emit)
		}
	case []any:
		for _, el := range t {
			b46SweepLD(el, emit)
		}
	}
}

// b46ShellPages wraps good JSON-LD in pages that sit on either side of each refusal rule.
func b46ShellPages(ld string) (pages []string) {
	const marker = `<script type="application/ld+json">`
	for _, body := range []string{
		"cf-browser-verification", "_cf_chl_opt", "cf_chl_opt", "Attention Required! | Cloudflare", "errors.edgesuite.net", "<title>Access Denied</title>", "<title>403 Forbidden</title>",
		"You don't have permission to access", "challenge-platform", "cf-turnstile", "window.kpsdk", "kp_uidz", "_Incapsula_Resource", "Incapsula incident", "Making sure you're not a bot!",
		"scheduled maintenance", "down for maintenance", "under maintenance", "temporarily unavailable", "503 service unavailable",
		`<script src="https://cdn.shopify.com/x.js"></script>`, `<link href="/wp-content/plugins/woocommerce/a.css">`, `<script src="https://cdn11.bigcommerce.com/s.js"></script>`,
		"cdn.shopify.com", "woocommerce", "bigcommerce", "shopify.theme", "Magento_", "demandware",
		"Just a moment...", "We're unable to allow access", "You must be logged in", "Sign in to view", "Please sign in to continue", "geo.captcha-delivery.com", "datadome", "px-captcha",
	} {
		pages = append(pages, b46Page("Example page", ld, "<h1>Example</h1><p>"+body+"</p>"))
	}
	for _, root := range []string{`<div id="root"></div>`, `<div id="app"></div>`, `<div id="__next"></div>`, `<div id="__nuxt"></div>`, "<app-root></app-root>", "<ui-view></ui-view>"} {
		for _, beside := range []string{"", "<h1>Example</h1>", "<article>Text</article>", "<table><tr><td>1</td></tr></table>", "<h2>Example</h2>"} {
			pages = append(pages, b46Page("Example page", ld, root+beside))
		}
	}
	for _, size := range []int{16 * 1024, 48 * 1024} { // one byte either side of each size limit
		for _, text := range []string{`<div id="root"></div>`, "<h1>Example</h1><p>down for maintenance</p>"} {
			base := b46Page("Example page", ld, text)
			for _, n := range []int{size - 1, size, size + 1} {
				if n > len(base) {
					pages = append(pages, base+strings.Repeat(" ", n-len(base)))
				}
			}
		}
	}
	for _, title := range append(slices.Clip(b46Titles), strings.Repeat("Ab", 160), "  Spaced \n title ", "Sign\n  in", "\tLog in ", "Sign in or register", "Page not\n found", "Error", "500 Internal Server Error", "Error | Example", "Application error", "406", "Forbidden", "Temporarily down") {
		pages = append(pages, b46Page(title, ld, b46Bodies[0]))
	}
	for _, title := range []string{"Just a moment", "Security check", "Service unavailable", "Scheduled maintenance", "Server error", "404 error page", "Page not found", "Maintenance of old cars", "Sign in"} {
		pages = append(pages, b46Page("Example page", ld, "<h1>"+title+"</h1><p>Text</p>"), b46Page("Example page", ld, strings.Repeat("<p>Filler text.</p>\n", 6000)+"<h1>"+title+"</h1>"))
	}
	// A challenge marker quoted deep inside a long page.
	for _, at := range []int{20_000, 40_000, 70_000, 140_000, 300_000} {
		for _, text := range []string{"Sign in to view", "challenge-platform", "cf-turnstile", "errors.edgesuite.net", "datadome"} {
			pages = append(pages, b46Page("Example page", ld, "<h1>Example</h1>"+strings.Repeat("<p>Filler text.</p>\n", at/20)+"<p>"+text+"</p>"))
		}
	}
	for _, extra := range []string{
		`{"@type":"Product","name":"P"}`, `{"@type":"ProductGroup","name":"P"}`, `{"@type":"schema:Product","name":"P"}`, `{"@type":"ProductModel","name":"P"}`, `{"@type":["Thing","Product"],"name":"P"}`,
		`{"@type":"WebPage","mainEntity":{"@type":"Product","name":"P"}}`, `{"@type":"product","name":"P"}`, `{"@type":"WebSite","name":"Site"}`, `{"@type":"Article","about":[{"@type":"ProductGroup"}]}`,
	} {
		pages = append(pages, strings.Replace(b46Page("Example page", ld, b46Bodies[0]), marker, marker+extra+"</script>"+marker, 1))
	}
	// JSON-LD after 200 KB of head, then a long article whose text mentions errors and maintenance.
	long := b46Page("Example page", ld, "<article><h1>Example</h1>"+strings.Repeat("<p>The site was down for maintenance, then showed a 404 error page. Sign in to comment.</p>\n", 900)+"</article>")
	pages = append(pages, strings.Replace(long, marker, "<style>"+strings.Repeat(".a{color:red}\n", 15_000)+"</style>"+marker, 1))
	return pages
}

// TestDSLV2Batch46Sweep puts every stress value into every JSON-LD field, and good JSON-LD into every kind of shell page.
func TestDSLV2Batch46Sweep(t *testing.T) {
	for _, m := range b46Modes {
		t.Run(m.mode, func(t *testing.T) {
			for i, s := range m.seeds {
				for j, page := range b46ShellPages(s.ld) {
					if i > 1 { // two seeds cover the page rules; the rest cover fields
						break
					}
					m.compare(t, fmt.Sprintf("seed %d shell %d", i, j), page, s.url)
				}
				for _, u := range b46URLs[1:] {
					m.compare(t, fmt.Sprintf("seed %d URL", i), b46Page("Example page", s.ld, b46Bodies[0]), u)
				}
				ld, ok := decodeJSONWithNumbers([]byte(s.ld))
				if !ok {
					t.Fatalf("seed %d is not JSON", i)
				}
				n := 0
				b46SweepLD(ld, func() {
					if n++; n%extractRaceSlowdown != 0 {
						return
					}
					raw, err := json.Marshal(ld)
					if err != nil {
						t.Fatal(err)
					}
					m.compare(t, fmt.Sprintf("seed %d sweep %d", i, n), b46Page("Example page", string(raw), b46Bodies[0]), s.url)
				})
			}
		})
	}
}

// TestDSLV2Batch46Parity compares each migrated Schema.org spec with the frozen Go: fixtures, then pages whose JSON-LD,
// title, body, URL and position of the JSON-LD script are varied at random.
func TestDSLV2Batch46Parity(t *testing.T) {
	trials := 3000 / extractRaceSlowdown
	for _, m := range b46Modes {
		t.Run(m.mode, func(t *testing.T) {
			for i, pg := range b46Fixtures(t, m.adapterDir) {
				m.compare(t, fmt.Sprintf("fixture page %d", i), pg[0], pg[1])
			}
			for i, s := range m.seeds {
				if !m.compare(t, fmt.Sprintf("seed %d", i), b46Page("Example page", s.ld, b46Bodies[0]), s.url) {
					t.Errorf("seed %d must produce a card", i)
				}
			}
			for i, pg := range m.pages {
				m.compare(t, fmt.Sprintf("page %d", i), pg[0], pg[1])
			}
			rng := rand.New(rand.NewSource(4600))
			cards := 0
			for i := range trials {
				s := m.seeds[i%len(m.seeds)]
				ld, ok := decodeJSONWithNumbers([]byte(s.ld))
				if !ok {
					t.Fatalf("seed %d is not JSON", i%len(m.seeds))
				}
				raw, err := json.Marshal(b46MutateLD(rng, ld, 0))
				if err != nil {
					t.Fatal(err)
				}
				title, body, pageURL := b46Titles[0], b46Bodies[0], s.url
				switch rng.Intn(6) {
				case 0:
					title = b46Titles[rng.Intn(len(b46Titles))]
				case 1:
					body = b46Bodies[rng.Intn(len(b46Bodies))]
				case 2:
					if u := b46URLs[rng.Intn(len(b46URLs))]; u != "" {
						pageURL = u
					}
				}
				page := b46Page(title, string(raw), body)
				if rng.Intn(10) == 0 { // JSON-LD far down the page, after a large inline style
					page = strings.Replace(page, `<script type="application/ld+json">`, "<style>"+strings.Repeat(".a{color:red}\n", 10_000)+`</style><script type='application/ld&#x2B;json'>`, 1)
				}
				if m.compare(t, fmt.Sprintf("trial %d", i), page, pageURL) {
					cards++
				}
			}
			if cards < trials/4 {
				t.Errorf("only %d of %d mutated pages produced a card; the fuzz is too destructive to prove parity", cards, trials)
			}
		})
	}
}

// b46TypePages puts every type name a rule lists (and near misses) beside, and in place of, the card's own node.
func b46TypePages(node string) (pages [][2]string) {
	const pageURL = "https://site.example.org/page"
	add := func(ld string) {
		pages = append(pages, [2]string{b46Page("Example page", ld, b46Bodies[0]), pageURL})
	}
	for _, typ := range []string{
		"Product", "ProductGroup", "JobPosting", "Recipe", "NewsArticle", "BlogPosting", "Article", "ReportageNewsArticle", "Car", "Vehicle", "Motorcycle", "MotorizedBicycle",
		"Course", "CourseInstance", "EducationalOccupationalProgram", "Dataset", "DataCatalog", "SoftwareApplication", "WebApplication", "MobileApplication", "MedicalCondition", "Drug",
		"Physician", "MedicalClinic", "MedicalWebPage", "Menu", "MenuSection", "MenuItem", "Event", "BusinessEvent", "EducationEvent", "MusicEvent", "SocialEvent", "SportsEvent",
		"PublicationEvent", "HackathonEvent", "TheaterEvent", "LocalBusiness", "Restaurant", "Store", "MedicalBusiness", "LodgingBusiness", "AutomotiveBusiness", "FinancialService",
		"AutoRepair", "FoodEstablishment", "Bakery", "CafeOrCoffeeShop", "BarOrPub", "Dentist", "Attorney", "LegalService", "RealEstateAgent", "SportsActivityLocation",
		"ProfessionalService", "BikeStore", "AutoDealer", "HomeAndConstructionBusiness", "Storefront", "WebPage", "https://schema.org/bakery", "http://schema.org/Event", "schema:Store", " Store ",
	} {
		quoted := strconv.Quote(typ)
		own := strings.Replace(node, `"@type":"T"`, `"@type":`+quoted, 1)
		add(own)
		add(strings.Replace(node, `"@type":"T"`, `"@type":["Thing","LocalBusiness",`+quoted+`,"Event"]`, 1))
		add(strings.Replace(node, `"@type":"T"`, `"@type":["Thing","Place",`+quoted+`]`, 1))
		add("[" + strings.Replace(node, `"@type":"T"`, `"@type":"Store"`, 1) + `,{"@type":` + quoted + `,"name":"Other"}]`)
		add("[" + strings.Replace(node, `"@type":"T"`, `"@type":"Event"`, 1) + `,{"@type":["Thing",` + quoted + `],"name":"Other"}]`)
	}
	return pages
}

const b46LocalNode = `{"@type":"T","name":"Card","startDate":"2026-05-01","telephone":"555 0100"}`

// b46TextForms are the shapes of one text value.
var b46TextForms = []string{`"x"`, `7`, `{"name":"x"}`, `{"@value":"x"}`, `{"value":"x"}`, `{"data":"x"}`, `{"text":"x"}`, `["x"]`, `[{"name":"x"}]`, `{"text":"t","data":"d","value":"v","@value":"a","name":"n"}`, `{"text":"t","data":"d","value":"v","@value":"a"}`, `{"text":"t","data":"d","value":"v"}`, `{"text":"t","data":"d"}`, `"` + strings.Repeat("Long street ", 20) + `"`}

func b46AddressPages(node, pageURL string) (pages [][2]string) {
	for _, field := range []string{"streetAddress", "addressLocality", "addressRegion", "postalCode", "addressCountry"} {
		for _, form := range b46TextForms {
			pages = append(pages, [2]string{b46Page("Example page", strings.ReplaceAll(node, "ADDRESS", `{"`+field+`":`+form+`}`), b46Bodies[0]), pageURL})
		}
	}
	six := strings.TrimSuffix(strings.Repeat(`{"streetAddress":"1 A St"},`, 6), ",")
	return append(pages, [2]string{b46Page("Example page", strings.ReplaceAll(node, "ADDRESS", "["+six+"]"), b46Bodies[0]), pageURL})
}

func b46EventPages() [][2]string {
	const pageURL = "https://venue.example.org/events"
	add := func(pages [][2]string, ld string) [][2]string {
		return append(pages, [2]string{b46Page("Example page", ld, b46Bodies[0]), pageURL})
	}
	one := `{"@type":"Event","name":"E","startDate":"2026-01-01","location":{"name":"Hall","address":ADDRESS}}`
	pages := append(b46TypePages(b46LocalNode), b46AddressPages(one, pageURL)...)
	pages = append(pages, b46AddressPages("["+one+","+one+"]", pageURL)...)
	for _, n := range []int{49, 50, 51, 120} {
		pages = add(pages, "["+strings.Repeat(`{"@type":"Event","name":"E","startDate":"2026-01-01","url":"/e"},`, n)+`{"@type":"WebPage"}]`)
	}
	for _, f := range []string{
		`"eventStatus":"https://schema.org/EventPostponed","eventAttendanceMode":"HTTP://schema.org/OnlineEventAttendanceMode"`, `"eventStatus":5,"eventAttendanceMode":6,"description":7`,
		`"eventStatus":"` + strings.Repeat("status ", 20) + `","eventAttendanceMode":"` + strings.Repeat("mode ", 30) + `","description":"` + strings.Repeat("ab ", 450) + `"`,
		`"@type":["Thing"," https://schema.org/MusicEvent ","Event"]`, `"@type":["SportsEvent","Event"]`, `"@type":[7,{"a":1},"event"]`, `"name":5,"startDate":20260101`,
	} {
		event := `{"@type":"Event","name":"E","startDate":"2026-01-01",` + f + `}`
		pages = add(add(pages, event), "["+event+","+event+"]")
	}
	return pages
}

// b46LDPages wraps each JSON-LD text in a page.
func b46LDPages(pageURL string, lds ...string) (pages [][2]string) {
	for _, ld := range lds {
		pages = append(pages, [2]string{b46Page("Example page", ld, b46Bodies[0]), pageURL})
	}
	return pages
}

func b46VehiclePages() [][2]string {
	var lds []string
	for _, typ := range []string{"Car", "Motorcycle", "MotorizedBicycle", "Vehicle", "Product", "Bus"} {
		car := `{"@type":["Thing","` + typ + `"],"name":"V","vin":"1HGCM82633A004352"}`
		plain := `{"@type":["Thing","` + typ + `"],"name":"V"}`
		lds = append(lds, car, plain, "["+car+","+plain+"]", `{"@type":"ItemList","about":`+car+`}`, `{"@type":"ItemList","about":[`+plain+`,{"@type":"`+typ+`","name":"W"}]}`,
			`[{"@type":"Product","name":"P"},`+plain+`]`, `[{"@type":["Product","`+typ+`"],"name":"P"}]`)
	}
	for _, price := range []string{`"abc"`, `"$ 1,299.5"`, `"12 USD"`, `"10.125"`, `10.125`, `10.5`, `"1.2.3"`, `"1,000,000"`, `"$"`, `"-5"`} {
		car := `{"@type":"Car","name":"V","offers":{"price":` + price + `,"priceCurrency":"USD","seller":{"alternateName":"Lot"}}}`
		lds = append(lds, car, "["+car+`,{"@type":"Car","name":"W"}]`)
	}
	lds = append(lds, `{"@type":"Car","name":"V","vin":10000000000000000}`, `[{"@type":"Car","name":"V","vin":10000000000000000},{"@type":"Car","name":"W"}]`)
	return b46LDPages("https://dealer.example.com/v", lds...)
}

func b46DatasetPages() [][2]string {
	const org = `{"@id":"#o","@type":"Organization","name":"Org","url":"https://org.example.org/"}`
	const file = `{"@id":"#f","@type":"DataDownload","name":"File","contentUrl":"https://data.example.org/f.csv"}`
	var lds []string
	for _, typ := range []string{"Dataset", "DataCatalog"} {
		for _, f := range []string{"creator", "publisher", "sourceOrganization", "license", "distribution"} {
			for _, v := range []string{`{"@id":"#o"}`, `[{"@id":"#o"},{"@id":"#f"}]`, `{"@id":"#f"}`, `{"alternateName":"Alt"}`, `"Plain"`, `{"name":"N","alternateName":"Alt"}`} {
				lds = append(lds, `{"@graph":[{"@type":"`+typ+`","name":"D","`+f+`":`+v+`},`+org+`,`+file+`]}`)
			}
		}
	}
	lds = append(lds, `{"@type":"Dataset","name":"D","identifier":{"url":"https://id.example.org/1"}}`, `{"@type":"Dataset","name":"D","identifier":{"name":"n","url":"u"}}`,
		`{"@type":"Dataset","name":"D","distribution":[{"name":"A","url":"https://data.example.org/a"},{"name":"B"},{"name":"C","url":"/c","contentUrl":"/d"}]}`,
		`[{"@type":"Dataset","name":"D"},{"@type":"Dataset","name":"E"}]`, `[{"@type":"DataCatalog","name":"C"},{"@type":"Dataset","name":"E"}]`, `{"@type":"DatasetPart","name":"C"}`)
	return b46LDPages("https://data.example.org/set", lds...)
}

func b46LocalPages() [][2]string {
	pages := append(b46TypePages(b46LocalNode), b46AddressPages(`{"@type":"Store","name":"Card","address":ADDRESS}`, "https://site.example.org/page")...)
	var types []string
	for _, typ := range []string{"Restaurant", "BikeStore", "Dentist", "https://schema.org/Bakery", " Hotel "} {
		types = append(types, strconv.Quote(typ), `["Thing",`+strconv.Quote(typ)+`]`, `["Thing","Place",`+strconv.Quote(typ)+`]`, `["Thing","Place","Organization",`+strconv.Quote(typ)+`]`, `["`+strings.TrimSpace(typ)+`","Store","LocalBusiness","Dentist"]`)
	}
	types = append(types, `["Thing","Place","Event"]`, `["Thing","Event"]`, `["Thing","Place","Organization","Event"]`, `[7,"Store"]`, `["BikeStore","Dentist","Restaurant","Store"]`)
	for _, typ := range types {
		pages = append(pages, [2]string{b46Page("Example page", `[{"@type":`+typ+`,"name":"Card","telephone":"1"},{"@type":"Store","name":"Second","telephone":"2"}]`, b46Bodies[0]), "https://site.example.org/page"})
	}
	for _, n := range []int{5, 6, 7, 13, 14, 15, 24, 25, 26, 27, 80} {
		words, list := strings.TrimSuffix(strings.Repeat("word,", n), ","), "["+strings.TrimSuffix(strings.Repeat(`"word",`, n), ",")+"]"
		for _, f := range []string{"servesCuisine", "makesOffer", "openingHours"} {
			for _, v := range []string{strconv.Quote(words), list} {
				pages = append(pages, [2]string{b46Page("Example page", `{"@type":"Store","name":"Card","telephone":"1","`+f+`":`+v+`}`, b46Bodies[0]), "https://site.example.org/page"})
			}
		}
	}
	for _, f := range []string{"servesCuisine", "makesOffer", "openingHours"} {
		for _, form := range append(slices.Clip(b46TextForms), `"`+strings.Repeat("w", 230)+`"`, `["`+strings.Repeat("w", 230)+`"]`) {
			for _, v := range []string{form, "[" + form + "]"} {
				pages = append(pages, [2]string{b46Page("Example page", `{"@type":"Store","name":"Card","telephone":"1","`+f+`":`+v+`}`, b46Bodies[0]), "https://site.example.org/page"})
			}
		}
	}
	for _, extra := range []string{
		`"telephone":"1","hasMenu":{"name":"Menu"}`, `"telephone":"1","hasMenu":["a"]`, `"telephone":"1","hasMenu":{}`, `"telephone":"1","hasMenu":[]`, `"telephone":"1","hasMenu":"https://cafe.example.com/menu"`, `"hasMenu":{"name":"Menu"}`, `"hasMenu":["a"]`, `"hasMenu":[{"name":"M"}]`, `"hasMenu":"https://cafe.example.com/menu"`, `"hasMenu":[]`, `"address":"1 Main St"`, `"openingHours":"Mo 9-5"`,
		`"openingHoursSpecification":[{"dayOfWeek":"Monday","opens":"9"}]`, `"openingHoursSpecification":{"dayOfWeek":"Monday","opens":"9"}`, `"geo":{"latitude":1,"longitude":2}`, `"geo":[{"latitude":1,"longitude":2}]`, `"geo":{"latitude":1}`,
		`"geo":{"longitude":1}`, `"geo":[{"latitude":1,"longitude":2},{"latitude":3,"longitude":4}]`, `"geo":{"latitude":true,"longitude":2}`, `"priceRange":"$"`, `"openingHoursSpecification":[{"dayOfWeek":"Monday"},{"opens":"9"},{"dayOfWeek":",, Mo ,,Tu,","opens":"9","closes":"5"}],"openingHours":["Su off"]`,
		`"telephone":"1","url":"#top"`, `"telephone":"1","url":"http://site.example.org/x"`, `"telephone":"1","url":"http://other.example.org/x"`, `"telephone":"1","aggregateRating":{"ratingCount":7,"reviewCount":9,"ratingValue":"4"}`,
	} {
		pages = append(pages, [2]string{b46Page("Example page", `{"@type":"Store","name":"Card",`+extra+`}`, b46Bodies[0]), "https://site.example.org/page"})
	}
	return pages
}

var b46Modes = []b46Mode{
	{"schema_medical_html", "research-health/schema-medical", []b46Seed{
		{`{"@graph":[{"@type":"WebPage","name":"Page"},{"@type":"MedicalWebPage","name":"Asthma page","headline":"Asthma: an overview","about":{"@type":"MedicalCondition","name":"Asthma"},"lastReviewed":"2026-03-30","author":{"@id":"#person"},"description":"Airways swell."},{"@id":"#person","@type":"Person","name":"Dr. Ada Doe"}]}`, "https://clinic.example.org/asthma"},
		{`{"@type":["MedicalWebPage","Drug"],"name":"Albuterol","nonProprietaryName":"salbutamol","activeIngredient":["Albuterol",{"name":"Lactose"}],"dosageForm":"Inhaler","description":"Relaxes airways.","publisher":[{"name":"One"},"Two",{"alternateName":"Three"}],"url":"/drugs/albuterol (hfa)","datePublished":"2025-01-01"}`, "https://med.example.org/drugs/albuterol"},
		{`[{"@type":"https://schema.org/Physician","name":"Dr. B [Cardiology]","medicalSpecialty":["Cardiology",{"name":"Surgery"}],"telephone":"+1 555 0100","address":{"@type":"PostalAddress","streetAddress":"1 Main St","addressLocality":"Boulder","addressRegion":"CO","postalCode":"80301","addressCountry":{"name":"US"}},"url":"https://med.example.org/b"},{"@type":"MedicalClinic","name":"Clinic","address":{"@id":"#addr"}},{"@id":"#addr","streetAddress":"2 Side St","addressCountry":"US"}]`, "https://med.example.org/doctors"},
		{`{"@type":"MedicalWebPage","about":{"@id":"#cond"},"mentions":{"@type":"Thing","x":{"@id":"#cond","@type":"Thing","headline":"Hay fever"}},"signOrSymptom":[{"name":"Sneezing"},{"name":"Itching"},{"name":"Sneezing"}],"possibleTreatment":{"name":"Antihistamine"}}`, "https://med.example.org/hay-fever"},
		{`{"@graph":[{"@type":"MedicalWebPage","name":"Page"},{"@type":"medicalclinic","name":"Clinic","address":{"@id":"#addr"},"telephone":"555 0100"},{"@type":"Place","@id":"#addr","streetAddress":"9 Oak","addressRegion":"OH","postalCode":"44101","addressCountry":{"alternateName":"USA"}}]}`, "https://health.example.org/clinic"},
		{`{"@graph":[{"@type":"MedicalWebPage","name":"Page"},{"@type":"MedicalClinic","name":"Clinic"},{"@type":"Physician","name":"Dr A","address":{"name":"North Campus"}},{"@type":"Drug","name":"Drug A"},{"@type":"medicalCondition","name":"Condition A","about":{"name":"About"},"publisher":{"@id":"#pub"}},{"@type":"MedicalCondition","name":"Condition B"},{"@type":"Organization","@id":"#pub","name":"Publisher"}]}`, "https://health.example.org/all"},
		{`{"@graph":[{"@type":"MedicalWebPage","name":"Page"},{"@type":"drug","name":"Drug A"},{"@type":"physician","name":"Dr A"},{"@type":"Physician","name":"Dr B"}]}`, "https://health.example.org/drug"},
		{`{"@graph":[{"@type":"medicalwebpage","name":"Page"},{"@type":"physician","name":"Dr A","address":{"name":"North Campus"}},{"@type":"MedicalClinic","name":"Clinic"}]}`, "https://health.example.org/dr"},
	}, nil},
	{"schema_dataset_html", "research-health/schema-dataset", []b46Seed{
		{`{"@graph":[{"@type":"Dataset","name":"Rainfall","description":"<p>Daily <b>rain</b></p><ul><li>one</li></ul>","identifier":["a-1",{"value":"b-2"}],"license":{"@id":"#lic"},"creator":{"@id":"#person"},"temporalCoverage":["2017/..","2018"],"spatialCoverage":{"name":"Europe"},"url":"/d/rain","distribution":[{"@type":"DataDownload","name":"CSV | all","contentUrl":"https://data.example.org/files/rain (full).csv","encodingFormat":"text/csv","contentSize":"12 MB"},{"@id":"#dist"},{"contentUrl":"/x.json","fileFormat":"json"},{"contentSize":"1 KB"}]},{"@id":"#lic","name":"CC BY 4.0","url":"https://creativecommons.org/licenses/by/4.0/"},{"@id":"#person","@type":"Organization","name":"Weather [Office]"},{"@id":"#dist","name":"Parquet","contentUrl":"https://data.example.org/rain.parquet"}]}`, "https://data.example.org/rain"},
		{`[{"@type":"DataCatalog","headline":"Open catalog","description":"Line one\nLine two\n\n- item","sourceOrganization":"City","identifier":{"value":"cat-7"}},{"@type":"Thing","name":"x"}]`, "https://data.example.org/"},
		{`{"@type":"Dataset","name":"Only a name","identifier":"doi:10.1/x","license":"https://example.org/license","distribution":{"contentUrl":"https://data.example.org/one.zip"}}`, "https://data.example.org/one"},
	}, b46DatasetPages()},
	{"schema_vehicle_html", "commerce-social/schema-vehicle", []b46Seed{
		{`{"@graph":[{"@type":"AutoDealer","@id":"#dealer","name":"Metro [Auto]"},{"@type":["Product","Car"],"name":"2022 Charger | SXT","vehicleIdentificationNumber":"2c3cdxbg0nh250138","brand":{"name":"Dodge"},"model":{"name":"Charger"},"vehicleModelDate":"2022","mileageFromOdometer":{"value":31500.5,"unitCode":"SMI"},"color":"Red","vehicleTransmission":"Automatic","description":"One owner.","url":"/cars/1","offers":{"price":"$18,220.50","priceCurrency":"usd","seller":{"@id":"#dealer"}}}]}`, "https://dealer.example.com/cars/1"},
		{`[{"@type":"Car","name":"A","vin":"1HGCM82633A004352","offers":[{"lowPrice":12000,"priceCurrency":"EUR"}],"url":"https://dealer.example.com/a"},{"@type":"Vehicle","headline":"B","mileageFromOdometer":"12,000 miles","url":"https://dealer.example.com/b"},{"name":"C","vehicleIdentificationNumber":"1HGCM82633A004353","make":"Honda","year":2019,"seller":"Lot 7"},{"@type":"https://schema.org/Motorcycle","brand":"BMW","model":"R 1250","modelDate":2021},{"@type":"Car","name":"A again","vin":"1HGCM82633A004352"}]`, "https://dealer.example.com/all"},
		{`{"@type":"ItemList","itemListElement":[{"@type":"ListItem","item":{"@type":"Car","name":"One","mileageFromOdometer":{"value":"900","unitText":"km"}}},{"@type":"ListItem","item":{"@type":"Car","name":"Two","offers":{"price":0}}}]}`, "https://dealer.example.com/list"},
		{`{"@graph":[{"@type":"Motorcycle","@id":"#bike","headline":"Tour 1250","vin":" 1hgcm82633a004352 ","make":{"alternateName":"Bavarian"},"model":"R 1250","year":"2020","mileageFromOdometer":{"value":"12,500","unitText":"kmt"},"offers":[{"lowPrice":"1,250.50","highPrice":"2000","priceCurrency":" eur "}],"seller":[{"name":"Lot 7"},{"alternateName":"Lot Seven"},"Lot"],"color":"Blue","url":"https://dealer.example.com/v?a=1&b=[2]"}]}`, "https://dealer.example.com/v"},
		{`{"@type":["Product","MotorizedBicycle"],"brand":[{"name":"Vespa"}],"model":{"name":"GTS"},"modelDate":"2021","mileageFromOdometer":1200,"offers":{"price":4999.999,"priceCurrency":"USD","seller":{"alternateName":"Scooter Shop"}},"seller":"Own Seller"}`, "https://dealer.example.com/v"},
		{`{"@graph":[{"@type":"Brand","@id":"#b","name":"Honda"},{"@type":"Organization","@id":"#s","name":"Seller Org"},{"@type":"QuantitativeValue","@id":"#m","value":"5","unitCode":"smi"},{"@type":"Car","name":"Ref car","brand":{"@id":"#b"},"mileageFromOdometer":{"@id":"#m"},"seller":{"@id":"#s"},"isRelatedTo":{"@type":"Car","name":"Nested car is not listed"}},{"@type":"Vehicle","name":"Ref van","make":{"@id":"#b"},"offers":{"price":"10","seller":{"@id":"#s"}}}]}`, "https://dealer.example.com/v"},
		{`[{"@type":"Vehicle","modelDate":"2020","brand":"B1"},{"vehicleIdentificationNumber":"1HGCM82633A004010","brand":"B1"},{"@type":"Vehicle","modelDate":"2020","brand":{"name":"B2"}},{"vin":"1HGCM82633A004011","brand":{"name":"B2"}},{"@type":"Vehicle","modelDate":"2020","brand":{"alternateName":"B3"}},{"vehicleIdentificationNumber":"1HGCM82633A004012","brand":{"alternateName":"B3"}},{"@type":"Vehicle","modelDate":"2020","make":"M1"},{"vin":"1HGCM82633A004013","make":"M1"},{"@type":"Vehicle","modelDate":"2020","make":{"name":"M2"}},{"vehicleIdentificationNumber":"1HGCM82633A004014","make":{"name":"M2"}},{"@type":"Vehicle","modelDate":"2020","make":{"alternateName":"M3"}},{"vin":"1HGCM82633A004015","make":{"alternateName":"M3"}},{"@type":"Vehicle","modelDate":"2020","brand":["B4"]},{"vehicleIdentificationNumber":"1HGCM82633A004016","brand":["B4"]},{"@type":"Vehicle","modelDate":"2020","brand":[{"name":"B5"}]},{"vin":"1HGCM82633A004017","brand":[{"name":"B5"}]},{"@type":"Vehicle","modelDate":"2020","make":["M4"]},{"vehicleIdentificationNumber":"1HGCM82633A004018","make":["M4"]},{"@type":"Vehicle","modelDate":"2020","make":[{"name":"M5"}]},{"vin":"1HGCM82633A004019","make":[{"name":"M5"}]},{"@type":"Vehicle","modelDate":"2020","model":"X1"},{"vehicleIdentificationNumber":"1HGCM82633A004020","model":"X1"},{"@type":"Vehicle","modelDate":"2020","model":2500},{"vin":"1HGCM82633A004021","model":2500},{"@type":"Vehicle","modelDate":"2020","model":{"name":"X2"}},{"vehicleIdentificationNumber":"1HGCM82633A004022","model":{"name":"X2"}},{"vin":10000000000000000,"model":"Numeric"},{"@type":"Thing","name":"No VIN, no type"},{"vin":"1HGCM82633A004099","name":"No make or model"}]`, "https://dealer.example.com/v"},
		{`{"@type":"ItemList","itemListElement":[{"@type":"Vehicle","modelDate":"2020","brand":"B1"},{"vehicleIdentificationNumber":"1HGCM82633A004010","brand":"B1"},{"@type":"Vehicle","modelDate":"2020","brand":{"name":"B2"}},{"vin":"1HGCM82633A004011","brand":{"name":"B2"}},{"@type":"Vehicle","modelDate":"2020","brand":{"alternateName":"B3"}},{"vehicleIdentificationNumber":"1HGCM82633A004012","brand":{"alternateName":"B3"}},{"@type":"Vehicle","modelDate":"2020","make":"M1"},{"vin":"1HGCM82633A004013","make":"M1"},{"@type":"Vehicle","modelDate":"2020","make":{"name":"M2"}},{"vehicleIdentificationNumber":"1HGCM82633A004014","make":{"name":"M2"}},{"@type":"Vehicle","modelDate":"2020","make":{"alternateName":"M3"}},{"vin":"1HGCM82633A004015","make":{"alternateName":"M3"}},{"@type":"Vehicle","modelDate":"2020","brand":["B4"]},{"vehicleIdentificationNumber":"1HGCM82633A004016","brand":["B4"]},{"@type":"Vehicle","modelDate":"2020","brand":[{"name":"B5"}]},{"vin":"1HGCM82633A004017","brand":[{"name":"B5"}]},{"@type":"Vehicle","modelDate":"2020","make":["M4"]},{"vehicleIdentificationNumber":"1HGCM82633A004018","make":["M4"]},{"@type":"Vehicle","modelDate":"2020","make":[{"name":"M5"}]},{"vin":"1HGCM82633A004019","make":[{"name":"M5"}]},{"@type":"Vehicle","modelDate":"2020","model":"X1"},{"vehicleIdentificationNumber":"1HGCM82633A004020","model":"X1"},{"@type":"Vehicle","modelDate":"2020","model":2500},{"vin":"1HGCM82633A004021","model":2500},{"@type":"Vehicle","modelDate":"2020","model":{"name":"X2"}},{"vehicleIdentificationNumber":"1HGCM82633A004022","model":{"name":"X2"}},{"vin":10000000000000000,"model":"Numeric"},{"@type":"Thing","name":"No VIN, no type"},{"vin":"1HGCM82633A004099","name":"No make or model"}]}`, "https://dealer.example.com/v"},
		{`{"@type":"ItemList","itemListElement":[{"@type":"Car","headline":"H1","vin":"1HGCM82633A004352","brand":{"@id":"#b"},"seller":{"@id":"#s"},"mileageFromOdometer":{"@id":"#m"}},{"@type":"Motorcycle","model":{"name":"M2"},"make":{"@id":"#b"},"offers":{"price":"5","seller":{"@id":"#s"}}},{"@type":"MotorizedBicycle","name":"N3","offers":[{"price":"5","seller":{"name":"S3"}}]},{"vin":"1HGCM82633A004353","model":"Typeless"}],"about":[{"@type":"Brand","@id":"#b","name":"Honda"},{"@type":"Organization","@id":"#s","name":"Seller Org"},{"@type":"QuantitativeValue","@id":"#m","value":"5","unitCode":"KMT"}]}`, "https://dealer.example.com/v"},
	}, b46VehiclePages()},
	{"schema_event_html", "commerce-social/schema-event", []b46Seed{
		{`{"@graph":[{"@type":"Place","@id":"#hall","name":"City Hall","address":{"streetAddress":"1 Main St","addressLocality":"Boulder","addressRegion":"CO","postalCode":"80302","addressCountry":{"@type":"Country","name":"US"}}},{"@type":"MusicEvent","name":"Jazz | Night","startDate":"2026-12-01T19:00","endDate":"2026-12-01T22:00","eventStatus":"https://schema.org/EventScheduled","eventAttendanceMode":"OfflineEventAttendanceMode","location":{"@id":"#hall"},"organizer":[{"name":"Org A"},{"name":"Org B"}],"performer":"The Trio","offers":[{"price":"25","priceCurrency":"USD","url":"https://tickets.example.org/1"},{"lowPrice":10,"highPrice":40,"priceCurrency":"USD"}],"url":"/events/jazz","description":"An evening of jazz."}]}`, "https://venue.example.org/events/jazz"},
		{`[{"@type":"Event","name":"One","startDate":"2026-01-01","location":"Online","url":"https://venue.example.org/1","offers":{"lowPrice":"5","highPrice":"5"}},{"@type":"schema:Thing","name":"x"},{"@type":["Event","SportsEvent"],"name":"Two","startDate":"2026-01-02","endDate":"2026-01-03","location":[{"name":"Field","address":"2 Park Rd, Boulder"}],"performer":[{"name":"Team A"}]},{"@type":"BusinessEvent","name":"Three","startDate":"2026-01-04","location":{"url":"https://zoom.example.org/j/1","address":[{"streetAddress":"3 A St"},{"streetAddress":"4 B St","addressCountry":"CA"}]}},{"@type":"Event","name":"No date"}]`, "https://venue.example.org/calendar"},
		{`[{"@type":"Event","name":"Refs","startDate":"2026-03-01","location":{"@id":"#p"},"organizer":{"@id":"#o"},"performer":{"@id":"#o"},"offers":{"url":"/buy","price":0,"priceCurrency":"USD"}},{"@type":"Event","name":"Late","startDate":"2026-03-02","location":[{"@id":"#p"}],"url":"http://venue.example.org/late","offers":[{"price":1},{"price":2},{"price":3},{"price":4},{"price":5}]},{"@type":"Place","@id":"#p","url":"https://venue.example.org/place","address":"9 Ref Rd"},{"@type":"Organization","@id":"#o","name":"Ref Org"}]`, "https://venue.example.org/refs"},
		{`[{"@type":"Event","startDate":"2026-03-01"},{"@type":"Event","name":"Only","startDate":"2026-03-02","location":{"name":"Hall","address":{"streetAddress":["1 A St"],"addressLocality":{"value":"V"},"addressRegion":[{"name":"N"}],"postalCode":{"@value":"9"},"addressCountry":{"text":"T"}}}}]`, "https://venue.example.org/only"},
	}, b46EventPages()},
	{"schema_localbusiness_html", "commerce-social/schema-localbusiness", []b46Seed{
		{`{"@type":"Restaurant","name":"Cafe [One]","telephone":"(303) 555-0100","priceRange":"$$","servesCuisine":["Thai","Lao"],"url":"https://cafe.example.com/","address":{"streetAddress":"1 Main St","addressLocality":"Boulder","addressRegion":"CO","postalCode":"80302","addressCountry":"US"},"geo":{"latitude":40.01,"longitude":-105.27},"aggregateRating":{"ratingValue":"4.5","reviewCount":120},"openingHoursSpecification":[{"dayOfWeek":["https://schema.org/Monday","Tuesday"],"opens":"09:00","closes":"17:00"},{"dayOfWeek":"http://schema.org/Sunday","opens":"10:00","closes":"14:00"}],"makesOffer":[{"name":"Takeout"},{"name":"Delivery"}],"description":"A small cafe."}`, "https://cafe.example.com/boulder"},
		{`{"@graph":[{"@type":"WebSite","name":"Site"},{"@type":["Organization","BikeStore"],"name":"Wheel Works","openingHours":"Mo-Fr 09:00-17:00, Sa 10:00-14:00","servesCuisine":"None, Really","makesOffer":"Repairs, Rentals","address":"5 Spoke Ave","aggregateRating":{"ratingValue":5}},{"@type":"Place","@id":"#geo","latitude":"1.5","longitude":"2.5"},{"@type":"Store","name":"Second","telephone":"1"}]}`, "https://wheels.example.com/about"},
		{`{"@graph":[{"@type":"Dentist","name":"Smile","address":{"@id":"#a"},"geo":{"@id":"#g"},"makesOffer":[{"name":"A"},"B",{"text":"C"}],"openingHours":["Mo 09:00-17:00","Tu 09:00-17:00"],"description":"# Not a heading"},{"@type":"PostalAddress","@id":"#a","streetAddress":"1 Ref St"},{"@type":"GeoCoordinates","@id":"#g","latitude":"1.50","longitude":"2"}]}`, "https://dentist.example.com/"},
	}, b46LocalPages()},
}

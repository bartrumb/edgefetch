package hub

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

func scrapeSite(t *testing.T, h *RouteHandler, u string, req ScrapeRequest) (map[string]any, int) {
	t.Helper()
	req.URL = u
	out, _, status := h.ExecuteScrape(context.Background(), req, http.Header{}, "owner")
	var plain map[string]any // as the caller reads it
	if err := json.Unmarshal([]byte(toJSONText(t, out)), &plain); err != nil {
		t.Fatal(err)
	}
	return plain, status
}

func siteHandler(t *testing.T, site mapTestSite) (*RouteHandler, *[][]crawl.Request) {
	t.Helper()
	calls := &[][]crawl.Request{}
	h := site.handler(t, calls)
	t.Cleanup(h.Close)
	return h, calls
}

func archiveOf(page string) mapTestSite {
	const saved = "https://web.archive.org/web/20260102030405"
	return mapTestSite{
		"https://archive.org/wayback/available?url=" + strings.ReplaceAll(url.QueryEscape(page), "+", "%20"): {
			ContentType: "application/json",
			Body:        `{"archived_snapshots":{"closest":{"available":true,"status":"200","timestamp":"20260102030405","url":"` + strings.Replace(saved, "https", "http", 1) + "/" + page + `"}}}`,
		},
		saved + "id_/" + page: {ContentType: "text/html", Body: "<html><head><title>Saved</title></head><body><main><p>The archived copy.</p></main></body></html>"},
	}
}

// The archive stands in for a site that is broken or gone, and never for one that refused.
func TestWaybackOnlyForADeadSite(t *testing.T) {
	const page = "https://news.example.com/story"
	cases := map[string]struct {
		res  crawl.Result
		hdr  map[string]string
		off  bool
		want bool
	}{
		"500":              {res: crawl.Result{Status: 500, Outcome: classify.OutcomeError, Problem: "HTTP 500"}, want: true},
		"dead DNS":         {res: crawl.Result{Outcome: "dns_not_found", Problem: "domain does not exist (DNS NXDOMAIN)"}, want: true},
		"not asked for":    {res: crawl.Result{Status: 500, Outcome: classify.OutcomeError}, off: true},
		"robots":           {res: crawl.Result{Outcome: classify.OutcomeError, Problem: "robots.txt disallowed /story"}},
		"403":              {res: crawl.Result{Status: 403, Outcome: classify.OutcomeStop, Problem: "HTTP 403"}},
		"401":              {res: crawl.Result{Status: 401, Outcome: classify.OutcomeError}},
		"404":              {res: crawl.Result{Status: 404, Outcome: classify.OutcomeNotFound}},
		"429":              {res: crawl.Result{Status: 429, Outcome: classify.OutcomeStop}},
		"challenge":        {res: crawl.Result{Status: 503, Outcome: classify.OutcomeChallenge, WAF: &classify.WAFMatch{}}},
		"challenge header": {res: crawl.Result{Status: 503, Outcome: classify.OutcomeError, ResponseHeaders: map[string]string{"cf-mitigated": "challenge"}}},
		"private address":  {res: crawl.Result{Outcome: classify.OutcomeBlockedSSRF, BlockedReason: "ssrf"}},
		"signed-in page":   {res: crawl.Result{Status: 500, Outcome: classify.OutcomeError}, hdr: map[string]string{"Authorization": "Bearer x"}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			r := scrapeRun{u: page, opts: scrapeOptions{waybackFallback: !tc.off, headers: tc.hdr}}
			if got := mayUseWayback(r, tc.res, ""); got != tc.want {
				t.Fatalf("mayUseWayback = %v, want %v", got, tc.want)
			}
		})
	}

	site := archiveOf(page)
	site[page] = crawl.Result{Status: 500, Outcome: classify.OutcomeError, Problem: "HTTP 500"}
	h, calls := siteHandler(t, site)
	out, status := scrapeSite(t, h, page, ScrapeRequest{WaybackFallback: true, MaxAge: 60_000})
	if status != http.StatusOK || out["contentSource"] != "wayback" || out["waybackTimestamp"] != "20260102030405" || !strings.Contains(strField(out["markdown"]), "archived copy") {
		t.Fatalf("status=%d out=%+v", status, out)
	}
	before := len(*calls)
	if out, _ = scrapeSite(t, h, page, ScrapeRequest{WaybackFallback: true, MaxAge: 60_000}); out["cached"] == true || len(*calls) == before {
		t.Fatal("an archived copy must not be cached: the site may come back")
	}
	site[page] = crawl.Result{Status: 403, Outcome: classify.OutcomeStop, Problem: "HTTP 403"}
	before = len(*calls)
	if out, status = scrapeSite(t, h, page, ScrapeRequest{WaybackFallback: true}); status == http.StatusOK || len(*calls) != before+1 {
		t.Fatalf("a refusal must be final: status=%d fetches=%d out=%+v", status, len(*calls)-before, out)
	}
}

const scanURL = "https://docs.example.com/scan.pdf"

func ocrHandler(t *testing.T, site mapTestSite, withService bool) (*RouteHandler, *[]*http.Request) {
	t.Helper()
	asked := &[]*http.Request{}
	ocr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*asked = append(*asked, r)
		_, _ = w.Write([]byte(`{"markdown":"# Letter\n\nThis text was read from the picture of the page. It is long enough to be more than one hundred characters.","sha256":"abc","ocr":{"pagesOcred":1}}`))
	}))
	t.Cleanup(ocr.Close)
	h, _ := siteHandler(t, site)
	h.opCli = ocr.Client() // as on a real hub, whose operator may name a service on its own network
	h.deps.Getenv = func(name string) string {
		if !withService {
			return ""
		}
		return map[string]string{"PDF_OCR_URL": ocr.URL + "/", "PDF_OCR_TOKEN": "test-token"}[name]
	}
	return h, asked
}

func TestOCRReadsScannedPDFs(t *testing.T) {
	scan := mapTestSite{scanURL: {ContentType: "application/pdf", PDFEngine: "pure-go", Markdown: "Scan", Body: "%PDF-1.4 scan"}}
	t.Run("always", func(t *testing.T) {
		h, asked := ocrHandler(t, scan, true)
		out, status := scrapeSite(t, h, scanURL, ScrapeRequest{OCR: "always"})
		if status != http.StatusOK || out["pdfEngine"] != "pymupdf-tesseract-ocr" || !strings.HasSuffix(strField(out["via"]), "+pdf-ocr") || !strings.HasPrefix(strField(out["markdown"]), "# Letter") {
			t.Fatalf("status=%d out=%+v", status, out)
		}
		if r := (*asked)[0]; r.Header.Get("Authorization") != "Bearer test-token" || r.URL.Query().Get("ocr") != "always" || r.URL.Query().Get("maxOcrPages") != "60" {
			t.Fatalf("request to the service: %s %v", r.URL, r.Header)
		}
	})
	t.Run("auto", func(t *testing.T) {
		h, asked := ocrHandler(t, scan, true)
		out, _ := scrapeSite(t, h, scanURL, ScrapeRequest{OCR: "auto"})
		if len(*asked) != 1 || out["ocr"] == nil || !strings.HasPrefix(strField(out["markdown"]), "# Letter") {
			t.Fatalf("out=%+v", out)
		}
	})
	t.Run("off", func(t *testing.T) {
		h, asked := ocrHandler(t, scan, true)
		if out, _ := scrapeSite(t, h, scanURL, ScrapeRequest{OCR: "off"}); len(*asked) != 0 || out["markdown"] != "Scan" {
			t.Fatalf("out=%+v", out)
		}
	})
	t.Run("no service", func(t *testing.T) {
		h, asked := ocrHandler(t, scan, false)
		for _, mode := range []string{"auto", "always"} {
			if out, status := scrapeSite(t, h, scanURL, ScrapeRequest{OCR: mode}); status != http.StatusOK || len(*asked) != 0 || out["markdown"] != "Scan" {
				t.Fatalf("%s: status=%d out=%+v", mode, status, out)
			}
		}
	})
	t.Run("a refused download is final", func(t *testing.T) {
		h, asked := ocrHandler(t, mapTestSite{scanURL: {Status: 429, Outcome: classify.OutcomeStop, Problem: "HTTP 429"}}, true)
		if out, status := scrapeSite(t, h, scanURL, ScrapeRequest{OCR: "always"}); status != http.StatusTooManyRequests || len(*asked) != 0 {
			t.Fatalf("status=%d out=%+v", status, out)
		}
	})
}

func TestPDFOptions(t *testing.T) {
	const doc = "https://docs.example.com/report.pdf"
	first := "The first page has text that is long enough to be taken for the text of a document and not for a scan of one."
	site := mapTestSite{doc: {
		ContentType: "application/pdf", PDFEngine: "pure-go", Markdown: first + "\n\n\fThe second page.",
		Body: "The text.", BodyBase64: base64.StdEncoding.EncodeToString([]byte("%PDF-1.4 raw")),
	}}
	h, calls := siteHandler(t, site)
	out, _ := scrapeSite(t, h, doc, ScrapeRequest{Parsers: []any{map[string]any{"type": "pdf", "pages": true, "pageMarkers": true, "maxPages": 7.0}}})
	if pages, _ := out["pages"].([]any); len(pages) != 2 || pages[1] != "The second page." {
		t.Fatalf("pages: %+v", out["pages"])
	}
	if md := strField(out["markdown"]); !strings.Contains(md, "<!-- page 2 -->\n\nThe second page.") || out["contentType"] != "application/pdf" {
		t.Fatalf("markers: %+v", out)
	}
	if sent := (*calls)[0][0]; sent.MaxPages != 7 || !sent.PDFPageBreaks {
		t.Fatalf("the node must get the PDF options: %+v", sent)
	}
	if out, _ = scrapeSite(t, h, doc, ScrapeRequest{}); strings.Contains(strField(out["markdown"]), "\f") || out["pages"] != nil {
		t.Fatalf("plain: %+v", out)
	}
	out, _ = scrapeSite(t, h, doc, ScrapeRequest{Parsers: []any{}, Formats: []any{"rawBase64"}})
	if raw, _ := base64.StdEncoding.DecodeString(strField(out["rawBase64"])); string(raw) != "%PDF-1.4 raw" || out["markdown"] != nil {
		t.Fatalf("not parsed: %+v", out)
	}
}

func TestDerivedFormats(t *testing.T) {
	const u = "https://shop.example.com/widget"
	h, calls := siteHandler(t, mapTestSite{u: {ContentType: "text/html", Body: `<html><head><title>Blue Widget</title>
<script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"Blue Widget","sku":"BW-1","offers":{"@type":"Offer","price":"19.50","priceCurrency":"USD"}}</script></head>
<body><main><h1>Blue Widget</h1><p>A small blue widget for the workshop. It fits every bench.</p></main></body></html>`}})
	req := ScrapeRequest{MaxAge: 60_000, Formats: []any{"product", "summary", "rawBase64", map[string]any{"type": "json", "schema": map[string]any{
		"type": "object", "properties": map[string]any{"title": map[string]any{"type": "string"}, "color": map[string]any{"type": "string"}}, "required": []any{"title", "color"},
	}}}}
	for _, from := range []string{"page", "cache"} {
		out, _ := scrapeSite(t, h, u, req)
		if (out["cached"] == true) != (from == "cache") || len(*calls) != 1 {
			t.Fatalf("%s: cached=%v fetches=%d", from, out["cached"], len(*calls))
		}
		product, _ := out["product"].(map[string]any)
		found, _ := out["json"].(map[string]any)
		if product["sku"] != "BW-1" || found["title"] != "Blue Widget" || out["jsonExtractionMode"] != "heuristic" || strField(out["summary"]) == "" || strField(out["rawBase64"]) == "" {
			t.Fatalf("%s: %s", from, toJSONText(t, out))
		}
		if warnings := toJSONText(t, out["warnings"]); !strings.Contains(warnings, "color") || out["markdown"] != nil {
			t.Fatalf("%s: warnings %s", from, warnings)
		}
	}
}

func TestLlmsTxtFormat(t *testing.T) {
	const u = "https://docs.example.com/guide"
	h, calls := siteHandler(t, mapTestSite{
		u:                                   {ContentType: "text/html", Body: "<html><body><main><h1>Guide</h1><p>Words.</p></main></body></html>"},
		"https://docs.example.com/llms.txt": {ContentType: "text/plain", Body: "# Docs\n\n> All docs.\n\n- [Guide](https://docs.example.com/guide): Start\n"},
	})
	if out, _ := scrapeSite(t, h, u, ScrapeRequest{}); out["llmsTxt"] != nil || len(*calls) != 1 {
		t.Fatalf("not asked for: %+v", out)
	}
	out, _ := scrapeSite(t, h, u, ScrapeRequest{Formats: []any{"markdown", "llmsTxt"}})
	if found, _ := out["llmsTxt"].(map[string]any); found["found"] != true || found["siteTitle"] != "Docs" || found["summary"] != "All docs." {
		t.Fatalf("llmsTxt: %+v", out["llmsTxt"])
	}
}

func TestScreenshotFormat(t *testing.T) {
	page := optionsTestPage()
	page.ScreenshotBase64 = "aGVsbG8="
	h, calls := scrapeOptionsHandler(t, page)
	out := scrapeOK(t, h, ScrapeRequest{Formats: []any{map[string]any{"type": "screenshot", "fullPage": true, "quality": 60.0, "viewport": map[string]any{"width": 800.0, "height": 600.0}}}})
	if sent := (*calls)[0][0]; sent.Kind != classify.KindRender || !strings.Contains(toJSONText(t, out), "aGVsbG8=") {
		t.Fatalf("sent=%+v out=%+v", sent, out)
	}
}

// A node without a browser hands a screenshot back, so that the hub can ask another node.
func TestNoBrowserAnswer(t *testing.T) {
	if got := noBrowserAnswer(context.Background(), "x"); got.status != 503 || got.body["error"] != "browser_worker_required" {
		t.Fatalf("%+v", got)
	}
	if got := noBrowserAnswer(WithRelayCaller(context.Background(), RelayCaller{}), "x"); got.body["error"] != "relay_node_busy" {
		t.Fatalf("%+v", got)
	}
}

const boardAPI = "https://boards-api.greenhouse.io/v1/boards/acme/jobs"

func boardSite() mapTestSite {
	job := `{"id":%d,"title":"%s","absolute_url":"https://boards.greenhouse.io/acme/jobs/%d","updated_at":"2026-11-01T10:00:00Z","location":{"name":"Remote"}%s}`
	list := func(content string) string {
		return `{"jobs":[` + fmt.Sprintf(job, 1, "Platform Engineer", 1, content) + "," + fmt.Sprintf(job, 2, "Account Manager", 2, content) + `],"meta":{"total":2}}`
	}
	return mapTestSite{
		boardAPI + "?content=true": {ContentType: "application/json", Body: list(`,"content":"Long text"`)},
		boardAPI:                   {ContentType: "application/json", Body: list("")},
	}
}

func TestJobBoardFromItsAPI(t *testing.T) {
	const board = "https://boards.greenhouse.io/acme"
	fetched := func(calls *[][]crawl.Request) (urls []string) {
		for _, c := range *calls {
			urls = append(urls, c[0].URL)
		}
		return urls
	}
	h, calls := siteHandler(t, boardSite())
	if out, status := scrapeSite(t, h, board, ScrapeRequest{}); status != http.StatusOK || out["extractorId"] != "greenhouse-board" || out["total"] != 2.0 || (*calls)[0][0].URL != boardAPI+"?content=true" {
		t.Fatalf("status=%d calls=%v out=%+v", status, fetched(calls), out)
	}
	h, calls = siteHandler(t, boardSite())
	if out, _ := scrapeSite(t, h, board, ScrapeRequest{AtsLiteBoard: true}); out["total"] != 2.0 || len(*calls) != 1 || (*calls)[0][0].URL != boardAPI {
		t.Fatalf("lite: calls=%v out=%+v", fetched(calls), out)
	}
	tooLarge := boardSite()
	tooLarge[boardAPI+"?content=true"] = crawl.Result{Status: 200, Outcome: classify.OutcomeError, Truncated: true, Problem: "body too large"}
	h, calls = siteHandler(t, tooLarge)
	if out, _ := scrapeSite(t, h, board, ScrapeRequest{}); out["total"] != 2.0 || len(*calls) != 2 {
		t.Fatalf("too large: calls=%v out=%+v", fetched(calls), out)
	}
	gone := mapTestSite{boardAPI + "?content=true": {Status: 404, Outcome: classify.OutcomeNotFound, ContentType: "application/json", Body: "{}"}}
	h, calls = siteHandler(t, gone)
	if out, status := scrapeSite(t, h, board, ScrapeRequest{}); status != http.StatusNotFound || out["error"] != "not_found" || len(*calls) != 1 {
		t.Fatalf("gone: status=%d calls=%v out=%+v", status, fetched(calls), out)
	}
}

func TestPageKeyTwinsOption(t *testing.T) {
	h, _ := siteHandler(t, mapTestSite{})
	for value, want := range map[string]bool{"": false, "1": true, "true": true, "0": false, "false": false} {
		h.deps.Getenv = func(name string) string { return map[string]string{"EDGEFETCH_ALLOW_PAGE_KEY_TWINS": value}[name] }
		if (ScrapeRequest{}).options().pageKeyTwins != nil || h.pageKeyTwinsAllowed() != want {
			t.Fatalf("without the option the hub's own setting %q decides (got %v, want %v)", value, h.pageKeyTwinsAllowed(), want)
		}
	}
	for _, want := range []bool{true, false} {
		if got := (ScrapeRequest{AllowPageKeyTwins: want}).options().pageKeyTwins; got == nil || *got != want {
			t.Fatalf("allowPageKeyTwins %v: %v", want, got)
		}
	}
}

func TestNewOptionsHaveTheirOwnCacheEntry(t *testing.T) {
	key := func(req ScrapeRequest) string { return req.cacheURL("https://example.com/a.pdf", req.options()) }
	seen := map[string]string{key(ScrapeRequest{}): "no options"}
	for name, req := range map[string]ScrapeRequest{
		"pages":        {Parsers: []any{map[string]any{"type": "pdf", "pages": true}}},
		"page markers": {Parsers: []any{map[string]any{"type": "pdf", "pageMarkers": true}}},
		"ocr off":      {OCR: "off"},
		"lite board":   {AtsLiteBoard: true},
		"page keys":    {AllowPageKeyTwins: true},
		"product":      {Formats: []any{"product"}},
		"json":         {Formats: []any{map[string]any{"type": "json", "prompt": "a"}}},
		"json prompt":  {Formats: []any{map[string]any{"type": "json", "prompt": "b"}}},
		"screenshot":   {Formats: []any{"screenshot"}},
		"full page":    {Formats: []any{map[string]any{"type": "screenshot", "fullPage": true}}},
	} {
		k := key(req)
		if other, ok := seen[k]; ok {
			t.Errorf("%s and %s share a cache entry", name, other)
		}
		seen[k] = name
	}
}

func TestProductFromARecord(t *testing.T) {
	got := extract.ProductFromPageAndRecord("", []map[string]any{{"title": "Widget", "variants": []any{map[string]any{"sku": "W-1", "price": "5.00", "available": true}}}},
		extract.ProductRecordContext{FinalURL: "https://shop.example.com/products/widget", Title: "Widget"})
	if dump := toJSONText(t, got); !strings.Contains(dump, "W-1") || !strings.Contains(dump, "Widget") {
		t.Fatalf("product: %s", dump)
	}
}

func TestBrandingKeepsRealFonts(t *testing.T) {
	got := withNamedFonts(extract.BrandingProfile{Fonts: []string{`"Inter"`, "var(--font-body)", "sans-serif", "Inter", "Open Sans"}}).Fonts
	if strings.Join(got, ",") != "Inter,Open Sans" {
		t.Fatalf("fonts: %q", got)
	}
}

func TestAdapterAnswerFollowsOptions(t *testing.T) {
	const u = "https://www.npmjs.com/package/widget"
	h, calls := siteHandler(t, mapTestSite{"https://registry.npmjs.org/widget": {
		ContentType: "application/json",
		Body:        `{"name":"widget","description":"A tiny widget.","dist-tags":{"latest":"1.2.0"},"versions":{"1.2.0":{"name":"widget","version":"1.2.0"}},"license":"MIT","readme":"Ask sam@example.com how to install it."}`,
	}})
	req := ScrapeRequest{MaxAge: 60_000, MaxChars: 40, RedactPII: true, Formats: []any{"markdown", "summary", map[string]any{
		"type": "json", "schema": map[string]any{"type": "object", "properties": map[string]any{"version": map[string]any{"type": "string"}}},
	}}}
	for _, from := range []string{"adapter", "cache"} {
		out, _ := scrapeSite(t, h, u, req)
		found, _ := out["json"].(map[string]any)
		if (out["cached"] == true) != (from == "cache") || len(*calls) != 1 || out["extractorId"] != "npm-registry" {
			t.Fatalf("%s: fetches=%d out=%+v", from, len(*calls), out)
		}
		if found["version"] != "1.2.0" || strField(out["summary"]) == "" || out["truncated"] != true || strings.Contains(toJSONText(t, out), "sam@") {
			t.Fatalf("%s: %+v", from, out)
		}
	}
}

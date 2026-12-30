package hub

import (
	"context"
	"net/http"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
)

func TestProjectScrapeFormatsKeepsOnlyWhatWasAsked(t *testing.T) {
	full := func() map[string]any {
		return map[string]any{"ok": true, "markdown": "m", "text": "t", "links": []string{}, "images": nil, "branding": map[string]any{}, "html": "h", "rawHtml": "h", "title": "T"}
	}
	for _, c := range []struct {
		formats []string
		keep    []string
		drop    []string
	}{
		{[]string{"markdown"}, []string{"markdown", "title"}, []string{"text", "links", "images", "branding", "html", "rawHtml", "rawHtmlSameAsHtml"}},
		{[]string{"markdown", "links"}, []string{"markdown", "links"}, []string{"text", "images", "html", "rawHtml"}},
		{[]string{"html"}, []string{"html"}, []string{"rawHtml", "rawHtmlSameAsHtml", "markdown", "text"}},
		{[]string{"rawHtml"}, []string{"rawHtml"}, []string{"html", "rawHtmlSameAsHtml", "markdown"}},
		{[]string{"html", "rawHtml"}, []string{"html", "rawHtmlSameAsHtml"}, []string{"rawHtml", "markdown"}},
		{[]string{"text", "images"}, []string{"text", "images"}, []string{"markdown", "links"}},
	} {
		out := full()
		projectScrapeFormats(out, c.formats)
		for _, k := range c.keep {
			if _, ok := out[k]; !ok {
				t.Errorf("%v: dropped %q", c.formats, k)
			}
		}
		for _, k := range c.drop {
			if _, ok := out[k]; ok {
				t.Errorf("%v: kept %q", c.formats, k)
			}
		}
	}
	errBody := map[string]any{"ok": false, "markdown": "kept on errors"}
	projectScrapeFormats(errBody, []string{"html"})
	if errBody["markdown"] == nil {
		t.Error("error answers are not projected")
	}
}

func TestScrapeEnvelopeCanonicalAndFavicon(t *testing.T) {
	h := &RouteHandler{}
	base := scrapeEnvelopeInput{URL: "https://ex.com/a", FinalURL: "https://ex.com/a", Markdown: "# A\n\nTwo words.", ContentType: "text/html"}

	same := base
	same.CanonicalURL = "https://ex.com/a"
	out := h.scrapeEnvelope(same)
	meta := out["metadata"].(map[string]any)
	if meta["canonicalUrl"] != "https://ex.com/a" || out["canonicalUrl"] != nil || out["crossOriginCanonical"] != nil {
		t.Errorf("same-page canonical: top %v meta %v", out["canonicalUrl"], meta["canonicalUrl"])
	}
	if out["favicon"] != "https://ex.com/favicon.ico" || out["wordCount"] != 3 || out["pipelineVersion"] != scrapePipelineVersion {
		t.Errorf("envelope: favicon %v wordCount %v version %v", out["favicon"], out["wordCount"], out["pipelineVersion"])
	}

	other := base
	other.CanonicalURL = "https://www.other.example/a"
	out = h.scrapeEnvelope(other)
	if out["canonicalUrl"] != "https://www.other.example/a" || out["crossOriginCanonical"] != true {
		t.Errorf("cross-origin canonical: %v %v", out["canonicalUrl"], out["crossOriginCanonical"])
	}

	www := base
	www.CanonicalURL = "https://www.ex.com/b"
	if out = h.scrapeEnvelope(www); out["crossOriginCanonical"] != nil {
		t.Error("www. alone is not another origin")
	}

	unsafe := base
	unsafe.CanonicalURL = "http://127.0.0.1/x"
	out = h.scrapeEnvelope(unsafe)
	if out["canonicalUrl"] != nil || out["metadata"].(map[string]any)["canonicalUrl"] != "http://127.0.0.1/x" {
		t.Errorf("unsafe canonical stays in metadata only: top %v", out["canonicalUrl"])
	}

	empty := base
	empty.Markdown = ""
	if out = h.scrapeEnvelope(empty); out["wordCount"] != nil || out["title"] != nil {
		t.Errorf("no words, no title: %v %v", out["wordCount"], out["title"])
	}
}

func TestRawBodyForContentState(t *testing.T) {
	for _, c := range []struct{ raw, ct, want string }{
		{"<html><body>x</body></html>", "text/html", "<html><body>x</body></html>"},
		{`  {"a":1}`, "application/json", `{"a":1}`},
		{"<rss/>", "application/xml", "<rss/>"},
		{"plain words", "text/plain", ""},
		{"# md", "text/markdown", ""},
		{"", "text/html", ""},
	} {
		if got := rawBodyForContentState(c.raw, c.ct); got != c.want {
			t.Errorf("rawBodyForContentState(%q, %q) = %q, want %q", c.raw, c.ct, got, c.want)
		}
	}
}

func TestBuildExtractedScrapeOutputRecordsFormatAndAdapterPreservation(t *testing.T) {
	const listHTML = `<!doctype html><html><body><main><ul class="jobs-list">` +
		`<li class="job-row"><a href="/jobs/1">Systems Engineer</a><span>Remote - Engineering</span><p>Build reliable distributed storage services in Go.</p></li>` +
		`<li class="job-row"><a href="/jobs/2">Security Engineer</a><span>Austin - Security</span><p>Audit network sandboxes, TLS policies and auth flows.</p></li>` +
		`<li class="job-row"><a href="/jobs/3">Platform Engineer</a><span>Seattle - Infrastructure</span><p>Maintain Linux container fleets and observability pipelines.</p></li>` +
		`</ul></main></body></html>`

	h := newRouteTestEnv(t, nil).handler
	res := crawl.Result{
		URL:         "https://jobs.example/openings",
		FinalURL:    "https://jobs.example/openings",
		Status:      200,
		Outcome:     classify.OutcomeOK,
		ContentType: "text/html; charset=utf-8",
	}

	// 1. Generic list records are computed only when formats includes "records".
	mdOnly, _, _, _ := h.buildExtractedScrapeOutput(
		context.Background(), "https://jobs.example/openings", res, listHTML, "node-1", ScrapeRequest{URL: "https://jobs.example/openings", Formats: []any{"markdown"}}.options(),
		ScrapeRequest{URL: "https://jobs.example/openings", Formats: []any{"markdown"}}, http.Header{}, "owner",
	)
	projectScrapeFormats(mdOnly, []string{"markdown"})
	if mdOnly["records"] != nil {
		t.Fatalf("expected no generic records when only markdown requested, got %v", mdOnly["records"])
	}

	withRecs, _, _, _ := h.buildExtractedScrapeOutput(
		context.Background(), "https://jobs.example/openings", res, listHTML, "node-1", ScrapeRequest{URL: "https://jobs.example/openings", Formats: []any{"markdown", "records"}}.options(),
		ScrapeRequest{URL: "https://jobs.example/openings", Formats: []any{"markdown", "records"}}, http.Header{}, "owner",
	)
	projectScrapeFormats(withRecs, []string{"markdown", "records"})
	recs, ok := withRecs["records"].([]map[string]any)
	if !ok || len(recs) != 3 {
		t.Fatalf("expected 3 list records when records format requested, got %T %v", withRecs["records"], withRecs["records"])
	}
	if recs[0]["title"] != "Systems Engineer" || recs[0]["url"] != "https://jobs.example/jobs/1" {
		t.Fatalf("unexpected first list record: %+v", recs[0])
	}

	// 2. Adapter records remain in the Go hub response even when "records" was not requested (Cloudflare hub parity).
	adapterRes := res
	adapterRes.Records = []map[string]any{{"title": "Adapter Job", "url": "https://jobs.example/jobs/99"}}
	adapterOut, _, _, _ := h.buildExtractedScrapeOutput(
		context.Background(), "https://jobs.example/openings", adapterRes, listHTML, "node-1", ScrapeRequest{URL: "https://jobs.example/openings", Formats: []any{"markdown"}}.options(),
		ScrapeRequest{URL: "https://jobs.example/openings", Formats: []any{"markdown"}}, http.Header{}, "owner",
	)
	projectScrapeFormats(adapterOut, []string{"markdown"})
	kept, ok := adapterOut["records"].([]map[string]any)
	if !ok || len(kept) != 1 || kept[0]["title"] != "Adapter Job" {
		t.Fatalf("expected adapter records kept without formats=[\"records\"], got %v", adapterOut["records"])
	}
}

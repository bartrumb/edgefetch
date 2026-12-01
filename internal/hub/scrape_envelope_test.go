package hub

import (
	"testing"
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
		{[]string{"markdown"}, []string{"markdown", "title"}, []string{"text", "links", "images", "branding", "html", "rawHtml"}},
		{[]string{"markdown", "links"}, []string{"markdown", "links"}, []string{"text", "images", "html"}},
		{[]string{"html"}, []string{"html", "rawHtml"}, []string{"markdown", "text"}},
		{[]string{"rawHtml"}, []string{"html", "rawHtml"}, []string{"markdown"}},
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

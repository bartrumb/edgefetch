package crawl

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
)

const testBBBProfileURL = "https://www.bbb.org/us/md/linthicum-heights/profile/property-management/american-community-management-inc-0011-10073"

const testBBBProfileHTML = `<!doctype html><html><head>
<title>American Community Management, Inc. | BBB Business Profile | Better Business Bureau</title>
<script type="application/ld+json">{"@context":"https://schema.org","@type":"LocalBusiness","name":"American Community Management, Inc.","telephone":"(410) 555-0199","address":{"@type":"PostalAddress","streetAddress":"800 N Hammonds Ferry Rd","addressLocality":"Linthicum Heights","addressRegion":"MD","postalCode":"21090"}}</script>
</head><body><main>
<h1>American Community Management, Inc.</h1>
<div data-testid="bbb-rating">A+</div>
<p>BBB Accredited Business since 1995. Years in Business: 31.</p>
</main></body></html>`

type funcRoundTripper func(*http.Request) (*http.Response, error)

func (f funcRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func makeHTTPResp(status int, ct, body string) *http.Response {
	h := make(http.Header)
	if ct != "" {
		h.Set("Content-Type", ct)
	}
	return &http.Response{
		StatusCode: status,
		Status:     http.StatusText(status),
		Header:     h,
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func TestSiteHTMLAdapterRunsBeforeNegotiatedMarkdown(t *testing.T) {
	var pageHits atomic.Int32
	var gotAccept string
	rt := funcRoundTripper(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == "/robots.txt" {
			return makeHTTPResp(200, "text/plain", "User-agent: *\nAllow: /\n"), nil
		}
		if req.URL.Path == "/llms.txt" {
			return makeHTTPResp(404, "text/plain", "not found"), nil
		}
		pageHits.Add(1)
		gotAccept = req.Header.Get("Accept")
		if strings.HasPrefix(gotAccept, "text/markdown") {
			return makeHTTPResp(200, "text/markdown; charset=utf-8", "## Cookies on BBB.org\n\nWe use cookies to give users the best content."), nil
		}
		return makeHTTPResp(200, "text/html; charset=utf-8", testBBBProfileHTML), nil
	})

	c := NewCrawler(rt, nil, "EdgeFetchTest/1.0", discardLog())
	results := c.Run(context.Background(), []Request{{
		ID:           "bbb-1",
		URL:          testBBBProfileURL,
		Kind:         classify.KindScrape,
		DiscoverLlms: Bool(false),
	}}, Options{Concurrency: 1, IncludeBody: true, TimeoutMs: 5000, MaxBytes: 1 << 20})

	if len(results) != 1 {
		t.Fatalf("expected 1 result, got %d", len(results))
	}
	res := results[0]
	if res.Outcome != classify.OutcomeOK {
		t.Fatalf("expected ok, got %+v", res)
	}
	if pageHits.Load() != 1 {
		t.Fatalf("expected exactly 1 page request, got %d", pageHits.Load())
	}
	if gotAccept != classify.DefaultHTMLFirstAccept {
		t.Fatalf("expected HTML-first Accept %q, got %q", classify.DefaultHTMLFirstAccept, gotAccept)
	}
	if res.ExtractorID != "bbb" {
		t.Fatalf("expected extractorId=bbb, got %q", res.ExtractorID)
	}
	if res.ContentSource == "origin-markdown" {
		t.Fatalf("expected HTML adapter output, not origin-markdown")
	}
	if strings.Contains(res.Markdown, "Cookies on BBB.org") {
		t.Fatalf("cookie banner must not replace BBB adapter output:\n%s", res.Markdown)
	}
	if !strings.Contains(res.Markdown, "American Community Management") {
		t.Fatalf("expected business record in markdown:\n%s", res.Markdown)
	}
}

func TestSiteHTMLAdapterEmptyFallsBackPolitelyToNegotiatedMarkdown(t *testing.T) {
	var pageHits atomic.Int32
	var accepts []string
	rt := funcRoundTripper(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == "/robots.txt" {
			return makeHTTPResp(200, "text/plain", "User-agent: *\nAllow: /\n"), nil
		}
		pageHits.Add(1)
		acc := req.Header.Get("Accept")
		accepts = append(accepts, acc)
		if strings.HasPrefix(acc, "text/markdown") {
			return makeHTTPResp(200, "text/markdown; charset=utf-8", "# BBB Fallback Guide\n\nOfficial markdown fallback content for this page."), nil
		}
		// 200 OK HTML that the BBB business-profile adapter refuses (no business profile fields/rating).
		return makeHTTPResp(200, "text/html; charset=utf-8", `<!doctype html><html><head><title>BBB</title></head><body><main><p>General info page without profile fields.</p></main></body></html>`), nil
	})

	c := NewCrawler(rt, nil, "EdgeFetchTest/1.0", discardLog())
	results := c.Run(context.Background(), []Request{{
		ID:           "bbb-fallback",
		URL:          testBBBProfileURL,
		Kind:         classify.KindScrape,
		DiscoverLlms: Bool(false),
	}}, Options{Concurrency: 1, IncludeBody: true, TimeoutMs: 5000, MaxBytes: 1 << 20})

	res := results[0]
	if res.Outcome != classify.OutcomeOK {
		t.Fatalf("expected ok, got %+v", res)
	}
	if pageHits.Load() != 2 {
		t.Fatalf("expected 2 requests (HTML first, then negotiated Markdown fallback), got %d (%v)", pageHits.Load(), accepts)
	}
	if accepts[0] != classify.DefaultHTMLFirstAccept || accepts[1] != classify.NegotiatedMarkdownFallbackAccept {
		t.Fatalf("unexpected Accept sequence: %v", accepts)
	}
	if res.ContentSource != "origin-markdown" {
		t.Fatalf("expected ContentSource=origin-markdown after adapter refused HTML, got %q", res.ContentSource)
	}
	if !res.HTMLAdapterAttempted {
		t.Fatal("expected HTMLAdapterAttempted=true")
	}
	if !strings.Contains(res.Markdown, "Official markdown fallback content") {
		t.Fatalf("expected negotiated markdown fallback content, got:\n%s", res.Markdown)
	}
}

func TestSiteWithoutAdapterStillPrefersNegotiatedMarkdownFirst(t *testing.T) {
	var pageHits atomic.Int32
	var gotAccept string
	rt := funcRoundTripper(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == "/robots.txt" {
			return makeHTTPResp(200, "text/plain", "User-agent: *\nAllow: /\n"), nil
		}
		pageHits.Add(1)
		gotAccept = req.Header.Get("Accept")
		if strings.HasPrefix(gotAccept, "text/markdown") {
			return makeHTTPResp(200, "text/markdown; charset=utf-8", "# Clean Site Markdown\n\nDirect negotiated markdown from origin."), nil
		}
		// HTML with Schema.org Article JSON-LD (only a generic schema-* adapter could match, never site-specific).
		return makeHTTPResp(200, "text/html; charset=utf-8", `<!doctype html><html><head><title>Article</title><script type="application/ld+json">{"@context":"https://schema.org","@type":"Article","headline":"Should not displace site markdown"}</script></head><body><p>HTML copy</p></body></html>`), nil
	})

	c := NewCrawler(rt, nil, "EdgeFetchTest/1.0", discardLog())
	results := c.Run(context.Background(), []Request{{
		ID:           "generic-md",
		URL:          "https://example.com/docs/intro",
		Kind:         classify.KindScrape,
		DiscoverLlms: Bool(false),
	}}, Options{Concurrency: 1, IncludeBody: true, TimeoutMs: 5000, MaxBytes: 1 << 20})

	res := results[0]
	if pageHits.Load() != 1 {
		t.Fatalf("expected 1 request for non-adapter site, got %d", pageHits.Load())
	}
	if gotAccept != classify.DefaultAgentPageAccept {
		t.Fatalf("expected DefaultAgentPageAccept %q, got %q", classify.DefaultAgentPageAccept, gotAccept)
	}
	if res.ContentSource != "origin-markdown" {
		t.Fatalf("expected ContentSource=origin-markdown, got %q", res.ContentSource)
	}
	if !strings.Contains(res.Markdown, "Direct negotiated markdown from origin.") {
		t.Fatalf("expected site markdown, got:\n%s", res.Markdown)
	}
}

func TestBlockedSiteAdapterFirstRequestMakesZeroSecondRequest(t *testing.T) {
	var pageHits atomic.Int32
	rt := funcRoundTripper(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == "/robots.txt" {
			return makeHTTPResp(200, "text/plain", "User-agent: *\nAllow: /\n"), nil
		}
		pageHits.Add(1)
		return makeHTTPResp(403, "text/html; charset=utf-8", "<html><body>Access Denied</body></html>"), nil
	})

	c := NewCrawler(rt, nil, "EdgeFetchTest/1.0", discardLog())
	results := c.Run(context.Background(), []Request{{
		ID:           "bbb-blocked",
		URL:          testBBBProfileURL,
		Kind:         classify.KindScrape,
		DiscoverLlms: Bool(false),
	}}, Options{Concurrency: 1, IncludeBody: true, TimeoutMs: 5000, MaxBytes: 1 << 20})

	if pageHits.Load() != 1 {
		t.Fatalf("SECURITY/POLITENESS: blocked first request must NOT make a second Markdown fallback request; got %d hits", pageHits.Load())
	}
	if results[0].Outcome == classify.OutcomeOK {
		t.Fatalf("expected non-OK outcome on 403, got %+v", results[0])
	}
}

func TestContentSignalDisallowedSiteAdapterMakesZeroSecondRequest(t *testing.T) {
	var pageHits atomic.Int32
	rt := funcRoundTripper(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == "/robots.txt" {
			return makeHTTPResp(200, "text/plain", "User-agent: *\nAllow: /\n"), nil
		}
		pageHits.Add(1)
		if strings.HasPrefix(req.Header.Get("Accept"), "text/markdown") {
			return makeHTTPResp(200, "text/markdown; charset=utf-8", "# Should never be fetched"), nil
		}
		resp := makeHTTPResp(200, "text/html; charset=utf-8", `<!doctype html><html><head><title>BBB</title></head><body><p>Empty profile</p></body></html>`)
		resp.Header.Set("Content-Signal", "search=yes, ai-input=no")
		return resp, nil
	})

	c := NewCrawler(rt, nil, "EdgeFetchTest/1.0", discardLog())
	results := c.Run(context.Background(), []Request{{
		ID:           "bbb-content-signal",
		URL:          testBBBProfileURL,
		Kind:         classify.KindScrape,
		DiscoverLlms: Bool(false),
	}}, Options{Concurrency: 1, IncludeBody: true, TimeoutMs: 5000, MaxBytes: 1 << 20})

	if pageHits.Load() != 1 {
		t.Fatalf("SECURITY/POLITENESS: Content-Signal: ai-input=no must NOT trigger a second Markdown fallback request; got %d hits", pageHits.Load())
	}
	if !hasContentSignalDisallowedHeader(results[0].ResponseHeaders) {
		t.Fatalf("expected Content-Signal: ai-input=no header to be preserved, got %+v", results[0].ResponseHeaders)
	}
}

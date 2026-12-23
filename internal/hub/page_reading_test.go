package hub

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/browser"
	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
)

const thinAppPage = `<!doctype html><html><head><title>App</title><script src="/app.js"></script></head><body><div id="root"></div></body></html>`

// pageSite answers plain fetches from pages and browser fetches from rendered.
func pageSite(t *testing.T, pages, rendered mapTestSite) (*RouteHandler, *[]crawl.Request) {
	t.Helper()
	asked := &[]crawl.Request{}
	h := NewRouteHandler(RouteDeps{
		AllowURL: crawl.PublicHTTPS,
		DispatchFetch: func(_ context.Context, call crawl.FetchCall, _, _ string, _ http.Header) (crawl.FetchReply, string, int, error) {
			rq := call.Requests[0]
			*asked = append(*asked, rq)
			site := pages
			if rq.Kind == classify.KindRender {
				site = rendered
			}
			res, ok := site[rq.URL]
			switch {
			case !ok:
				res = crawl.Result{Status: 404, Outcome: classify.OutcomeSkip}
			case res.Outcome == "":
				res.Status, res.Outcome = 200, classify.OutcomeOK
			}
			res.ID, res.URL = rq.ID, rq.URL
			return crawl.FetchReply{Results: []crawl.Result{res}}, "agent:test", 200, nil
		},
	})
	return h, asked
}

func TestThinScriptedPageIsReadInABrowser(t *testing.T) {
	const u = "https://app.example.com/guide"
	full := `<html><head><title>Guide</title></head><body><main><h1>Guide</h1><p>` + strings.Repeat("The widget guide explains each step. ", 20) + `</p></main></body></html>`
	h, asked := pageSite(t, mapTestSite{u: {Body: thinAppPage, ContentType: "text/html"}}, mapTestSite{u: {Body: full, Rendered: true}})
	out, status := scrapeSite(t, h, u, ScrapeRequest{})
	if status != 200 || out["renderedVia"] != renderedAuto || !strings.Contains(strField(out["markdown"]), "widget guide explains") {
		t.Fatalf("status %d, answer %+v", status, out)
	}
	if n := len(*asked); n == 0 || (*asked)[n-1].WaitForMs != defaultSettleMs {
		t.Fatalf("the browser was not given time to fill in the page: %+v", *asked)
	}
}

func TestThinPageStaysAsItIsWhenTheCallerTurnsRenderingOff(t *testing.T) {
	const u = "https://app.example.com/guide"
	h, asked := pageSite(t, mapTestSite{u: {Body: thinAppPage, ContentType: "text/html"}}, nil)
	scrapeSite(t, h, u, ScrapeRequest{RenderMode: "off"})
	for _, rq := range *asked {
		if rq.Kind == classify.KindRender {
			t.Fatalf("a browser was asked for %s", rq.URL)
		}
	}
}

func TestThinPageWithoutABrowserSaysSo(t *testing.T) {
	const u = "https://app.example.com/guide"
	h, _ := pageSite(t, mapTestSite{u: {Body: thinAppPage, ContentType: "text/html"}}, mapTestSite{u: {
		Status: 0, Outcome: classify.OutcomeError, Problem: browser.ErrBrowserUnavailable.Error(),
	}})
	out, _ := scrapeSite(t, h, u, ScrapeRequest{})
	if !strings.Contains(toJSONText(t, out["warnings"]), "browser-v1") {
		t.Fatalf("no warning about the missing browser: %+v", out)
	}
}

func TestRelayedThinPageBlamesOnlyTheNodeThatReadIt(t *testing.T) {
	const u = "https://app.example.com/guide"
	h, _ := pageSite(t, mapTestSite{u: {Body: thinAppPage, ContentType: "text/html"}}, mapTestSite{u: {
		Status: 0, Outcome: classify.OutcomeError, Problem: browser.ErrBrowserUnavailable.Error(),
	}})
	ctx := WithRelayCaller(context.Background(), RelayCaller{UserID: "owner"})
	out, _, _ := h.ExecuteScrape(ctx, ScrapeRequest{URL: u}, http.Header{}, "owner")
	if text := toJSONText(t, out["warnings"]); strings.Contains(text, "no connected worker") || !strings.Contains(text, "the node that read it has no browser") {
		t.Fatalf("a node cannot say what other nodes have: %s", text)
	}
}

func TestWorkdayRedirectIsFollowed(t *testing.T) {
	const u, target = "https://jobs.example.com/old-link", "https://jobs.example.com/Workday"
	page := `<html><head><title>Engineer</title></head><body><main><h1>Engineer</h1><p>` + strings.Repeat("Design and test the widgets. ", 20) + `</p></main></body></html>`
	h, asked := pageSite(t, mapTestSite{u: {Body: `{"widget":"redirect","url":"/Workday","externalSpa":true}`, ContentType: "application/json"}},
		mapTestSite{target: {Body: page, FinalURL: target}})
	out, status := scrapeSite(t, h, u, ScrapeRequest{})
	if status != 200 || out["url"] != u || out["finalUrl"] != target || out["redirected"] != true || !strings.Contains(strField(out["markdown"]), "Design and test") {
		t.Fatalf("status %d, answer %+v", status, out)
	}
	if last := (*asked)[len(*asked)-1]; last.WaitSelector != workdayReady {
		t.Fatalf("the browser did not wait for the posting: %+v", last)
	}
}

func TestFileWithoutTextIsRefused(t *testing.T) {
	const u = "https://example.com/photo"
	h, _ := pageSite(t, mapTestSite{u: {Body: "\x89PNG\r\n\x1a\n", ContentType: "image/png"}}, nil)
	out, status := scrapeSite(t, h, u, ScrapeRequest{})
	if status != http.StatusUnprocessableEntity || out["ok"] != false || !strings.Contains(strField(out["problem"]), "image/png") {
		t.Fatalf("status %d, answer %+v", status, out)
	}
}

func TestWordsAreCountedAfterRedaction(t *testing.T) {
	const u = "https://example.com/contact"
	h, _ := pageSite(t, mapTestSite{u: {Body: `<html><body><main><p>` + strings.Repeat("Write to the team at any time. ", 15) + `Call 415 555 0134 today.</p></main></body></html>`, ContentType: "text/html"}}, nil)
	out, _ := scrapeSite(t, h, u, ScrapeRequest{RedactPII: true})
	if got, want := out["wordCount"], float64(countWords(strField(out["markdown"]))); got != want {
		t.Fatalf("wordCount %v, the Markdown has %v", got, want)
	}
}

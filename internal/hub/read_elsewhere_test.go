package hub

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/browser"
	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
)

// Text that a rendering or OCR service read is checked like the page's own.
func TestInjectionInTextFromAService(t *testing.T) {
	const app, scan = "https://app.example.com/guide", "https://docs.example.com/scan.pdf"
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		text := "# Letter\n\n" + strings.Repeat("An ordinary sentence. ", 10) + injection
		writeJSON(w, http.StatusOK, map[string]any{"markdown": text, "results": []any{map[string]any{"markdown": text}}})
	}))
	defer service.Close()
	h, _ := pageSite(t, mapTestSite{
		app:  {Body: thinAppPage, ContentType: "text/html"},
		scan: {ContentType: "application/pdf", PDFEngine: "pure-go", Markdown: "Scan", Body: "%PDF-1.4 scan"},
	}, nil)
	h.opCli = service.Client()
	h.deps.Getenv = func(name string) string {
		return map[string]string{"PDF_OCR_URL": service.URL, "PDF_OCR_TOKEN": "test-token", "CRAWL4AI_API_URL": service.URL}[name]
	}
	for u, req := range map[string]ScrapeRequest{app: {SpaFallback: "crawl4ai"}, scan: {OCR: "always"}} {
		if out, status := scrapeSite(t, h, u, req); status != http.StatusOK || !strings.Contains(strField(out["markdown"]), "Letter") {
			t.Fatalf("%s: the service was not used: %d %v", u, status, out)
		}
		req.CheckPromptInjection = true
		out, status := scrapeSite(t, h, u, req)
		if status != http.StatusForbidden || out["error"] != "SCRAPE_PROMPT_INJECTION_DETECTED" || strings.Contains(toJSONText(t, out), injection) {
			t.Errorf("%s: status %d, %v", u, status, out)
		}
	}
}

// Addresses that a browser reports are passed on only if the caller could have asked for them.
func TestUnsafeAddressesFromABrowserAreDropped(t *testing.T) {
	const u = "https://app.example.com/portal"
	rte, _ := interactTestEnv(t, "")
	rte.mockHandler = func(rq crawl.Request, _ crawl.Options) crawl.Result {
		return crawl.Result{
			URL: rq.URL, FinalURL: "http://169.254.169.254/latest/meta-data/", Status: http.StatusOK, Outcome: classify.OutcomeOK, Rendered: true,
			ContentType: "text/html", Body: "<html><body><main><p>Portal</p></main></body></html>",
			ActionResults: []browser.ActionResult{
				{Index: 0, Type: "click", Status: "ok", URLChanged: true, FinalURL: "http://127.0.0.1:8787/internal"},
				{Index: 1, Type: "click", Status: "ok", URLChanged: true, FinalURL: "javascript:alert(1)"},
				{Index: 2, Type: "click", Status: "ok", URLChanged: true, FinalURL: "https://app.example.com/step2"},
			},
		}
	}
	click := map[string]any{"type": "click", "selector": "a"}
	out, _, status := rte.handler.ExecuteInteract(t.Context(), map[string]any{"url": u, "actions": []any{click, click, click}}, http.Header{}, "owner")
	answer := toJSONText(t, out)
	if status != http.StatusOK || out["finalUrl"] != u || !strings.Contains(answer, "/step2") {
		t.Errorf("status %d: %s", status, answer)
	}
	for _, unsafe := range []string{"169.254", "127.0.0.1", "javascript:"} {
		if strings.Contains(answer, unsafe) {
			t.Errorf("%s is in the answer: %s", unsafe, answer)
		}
	}
}

// A page that only holds a frame is read in a browser. A browser that got less text than the page had is not believed.
func TestBrowserIsUsedWhenItReadsMore(t *testing.T) {
	const u = "https://jobs.example.com/board"
	text := func(words string) string {
		return "<html><body><main><h1>Board</h1><p>" + words + "</p></main><script src=\"/a.js\"></script></body></html>"
	}
	for name, tc := range map[string]struct {
		plain, rendered, want string
	}{
		"frame":          {`<html><body><iframe src="https://widget.example.com/board"></iframe></body></html>`, text(strings.Repeat("posting ", 60)), "posting"},
		"less text read": {text("One two three four five six seven eight nine ten eleven twelve."), text("Empty"), "One two three"},
	} {
		h, _ := pageSite(t, mapTestSite{u: {Body: tc.plain, ContentType: "text/html"}}, mapTestSite{u: {Body: tc.rendered, ContentType: "text/html", Rendered: true}})
		if out, status := scrapeSite(t, h, u, ScrapeRequest{}); status != http.StatusOK || !strings.Contains(strField(out["markdown"]), tc.want) {
			t.Errorf("%s: status %d, %v", name, status, out)
		}
	}
}

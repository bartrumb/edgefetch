package hub

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/jobs"
)

const (
	workdaySettleMs = 2_200
	workdayReady    = `[data-automation-id="jobTitle"], [data-automation-id="jobFoundText"]`
)

// unsupportedFileAnswer refuses a file with no text to read, such as an image or an archive. A caller that asks for
// the bytes gets them.
func unsupportedFileAnswer(r scrapeRun, res crawl.Result, rawBody, finalURL, via string) *scrapeAnswer {
	if r.opts.wantsRawBytes() || r.kind() == classify.KindRender || isPDFReply(res, finalURL) {
		return nil
	}
	unsupported, _, reason := extract.DetectUnsupportedBinaryPayload([]byte(rawBody), res.ContentType, finalURL)
	if !unsupported {
		return nil
	}
	return &scrapeAnswer{
		body: map[string]any{
			"ok": false, "url": r.u, "finalUrl": finalURL, "outcome": string(classify.OutcomeSkip), "status": res.Status, "problem": reason, "via": via,
		},
		via: via, status: http.StatusUnprocessableEntity, problem: reason, outcome: string(classify.OutcomeSkip),
	}
}

// workdayPostingAnswer answers from Workday's API when Workday sent only the address of its app, or returns nil.
func (h *RouteHandler) workdayPostingAnswer(ctx context.Context, r scrapeRun, target string) *scrapeAnswer {
	asked := r.u
	r.u = target
	ans := h.atsAnswer(ctx, r)
	if ans == nil || (ans.status != http.StatusOK && ans.status != http.StatusForbidden) {
		return nil // a refusal is final; anything else leaves the browser a chance
	}
	ans.body["url"], ans.body["finalUrl"] = asked, target
	addRedirect(ans.body, asked, target)
	return ans
}

// renderWorkdayPage opens the app in a browser.
func (h *RouteHandler) renderWorkdayPage(ctx context.Context, r scrapeRun, target string) (crawl.Result, string, bool) {
	if r.req.RenderMode == "off" {
		return crawl.Result{}, "", false
	}
	call := r.browserCall("workday-1", target, workdaySettleMs)
	call.Requests[0].WaitSelector = workdayReady
	res, via, ok := h.fetchForScrape(ctx, r, call)
	if body := decodeReplyBodyString(res); !ok || body == "" || !utf8.ValidString(body) {
		return crawl.Result{}, "", false
	}
	res.ContentType, res.Rendered = renderedContentType, true
	return res, via, true
}

// browserCall asks a node to open u in a browser and to wait settleMs for the page to fill in.
func (r scrapeRun) browserCall(id, u string, settleMs int) crawl.FetchCall {
	call := crawl.FetchCall{
		MaxSeconds: 45, Options: crawl.Options{Concurrency: 1, IncludeBody: true, RespectRobots: crawl.Bool(true), MaxBytes: 16 << 20},
		Requests: []crawl.Request{{ID: id, URL: u}},
	}
	r.opts.applyTo(&call, r.req)
	call.Options.TimeoutMs, call.MaxSeconds = renderTimeoutMs, 45
	req := &call.Requests[0]
	req.Kind, req.RenderMode, req.WaitForMs = classify.KindRender, "always", settleMs
	if !sameSiteHost(r.u, u) {
		req.Headers = nil // the caller's headers are for the site it named
	}
	return call
}

// explainFailedSource says that the page had to answer in place of a site's API. When the page is empty too, it
// returns a refusal, because an empty page must not look like a success.
func explainFailedSource(r scrapeRun, out map[string]any, res crawl.Result, via string) *scrapeAnswer {
	if r.failed == nil || r.failed.adapterID == "" || out["ok"] != true {
		return nil
	}
	id, reason := r.failed.adapterID, "twin_"+r.failed.outcome
	if strings.TrimSpace(strField(out["markdown"])) != "" || out["records"] != nil {
		addScrapeWarnings(out, fmt.Sprintf("The %s adapter could not read its source (%s); this result is the page itself.", id, reason))
		return nil
	}
	return &scrapeAnswer{
		body: map[string]any{
			"ok": false, "success": false, "outcome": "adapter_unavailable", "error": "adapter_unavailable", "adapter": id, "extractorId": id,
			"retryable": true, "upstreamStatus": firstPositiveStatus(res.Status, http.StatusOK), "via": via,
			"message": fmt.Sprintf("The %s adapter could not read its source (%s) and the page itself had no content (HTTP %d); retry shortly.", id, reason, res.Status),
		},
		via: via, status: http.StatusServiceUnavailable, problem: "adapter_unavailable", adapterID: id,
	}
}

// addRedirect says that the answer is from another address than the one asked for, and what that may have lost.
func addRedirect(out map[string]any, asked, final string) {
	moved := jobs.AnalyzeURLRedirect(asked, final)
	if !moved.Redirected {
		return
	}
	out["redirected"] = true
	if moved.RedirectNote != "" {
		out["redirectNote"] = moved.RedirectNote
	}
	if moved.FiltersMayBeLost {
		out["filtersMayBeLost"] = true
	}
}

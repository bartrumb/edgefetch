package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/jobs"
)

const jobBoardFetchSeconds = 45

// scrapeJobsPage reads one page for a jobs call: a page on a known job-board host through that host's API, anything
// else, and a page the API could not give, like /v1/scrape.
func (h *RouteHandler) scrapeJobsPage(ctx context.Context, page jobs.PageRequest, visibility string, hdr http.Header, ownerID string) (int, map[string]any, error) {
	if body, status := h.scrapeJobBoardAPI(ctx, page, hdr); body != nil {
		return status, body, nil
	}
	raw, err := json.Marshal(page)
	if err != nil {
		return 0, nil, err
	}
	// The twin of a job-board page is the API asked above: a refusal there is final.
	req := ScrapeRequest{Visibility: visibility, withJobPosting: true, withoutTwin: jobs.ResolveATSPreFetchSpec(page.URL) != nil}
	if err := json.Unmarshal(raw, &req); err != nil {
		return 0, nil, err
	}
	body, _, status := h.ExecuteScrape(ctx, req, hdr, ownerID)
	return status, body, nil
}

// scrapeJobBoardAPI reads a board or posting from its host's API. A nil body means the page itself has to be read.
func (h *RouteHandler) scrapeJobBoardAPI(ctx context.Context, page jobs.PageRequest, hdr http.Header) (map[string]any, int) {
	for _, f := range page.Formats {
		if f == "html" || f == "rawHtml" {
			return nil, 0
		}
	}
	spec := jobs.ResolveATSPreFetchSpec(page.URL)
	if spec == nil || h.deps.DispatchFetch == nil {
		return nil, 0
	}
	light := spec.LiteFallbackSpec()
	if page.ATSLiteBoard && light != nil {
		spec, light = light, nil
	}
	res, ok := h.fetchJobBoardAPI(ctx, spec, page, hdr)
	if !ok {
		return nil, 0
	}
	if res.Outcome == classify.OutcomeChallenge && sameSiteHost(spec.FetchURL, page.URL) {
		return originErrorResponse(page.URL, res, decodeReplyBodyString(res), time.Now())
	}
	if light != nil && boardTooLarge(res) {
		if lightRes, lightOK := h.fetchJobBoardAPI(ctx, light, page, hdr); lightOK && usableBoardReply(lightRes) {
			spec, res = light, lightRes
		}
	}
	body := decodeReplyBodyString(res)
	if usableBoardReply(res) {
		return jobBoardBody(spec, page, body), http.StatusOK
	}
	if !boardIsGone(spec.ID, res, body) {
		return nil, 0
	}
	status := res.Status
	if status != http.StatusGone {
		status = http.StatusNotFound
	}
	out := map[string]any{
		"ok": false, "url": page.URL, "finalUrl": page.URL, "outcome": "not_found", "error": "not_found", "retryable": false,
		"status": status, "extractorId": spec.ID, "problem": fmt.Sprintf("HTTP %d", res.Status),
	}
	if status != res.Status {
		out["upstreamStatus"] = res.Status
	}
	if strings.HasSuffix(spec.ID, "-job") {
		out["contentState"] = "closed_posting"
	}
	return out, status
}

func (h *RouteHandler) fetchJobBoardAPI(ctx context.Context, spec *jobs.ATSPreFetchSpec, page jobs.PageRequest, hdr http.Header) (crawl.Result, bool) {
	if u, err := url.Parse(spec.FetchURL); err != nil || h.allowURL(u) != nil {
		return crawl.Result{}, false
	}
	rep, _, _, err := h.deps.DispatchFetch(ctx, crawl.FetchCall{
		// A large employer's board with its job descriptions passes the 8 MiB default.
		MaxSeconds: jobBoardFetchSeconds,
		Options:    crawl.Options{Concurrency: 1, IncludeBody: true, MaxBytes: crawl.MaxMaxBytes, RespectRobots: crawl.Bool(true)},
		Requests: []crawl.Request{{
			ID: "ats-" + spec.ID, URL: spec.FetchURL, Method: spec.Method, RequestBody: spec.RequestBody, ContentType: spec.ContentType,
			Kind: classify.Kind(spec.Kind), Accept: spec.Accept,
		}},
	}, page.Target, page.Site, hdr)
	if err != nil || len(rep.Results) == 0 {
		return crawl.Result{}, false
	}
	markChallengeResults(&rep)
	res := rep.Results[0]
	if final, pErr := url.Parse(firstNonEmpty(res.FinalURL, spec.FetchURL)); pErr != nil || h.allowURL(final) != nil {
		return crawl.Result{}, false
	}
	return res, true
}

// boardRefused reports a reply that says the API may not be read: a bot challenge, robots.txt, or a content signal.
func boardRefused(res crawl.Result) bool {
	return res.Outcome == classify.OutcomeChallenge || res.WAF != nil || res.Outcome == "robots_disallowed" ||
		reRobotsDisallowed.MatchString(res.Problem) || hasContentSignalDisallowed(res)
}

// boardTooLarge reports a board that was cut at the size limit, or failed without an answer from the site.
func boardTooLarge(res crawl.Result) bool {
	if boardRefused(res) {
		return false
	}
	if res.Outcome == classify.OutcomeTooLarge {
		return true
	}
	if res.Status >= 400 && res.Status < 500 {
		return false
	}
	return res.Truncated || (res.Outcome == classify.OutcomeError && strings.TrimSpace(decodeReplyBodyString(res)) == "")
}

func usableBoardReply(res crawl.Result) bool {
	ok := res.Outcome == classify.OutcomeOK || (res.Truncated && res.Status == http.StatusOK)
	return ok && !boardRefused(res) && strings.TrimSpace(decodeReplyBodyString(res)) != ""
}

// boardIsGone reports that the API itself said the board or posting does not exist.
func boardIsGone(specID string, res crawl.Result, body string) bool {
	if boardRefused(res) {
		return false
	}
	platform := strings.TrimSuffix(strings.TrimSuffix(specID, "-board"), "-job")
	switch platform {
	case "greenhouse", "greenhouse-eu", "ashby", "lever", "lever-eu", "workable", "gem", "workday":
	default:
		return false
	}
	return platform != specID && (res.Status == http.StatusNotFound || res.Status == http.StatusGone ||
		jobs.IsWorkdayDefinitiveMiss(specID, res.Status, res.ContentType, body))
}

// jobBoardBody is the scrape answer for an API reply, or nil when the reply holds no board or posting.
func jobBoardBody(spec *jobs.ATSPreFetchSpec, page jobs.PageRequest, body string) map[string]any {
	doc := jobs.FormatATSResponse(page.URL, body, page.URL, jobs.DefaultHTMLToMD, time.Now())
	if doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil
	}
	out := map[string]any{
		"ok": true, "url": page.URL, "finalUrl": page.URL, "status": http.StatusOK, "extractorId": spec.ID, "contentState": "active",
		"markdown": doc.Markdown, "links": doc.Links, "nextCursor": doc.NextCursor,
		"metadata": map[string]any{"title": doc.Title, "description": doc.Description, "publishedTime": doc.PublishedTime},
	}
	if doc.JobPosting != nil {
		out["jobPosting"] = doc.JobPosting
	}
	if doc.Jobs != nil {
		out["jobs"] = doc.Jobs
	}
	if doc.Total != nil {
		out["total"] = *doc.Total
	}
	if doc.Truncated != nil {
		out["truncated"] = *doc.Truncated
	}
	projectScrapeFormats(out, page.Formats)
	return out
}

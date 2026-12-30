package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/jobs"
)

const (
	twinSourcePrefix = "twin:"
	maxAdapterBytes  = 8 << 20
)

// reHostedATS are the job boards whose own API says for sure that a posting is gone.
var reHostedATS = regexp.MustCompile(`^(?:greenhouse(?:-eu)?|ashby|lever(?:-eu)?|workable|gem|workday)-(?:board|job)$`)

// fromAdapterAPI reports that an answer was made from a site's API and not from its page.
func fromAdapterAPI(out map[string]any) bool {
	if su := strField(out["sourceUsed"]); su != "" {
		return su == "adapter_twin"
	}
	meta, _ := out["metadata"].(map[string]any)
	return strField(meta["alternateMarkdownUrl"]) != ""
}

// twinAnswer serves a page from its adapter's twin, or returns nil when no adapter can. A bot challenge on the page's
// own host and an entry that does not exist are final.
func (h *RouteHandler) twinAnswer(ctx context.Context, r scrapeRun) *scrapeAnswer {
	fetch := func(fctx context.Context, call crawl.FetchCall) (crawl.FetchReply, string, error) {
		if c, _ := relayCallerOf(fctx); len(call.Requests) == 1 {
			if res, ok := c.OfficialAPIs[call.Requests[0].URL]; ok {
				if res.Status >= http.StatusBadRequest {
					res.Outcome = classify.OutcomeError // an error reply is never content, whatever that hub says
				}
				return crawl.FetchReply{Results: []crawl.Result{res}}, "hub:official-api", nil
			}
		}
		if h.deps.DispatchFetch == nil {
			return crawl.FetchReply{}, "", errors.New("dispatch_not_configured")
		}
		rep, via, _, err := h.deps.DispatchFetch(fctx, call, r.req.Target, r.req.Site, r.hdr)
		return rep, via, err
	}
	doc, ok := resolvePreFetchTwin(ctx, r.u, r.opts.pageKeyTwins, h.allowURL, fetch, h.deps.OtelExporter)
	if !ok && doc == nil {
		if prefHost, learned := h.learnedShopifyPreferredHost(r.u); learned {
			doc, ok = resolveLearnedShopifyPreFetchTwin(ctx, r.u, prefHost, h.allowURL, fetch, h.deps.OtelExporter)
		}
	}
	if !ok {
		if doc != nil && (doc.SourceFailed || (doc.Result.Status == http.StatusUnauthorized && strings.HasPrefix(doc.Result.Problem, "api_key_required:"))) {
			return h.failedTwinAnswer(r, doc)
		}
		if doc == nil || (doc.Result.Outcome != classify.OutcomeChallenge && doc.Result.Outcome != classify.OutcomeNotFound && doc.Result.Outcome != classify.OutcomeRateLimited && doc.Result.BlockedPhase != "robots_page") {
			return nil
		}
		body, status := originErrorResponse(r.u, doc.Result, decodeReplyBodyString(doc.Result), h.now())
		body["via"], body["extractorId"] = doc.Via, doc.AdapterID
		outcome := fmt.Sprint(body["outcome"])
		switch outcome {
		case string(classify.OutcomeNotFound):
			status = http.StatusUnprocessableEntity
		case string(classify.OutcomeChallenge):
			status = http.StatusForbidden
		}
		return &scrapeAnswer{body: body, via: doc.Via, status: status, problem: outcome, outcome: outcome}
	}
	state := classify.ClassifyContentStateFull(classify.ContentStateInput{
		Status: doc.Result.Status, URL: r.u, FinalURL: doc.FinalURL, Title: doc.Title, Markdown: doc.Markdown, RawHTML: doc.Body, NowMs: h.now().UnixMilli(),
	})
	scrubbedFetch := extract.ScrubTwinURLSecrets(doc.FetchURL)
	meta := map[string]any{"title": doc.Title, "sourceURL": r.u, "alternateMarkdownUrl": scrubbedFetch}
	applyFreshnessMeta(meta, freshnessFromHeaders(doc.Result.ETag, doc.Result.LastModified, doc.Result.ResponseHeaders))
	for name, text := range map[string]string{
		"description": doc.Description, "author": doc.Author, "publishedTime": doc.PublishedTime, "contentType": doc.Result.ContentType,
	} {
		if text != "" {
			meta[name] = text
		}
	}
	out := map[string]any{
		"ok": true, "cached": false, "pipelineVersion": scrapePipelineVersion, "url": r.u, "finalUrl": r.u,
		"sourceUsed": "adapter_twin", "sourceUrl": scrubbedFetch,
		"status": doc.Result.Status, "via": doc.Via, "extractorId": doc.AdapterID, "contentSource": twinSourcePrefix + doc.AdapterID,
		"detected": detectedSite(extract.DetectSiteFrameworkParams{URL: r.u, Headers: doc.Result.ResponseHeaders}, doc.AdapterID, true),
		"rendered": false, "contentState": state.State, "metadata": meta, "markdown": doc.Markdown, "text": doc.Markdown, "links": doc.Links,
	}
	if state.Reason != "" {
		out["contentStateReason"] = state.Reason
	}
	if set := doc.Result.ArtifactSet; set != nil {
		out["artifactId"], out["artifactSet"] = set.ID, set
	}
	addPaging(out, doc.Doc.Total, doc.Doc.Returned, doc.Doc.Truncated, doc.Doc.NextCursor)
	if doc.Doc.Records != nil {
		out["records"] = extract.EncodeRecordURLs(doc.Doc.Records)
	}
	if doc.Doc.Pagination != nil {
		out["pagination"] = doc.Doc.Pagination
	}
	if doc.Kind == classify.KindText && strings.Contains(strings.ToLower(doc.Body), "jobposting") {
		if posting := jobs.ExtractJobPostingJSONLD(doc.Body, r.u, doc.Markdown); posting != nil {
			out["jobPosting"] = encodedURLs(posting)
		}
	}
	addDerivedFormats(out, pageContent{rawBody: doc.Body, doc: extract.ExtractedDocumentFull{
		Title: doc.Title, Description: doc.Description, Markdown: doc.Markdown, Text: doc.Markdown, CanonicalURL: r.u, Records: doc.Doc.Records,
		Links: doc.Links, Branding: extract.BrandingProfile{Title: doc.Title, Description: doc.Description, CanonicalURL: r.u},
	}}, r.opts)
	if len(doc.Body) > extract.MaxHTMLBytes && strings.Contains(strings.ToLower(doc.Result.ContentType), "html") {
		addSourceCut(out, len(doc.Body))
	}
	if r.opts.wants("rawBase64") {
		_, relayed := relayCallerOf(ctx)
		addRawBase64(out, doc.Result, relayed)
	}
	etag := firstNonEmpty(doc.Result.ETag, lowerHeadersMap(doc.Result.ResponseHeaders)["etag"])
	return finishedAnswer(h.finishScrape(ctx, out, answerSource{}, r.req, r.opts, r.u, r.ownerID, etag), doc.Via, doc.AdapterID)
}

// failedTwinAnswer answers for an adapter whose source failed. It returns nil when the page itself can still answer: when
// its address is the source's own, asking again would only repeat the request or read a file nobody vouches for.
func (h *RouteHandler) failedTwinAnswer(r scrapeRun, doc *PreFetchTwinDoc) *scrapeAnswer {
	asksSource := doc.FetchURL == r.u && len(r.opts.headers) == 0
	switch {
	case asksSource && doc.Untrusted:
		httpStatus := http.StatusUnprocessableEntity
		if doc.Result.Status >= http.StatusBadRequest {
			httpStatus = doc.Result.Status
		}
		out := map[string]any{
			"ok": false, "cached": false, "pipelineVersion": scrapePipelineVersion, "url": r.u, "finalUrl": r.u, "status": doc.Result.Status,
			"via": doc.Via, "extractorId": doc.AdapterID, "rendered": false, "contentState": "soft_404",
			"error": "untrusted_redirect", "outcome": "soft_404",
			"contentStateReason": "The site's API redirected to another host or to an error page.",
			"markdown":           "", "metadata": map[string]any{"contentType": doc.Result.ContentType},
		}
		return &scrapeAnswer{body: out, via: doc.Via, status: httpStatus, outcome: "soft_404", problem: "untrusted_redirect", adapterID: doc.AdapterID}
	case asksSource && doc.Result.Status >= http.StatusBadRequest:
		if r.failed != nil {
			r.failed.reply, r.failed.via = &doc.Result, doc.Via
		}
	case !doc.Untrusted:
		if r.failed != nil {
			r.failed.adapterID, r.failed.outcome = doc.AdapterID, string(doc.Result.Outcome)
		}
	}
	return nil
}

func addPaging(out map[string]any, total, returned *int, truncated *bool, next string) {
	if total != nil {
		out["total"] = *total
	}
	if returned != nil {
		out["returned"] = *returned
	}
	if truncated != nil {
		out["truncated"] = *truncated
	}
	if next != "" {
		out["nextCursor"] = next
	}
}

// encodedURLs is EncodeRecordURLs for a value of any type.
func encodedURLs(v any) any {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	var plain any
	_ = json.Unmarshal(raw, &plain)
	return extract.EncodeRecordURLs(plain)
}

// atsCanAnswer reports that the API of a job board has everything the caller asked for.
func (r scrapeRun) atsCanAnswer() bool {
	o := r.opts
	return r.respectRobots && r.interact() == nil && !o.scoped() && o.attributes == nil && o.json == nil && !o.pdf.skip &&
		!o.wants("html", "rawHtml", "rawBase64", "screenshot", "branding")
}

// atsAnswer serves a job board or posting from the API of the system that hosts it, or returns nil to read the page
// itself. A bot challenge on the page's own host and a posting that is gone are final.
func (h *RouteHandler) atsAnswer(ctx context.Context, r scrapeRun) *scrapeAnswer {
	spec := jobs.ResolveATSPreFetchSpec(r.u)
	if spec == nil || !r.atsCanAnswer() {
		return nil
	}
	if lite := spec.LiteFallbackSpec(); lite != nil && r.opts.atsLiteBoard {
		spec = lite
	}
	res, via, ok := h.fetchATS(ctx, r, spec, r.opts.jsonFilter == "")
	if !ok {
		return nil
	}
	if res.Outcome == classify.OutcomeChallenge && sameSiteHost(spec.FetchURL, r.u) {
		body, status := originErrorResponse(r.u, res, decodeReplyBodyString(res), h.now())
		body["via"], body["extractorId"] = via, spec.ID
		return &scrapeAnswer{body: body, via: via, status: status, problem: fmt.Sprint(body["outcome"]), outcome: fmt.Sprint(body["outcome"])}
	}
	if isRobotsBlockedResult(res) {
		if res.BlockedPhase == "robots_page" || sameSiteHost(spec.FetchURL, r.u) {
			body, status := originErrorResponse(r.u, res, "", h.now())
			body["via"], body["extractorId"] = via, spec.ID
			outcome := fmt.Sprint(body["outcome"])
			return &scrapeAnswer{body: body, via: via, status: status, problem: outcome, outcome: outcome}
		}
		return nil
	}
	if mayRetryLiteBoard(res) && !r.opts.atsLiteBoard {
		if lite := spec.LiteFallbackSpec(); lite != nil {
			if short, shortVia, ok := h.fetchATS(ctx, r, lite, false); ok && usableATSReply(lite, short) {
				res, via = short, shortVia
			}
		}
	}
	if usableATSReply(spec, res) {
		return h.atsDocumentAnswer(ctx, r, spec, res, via)
	}
	return goneATSAnswer(r.u, spec, res, via)
}

func (h *RouteHandler) fetchATS(ctx context.Context, r scrapeRun, spec *jobs.ATSPreFetchSpec, formatOnNode bool) (crawl.Result, string, bool) {
	if target, err := url.Parse(spec.FetchURL); err != nil || h.allowURL(target) != nil {
		return crawl.Result{}, "", false
	}
	req := crawl.Request{
		ID: "ats-" + spec.ID, URL: spec.FetchURL, RedirectsTo: spec.ID, RobotsPageURL: r.u, Method: spec.Method, RequestBody: spec.RequestBody, ContentType: spec.ContentType,
		Kind: classify.Kind(spec.Kind), Accept: spec.Accept,
	}
	maxBytes := maxAdapterBytes
	if r.req.forJobs { // a large employer's board with its job descriptions is bigger
		maxBytes = crawl.MaxMaxBytes
	}
	if formatOnNode { // the records of a formatted document can no longer be filtered
		req.SiteDoc = &crawl.SiteDocSpec{PageURL: r.u, Source: "ats"}
	}
	if h.deps.DispatchFetch == nil {
		return crawl.Result{}, "", false
	}
	reply, via, _, err := h.deps.DispatchFetch(ctx, crawl.FetchCall{
		MaxSeconds: 45, Options: crawl.Options{Concurrency: 1, IncludeBody: true, MaxBytes: maxBytes, RespectRobots: crawl.Bool(true)},
		Requests: []crawl.Request{req},
	}, r.req.Target, r.req.Site, r.hdr)
	if err != nil || len(reply.Results) == 0 {
		return crawl.Result{}, via, false
	}
	markChallengeResults(&reply)
	return reply.Results[0], via, true
}

// isRobotsBlockedResult reports whether a twin/ATS fetch failed due to robots.txt or Content-Signal refusal.
func isRobotsBlockedResult(res crawl.Result) bool {
	if res.BlockedPhase == "robots_page" {
		return true
	}
	if res.Outcome == classify.OutcomeOK {
		return false
	}
	if res.BlockedReason == "robots" || res.BlockedReason == "robots_unreachable" || res.BlockedReason == "content_signal" {
		return true
	}
	return strings.Contains(strings.ToLower(string(res.Outcome)+" "+res.Problem), "robots")
}

// mayRetryLiteBoard reports that a board was too large to send whole, so its list without descriptions is worth a try.
// A refusal is not retried.
func mayRetryLiteBoard(res crawl.Result) bool {
	refused := res.WAF != nil || res.Outcome == classify.OutcomeChallenge || res.BlockedReason != "" || hasContentSignalDisallowed(res) ||
		strings.Contains(strings.ToLower(string(res.Outcome)+" "+res.Problem), "robots") || (res.Status >= 400 && res.Status < 500)
	if refused || len(res.SiteDoc) > 0 {
		return false
	}
	return res.Truncated || (res.Outcome == classify.OutcomeError && strings.TrimSpace(decodeReplyBodyString(res)) == "")
}

func usableATSReply(spec *jobs.ATSPreFetchSpec, res crawl.Result) bool {
	trusted, _ := extract.ValidateTwinRedirectFull(spec.ID, spec.FetchURL, res.FinalURL, "")
	body := decodeReplyBodyString(res)
	return trusted && !hasContentSignalDisallowed(res) &&
		(res.Outcome == classify.OutcomeOK || (res.Truncated && res.Status == http.StatusOK)) &&
		(len(res.SiteDoc) > 0 || (utf8.ValidString(body) && strings.TrimSpace(body) != ""))
}

func (h *RouteHandler) atsDocumentAnswer(ctx context.Context, r scrapeRun, spec *jobs.ATSPreFetchSpec, res crawl.Result, via string) *scrapeAnswer {
	body := decodeReplyBodyString(res)
	var board *jobs.ChunkedJSONRecordsResult
	if r.opts.jsonFilter != "" && strings.HasSuffix(spec.ID, "-board") {
		board = jobs.ChunkJSONRecords(jobs.ChunkJSONRecordsParams{
			RawBody: body, ContentType: "application/json", URL: r.u, JSONFilter: r.opts.jsonFilter, HTMLToMD: jobs.DefaultHTMLToMD,
		})
	}
	doc := &jobs.ATSFormattedResult{}
	if len(res.SiteDoc) > 0 {
		if res.SiteDocAdapter != spec.ID || json.Unmarshal(res.SiteDoc, doc) != nil {
			return nil
		}
	} else if formatted := spec.Format(body, r.u, jobs.DefaultHTMLToMD); formatted != nil {
		doc = formatted
	}
	title, md := doc.Title, doc.Markdown
	if board != nil {
		title, md = board.Title, board.Markdown
	}
	if md = extract.SanitizeScrapedMarkdown(md); strings.TrimSpace(md) == "" && board == nil {
		return nil
	}
	meta := map[string]any{
		"title": extract.SanitizeScrapedMeta(title), "wordCount": countWords(md), "alternateMarkdownUrl": spec.FetchURL,
		"contentType": firstNonEmpty(res.ContentType, spec.Accept),
	}
	applyFreshnessMeta(meta, freshnessFromHeaders(res.ETag, res.LastModified, res.ResponseHeaders))
	if doc.Description != "" {
		meta["description"] = extract.SanitizeScrapedMeta(doc.Description)
	}
	if doc.PublishedTime != "" {
		meta["publishedTime"] = doc.PublishedTime
	}
	out := map[string]any{
		"ok": true, "cached": false, "pipelineVersion": scrapePipelineVersion, "url": r.u, "finalUrl": r.u, "status": res.Status, "via": via,
		"sourceUsed": "adapter_twin", "sourceUrl": spec.FetchURL,
		"extractorId": spec.ID, "detected": map[string]any{"generators": []string{}, "adapter": spec.ID}, "rendered": false, "contentState": "active",
		"markdown": md, "text": md, "metadata": meta,
	}
	if doc.Links != nil {
		out["links"] = doc.Links
	}
	if set := res.ArtifactSet; set != nil {
		out["artifactId"], out["artifactSet"] = set.ID, set
	}
	if doc.JobPosting != nil {
		out["jobPosting"] = encodedURLs(doc.JobPosting)
	}
	if board != nil {
		out["chunks"], out["recordCount"], out["totalRecords"] = board.Chunks, board.MatchedRecords, board.TotalRecords
	} else {
		if doc.Jobs != nil {
			out["jobs"] = encodedURLs(doc.Jobs)
		}
		addPaging(out, doc.Total, doc.Returned, doc.Truncated, doc.NextCursor)
	}
	return finishedAnswer(h.finishScrape(ctx, out, answerSource{}, r.req, r.opts, r.u, r.ownerID, ""), via, spec.ID)
}

// goneATSAnswer answers for a posting or board that its own API says does not exist. It returns nil for any other
// failure.
func goneATSAnswer(u string, spec *jobs.ATSPreFetchSpec, res crawl.Result, via string) *scrapeAnswer {
	body := decodeReplyBodyString(res)
	trusted, _ := extract.ValidateTwinRedirectFull(spec.ID, spec.FetchURL, res.FinalURL, "")
	gone := res.Status == http.StatusNotFound || res.Status == http.StatusGone || jobs.IsWorkdayDefinitiveMiss(spec.ID, res.Status, res.ContentType, body)
	if !trusted || !gone || !reHostedATS.MatchString(spec.ID) || res.WAF != nil || res.Outcome == classify.OutcomeChallenge || hasContentSignalDisallowed(res) ||
		classify.ClassifyWAFAndChallengeFull(classify.WAFChallengeInput{Status: res.Status, Headers: res.ResponseHeaders, RawHTML: truncateUTF8(body, maxWAFScanBytes)}) != nil {
		return nil
	}
	status := http.StatusNotFound
	if res.Status == http.StatusGone {
		status = http.StatusGone
	}
	out := map[string]any{
		"ok": false, "url": u, "finalUrl": u, "via": via, "outcome": "not_found", "error": "not_found", "retryable": false, "status": status,
		"extractorId": spec.ID, "problem": fmt.Sprintf("HTTP %d", res.Status),
	}
	if status != res.Status {
		out["upstreamStatus"] = res.Status
	}
	if strings.HasSuffix(spec.ID, "-job") {
		out["contentState"] = "closed_posting"
		out["contentStateReason"] = fmt.Sprintf("ATS posting API returned HTTP %d (closed or unpublished)", res.Status)
	}
	return &scrapeAnswer{body: out, via: via, status: status, problem: "not_found", outcome: "not_found", adapterID: spec.ID}
}

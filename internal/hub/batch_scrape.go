package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"

	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/otel"
)

const (
	maxBatchURLs            = 100
	defaultBatchConcurrency = 4
	maxBatchConcurrency     = 8
)

// HandleBatchScrape serves `POST /v1/batch/scrape`.
func (h *RouteHandler) HandleBatchScrape(w http.ResponseWriter, r *http.Request) {
	p, ok := h.requireScope(w, r, "crawl:fetch")
	if !ok {
		return
	}
	payload, okBody := readV1JSON(w, r)
	if !okBody {
		return
	}
	out, status := h.ExecuteBatchScrape(r.Context(), payload, r.Header, p.EffectiveOwnerID(), h.publicOriginOf(r))
	writeJobStart(w, status, out)
}

func writeJobStart(w http.ResponseWriter, status int, out map[string]any) {
	if status == http.StatusTooManyRequests {
		w.Header().Set("Retry-After", "2")
	}
	writeJSON(w, status, out)
}

func (h *RouteHandler) HandleBatchScrapeByID(w http.ResponseWriter, r *http.Request, id string) {
	h.handleAsyncJobByID(w, r, "batch", "edgefetch.batch_scrape", id)
}

// ExecuteBatchScrape scrapes up to 100 URLs: in the background (202 and a status URL), or with `sync: true` before it
// answers (200 and the pages).
func (h *RouteHandler) ExecuteBatchScrape(ctx context.Context, payload map[string]any, hdr http.Header, ownerID, origin string) (out map[string]any, status int) {
	ctx, span, _ := otel.StartChildSpan(ctx, h.deps.OtelExporter, "edgefetch.batch_scrape", 1, nil)
	defer func() { finishJobReply(span, out, status) }()

	urls, invalid, problem := h.batchURLs(payload)
	if problem != nil {
		return problem, http.StatusBadRequest
	}
	respectRobots := !(payload["respectRobots"] == false || payload["robots"] == false)
	if !respectRobots {
		if refusal := h.refuseRobotsBypass(ctx, urls); refusal != nil {
			return refusal, http.StatusBadRequest
		}
	}
	item, err := batchItemRequest(payload)
	if err != nil {
		return map[string]any{"ok": false, "error": "bad_request", "message": "A scrape option has the wrong type."}, http.StatusBadRequest
	}
	item.RespectRobots, item.Robots = crawl.Bool(respectRobots), nil

	rec := AsyncJobRecord{Kind: "batch", ID: "bch_" + randomHex(12), OwnerID: ownerID, Status: jobScraping, Total: len(urls), Failed: len(invalid), Errors: invalid}
	wait := payload["sync"] == true
	concurrency := intField(payload["maxConcurrency"], defaultBatchConcurrency, 1, maxBatchConcurrency)
	hdr = hdr.Clone()
	job, refusal, st := h.runJob(ctx, rec, wait, func(ctx context.Context, job *liveJob) {
		h.scrapeBatch(ctx, job, urls, item, concurrency, hdr, ownerID)
	})
	if refusal != nil {
		return refusal, st
	}
	if wait {
		rec = job.snapshot()
	}
	out = map[string]any{
		"ok": true, "id": rec.ID, "status": rec.Status, "total": rec.Total, "completed": rec.Completed,
		"failed": rec.Failed, "retryable": 0, "url": origin + "/v1/batch/scrape/" + rec.ID,
	}
	if !wait {
		return out, http.StatusAccepted
	}
	out["data"], out["errors"] = nonNilMaps(rec.Data), nonNilMaps(rec.Errors)
	addJobTrace(span, out, rec.Trace)
	return out, http.StatusOK
}

func (h *RouteHandler) scrapeBatch(ctx context.Context, job *liveJob, urls []string, item ScrapeRequest, concurrency int, hdr http.Header, ownerID string) {
	for start := 0; start < len(urls); start += concurrency {
		if ctx.Err() != nil || !job.update(nil) {
			return
		}
		chunk := urls[start:min(start+concurrency, len(urls))]
		pages := make([]map[string]any, len(chunk))
		codes := make([]int, len(chunk))
		var wg sync.WaitGroup
		for i, u := range chunk {
			wg.Go(func() {
				req := item
				req.URL = u
				pages[i], _, codes[i] = h.ExecuteScrape(ctx, req, hdr, ownerID)
				delete(pages[i], "_etag")
			})
		}
		wg.Wait()
		if ctx.Err() != nil {
			return
		}
		job.update(func(rec *AsyncJobRecord) {
			for i, page := range pages {
				appendTrace(rec, page)
				if okVal, _ := page["ok"].(bool); codes[i] == http.StatusOK && okVal {
					rec.Completed++
					rec.Data = append(rec.Data, page)
					continue
				}
				rec.Failed++
				rec.Errors = append(rec.Errors, map[string]any{"url": chunk[i], "status": codes[i], "error": scrapeProblem(page, codes[i])})
			}
		})
	}
}

func scrapeProblem(page map[string]any, status int) string {
	return firstNonEmpty(strField(page["problem"]), strField(page["message"]), strField(page["error"]), fmt.Sprintf("HTTP %d", status))
}

// batchURLs returns the URLs to scrape, and the refused ones when the caller set ignoreInvalidURLs.
func (h *RouteHandler) batchURLs(payload map[string]any) (urls []string, invalid []map[string]any, problem map[string]any) {
	if payloadHasCallerCookies(payload) {
		return nil, nil, sessionCookiesRefused()
	}
	raw := stringSliceField(payload["urls"])
	if len(raw) == 0 {
		return nil, nil, map[string]any{"ok": false, "error": "missing_urls", "message": "urls must be a non-empty array of public https:// URLs"}
	}
	if len(raw) > maxBatchURLs {
		return nil, nil, map[string]any{"ok": false, "error": "too_many_urls", "message": "maximum 100 URLs per batch/scrape job"}
	}
	for _, u := range raw {
		pu, err := url.Parse(strings.TrimSpace(u))
		if err == nil && pu.Host != "" && h.allowURL(pu) == nil {
			urls = append(urls, pu.String())
			continue
		}
		msg := "not a public https:// URL"
		if payload["ignoreInvalidURLs"] != true {
			return nil, nil, map[string]any{"ok": false, "error": "invalid_url", "message": msg}
		}
		invalid = append(invalid, map[string]any{"url": u, "error": msg})
	}
	return urls, invalid, nil
}

// batchItemRequest reads the scrape options that apply to every URL of the batch.
func batchItemRequest(payload map[string]any) (ScrapeRequest, error) {
	var req ScrapeRequest
	raw, err := json.Marshal(payload)
	if err == nil {
		err = json.Unmarshal(raw, &req)
	}
	req.skipRouteSpan = true
	return req, err
}

// refuseRobotsBypass returns the 400 body when robots.txt may not be ignored for one of the URLs.
func (h *RouteHandler) refuseRobotsBypass(ctx context.Context, urls []string) map[string]any {
	allowlist := h.effectiveRobotsBypassHosts(ctx)
	for i, u := range urls {
		if IsRobotBypassedHost(u, allowlist) {
			continue
		}
		host := hostOfURL(u)
		kind := "host"
		if host != "" && extract.ResolveAdapterPolicyForURL("https://"+host+"/").StrictRobots {
			kind = "strict-robots host"
		}
		return map[string]any{
			"ok": false, "error": "robots_required", "via": "hub",
			"message": fmt.Sprintf("request %d: disabling robots.txt is not permitted for %s %q", i, kind, host),
		}
	}
	return nil
}

func sessionCookiesRefused() map[string]any {
	return map[string]any{
		"ok": false, "error": "session_cookies_not_supported",
		"message":    "Caller session cookies (payload.cookies / Cookie header) are never accepted or replayed by EdgeFetch.",
		"visibility": "private",
	}
}

func nonNilMaps(in []map[string]any) []map[string]any {
	if in == nil {
		return []map[string]any{}
	}
	return in
}

func addJobTrace(span *otel.ActiveSpan, out map[string]any, steps []crawl.TraceStep) {
	if len(steps) == 0 {
		return
	}
	out["trace"] = steps
	if host := crawl.RobotsBypassHostFromTrace(steps); host != "" {
		span.SetAttribute("edgefetch.robots.bypassed", true)
		span.SetAttribute("edgefetch.robots.bypass_host", host)
	}
}

// finishJobReply adds the adapter pack's sequence number to a start reply and ends its span.
func finishJobReply(span *otel.ActiveSpan, out map[string]any, status int) {
	packSeq := extract.ActiveAdapterPackSeq()
	if out != nil {
		out["packSeq"] = packSeq
		if packSeq > 0 {
			steps, _ := out["trace"].([]crawl.TraceStep)
			out["trace"] = deduplicateAdapterPackTraceSteps(crawl.AppendAdapterPackTraceStep(steps, packSeq))
		}
	}
	span.SetAttribute("edgefetch.pack_seq", int64(packSeq))
	span.End(status < 400, "")
}

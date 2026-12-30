package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"

	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/crawljob"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/otel"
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
	if r.Method == http.MethodDelete {
		_, span, _ := otel.StartChildSpan(r.Context(), h.deps.OtelExporter, "edgefetch.batch_scrape", 1, nil)
		defer span.End(true, "")
		p, ok := h.requireScope(w, r, "crawl:fetch")
		if !ok {
			return
		}
		ownerID := p.EffectiveOwnerID()
		vis, curStatus := "", ""
		if rec, found := h.getJob(r.Context(), "batch", id, ownerID); found {
			vis, curStatus = rec.Visibility, rec.Status
		}
		okCancel := h.cancelJob(r.Context(), "batch", id, ownerID)
		reply := crawljob.FormatBatchReply(crawljob.BatchReplyInput{
			Action:     "cancel",
			Found:      okCancel,
			ID:         id,
			Visibility: vis,
			Status:     curStatus,
		})
		if !okCancel {
			reply.Body["error"] = "batch_not_found"
		} else if reply.NextJobStatus != "" {
			reply.Body["status"] = reply.NextJobStatus
		}
		if reply.IsPrivate {
			w.Header().Set("Cache-Control", "private, no-store")
		}
		writeJSON(w, reply.HTTPStatus, reply.Body)
		return
	}
	h.handleAsyncJobByID(w, r, "batch", "edgefetch.batch_scrape", id)
}

// ExecuteBatchScrape scrapes up to 100 URLs: in the background (202 and a status URL), or with `sync: true` before it
// answers (200 and the pages).
func (h *RouteHandler) ExecuteBatchScrape(ctx context.Context, payload map[string]any, hdr http.Header, ownerID, origin string) (out map[string]any, status int) {
	ctx, span, _ := otel.StartChildSpan(ctx, h.deps.OtelExporter, "edgefetch.batch_scrape", 1, nil)
	defer func() { finishJobReply(span, status) }()

	batch, refusal := crawljob.ReadBatch(payload, ownerID, h.callerAddress)
	if refusal != nil {
		return refusal.Body(), refusal.Status
	}
	respectRobots := !(payload["respectRobots"] == false || payload["robots"] == false)
	if !respectRobots {
		if refusal := h.refuseRobotsBypass(ctx, batch.URLs); refusal != nil {
			return refusal, http.StatusBadRequest
		}
	}
	item, err := batchItemRequest(batch.Item)
	if err != nil {
		return map[string]any{"ok": false, "error": "bad_request", "message": "A scrape option has the wrong type."}, http.StatusBadRequest
	}
	item.RespectRobots, item.Robots = crawl.Bool(respectRobots), nil

	if batch.Private {
		item.Visibility = "private"
	}

	invalidURLs := make([]string, 0, len(batch.Invalid))
	for _, entry := range batch.Invalid {
		if u := strField(entry["url"]); u != "" {
			invalidURLs = append(invalidURLs, u)
		}
	}

	vis := "public"
	if batch.Private {
		vis = "private"
	}
	rec := AsyncJobRecord{Kind: "batch", ID: "bch_" + randomHex(12), OwnerID: ownerID, Visibility: vis, Status: jobScraping, Total: len(batch.URLs), Failed: len(batch.Invalid), Errors: batch.Invalid}
	wait := payload["sync"] == true
	hdr = hdr.Clone()
	job, refused, st := h.runJob(ctx, rec, wait, func(ctx context.Context, job *liveJob) {
		h.scrapeBatch(ctx, job, batch.URLs, item, batch.Concurrency, hdr, ownerID)
	})
	if refused != nil {
		return refused, st
	}
	if wait {
		rec = job.snapshot()
	}
	out = map[string]any{
		"ok": true, "id": rec.ID, "status": rec.Status, "total": rec.Total, "completed": rec.Completed,
		"failed": rec.Failed, "retryable": 0, "url": origin + "/v1/batch/scrape/" + rec.ID,
	}
	if len(invalidURLs) > 0 {
		out["invalidURLs"] = invalidURLs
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
				stripInternalFields(pages[i])
			})
		}
		wg.Wait()
		if ctx.Err() != nil {
			return
		}
		job.update(func(rec *AsyncJobRecord) {
			for i, page := range pages {
				appendTrace(rec, page)
				problem := crawljob.Problem(codes[i], page)
				if problem == "" {
					rec.Completed++
					rec.Data = append(rec.Data, page)
					continue
				}
				rec.Failed++
				rec.Errors = append(rec.Errors, map[string]any{"url": chunk[i], "status": codes[i], "error": problem})
			}
		})
	}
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

func finishJobReply(span *otel.ActiveSpan, status int) {
	span.End(status < 400, "")
}

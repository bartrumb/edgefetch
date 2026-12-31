package hub

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/crawljob"
	"github.com/bartrumb/edgefetch/v2/internal/otel"
	"github.com/bartrumb/edgefetch/v2/internal/pathpattern"
	"github.com/bartrumb/edgefetch/v2/internal/publichost"
)

const (
	// Crawls up to this size answer the MCP tool with their pages, if they finish within smallCrawlWait.
	smallCrawlPages = crawljob.SmallCrawlSyncLimit
	smallCrawlWait  = crawljob.SmallCrawlSyncWaitMs * time.Millisecond
)

type crawlOptions struct {
	crawljob.Options
	root             *url.URL
	include, exclude pathpattern.Set
}

// HandleCrawl serves `POST /v1/crawl`.
func (h *RouteHandler) HandleCrawl(w http.ResponseWriter, r *http.Request) {
	p, ok := h.requireScope(w, r, "crawl:fetch")
	if !ok {
		return
	}
	payload, okBody := readV1JSON(w, r)
	if !okBody {
		return
	}
	out, status := h.ExecuteCrawl(r.Context(), payload, r.Header, p.EffectiveOwnerID(), h.publicOriginOf(r))
	writeJobStart(w, status, out)
}

func (h *RouteHandler) HandleCrawlByID(w http.ResponseWriter, r *http.Request, id string) {
	h.handleAsyncJobByID(w, r, "crawl", "edgefetch.crawl", id)
}

// ExecuteCrawl crawls a site breadth first: in the background (202 and a status URL), or with `sync: true` before it
// answers.
func (h *RouteHandler) ExecuteCrawl(ctx context.Context, payload map[string]any, hdr http.Header, ownerID, origin string) (out map[string]any, status int) {
	ctx, span, _ := otel.StartChildSpan(ctx, h.deps.OtelExporter, "edgefetch.crawl", 1, map[string]any{"url.full": strings.TrimSpace(strField(payload["url"]))})
	defer func() { finishJobReply(span, status) }()

	if c, _ := relayCallerOf(ctx); c.CrawlStep != nil {
		return h.runCrawlStep(ctx, *c.CrawlStep, payload, hdr, ownerID)
	}
	wait := payload["sync"] == true
	job, refusal, st := h.startCrawl(ctx, payload, hdr, ownerID, wait)
	if refusal != nil {
		return refusal, st
	}
	rec := job.snapshot()
	out = map[string]any{"ok": true, "id": rec.ID, "crawlId": rec.ID, "status": jobQueued, "collectionId": rec.CollectionID, "url": origin + "/v1/crawl/" + rec.ID}
	if !wait {
		return out, http.StatusAccepted
	}
	out["status"], out["total"], out["completed"], out["failed"] = rec.Status, rec.Total, rec.Completed, rec.Failed
	out["data"], out["errors"] = nonNilMaps(rec.Data), nonNilMaps(rec.Errors)
	addJobTrace(span, out, rec.Trace)
	if rec.Status == jobFailed && rec.Completed == 0 {
		out["ok"], out["error"] = false, "crawl_failed"
		return out, crawlSyncErrorStatus(rec)
	}
	return out, http.StatusOK
}

func crawlSyncErrorStatus(rec AsyncJobRecord) int {
	for _, entry := range rec.Errors {
		if st, ok := entry["status"].(int); ok && st == http.StatusServiceUnavailable {
			return http.StatusServiceUnavailable
		}
		if errText := strings.ToLower(strField(entry["error"])); strings.Contains(errText, "no_agent") {
			return http.StatusServiceUnavailable
		}
	}
	return http.StatusBadGateway
}

// crawlForMCP starts a crawl for the MCP tool. Small crawls answer with their pages unless `async` is set.
func (h *RouteHandler) crawlForMCP(ctx context.Context, args map[string]any, hdr http.Header, ownerID string) (map[string]any, int) {
	job, refusal, st := h.startCrawl(ctx, args, hdr, ownerID, false)
	if refusal != nil {
		return refusal, st
	}
	if args["async"] != true && intField(args["limit"], crawljob.DefaultPages, 1, crawljob.MaxPages) <= smallCrawlPages {
		select {
		case <-job.done:
			snap := job.snapshot()
			reply := asyncJobReply(snap, 0, 0)
			if snap.Status == jobFailed && snap.Completed == 0 {
				reply["ok"], reply["error"] = false, "crawl_failed"
				return reply, crawlSyncErrorStatus(snap)
			}
			return reply, http.StatusOK
		case <-time.After(smallCrawlWait):
		case <-ctx.Done():
		}
	}
	rec := job.snapshot()
	return map[string]any{
		"ok": true, "crawlId": rec.ID, "status": jobQueued, "collectionId": rec.CollectionID,
		"pollHint": "Call crawl with { crawlId } to poll progress",
	}, http.StatusAccepted
}

func (h *RouteHandler) startCrawl(ctx context.Context, payload map[string]any, hdr http.Header, ownerID string, wait bool) (*liveJob, map[string]any, int) {
	id := "crw_" + randomHex(12)
	if name := strings.TrimSpace(strField(payload["collectionId"])); name != "" {
		if refusal := checkCollectionName(name, ownerID); refusal != nil {
			return nil, refusal.Body(), refusal.Status
		}
	}
	opts, problem, st := h.readCrawlOptions(ctx, payload, ownerID, id)
	if problem != nil {
		return nil, problem, st
	}
	hdr = hdr.Clone()
	md := opts.MaxDepth
	rec := AsyncJobRecord{Kind: "crawl", ID: id, OwnerID: ownerID, Status: jobRunning, Total: 1, CollectionID: opts.CollectionID, RootURL: opts.root.String(), Visibility: opts.Visibility, Limit: opts.Limit, MaxDepth: &md}
	return h.runJob(ctx, rec, wait, func(ctx context.Context, job *liveJob) {
		h.crawlSite(ctx, job, opts, hdr, ownerID)
	})
}

func (h *RouteHandler) readCrawlOptions(ctx context.Context, payload map[string]any, ownerID, id string) (crawlOptions, map[string]any, int) {
	root, opts, refusal := crawljob.ReadOptions(payload, ownerID, id, h.callerAddress)
	if refusal != nil {
		body := refusal.Body()
		if rawU := strings.TrimSpace(strField(payload["url"])); rawU != "" && refusal.Code == "invalid_url" {
			if reason, msg := validateTargetURL(rawU, h.allowURL); reason == publichost.NotPublic {
				body = targetURLRefusalBody(rawU, reason, refusal.Code, firstNonEmpty(refusal.Message, msg))
			}
		}
		return crawlOptions{}, body, firstPositiveStatus(refusal.Status, http.StatusBadRequest)
	}
	if opts.IgnoresRobots() {
		if refusal := h.refuseRobotsBypass(ctx, []string{root.String()}); refusal != nil {
			return crawlOptions{}, refusal, http.StatusBadRequest
		}
	}
	return crawlOptions{opts, root, pathpattern.Compile(opts.IncludePaths), pathpattern.Compile(opts.ExcludePaths)}, nil, http.StatusOK
}

// callerAddress reads an address of a crawl, a batch or a webhook.
func (h *RouteHandler) callerAddress(raw any) (*url.URL, string) {
	given := strings.TrimSpace(strField(raw))
	if reason, message := validateTargetURL(given, h.allowURL); reason != "" {
		return nil, message
	}
	u, ok := jsParseURL(given, "")
	if !ok || u.Scheme != "https" || u.Port() != "" || u.User != nil {
		return nil, "only public https:// URLs on port 443 without credentials are permitted"
	}
	return u, ""
}

func (h *RouteHandler) crawlSite(ctx context.Context, job *liveJob, o crawlOptions, hdr http.Header, ownerID string) {
	id := job.snapshot().ID
	h.sendCrawlWebhook(ctx, o.Webhook, crawljob.Started, id, map[string]any{"rootUrl": o.root.String(), "limit": o.Limit, "maxDepth": o.MaxDepth})
	goOn := h.newCrawlRun(ctx, job, o, hdr).read(ctx, func() bool { return true }, func(pageURL string, page map[string]any, code int) {
		h.keepCrawledPage(ctx, o, pageURL, page, id, ownerID, code)
	}, ownerID)
	if !goOn || !job.update(nil) {
		return
	}
	cut := ctx.Err() != nil
	ctx = context.WithoutCancel(ctx)
	rec := job.snapshot()
	problem := ""
	if crawljob.EndStatus(rec.Completed) == jobFailed {
		if cut {
			problem = "The crawl was stopped."
		} else if rec.Failed > 0 {
			problem = "All crawl targets failed."
		}
	}
	counts := crawljob.Counts{Discovered: rec.Total, Fetched: rec.Completed, Failed: rec.Failed}
	event, data := crawljob.EndEvent(o.root.String(), o.CollectionID, ownerID, counts, problem)
	h.sendCrawlWebhook(ctx, o.Webhook, event, id, data)
}

// crawlSeeds lists the site's pages from its sitemap and llms.txt.
func (h *RouteHandler) crawlSeeds(ctx context.Context, job *liveJob, o crawlOptions, hdr http.Header) []string {
	payload := map[string]any{
		"url": o.root.String(), "limit": min(o.Limit*2, 250), "includeSubdomains": o.AllowSubdomains,
		"ignoreQueryParameters": o.IgnoreQueryParameters, "deduplicateSimilarURLs": o.DeduplicateSimilarURLs,
		"respectRobots": !o.IgnoresRobots(), "target": o.Target, "site": o.Site,
	}
	if o.Sitemap == "only" {
		payload["sitemap"] = "only"
	}
	out, _, _ := h.executeMap(ctx, payload, hdr)
	job.update(func(rec *AsyncJobRecord) { appendTrace(rec, out) })
	var seeds []string
	for _, raw := range stringSliceField(out["links"]) {
		if u := h.crawlLink(o, o.root.String(), raw); u != "" {
			seeds = append(seeds, u)
		}
	}
	sortUnderRoot(seeds, o)
	return seeds
}

// crawlLink returns the address to crawl for a link found on a page, or "" when the crawl's rules leave it out.
func (h *RouteHandler) crawlLink(o crawlOptions, pageURL, raw string) string {
	u, ok := jsParseURL(raw, pageURL)
	if !ok || u.Scheme != "https" || u.Port() != "" || u.User != nil || h.allowURL(u) != nil {
		return ""
	}
	if matchesHostScope(jsHostname(u), jsHostname(o.root), o.AllowSubdomains) {
		prefix := strings.TrimRight(jsPathname(o.root), "/")
		if path := jsPathname(u); !o.CrawlEntireDomain && prefix != "" && path != prefix && !strings.HasPrefix(path, prefix+"/") {
			return ""
		}
	} else if !o.AllowExternalLinks {
		return ""
	}
	if !pathAllowed(u, o.include, o.exclude, o.RegexOnFullURL) {
		return ""
	}
	jsClearHash(u)
	if o.IgnoreQueryParameters {
		u.RawQuery, u.ForceQuery = "", false
	} else {
		stripTrackingParams(u)
	}
	return u.String()
}

// crawlKey is the same for addresses that differ only in a slash at the end of the path. Only the key loses the slash:
// many servers redirect the address without it, and some do not know it.
func crawlKey(o crawlOptions, pageURL string) string {
	u, err := url.Parse(pageURL)
	if err != nil || !o.DeduplicateSimilarURLs {
		return pageURL
	}
	u.Path, u.RawPath = strings.TrimRight(u.Path, "/"), strings.TrimRight(u.RawPath, "/")
	return u.String()
}

// sortUnderRoot puts pages below the start page's path first, so that a crawl of /docs reads the docs before the rest.
func sortUnderRoot(urls []string, o crawlOptions) {
	prefix := strings.TrimRight(jsPathname(o.root), "/") + "/"
	if prefix == "/" || !o.include.Empty() {
		return
	}
	outside := func(raw string) int {
		if u, ok := jsParseURL(raw, ""); ok && strings.HasPrefix(jsPathname(u), prefix) {
			return 0
		}
		return 1
	}
	slices.SortStableFunc(urls, func(a, b string) int { return outside(a) - outside(b) })
}

func (h *RouteHandler) keepCrawledPage(ctx context.Context, o crawlOptions, pageURL string, page map[string]any, id, ownerID string, code int) {
	title, markdown := scrapeTitle(page), strField(page["markdown"])
	if o.CollectionID != "" {
		h.ingestCollectionDoc(ctx, CollectionDocInput{
			CollectionID: o.CollectionID, OwnerID: ownerID, Visibility: o.Visibility, DocumentID: "crawl:" + sha256HexStr(pageURL)[:24], PageID: sha256HexStr(pageURL)[:24],
			URL: pageURL, Title: firstNonEmpty(title, pageURL), Markdown: markdown, ContentState: strField(page["contentState"]), FetchedAtMs: time.Now().UnixMilli(),
		})
	}
	h.sendCrawlWebhook(ctx, o.Webhook, crawljob.Page, id, map[string]any{"url": pageURL, "status": code, "title": title, "markdownPreview": jsSliceUTF16(markdown, 2000)})
}

// sendCrawlWebhook posts one event, signed as `X-EdgeFetch-Signature: sha256=HMAC(secret, timestamp + "." + body)`.
// Delivery is best effort and never follows redirects or reaches a private address.
func (h *RouteHandler) sendCrawlWebhook(ctx context.Context, hook *crawljob.Webhook, event, id string, data map[string]any) {
	if hook == nil {
		return
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return
	}
	delivery := crawljob.Deliver(*hook, event, id, raw, time.Now().Unix())
	if delivery == nil {
		return
	}
	// Sign only when the caller supplied a per-webhook secret; never sign caller-directed URLs with a hub-wide key.
	secret := strings.TrimSpace(hook.Secret)
	ctx, span, _ := otel.StartChildSpan(ctx, h.deps.OtelExporter, "edgefetch.webhook", 3, map[string]any{
		"webhook.event": event, "crawl.id": id, "url.full": hook.URL, "webhook.signed": secret != "",
	})
	delivered := false
	defer func() {
		span.SetAttribute("webhook.delivered", delivered)
		span.End(delivered, "")
	}()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, hook.URL, strings.NewReader(delivery.Body))
	if err != nil {
		return
	}
	for name, value := range delivery.Headers {
		req.Header.Set(name, value)
	}
	if secret != "" {
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write([]byte(delivery.Signed))
		req.Header.Set(crawljob.SignatureHeader, "sha256="+hex.EncodeToString(mac.Sum(nil)))
	}
	res, err := h.pubCli.Do(req)
	if err != nil {
		return
	}
	_ = res.Body.Close()
	delivered = res.StatusCode >= 200 && res.StatusCode < 300
	span.SetAttribute("http.response.status_code", res.StatusCode)
}

// asyncJobReply is the status body of a job, with one page of its results. A limit of 0 returns the first 25 (crawl)
// or all of them (batch).
func asyncJobReply(rec AsyncJobRecord, offset, limit int) map[string]any {
	out := map[string]any{
		"ok": true, "id": rec.ID, "status": rec.Status, "total": rec.Total, "completed": rec.Completed, "failed": rec.Failed,
		"createdAt": rec.CreatedAtMs, "updatedAt": rec.UpdatedAtMs, "data": nonNilMaps(rec.Data), "errors": nonNilMaps(rec.Errors),
	}
	if len(rec.Trace) > 0 {
		out["trace"] = rec.Trace
	}
	if rec.Kind != "crawl" {
		out["retryable"] = 0
		return out
	}
	offset, limit = crawljob.PageRange(offset, limit)
	record := crawljob.Record{
		ID: rec.ID, UserID: rec.OwnerID, RootURL: rec.RootURL, Status: rec.Status, CollectionID: rec.CollectionID,
		Private:   rec.Visibility == "private",
		Limit:     rec.Limit,
		MaxDepth:  rec.MaxDepth,
		Counts:    crawljob.Counts{Discovered: rec.Total, Fetched: rec.Completed, Failed: rec.Failed},
		CreatedAt: rec.CreatedAtMs, UpdatedAt: rec.UpdatedAtMs,
	}
	if !jobIsActive(rec.Status) {
		record.FinishedAt = &rec.UpdatedAtMs
	}
	maps.Copy(out, crawljob.StatusReply(record, offset, limit, len(rec.Data)))
	out["crawlId"] = rec.ID
	out["data"] = nonNilMaps(rec.Data[min(offset, len(rec.Data)):min(offset+limit, len(rec.Data))])
	return out
}

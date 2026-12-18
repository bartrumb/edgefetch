package hub

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/otel"
)

const (
	maxCrawlPages     = 200
	defaultCrawlPages = 25
	maxCrawlDepth     = 8
	// Crawls up to this size answer the MCP tool with their pages, if they finish within smallCrawlWait.
	smallCrawlPages = 5
	smallCrawlWait  = 25 * time.Second
)

type crawlOptions struct {
	root                   *url.URL
	limit, maxDepth        int
	respectRobots          bool
	allowSubdomains        bool
	allowExternalLinks     bool
	crawlEntireDomain      bool
	regexOnFullURL         bool
	ignoreQueryParameters  bool
	deduplicateSimilarURLs bool
	sitemap                string
	delay                  time.Duration
	includePaths           []string
	excludePaths           []string
	renderMode             string
	target, site           string
	collectionID           string
	visibility             string
	webhook                *crawlWebhook
}

type crawlWebhook struct {
	url, secret string
	events      []string
	metadata    map[string]any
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
	ctx, span, _ := otel.StartChildSpan(ctx, h.deps.OtelExporter, "edgefetch.crawl", 1, map[string]any{"url.full": otel.SanitizeURL(strings.TrimSpace(strField(payload["url"])))})
	defer func() { finishJobReply(span, out, status) }()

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
	return out, http.StatusOK
}

// crawlForMCP starts a crawl for the MCP tool. Small crawls answer with their pages unless `async` is set.
func (h *RouteHandler) crawlForMCP(ctx context.Context, args map[string]any, hdr http.Header, ownerID string) (map[string]any, int) {
	job, refusal, st := h.startCrawl(ctx, args, hdr, ownerID, false)
	if refusal != nil {
		return refusal, st
	}
	if args["async"] != true && intField(args["limit"], defaultCrawlPages, 1, maxCrawlPages) <= smallCrawlPages {
		select {
		case <-job.done:
			return asyncJobReply(job.snapshot(), 0, 0), http.StatusOK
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
	opts, problem := h.readCrawlOptions(ctx, payload)
	if problem != nil {
		return nil, problem, http.StatusBadRequest
	}
	id := "crw_" + randomHex(12)
	if opts.collectionID == "" {
		opts.collectionID = id
	}
	hdr = hdr.Clone()
	rec := AsyncJobRecord{Kind: "crawl", ID: id, OwnerID: ownerID, Status: jobRunning, Total: 1, CollectionID: opts.collectionID, RootURL: opts.root.String()}
	return h.runJob(ctx, rec, wait, func(ctx context.Context, job *liveJob) {
		h.crawlSite(ctx, job, opts, hdr, ownerID)
	})
}

func (h *RouteHandler) readCrawlOptions(ctx context.Context, payload map[string]any) (crawlOptions, map[string]any) {
	var o crawlOptions
	if payloadHasCallerCookies(payload) {
		return o, sessionCookiesRefused()
	}
	root, badURL := h.mapValidateRootURL(payload["url"])
	if root == nil {
		return o, map[string]any{"ok": false, "error": "invalid_url", "message": badURL}
	}
	o.root = root
	o.respectRobots = !(payload["respectRobots"] == false || payload["robots"] == false)
	if !o.respectRobots {
		if refusal := h.refuseRobotsBypass(ctx, []string{root.String()}); refusal != nil {
			return o, refusal
		}
	}
	var msg string
	var ok bool
	if o.includePaths, msg, ok = validateCrawlPathPatterns(payload["includePaths"], "includePaths"); ok {
		o.excludePaths, msg, ok = validateCrawlPathPatterns(payload["excludePaths"], "excludePaths")
	}
	if !ok {
		return o, map[string]any{"ok": false, "error": "invalid_pattern", "message": msg}
	}
	if raw, isMap := payload["webhook"].(map[string]any); isMap {
		target, bad := h.mapValidateRootURL(raw["url"])
		if target == nil {
			return o, map[string]any{"ok": false, "error": "invalid_webhook_url", "message": bad}
		}
		o.webhook = &crawlWebhook{url: target.String(), secret: firstNonEmpty(strings.TrimSpace(strField(raw["secret"])), strings.TrimSpace(h.getenv("WEBHOOK_SECRET")))}
		o.webhook.metadata, _ = raw["metadata"].(map[string]any)
		for _, ev := range stringSliceField(raw["events"]) {
			o.webhook.events = append(o.webhook.events, "crawl."+strings.TrimPrefix(ev, "crawl."))
		}
	}
	depth := payload["maxDepth"]
	if depth == nil {
		depth = payload["maxDiscoveryDepth"]
	}
	o.limit = intField(payload["limit"], defaultCrawlPages, 1, maxCrawlPages)
	o.maxDepth = intField(depth, 2, 0, maxCrawlDepth)
	o.allowSubdomains = truthy(payload["allowSubdomains"])
	o.allowExternalLinks = truthy(payload["allowExternalLinks"])
	o.crawlEntireDomain = payload["crawlEntireDomain"] != false
	o.regexOnFullURL = truthy(payload["regexOnFullURL"])
	o.ignoreQueryParameters = truthy(payload["ignoreQueryParameters"])
	o.deduplicateSimilarURLs = payload["deduplicateSimilarURLs"] != false
	o.sitemap = strings.ToLower(strings.TrimSpace(strField(payload["sitemap"])))
	if o.sitemap != "only" && (o.sitemap == "skip" || payload["ignoreSitemap"] == true) {
		o.sitemap = "skip"
	}
	if secs, isNum := payload["delay"].(float64); isNum && secs > 0 {
		o.delay = min(30*time.Second, time.Duration(secs*float64(time.Second)))
	}
	if mode := strField(payload["renderMode"]); mode == "auto" || mode == "always" || mode == "off" {
		o.renderMode = mode
	}
	if strField(payload["target"]) == "agent" {
		o.target = "agent"
	}
	o.site = strings.TrimSpace(strField(payload["site"]))
	o.collectionID = strings.TrimSpace(strField(payload["collectionId"]))
	o.visibility = "public"
	if payload["visibility"] == "private" {
		o.visibility = "private"
	}
	return o, nil
}

type crawlStep struct {
	url   string
	depth int
}

func (h *RouteHandler) crawlSite(ctx context.Context, job *liveJob, o crawlOptions, hdr http.Header, ownerID string) {
	id := job.snapshot().ID
	h.sendCrawlWebhook(ctx, o.webhook, "crawl.started", id, map[string]any{"rootUrl": o.root.String(), "limit": o.limit, "maxDepth": o.maxDepth})
	seen := map[string]bool{}
	var queue []crawlStep
	add := func(u string, depth int) {
		if !seen[u] {
			seen[u] = true
			queue = append(queue, crawlStep{u, depth})
		}
	}
	if o.sitemap != "only" {
		add(o.root.String(), 0)
	}
	if o.sitemap != "skip" && o.limit > 1 {
		for _, u := range h.crawlSeeds(ctx, job, o, hdr) {
			add(u, 0)
		}
	}
	bypassHosts := h.effectiveRobotsBypassHosts(ctx)
	read := 0
	for len(queue) > 0 && read < o.limit && ctx.Err() == nil {
		step := queue[0]
		queue = queue[1:]
		if read > 0 && o.delay > 0 {
			select {
			case <-ctx.Done():
				continue
			case <-time.After(o.delay):
			}
		}
		read++
		// The exemption covers the hosts the owner listed, not every site this crawl links to.
		respectRobots := o.respectRobots || !IsRobotBypassedHost(step.url, bypassHosts)
		page, _, code := h.ExecuteScrape(ctx, ScrapeRequest{
			URL: step.url, Formats: []any{"markdown", "links"}, RenderMode: o.renderMode, Target: o.target, Site: o.site,
			Visibility: o.visibility, RespectRobots: crawl.Bool(respectRobots), skipRouteSpan: true,
		}, hdr, ownerID)
		if ctx.Err() != nil {
			break
		}
		delete(page, "_etag")
		okVal, _ := page["ok"].(bool)
		readable := code == http.StatusOK && okVal
		if readable && step.depth < o.maxDepth && o.sitemap != "only" {
			links := make([]string, 0, 16)
			for _, raw := range stringSliceField(page["links"]) {
				if u := h.crawlLink(o, step.url, raw); u != "" {
					links = append(links, u)
				}
			}
			sortUnderRoot(links, o)
			for _, u := range links {
				if len(seen) < o.limit*3 {
					add(u, step.depth+1)
				}
			}
		}
		goOn := job.update(func(rec *AsyncJobRecord) {
			rec.Total = len(seen)
			appendTrace(rec, page)
			if readable {
				rec.Completed++
				rec.Data = append(rec.Data, page)
			} else {
				rec.Failed++
				rec.Errors = append(rec.Errors, map[string]any{"url": step.url, "status": code, "error": scrapeProblem(page, code)})
			}
		})
		if !goOn {
			return
		}
		if readable {
			h.keepCrawledPage(ctx, o, step.url, page, id, ownerID, code)
		}
	}
	if !job.update(nil) {
		return
	}
	if ctx.Err() != nil {
		h.sendCrawlWebhook(context.WithoutCancel(ctx), o.webhook, "crawl.failed", id, map[string]any{"rootUrl": o.root.String(), "error": "The crawl was stopped."})
		return
	}
	rec := job.snapshot()
	h.sendCrawlWebhook(ctx, o.webhook, "crawl.completed", id, map[string]any{
		"rootUrl": o.root.String(), "discoveredCount": rec.Total, "fetchedCount": rec.Completed, "failedCount": rec.Failed, "collectionId": o.collectionID,
	})
}

// crawlSeeds lists the site's pages from its sitemap and llms.txt.
func (h *RouteHandler) crawlSeeds(ctx context.Context, job *liveJob, o crawlOptions, hdr http.Header) []string {
	payload := map[string]any{
		"url": o.root.String(), "limit": min(o.limit*2, 250), "includeSubdomains": o.allowSubdomains,
		"ignoreQueryParameters": o.ignoreQueryParameters, "deduplicateSimilarURLs": o.deduplicateSimilarURLs,
		"respectRobots": o.respectRobots, "target": o.target, "site": o.site,
	}
	if o.sitemap == "only" {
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
	if matchesHostScope(jsHostname(u), jsHostname(o.root), o.allowSubdomains) {
		prefix := strings.TrimRight(jsPathname(o.root), "/")
		if path := jsPathname(u); !o.crawlEntireDomain && prefix != "" && path != prefix && !strings.HasPrefix(path, prefix+"/") {
			return ""
		}
	} else if !o.allowExternalLinks {
		return ""
	}
	if !pathAllowed(u, o.includePaths, o.excludePaths, o.regexOnFullURL) {
		return ""
	}
	jsClearHash(u)
	if o.ignoreQueryParameters {
		u.RawQuery, u.ForceQuery = "", false
	} else {
		stripTrackingParams(u)
	}
	if o.deduplicateSimilarURLs && len(u.Path) > 1 {
		u.Path, u.RawPath = strings.TrimRight(u.Path, "/"), strings.TrimRight(u.RawPath, "/")
		if u.Path == "" {
			u.Path = "/"
		}
	}
	return u.String()
}

// sortUnderRoot puts pages below the start page's path first, so that a crawl of /docs reads the docs before the rest.
func sortUnderRoot(urls []string, o crawlOptions) {
	prefix := strings.TrimRight(jsPathname(o.root), "/") + "/"
	if prefix == "/" || len(o.includePaths) > 0 {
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
	h.ingestCollectionDoc(ctx, CollectionDocInput{
		CollectionID: o.collectionID, OwnerID: ownerID, Visibility: o.visibility, DocumentID: "crawl:" + sha256HexStr(pageURL)[:24], PageID: sha256HexStr(pageURL)[:24],
		URL: pageURL, Title: firstNonEmpty(title, pageURL), Markdown: markdown, FetchedAtMs: time.Now().UnixMilli(),
	})
	h.sendCrawlWebhook(ctx, o.webhook, "crawl.page", id, map[string]any{"url": pageURL, "status": code, "title": title, "markdownPreview": jsSliceUTF16(markdown, 2000)})
}

// sendCrawlWebhook posts one event, signed as `X-EdgeFetch-Signature: sha256=HMAC(secret, timestamp + "." + body)`.
// Delivery is best effort and never follows redirects or reaches a private address.
func (h *RouteHandler) sendCrawlWebhook(ctx context.Context, hook *crawlWebhook, event, id string, data map[string]any) {
	if hook == nil || (len(hook.events) > 0 && !slices.Contains(hook.events, event)) {
		return
	}
	ctx, span, _ := otel.StartChildSpan(ctx, h.deps.OtelExporter, "edgefetch.webhook", 3, map[string]any{
		"webhook.event": event, "crawl.id": id, "url.full": otel.SanitizeURL(hook.url), "webhook.signed": hook.secret != "",
	})
	delivered := false
	defer func() {
		span.SetAttribute("webhook.delivered", delivered)
		span.End(delivered, "")
	}()
	now := time.Now().Unix()
	body := map[string]any{"event": event, "crawlId": id, "timestamp": now, "data": data}
	if hook.metadata != nil {
		body["metadata"] = hook.metadata
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, hook.url, bytes.NewReader(raw))
	if err != nil {
		return
	}
	stamp := strconv.FormatInt(now, 10)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "EdgeFetch-Webhook/2.0")
	req.Header.Set("X-EdgeFetch-Event", event)
	req.Header.Set("X-EdgeFetch-Timestamp", stamp)
	if hook.secret != "" {
		mac := hmac.New(sha256.New, []byte(hook.secret))
		mac.Write([]byte(stamp + "."))
		mac.Write(raw)
		req.Header.Set("X-EdgeFetch-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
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
	if limit <= 0 {
		limit = 25
	}
	offset, limit = min(max(0, offset), len(rec.Data)), min(limit, 50)
	end := min(offset+limit, len(rec.Data))
	out["data"] = nonNilMaps(rec.Data[offset:end])
	out["offset"], out["limit"], out["hasMore"], out["nextOffset"] = offset, limit, end < len(rec.Data), nil
	if end < len(rec.Data) {
		out["nextOffset"] = end
	}
	out["crawlId"], out["rootUrl"], out["collectionId"] = rec.ID, rec.RootURL, rec.CollectionID
	out["discoveredCount"], out["fetchedCount"], out["failedCount"] = rec.Total, rec.Completed, rec.Failed
	if !jobIsActive(rec.Status) {
		out["finishedAt"] = rec.UpdatedAtMs
	}
	return out
}

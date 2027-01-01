package hub

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bartrumb/edgefetch/v2/internal/browser"
	"github.com/bartrumb/edgefetch/v2/internal/callerinput"
	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/docformat"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/fetchtool"
	"github.com/bartrumb/edgefetch/v2/internal/jobs"
	"github.com/bartrumb/edgefetch/v2/internal/mcpfed"
	"github.com/bartrumb/edgefetch/v2/internal/nodecall"
	"github.com/bartrumb/edgefetch/v2/internal/noderequest"
	"github.com/bartrumb/edgefetch/v2/internal/otel"
	"github.com/bartrumb/edgefetch/v2/internal/pagechange"
)

const (
	maxScrapeBodyBytes    = 1 << 20   // 1 MiB
	maxIngestTabBodyBytes = 4_000_000 // 4 MB (4_200_000 bytes -> 413)
)

// ScrapeRequest models `POST /v1/scrape` parameters.
type ScrapeRequest struct {
	URL             string                   `json:"url"`
	URLs            *[]string                `json:"urls,omitempty"`
	Formats         []any                    `json:"formats,omitempty"`
	OnlyMainContent *bool                    `json:"onlyMainContent,omitempty"`
	IncludeImages   *bool                    `json:"includeImages,omitempty"`
	RenderMode      string                   `json:"renderMode,omitempty"`
	WaitFor         int                      `json:"waitFor,omitempty"`
	WaitForMs       int                      `json:"waitForMs,omitempty"`
	Mobile          bool                     `json:"mobile,omitempty"`
	Actions         []browser.InteractAction `json:"actions,omitempty"`
	Query           string                   `json:"query,omitempty"`
	MaxChars        int                      `json:"maxChars,omitempty"`
	MaxAge          int64                    `json:"maxAge,omitempty"`
	MaxAgeMs        *int64                   `json:"maxAgeMs,omitempty"`
	SpaFallback     any                      `json:"spaFallback,omitempty"`
	RespectRobots   *bool                    `json:"respectRobots,omitempty"`
	Robots          *bool                    `json:"robots,omitempty"`
	Target          string                   `json:"target,omitempty"`
	Site            string                   `json:"site,omitempty"`
	Visibility      string                   `json:"visibility,omitempty"`

	// Content.
	IncludeTags          any    `json:"includeTags,omitempty"`
	ExcludeTags          any    `json:"excludeTags,omitempty"`
	RedactPII            bool   `json:"redactPii,omitempty"`
	CheckPromptInjection bool   `json:"checkPromptInjection,omitempty"`
	JSONFilter           string `json:"jsonFilter,omitempty"`
	DefaultMaxChars      int    `json:"defaultMaxChars,omitempty"`
	MaxPages             int    `json:"maxPages,omitempty"`
	Parsers              any    `json:"parsers,omitempty"`
	OCR                  any    `json:"ocr,omitempty"`

	// Sources other than the page.
	WaybackFallback   any   `json:"waybackFallback,omitempty"`
	AtsLiteBoard      any   `json:"atsLiteBoard,omitempty"`
	AllowPageKeyTwins any   `json:"allowPageKeyTwins,omitempty"`
	APIKeys           any   `json:"apiKeys,omitempty"`
	UseConnectedMcp   *bool `json:"useConnectedMcp,omitempty"`
	PreferMcp         bool  `json:"preferMcp,omitempty"`
	AllowedMcpTools   any   `json:"allowedMcpTools,omitempty"`

	// The page request.
	Headers              any     `json:"headers,omitempty"`
	Cookies              any     `json:"cookies,omitempty"` // always refused
	Location             any     `json:"location,omitempty"`
	WaitSelector         string  `json:"waitSelector,omitempty"`
	BlockTrackers        *bool   `json:"blockTrackers,omitempty"`
	Timeout              float64 `json:"timeout,omitempty"`
	DiscoverLlmsTxt      *bool   `json:"discoverLlmsTxt,omitempty"`
	PreferOriginMarkdown *bool   `json:"preferOriginMarkdown,omitempty"`

	// Storage.
	CollectionID string `json:"collectionId,omitempty"`
	NoCache      bool   `json:"noCache,omitempty"`
	Ephemeral    bool   `json:"ephemeral,omitempty"`

	skipRouteSpan        bool
	skipFormatProjection bool // multi-URL scrape cuts to its shared budget before projecting formats once
	forJobs              bool // adds the job posting found in the page, and reads a large job board whole
	interactSpec         *crawl.InteractSpec
	offset               int // where in the Markdown the answer starts
}

func (h *RouteHandler) requireScope(w http.ResponseWriter, r *http.Request, scope string) (AuthPrincipal, bool) {
	p := h.principalOf(r)
	if !p.Authenticated {
		w.Header().Set("WWW-Authenticate", "Bearer")
		writeJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "unauthorized"})
		return p, false
	}
	if !p.HasScope(scope) {
		w.Header().Set("WWW-Authenticate", fmt.Sprintf("Bearer error=\"insufficient_scope\", scope=%q", scope))
		writeJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": "insufficient_scope", "required": scope})
		return p, false
	}
	return p, true
}

// HandleScrape serves `POST /v1/scrape`.
func (h *RouteHandler) HandleScrape(w http.ResponseWriter, r *http.Request) {
	p, ok := h.requireScope(w, r, "crawl:fetch")
	if !ok {
		return
	}
	buf, tooLarge, err := ReadBoundedBody(w, r, maxScrapeBodyBytes)
	if tooLarge {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{"ok": false, "error": "payload_too_large"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "bad_json"})
		return
	}
	var req ScrapeRequest
	if err := json.Unmarshal(buf, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "bad_json"})
		return
	}
	ans := h.executeScrapeAnswer(WithPrincipal(r.Context(), p), req, r.Header, p.EffectiveOwnerID())
	body, via, status := ans.body, ans.via, ans.status
	if via != "" {
		w.Header().Set("X-Crawler-Via", via)
	}
	if etag, ok := body["_etag"].(string); ok && etag != "" {
		w.Header().Set("ETag", etag)
	}
	stripInternalFields(body)
	if status == http.StatusNotModified {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	if strField(body["visibility"]) == "private" {
		w.Header().Set("Cache-Control", "private, no-store")
	}
	passOnRetryAfter(w, status, body, ans.retryAfterSec)
	writeJSON(w, status, body)
}

// passOnRetryAfter tells the caller how long a site that answered 429 asked to wait.
func passOnRetryAfter(w http.ResponseWriter, status int, body map[string]any, retryAfterSec int) {
	if status != http.StatusTooManyRequests {
		return
	}
	blocked, _ := body["blocked"].(map[string]any)
	if ms, ok := blocked["retryAfterMs"].(int64); ok && ms > 0 {
		w.Header().Set("Retry-After", strconv.FormatInt((ms+999)/1000, 10))
	} else if retryAfterSec > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(retryAfterSec))
	}
}

// scrapeRun is one scrape: what was asked, for which caller.
type scrapeRun struct {
	req           ScrapeRequest
	opts          scrapeOptions
	u             string
	hdr           http.Header
	ownerID       string
	respectRobots bool
	failed        *failedSource // filled in when a site's API could not be read and the page has to answer
}

// failedSource names an adapter whose source could not be fetched, and what happened.
// reply is the source's refusal when its address is also the page's, so that it is not asked twice.
type failedSource struct {
	adapterID, outcome, via string
	reply                   *crawl.Result
}

// scrapeAnswer is the end of a scrape. problem, outcome and adapterID go to the trace.
type scrapeAnswer struct {
	body                        map[string]any
	via                         string
	status                      int
	retryAfterSec               int
	problem, outcome, adapterID string
}

// finishedAnswer wraps what finishScrape returned: the answer, or the refusal of the prompt injection check.
func finishedAnswer(body map[string]any, via, adapterID string) *scrapeAnswer {
	if body["ok"] != true {
		return &scrapeAnswer{body: body, via: via, status: http.StatusForbidden, problem: strField(body["error"]), adapterID: adapterID}
	}
	return &scrapeAnswer{body: body, via: via, status: http.StatusOK, outcome: string(classify.OutcomeOK), adapterID: adapterID}
}

// interact is what the browser does on the page, or nil.
func (r scrapeRun) interact() *crawl.InteractSpec {
	if r.req.interactSpec == nil && len(r.req.Actions) > 0 {
		return &crawl.InteractSpec{Actions: r.req.Actions}
	}
	return r.req.interactSpec
}

// kind is the kind of fetch: only a browser runs actions, takes screenshots and shows the mobile page.
func (r scrapeRun) kind() classify.Kind {
	mode := strings.ToLower(strings.TrimSpace(r.req.RenderMode))
	switch {
	case r.interact() != nil || mode == "always" || mode == "browser" || r.opts.wantScreenshot || r.req.Mobile:
		return classify.KindRender
	case r.opts.pdf.skip:
		return classify.KindBinary
	}
	return classify.KindScrape
}

// ExecuteScrape performs a single-URL scrape with cache, twin pre-fetch, raw HTML extraction, Content-Signal/x402 gates, SPA fallback, and artifact slicing.
func (h *RouteHandler) ExecuteScrape(ctx context.Context, req ScrapeRequest, hdr http.Header, ownerID string) (map[string]any, string, int) {
	ans := h.executeScrapeAnswer(ctx, req, hdr, ownerID)
	return ans.body, ans.via, ans.status
}

func (h *RouteHandler) executeScrapeAnswer(ctx context.Context, req ScrapeRequest, hdr http.Header, ownerID string) *scrapeAnswer {
	u := strings.TrimSpace(req.URL)
	if req.URLs != nil {
		if u != "" {
			return &scrapeAnswer{
				body:    map[string]any{"ok": false, "error": "invalid_input", "message": "pass either url or urls, not both"},
				via:     "hub",
				status:  http.StatusBadRequest,
				problem: "invalid_input",
			}
		}
		return h.executeMultiScrapeAnswer(ctx, req, hdr, ownerID)
	}
	// Wayback replay links fetch the raw archived page (`id_`) instead of the script-heavy replay shell.
	if raw, ok := extract.WaybackRawSnapshotURL(u); ok {
		u = raw
	}
	var span *otel.ActiveSpan
	if !req.skipRouteSpan {
		ctx, span, _ = otel.StartChildSpan(ctx, h.deps.OtelExporter, "edgefetch.scrape", 1, map[string]any{
			"url.full": u,
		})
	}
	ans := &scrapeAnswer{status: http.StatusInternalServerError, problem: "scrape_failed"}
	defer func() {
		if span == nil {
			return
		}
		found := map[string]any{}
		for name, v := range map[string]string{"edgefetch.adapter_id": ans.adapterID, "crawler.outcome": ans.outcome} {
			if v != "" {
				found[name] = v
			}
		}
		describeAnswer(ctx, span, found)
		span.SetAttribute("http.response.status_code", ans.status)
		span.End(ans.status >= 200 && ans.status < 400, ans.problem)
	}()
	ans = h.scrape(ctx, u, req, hdr, ownerID, span)
	return ans
}

func (h *RouteHandler) scrape(ctx context.Context, u string, req ScrapeRequest, hdr http.Header, ownerID string, span *otel.ActiveSpan) *scrapeAnswer {
	if callerinput.HasCookies(map[string]any{"cookies": req.Cookies, "headers": req.Headers}) {
		return &scrapeAnswer{body: callerinput.CookiesRefused(true), via: "hub", status: http.StatusBadRequest, problem: "session_cookies_not_supported"}
	}
	tracking, formats := pagechange.Asked(req.Formats)
	req.Formats = formats
	r := scrapeRun{req: req, opts: req.options(), u: u, hdr: hdr, ownerID: ownerID, respectRobots: req.respectsRobots(), failed: &failedSource{}}
	if r.req.MaxChars <= 0 {
		r.req.MaxChars = req.DefaultMaxChars
	}
	if r.opts.pageKeyTwins == nil {
		r.opts.pageKeyTwins = extract.BoolPtr(h.pageKeyTwinsAllowed())
	}
	p := PrincipalFromContext(ctx)
	mayCallServers := p.Authenticated && p.HasScope("mcp:call")
	mcpCheck := map[string]any{}
	if req.AllowedMcpTools != nil {
		mcpCheck["allowedMcpTools"] = req.AllowedMcpTools
	}
	if req.PreferMcp {
		mcpCheck["preferMcp"] = true
	}
	if req.UseConnectedMcp != nil {
		mcpCheck["useConnectedMcp"] = *req.UseConnectedMcp
	}
	allowedTools, mcpProblem := mcpfed.CheckScrape(mcpCheck, mayCallServers)
	if mcpProblem != nil {
		return &scrapeAnswer{
			body:    map[string]any{"ok": false, "error": mcpProblem.Code, "message": mcpProblem.Message, "via": "hub"},
			via:     "hub",
			status:  mcpProblem.Status,
			problem: mcpProblem.Code,
		}
	}
	private := callerinput.IsPrivate(map[string]any{
		"visibility": req.Visibility,
		"headers":    req.Headers,
		"apiKeys":    req.APIKeys,
		"preferMcp":  req.PreferMcp,
	}, ownerID) || req.PreferMcp || req.APIKeys != nil
	if private {
		r.req.Visibility = "private"
	}
	ans := h.scrapeRequestRefusal(ctx, r)
	if ans == nil {
		compare := func(*scrapeAnswer) {}
		if tracking != nil {
			ctx, compare = h.withComparison(ctx, r, *tracking, private)
		}
		if mayCallServers && (req.UseConnectedMcp == nil || *req.UseConnectedMcp) && r.u != "" && r.interact() == nil {
			if page, ok := h.tryScrapeViaConnectedMcp(ctx, p, r.u, r.req.Query, req.PreferMcp, nil, allowedTools); ok {
				body := structToMap(page)
				if body == nil {
					body = map[string]any{}
				}
				body["visibility"] = "private"
				if _, hasText := body["text"]; !hasText && strField(body["markdown"]) != "" {
					body["text"] = body["markdown"]
				}
				if r.req.MaxChars > 0 {
					h.cutToMaxChars(ctx, body, r.req, r.ownerID)
				}
				if !r.req.skipFormatProjection {
					projectScrapeFormats(body, r.opts.formats)
				}
				stripInternalFields(body)
				private = true
				ans = &scrapeAnswer{body: body, via: page.Via, status: http.StatusOK, outcome: string(classify.OutcomeOK)}
			}
		}
		if ans == nil {
			ans = h.scrapeAllowed(ctx, r, span)
		}
		compare(ans)
	}
	if private && ans.body != nil {
		ans.body["visibility"] = "private"
	}
	return ans
}

func (req ScrapeRequest) respectsRobots() bool {
	if req.RespectRobots != nil {
		return *req.RespectRobots
	}
	return req.Robots == nil || *req.Robots
}

// scrapeRequestRefusal checks a request before anything is fetched, and returns the refusal of a bad one.
func (h *RouteHandler) scrapeRequestRefusal(ctx context.Context, r scrapeRun) *scrapeAnswer {
	refuse := func(reason, code, msg string) *scrapeAnswer {
		return &scrapeAnswer{body: map[string]any{"ok": false, "error": code, "message": msg, "via": "hub"}, via: "hub", status: http.StatusBadRequest, problem: reason}
	}
	if col := strings.TrimSpace(r.req.CollectionID); col != "" {
		if refusal := checkCollectionName(col, r.ownerID); refusal != nil {
			return &scrapeAnswer{body: refusal.Body(), via: "hub", status: refusal.Status, problem: refusal.Code}
		}
	}
	spec := r.req.interactSpec
	if len(r.req.Actions) > browser.MaxInteractActions || (spec != nil && len(spec.Actions) > browser.MaxInteractActions) {
		return refuse("too_many_actions", "too_many_actions", fmt.Sprintf("actions exceeds maximum of %d", browser.MaxInteractActions))
	}
	actions := r.req.Actions
	if spec != nil {
		actions = spec.Actions
	}
	for _, a := range actions {
		if !strings.EqualFold(strings.TrimSpace(a.Type), "navigate") {
			continue
		}
		if reason, msg := validateTargetURL(a.URL, h.allowURL); reason != "" {
			return refuse(reason, "invalid_action", msg)
		}
	}
	if r.u == "" && spec != nil && strings.TrimSpace(spec.SessionID) != "" { // an interact call that goes on with its session
		if !r.respectRobots {
			return refuse("robots_required", "robots_required", "request 0: disabling robots.txt is not permitted on interact sessions")
		}
		return nil
	}
	if reason, msg := validateTargetURL(r.u, h.allowURL); reason != "" {
		return &scrapeAnswer{body: targetURLRefusalBody(r.u, reason, "invalid_url", msg), via: "hub", status: http.StatusBadRequest, problem: reason}
	}
	if tooBig, msg := extract.CheckUnboundedTwinEndpointGuard(r.u); tooBig {
		return &scrapeAnswer{
			body: map[string]any{
				"ok": false, "url": r.u, "finalUrl": r.u, "outcome": string(classify.OutcomeSkip), "code": "UNBOUNDED_ENDPOINT_BLOCKED",
				"error": "unbounded_endpoint_blocked", "message": msg, "via": "hub",
			},
			via: "hub", status: http.StatusUnprocessableEntity, problem: "unbounded_endpoint_blocked", outcome: string(classify.OutcomeSkip),
		}
	}
	if r.respectRobots || IsRobotBypassedHost(r.u, h.effectiveRobotsBypassHosts(ctx)) {
		return nil
	}
	host := hostOfURL(r.u)
	msg := fmt.Sprintf("request 0: disabling robots.txt is not permitted for host %q", host)
	if host != "" && extract.ResolveAdapterPolicyForURL("https://"+host+"/").StrictRobots {
		msg = fmt.Sprintf("request 0: disabling robots.txt is not permitted for strict-robots host %q", host)
	}
	return refuse("robots_required", "robots_required", msg)
}

func isUnprobedHTML(payload map[string]any) bool {
	return payload != nil && strField(payload["sourceUsed"]) == "origin_html" && !boolField(payload["_llmsProbed"])
}

func (r scrapeRun) wantsCompanionLookup() bool {
	return (r.req.DiscoverLlmsTxt == nil || *r.req.DiscoverLlmsTxt) && (r.req.PreferOriginMarkdown == nil || *r.req.PreferOriginMarkdown)
}

// scrapeAllowed answers from the cache, the OCR service, a site's API or the page, in that order.
func (h *RouteHandler) scrapeAllowed(ctx context.Context, r scrapeRun, span *otel.ActiveSpan) *scrapeAnswer {
	started := time.Now()
	cacheable := r.req.mayCache(r.opts) && r.respectRobots && (r.req.Query == "" || !wantsWholePage(ctx))
	maxAgeMs := r.req.MaxAge
	if r.req.MaxAgeMs != nil {
		maxAgeMs = *r.req.MaxAgeMs
	}
	if limit := int64(extract.ResolveAdapterPolicyForURL(r.u).MaxCacheTtlMs); limit > 0 {
		maxAgeMs = min(maxAgeMs, limit) // the site's terms say how long its data may be kept
	}
	noLlms := r.req.DiscoverLlmsTxt != nil && !*r.req.DiscoverLlmsTxt && !r.opts.wants("llmsTxt")
	primaryKey := r.req.cacheURL(r.u, r.opts)
	var known map[string]any // an older answer, which the site may say is still right
	var knownETag string
	switch {
	case !cacheable || r.req.NoCache:
	case maxAgeMs > 0:
		callerIfNoneMatch := ""
		if r.hdr != nil {
			callerIfNoneMatch = strings.TrimSpace(r.hdr.Get("If-None-Match"))
		}
		serveCacheHit := func(hit map[string]any, status int, via string, checkedETagInLookup bool) *scrapeAnswer {
			if !checkedETagInLookup && callerIfNoneMatch != "" && hit != nil && strField(hit["_etag"]) != "" && callerIfNoneMatch == strField(hit["_etag"]) {
				return &scrapeAnswer{body: map[string]any{"_etag": strField(hit["_etag"])}, via: via, status: http.StatusNotModified}
			}
			if hit != nil && status == http.StatusOK {
				delete(hit, "_llmsProbed")
				if noLlms {
					delete(hit, "llms")
					delete(hit, "llmsTxt")
				}
				hit["durationMs"] = time.Since(started).Milliseconds()
				keepPage(ctx, hit, false)
				h.indexScrapeCollection(ctx, hit, r.req, r.u, r.ownerID)
				capLlmsLinksForMaxChars(hit, r.req.MaxChars)
				h.cutToMaxChars(ctx, hit, r.req, r.ownerID)
				if !r.req.skipFormatProjection {
					projectScrapeFormats(hit, r.opts.formats)
				}
			}
			return &scrapeAnswer{body: hit, via: via, status: status}
		}
		if !noLlms {
			if r.wantsCompanionLookup() {
				if hit, status, via := h.checkScrapeCache(ctx, primaryKey, r.ownerID, maxAgeMs, ""); status != 0 && !isUnprobedHTML(hit) {
					return serveCacheHit(hit, status, via, false)
				}
			} else if hit, status, via := h.checkScrapeCache(ctx, primaryKey, r.ownerID, maxAgeMs, callerIfNoneMatch); status != 0 {
				return serveCacheHit(hit, status, via, true)
			}
		} else {
			if hit, status, via := h.checkScrapeCache(ctx, r.req.noLlmsCacheURL(r.u, r.opts), r.ownerID, maxAgeMs, callerIfNoneMatch); status != 0 {
				return serveCacheHit(hit, status, via, true)
			}
			if hit, status, via := h.checkScrapeCache(ctx, primaryKey, r.ownerID, maxAgeMs, ""); status != 0 && hit != nil && strField(hit["sourceUsed"]) != "companion_markdown" {
				return serveCacheHit(hit, status, via, false)
			}
		}
	case maxAgeMs == 0:
		if !noLlms {
			known, knownETag = h.peekScrapeCacheForRevalidation(ctx, primaryKey, r.ownerID)
			if fromAdapterAPI(known) || (r.wantsCompanionLookup() && isUnprobedHTML(known)) {
				known, knownETag = nil, ""
			} else if known != nil && strField(known["sourceUsed"]) == "companion_markdown" {
				// Companion Markdown requires both the origin HTML ETag and the companion .md ETag/URL.
				origETag := strField(known["_originEtag"])
				compURL := strField(known["sourceUrl"])
				compETag := strField(known["etag"])
				if origETag == "" || compURL == "" || compETag == "" {
					known, knownETag = nil, ""
				} else {
					knownETag = origETag
				}
			}
		} else {
			known, knownETag = h.peekScrapeCacheForRevalidation(ctx, r.req.noLlmsCacheURL(r.u, r.opts), r.ownerID)
			if known == nil || fromAdapterAPI(known) {
				known, knownETag = h.peekScrapeCacheForRevalidation(ctx, primaryKey, r.ownerID)
				if fromAdapterAPI(known) || (known != nil && strField(known["sourceUsed"]) == "companion_markdown") {
					known, knownETag = nil, ""
				}
			}
		}
	}

	if caller, _ := relayCallerOf(ctx); caller.OnlyCached {
		return &scrapeAnswer{body: map[string]any{"ok": false, "error": "not_cached"}, via: "hub", status: http.StatusNotFound, problem: "not_cached"}
	}

	// Text and data files over the byte cap are kept as artifact sets, except for a private scrape, which stores nothing.
	if r.respectRobots && strings.TrimSpace(r.req.Visibility) != "private" && !r.req.Ephemeral {
		ctx = withSetOwner(ctx, r.ownerID)
	}
	if r.req.Ephemeral {
		ctx = withSuppressHistory(ctx)
	}
	ans := h.answerWithoutPage(ctx, r, knownETag)
	if ans == nil {
		if h.deps.DispatchFetch == nil {
			return &scrapeAnswer{body: map[string]any{"ok": false, "error": "hub_unavailable"}, via: "hub", status: http.StatusServiceUnavailable, problem: "dispatch_not_configured"}
		}
		ans = h.scrapePage(ctx, r, known, knownETag, span)
	}
	if !r.req.skipFormatProjection {
		projectScrapeFormats(ans.body, r.opts.formats)
	}
	return ans
}

// answerWithoutPage answers from the OCR service or a site's API when one of them can. It returns nil otherwise.
func (h *RouteHandler) answerWithoutPage(ctx context.Context, r scrapeRun, knownETag string) *scrapeAnswer {
	if h.deps.DispatchFetch != nil && r.opts.pdf.ocr == ocrAlways && r.respectRobots && r.interact() == nil {
		text, failed := h.readPDFWithOCR(ctx, r.u, ocrAlways, r)
		if failed != nil {
			return failed
		}
		if text != nil {
			return h.ocrAnswer(ctx, text, r)
		}
	}
	if knownETag != "" {
		return nil
	}
	if h.deps.DispatchFetch != nil && jobs.ResolveATSPreFetchSpec(r.u) != nil {
		return h.atsAnswer(ctx, r) // an adapter would ask the same API again
	}
	if r.respectRobots && r.kind() == classify.KindScrape && !r.opts.needsPage() {
		keyedCtx, refusal, usedCallerKey := h.prepareKeyedOfficialAPI(ctx, r)
		if usedCallerKey {
			r.req.Visibility = "private"
		}
		if refusal != nil {
			if usedCallerKey && refusal.body != nil {
				refusal.body["visibility"] = "private"
			}
			return refusal
		}
		if h.deps.DispatchFetch == nil {
			if !hasKeyedTwinResult(keyedCtx) {
				return nil
			}
			ans := h.twinAnswer(keyedCtx, r)
			if usedCallerKey && ans != nil && ans.body != nil {
				ans.body["visibility"] = "private"
			}
			return ans
		}
		if ans := h.gitHubAnswer(ctx, r); ans != nil {
			return ans
		}
		ans := h.twinAnswer(keyedCtx, r)
		if usedCallerKey && ans != nil && ans.body != nil {
			ans.body["visibility"] = "private"
		}
		return ans
	}
	return nil
}

// fetchForScrape runs one extra fetch a scrape needs. It reports false unless the fetch succeeded.
func (h *RouteHandler) fetchForScrape(ctx context.Context, r scrapeRun, call crawl.FetchCall) (crawl.Result, string, bool) {
	target, err := url.Parse(call.Requests[0].URL)
	if err != nil || h.allowURL(target) != nil || h.deps.DispatchFetch == nil {
		return crawl.Result{}, "", false
	}
	reply, via, _, err := h.deps.DispatchFetch(ctx, call, r.req.Target, r.req.Site, r.hdr)
	if err != nil || len(reply.Results) == 0 {
		return crawl.Result{}, via, false
	}
	markChallengeResults(&reply)
	res := reply.Results[0]
	return res, via, res.Outcome == classify.OutcomeOK && !hasContentSignalDisallowed(res)
}

// fetchPage fetches the page, unless an adapter already asked its address and was refused.
func (h *RouteHandler) fetchPage(ctx context.Context, r scrapeRun, call crawl.FetchCall) (crawl.FetchReply, string, int, error) {
	if r.failed != nil && r.failed.reply != nil {
		return crawl.FetchReply{Results: []crawl.Result{*r.failed.reply}}, r.failed.via, http.StatusOK, nil
	}
	return h.deps.DispatchFetch(ctx, call, r.req.Target, r.req.Site, r.hdr)
}

// scrapePage fetches the page itself and reads it.
func (h *RouteHandler) scrapePage(ctx context.Context, r scrapeRun, known map[string]any, knownETag string, span *otel.ActiveSpan) *scrapeAnswer {
	started := time.Now()
	u, interactSpec := r.u, r.interact()
	// The query is not sent: the hub needs the whole page for the other formats, and picks the passages itself.
	discoverLlms := r.req.DiscoverLlmsTxt == nil || *r.req.DiscoverLlmsTxt || r.opts.wants("llmsTxt")
	compURL, compETag := "", ""
	if known != nil && strField(known["sourceUsed"]) == "companion_markdown" {
		compURL = strField(known["sourceUrl"])
		compETag = strField(known["etag"])
	}
	call := crawl.FetchCall{
		MaxSeconds: defaultScrapeSeconds,
		Options:    crawl.Options{Concurrency: 1, IncludeBody: true, RespectRobots: crawl.Bool(r.respectRobots), DiscoverLlms: crawl.Bool(discoverLlms)},
		Requests: []crawl.Request{{
			ID: "scrape-1", URL: u, Kind: r.kind(), IfNoneMatch: knownETag,
			CompanionURL: compURL, CompanionIfNoneMatch: compETag,
			DiscoverLlms: crawl.Bool(discoverLlms), RenderMode: r.req.RenderMode, Mobile: r.req.Mobile, Interact: interactSpec,
			StoreLarge: interactSpec == nil,
		}},
	}
	r.opts.applyTo(&call, r.req)
	if _, relayed := relayCallerOf(ctx); relayed && r.opts.wantsRawBytes() {
		call.Options.MaxTotalBytes = maxRelayedRawBytes
	}
	reply, via, dStatus, err := h.fetchPage(ctx, r, call)
	if err != nil {
		return &scrapeAnswer{
			body:          map[string]any{"ok": false, "error": dispatchErrorBody(err)["error"], "message": err.Error()},
			via:           via,
			status:        firstPositiveStatus(dStatus, http.StatusServiceUnavailable),
			retryAfterSec: retryAfterSeconds(err),
			problem:       err.Error(),
		}
	}
	if len(reply.Results) == 0 {
		return &scrapeAnswer{body: map[string]any{"ok": false, "error": "empty_reply"}, via: via, status: http.StatusBadGateway, problem: "empty_reply"}
	}
	markChallengeResults(&reply)
	res := reply.Results[0]
	if res.Status == http.StatusNotModified && known != nil && (res.Outcome != classify.OutcomeOK || (compURL != "" && !res.CompanionVerified)) {
		// Companion .md changed/disappeared, an older node omitted CompanionVerified, or 304 was non-OK: re-fetch unconditionally once.
		known = nil
		call.Requests[0].IfNoneMatch = ""
		call.Requests[0].CompanionURL = ""
		call.Requests[0].CompanionIfNoneMatch = ""
		reply, via, dStatus, err = h.fetchPage(ctx, r, call)
		if err != nil {
			return &scrapeAnswer{
				body:          map[string]any{"ok": false, "error": dispatchErrorBody(err)["error"], "message": err.Error()},
				via:           via,
				status:        firstPositiveStatus(dStatus, http.StatusServiceUnavailable),
				retryAfterSec: retryAfterSeconds(err),
				problem:       err.Error(),
			}
		}
		if len(reply.Results) == 0 {
			return &scrapeAnswer{body: map[string]any{"ok": false, "error": "empty_reply"}, via: via, status: http.StatusBadGateway, problem: "empty_reply"}
		}
		markChallengeResults(&reply)
		res = reply.Results[0]
	}
	if bypassHost := crawl.RobotsBypassHostFromTrace(res.Trace); bypassHost != "" && span != nil {
		span.SetAttribute("edgefetch.robots.bypassed", true)
		span.SetAttribute("edgefetch.robots.bypass_host", bypassHost)
	}
	if res.Status == http.StatusNotModified && res.Outcome == classify.OutcomeOK && known != nil {
		body := cloneMap(known)
		delete(body, "_originEtag")
		delete(body, "_llmsProbed")
		if r.req.DiscoverLlmsTxt != nil && !*r.req.DiscoverLlmsTxt && !r.opts.wants("llmsTxt") {
			delete(body, "llms")
			delete(body, "llmsTxt")
		}
		body["ok"], body["cached"], body["revalidated"] = true, true, true
		body["originStatus"] = http.StatusNotModified
		body["status"], body["via"] = http.StatusOK, "cache:r2-d1"
		body["durationMs"] = time.Since(started).Milliseconds()
		if strField(body["etag"]) == "" && knownETag != "" {
			body["etag"] = knownETag
		}
		keepPage(ctx, body, false)
		h.indexScrapeCollection(ctx, body, r.req, r.u, r.ownerID)
		capLlmsLinksForMaxChars(body, r.req.MaxChars)
		h.cutToMaxChars(ctx, body, r.req, r.ownerID)
		return &scrapeAnswer{body: body, via: "cache:r2-d1", status: http.StatusOK}
	}
	rawBody := decodeReplyBodyString(res)
	if refused := termsRefusal(u, res, rawBody, via); refused != nil {
		return refused
	}
	if res.Outcome == classify.OutcomeOK {
		_, relayed := relayCallerOf(ctx)
		finalURL := firstNonEmpty(res.FinalURL, res.URL, u)
		if !res.HTMLAdapterAttempted && res.ContentSource == "origin-markdown" && r.kind() == classify.KindScrape && interactSpec == nil &&
			r.opts.onlyMain && !r.opts.scoped() &&
			(r.req.PreferOriginMarkdown == nil || *r.req.PreferOriginMarkdown) &&
			!r.opts.wants("html", "rawHtml") && extract.HasSiteHTMLAdapterRoute(finalURL) {
			// Older nodes (<= v2.9.19) send Accept: text/markdown first even on URLs claimed by a site-specific HTML
			// adapter. Fetch HTML once through the node and prefer the adapter output when it succeeds; otherwise keep
			// the site's negotiated Markdown already in hand.
			htmlCall := crawl.FetchCall{
				MaxSeconds: defaultScrapeSeconds,
				Options:    crawl.Options{Concurrency: 1, IncludeBody: true, RespectRobots: crawl.Bool(r.respectRobots), DiscoverLlms: crawl.Bool(false)},
				Requests: []crawl.Request{{
					ID: "scrape-html-adapter", URL: finalURL, Kind: classify.KindScrape,
					Accept: classify.DefaultHTMLFirstAccept, DiscoverLlms: crawl.Bool(false),
					PreferLlmsMarkdown: crawl.Bool(false),
				}},
			}
			r.opts.applyTo(&htmlCall, r.req)
			htmlCall.Requests[0].Accept = classify.DefaultHTMLFirstAccept
			htmlCall.Requests[0].DiscoverLlms = crawl.Bool(false)
			htmlCall.Requests[0].PreferLlmsMarkdown = crawl.Bool(false)
			if htmlRes, htmlVia, ok := h.fetchForScrape(ctx, r, htmlCall); ok {
				htmlBody := decodeReplyBodyString(htmlRes)
				htmlFinalURL := firstNonEmpty(htmlRes.FinalURL, htmlRes.URL, finalURL)
				if htmlBody != "" && docformat.LooksLikeHTML(htmlBody, htmlRes.ContentType) {
					ext := extract.ExtractHTMLDocumentFull(htmlBody, extract.FullExtractOptions{
						BaseURL:         htmlFinalURL,
						OnlyMainContent: r.opts.onlyMain,
						IncludeImages:   r.opts.includeImages,
						IncludeTags:     r.opts.includeTags,
						ExcludeTags:     r.opts.excludeTags,
					})
					if extract.IsSiteSpecificExtractorID(ext.ExtractorID) && strings.TrimSpace(ext.Markdown) != "" {
						res, rawBody, via, finalURL = htmlRes, htmlBody, htmlVia, htmlFinalURL
					}
				}
			}
		}
		if r.opts.pdf.skip && isPDFReply(res, finalURL) {
			return &scrapeAnswer{body: skippedPDFAnswer(u, finalURL, via, res, relayed), via: via, status: http.StatusOK, outcome: string(res.Outcome)}
		}
		if res.ArtifactSet != nil && res.Truncated {
			out := largeTextScrapeOutput(u, res, rawBody, via, r.req.MaxChars)
			if r.req.skipFormatProjection {
				out["_rawStart"] = rawBody
			}
			return &scrapeAnswer{body: out, via: via, status: http.StatusOK, outcome: string(res.Outcome)}
		}
		if refused := unsupportedFileAnswer(r, res, rawBody, finalURL, via); refused != nil {
			return refused
		}
		if target, ok := jobs.DetectWorkdayRedirectStub(rawBody, finalURL); ok && interactSpec == nil {
			if ans := h.workdayPostingAnswer(ctx, r, target); ans != nil {
				return ans
			}
			if page, pageVia, ok := h.renderWorkdayPage(ctx, r, target); ok {
				res, rawBody, via = page, decodeReplyBodyString(page), pageVia
			}
		}
	}

	out, src, originETag, finalVia := h.buildExtractedScrapeOutput(ctx, u, res, rawBody, via, r.opts, r.req, r.hdr, r.ownerID)
	out["durationMs"] = time.Since(started).Milliseconds()
	if len(res.Trace) > 0 {
		out["trace"] = res.Trace
	}
	if h.deps.RecordHostTelemetry != nil {
		h.deps.RecordHostTelemetry(ctx, HostTelemetryEvent{
			Host: hostOfURL(u), URL: u, Status: res.Status, Outcome: string(res.Outcome),
			Via: finalVia, AdapterID: fmt.Sprint(out["extractorId"]), DurationMs: time.Since(started).Milliseconds(), TimestampMs: time.Now().UnixMilli(),
		})
	}
	if res.Outcome != classify.OutcomeOK && out["renderedVia"] == nil {
		return h.failedPageAnswer(ctx, r, res, rawBody, finalVia)
	}
	if res.Status != 0 && (res.Status < http.StatusOK || res.Status >= http.StatusMultipleChoices) && out["renderedVia"] == nil {
		out["ok"] = false
		out["error"] = "non_2xx_status"
		out["outcome"] = "non_2xx_status"
		out["upstreamStatus"] = res.Status
		return &scrapeAnswer{body: out, via: finalVia, status: http.StatusUnprocessableEntity, problem: "non_2xx_status", outcome: "non_2xx_status", adapterID: strField(out["extractorId"])}
	}
	if r.req.interactSpec == nil {
		delete(out, "_backendSessionId")
	}
	if refused := explainFailedSource(r, out, res, finalVia); refused != nil {
		return refused
	}
	hasNonEmptySlice := func(v any) bool {
		switch s := v.(type) {
		case []string:
			return len(s) > 0
		case []any:
			return len(s) > 0
		case []map[string]any:
			return len(s) > 0
		}
		return false
	}
	hasAltFormat := r.opts.wants("html", "rawHtml", "rawBase64", "screenshot", "branding", "json") ||
		len(r.opts.attributes) > 0 ||
		(r.opts.wants("links") && hasNonEmptySlice(out["links"])) ||
		(r.opts.wants("images") && hasNonEmptySlice(out["images"]))
	hasNoBrowserWarning := func(v any) bool {
		switch ws := v.(type) {
		case []string:
			return slices.ContainsFunc(ws, func(w string) bool { return w == noBrowserForThin || w == noBrowserHere })
		case []any:
			return slices.ContainsFunc(ws, func(w any) bool { s, _ := w.(string); return s == noBrowserForThin || s == noBrowserHere })
		}
		return false
	}
	if out["ok"] == true &&
		(r.opts.wants("markdown") || r.opts.wants("text")) &&
		!hasAltFormat &&
		!hasNoBrowserWarning(out["warnings"]) &&
		r.req.interactSpec == nil &&
		strings.TrimSpace(strField(out["markdown"])) == "" &&
		out["records"] == nil && out["chunks"] == nil {
		out["ok"] = false
		out["error"] = "empty_content"
		out["outcome"] = "empty_content"
		return &scrapeAnswer{body: out, via: finalVia, status: http.StatusUnprocessableEntity, problem: "empty_content", outcome: "empty_content", adapterID: strField(out["extractorId"])}
	}
	out = h.finishScrape(ctx, out, src, r.req, r.opts, u, r.ownerID, originETag)
	if _, relayed := relayCallerOf(ctx); !relayed && !r.req.Ephemeral {
		shotVis := r.req.Visibility
		if r.req.interactSpec != nil || len(r.req.Actions) > 0 {
			shotVis = "private"
		}
		h.persistResponseScreenshots(ctx, out, r.ownerID, shotVis)
	}
	return finishedAnswer(out, finalVia, strField(out["extractorId"]))
}

// persistResponseScreenshots mirrors Cloudflare Hub's node-screenshots persistence: valid PNG/JPEG screenshots are
// stored as raw artifacts and referenced via screenshotArtifactId / actionScreenshotArtifacts so MCP Finish drops the
// large inline base64 payloads while read_artifact({ artifactId }) (or format: "image") serves native MCP image blocks.
func (h *RouteHandler) persistResponseScreenshots(ctx context.Context, out map[string]any, ownerID, visibility string) {
	if h.deps.PersistRawArtifact == nil || out == nil {
		return
	}
	storeOne := func(rawB64, vis string) *noderequest.StoredShot {
		clean := stripBase64Whitespace(rawB64)
		if clean == "" {
			return nil
		}
		if _, ok := sniffImageBase64(clean); !ok {
			return nil
		}
		if !noderequest.CheckScreenshot(len(clean), -1, nil).OK {
			return nil
		}
		decoded, err := base64.StdEncoding.DecodeString(clean)
		if err != nil || len(decoded) < 12 {
			return nil
		}
		checked := noderequest.CheckScreenshot(len(clean), len(decoded), []int{int(decoded[0]), int(decoded[1]), int(decoded[2])})
		if !checked.OK || checked.MimeType == "" {
			return nil
		}
		id, pErr := h.deps.PersistRawArtifact(ctx, clean, ownerID, vis)
		if pErr != nil || strings.TrimSpace(id) == "" {
			return nil
		}
		return &noderequest.StoredShot{ArtifactID: id, MimeType: checked.MimeType, Bytes: len(decoded)}
	}
	var mainShot *noderequest.StoredShot
	if s, ok := out["screenshotBase64"].(string); ok && s != "" {
		mainShot = storeOne(s, visibility)
	}
	var actionStrings []string
	switch v := out["actionScreenshots"].(type) {
	case []string:
		actionStrings = v
	case []any:
		for _, item := range v {
			if s, ok := item.(string); ok {
				actionStrings = append(actionStrings, s)
			}
		}
	}
	actionRefs := make([]noderequest.StoredShot, 0, len(actionStrings))
	for _, s := range actionStrings {
		// Per-action browser screenshots are always private (matching hub/src/node-screenshots.ts).
		ref := storeOne(s, "private")
		if ref == nil {
			break
		}
		actionRefs = append(actionRefs, *ref)
	}
	if mainShot == nil && len(actionRefs) == 0 {
		return
	}
	maps.Copy(out, noderequest.AttachScreenshots(mainShot, len(actionStrings), actionRefs))
}

// failedPageAnswer answers for a page that could not be fetched: with the OCR service's reading of a broken PDF, with
// an archived copy when the caller allows one and the site is down, or with the hub's error answer: an error status
// (422, 429, 403, 502) and a compact body, instead of 200 with the error page's text as content.
func (h *RouteHandler) failedPageAnswer(ctx context.Context, r scrapeRun, res crawl.Result, rawBody, via string) *scrapeAnswer {
	if res.Problem == browser.ErrBrowserUnavailable.Error() {
		return noBrowserAnswer(ctx, via)
	}
	if r.respectRobots && r.interact() == nil {
		if res.Outcome == classify.OutcomeError && r.opts.pdf.ocr != ocrOff && isPDFReply(res, firstNonEmpty(res.FinalURL, r.u)) {
			if text, _ := h.readPDFWithOCR(ctx, r.u, ocrAuto, r); text != nil && strings.TrimSpace(text.Markdown) != "" {
				return h.ocrAnswer(ctx, text, r)
			}
		}
		if mayUseWayback(r, res, rawBody) {
			if ans := h.waybackAnswer(ctx, r); ans != nil {
				return ans
			}
		}
	}
	body, status := originErrorResponse(r.u, res, rawBody, time.Now())
	body["via"] = via
	if len(res.Trace) > 0 {
		body["trace"] = res.Trace
	}
	if r.req.interactSpec != nil {
		if res.SessionID != "" {
			body["_backendSessionId"] = res.SessionID
		}
		if len(res.ActionResults) > 0 {
			body["actionResults"] = res.ActionResults
		}
	}
	outcome := fmt.Sprint(body["outcome"])
	return &scrapeAnswer{body: body, via: via, status: status, problem: firstNonEmpty(outcome, res.Problem), outcome: outcome}
}

// noBrowserAnswer answers for a page that only a browser can read when there is none here. A hub that handed this node
// the request gets the code for "try another node", since another one may have a browser.
func noBrowserAnswer(ctx context.Context, via string) *scrapeAnswer {
	code := "browser_worker_required"
	if _, relayed := relayCallerOf(ctx); relayed {
		code = "relay_node_busy"
	}
	return &scrapeAnswer{
		body: map[string]any{"ok": false, "error": code, "via": via, "message": nodecall.NoBrowser},
		via:  via, status: http.StatusServiceUnavailable, problem: code,
	}
}

// termsRefusal answers for a page whose owner does not allow this use (Content-Signal) or wants payment for it (402).
// It returns nil for any other page.
func termsRefusal(u string, res crawl.Result, rawBody, via string) *scrapeAnswer {
	var out map[string]any
	status, outcome := 0, ""
	switch {
	case hasContentSignalDisallowed(res):
		status, outcome = http.StatusUnavailableForLegalReasons, "content_signal_disallowed"
		problem := firstNonEmpty(res.Problem, "the site's Content-Signal says ai-input=no")
		out = map[string]any{"problem": problem, "blockedReason": "content-signal", "blocked": map[string]any{"reason": "content-signal", "retryable": false}}
	case res.Status == http.StatusPaymentRequired || res.Outcome == "payment_required":
		status, outcome = http.StatusPaymentRequired, "payment_required"
		blocked := map[string]any{"reason": "payment_required", "retryable": false, "terms": map[string]any{}}
		headers := mergeLowerHeaders(res.ResponseHeaders, res.PaymentHeaders)
		if parsed := jobs.ParseX402PaymentTerms(http.StatusPaymentRequired, headers, rawBody, hostOfURL(u)); parsed != nil {
			blocked["terms"] = parsed.Terms
			if parsed.Price != "" {
				blocked["price"] = parsed.Price
			}
		}
		out = map[string]any{"blockedReason": "payment_required", "blocked": blocked}
	default:
		return nil
	}
	out["ok"], out["url"], out["status"], out["outcome"] = false, u, status, outcome
	if res.SessionID != "" {
		out["_backendSessionId"] = res.SessionID
	}
	if len(res.Trace) > 0 {
		out["trace"] = res.Trace
	}
	return &scrapeAnswer{body: out, via: via, status: status, problem: outcome, outcome: outcome}
}

// largeTextScrapeOutput answers a scrape of a text or data file the hub keeps as an artifact set: its start, and the
// ID to read and search the rest. Offsets count in the stored text.
func largeTextScrapeOutput(u string, res crawl.Result, start, via string, maxChars int) map[string]any {
	set := res.ArtifactSet
	next := len(start)
	if maxChars > 0 && maxChars < next {
		for next = maxChars; next > 0 && !utf8.RuneStart(start[next]); next-- {
		}
	}
	md := start[:next]
	if res.ContentSource == "origin-markdown" || extract.IsRawMarkdownTextReply(firstNonEmpty(res.FinalURL, res.URL, u), res.ContentType) {
		md = extract.NormalizeMarkdownFencesAndHTML(md)
	}
	md = extract.SanitizeScrapedMarkdown(md)
	out := map[string]any{
		"ok": true, "cached": false, "url": u, "finalUrl": firstNonEmpty(res.FinalURL, res.URL, u), "via": via,
		"status": res.Status, "outcome": res.Outcome, "rendered": false, "timing": res.Timing,
		"markdown": md, "text": md, "metadata": map[string]any{"sourceURL": u, "contentType": res.ContentType},
		"contentSha256": set.ContentSHA256, "artifactId": set.ID, "artifactSet": set,
		"truncated": true, "totalChars": set.Bytes, "nextOffset": next, "remainingChars": set.Bytes - next,
		"nextCall": map[string]any{
			"tool":      "read_artifact",
			"arguments": map[string]any{"artifactId": set.ID, "offset": next},
		},
		"warnings": []string{fetchtool.LargeTextHint + " Other formats and filters were not applied."},
	}
	if len(res.Trace) > 0 {
		out["trace"] = res.Trace
	}
	return out
}

// buildExtractedScrapeOutput makes the answer of a fetched page: an HTML page with the sources that belong to it, a data
// or PDF document, or the reading of a node that kept a large body to itself.
func (h *RouteHandler) buildExtractedScrapeOutput(
	ctx context.Context, u string, res crawl.Result, rawBody, via string, opts scrapeOptions, req ScrapeRequest, hdr http.Header, ownerID string,
) (map[string]any, answerSource, string, string) {
	finalURL := firstNonEmpty(res.FinalURL, res.URL, u)
	run := scrapeRun{req: req, opts: opts, u: u, hdr: hdr, ownerID: ownerID, respectRobots: req.respectsRobots()}
	_, relayed := relayCallerOf(ctx)
	companion := res.Llms != nil && res.Llms.UsedCompanionMd
	rawMarkdownText := extract.IsRawMarkdownTextReply(finalURL, res.ContentType)
	if res.ContentSource == "origin-markdown" || companion || rawMarkdownText {
		srcMD := res.Markdown
		if srcMD == "" && rawMarkdownText {
			srcMD = rawBody
		}
		if srcMD != "" {
			title, description, body := extract.OriginMarkdown(srcMD)
			res.Markdown = body
			res.Text = body
			res.Title = firstNonEmpty(res.Title, title, extract.FirstMarkdownH1Title(body))
			res.Description = firstNonEmpty(res.Description, description)
		}
	}
	isHTML := docformat.LooksLikeHTML(rawBody, res.ContentType) && res.ContentSource != "origin-markdown" && !rawMarkdownText
	isPDF := isPDFReply(res, finalURL) && !isHTML
	if isPDF || (opts.wantsRawBytes() && !utf8.ValidString(rawBody)) {
		rawBody = "" // bytes, not a page to read
	}
	contentSHA := ""
	if rawBody != "" {
		contentSHA = sha256HexStr(rawBody)
	}

	in := scrapeEnvelopeInput{URL: u, Via: via, IncludeHTML: opts.wants("html", "rawHtml")}
	var page *pageReading
	var dataDoc *docformat.Doc
	var ocrReport any
	var live bool
	records, branding, extractorID := res.Records, res.Branding, res.ExtractorID
	pdfEngine, pdfText := res.PDFEngine, res.Markdown
	if isHTML && rawBody != "" {
		page = h.readHTMLPage(ctx, run, res, rawBody, finalURL)
		res, rawBody, finalURL = page.res, page.raw, page.finalURL
		page.describe(&in)
		if found, fromAPI := page.records(); len(found) > 0 {
			records, live = found, fromAPI
		}
		extractorID = firstNonEmpty(page.extractorID(), extractorID)
		if branding == nil {
			branding = &page.doc.Branding
		}
		if res.Outcome == classify.OutcomeOK {
			in.RenderedVia = page.renderedVia
		}
	} else {
		if rawBody != "" {
			dataDoc = readDataDocument(rawBody, res.ContentType, finalURL, opts)
		}
		describeNodeReading(&in, res, dataDoc, rawBody, finalURL, opts)
		if companion {
			in.AlternateURL = res.Llms.CompanionMdURL
		}
	}
	if isPDF && res.Outcome == classify.OutcomeOK && opts.pdf.ocr == ocrAuto && run.respectRobots && req.interactSpec == nil && isScannedPDF(in.Markdown) {
		if text, _ := h.readPDFWithOCR(ctx, finalURL, ocrAuto, run); text != nil && visibleChars(text.Markdown) > visibleChars(in.Markdown) {
			in.Markdown = extract.SanitizeScrapedMarkdown(text.Markdown)
			in.Text, in.Via, pdfEngine, pdfText, ocrReport = in.Markdown, text.Via, text.Engine, in.Markdown, text.Report
		}
	}
	if page == nil || page.mayUseOutsideRenderer() {
		if pref, use := h.shouldUseSpaFallback(req, res, rawBody, in.Markdown); use {
			if md, title, provider, ok := h.callExternalSpaFallback(ctx, u, pref); ok {
				in.Markdown, in.Text, in.Via, in.RenderedVia, in.ContentSource = md, md, "spa-fallback:"+provider, provider, ""
				in.Title = firstNonEmpty(title, in.Title)
			}
		}
	}
	if len(records) == 0 && opts.wants("records") && isHTML && !extract.IsSiteSpecificExtractorID(extractorID) {
		records = extract.ListRecordsToMaps(extract.ExtractListRecords(rawBody, finalURL))
	}

	in.FinalURL, in.Status, in.RawBody, in.ContentType, in.Rendered = finalURL, res.Status, rawBody, res.ContentType, res.Rendered
	originFresh := freshnessFromHeaders(res.ETag, res.LastModified, res.ResponseHeaders)
	in.ETag, in.LastModified, in.CacheControl, in.UpstreamCacheStatus, in.Age =
		originFresh.etag, originFresh.lastModified, originFresh.cacheControl, originFresh.upstreamCacheStatus, originFresh.age
	usedCompanion := (page == nil && companion) || (page != nil && page.altKind == "companion_markdown" && page.altMarkdown != "")
	switch {
	case usedCompanion:
		in.SourceUsed = "companion_markdown"
		in.OriginContentType = res.ContentType
		in.OriginSHA256 = contentSHA
		in.OriginETag = originFresh.etag
		in.OriginLastModified = originFresh.lastModified
		if page != nil {
			in.SourceURL = page.altURL
			in.ContentType = firstNonEmpty(page.altContentType, "text/markdown; charset=utf-8")
			in.CompanionSHA256 = firstNonEmpty(page.altSHA256, sha256HexStr(in.Markdown))
			in.ETag = extract.SanitizeScrapedMetadataField(page.altETag, 256)
			in.LastModified = extract.SanitizeScrapedMetadataField(page.altLastModified, 256)
			in.CacheControl = extract.SanitizeScrapedMetadataField(page.altCacheControl, 256)
			in.UpstreamCacheStatus = extract.SanitizeScrapedMetadataField(page.altUpstreamCacheStatus, 256)
			in.Age = extract.SanitizeScrapedMetadataField(page.altAge, 64)
		} else {
			in.SourceURL = res.Llms.CompanionMdURL
			in.ContentType = firstNonEmpty(res.Llms.CompanionContentType, "text/markdown; charset=utf-8")
			in.CompanionSHA256 = firstNonEmpty(res.Llms.CompanionSHA256, sha256HexStr(in.Markdown))
			in.ETag = extract.SanitizeScrapedMetadataField(res.Llms.CompanionETag, 256)
			in.LastModified = extract.SanitizeScrapedMetadataField(res.Llms.CompanionLastModified, 256)
			in.CacheControl = extract.SanitizeScrapedMetadataField(res.Llms.CompanionCacheControl, 256)
			in.UpstreamCacheStatus = extract.SanitizeScrapedMetadataField(res.Llms.CompanionCacheStatus, 256)
			in.Age = extract.SanitizeScrapedMetadataField(res.Llms.CompanionAge, 64)
		}
		contentSHA = in.CompanionSHA256
	case res.ContentSource == "origin-markdown":
		in.SourceUsed = "negotiated_markdown"
		in.SourceURL = finalURL
	case in.AlternateURL != "":
		in.SourceUsed = "adapter_twin"
		in.SourceURL = in.AlternateURL
	case isHTML:
		in.SourceUsed = "origin_html"
		in.SourceURL = finalURL
	default:
		in.SourceUsed = "origin_document"
		in.SourceURL = finalURL
	}
	if !usedCompanion {
		staleCompSHA := ""
		if page != nil && page.staleAltSHA256 != "" {
			staleCompSHA = page.staleAltSHA256
		} else if res.Llms != nil && res.Llms.CompanionStale {
			staleCompSHA = res.Llms.CompanionSHA256
		}
		if staleCompSHA != "" {
			in.OriginSHA256 = contentSHA
			in.CompanionSHA256 = staleCompSHA
		}
	}
	if isPDF { // a node names the Markdown it made of the file
		in.ContentType = "application/pdf"
		in.Title = firstNonEmpty(in.Title, extract.ExtractPDFTitle(in.Markdown, finalURL))
		if contentSHA == "" {
			if res.Artifact != nil && res.Artifact.ContentSHA256 != "" {
				contentSHA = res.Artifact.ContentSHA256
			} else if in.Markdown != "" {
				contentSHA = sha256HexStr(in.Markdown)
			}
		}
	}
	in.Text = firstNonEmpty(in.Text, in.Markdown)
	in.InteractNavigated = req.interactSpec != nil && slices.ContainsFunc(res.ActionResults, func(a browser.ActionResult) bool { return a.URLChanged })
	out := h.scrapeEnvelope(in)
	if !usedCompanion && res.Llms != nil && res.Llms.CompanionStale && (page == nil || page.staleAltSHA256 == "") {
		addScrapeWarnings(out, fmt.Sprintf("companion Markdown (%s, Last-Modified %s) is older than origin HTML (Last-Modified %s); served live origin HTML instead",
			res.Llms.CompanionMdURL, res.Llms.CompanionLastModified, originFresh.lastModified))
	}
	if contentSHA != "" {
		out["contentSha256"] = contentSHA
	}
	if page != nil {
		page.addFields(out)
	}
	if len(rawBody) > extract.MaxHTMLBytes && in.Markdown != "" && (isHTML || dataDoc == nil && strings.Contains(strings.ToLower(res.ContentType), "xml")) {
		addSourceCut(out, len(rawBody))
	} else if rawBody == "" && res.SourceTruncated { // the node sent the text of the page, not the page
		addSourceCut(out, res.Bytes)
	}
	if len(records) > 0 && (req.interactSpec == nil || opts.wants("records")) {
		out["records"] = extract.EncodeRecordURLs(records)
	}
	if branding != nil {
		out["branding"] = withNamedFonts(*branding)
	}
	if len(opts.attributes) > 0 && isHTML {
		out["attributes"] = map[string]any{"items": extract.ExtractHTMLAttributesBySelectors(rawBody, opts.attributes)}
	}
	if extractorID != "" {
		out["extractorId"] = extractorID
	}
	if pdfEngine != "" {
		out["pdfEngine"] = pdfEngine
	}
	if ocrReport != nil {
		out["ocr"] = ocrReport
	}
	if !isPDF {
		if site := detectedSite(siteToDetect(finalURL, rawBody, res), extractorID, false); site != nil {
			out["detected"] = site
			if res.Status >= http.StatusOK && res.Status < http.StatusMultipleChoices && strField(site["platform"]) == "shopify" {
				h.rememberShopifyURL(finalURL)
			}
		}
	}
	addScreenshot(out, res)
	if meta, ok := out["metadata"].(map[string]any); ok && (res.Rendered || res.BlockedTrackers != nil) {
		blocked := 0
		if res.BlockedTrackers != nil {
			blocked = *res.BlockedTrackers
		}
		meta["blockedTrackers"] = blocked
	}
	src := answerSource{rawBody: rawBody}
	if dataDoc != nil && dataDoc.Records != nil {
		src.recordChunks = dataDoc.Records.Chunks
		out["chunks"], out["recordCount"], out["totalRecords"] = src.recordChunks, dataDoc.Records.MatchedRecords, dataDoc.Records.TotalRecords
	}
	addInteraction(out, res, rawBody, req, opts)
	if res.Outcome != classify.OutcomeOK && in.RenderedVia == "" {
		return out, src, "", in.Via // the caller answers with the error
	}
	doc := extract.ExtractedDocumentFull{
		Title: in.Title, Description: in.Description, Markdown: in.Markdown, Text: in.Text, Language: in.Language, CanonicalURL: firstNonEmpty(in.CanonicalURL, finalURL),
		Favicon: in.Favicon, Records: records, Links: in.Links, Images: in.Images, Author: in.Author, PublishedTime: in.PublishedTime, SiteName: in.SiteName,
		Branding: extract.BrandingProfile{Title: in.Title, Description: in.Description, CanonicalURL: firstNonEmpty(in.CanonicalURL, finalURL)},
	}
	if branding != nil {
		doc.Branding = *branding
	}
	addDerivedFormats(out, pageContent{rawBody: rawBody, doc: doc, liveRecords: live, jsonObject: jsonObjectOf(dataDoc, rawBody)}, opts)
	if opts.wants("json") {
		addJSONText(out, rawBody, res.ContentType, dataDoc != nil && (dataDoc.Kind == docformat.KindJSON || dataDoc.Records != nil), opts)
	}
	if opts.wants("rawBase64") {
		addRawBase64(out, res, relayed)
	}
	if isPDF {
		addPDFPages(out, pdfText, finalURL, opts)
	}
	h.addLlmsTxt(ctx, out, res, run)
	originETag := firstNonEmpty(res.ETag, lowerHeadersMap(res.ResponseHeaders)["etag"])
	if page != nil {
		hasLiveSource := slices.ContainsFunc(page.sources(), func(s *pageSource) bool { return s.live })
		if hasLiveSource || (!usedCompanion && len(page.sources()) > 0) {
			originETag = "" // the page can stay the same while the source changes
		}
		if req.CheckPromptInjection {
			src.hiddenText = page.hiddenText()
		}
	}
	return out, src, originETag, in.Via
}

// describeNodeReading fills in what a node, or the formatter of a data document, read from a body that is not an HTML page
// at hand.
func describeNodeReading(in *scrapeEnvelopeInput, res crawl.Result, dataDoc *docformat.Doc, rawBody, finalURL string, opts scrapeOptions) {
	in.Markdown, _, _, _, _ = extract.FinalizeScrapedMarkdown(strings.ReplaceAll(res.Markdown, "\f", ""), finalURL, extract.FullExtractOptions{IncludeImages: opts.includeImages})
	in.Text, _, _, _, _ = extract.FinalizeScrapedMarkdown(strings.ReplaceAll(res.Text, "\f", ""), finalURL, extract.FullExtractOptions{IncludeImages: opts.includeImages})
	in.Title, in.Description, in.Language, in.CanonicalURL, in.Favicon = res.Title, res.Description, res.Language, res.CanonicalURL, res.Favicon
	in.Author, in.PublishedTime, in.ModifiedTime, in.SiteName = res.Author, res.PublishedTime, res.ModifiedTime, res.SiteName
	in.Links, in.Images, in.ContentSource = res.Links, res.Images, res.ContentSource
	if in.Markdown != "" || rawBody == "" || res.Outcome == classify.OutcomeChallenge {
		return
	}
	if dataDoc != nil && !opts.scoped() {
		in.Markdown = extract.SanitizeScrapedMarkdown(dataDoc.Markdown)
		in.Title, in.Description = firstNonEmpty(in.Title, dataDoc.Title), firstNonEmpty(in.Description, dataDoc.Description)
		return
	}
	doc := extract.ExtractHTMLDocumentFull(rawBody, extract.FullExtractOptions{
		BaseURL: finalURL, OnlyMainContent: opts.onlyMain, IncludeImages: opts.includeImages, IncludeTags: opts.includeTags, ExcludeTags: opts.excludeTags,
	})
	in.Markdown = extract.SanitizeScrapedMarkdown(doc.Markdown)
	if in.Markdown == "" && doc.Title == "" && !strings.Contains(rawBody, "<") {
		in.Markdown = extract.SanitizeScrapedMarkdown(rawBody)
	}
	in.Text = firstNonEmpty(extract.SanitizeScrapedMarkdown(doc.Text), in.Markdown)
	in.Title, in.Description = firstNonEmpty(in.Title, doc.Title), firstNonEmpty(in.Description, doc.Description)
	if len(in.Links) == 0 {
		in.Links = doc.Links
	}
	if len(in.Images) == 0 {
		in.Images = doc.Images
	}
}

// addInteraction adds what the actions on a page returned, and what stopped it.
func addInteraction(out map[string]any, res crawl.Result, rawBody string, req ScrapeRequest, opts scrapeOptions) {
	if req.interactSpec != nil {
		addTranscript(out, rawBody, opts)
		if req.interactSpec.IncludeScreenshots {
			if capped := browser.CapActionScreenshots(res.ActionScreenshots); len(capped) > 0 {
				out["actionScreenshots"] = capped
			}
		}
	}
	if len(res.ActionResults) > 0 {
		out["actionResults"] = res.ActionResults
	}
	if res.SessionID != "" {
		out["_backendSessionId"] = res.SessionID
	}
	if res.BlockedReason != "" {
		out["blockedReason"] = res.BlockedReason
		out["blocked"] = map[string]any{"reason": res.BlockedReason, "retryable": false}
	}
}

// siteToDetect is what tells the software of a site: its HTML, or Markdown it sent in place of it, and the headers.
func siteToDetect(finalURL, rawBody string, res crawl.Result) extract.DetectSiteFrameworkParams {
	p := extract.DetectSiteFrameworkParams{URL: finalURL, Headers: res.ResponseHeaders}
	switch {
	case strings.Contains(strings.ToLower(res.ContentType), "markdown"):
		p.Body, p.ContentSource = rawBody, "origin-markdown"
	case docformat.LooksLikeHTML(rawBody, res.ContentType):
		p.Body, p.ContentSource = rawBody, "html"
	}
	return p
}

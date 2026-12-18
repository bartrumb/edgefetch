package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bartrumb/edgefetch/v2/internal/browser"
	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/docformat"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/jobs"
	"github.com/bartrumb/edgefetch/v2/internal/otel"
)

const (
	maxScrapeBodyBytes    = 1 << 20   // 1 MiB
	maxIngestTabBodyBytes = 4_000_000 // 4 MB (`T2-A6`: 4_200_000 -> 413)
)

// ScrapeRequest models `POST /v1/scrape` parameters.
type ScrapeRequest struct {
	URL             string                   `json:"url"`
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
	NoCache   bool `json:"noCache,omitempty"`
	Ephemeral bool `json:"ephemeral,omitempty"`

	skipRouteSpan  bool
	withJobPosting bool // adds the job posting found in the page
	withoutTwin    bool // skips the adapter twin: its API was asked already
	interactSpec   *crawl.InteractSpec
	offset         int // where in the Markdown the answer starts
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
	body, via, status := h.ExecuteScrape(r.Context(), req, r.Header, p.EffectiveOwnerID())
	if via != "" {
		w.Header().Set("X-Crawler-Via", via)
	}
	if etag, ok := body["_etag"].(string); ok && etag != "" {
		w.Header().Set("ETag", etag)
		delete(body, "_etag")
	}
	if status == http.StatusNotModified {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	writeJSON(w, status, body)
}

// ExecuteScrape performs a single-URL scrape with cache, twin pre-fetch, raw HTML extraction, Content-Signal/x402 gates, SPA fallback, and artifact slicing.
func (h *RouteHandler) ExecuteScrape(ctx context.Context, req ScrapeRequest, hdr http.Header, ownerID string) (outBody map[string]any, outVia string, outStatus int) {
	started := time.Now()
	u := strings.TrimSpace(req.URL)
	// Wayback replay links fetch the raw archived page (`id_`) instead of the script-heavy replay shell.
	if raw, ok := extract.WaybackRawSnapshotURL(u); ok {
		u = raw
	}
	var span *otel.ActiveSpan
	if !req.skipRouteSpan {
		ctx, span, _ = otel.StartChildSpan(ctx, h.deps.OtelExporter, "edgefetch.scrape", 1, map[string]any{
			"url.full": otel.SanitizeURL(u),
		})
	}
	statusOut := http.StatusOK
	errMsg := ""
	defer func() {
		activePackSeq := extract.ActiveAdapterPackSeq()
		if outBody != nil {
			if _, hasSeq := outBody["packSeq"]; !hasSeq {
				outBody["packSeq"] = activePackSeq
			}
			if activePackSeq > 0 {
				curTrace, _ := outBody["trace"].([]crawl.TraceStep)
				outBody["trace"] = crawl.AppendAdapterPackTraceStep(curTrace, activePackSeq)
			}
		}
		if span != nil {
			span.SetAttribute("edgefetch.pack_seq", int64(activePackSeq))
			span.SetAttribute("http.response.status_code", statusOut)
			span.End(statusOut >= 200 && statusOut < 400, errMsg)
		}
	}()

	if payloadHasCallerCookies(map[string]any{"cookies": req.Cookies, "headers": req.Headers}) {
		statusOut = http.StatusBadRequest
		errMsg = "session_cookies_not_supported"
		return sessionCookiesRefused(), "hub", statusOut
	}
	opts := req.options()
	if req.MaxChars <= 0 {
		req.MaxChars = req.DefaultMaxChars
	}
	if isPrivateResult(ownerID, req.Visibility, req.Headers) {
		req.Visibility = "private"
		defer func() {
			if outBody != nil {
				outBody["visibility"] = "private"
			}
		}()
	}
	if len(req.Actions) > browser.MaxInteractActions || (req.interactSpec != nil && len(req.interactSpec.Actions) > browser.MaxInteractActions) {
		statusOut = http.StatusBadRequest
		errMsg = "too_many_actions"
		return map[string]any{"ok": false, "error": "too_many_actions", "message": fmt.Sprintf("actions exceeds maximum of %d", browser.MaxInteractActions), "via": "hub"}, "hub", statusOut
	}
	isResumedInteract := u == "" && req.interactSpec != nil && strings.TrimSpace(req.interactSpec.SessionID) != ""
	respectRobots := true
	if req.RespectRobots != nil {
		respectRobots = *req.RespectRobots
	} else if req.Robots != nil {
		respectRobots = *req.Robots
	}
	if !isResumedInteract {
		if reason, msg := validateTargetURL(u, h.allowURL); reason != "" {
			statusOut = http.StatusBadRequest
			errMsg = reason
			return map[string]any{"ok": false, "error": "invalid_url", "message": msg, "via": "hub"}, "hub", statusOut
		}
		if !respectRobots && !IsRobotBypassedHost(u, h.effectiveRobotsBypassHosts()) {
			statusOut = http.StatusBadRequest
			errMsg = "robots_required"
			host := hostOfURL(u)
			msg := fmt.Sprintf("request 0: disabling robots.txt is not permitted for host %q", host)
			if host != "" && extract.ResolveAdapterPolicyForURL("https://"+host+"/").StrictRobots {
				msg = fmt.Sprintf("request 0: disabling robots.txt is not permitted for strict-robots host %q", host)
			}
			return map[string]any{"ok": false, "error": "robots_required", "message": msg, "via": "hub"}, "hub", statusOut
		}
	} else if !respectRobots {
		statusOut = http.StatusBadRequest
		errMsg = "robots_required"
		return map[string]any{"ok": false, "error": "robots_required", "message": "request 0: disabling robots.txt is not permitted on interact sessions", "via": "hub"}, "hub", statusOut
	}
	askedFormats := opts.formats
	cacheable := req.mayCache(opts) && respectRobots && (req.Query == "" || !wantsWholePage(ctx))

	var maxAgeMs int64
	if req.MaxAgeMs != nil {
		maxAgeMs = *req.MaxAgeMs
	} else if req.MaxAge > 0 {
		maxAgeMs = req.MaxAge
	}
	if req.NoCache {
		maxAgeMs = 0
	}
	if cacheable && maxAgeMs > 0 {
		ifNoneMatch := ""
		if hdr != nil {
			ifNoneMatch = strings.TrimSpace(hdr.Get("If-None-Match"))
		}
		if hit, cStatus, cVia := h.checkScrapeCache(ctx, req.cacheURL(u, opts), ownerID, maxAgeMs, ifNoneMatch); cStatus != 0 {
			statusOut = cStatus
			if hit != nil && cStatus == http.StatusOK {
				keepPage(ctx, hit, false)
				h.cutToMaxChars(ctx, hit, req, ownerID)
				projectScrapeFormats(hit, askedFormats)
			}
			return hit, cVia, cStatus
		}
	}

	var revalPayload map[string]any
	var revalETag string
	if cacheable && !req.NoCache && req.MaxAgeMs != nil && *req.MaxAgeMs == 0 {
		revalPayload, revalETag = h.peekScrapeCacheForRevalidation(ctx, req.cacheURL(u, opts), ownerID)
	}

	// Text and data files over the byte cap are kept as artifact sets, except for a private scrape, which stores nothing.
	if respectRobots && strings.TrimSpace(req.Visibility) != "private" && !req.Ephemeral {
		ctx = withSetOwner(ctx, ownerID)
	}

	kind := classify.KindScrape
	interactSpec := req.interactSpec
	if interactSpec == nil && len(req.Actions) > 0 {
		interactSpec = &crawl.InteractSpec{Actions: req.Actions}
	}
	if interactSpec != nil {
		kind = classify.KindRender
	} else if req.RenderMode == "always" || opts.wantScreenshot || req.Mobile {
		kind = classify.KindRender
	}

	if respectRobots && kind == classify.KindScrape && revalETag == "" && !opts.needsPage() && !req.withoutTwin {
		twinOut, twinVia, twinOK := h.tryPreFetchTwin(ctx, u, req, hdr, ownerID)
		if !twinOK && twinOut != nil { // a bot challenge on the page's own host, or an entry that does not exist
			statusOut = http.StatusForbidden
			errMsg = fmt.Sprint(twinOut["outcome"])
			if errMsg == string(classify.OutcomeNotFound) {
				statusOut = http.StatusUnprocessableEntity
			}
			if span != nil {
				span.SetAttribute("crawler.outcome", errMsg)
			}
			return twinOut, twinVia, statusOut
		}
		if twinOK && twinOut["ok"] != true { // refused by the prompt injection check
			statusOut = http.StatusForbidden
			errMsg = strField(twinOut["error"])
			return twinOut, twinVia, statusOut
		}
		if twinOK {
			if span != nil {
				span.SetAttribute("edgefetch.adapter_id", fmt.Sprint(twinOut["extractorId"]))
				span.SetAttribute("crawler.outcome", "ok")
			}
			projectScrapeFormats(twinOut, askedFormats)
			return twinOut, twinVia, http.StatusOK
		}
	}

	if h.deps.DispatchFetch == nil {
		statusOut = http.StatusServiceUnavailable
		errMsg = "dispatch_not_configured"
		return map[string]any{"ok": false, "error": "hub_unavailable"}, "hub", statusOut
	}

	call := crawl.FetchCall{
		MaxSeconds: defaultScrapeSeconds,
		Options:    crawl.Options{Concurrency: 1, IncludeBody: true, RespectRobots: crawl.Bool(respectRobots), DiscoverLlms: crawl.Bool(true)},
		Requests: []crawl.Request{{
			ID: "scrape-1", URL: u, Kind: kind, IfNoneMatch: revalETag,
			DiscoverLlms: crawl.Bool(true), Query: req.Query, RenderMode: req.RenderMode, Mobile: req.Mobile, Interact: interactSpec,
			StoreLarge: interactSpec == nil,
		}},
	}
	opts.applyTo(&call, req)

	reply, via, dStatus, err := h.deps.DispatchFetch(ctx, call, req.Target, req.Site, hdr)
	if err != nil {
		statusOut = firstPositiveStatus(dStatus, http.StatusServiceUnavailable)
		errMsg = err.Error()
		return map[string]any{"ok": false, "error": "hub_unavailable", "message": err.Error()}, via, statusOut
	}
	if len(reply.Results) == 0 {
		statusOut = http.StatusBadGateway
		errMsg = "empty_reply"
		return map[string]any{"ok": false, "error": "empty_reply"}, via, statusOut
	}
	markChallengeResults(&reply)
	res := reply.Results[0]
	if bypassHost := crawl.RobotsBypassHostFromTrace(res.Trace); bypassHost != "" && span != nil {
		span.SetAttribute("edgefetch.robots.bypassed", true)
		span.SetAttribute("edgefetch.robots.bypass_host", bypassHost)
	}
	if res.Status == http.StatusNotModified && revalPayload != nil {
		cp := cloneMap(revalPayload)
		delete(cp, "_originEtag")
		cp["ok"] = true
		cp["cached"] = true
		cp["revalidated"] = true
		cp["status"] = http.StatusOK
		cp["via"] = "cache:r2-d1"
		keepPage(ctx, cp, false)
		h.cutToMaxChars(ctx, cp, req, ownerID)
		projectScrapeFormats(cp, askedFormats)
		return cp, "cache:r2-d1", http.StatusOK
	}
	rawBody := decodeReplyBodyString(res)

	if hasContentSignalDisallowed(res) {
		statusOut = http.StatusUnavailableForLegalReasons
		errMsg = "content_signal_disallowed"
		if span != nil {
			span.SetAttribute("crawler.outcome", "content_signal_disallowed")
		}
		csOut := map[string]any{
			"ok": false, "url": u, "status": http.StatusUnavailableForLegalReasons,
			"outcome": "content_signal_disallowed", "blockedReason": "content-signal",
			"blocked": map[string]any{"reason": "content-signal", "retryable": false},
		}
		if res.SessionID != "" {
			csOut["_backendSessionId"] = res.SessionID
		}
		if len(res.Trace) > 0 {
			csOut["trace"] = res.Trace
		}
		return csOut, via, statusOut
	}

	if res.Status == http.StatusPaymentRequired || res.Outcome == "payment_required" {
		statusOut = http.StatusPaymentRequired
		errMsg = "payment_required"
		if span != nil {
			span.SetAttribute("crawler.outcome", "payment_required")
		}
		blockedObj := map[string]any{"reason": "payment_required", "retryable": false, "terms": map[string]any{}}
		hdrMap := mergeLowerHeaders(res.ResponseHeaders, res.PaymentHeaders)
		if parsed := jobs.ParseX402PaymentTerms(http.StatusPaymentRequired, hdrMap, rawBody, hostOfURL(u)); parsed != nil {
			blockedObj["terms"] = parsed.Terms
			if parsed.Price != "" {
				blockedObj["price"] = parsed.Price
			}
		}
		payOut := map[string]any{
			"ok": false, "url": u, "status": http.StatusPaymentRequired,
			"outcome": "payment_required", "blockedReason": "payment_required", "blocked": blockedObj,
		}
		if res.SessionID != "" {
			payOut["_backendSessionId"] = res.SessionID
		}
		if len(res.Trace) > 0 {
			payOut["trace"] = res.Trace
		}
		return payOut, via, statusOut
	}

	if res.ArtifactSet != nil && res.Truncated && res.Outcome == classify.OutcomeOK {
		out := largeTextScrapeOutput(u, res, rawBody, via, req.MaxChars)
		if span != nil {
			span.SetAttribute("crawler.outcome", string(res.Outcome))
		}
		projectScrapeFormats(out, askedFormats)
		return out, via, statusOut
	}

	out, finalVia := h.buildExtractedScrapeOutput(ctx, u, res, rawBody, via, opts, req, hdr, ownerID)
	if len(res.Trace) > 0 {
		out["trace"] = res.Trace
	}
	if h.deps.RecordHostTelemetry != nil {
		h.deps.RecordHostTelemetry(ctx, HostTelemetryEvent{
			Host: hostOfURL(u), URL: u, Status: res.Status, Outcome: string(res.Outcome),
			Via: finalVia, AdapterID: fmt.Sprint(out["extractorId"]), DurationMs: time.Since(started).Milliseconds(), TimestampMs: time.Now().UnixMilli(),
		})
	}
	// A failed fetch that the SPA fallback did not rescue gets the hub's error answer (originErrorResponse): an error
	// status (422, 429, 403, 502) and a compact body, instead of 200 with the error page's text as content.
	if res.Outcome != classify.OutcomeOK && out["renderedVia"] == nil {
		errBody, errStatus := originErrorResponse(u, res, rawBody, time.Now())
		errBody["via"] = finalVia
		if len(res.Trace) > 0 {
			errBody["trace"] = res.Trace
		}
		if req.interactSpec != nil && res.SessionID != "" {
			errBody["_backendSessionId"] = res.SessionID
		}
		statusOut = errStatus
		errMsg = firstNonEmpty(fmt.Sprint(errBody["outcome"]), res.Problem)
		if span != nil {
			span.SetAttribute("crawler.outcome", fmt.Sprint(errBody["outcome"]))
		}
		return errBody, finalVia, statusOut
	}
	if out["ok"] != true { // refused by the prompt injection check
		statusOut = http.StatusForbidden
		errMsg = strField(out["error"])
		return out, finalVia, statusOut
	}
	if span != nil {
		span.SetAttribute("crawler.outcome", string(res.Outcome))
	}
	if req.interactSpec == nil {
		delete(out, "_backendSessionId")
	}
	projectScrapeFormats(out, askedFormats)
	return out, finalVia, statusOut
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
	md := extract.SanitizeScrapedMarkdown(start[:next])
	out := map[string]any{
		"ok": true, "cached": false, "url": u, "finalUrl": firstNonEmpty(res.FinalURL, res.URL, u), "via": via,
		"status": res.Status, "outcome": res.Outcome, "rendered": false, "timing": res.Timing,
		"markdown": md, "text": md, "metadata": map[string]any{"sourceURL": u, "contentType": res.ContentType},
		"contentSha256": set.ContentSHA256, "artifactId": set.ID, "artifactSet": set,
		"truncated": true, "totalChars": set.Bytes, "nextOffset": next, "remainingChars": set.Bytes - next,
		"warnings": []string{mcpLargeTextHint + " Other formats and filters were not applied."},
	}
	if len(res.Trace) > 0 {
		out["trace"] = res.Trace
	}
	return out
}

// tryPreFetchTwin serves u from its adapter's twin. A non-nil body with ok=false is the final answer for a twin that met
// a bot challenge on the page's own host, or that said the entry does not exist.
func (h *RouteHandler) tryPreFetchTwin(ctx context.Context, u string, req ScrapeRequest, hdr http.Header, ownerID string) (map[string]any, string, bool) {
	if h.deps.DispatchFetch == nil {
		return nil, "", false
	}
	dispatch := func(fctx context.Context, call crawl.FetchCall) (crawl.FetchReply, string, error) {
		rep, via, _, err := h.deps.DispatchFetch(fctx, call, req.Target, req.Site, hdr)
		return rep, via, err
	}
	doc, ok := ResolvePreFetchTwin(ctx, u, h.allowURL, dispatch, h.deps.OtelExporter)
	if !ok {
		if doc != nil && (doc.Result.Outcome == classify.OutcomeChallenge || doc.Result.Outcome == classify.OutcomeNotFound) {
			body, _ := originErrorResponse(u, doc.Result, decodeReplyBodyString(doc.Result), time.Now())
			body["via"] = doc.Via
			body["extractorId"] = doc.AdapterID
			return body, doc.Via, false
		}
		return nil, "", false
	}
	out := map[string]any{
		"ok": true, "cached": false, "url": u, "finalUrl": doc.FinalURL, "via": doc.Via, "status": http.StatusOK, "outcome": classify.OutcomeOK,
		"extractorId": doc.AdapterID, "contentSource": "twin:" + doc.AdapterID,
		"title": doc.Title, "description": doc.Description, "markdown": doc.Markdown, "text": doc.Markdown,
		"links": doc.Links, "metadata": map[string]any{"title": doc.Title, "description": doc.Description, "sourceURL": u},
		"rendered": false, "timing": doc.Result.Timing,
	}
	if set := doc.Result.ArtifactSet; set != nil {
		out["artifactId"], out["artifactSet"] = set.ID, set
	}
	if doc.Author != "" {
		out["author"] = doc.Author
	}
	if doc.PublishedTime != "" {
		out["publishedTime"] = doc.PublishedTime
	}
	originETag := firstNonEmpty(doc.Result.ETag, lowerHeadersMap(doc.Result.ResponseHeaders)["etag"])
	return h.finishScrape(ctx, out, "", req, req.options(), u, ownerID, originETag), doc.Via, true
}

func (h *RouteHandler) buildExtractedScrapeOutput(
	ctx context.Context, u string, res crawl.Result, rawBody, via string, opts scrapeOptions, req ScrapeRequest, hdr http.Header, ownerID string,
) (map[string]any, string) {
	finalURL := firstNonEmpty(res.FinalURL, res.URL, u)
	if (len(opts.includeTags) > 0 || len(opts.excludeTags) > 0) && !res.ContentScopingApplied && docformat.LooksLikeHTML(rawBody, res.ContentType) {
		res.Markdown, res.Text = "", "" // the node read the whole page: read only the chosen parts of it here
	}
	if res.ContentSource == "origin-markdown" || (res.Llms != nil && res.Llms.UsedCompanionMd) {
		title, description, body := extract.OriginMarkdown(res.Markdown)
		res.Markdown = body
		res.Title, res.Description = firstNonEmpty(res.Title, title), firstNonEmpty(res.Description, description)
	}
	md := extract.SanitizeScrapedMarkdown(res.Markdown)
	txt := extract.SanitizeScrapedMarkdown(res.Text)
	title := extract.SanitizeScrapedMeta(res.Title)
	desc := extract.SanitizeScrapedMeta(res.Description)
	links := res.Links
	images := res.Images
	records := res.Records
	branding := res.Branding
	language, canonical := res.Language, res.CanonicalURL
	var hydrationOut, schemaOrgOut any
	extractorID := ""
	renderedVia := ""

	if rawBody != "" {
		htmlToMD := func(frag, base string) (string, []string) {
			ex := extract.ExtractHTMLDocumentFull(frag, extract.FullExtractOptions{BaseURL: base, OnlyMainContent: false})
			return ex.Markdown, ex.Links
		}
		if hyd := extract.RecoverSSRHydrationContent(rawBody, finalURL, htmlToMD); hyd != nil {
			hydrationOut = hyd
		}
		if so := extract.ExtractUniversalSchemaOrg(rawBody, finalURL, htmlToMD); so != nil && (so.PrimaryType != "" || len(so.Records) > 0 || len(so.Structured) > 0) {
			schemaOrgOut = so
		}
		if md == "" && res.Outcome != classify.OutcomeChallenge && !opts.scoped() {
			if wpURL := extract.DiscoverWordPressRestTwinURL(rawBody, finalURL, ""); wpURL != "" {
				if cmsMD, cmsTitle, ok := h.tryFetchCMSTwin(ctx, wpURL, finalURL, htmlToMD, req, hdr, "wordpress-rest"); ok {
					md, txt, title, extractorID = cmsMD, cmsMD, firstNonEmpty(cmsTitle, title), "wordpress-rest"
				}
			}
		}
		if md == "" {
			doc := extract.ExtractHTMLDocumentFull(rawBody, extract.FullExtractOptions{
				BaseURL: finalURL, OnlyMainContent: opts.onlyMain, IncludeImages: opts.includeImages,
				IncludeTags: opts.includeTags, ExcludeTags: opts.excludeTags,
			})
			if branding == nil {
				branding = &doc.Branding
			}
			md = extract.SanitizeScrapedMarkdown(doc.Markdown)
			if md == "" && hydrationOut != nil && !opts.scoped() {
				if hyd, ok := hydrationOut.(*extract.HydratedFrameworkStateResult); ok && strings.TrimSpace(hyd.Markdown) != "" {
					md = extract.SanitizeScrapedMarkdown(hyd.Markdown)
				}
			}
			if md == "" && doc.Title == "" && !strings.Contains(rawBody, "<") {
				md = extract.SanitizeScrapedMarkdown(rawBody)
			}
			txt = firstNonEmpty(extract.SanitizeScrapedMarkdown(doc.Text), md)
			title = firstNonEmpty(title, extract.SanitizeScrapedMeta(doc.Title))
			desc = firstNonEmpty(desc, extract.SanitizeScrapedMeta(doc.Description))
			if len(links) == 0 {
				links = doc.Links
			}
			if len(images) == 0 {
				images = doc.Images
			}
			language = firstNonEmpty(doc.Language, language)
			canonical = firstNonEmpty(doc.CanonicalURL, canonical)
			if doc.ExtractorID != "" {
				extractorID = doc.ExtractorID
			}
			if len(records) == 0 && len(doc.Records) > 0 {
				records = doc.Records
			}
		}
	}

	if spaPref, useSPA := h.shouldUseSpaFallback(req, res, rawBody, md); useSPA {
		if fbMD, fbTitle, fbProvider, ok := h.callExternalSpaFallback(ctx, u, spaPref); ok {
			md, txt, via, renderedVia = fbMD, fbMD, "spa-fallback:"+fbProvider, fbProvider
			if fbTitle != "" {
				title = fbTitle
			}
		}
	}

	if len(records) == 0 && opts.wants("records") && rawBody != "" && docformat.LooksLikeHTML(rawBody, res.ContentType) {
		if recs := extract.ListRecordsToMaps(extract.ExtractListRecords(rawBody, finalURL)); len(recs) > 0 {
			records = recs
		}
	}
	if txt == "" {
		txt = md
	}
	out := h.scrapeEnvelope(scrapeEnvelopeInput{
		URL: u, FinalURL: finalURL, Via: via, Status: res.Status, Title: title, Description: desc, Markdown: md, Text: txt,
		RawBody: rawBody, ContentType: res.ContentType, Favicon: res.Favicon, Language: language, CanonicalURL: canonical,
		ContentSource: res.ContentSource, RenderedVia: renderedVia, Rendered: res.Rendered, IncludeHTML: opts.wants("html", "rawHtml"),
		Links: links, Images: images,
	})
	if len(records) > 0 {
		out["records"] = records
	}
	if branding != nil {
		out["branding"] = branding
	}
	if req.withJobPosting && rawBody != "" {
		if jp := jobs.ExtractJobPostingJSONLD(rawBody, finalURL, md); jp != nil {
			out["jobPosting"] = jp
		}
	}
	if len(opts.attributes) > 0 && docformat.LooksLikeHTML(rawBody, res.ContentType) {
		out["attributes"] = extract.ExtractHTMLAttributesBySelectors(rawBody, opts.attributes)
	}
	if extractorID != "" {
		out["extractorId"] = extractorID
	}
	if hydrationOut != nil {
		out["hydration"] = hydrationOut
	}
	if schemaOrgOut != nil {
		out["schemaOrg"] = schemaOrgOut
	}
	if req.interactSpec != nil {
		addTranscript(out, rawBody, opts)
	}
	if len(res.ActionResults) > 0 {
		out["actionResults"] = res.ActionResults
	}
	if req.interactSpec != nil && req.interactSpec.IncludeScreenshots && len(res.ActionScreenshots) > 0 {
		if capped := browser.CapActionScreenshots(res.ActionScreenshots); len(capped) > 0 {
			out["actionScreenshots"] = capped
		}
	}
	if res.SessionID != "" {
		out["_backendSessionId"] = res.SessionID
	}
	if res.BlockedReason != "" {
		out["blockedReason"] = res.BlockedReason
		out["blocked"] = map[string]any{"reason": res.BlockedReason, "retryable": false}
	}
	originETag := firstNonEmpty(res.ETag, lowerHeadersMap(res.ResponseHeaders)["etag"])
	if res.Outcome != classify.OutcomeOK && renderedVia == "" {
		return out, via // the caller answers with the error
	}
	return h.finishScrape(ctx, out, rawBody, req, opts, u, ownerID, originETag), via
}

func (h *RouteHandler) tryFetchCMSTwin(ctx context.Context, twinURL, baseURL string, htmlToMD func(string, string) (string, []string), req ScrapeRequest, hdr http.Header, twinID string) (string, string, bool) {
	if tu, err := url.Parse(twinURL); err != nil || h.allowURL(tu) != nil || h.deps.DispatchFetch == nil {
		return "", "", false
	}
	tCtx, tSpan, _ := otel.StartChildSpan(ctx, h.deps.OtelExporter, "edgefetch.hub.twin", 1, map[string]any{
		"edgefetch.twin.candidate": twinID, "url.full": otel.SanitizeURL(twinURL),
	})
	rep, _, _, dErr := h.deps.DispatchFetch(tCtx, crawl.FetchCall{
		MaxSeconds: 20, Options: crawl.Options{Concurrency: 1, IncludeBody: true, RespectRobots: crawl.Bool(true)},
		Requests: []crawl.Request{{ID: "cms-1", URL: twinURL, Kind: classify.KindJSON, Accept: "application/json"}},
	}, req.Target, req.Site, hdr)
	if dErr != nil || len(rep.Results) == 0 || rep.Results[0].Status != http.StatusOK {
		tSpan.SetAttribute("edgefetch.twin.hit", false)
		tSpan.End(false, "cms_twin_miss")
		return "", "", false
	}
	doc := extract.FormatWordPressRestPostJSON(decodeReplyBodyString(rep.Results[0]), baseURL, htmlToMD)
	if doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		tSpan.SetAttribute("edgefetch.twin.hit", false)
		tSpan.End(false, "cms_format_failed")
		return "", "", false
	}
	tSpan.SetAttribute("edgefetch.adapter_id", twinID)
	tSpan.SetAttribute("edgefetch.twin.hit", true)
	tSpan.End(true, "")
	return extract.SanitizeScrapedMarkdown(doc.Markdown), extract.SanitizeScrapedMeta(doc.Title), true
}

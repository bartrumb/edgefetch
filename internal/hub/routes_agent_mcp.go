package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/agentloop"
	"github.com/bartrumb/edgefetch/v2/internal/callerinput"
	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/hostgaps"
	"github.com/bartrumb/edgefetch/v2/internal/hub/hubstore"
	"github.com/bartrumb/edgefetch/v2/internal/mcpfed"
	"github.com/bartrumb/edgefetch/v2/internal/otel"
	"github.com/bartrumb/edgefetch/v2/internal/politeness"
	"github.com/bartrumb/edgefetch/v2/internal/publichost"
	"github.com/bartrumb/edgefetch/v2/internal/tenant"
	"github.com/bartrumb/edgefetch/v2/internal/websearch"
)

// HandleAgent serves `POST /v1/agent` (JSON or `text/event-stream` SSE).
func (h *RouteHandler) HandleAgent(w http.ResponseWriter, r *http.Request) {
	p, ok := h.requireScope(w, r, "crawl:fetch")
	if !ok {
		return
	}
	payload, okBody := readV1JSON(w, r)
	if !okBody {
		return
	}
	if r.Header.Get("Cookie") != "" || r.Header.Get("Cookie2") != "" {
		writeJSON(w, http.StatusBadRequest, callerinput.CookiesRefused(callerinput.IsPrivate(payload, p.EffectiveOwnerID())))
		return
	}
	if payload["stream"] == true || strings.Contains(strings.ToLower(r.Header.Get("Accept")), "text/event-stream") {
		h.streamAgent(w, r, p, payload)
		return
	}
	out, status := h.ExecuteAgent(r.Context(), payload, r.Header, p, nil)
	writeJSON(w, status, out)
}

// streamAgent answers with the events of a run as it goes on. A call that is refused gets a plain answer.
func (h *RouteHandler) streamAgent(w http.ResponseWriter, r *http.Request, p AuthPrincipal, payload map[string]any) {
	flusher, _ := w.(http.Flusher)
	hasBegun := false
	emit := func(event string, data map[string]any) {
		if !hasBegun {
			hasBegun = true
			w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Connection", "keep-alive")
			w.WriteHeader(http.StatusOK)
		}
		b, _ := json.Marshal(data)
		_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b)
		if flusher != nil {
			flusher.Flush()
		}
	}
	out, status := h.ExecuteAgent(r.Context(), payload, r.Header, p, emit)
	if !hasBegun && status >= http.StatusBadRequest {
		writeJSON(w, status, out)
		return
	}
	emit("agent.completed", out)
}

// llmTransportFor wraps each outbound BYO-LLM HTTP call in child span `edgefetch.llm.turn` with zero API keys.
func (h *RouteHandler) llmTransportFor(parentCtx context.Context, cfg agentloop.ResolvedLLMConfig) agentloop.LLMTransportFunc {
	return func(ctx context.Context, req agentloop.LLMTransportRequest) (agentloop.LLMTransportResponse, error) {
		if ctx == nil {
			ctx = parentCtx
		}
		endpoint := cfg.BaseURL
		if req.HTTP != nil && req.HTTP.Endpoint != "" {
			endpoint = req.HTTP.Endpoint
		}
		tCtx, span, _ := otel.StartChildSpan(ctx, h.deps.OtelExporter, "edgefetch.llm.turn", 3, map[string]any{
			"gen_ai.system":        string(req.Provider),
			"gen_ai.request.model": firstNonEmpty(req.Model, cfg.Model),
			"url.full":             agentloop.RedactLLMURLForLog(endpoint),
		})
		if req.HTTP == nil || req.HTTP.Kind != "http" {
			span.End(false, "unsupported_llm_kind")
			return agentloop.LLMTransportResponse{}, fmt.Errorf("unsupported LLM transport kind")
		}
		pu, uErr := url.Parse(endpoint)
		if uErr != nil || pu.Host == "" {
			span.End(false, "bad_url")
			return agentloop.LLMTransportResponse{}, fmt.Errorf("invalid LLM endpoint")
		}
		if cfg.UseSafePublicFetch {
			if h.allowURL(pu) != nil {
				span.End(false, "ssrf_blocked")
				return agentloop.LLMTransportResponse{}, fmt.Errorf("disallowed LLM endpoint")
			}
		}
		httpReq, err := http.NewRequestWithContext(tCtx, firstNonEmpty(req.HTTP.Method, http.MethodPost), endpoint, strings.NewReader(req.HTTP.Body))
		if err != nil {
			span.End(false, "bad_request")
			return agentloop.LLMTransportResponse{}, fmt.Errorf("invalid LLM request")
		}
		for k, v := range req.HTTP.Headers {
			httpReq.Header.Set(k, v)
		}
		resp, err := h.safeOutboundClientFor(pu, !cfg.UseSafePublicFetch && (cfg.IsOfflineLocal || !h.deps.ForbidLoopbackMCP)).Do(httpReq)
		if err != nil {
			span.End(false, "transport_error")
			return agentloop.LLMTransportResponse{}, fmt.Errorf("LLM transport failed")
		}
		defer func() { _ = resp.Body.Close() }()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, agentloop.MaxLLMResponseBytes))
		span.SetAttribute("http.response.status_code", resp.StatusCode)
		span.End(resp.StatusCode >= 200 && resp.StatusCode < 300, "")
		return agentloop.LLMTransportResponse{Status: resp.StatusCode, Body: b}, nil
	}
}

func (h *RouteHandler) HandleAgentByID(w http.ResponseWriter, r *http.Request, id string) {
	_, span, _ := otel.StartChildSpan(r.Context(), h.deps.OtelExporter, "edgefetch.agent", 1, nil)
	defer span.End(true, "")
	if r.Method == http.MethodGet {
		p, ok := h.requireScope(w, r, "crawl:read")
		if !ok {
			return
		}
		rec, found := h.agentRun(r.Context(), id, p.EffectiveOwnerID())
		if !found {
			writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "agent_not_found"})
			return
		}
		writeJSON(w, http.StatusOK, agentloop.FormatPublicAgentResponse(*rec, false))
		return
	}
	if r.Method == http.MethodDelete {
		p, ok := h.requireScope(w, r, "crawl:fetch")
		if !ok {
			return
		}
		okCancel := h.cancelJob(r.Context(), "agent", id, p.EffectiveOwnerID())
		if !okCancel {
			writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "agent_not_found"})
			return
		}
		status := jobCancelled
		if rec, found := h.getJob(r.Context(), "agent", id, p.EffectiveOwnerID()); found && rec.Status != "" {
			status = rec.Status
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id, "status": status})
		return
	}
	writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method_not_allowed"})
}

func (h *RouteHandler) HandleAgentTrace(w http.ResponseWriter, r *http.Request, id string) {
	p, ok := h.requireScope(w, r, "crawl:read")
	if !ok {
		return
	}
	_, span, _ := otel.StartChildSpan(r.Context(), h.deps.OtelExporter, "edgefetch.agent", 1, map[string]any{"edgefetch.op": "trace"})
	defer span.End(true, "")
	rec, found := h.agentRun(r.Context(), id, p.EffectiveOwnerID())
	if !found {
		writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "agent_not_found"})
		return
	}
	writeJSON(w, http.StatusOK, agentloop.TraceReply(*rec))
}

func (h *RouteHandler) HandleSearch(w http.ResponseWriter, r *http.Request) {
	p, ok := h.requireScope(w, r, "crawl:read")
	if !ok {
		return
	}
	payload, okBody := readV1JSON(w, r)
	if !okBody {
		return
	}
	if callerinput.HasCookies(payload) || r.Header.Get("Cookie") != "" || r.Header.Get("Cookie2") != "" {
		writeJSON(w, http.StatusBadRequest, callerinput.CookiesRefused(callerinput.IsPrivate(payload, p.EffectiveOwnerID())))
		return
	}
	if boolField(payload["scrape"]) && !p.HasScope("crawl:fetch") {
		w.Header().Set("WWW-Authenticate", `Bearer error="insufficient_scope", scope="crawl:fetch"`)
		writeJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": "insufficient_scope", "required": "crawl:fetch"})
		return
	}
	if !p.HasScope("crawl:fetch") {
		payload["noPhotoCache"] = true
	}
	if r.Host != "" {
		hdr := r.Header.Clone()
		hdr.Set("X-EdgeFetch-Request-Host", r.Host)
		r = r.WithContext(r.Context())
		out, status := h.ExecuteSearch(r.Context(), payload, hdr, p.EffectiveOwnerID())
		if _, ok := out["via"]; !ok {
			out["via"] = firstNonEmpty(strField(out["provider"]), "none")
		}
		writeJSON(w, status, out)
		return
	}
	out, status := h.ExecuteSearch(r.Context(), payload, r.Header, p.EffectiveOwnerID())
	// Like the Cloudflare hub, the body names the search providers used (`via`), as the MCP search tool does.
	if _, ok := out["via"]; !ok {
		out["via"] = firstNonEmpty(strField(out["provider"]), "none")
	}
	writeJSON(w, status, out)
}

func (h *RouteHandler) ExecuteSearch(ctx context.Context, payload map[string]any, hdr http.Header, ownerID string) (map[string]any, int) {
	ctx, span, _ := otel.StartChildSpan(ctx, h.deps.OtelExporter, "edgefetch.search", 1, nil)
	statusOut := http.StatusOK
	defer func() { span.End(statusOut < 400, "") }()

	q := strings.TrimSpace(firstNonEmpty(strField(payload["query"]), strField(payload["q"])))
	if q == "" {
		statusOut = http.StatusBadRequest
		return map[string]any{"ok": false, "error": "missing_query"}, statusOut
	}
	limit := intField(firstNonEmptyAny(payload["limit"], payload["max_results"], payload["maxResults"]), 5, 1, 20)
	wantScrape := boolField(payload["scrape"])
	ephemeral := boolField(payload["ephemeral"]) || historySuppressed(ctx)
	if ephemeral {
		ctx = withSuppressHistory(ctx)
	}
	if callerinput.HasCookies(payload) {
		statusOut = http.StatusBadRequest
		return callerinput.CookiesRefused(callerinput.IsPrivate(payload, ownerID)), statusOut
	}
	collections, areChosen := tenant.AskedCollections(payload)
	for _, name := range collections {
		if refusal := checkCollectionName(name, ownerID); refusal != nil {
			statusOut = refusal.Status
			return refusal.Body(), statusOut
		}
	}
	sources := stringSliceField(firstNonEmptyAny(payload["sources"], payload["providers"]))
	notConfigured := map[string]any{"ok": false, "error": websearch.NotConfiguredError, "message": websearch.NotConfiguredMessage, "retryable": true}
	if h.deps.ExecuteWebSearch == nil {
		h.logSearchNotConfigured()
		statusOut = http.StatusServiceUnavailable
		return notConfigured, statusOut
	}
	canFetchPhotos := !boolField(payload["noPhotoCache"])
	delete(payload, "noPhotoCache")
	reqHost := strings.TrimSpace(hdr.Get("X-EdgeFetch-Request-Host"))
	if reqHost != "" {
		if hOnly, _, err := net.SplitHostPort(reqHost); err == nil {
			reqHost = hOnly
		}
	}
	res, err := h.deps.ExecuteWebSearch(ctx, WebSearchRequest{
		Query: q, Limit: limit, Collections: collections, CollectionsChosen: areChosen,
		Private: ephemeral, Ephemeral: ephemeral, CanFetchPhotos: canFetchPhotos, RequestHost: reqHost,
		Sources: sources, Scrape: wantScrape, OwnerID: ownerID, Payload: payload,
	})
	if errors.Is(err, hubstore.ErrSearchNotConfigured) {
		h.logSearchNotConfigured()
		statusOut = http.StatusServiceUnavailable
		return notConfigured, statusOut
	}
	if err != nil || res == nil {
		statusOut = http.StatusBadGateway
		return map[string]any{"ok": false, "error": "search_failed"}, statusOut
	}
	hits := make([]WebSearchHit, len(res.Results))
	copy(hits, res.Results)
	if wantScrape {
		for i := range hits {
			if hits[i].Markdown == "" && hits[i].URL != "" {
				sc, _, st := h.ExecuteScrape(ctx, ScrapeRequest{URL: hits[i].URL, MaxChars: intField(payload["maxChars"], 4000, 256, 65536), Ephemeral: ephemeral}, hdr, ownerID)
				if st == http.StatusOK {
					hits[i].Markdown = strField(sc["markdown"])
				}
			}
		}
	}
	out := map[string]any{"ok": true, "provider": res.Provider, "query": q, "results": hits}
	maps.Copy(out, res.Details)
	if res.Status >= http.StatusBadRequest {
		out["ok"] = false
		statusOut = res.Status
	}
	return out, statusOut
}

func (h *RouteHandler) HandleHosts(w http.ResponseWriter, r *http.Request, gaps bool) {
	p, ok := h.requireScope(w, r, "crawl:read")
	if !ok {
		return
	}
	spanName := "edgefetch.hosts"
	if gaps {
		spanName = "edgefetch.hosts_gaps"
	}
	_, span, _ := otel.StartChildSpan(r.Context(), h.deps.OtelExporter, spanName, 1, nil)
	defer span.End(true, "")
	if gaps {
		q := r.URL.Query()
		asked := hostgaps.Read(q.Get("days"), q.Get("limit"), q.Get("unadapted"), time.Now().UnixMilli())
		out := map[string]any{"ok": true, "configured": h.deps.HostGaps != nil, "windowDays": asked.Days, "sinceMs": asked.SinceMs}
		list := []hostgaps.Gap{}
		if h.deps.HostGaps != nil && p.MaySeeFleet() {
			list = hostgaps.List(h.deps.HostGaps(asked.SinceMs), asked)
		}
		out["hosts"], out["gaps"] = list, list // `gaps` is the older name
		if !p.MaySeeFleet() {
			out["visibility"] = "private"
		}
		writeJSON(w, http.StatusOK, out)
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	var list []map[string]any
	if h.deps.ListHosts != nil && p.MaySeeFleet() {
		list, _ = h.deps.ListHosts(r.Context(), limit)
	}
	if list == nil {
		list = []map[string]any{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "hosts": list})
}

func (h *RouteHandler) HandleMCPRegistry(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireScope(w, r, "crawl:read"); !ok {
		return
	}
	q := strings.TrimSpace(firstNonEmpty(r.URL.Query().Get("q"), r.URL.Query().Get("query")))
	remoteOnly := r.URL.Query().Get("remoteOnly") == "true" || r.URL.Query().Get("remoteOnly") == "1"
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	out, status := h.ExecuteDiscoverMcpRegistry(r.Context(), q, remoteOnly, limit)
	writeJSON(w, status, out)
}

func (h *RouteHandler) ExecuteDiscoverMcpRegistry(ctx context.Context, query string, remoteOnly bool, limit int) (map[string]any, int) {
	ctx, span, _ := otel.StartChildSpan(ctx, h.deps.OtelExporter, "edgefetch.mcp_registry", 1, nil)
	defer span.End(true, "")
	glamaKey := strings.TrimSpace(h.getenv("GLAMA_API_KEY"))
	search := mcpfed.DirectorySearch{
		Query: query, RemoteOnly: remoteOnly, Limit: limit,
		SelfHost: hostOfURL(h.publicOriginOf(nil)), HasGlamaKey: glamaKey != "",
	}
	requests := search.Requests()
	answers := make([]mcpfed.DirectoryAnswer, len(requests))
	var wg sync.WaitGroup
	for i, request := range requests {
		wg.Go(func() {
			if request.Source == mcpfed.GlamaSource {
				request.Headers["authorization"] = "Bearer " + glamaKey
			}
			answers[i] = h.askMCPDirectory(ctx, search, request)
		})
	}
	wg.Wait()
	out := search.Merge(answers)
	return structToMap(out), out.Status
}

// askMCPDirectory tries a directory's addresses in order until one answers.
func (h *RouteHandler) askMCPDirectory(ctx context.Context, search mcpfed.DirectorySearch, request mcpfed.DirectoryRequest) mcpfed.DirectoryAnswer {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	ask := func(address string) mcpfed.DirectoryAnswer {
		answer := mcpfed.DirectoryAnswer{Source: request.Source}
		body, status, err := h.getMCPDirectory(ctx, address, request.Headers)
		if err == nil && status == http.StatusOK {
			answer.Entries, err = search.ReadAnswer(request.Source, body)
		}
		answer.Status = status
		if err != nil {
			answer.Error = err.Error()
		}
		return answer
	}
	var answer mcpfed.DirectoryAnswer
	for _, address := range request.URLs {
		if answer = ask(address); answer.Error == "" && answer.Status == http.StatusOK {
			break
		}
	}
	return answer
}

const maxMCPDirectoryBytes = 2 << 20

const (
	maxOutboundRobotsBytes        = 1 << 20
	maxOutboundRobotsCacheEntries = 512
	outboundRobotsMaxRedirects    = 5
	outboundRobotsRuleTTL         = time.Hour
	outboundRobotsMissingTTL      = 24 * time.Hour
	outboundRobotsDistressTTL     = 60 * time.Second
)

type outboundRobotsEntry struct {
	rules            *politeness.RobotsEntry
	allowAll         bool
	distressedReason string
	expiresAt        time.Time
}

func outboundRobotsCacheKey(u *url.URL, ua string) string {
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host) + "|" + strings.ToLower(ua)
}

func (h *RouteHandler) getCachedOutboundRobots(key string, now time.Time) (outboundRobotsEntry, bool) {
	h.robotsMu.Lock()
	defer h.robotsMu.Unlock()
	if h.robotsCache == nil {
		return outboundRobotsEntry{}, false
	}
	e, ok := h.robotsCache[key]
	if !ok || now.After(e.expiresAt) {
		if ok {
			delete(h.robotsCache, key)
		}
		return outboundRobotsEntry{}, false
	}
	return e, true
}

func (h *RouteHandler) putCachedOutboundRobots(key string, entry outboundRobotsEntry, now time.Time) {
	h.robotsMu.Lock()
	defer h.robotsMu.Unlock()
	if h.robotsCache == nil {
		h.robotsCache = make(map[string]outboundRobotsEntry)
	}
	if _, exists := h.robotsCache[key]; !exists && len(h.robotsCache) >= maxOutboundRobotsCacheEntries {
		for k, v := range h.robotsCache {
			if now.After(v.expiresAt) {
				delete(h.robotsCache, k)
			}
		}
		if len(h.robotsCache) >= maxOutboundRobotsCacheEntries {
			var oldestKey string
			var oldestExp time.Time
			for k, v := range h.robotsCache {
				if oldestKey == "" || v.expiresAt.Before(oldestExp) {
					oldestKey, oldestExp = k, v.expiresAt
				}
			}
			if oldestKey != "" {
				delete(h.robotsCache, oldestKey)
			}
		}
	}
	h.robotsCache[key] = entry
}

func evalOutboundRobotsEntry(e outboundRobotsEntry, target *url.URL) error {
	if e.distressedReason != "" {
		return errors.New(e.distressedReason)
	}
	if e.allowAll || e.rules == nil {
		return nil
	}
	if e.rules.Allowed(target.RequestURI()) {
		return nil
	}
	if e.rules.ContentSignalBlocked() {
		return errors.New("content-signal: ai-input=no in robots.txt")
	}
	return fmt.Errorf("robots.txt disallowed %s", target.Path)
}

func noRedirectClient(base *http.Client) *http.Client {
	cp := *base
	cp.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &cp
}

func (h *RouteHandler) validateOutboundRobotsRedirect(nextURL *url.URL, targetIsLoopback bool) error {
	if nextURL.User != nil {
		return errors.New("URLs with embedded credentials are not permitted")
	}
	if targetIsLoopback && isLoopbackHostnameOnly(nextURL.Hostname()) {
		return nil
	}
	if isLoopbackHostnameOnly(nextURL.Hostname()) {
		return errors.New("loopback redirect target disallowed")
	}
	if h.deps.AllowURL != nil {
		return h.deps.AllowURL(nextURL)
	}
	selfHost := hostOfURL(h.publicOriginOf(nil))
	if reason, msg := publichost.CheckURL(nextURL, selfHost); reason != "" {
		return errors.New(msg)
	}
	return nil
}

func (h *RouteHandler) checkOutboundRobots(ctx context.Context, target *url.URL, userAgent string) error {
	if target == nil || target.Host == "" {
		return nil
	}
	if target.Path == "/robots.txt" {
		return nil
	}
	ua := strings.TrimSpace(userAgent)
	if ua == "" {
		ua = "EdgeFetch (bot@edgefetch.dev)"
	}
	cacheKey := outboundRobotsCacheKey(target, ua)
	for {
		now := time.Now()
		if cached, ok := h.getCachedOutboundRobots(cacheKey, now); ok {
			return evalOutboundRobotsEntry(cached, target)
		}
		h.robotsMu.Lock()
		if h.robotsInFlight == nil {
			h.robotsInFlight = make(map[string]chan struct{})
		}
		if waitCh, busy := h.robotsInFlight[cacheKey]; busy {
			h.robotsMu.Unlock()
			select {
			case <-waitCh:
				continue
			case <-ctx.Done():
				return fmt.Errorf("robots_unreachable: %w", ctx.Err())
			}
		}
		doneCh := make(chan struct{})
		h.robotsInFlight[cacheKey] = doneCh
		h.robotsMu.Unlock()
		defer func() {
			h.robotsMu.Lock()
			delete(h.robotsInFlight, cacheKey)
			close(doneCh)
			h.robotsMu.Unlock()
		}()
		break
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("robots_unreachable: %w", err)
	}
	now := time.Now()

	// Isolate the 5s tarpit timer from caller cancellation so an aborted caller never poisons the cache or looks like a tarpit.
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	rDeadline, _ := rctx.Deadline()
	targetIsLoopback := isLoopbackHostnameOnly(target.Hostname()) && h.deps.OperatorClient != nil && !h.deps.ForbidLoopbackMCP
	curURL := &url.URL{Scheme: target.Scheme, Host: target.Host, Path: "/robots.txt"}
	visited := map[string]bool{curURL.String(): true}
	retried := false

	for hop := 0; hop <= outboundRobotsMaxRedirects; hop++ {
		req, err := http.NewRequestWithContext(rctx, http.MethodGet, curURL.String(), nil)
		if err != nil {
			return nil
		}
		req.Header.Set("User-Agent", ua)
		req.Header.Set("Accept", "text/plain,*/*;q=0.8")
		cli := h.pubCli
		if targetIsLoopback && isLoopbackHostnameOnly(curURL.Hostname()) {
			cli = h.opCli
		}
		resp, err := noRedirectClient(cli).Do(req)
		if err != nil {
			if cErr := ctx.Err(); cErr != nil {
				return fmt.Errorf("robots_unreachable: %w", cErr)
			}
			lowerErr := strings.ToLower(err.Error())
			switch {
			case strings.Contains(lowerErr, "non-public"):
				entry := outboundRobotsEntry{
					distressedReason: "robots_unreachable: blocked by SSRF policy",
					expiresAt:        now.Add(outboundRobotsDistressTTL),
				}
				h.putCachedOutboundRobots(cacheKey, entry, now)
				return evalOutboundRobotsEntry(entry, target)
			case hop == 0 && classify.IsDNSNotFound("", err.Error()):
				entry := outboundRobotsEntry{
					distressedReason: "robots_unreachable: domain does not exist (DNS NXDOMAIN)",
					expiresAt:        now.Add(outboundRobotsDistressTTL),
				}
				h.putCachedOutboundRobots(cacheKey, entry, now)
				return evalOutboundRobotsEntry(entry, target)
			}
			// Pre-header connect/headers timeouts and other transient transport errors proceed and re-check after 60s.
			h.putCachedOutboundRobots(cacheKey, outboundRobotsEntry{
				allowAll:  true,
				expiresAt: now.Add(outboundRobotsDistressTTL),
			}, now)
			return nil
		}

		if resp.StatusCode == http.StatusMovedPermanently ||
			resp.StatusCode == http.StatusFound ||
			resp.StatusCode == http.StatusSeeOther ||
			resp.StatusCode == http.StatusTemporaryRedirect ||
			resp.StatusCode == http.StatusPermanentRedirect {
			loc := strings.TrimSpace(resp.Header.Get("Location"))
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
			if loc == "" {
				entry := outboundRobotsEntry{allowAll: true, expiresAt: now.Add(outboundRobotsMissingTTL)}
				h.putCachedOutboundRobots(cacheKey, entry, now)
				return nil
			}
			nextURL, parseErr := curURL.Parse(loc)
			if parseErr != nil || (nextURL.Scheme != "http" && nextURL.Scheme != "https") || nextURL.Host == "" {
				entry := outboundRobotsEntry{
					distressedReason: "robots_unreachable: invalid robots.txt redirect target",
					expiresAt:        now.Add(outboundRobotsDistressTTL),
				}
				h.putCachedOutboundRobots(cacheKey, entry, now)
				return evalOutboundRobotsEntry(entry, target)
			}
			if strings.EqualFold(curURL.Scheme, "https") && strings.EqualFold(nextURL.Scheme, "http") {
				sameHostDefaultPort := strings.EqualFold(curURL.Hostname(), nextURL.Hostname()) &&
					nextURL.User == nil &&
					(nextURL.Port() == "" || nextURL.Port() == "80") &&
					(curURL.Port() == "" || curURL.Port() == "443")
				if sameHostDefaultPort {
					up := *nextURL
					up.Scheme = "https"
					up.Host = curURL.Host
					if visited[up.String()] {
						entry := outboundRobotsEntry{
							distressedReason: "robots_unreachable: robots.txt redirect downgraded HTTPS to HTTP",
							expiresAt:        now.Add(outboundRobotsDistressTTL),
						}
						h.putCachedOutboundRobots(cacheKey, entry, now)
						return evalOutboundRobotsEntry(entry, target)
					}
					nextURL = &up
				} else {
					// Check SSRF/target host policy first so a public -> loopback/private HTTP redirect
					// reports redirect target disallowed rather than only a scheme downgrade.
					hostCheckURL := *nextURL
					hostCheckURL.Scheme = "https"
					if hostCheckURL.Port() == "80" {
						if host := hostCheckURL.Hostname(); strings.Contains(host, ":") {
							hostCheckURL.Host = "[" + host + "]"
						} else {
							hostCheckURL.Host = host
						}
					}
					if aErr := h.validateOutboundRobotsRedirect(&hostCheckURL, targetIsLoopback); aErr != nil {
						entry := outboundRobotsEntry{
							distressedReason: "robots_unreachable: robots.txt redirect target disallowed",
							expiresAt:        now.Add(outboundRobotsDistressTTL),
						}
						h.putCachedOutboundRobots(cacheKey, entry, now)
						return evalOutboundRobotsEntry(entry, target)
					}
					entry := outboundRobotsEntry{
						distressedReason: "robots_unreachable: robots.txt redirect downgraded HTTPS to HTTP",
						expiresAt:        now.Add(outboundRobotsDistressTTL),
					}
					h.putCachedOutboundRobots(cacheKey, entry, now)
					return evalOutboundRobotsEntry(entry, target)
				}
			}
			if visited[nextURL.String()] {
				entry := outboundRobotsEntry{
					distressedReason: "robots_unreachable: robots.txt redirect loop",
					expiresAt:        now.Add(outboundRobotsDistressTTL),
				}
				h.putCachedOutboundRobots(cacheKey, entry, now)
				return evalOutboundRobotsEntry(entry, target)
			}
			visited[nextURL.String()] = true
			if aErr := h.validateOutboundRobotsRedirect(nextURL, targetIsLoopback); aErr != nil {
				entry := outboundRobotsEntry{
					distressedReason: "robots_unreachable: robots.txt redirect target disallowed",
					expiresAt:        now.Add(outboundRobotsDistressTTL),
				}
				h.putCachedOutboundRobots(cacheKey, entry, now)
				return evalOutboundRobotsEntry(entry, target)
			}
			if hop == outboundRobotsMaxRedirects {
				entry := outboundRobotsEntry{allowAll: true, expiresAt: now.Add(outboundRobotsMissingTTL)}
				h.putCachedOutboundRobots(cacheKey, entry, now)
				return nil
			}
			curURL = nextURL
			continue
		}

		if resp.StatusCode >= 502 && resp.StatusCode <= 504 && !retried && time.Until(rDeadline) > 400*time.Millisecond {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
			retried = true
			timer := time.NewTimer(250 * time.Millisecond)
			select {
			case <-timer.C:
				hop--
				continue
			case <-ctx.Done():
				timer.Stop()
				return fmt.Errorf("robots_unreachable: %w", ctx.Err())
			case <-rctx.Done():
				timer.Stop()
				entry := outboundRobotsEntry{
					distressedReason: politeness.RobotsUnreachable(resp.StatusCode),
					expiresAt:        now.Add(outboundRobotsDistressTTL),
				}
				h.putCachedOutboundRobots(cacheKey, entry, now)
				return evalOutboundRobotsEntry(entry, target)
			}
		}
		if reason := politeness.RobotsUnreachable(resp.StatusCode); reason != "" {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
			entry := outboundRobotsEntry{
				distressedReason: reason,
				expiresAt:        now.Add(outboundRobotsDistressTTL),
			}
			h.putCachedOutboundRobots(cacheKey, entry, now)
			return evalOutboundRobotsEntry(entry, target)
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
			entry := outboundRobotsEntry{allowAll: true, expiresAt: now.Add(outboundRobotsMissingTTL)}
			h.putCachedOutboundRobots(cacheKey, entry, now)
			return nil
		}
		raw, readErr := io.ReadAll(io.LimitReader(resp.Body, maxOutboundRobotsBytes+1))
		_ = resp.Body.Close()
		if readErr != nil {
			if cErr := ctx.Err(); cErr != nil {
				return fmt.Errorf("robots_unreachable: %w", cErr)
			}
			if !errors.Is(readErr, context.DeadlineExceeded) && !errors.Is(rctx.Err(), context.DeadlineExceeded) {
				entry := outboundRobotsEntry{
					distressedReason: "robots_unreachable: mid-stream read error",
					expiresAt:        now.Add(outboundRobotsDistressTTL),
				}
				h.putCachedOutboundRobots(cacheKey, entry, now)
				return evalOutboundRobotsEntry(entry, target)
			}
		}
		truncated := len(raw) > maxOutboundRobotsBytes || readErr != nil
		if len(raw) > maxOutboundRobotsBytes {
			raw = raw[:maxOutboundRobotsBytes]
		}
		text := string(raw)
		if truncated {
			text = politeness.TrimToCompleteRobotsLines(text)
		}
		ttl := outboundRobotsRuleTTL
		if readErr != nil {
			ttl = outboundRobotsDistressTTL
		}
		exp := now.Add(ttl)
		entry := outboundRobotsEntry{
			rules:     politeness.ParseRobotsTxt(text, ua, exp),
			expiresAt: exp,
		}
		h.putCachedOutboundRobots(cacheKey, entry, now)
		return evalOutboundRobotsEntry(entry, target)
	}
	return nil
}

func (h *RouteHandler) getMCPDirectory(ctx context.Context, address string, headers map[string]string) (body string, status int, err error) {
	if strings.HasPrefix(address, mcpfed.PulseMCPWebDirectoryURL) && h.deps.DispatchFetch != nil {
		rep, _, _, err := h.deps.DispatchFetch(ctx, crawl.FetchCall{
			MaxSeconds: 10,
			Options: crawl.Options{
				Concurrency:   1,
				IncludeBody:   true,
				MaxBytes:      maxMCPDirectoryBytes,
				RespectRobots: crawl.Bool(true),
			},
			Requests: []crawl.Request{{
				ID:                 "mcp-dir-html",
				URL:                address,
				Kind:               classify.KindPage,
				Accept:             classify.DefaultHTMLFirstAccept,
				PreferLlmsMarkdown: crawl.Bool(false),
			}},
		}, "", "", nil)
		if err != nil {
			return "", 0, err
		}
		if len(rep.Results) == 0 {
			return "", http.StatusBadGateway, nil
		}
		res := rep.Results[0]
		if res.Outcome != classify.OutcomeOK {
			if res.Problem != "" {
				return "", res.Status, errors.New(res.Problem)
			}
			return "", res.Status, errors.New(string(res.Outcome))
		}
		if res.Status != http.StatusOK {
			return "", res.Status, nil
		}
		return decodeReplyBodyString(res), http.StatusOK, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return "", 0, err
	}
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	if err := h.checkOutboundRobots(ctx, req.URL, req.Header.Get("User-Agent")); err != nil {
		return "", 0, err
	}
	resp, err := h.safeOutboundClientFor(req.URL, !h.deps.ForbidLoopbackMCP).Do(req)
	if err != nil {
		return "", 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", resp.StatusCode, nil
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxMCPDirectoryBytes+1))
	if err == nil && len(raw) > maxMCPDirectoryBytes {
		err = fmt.Errorf("the reply exceeds %d bytes", maxMCPDirectoryBytes)
	}
	return string(raw), resp.StatusCode, err
}

func (h *RouteHandler) HandleMCPQuery(w http.ResponseWriter, r *http.Request) {
	p := h.principalOf(r)
	if !p.Authenticated {
		w.Header().Set("WWW-Authenticate", "Bearer")
		writeJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "unauthorized"})
		return
	}
	payload, okBody := readV1JSON(w, r)
	if !okBody {
		return
	}
	out, status := h.ExecuteFederatedMcpQuery(r.Context(), payload, p)
	writeJSON(w, status, out)
}

// HandleSearchSpend returns search-provider spend per provider per day (owner only): GET /v1/search/spend?days=30.
func (h *RouteHandler) HandleSearchSpend(w http.ResponseWriter, r *http.Request) {
	p, ok := h.requireScope(w, r, "crawl:read")
	if !ok {
		return
	}
	if !p.MaySeeFleet() {
		writeJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": "owner_only"})
		return
	}
	days := intField(r.URL.Query().Get("days"), 30, 1, 400)
	var rows []hubstore.SearchSpendDay
	if h.deps.SearchSpend != nil {
		rows = h.deps.SearchSpend(days, time.Now())
	} else {
		rows = hubstore.SearchSpend(days, time.Now())
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "days": days, "spend": rows})
}

// logSearchNotConfigured puts the operator hint (which env vars to set) in the server log; the client
// only gets the stable search_backend_unavailable code.
func (h *RouteHandler) logSearchNotConfigured() {
	slog.Warn("search_backend_unavailable", slog.String("hint", websearch.NotConfiguredOperatorHint))
}

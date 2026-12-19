package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/agentloop"
	"github.com/bartrumb/edgefetch/v2/internal/callerinput"
	"github.com/bartrumb/edgefetch/v2/internal/hostgaps"
	"github.com/bartrumb/edgefetch/v2/internal/hub/hubstore"
	"github.com/bartrumb/edgefetch/v2/internal/mcpfed"
	"github.com/bartrumb/edgefetch/v2/internal/otel"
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
	wantSSE := boolField(payload["stream"]) || strings.Contains(strings.ToLower(r.Header.Get("Accept")), "text/event-stream")
	if wantSSE {
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Connection", "keep-alive")
		flusher, _ := w.(http.Flusher)
		wroteHdr := false
		emit := func(ev string, data map[string]any) {
			if !wroteHdr {
				w.WriteHeader(http.StatusOK)
				wroteHdr = true
			}
			b, _ := json.Marshal(data)
			_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev, string(b))
			if flusher != nil {
				flusher.Flush()
			}
		}
		out, st := h.ExecuteAgent(r.Context(), payload, r.Header, p, emit)
		if !wroteHdr && st >= 400 {
			w.Header().Set("Content-Type", "application/json")
			writeJSON(w, st, out)
			return
		}
		emit("agent.completed", out)
		return
	}
	out, status := h.ExecuteAgent(r.Context(), payload, r.Header, p, nil)
	writeJSON(w, status, out)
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
			"url.full":             endpoint,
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
		if cfg.UseSafePublicFetch && !cfg.IsOfflineLocal {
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
		resp, err := h.safeOutboundClientFor(pu).Do(httpReq)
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
		st := http.StatusOK
		if !okCancel {
			st = http.StatusNotFound
		}
		writeJSON(w, st, map[string]any{"ok": okCancel, "id": id, "status": "cancelled"})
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
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "success": true, "id": rec.ID, "threadId": rec.ThreadID,
		"status": rec.Status, "count": len(rec.Trace), "spans": rec.Trace, "trace": rec.Trace,
	})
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
	if boolField(payload["scrape"]) && !p.HasScope("crawl:fetch") {
		w.Header().Set("WWW-Authenticate", `Bearer error="insufficient_scope", scope="crawl:fetch"`)
		writeJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": "insufficient_scope", "required": "crawl:fetch"})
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
	res, err := h.deps.ExecuteWebSearch(ctx, WebSearchRequest{Query: q, Limit: limit, Collections: collections, CollectionsChosen: areChosen, Sources: sources, Scrape: wantScrape, OwnerID: ownerID, Payload: payload})
	if errors.Is(err, hubstore.ErrSearchNotConfigured) {
		h.logSearchNotConfigured()
		statusOut = http.StatusServiceUnavailable
		return notConfigured, statusOut
	}
	if err != nil || res == nil {
		statusOut = http.StatusBadGateway
		return map[string]any{"ok": false, "error": "search_failed"}, statusOut
	}
	hits := append([]WebSearchHit(nil), res.Results...)
	if wantScrape {
		for i := range hits {
			if hits[i].Markdown == "" && hits[i].URL != "" {
				sc, _, st := h.ExecuteScrape(ctx, ScrapeRequest{URL: hits[i].URL, MaxChars: intField(payload["maxChars"], 4000, 256, 65536)}, hdr, ownerID)
				if st == http.StatusOK {
					hits[i].Markdown = strField(sc["markdown"])
				}
			}
		}
	}
	out := map[string]any{"ok": true, "provider": res.Provider, "query": q, "results": hits}
	maps.Copy(out, res.Details)
	return out, http.StatusOK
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

func (h *RouteHandler) getMCPDirectory(ctx context.Context, address string, headers map[string]string) (body string, status int, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return "", 0, err
	}
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	resp, err := h.safeOutboundClientFor(req.URL).Do(req)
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

func (h *RouteHandler) ExecuteFederatedMcpQuery(ctx context.Context, payload map[string]any, p AuthPrincipal) (map[string]any, int) {
	ctx, span, _ := otel.StartChildSpan(ctx, h.deps.OtelExporter, "edgefetch.mcp_query", 1, nil)
	statusOut := http.StatusOK
	defer func() { span.End(statusOut < 400, "") }()

	action := firstNonEmpty(strField(payload["action"]), "list_connected")
	if (action == "list_tools" || action == "call_tool") && !p.HasScope("mcp:call") {
		statusOut = http.StatusForbidden
		return map[string]any{"ok": false, "error": "insufficient_scope", "required": "mcp:call"}, statusOut
	}
	if !p.HasScope("crawl:read") && !p.HasScope("mcp:call") {
		statusOut = http.StatusForbidden
		return map[string]any{"ok": false, "error": "insufficient_scope", "required": "crawl:read"}, statusOut
	}
	var cfgs []ConnectedMcpConfig
	if h.deps.ListConnectedMcp != nil {
		cfgs, _ = h.deps.ListConnectedMcp(ctx, p.EffectiveOwnerID())
	}
	if action == "list_connected" {
		summaries := make([]map[string]any, 0, len(cfgs))
		for _, c := range cfgs {
			summaries = append(summaries, map[string]any{"id": c.ID, "slug": mcpfed.NormalizeMCPConnectorSlug(firstNonEmpty(c.ID, c.Name)), "name": c.Name, "endpointUrl": c.EndpointURL, "enabled": c.Enabled, "authType": c.AuthType})
		}
		return map[string]any{"ok": true, "action": "list_connected", "visibility": "private", "count": len(summaries), "servers": summaries, "sanitized": true, "fullySanitized": true}, http.StatusOK
	}

	targetSrv := strings.ToLower(strings.TrimSpace(firstNonEmpty(strField(payload["server"]), strField(payload["serverId"]))))
	if targetSrv != "" {
		if refusal := mcpfed.CheckClosedAPIMCPTarget(targetSrv); refusal.Refused {
			statusOut = http.StatusForbidden
			return map[string]any{
				"ok": false, "visibility": "private", "status": refusal.Error, "error": refusal.Error,
				"target": refusal.Target, "guidance": refusal.Guidance, "message": refusal.Reason,
				"sanitized": true, "fullySanitized": true,
			}, statusOut
		}
		if mcpfed.IsCommunityDirectoryMcpOriginOrSlug(targetSrv, "") {
			statusOut = http.StatusForbidden
			return map[string]any{
				"ok": false, "visibility": "private", "error": "community_mcp_vault_blocked",
				"message":   "Community directory MCP servers are untrusted and blocked from Vault credential access.",
				"sanitized": true, "fullySanitized": true,
			}, statusOut
		}
	}
	var allowedList []string
	if payload["allowedMcpTools"] != nil {
		rawAllowed, _ := json.Marshal(payload["allowedMcpTools"])
		list, okAllowed, errCodeAllowed, msgAllowed := mcpfed.ParseAllowedMCPTools(rawAllowed)
		if !okAllowed {
			statusOut = http.StatusBadRequest
			return map[string]any{"ok": false, "visibility": "private", "error": errCodeAllowed, "message": msgAllowed, "sanitized": true, "fullySanitized": true}, statusOut
		}
		allowedList = list
	}
	var found *ConnectedMcpConfig
	for i := range cfgs {
		slug := mcpfed.NormalizeMCPConnectorSlug(firstNonEmpty(cfgs[i].ID, cfgs[i].Name))
		if strings.EqualFold(cfgs[i].ID, targetSrv) || strings.EqualFold(slug, targetSrv) || strings.EqualFold(cfgs[i].Name, targetSrv) {
			found = &cfgs[i]
			break
		}
	}
	if found == nil || !found.Enabled {
		statusOut = http.StatusNotFound
		return map[string]any{"ok": false, "error": "mcp_server_not_found", "sanitized": true, "fullySanitized": true}, statusOut
	}
	epURL, err := url.Parse(strings.TrimSpace(found.EndpointURL))
	if err != nil || epURL.Host == "" {
		statusOut = http.StatusBadRequest
		return map[string]any{"ok": false, "error": "invalid_mcp_endpoint"}, statusOut
	}
	remoteOrigin := epURL.Scheme + "://" + epURL.Host
	foundSlug := mcpfed.NormalizeMCPConnectorSlug(firstNonEmpty(found.ID, found.Name))
	if refusal := mcpfed.CheckClosedAPIMCPTarget(foundSlug, found.Name, found.EndpointURL); refusal.Refused {
		statusOut = http.StatusForbidden
		return map[string]any{
			"ok": false, "visibility": "private", "status": refusal.Error, "error": refusal.Error,
			"target": refusal.Target, "guidance": refusal.Guidance, "message": refusal.Reason,
			"sanitized": true, "fullySanitized": true,
		}, statusOut
	}
	if mcpfed.IsCommunityDirectoryMcpBlocked(foundSlug, found.Name, found.EndpointURL, remoteOrigin, found.TrustTier, found.Untrusted, found.Source) {
		statusOut = http.StatusForbidden
		return map[string]any{
			"ok": false, "visibility": "private", "error": "community_mcp_vault_blocked",
			"message":   "Community directory MCP servers are untrusted and blocked from Vault credential access.",
			"sanitized": true, "fullySanitized": true,
		}, statusOut
	}
	if !(isLoopbackHostnameOnly(epURL.Hostname()) && h.deps.OperatorClient != nil) {
		if !mcpfed.IsSafePublicHTTPSURL(found.EndpointURL, hostOfURL(h.publicOriginOf(nil))).OK {
			statusOut = http.StatusForbidden
			return map[string]any{"ok": false, "error": "disallowed_mcp_endpoint"}, statusOut
		}
	}
	secret, okSec := h.resolveMcpSecret(*found, p.EffectiveOwnerID(), remoteOrigin)
	if !okSec {
		statusOut = http.StatusBadGateway
		return map[string]any{"ok": false, "error": "vault_unseal_failed"}, statusOut
	}
	hdrsObj, okH, msgH := mcpfed.BuildPinnedOutboundHeaders(secret, remoteOrigin, "")
	if !okH {
		statusOut = http.StatusForbidden
		return map[string]any{"ok": false, "error": "origin_pin_mismatch", "message": msgH}, statusOut
	}

	rpcMethod, rpcParams, toolName := "tools/list", map[string]any{}, strings.TrimSpace(strField(payload["tool"]))
	if action == "call_tool" {
		if !mcpfed.IsSafeMCPIdentifier(toolName) {
			statusOut = http.StatusBadRequest
			return map[string]any{"ok": false, "error": "invalid_tool_name"}, statusOut
		}
		cachedTools, _ := json.Marshal(found.ToolsCache)
		call := mcpfed.ToolCallRequest{Slug: foundSlug, RemoteOrigin: remoteOrigin, Tool: toolName, CachedTools: cachedTools, AllowedTools: allowedList}
		if payload["writeConsent"] != nil {
			consent := boolField(payload["writeConsent"])
			call.WriteConsent = &consent
		}
		if decision := mcpfed.DecideToolCall(call); !decision.Permitted {
			statusOut = http.StatusForbidden
			return map[string]any{"ok": false, "visibility": "private", "server": foundSlug, "tool": toolName, "error": decision.ErrorCode, "message": decision.Reason, "sanitized": true, "fullySanitized": true}, statusOut
		}
		rpcMethod = "tools/call"
		argsMap, _ := payload["arguments"].(map[string]any)
		if argsMap == nil {
			argsMap = map[string]any{}
		}
		rpcParams = map[string]any{"name": toolName, "arguments": argsMap}
	}
	reqBytes, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": "fed-1", "method": rpcMethod, "params": rpcParams})
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, found.EndpointURL, bytes.NewReader(reqBytes))
	if err != nil {
		statusOut = http.StatusBadRequest
		return map[string]any{"ok": false, "error": "bad_request"}, statusOut
	}
	for _, kv := range hdrsObj {
		if vs, ok := kv.Value.(string); ok {
			httpReq.Header.Set(kv.Key, vs)
		}
	}
	resp, err := h.safeOutboundClientFor(epURL).Do(httpReq)
	if err != nil {
		statusOut = http.StatusBadGateway
		return map[string]any{"ok": false, "error": "upstream_unreachable"}, statusOut
	}
	defer func() { _ = resp.Body.Close() }()
	rawBody, _ := io.ReadAll(io.LimitReader(resp.Body, mcpfed.MaxRemoteMCPResponseBytes))
	rpcObj, _, okRPC := mcpfed.ParseRemoteJSONRPCBody(string(rawBody), resp.Header.Get("Content-Type"), mcpfed.RPCID{Present: true, Str: "fed-1"})
	if !okRPC {
		statusOut = http.StatusBadGateway
		return map[string]any{"ok": false, "error": "invalid_remote_jsonrpc"}, statusOut
	}
	slug := mcpfed.NormalizeMCPConnectorSlug(firstNonEmpty(found.ID, found.Name))
	if action == "list_tools" {
		resObj, _ := rpcObj.GetObject("result")
		toolsArr, _ := resObj.Get("tools")
		tb, _ := mcpfed.MarshalUnescapedJSON(toolsArr)
		sanTools := mcpfed.SanitizeRemoteMCPToolDefsForOrigin(tb, remoteOrigin)
		sanTools.Tools = mcpfed.ListedVendorTools(slug, remoteOrigin, sanTools.Tools)
		if h.deps.SaveConnectedMcpTools != nil && len(sanTools.Tools) > 0 {
			h.deps.SaveConnectedMcpTools(p.EffectiveOwnerID(), found.ID, found.EndpointURL, sanTools.Tools)
		}
		return map[string]any{
			"ok": true, "action": "list_tools", "visibility": "private", "server": slug,
			"tools": sanTools.Tools, "sanitized": true, "fullySanitized": !sanTools.OversizedRejected,
			"promptInjection": map[string]any{"detected": sanTools.PromptInjectionScrubbed, "scrubbed": sanTools.PromptInjectionScrubbed, "triggers": []string{}},
		}, http.StatusOK
	}
	vmKey := firstNonEmpty(h.deps.VaultMasterKey, h.getenv("VAULT_MASTER_KEY"))
	st, ordBody := mcpfed.SanitizeCallToolRPCResponseWithExtra(rpcObj, slug, found.Name, remoteOrigin, toolName, remoteOrigin, "", false, secret, vmKey)
	statusOut = st
	jb, _ := mcpfed.MarshalUnescapedJSON(ordBody)
	var outMap map[string]any
	_ = json.Unmarshal(jb, &outMap)
	return outMap, st
}

func (h *RouteHandler) resolveMcpSecret(c ConnectedMcpConfig, ownerID, remoteOrigin string) (*mcpfed.VaultSecretPayload, bool) {
	if c.SealedAuth != "" {
		uRes := mcpfed.UnsealVaultCredentials(mcpfed.UnsealVaultParams{
			VaultMasterKey: firstNonEmpty(h.deps.VaultMasterKey, h.getenv("VAULT_MASTER_KEY")),
			UserID:         ownerID, RemoteOrigin: remoteOrigin, RemoteURL: c.EndpointURL, Ciphertext: c.SealedAuth,
		})
		if !uRes.OK {
			return nil, false
		}
		sec, err := mcpfed.ParseVaultSecretPayloadObject(uRes.Payload)
		if err != nil {
			return nil, false
		}
		return &sec, true
	}
	if len(c.PlainHeaders) > 0 {
		ord := make(mcpfed.OrderedObject, 0, len(c.PlainHeaders))
		for k, v := range c.PlainHeaders {
			ord.Set(k, v)
		}
		return &mcpfed.VaultSecretPayload{Kind: "headers", PinnedOrigin: remoteOrigin, Headers: ord}, true
	}
	return &mcpfed.VaultSecretPayload{Kind: "none", PinnedOrigin: remoteOrigin}, true
}

// HandleSearchSpend returns search-provider spend per provider per day (owner only): GET /v1/search/spend?days=30.
func (h *RouteHandler) HandleSearchSpend(w http.ResponseWriter, r *http.Request) {
	p, ok := h.requireScope(w, r, "crawl:read")
	if !ok {
		return
	}
	if !p.IsOwner && p.Kind != "owner" && p.Kind != "loopback" {
		writeJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": "owner_only"})
		return
	}
	days := intField(r.URL.Query().Get("days"), 30, 1, 400)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "days": days, "spend": hubstore.SearchSpend(days, time.Now())})
}

// logSearchNotConfigured puts the operator hint (which env vars to set) in the server log; the client
// only gets the stable search_backend_unavailable code.
func (h *RouteHandler) logSearchNotConfigured() {
	slog.Warn("search_backend_unavailable", slog.String("hint", websearch.NotConfiguredOperatorHint))
}

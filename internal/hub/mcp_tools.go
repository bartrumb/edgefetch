package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/mcpfed"
	"github.com/bartrumb/edgefetch/v2/internal/otel"
)

// CanonicalMCPToolNames lists the MCP tools the EdgeFetch Go Hub advertises in tools/list, in the Cloudflare hub's
// order. `discover_mcp_servers` and `call_connected_mcp` stay accepted as call aliases.
var CanonicalMCPToolNames = []string{
	"list_agents",
	"fetch_url",
	"fetch_batch",
	"scrape",
	"extract",
	"map",
	"crawl",
	"search",
	"search_collection",
	"interact",
	"read_artifact",
	"search_artifact",
	"jobs",
	"company",
	"salaries",
	"find_extractors",
	"catalog",
	"agent",
	"discover_mcps",
	"query_mcp",
}

// buildMCPCanonicalToolDefinitions mirrors hub/src/mcp.ts MCP_TOOL_SCHEMAS (types, enums, required fields and
// nesting; descriptions are kept short). TestMCPToolSchemaParity fails when the two declare different properties.
func buildMCPCanonicalToolDefinitions() []map[string]any {
	objProp := func(req []string, props map[string]any) map[string]any {
		s := map[string]any{"type": "object", "properties": props}
		if len(req) > 0 {
			s["required"] = req
		}
		return s
	}
	closed := func(s map[string]any) map[string]any {
		s["additionalProperties"] = false
		return s
	}
	enumS := func(vals ...string) map[string]any { return map[string]any{"type": "string", "enum": vals} }
	arrOf := func(items map[string]any) map[string]any { return map[string]any{"type": "array", "items": items} }
	mapOf := func(vals map[string]any) map[string]any {
		return map[string]any{"type": "object", "additionalProperties": vals}
	}
	anyOf := func(alts ...map[string]any) map[string]any { return map[string]any{"anyOf": alts} }
	sType := map[string]any{"type": "string"}
	iType := map[string]any{"type": "integer"}
	nType := map[string]any{"type": "number"}
	bType := map[string]any{"type": "boolean"}
	oType := map[string]any{"type": "object"}
	allowLargeType := map[string]any{
		"type": "boolean", "default": false,
		"description": "Return more than 40000 characters inline. Many MCP clients reject tool results over ~25K tokens.",
	}

	return []map[string]any{
		{"name": "list_agents", "description": "List connected EdgeFetch worker nodes and capabilities.", "inputSchema": closed(objProp(nil, map[string]any{}))},
		{"name": "fetch_url", "description": "Fetch one public HTTPS URL with status, headers, timing, and body. " + mcpInlineCapDoc, "inputSchema": closed(objProp([]string{"url"}, map[string]any{"url": sType, "kind": enumS("feed", "json", "page", "text"), "accept": enumS("text/html", "text/markdown", "application/xml", "text/xml", "application/rss+xml", "application/atom+xml", "application/json", "text/calendar", "text/plain"), "target": enumS("auto", "agent", "container"), "site": sType, "respectRobots": bType, "robots": bType, "includeBody": bType, "maxBytes": iType, "allowLarge": allowLargeType, "ifNoneMatch": sType, "ifModifiedSince": sType}))},
		{"name": "fetch_batch", "description": "Fetch 1..25 public HTTPS URLs politely with per-host pacing. " + mcpInlineCapDoc, "inputSchema": closed(objProp([]string{"urls"}, map[string]any{"urls": arrOf(sType), "kind": enumS("feed", "json", "page", "text"), "accept": enumS("text/html", "text/markdown", "application/xml", "text/xml", "application/rss+xml", "application/atom+xml", "application/json", "text/calendar", "text/plain"), "target": enumS("auto", "agent", "container"), "site": sType, "pauseMs": iType, "pauseJitterMs": iType, "respectRobots": bType, "robots": bType, "includeBody": bType, "previewBytes": iType, "allowLarge": allowLargeType}))},
		{"name": "scrape", "description": "Scrape a public HTTPS URL into sanitized GitHub-Flavored Markdown. " + mcpInlineCapDoc, "inputSchema": closed(objProp([]string{"url"}, map[string]any{"url": sType, "formats": arrOf(anyOf(enumS("markdown", "text", "summary", "product", "rawBase64", "html", "rawHtml", "links", "images", "branding", "records", "llmsTxt", "screenshot", "changes", "changeTracking"), objProp([]string{"type"}, map[string]any{"type": enumS("json", "attributes", "screenshot", "changeTracking"), "prompt": sType, "schema": oType, "selectors": arrOf(objProp([]string{"selector", "attribute"}, map[string]any{"selector": sType, "attribute": sType})), "fullPage": bType, "quality": iType, "modes": arrOf(sType), "tag": sType}))), "renderMode": enumS("off", "auto", "always", "browser"), "waitForMs": iType, "waitSelector": sType, "maxPages": iType, "ocr": enumS("auto", "always", "off"), "onlyMainContent": bType, "includeTags": arrOf(sType), "excludeTags": arrOf(sType), "includeImages": bType, "maxChars": iType, "allowLarge": allowLargeType, "discoverLlmsTxt": bType, "preferOriginMarkdown": bType, "maxAgeMs": iType, "redactPii": bType, "checkPromptInjection": bType, "mobile": bType, "location": objProp(nil, map[string]any{"country": sType, "languages": arrOf(sType)}), "actions": arrOf(oType), "parsers": arrOf(anyOf(sType, oType)), "query": sType, "jsonFilter": sType, "collectionId": sType, "visibility": enumS("public", "private"), "waybackFallback": bType, "spaFallback": enumS("auto", "off", "crawl4ai", "firecrawl"), "blockTrackers": bType, "allowPageKeyTwins": bType, "apiKeys": mapOf(sType), "target": enumS("auto", "agent", "container"), "site": sType}))},
		{"name": "extract", "description": "Extract query-ranked passages across 1..20 URLs.", "inputSchema": closed(objProp([]string{"urls"}, map[string]any{"urls": arrOf(sType), "query": sType, "jsonFilter": sType, "renderMode": enumS("off", "auto", "always", "browser"), "chunksPerSource": iType, "includeRawContent": bType, "maxAgeMs": iType, "redactPii": bType, "collectionId": sType, "visibility": enumS("public", "private"), "waybackFallback": bType, "spaFallback": enumS("auto", "off", "crawl4ai", "firecrawl"), "blockTrackers": bType, "allowPageKeyTwins": bType, "apiKeys": mapOf(sType), "target": enumS("auto", "agent", "container"), "site": sType}))},
		{"name": "map", "description": "Discover site URLs from /llms.txt, /sitemap.xml, and page links.", "inputSchema": closed(objProp([]string{"url"}, map[string]any{"url": sType, "search": sType, "limit": iType, "includeSubdomains": bType, "includeOutsidePath": bType, "ignoreSitemap": bType, "target": enumS("auto", "agent", "container"), "site": sType}))},
		{"name": "crawl", "description": "Crawl a site up to limit pages or inspect/cancel an existing crawlId.", "inputSchema": closed(objProp(nil, map[string]any{"url": sType, "crawlId": sType, "cancel": bType, "async": bType, "limit": iType, "maxDepth": iType, "allowSubdomains": bType, "includePaths": arrOf(sType), "excludePaths": arrOf(sType), "collectionId": sType, "visibility": enumS("public", "private"), "offset": iType}))},
		{"name": "search", "description": "Search the public web and indexed collections.", "inputSchema": objProp([]string{"query"}, map[string]any{"query": sType, "maxResults": iType, "timeRange": enumS("day", "week", "month", "year"), "includeDomains": arrOf(sType), "excludeDomains": arrOf(sType), "includeRawContent": bType, "checkPromptInjection": bType, "chunksPerSource": iType, "mode": enumS("waterfall", "rrf", "serper"), "providers": arrOf(enumS("serper", "brave", "searxng", "tavily", "cloudflare", "ceramic")), "rerank": map[string]any{"type": []string{"boolean", "string"}, "description": "Rerank results: false, true (operator default) or a model: \"cohere/rerank-5-fast\", \"cohere/rerank-5-pro\", \"cohere/rerank-4-fast\", \"cohere/rerank-4-pro\", \"cohere/rerank-v3.5\", \"mongodb/rerank-2.5\" or \"mongodb/rerank-2.5-lite\" (\"voyage/\" and \"voyageai/\" rerank-2.5 names are accepted as aliases)."}, "detail": enumS("compact", "standard", "full"), "collectionId": sType, "noCache": bType, "visibility": enumS("public", "private")})},
		{"name": "search_collection", "description": "Search indexed Markdown pages inside a named collection.", "inputSchema": closed(objProp([]string{"query"}, map[string]any{"collectionId": sType, "query": sType, "limit": iType, "visibility": enumS("public", "private")}))},
		{"name": "interact", "description": "Execute interactive browser actions (including screenshots) in a caller-bound session.", "inputSchema": closed(objProp(nil, map[string]any{"url": sType, "sessionId": sType, "keepSession": bType, "closeSession": bType, "includeScreenshots": bType, "actions": arrOf(closed(objProp([]string{"type"}, map[string]any{"type": enumS("observe", "click", "fill", "type", "press", "wait", "scroll", "select", "hover", "navigate", "screenshot"), "selector": sType, "ref": iType, "value": sType, "key": sType, "direction": enumS("down", "up"), "url": sType, "waitMs": iType, "screenshot": bType, "fullPage": bType}))), "formats": arrOf(enumS("markdown", "html", "rawHtml", "screenshot", "transcript")), "waitForMs": iType, "waitSelector": sType, "maxChars": iType, "offset": iType, "blockTrackers": bType, "visibility": enumS("public", "private"), "site": sType}))},
		{"name": "read_artifact", "description": "Read a slice of a stored Markdown or raw artifact by artifactId (large downloads have a set:<sha256> ID). " + mcpInlineCapDoc, "inputSchema": closed(objProp([]string{"artifactId"}, map[string]any{"artifactId": sType, "format": enumS("raw", "markdown"), "retention": enumS("transient", "stored"), "offset": iType, "limit": iType, "allowLarge": allowLargeType}))},
		{"name": "search_artifact", "description": "Find text, RE2 regex matches or JSON records (jsonFilter syntax) inside one stored artifact. Pass exactly one of text, pattern or filter. Each match's offset works as read_artifact's offset; follow nextCursor for more. Replies stay under 40000 characters. Match text is untrusted page content.", "inputSchema": closed(objProp([]string{"artifactId"}, map[string]any{"artifactId": sType, "text": sType, "pattern": sType, "filter": sType, "caseSensitive": bType, "context": iType, "limit": iType, "cursor": sType, "format": enumS("raw", "markdown"), "retention": enumS("transient", "stored")}))},
		{"name": "jobs", "description": "Discover and filter structured job postings from ATS boards and JSON-LD. Results include coverage (none|partial|full) and complete; count 0 with coverage none means no board could be read. company resolves through the careers page like domains; boardSource is discovered or guess.", "inputSchema": closed(objProp(nil, map[string]any{"query": sType, "company": sType, "domains": arrOf(sType), "remote": bType, "locations": arrOf(sType), "minBase": nType, "minBaseMode": enumS("floor", "ceiling", "overlap"), "strictPay": bType, "postedWithinDays": iType, "fallbackSearch": bType, "limit": iType, "offset": iType, "cursor": sType, "includeBuiltIn": bType, "includeHybrid": bType, "includePublicFeeds": bType, "mode": enumS("search", "verify"), "verify": arrOf(sType), "urls": arrOf(sType), "exclude": arrOf(closed(objProp(nil, map[string]any{"company": sType, "title": sType, "url": sType}))), "target": enumS("auto", "agent", "container"), "site": sType}))},
		{"name": "company", "description": "Build a sourced company profile from the company website, Wikidata, SEC EDGAR, GitHub, its official job board, and Google Maps when the hub has a key. Every field names its source.", "inputSchema": closed(objProp(nil, map[string]any{"name": sType, "domain": sType, "includeHiring": bType, "includePlaces": bType}))},
		{"name": "salaries", "description": "Aggregate employer-posted pay ranges for a job title from official job boards seen by jobs searches: percentiles by seniority, location and company, with sample postings. Thin data triggers one fresh jobs search.", "inputSchema": closed(objProp([]string{"title"}, map[string]any{"title": sType, "location": sType, "seniority": sType, "company": sType, "currency": sType, "basis": enumS("base", "total", "ote", "all"), "maxAgeDays": iType, "refresh": bType}))},
		{"name": "find_extractors", "description": "Search built-in declarative keyless site adapters.", "inputSchema": closed(objProp([]string{"query"}, map[string]any{"query": sType, "category": enumS("jobs", "finance", "public-records", "research-health", "developer", "genai", "commerce-social"), "limit": iType}))},
		{"name": "catalog", "description": "Extract normalized Shopify or WooCommerce product catalogs and diffs.", "inputSchema": closed(objProp(nil, map[string]any{"url": sType, "catalogId": sType, "platform": enumS("auto", "shopify", "woocommerce"), "collection": sType, "country": sType, "fields": enumS("full", "lean"), "maxPages": iType, "pauseMs": iType, "sync": bType, "offset": iType, "limit": iType, "vendor": anyOf(sType, arrOf(sType)), "productType": anyOf(sType, arrOf(sType)), "availableOnly": bType, "query": sType, "target": enumS("auto", "agent", "container"), "site": sType}))},
		{"name": "agent", "description": "Run a bounded research/extraction agent loop over web & site tools. With artifactId it answers the prompt from that one stored artifact instead, with verified quotes and their offsets, so a large file never has to be read here.", "inputSchema": closed(objProp(nil, map[string]any{"prompt": sType, "agentId": sType, "trace": bType, "cancel": bType, "urls": arrOf(sType), "artifactId": sType, "strictConstrainToURLs": bType, "schema": oType, "effort": enumS("low", "medium", "high"), "maxSteps": iType, "maxPages": iType, "threadId": sType, "zeroDataRetention": bType, "visibility": enumS("public", "private"), "safe": bType, "location": objProp(nil, map[string]any{"country": sType, "languages": arrOf(sType)}), "llm": objProp(nil, map[string]any{"provider": sType, "baseUrl": sType, "model": sType, "apiKey": sType})}))},
		{"name": "discover_mcps", "description": "Search Official MCP Registry, 26 Official Vendor Remote MCPs, and community directories (Smithery, Glama, PulseMCP).", "inputSchema": closed(objProp(nil, map[string]any{"query": sType, "remoteOnly": bType, "limit": iType}))},
		{"name": "query_mcp", "description": "List or invoke tools on a user-connected federated MCP server.", "inputSchema": closed(objProp(nil, map[string]any{"action": enumS("list_connected", "list_tools", "call_tool"), "server": sType, "tool": sType, "arguments": oType, "allowedMcpTools": arrOf(sType), "writeConsent": bType, "refresh": bType}))},
	}
}

// isDispatchableMCPTool reports whether executeMCPToolCall runs name: every listed tool plus the call aliases kept
// for older clients.
func isDispatchableMCPTool(name string) bool {
	switch name {
	case "discover_mcp_servers", "discover_mcps", "call_connected_mcp", "query_mcp":
		return true
	}
	for _, n := range CanonicalMCPToolNames {
		if n == name {
			return true
		}
	}
	return false
}

func requiredScopeForMCPTool(name string, args map[string]any) string {
	switch name {
	case "list_agents", "find_extractors", "read_artifact", "search_artifact", "search_collection", "discover_mcp_servers", "discover_mcps":
		return "crawl:read"
	case "call_connected_mcp", "query_mcp":
		act := firstNonEmpty(strField(args["action"]), "call_tool")
		if act == "list_connected" {
			return "crawl:read"
		}
		return "mcp:call"
	case "fetch_url", "fetch_batch", "scrape", "extract", "map", "crawl", "search", "interact", "jobs", "company", "salaries", "catalog", "agent":
		return "crawl:fetch"
	default:
		return ""
	}
}

func primaryURLFromMCPArgs(args map[string]any) string {
	if u := strings.TrimSpace(strField(args["url"])); u != "" {
		return u
	}
	if urls := stringSliceField(args["urls"]); len(urls) > 0 {
		return urls[0]
	}
	return ""
}

func (h *RouteHandler) checkMCPRobotsBypassAllowed(args map[string]any, targetURLs []string) bool {
	rr, hasRR := args["respectRobots"].(bool)
	rb, hasRB := args["robots"].(bool)
	wantsDisable := (hasRR && !rr) || (hasRB && !rb)
	if !wantsDisable {
		return true
	}
	if len(targetURLs) == 0 {
		return false
	}
	bypassHosts := h.effectiveRobotsBypassHosts()
	for _, u := range targetURLs {
		if !IsRobotBypassedHost(u, bypassHosts) {
			return false
		}
	}
	return true
}

func formatMCPToolPayload(v any, isErr bool) map[string]any {
	b, _ := json.MarshalIndent(v, "", "  ")
	return map[string]any{
		"isError": isErr,
		"content": []map[string]any{{"type": "text", "text": string(b)}},
	}
}

func formatMCPUntrustedText(text string, isErr bool) map[string]any {
	return map[string]any{
		"isError": isErr,
		"content": []map[string]any{{"type": "text", "text": text}},
	}
}

func (h *RouteHandler) executeMCPToolCall(
	ctx context.Context, hdr http.Header, name string, args map[string]any, p AuthPrincipal,
) map[string]any {
	spanAttrs := map[string]any{"mcp.tool.name": name}
	if rawU := primaryURLFromMCPArgs(args); rawU != "" {
		spanAttrs["url.full"] = otel.SanitizeURL(rawU)
	}
	ctx, span, _ := otel.StartChildSpan(ctx, h.deps.OtelExporter, "edgefetch.mcp.tool", 1, spanAttrs)
	isErr := false
	errReason := ""
	defer func() {
		span.SetAttribute("mcp.is_error", isErr)
		span.End(!isErr, errReason)
	}()

	neededScope := requiredScopeForMCPTool(name, args)
	if neededScope != "" && !p.HasScope(neededScope) {
		if !(neededScope == "crawl:read" && p.HasScope("mcp:call") && (name == "call_connected_mcp" || name == "query_mcp")) {
			isErr = true
			errReason = "insufficient_scope"
			return formatMCPToolPayload(map[string]any{
				"ok":       false,
				"error":    "insufficient_scope",
				"required": neededScope,
				"message":  "Insufficient OAuth scope: " + neededScope + " is required.",
			}, true)
		}
	}

	ownerID := p.EffectiveOwnerID()

	switch name {
	case "list_agents":
		if !p.MaySeeFleet() {
			return formatMCPToolPayload(map[string]any{"connected": 0, "agents": []any{}}, false)
		}
		return formatMCPToolPayload(h.listAgents(), false)

	case "find_extractors":
		matches := extract.FindDeclarativeAdapters(strField(args["query"]), strField(args["category"]), intField(args["limit"], 10, 1, 50))
		return formatMCPToolPayload(map[string]any{
			"ok":         true,
			"count":      len(matches),
			"runtime":    "go-declarative",
			"extractors": matches,
		}, false)

	case "read_artifact":
		p := PrincipalFromContext(ctx)
		artID := firstNonEmpty(strField(args["artifactId"]), strField(args["blobSha256"]))
		limit, limitClamped := extract.ClampMCPInlineChars(intField(args["limit"], 0, 0, 1<<30), 32768, 262144, boolField(args["allowLarge"]))
		pg, st, code := h.readArtifact(ctx, ArtifactSliceRequest{
			ArtifactID:    artID,
			OwnerID:       ownerID,
			Visibility:    strField(args["visibility"]),
			CallerIsOwner: p.IsTrueOwner(),
			Format:        strField(args["format"]),
			Offset:        intField(args["offset"], 0, 0, 1<<30),
			Limit:         limit,
		})
		if st != http.StatusOK || pg == nil {
			isErr = true
			errReason = firstNonEmpty(code, "artifact_not_found")
			return formatMCPToolPayload(map[string]any{"ok": false, "status": st, "error": errReason}, true)
		}
		if limitClamped && pg.NextOffset != nil {
			pg.LimitClamped = true
			pg.Hint = mcpInlineCapHint
		}
		return formatMCPToolPayload(pg, false)

	case "search_artifact":
		res, sErr := h.searchArtifact(ctx, ArtifactSliceRequest{
			ArtifactID:    firstNonEmpty(strField(args["artifactId"]), strField(args["blobSha256"])),
			OwnerID:       ownerID,
			Visibility:    strField(args["visibility"]),
			CallerIsOwner: PrincipalFromContext(ctx).IsTrueOwner(),
			Format:        strField(args["format"]),
		}, args, extract.MCPSafeInlineChars)
		if sErr != nil {
			isErr = true
			errReason = sErr.Code
			return formatMCPToolPayload(artifactSearchErrorBody(sErr), true)
		}
		return formatMCPToolPayload(res, false)

	case "search_collection":
		colID := firstNonEmpty(strField(args["collectionId"]), "default")
		q := strField(args["query"])
		hits := h.searchCollectionDocs(ctx, colID, q, ownerID, intField(args["limit"], 10, 1, 100))
		return formatMCPToolPayload(map[string]any{"ok": true, "collectionId": colID, "query": q, "hits": hits}, false)

	case "fetch_url":
		u := strings.TrimSpace(strField(args["url"]))
		if !h.checkMCPRobotsBypassAllowed(args, nonEmptySingleton(u)) {
			isErr = true
			errReason = "robots_bypass_forbidden"
			return formatMCPUntrustedText("Disabling robots.txt via MCP is not permitted.", true)
		}
		pu, err := url.Parse(u)
		if err != nil || pu.Host == "" || h.allowURL(pu) != nil {
			isErr = true
			errReason = "bad_url"
			return formatMCPToolPayload(map[string]any{"ok": false, "error": "bad_url"}, true)
		}
		if h.deps.DispatchFetch == nil {
			isErr = true
			errReason = "hub_unavailable"
			return formatMCPToolPayload(map[string]any{"ok": false, "error": "hub_unavailable"}, true)
		}
		respect := !(args["respectRobots"] == false || args["robots"] == false)
		k := classify.Kind(firstNonEmpty(strField(args["kind"]), string(classify.KindPage)))
		rep, via, st, dErr := h.deps.DispatchFetch(withSetOwner(ctx, ownerID), crawl.FetchCall{
			MaxSeconds: 45,
			Options:    crawl.Options{Concurrency: 1, IncludeBody: true, RespectRobots: crawl.Bool(respect)},
			Requests:   []crawl.Request{{ID: "mcp-1", URL: u, Kind: k, StoreLarge: true}},
		}, strField(args["target"]), strField(args["site"]), hdr)
		if dErr != nil {
			isErr = true
			errReason = dErr.Error()
			return formatMCPToolPayload(map[string]any{"ok": false, "status": st, "error": dErr.Error()}, true)
		}
		isErr = st >= 400
		payloadOut := map[string]any{"ok": !isErr, "via": via, "httpStatus": st, "results": capMCPFetchResultBodies(rep.Results, boolField(args["allowLarge"])), "summary": rep.Summary}
		if len(rep.Trace) > 0 {
			payloadOut["trace"] = rep.Trace
			if bypassHost := crawl.RobotsBypassHostFromTrace(rep.Trace); bypassHost != "" {
				span.SetAttribute("edgefetch.robots.bypassed", true)
				span.SetAttribute("edgefetch.robots.bypass_host", bypassHost)
			}
		}
		return formatMCPToolPayload(payloadOut, isErr)

	case "fetch_batch":
		urls := stringSliceField(args["urls"])
		if !h.checkMCPRobotsBypassAllowed(args, urls) {
			isErr = true
			errReason = "robots_bypass_forbidden"
			return formatMCPUntrustedText("Disabling robots.txt via MCP is not permitted.", true)
		}
		if len(urls) == 0 || len(urls) > 25 {
			isErr = true
			errReason = "invalid_urls"
			return formatMCPUntrustedText("urls must contain 1 to 25 HTTPS URLs", true)
		}
		reqs := make([]crawl.Request, 0, len(urls))
		for i, u := range urls {
			pu, err := url.Parse(u)
			if err != nil || pu.Host == "" || h.allowURL(pu) != nil {
				isErr = true
				errReason = "bad_url"
				return formatMCPToolPayload(map[string]any{"ok": false, "error": "bad_url", "url": u}, true)
			}
			reqs = append(reqs, crawl.Request{ID: "mcp-" + string(rune('1'+i)), URL: u, Kind: classify.KindPage, StoreLarge: true})
		}
		if h.deps.DispatchFetch == nil {
			isErr = true
			errReason = "hub_unavailable"
			return formatMCPToolPayload(map[string]any{"ok": false, "error": "hub_unavailable"}, true)
		}
		respect := !(args["respectRobots"] == false || args["robots"] == false)
		rep, via, st, dErr := h.deps.DispatchFetch(withSetOwner(ctx, ownerID), crawl.FetchCall{
			MaxSeconds: 60,
			Options:    crawl.Options{Concurrency: 4, IncludeBody: true, RespectRobots: crawl.Bool(respect)},
			Requests:   reqs,
		}, strField(args["target"]), strField(args["site"]), hdr)
		if dErr != nil {
			isErr = true
			errReason = dErr.Error()
			return formatMCPToolPayload(map[string]any{"ok": false, "error": dErr.Error()}, true)
		}
		isErr = st >= 400
		payloadOut := map[string]any{"ok": !isErr, "via": via, "httpStatus": st, "results": capMCPFetchResultBodies(rep.Results, boolField(args["allowLarge"])), "summary": rep.Summary}
		if len(rep.Trace) > 0 {
			payloadOut["trace"] = rep.Trace
			if bypassHost := crawl.RobotsBypassHostFromTrace(rep.Trace); bypassHost != "" {
				span.SetAttribute("edgefetch.robots.bypassed", true)
				span.SetAttribute("edgefetch.robots.bypass_host", bypassHost)
			}
		}
		return formatMCPToolPayload(payloadOut, isErr)

	case "scrape":
		u := strings.TrimSpace(strField(args["url"]))
		if !h.checkMCPRobotsBypassAllowed(args, nonEmptySingleton(u)) {
			isErr = true
			errReason = "robots_bypass_forbidden"
			return formatMCPUntrustedText("Disabling robots.txt via MCP is not permitted.", true)
		}
		var req ScrapeRequest
		b, _ := json.Marshal(args)
		_ = json.Unmarshal(b, &req)
		if allowLarge := boolField(args["allowLarge"]); !allowLarge || req.MaxChars > 0 {
			// Without allowLarge the inline Markdown is capped (default and explicit); the rest pages via
			// markdownArtifactId + nextOffset exactly like any other truncated scrape.
			req.MaxChars, _ = extract.ClampMCPInlineChars(req.MaxChars, extract.MCPSafeInlineChars, 500000, allowLarge)
		}
		out, _, st := h.ExecuteScrape(ctx, req, hdr, ownerID)
		delete(out, "_etag")
		if scTrace, ok := out["trace"].([]crawl.TraceStep); ok && len(scTrace) > 0 {
			if bypassHost := crawl.RobotsBypassHostFromTrace(scTrace); bypassHost != "" {
				span.SetAttribute("edgefetch.robots.bypassed", true)
				span.SetAttribute("edgefetch.robots.bypass_host", bypassHost)
			}
		}
		isErr = st != http.StatusOK || out["ok"] == false
		if isErr {
			errReason = firstNonEmpty(strField(out["problem"]), strField(out["error"]), "scrape_failed")
		}
		return formatMCPToolPayload(out, isErr)

	case "extract":
		extURLs := stringSliceField(args["urls"])
		if len(extURLs) == 0 {
			extURLs = nonEmptySingleton(strField(args["url"]))
		}
		if !h.checkMCPRobotsBypassAllowed(args, extURLs) {
			isErr = true
			errReason = "robots_bypass_forbidden"
			return formatMCPUntrustedText("Disabling robots.txt via MCP is not permitted.", true)
		}
		out, via, st := h.ExecuteExtract(ctx, args, hdr, ownerID)
		if extTrace, ok := out["trace"].([]crawl.TraceStep); ok && len(extTrace) > 0 {
			if bypassHost := crawl.RobotsBypassHostFromTrace(extTrace); bypassHost != "" {
				span.SetAttribute("edgefetch.robots.bypassed", true)
				span.SetAttribute("edgefetch.robots.bypass_host", bypassHost)
			}
		}
		isErr = st != http.StatusOK || out["ok"] == false
		if !isErr {
			out["via"] = via // like the hub's extract tool
		}
		return formatMCPToolPayload(out, isErr)

	case "map":
		u := strings.TrimSpace(strField(args["url"]))
		if !h.checkMCPRobotsBypassAllowed(args, nonEmptySingleton(u)) {
			isErr = true
			errReason = "robots_bypass_forbidden"
			return formatMCPUntrustedText("Disabling robots.txt via MCP is not permitted.", true)
		}
		out, via, st := h.ExecuteMap(ctx, args, hdr)
		if mapTrace, ok := out["trace"].([]crawl.TraceStep); ok && len(mapTrace) > 0 {
			if bypassHost := crawl.RobotsBypassHostFromTrace(mapTrace); bypassHost != "" {
				span.SetAttribute("edgefetch.robots.bypassed", true)
				span.SetAttribute("edgefetch.robots.bypass_host", bypassHost)
			}
		}
		isErr = st != http.StatusOK || out["ok"] == false
		out["via"] = via // like the hub's map tool
		return formatMCPToolPayload(out, isErr)

	case "crawl":
		u := strings.TrimSpace(strField(args["url"]))
		if !h.checkMCPRobotsBypassAllowed(args, nonEmptySingleton(u)) {
			isErr = true
			errReason = "robots_bypass_forbidden"
			return formatMCPUntrustedText("Disabling robots.txt via MCP is not permitted.", true)
		}
		if cid := strings.TrimSpace(strField(args["crawlId"])); cid != "" {
			if boolField(args["cancel"]) {
				okC := h.cancelJob(ctx, "crawl", cid, ownerID)
				isErr = !okC
				return formatMCPToolPayload(map[string]any{"ok": okC, "crawlId": cid, "status": "cancelled"}, isErr)
			}
			rec, found := h.getJob(ctx, "crawl", cid, ownerID)
			if !found {
				isErr = true
				return formatMCPToolPayload(map[string]any{"ok": false, "error": "crawl_not_found"}, true)
			}
			return formatMCPToolPayload(rec, false)
		}
		out, st := h.ExecuteCrawl(ctx, args, hdr, ownerID, "")
		if crTrace, ok := out["trace"].([]crawl.TraceStep); ok && len(crTrace) > 0 {
			if bypassHost := crawl.RobotsBypassHostFromTrace(crTrace); bypassHost != "" {
				span.SetAttribute("edgefetch.robots.bypassed", true)
				span.SetAttribute("edgefetch.robots.bypass_host", bypassHost)
			}
		}
		isErr = st >= 400
		return formatMCPToolPayload(out, isErr)

	case "search":
		out, st := h.ExecuteSearch(ctx, args, hdr, ownerID)
		isErr = st != http.StatusOK
		return formatMCPToolPayload(out, isErr)

	case "interact":
		out, _, st := h.ExecuteInteract(ctx, args, hdr, ownerID)
		isErr = st != http.StatusOK || out["ok"] == false
		if isErr {
			errReason = firstNonEmpty(strField(out["error"]), "interact_failed")
		}
		return formatMCPToolPayload(out, isErr)

	case "jobs":
		out, st := h.ExecuteJobs(ctx, args, hdr, ownerID)
		isErr = st != http.StatusOK
		return formatMCPToolPayload(out, isErr)

	case "company":
		out, st := h.ExecuteCompany(ctx, args, hdr, ownerID)
		isErr = st >= 400
		return formatMCPToolPayload(out, isErr)

	case "salaries":
		out, st := h.ExecuteSalaries(ctx, args, hdr, ownerID)
		isErr = st >= 400
		return formatMCPToolPayload(out, isErr)

	case "catalog":
		out, st := h.ExecuteCatalog(ctx, args, hdr, p)
		isErr = st >= 400
		return formatMCPToolPayload(out, isErr)

	case "agent":
		if aid := strings.TrimSpace(strField(args["agentId"])); aid != "" {
			if boolField(args["cancel"]) {
				okC := h.cancelJob(ctx, "agent", aid, ownerID)
				isErr = !okC
				return formatMCPToolPayload(map[string]any{"ok": okC, "id": aid, "status": "cancelled"}, isErr)
			}
			rec, found := h.getJob(ctx, "agent", aid, ownerID)
			if !found {
				isErr = true
				return formatMCPToolPayload(map[string]any{"ok": false, "error": "agent_not_found"}, true)
			}
			return formatMCPToolPayload(rec.Payload, false)
		}
		out, st := h.ExecuteAgent(ctx, args, hdr, p, nil)
		isErr = st >= 400
		return formatMCPToolPayload(out, isErr)

	case "discover_mcp_servers", "discover_mcps":
		out, st := h.ExecuteDiscoverMcpRegistry(ctx, strField(args["query"]), boolField(args["remoteOnly"]), intField(args["limit"], 20, 1, 100))
		isErr = st >= 400
		jb, _ := json.MarshalIndent(out, "", "  ")
		wrapped := mcpfed.FormatFenceSafeUntrustedMCPEnvelope("untrusted_mcp_output", mcpfed.OrderedObject{{Key: "tool", Value: name}}, string(jb), 0)
		return map[string]any{
			"isError":           isErr,
			"content":           []map[string]any{{"type": "text", "text": wrapped}},
			"structuredContent": out,
		}

	case "call_connected_mcp", "query_mcp":
		callArgs := cloneMap(args)
		if callArgs["action"] == nil {
			if strField(callArgs["tool"]) != "" {
				callArgs["action"] = "call_tool"
			} else {
				callArgs["action"] = "list_connected"
			}
		}
		out, st := h.ExecuteFederatedMcpQuery(ctx, callArgs, p)
		isErr = st >= 400 || out["isError"] == true || out["ok"] == false
		jb, _ := json.MarshalIndent(out, "", "  ")
		attrs := mcpfed.OrderedObject{{Key: "tool", Value: name}}
		if srv := strField(out["server"]); srv != "" && mcpfed.IsValidMCPConnectorSlug(srv) {
			attrs = append(attrs, mcpfed.OrderedEntry{Key: "server", Value: srv})
		}
		wrapped := mcpfed.FormatFenceSafeUntrustedMCPEnvelope("untrusted_mcp_output", attrs, string(jb), 0)
		return map[string]any{
			"isError":           isErr,
			"content":           []map[string]any{{"type": "text", "text": wrapped}},
			"structuredContent": out,
		}

	default:
		isErr = true
		errReason = "unknown_tool"
		return formatMCPUntrustedText("Unknown tool: "+name, true)
	}
}

const mcpInlineCapDoc = "Inline text is capped at 40000 characters unless allowLarge:true; when capped the reply carries nextOffset and an artifactId to page with read_artifact."

const mcpInlineCapHint = "Output capped at 40000 characters for MCP clients; call read_artifact with this artifactId and offset=nextOffset for the rest, or pass allowLarge:true."

const mcpLargeTextHint = "This file is too large to return whole. Page it with read_artifact, or find text and records with search_artifact, using artifactId."

// capMCPFetchResultBodies trims each inline fetch body to extract.MCPSafeInlineChars (unless allowLarge) and adds
// the paging fields (offset, nextOffset, hasMore, artifactId) the client needs to read the rest via read_artifact.
func capMCPFetchResultBodies(results []crawl.Result, allowLarge bool) any {
	capChars, _ := extract.ClampMCPInlineChars(0, extract.MCPSafeInlineChars, 0, allowLarge)
	needsCap := false
	for i := range results {
		if results[i].ArtifactSet != nil || (!allowLarge && len(results[i].Body) > capChars) {
			needsCap = true
			break
		}
	}
	if !needsCap {
		return results
	}
	out := make([]map[string]any, 0, len(results))
	for i := range results {
		r := results[i]
		var m map[string]any
		b, _ := json.Marshal(r)
		_ = json.Unmarshal(b, &m)
		if len(r.Body) > capChars {
			cut := capChars
			for cut > 0 && !utf8.RuneStart(r.Body[cut]) {
				cut--
			}
			m["body"] = r.Body[:cut]
			m["truncated"] = true
			m["bodyPreviewTruncated"] = true
			m["bodyOriginalChars"] = len(r.Body)
			m["offset"] = 0
			m["nextOffset"] = cut
			m["hasMore"] = true
			if r.Artifact != nil && r.Artifact.BlobSHA256 != "" {
				m["artifactId"] = r.Artifact.BlobSHA256
				m["hint"] = mcpInlineCapHint
			}
		}
		if set := r.ArtifactSet; set != nil && r.Truncated {
			// The body is the start of a large download the hub keeps whole; offsets count in all of it.
			shown, _ := m["body"].(string)
			m["artifactId"], m["bodyOriginalChars"], m["bodyPreviewTruncated"] = set.ID, set.Bytes, true
			m["offset"], m["nextOffset"], m["hasMore"] = 0, len(shown), true
			m["hint"] = mcpLargeTextHint
		}
		out = append(out, m)
	}
	return out
}

func nonEmptySingleton(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return []string{strings.TrimSpace(s)}
}

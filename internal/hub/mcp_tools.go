package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/bartrumb/edgefetch/v2/docs"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/crawljob"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/mcpfed"
	"github.com/bartrumb/edgefetch/v2/internal/otel"
)

// mcpToolDefinitions are the tools in docs/mcp-tools.json, as tools/list serves them.
var mcpToolDefinitions = func() []map[string]any {
	var tools []map[string]any
	if err := json.Unmarshal(docs.MCPTools, &tools); err != nil {
		panic("docs/mcp-tools.json: " + err.Error())
	}
	for _, t := range tools {
		t["title"] = t["annotations"].(map[string]any)["title"]
	}
	return tools
}()

// CanonicalMCPToolNames lists the tools in tools/list. `discover_mcp_servers` and `call_connected_mcp` stay accepted
// as call aliases.
var CanonicalMCPToolNames = func() []string {
	names := make([]string, len(mcpToolDefinitions))
	for i, t := range mcpToolDefinitions {
		names[i] = t["name"].(string)
	}
	return names
}()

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

func (h *RouteHandler) checkMCPRobotsBypassAllowed(ctx context.Context, args map[string]any, targetURLs []string) bool {
	rr, hasRR := args["respectRobots"].(bool)
	rb, hasRB := args["robots"].(bool)
	wantsDisable := (hasRR && !rr) || (hasRB && !rb)
	if !wantsDisable {
		return true
	}
	if len(targetURLs) == 0 {
		return false
	}
	bypassHosts := h.effectiveRobotsBypassHosts(ctx)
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
		spanAttrs["url.full"] = rawU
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
		if refusal := checkCollectionName(colID, ownerID); refusal != nil {
			isErr, errReason = true, refusal.Code
			return formatMCPToolPayload(refusal.Body(), true)
		}
		q := strField(args["query"])
		hits := h.searchCollectionDocs(ctx, colID, q, ownerID, intField(args["limit"], 10, 1, 100))
		return formatMCPToolPayload(map[string]any{"ok": true, "collectionId": colID, "query": q, "hits": hits}, false)

	case "fetch_url", "fetch_batch":
		out, why := h.fetchPagesForMCP(ctx, span, name == "fetch_batch", args, hdr, p)
		isErr, errReason = out["isError"] == true, why
		return out

	case "scrape":
		u := strings.TrimSpace(strField(args["url"]))
		if !h.checkMCPRobotsBypassAllowed(ctx, args, nonEmptySingleton(u)) {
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
		if !h.checkMCPRobotsBypassAllowed(ctx, args, extURLs) {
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
		if !h.checkMCPRobotsBypassAllowed(ctx, args, nonEmptySingleton(u)) {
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
		if !h.checkMCPRobotsBypassAllowed(ctx, args, nonEmptySingleton(u)) {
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
			return formatMCPToolPayload(asyncJobReply(*rec, intField(args["offset"], 0, 0, crawljob.MaxPages), intField(args["limit"], 0, 0, 50)), false)
		}
		out, st := h.crawlForMCP(ctx, args, hdr, ownerID)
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

const mcpInlineCapHint = "Output capped at 40000 characters for MCP clients; call read_artifact with this artifactId and offset=nextOffset for the rest, or pass allowLarge:true."

func nonEmptySingleton(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return []string{strings.TrimSpace(s)}
}

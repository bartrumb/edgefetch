package hub

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/agentloop"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/crawljob"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/mcpserver"
	"github.com/bartrumb/edgefetch/v2/internal/otel"
)

// mcpToolReply is what a tool returns: a body, or the outcome says what else.
type mcpToolReply struct {
	outcome mcpserver.Outcome
	body    map[string]any
}

func mcpReply(status int, body any) mcpToolReply {
	fields, ok := body.(map[string]any)
	if !ok {
		convertJSON(body, &fields)
	}
	return mcpToolReply{outcome: mcpserver.Outcome{Status: status}, body: fields}
}

// runMCPTool runs a tool whose call internal/mcpserver has checked and whose arguments it has completed.
func (h *RouteHandler) runMCPTool(
	ctx context.Context, span *otel.ActiveSpan, hdr http.Header, call mcpserver.Call, p AuthPrincipal,
) mcpToolReply {
	started := time.Now()
	return ensureMCPEnvelope(ctx, h.dispatchMCPTool(ctx, span, hdr, call, p), started)
}

func ensureMCPEnvelope(ctx context.Context, reply mcpToolReply, started time.Time) mcpToolReply {
	if reply.body == nil {
		return reply
	}
	for k := range reply.body {
		if strings.HasPrefix(k, "_") && k != "_mcpImageData" && k != "_mcpImageMimeType" {
			delete(reply.body, k)
		}
	}
	if results, ok := reply.body["results"].([]map[string]any); ok {
		for _, item := range results {
			stripInternalFields(item)
		}
	} else if results, ok := reply.body["results"].([]any); ok {
		for _, raw := range results {
			if item, ok := raw.(map[string]any); ok {
				stripInternalFields(item)
			}
		}
	}
	if strField(reply.body["via"]) == "" {
		reply.body["via"] = "hub"
	}
	if _, relayed := relayCallerOf(ctx); !relayed {
		validDur := false
		switch d := reply.body["durationMs"].(type) {
		case int:
			validDur = d >= 0
		case int64:
			validDur = d >= 0
		case float64:
			validDur = d >= 0
		}
		if !validDur {
			reply.body["durationMs"] = max(int64(0), time.Since(started).Milliseconds())
		}
	}
	return reply
}

func (h *RouteHandler) dispatchMCPTool(
	ctx context.Context, span *otel.ActiveSpan, hdr http.Header, call mcpserver.Call, p AuthPrincipal,
) mcpToolReply {
	args := map[string]any{}
	convertJSON(call.Args, &args)
	if address := strings.TrimSpace(strField(args["url"])); address != "" {
		span.SetAttribute("url.full", address)
	}
	owner := p.EffectiveOwnerID()
	var out map[string]any
	status := http.StatusOK
	switch call.Name {
	case "list_agents":
		t0 := time.Now()
		if !p.MaySeeFleet() {
			return mcpReply(status, map[string]any{"via": "hub", "durationMs": time.Since(t0).Milliseconds(), "connected": 0})
		}
		var fleet map[string]any
		convertJSON(h.listAgents(), &fleet)
		if fleet == nil {
			fleet = map[string]any{}
		}
		fleet["via"] = "hub"
		fleet["durationMs"] = time.Since(t0).Milliseconds()
		return mcpReply(status, fleet)
	case "find_extractors":
		t0 := time.Now()
		matches := extract.FindDeclarativeAdapters(strField(args["query"]), strField(args["category"]), intField(args["limit"], 10, 1, 50))
		return mcpReply(status, map[string]any{
			"via":        "hub",
			"durationMs": time.Since(t0).Milliseconds(),
			"matches":    matches,
		})
	case "read_artifact", "search_artifact":
		return h.artifactForMCP(ctx, call.Name, args, p)
	case "search_collection":
		t0 := time.Now()
		if refusal := checkCollectionName(strField(args["collectionId"]), owner); refusal != nil {
			return mcpReply(refusal.Status, refusal.Body())
		}
		hits := h.searchCollectionDocs(ctx, strField(args["collectionId"]), strField(args["query"]), owner, intField(args["limit"], 10, 1, 100))
		return mcpReply(status, map[string]any{"via": "hub", "durationMs": time.Since(t0).Milliseconds(), "hits": hits})
	case "fetch_url", "fetch_batch":
		return h.fetchPagesForMCP(ctx, span, call.Name == "fetch_batch", args, hdr, p)
	case "scrape":
		var req ScrapeRequest
		convertJSON(args, &req)
		out, _, status = h.ExecuteScrape(WithPrincipal(ctx, p), req, hdr, owner)
		stripInternalFields(out)
	case "extract", "map":
		run := h.ExecuteMap
		if call.Name == "extract" {
			run = func(ctx context.Context, args map[string]any, hdr http.Header) (map[string]any, string, int) {
				return h.ExecuteExtract(ctx, args, hdr, owner)
			}
		}
		via := ""
		out, via, status = run(ctx, args, hdr)
		out["via"] = via
	case "crawl":
		out, status = h.crawlToolForMCP(ctx, args, hdr, owner)
	case "search":
		if !p.HasScope("crawl:fetch") {
			delete(args, "scrape") // it would read sites
		}
		out, status = h.ExecuteSearch(ctx, args, hdr, owner)
	case "interact":
		out, _, status = h.ExecuteInteract(ctx, args, hdr, owner)
	case "jobs":
		out, status = h.ExecuteJobs(ctx, args, hdr, owner)
	case "company":
		out, status = h.ExecuteCompany(ctx, args, hdr, owner)
	case "salaries":
		out, status = h.ExecuteSalaries(ctx, args, hdr, owner)
	case "catalog":
		out, status = h.ExecuteCatalog(ctx, args, hdr, p)
	case "agent":
		out, status = h.agentToolForMCP(ctx, args, hdr, p)
	case "discover_mcps":
		out, status = h.ExecuteDiscoverMcpRegistry(ctx, strField(args["query"]), boolField(args["remoteOnly"]), intField(args["limit"], 20, 1, 100))
	case "query_mcp":
		out, status = h.ExecuteFederatedMcpQuery(ctx, args, p)
	}
	if steps, ok := out["trace"].([]crawl.TraceStep); ok {
		noteRobotsBypass(span, steps)
	}
	return mcpReply(status, out)
}

// noteRobotsBypass records in the trace for which site robots.txt was ignored, with the owner's permission.
func noteRobotsBypass(span *otel.ActiveSpan, steps []crawl.TraceStep) {
	if host := crawl.RobotsBypassHostFromTrace(steps); host != "" {
		span.SetAttribute("edgefetch.robots.bypassed", true)
		span.SetAttribute("edgefetch.robots.bypass_host", host)
	}
}

func (h *RouteHandler) artifactForMCP(ctx context.Context, name string, args map[string]any, p AuthPrincipal) mcpToolReply {
	req := ArtifactSliceRequest{
		ArtifactID: strField(args["blobSha256"]), OwnerID: p.EffectiveOwnerID(), Visibility: strField(args["visibility"]),
		CallerIsOwner: p.IsTrueOwner(), Format: strField(args["format"]),
		Offset: intField(args["offset"], 0, 0, 1<<30), Limit: intField(args["limit"], 0, 0, 1<<30),
	}
	if name == "search_artifact" {
		t0 := time.Now()
		search, _ := args["args"].(map[string]any)
		found, problem := h.searchArtifact(ctx, req, search, extract.MCPSafeInlineChars)
		if problem != nil {
			return mcpReply(problem.Status, artifactSearchErrorBody(problem))
		}
		var out map[string]any
		convertJSON(found, &out)
		if out == nil {
			out = map[string]any{}
		}
		out["via"] = "hub"
		out["durationMs"] = time.Since(t0).Milliseconds()
		return mcpReply(http.StatusOK, out)
	}
	if req.Format == "image" {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(req.ArtifactID)), "set:") {
			return mcpReply(http.StatusBadRequest, map[string]any{
				"ok":        false,
				"error":     "not_an_image",
				"retryable": false,
				"message":   "Artifact set cannot be returned as an image block.",
			})
		}
		req.Offset = 0
	}
	page, status, code := h.readArtifact(ctx, req)
	if page == nil || status != http.StatusOK {
		return mcpReply(max(status, http.StatusBadRequest), map[string]any{"error": firstNonEmpty(code, "artifact_not_found")})
	}
	if req.Format == "image" || (req.Format == "" && req.Offset == 0) {
		if mime, ok := sniffImageBase64(page.Content); ok {
			const maxBytes = 4 * 1024 * 1024
			// Base64 expands 3 bytes to 4 chars; allow a tiny margin for whitespace/padding.
			maxB64Chars := ((maxBytes+2)/3)*4 + 16
			tooLarge := page.TotalChars > maxB64Chars
			fullB64 := ""
			if !tooLarge {
				if !page.Truncated && page.Offset == 0 {
					fullB64 = page.Content
				} else {
					var sb strings.Builder
					sb.Grow(page.TotalChars)
					off := 0
					for {
						chunkReq := req
						chunkReq.Offset = off
						chunkReq.Limit = 256 << 10
						chunk, cst, _ := h.readArtifact(ctx, chunkReq)
						if chunk == nil || cst != http.StatusOK || len(chunk.Content) == 0 {
							tooLarge = true
							break
						}
						if sb.Len()+len(chunk.Content) > maxB64Chars {
							tooLarge = true
							break
						}
						sb.WriteString(chunk.Content)
						if !chunk.Truncated || chunk.NextOffset == nil || *chunk.NextOffset <= off {
							break
						}
						off = *chunk.NextOffset
					}
					fullB64 = sb.String()
				}
			}
			if !tooLarge {
				cleanB64 := stripBase64Whitespace(fullB64)
				if rawBytes, valid := decodedImageLen(cleanB64); valid && rawBytes <= maxBytes {
					out := map[string]any{
						"artifactId":        page.ArtifactID,
						"format":            "image",
						"mimeType":          mime,
						"totalChars":        page.TotalChars,
						"offset":            0,
						"hasMore":           false,
						"nextOffset":        nil,
						"note":              `Returned as a native MCP image content block; pass format:"raw" to inspect raw base64 text.`,
						"_mcpImageData":     cleanB64,
						"_mcpImageMimeType": mime,
					}
					return mcpReply(http.StatusOK, out)
				}
			}
		}
		if req.Format == "image" {
			return mcpReply(http.StatusBadRequest, map[string]any{
				"ok":        false,
				"error":     "not_an_image",
				"retryable": false,
				"message":   "Artifact is not a supported image (PNG, JPEG, GIF, WebP) or exceeds the 4 MiB inline image limit.",
			})
		}
	}
	return mcpReply(status, page)
}

func stripBase64Whitespace(s string) string {
	if !strings.ContainsAny(s, " \t\r\n") {
		return s
	}
	var sb strings.Builder
	sb.Grow(len(s))
	for i := range len(s) {
		switch s[i] {
		case ' ', '\t', '\r', '\n':
		default:
			sb.WriteByte(s[i])
		}
	}
	return sb.String()
}

func decodedImageLen(cleanB64 string) (int, bool) {
	if len(cleanB64) < 16 || len(cleanB64)%4 != 0 {
		return 0, false
	}
	decoded, err := base64.StdEncoding.DecodeString(cleanB64)
	if err != nil {
		return 0, false
	}
	return len(decoded), len(decoded) >= 12
}

func sniffImageBase64(s string) (mime string, ok bool) {
	trimmed := strings.TrimSpace(s)
	if len(trimmed) < 16 {
		return "", false
	}
	headLen := min(len(trimmed), 24)
	headLen -= headLen % 4
	if headLen < 16 {
		return "", false
	}
	head, err := base64.StdEncoding.DecodeString(trimmed[:headLen])
	if err != nil || len(head) < 12 {
		return "", false
	}
	switch {
	case len(head) >= 8 && head[0] == 0x89 && head[1] == 0x50 && head[2] == 0x4e && head[3] == 0x47 && head[4] == 0x0d && head[5] == 0x0a && head[6] == 0x1a && head[7] == 0x0a:
		mime = "image/png"
	case head[0] == 0xff && head[1] == 0xd8 && head[2] == 0xff:
		mime = "image/jpeg"
	case head[0] == 0x47 && head[1] == 0x49 && head[2] == 0x46 && head[3] == 0x38 && (head[4] == 0x37 || head[4] == 0x39) && head[5] == 0x61:
		mime = "image/gif"
	case head[0] == 0x52 && head[1] == 0x49 && head[2] == 0x46 && head[3] == 0x46 && head[8] == 0x57 && head[9] == 0x45 && head[10] == 0x42 && head[11] == 0x50:
		mime = "image/webp"
	default:
		return "", false
	}
	return mime, true
}

func (h *RouteHandler) crawlToolForMCP(ctx context.Context, args map[string]any, hdr http.Header, owner string) (map[string]any, int) {
	id := strings.TrimSpace(strField(args["crawlId"]))
	if id == "" {
		return h.crawlForMCP(ctx, args, hdr, owner)
	}
	if boolField(args["cancel"]) {
		if !h.cancelJob(ctx, "crawl", id, owner) {
			return map[string]any{"ok": false, "error": "crawl_not_found"}, http.StatusNotFound
		}
		status := jobCancelled
		if rec, found := h.getJob(ctx, "crawl", id, owner); found && rec.Status != "" {
			status = rec.Status
		}
		return map[string]any{"ok": true, "crawlId": id, "status": status}, http.StatusOK
	}
	rec, found := h.getJob(ctx, "crawl", id, owner)
	if !found {
		return map[string]any{"ok": false, "error": "crawl_not_found"}, http.StatusNotFound
	}
	var out map[string]any
	raw, _ := json.Marshal(asyncJobReply(*rec, intField(args["offset"], 0, 0, crawljob.MaxPages), intField(args["limit"], 0, 0, 50)))
	_ = json.Unmarshal(raw, &out)
	return out, http.StatusOK
}

func (h *RouteHandler) agentToolForMCP(ctx context.Context, args map[string]any, hdr http.Header, p AuthPrincipal) (map[string]any, int) {
	id := strings.TrimSpace(strField(args["agentId"]))
	if id == "" {
		return h.ExecuteAgent(ctx, args, hdr, p, nil)
	}
	owner := p.EffectiveOwnerID()
	if boolField(args["cancel"]) {
		if !h.cancelJob(ctx, "agent", id, owner) {
			return map[string]any{"ok": false, "error": "agent_not_found"}, http.StatusNotFound
		}
		status := jobCancelled
		if rec, found := h.getJob(ctx, "agent", id, owner); found && rec.Status != "" {
			status = rec.Status
		}
		return map[string]any{"ok": true, "id": id, "status": status}, http.StatusOK
	}
	rec, found := h.agentRun(ctx, id, owner)
	if !found {
		return map[string]any{"ok": false, "error": "agent_not_found"}, http.StatusNotFound
	}
	if args["trace"] == true {
		return agentloop.StepsReply(*rec), http.StatusOK
	}
	return agentloop.FormatPublicAgentResponse(*rec, false), http.StatusOK
}

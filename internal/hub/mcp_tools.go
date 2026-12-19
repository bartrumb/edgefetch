package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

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
		if !p.MaySeeFleet() {
			return mcpReply(status, map[string]any{"connected": 0})
		}
		var fleet map[string]any
		convertJSON(h.listAgents(), &fleet)
		return mcpReply(status, fleet)
	case "find_extractors":
		return mcpReply(status, map[string]any{
			"matches": extract.FindDeclarativeAdapters(strField(args["query"]), strField(args["category"]), intField(args["limit"], 10, 1, 50)),
		})
	case "read_artifact", "search_artifact":
		return h.artifactForMCP(ctx, call.Name, args, p)
	case "search_collection":
		if refusal := checkCollectionName(strField(args["collectionId"]), owner); refusal != nil {
			return mcpReply(refusal.Status, refusal.Body())
		}
		hits := h.searchCollectionDocs(ctx, strField(args["collectionId"]), strField(args["query"]), owner, intField(args["limit"], 10, 1, 100))
		return mcpReply(status, map[string]any{"hits": hits})
	case "fetch_url", "fetch_batch":
		return h.fetchPagesForMCP(ctx, span, call.Name == "fetch_batch", args, hdr, p)
	case "scrape":
		var req ScrapeRequest
		convertJSON(args, &req)
		out, _, status = h.ExecuteScrape(ctx, req, hdr, owner)
		delete(out, "_etag")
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
		search, _ := args["args"].(map[string]any)
		found, problem := h.searchArtifact(ctx, req, search, extract.MCPSafeInlineChars)
		if problem != nil {
			return mcpReply(problem.Status, artifactSearchErrorBody(problem))
		}
		return mcpReply(http.StatusOK, found)
	}
	page, status, code := h.readArtifact(ctx, req)
	if page == nil || status != http.StatusOK {
		return mcpReply(max(status, http.StatusBadRequest), map[string]any{"error": firstNonEmpty(code, "artifact_not_found")})
	}
	return mcpReply(status, page)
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
		return map[string]any{"ok": true, "crawlId": id, "status": "cancelled"}, http.StatusOK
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
		return map[string]any{"ok": true, "id": id, "status": "cancelled"}, http.StatusOK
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

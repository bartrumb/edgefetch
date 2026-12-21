package hub

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/agent"
	"github.com/bartrumb/edgefetch/v2/internal/mcpserver"
	"github.com/bartrumb/edgefetch/v2/internal/otel"
)

func isAllowedMCPOriginHeader(rawOrigin, hubPublicOrigin string) bool {
	rawOrigin = strings.TrimSpace(rawOrigin)
	if rawOrigin == "" {
		return true
	}
	ou, err := url.Parse(rawOrigin)
	if err != nil || (ou.Scheme != "http" && ou.Scheme != "https") || ou.Host == "" || ou.User != nil {
		return false
	}
	if isLoopbackHostnameOnly(ou.Hostname()) {
		return true
	}
	normalized := strings.ToLower(ou.Scheme + "://" + ou.Host)
	return strings.EqualFold(normalized, strings.TrimRight(strings.TrimSpace(hubPublicOrigin), "/"))
}

func applyMCPResponseCORS(w http.ResponseWriter, r *http.Request) {
	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
		w.Header().Set("Access-Control-Allow-Origin", origin)
		w.Header().Set("Vary", "Origin")
		w.Header().Set("Access-Control-Allow-Methods", "POST, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, X-API-Key, Mcp-Protocol-Version, Mcp-Method, Mcp-Name, Mcp-Session-Id, Traceparent")
		w.Header().Set("Access-Control-Expose-Headers", "Mcp-Protocol-Version, X-Trace-Id, Traceparent")
	}
}

// HandleMCP serves MCP over Streamable HTTP. What a request gets is decided in internal/mcpserver.
func (h *RouteHandler) HandleMCP(w http.ResponseWriter, r *http.Request) {
	origin := h.publicOriginOf(r)
	if !isAllowedMCPOriginHeader(r.Header.Get("Origin"), origin) {
		writeJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": "forbidden_origin"})
		return
	}
	applyMCPResponseCORS(w, r)
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	p := h.principalOf(r)
	if !p.Authenticated {
		w.Header().Set("WWW-Authenticate", "Bearer")
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized"})
		return
	}
	switch r.Method {
	case http.MethodPost:
	case http.MethodDelete: // there are no sessions to end
		w.WriteHeader(http.StatusNoContent)
		return
	default:
		w.Header().Set("Allow", "POST, DELETE, OPTIONS")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	body, tooLarge, err := ReadBoundedBody(w, r, mcpserver.MaxBodyBytes)
	if tooLarge || err != nil {
		status, problem := mcpserver.BodyProblem(tooLarge)
		writeMCP(w, status, p.EffectiveOwnerID() != "owner", problem)
		return
	}

	plan := mcpserver.Open(mcpserver.Request{
		Headers: mcpserver.Headers{
			Version: headerOrNil(r, "Mcp-Protocol-Version"), Method: headerOrNil(r, "Mcp-Method"),
			Name: headerOrNil(r, "Mcp-Name"), HasCookie: r.Header.Get("Cookie") != "" || r.Header.Get("Cookie2") != "",
		},
		Caller: mcpCaller(p, r.UserAgent()),
		Hub:    mcpserver.Hub{Name: "edgefetch-go-hub", Version: agent.Version, Origin: origin, Tools: mcpserver.ToolNames()},
	}, body)
	if plan.Challenge != "" {
		w.Header().Set("WWW-Authenticate", plan.Challenge)
	}
	if plan.Version != "" {
		w.Header().Set("Mcp-Protocol-Version", plan.Version)
	}
	if plan.Problem != nil {
		writeMCP(w, plan.Status, plan.Private, plan.Problem)
		return
	}
	if len(plan.Steps) == 0 {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	answers := make([]mcpserver.Answer, len(plan.Steps))
	replies := make([]map[string]any, len(plan.Steps))
	for i, step := range plan.Steps {
		answers[i] = h.answerMCP(r.Context(), r.Header, step, p)
		replies[i] = answers[i].Reply
		plan.Private = plan.Private || answers[i].Private
	}
	switch first := answers[0]; {
	case plan.Batch:
		writeMCP(w, plan.Status, plan.Private, replies)
	case first.Leading != nil:
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.Header().Set("Cache-Control", mcpCacheControl(plan.Private))
		w.Header().Set("X-Accel-Buffering", "no")
		_, _ = io.WriteString(w, mcpserver.EventStream(append(first.Leading, first.Reply)))
	default:
		writeMCP(w, max(first.Status, plan.Status), plan.Private, first.Reply)
	}
}

func headerOrNil(r *http.Request, name string) *string {
	if values := r.Header.Values(name); len(values) > 0 {
		value := strings.TrimSpace(values[0])
		return &value
	}
	return nil
}

func mcpCaller(p AuthPrincipal, userAgent string) mcpserver.Caller {
	caller := mcpserver.Caller{UserID: p.EffectiveOwnerID(), Role: p.Role, Principal: p.Kind, UserAgent: userAgent}
	if caller.Role == "" && caller.UserID == "owner" {
		caller.Role = "owner"
	}
	for _, scope := range []string{"crawl:read", "crawl:fetch", "mcp:call"} {
		if p.HasScope(scope) {
			caller.Scopes = append(caller.Scopes, scope)
		}
	}
	return caller
}

func mcpCacheControl(private bool) string {
	if private {
		return "private, no-store"
	}
	return "no-store"
}

func writeMCP(w http.ResponseWriter, status int, private bool, reply any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", mcpCacheControl(private))
	w.WriteHeader(status)
	_, _ = w.Write(mcpserver.JSON(reply))
}

// answerMCP runs the tool of a step, if it has one, and returns the answer.
func (h *RouteHandler) answerMCP(ctx context.Context, hdr http.Header, step mcpserver.Step, p AuthPrincipal) mcpserver.Answer {
	if step.Trace == nil {
		return *step.Answer
	}
	ctx, span, _ := otel.StartChildSpan(ctx, h.deps.OtelExporter, "edgefetch.mcp.tool", 1, step.Trace)
	answer := step.Answer
	if answer == nil && len(step.Call.OpenedSites) > 0 {
		answer = step.Call.RefuseSites(h.effectiveRobotsBypassHosts(ctx))
	}
	if answer == nil {
		started := time.Now()
		reply := h.runMCPTool(ctx, span, hdr, *step.Call, p)
		reply.outcome.DurationMs = time.Since(started).Milliseconds()
		finished := mcpserver.Finish(step.Call.State, reply.outcome, step.Call.Body(reply.body))
		finished.FillIn(reply.body)
		answer = &finished
	}
	for name, value := range answer.Trace {
		span.SetAttribute(name, value)
	}
	problem := ""
	if answer.Failed {
		problem = firstNonEmpty(strField(answer.Trace["edgefetch.outcome"]), "mcp_tool_error")
	}
	span.End(!answer.Failed, problem)
	return *answer
}

package agentloop

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"unicode/utf16"

	"github.com/bartrumb/edgefetch/v2/internal/callerinput"
	"github.com/bartrumb/edgefetch/v2/internal/mcpfed"
	"github.com/bartrumb/edgefetch/v2/internal/tenant"
)

const (
	// maxSeedURLs is how many of the given URLs a run starts from.
	maxSeedURLs = 25
	// maxRunsPerUser is how many runs of one user go on at the same time.
	maxRunsPerUser = 4
)

const noLLMMessage = "No LLM provider configured. Set EDGEFETCH_LLM_BASE_URL=http://127.0.0.1:11434/v1 (offline Ollama/LM Studio) or " +
	"OPENAI_API_KEY / ANTHROPIC_API_KEY / GEMINI_API_KEY / Workers AI, or pass llm in the request."

// AgentRequest is a call of /v1/agent and what the hub knows about its caller.
type AgentRequest struct {
	Payload map[string]any `json:"payload"`
	UserID  string         `json:"userId"`
	// MayCallMCP says whether the caller may use connected MCP servers.
	// When Principal is set, Go derives it from Principal and Scopes instead.
	MayCallMCP bool     `json:"mayCallMcp"`
	Principal  string   `json:"principal,omitempty"`
	Scopes     []string `json:"scopes,omitempty"`
	// ActiveRuns counts the runs of this user that are going on.
	ActiveRuns int `json:"activeRuns"`
	// WantsStream is set when the caller asked for an event stream in a header.
	WantsStream bool         `json:"wantsStream"`
	Env         LLMEnvConfig `json:"env"`
	SelfHost    string       `json:"selfHost"`

	// CheckURL replaces the check for public addresses on a hub whose operator allows others.
	CheckURL func(raw string) PublicURLCheckResult `json:"-"`
}

// AgentPlan is what a checked request asks for. The hub adds the ID of the run and what it has itself.
type AgentPlan struct {
	LLM     *ResolvedLLMConfig `json:"llm"`
	LLMInfo map[string]any     `json:"llmInfo,omitempty"`
	Webhook *AgentWebhook      `json:"webhook,omitempty"`
	// Question is set for a question about a stored artifact, Research for all other runs.
	Question *ArtifactQAInput `json:"question,omitempty"`
	Research *ResearchInput   `json:"research,omitempty"`
	MCP      *MCPWishes       `json:"mcp,omitempty"`
	ThreadID string           `json:"threadId,omitempty"`
	Private  bool             `json:"private"`
	// Answer is how the caller gets the result: "wait", "stream" or "later".
	Answer       string `json:"answer"`
	IncludeTrace bool   `json:"includeTrace"`
}

type AgentWebhook struct {
	URL      string         `json:"url"`
	Secret   string         `json:"secret,omitempty"`
	Metadata map[string]any `json:"metadata,omitempty"`
}

// MCPWishes is what a run asks of the caller's connected MCP servers.
type MCPWishes struct {
	Selectors    []string `json:"selectors"`
	AllowedTools []string `json:"allowedTools"`
	PreferMCP    bool     `json:"preferMcp"`
}

// PlanAgentRun checks a request before anything is spent or stored.
func PlanAgentRun(r AgentRequest) (AgentPlan, *AgentRefusal) {
	payload := r.Payload
	checkURL := r.CheckURL
	if checkURL == nil {
		checkURL = func(raw string) PublicURLCheckResult { return ValidatePublicHTTPSTargetURL(raw, r.SelfHost) }
	}
	plan := AgentPlan{Private: callerinput.IsPrivate(payload, r.UserID), IncludeTrace: payload["includeTrace"] == true}
	if callerinput.HasCookies(payload) {
		refused := callerinput.CookiesRefused(false)
		return plan, &AgentRefusal{Status: 400, Code: refused["error"].(string), Message: refused["message"].(string)}
	}
	seeds, refusal := seedURLs(payload["urls"], checkURL)
	if refusal != nil {
		return plan, refusal
	}
	if plan.Webhook, refusal = agentWebhook(payload["webhook"], checkURL); refusal != nil {
		return plan, refusal
	}
	if r.ActiveRuns >= maxRunsPerUser {
		return plan, &AgentRefusal{Status: 429, Code: "user_quota_exceeded", Message: fmt.Sprintf(
			"Per-user concurrent agent limit (%d) exceeded. Please wait for an active run to finish.", maxRunsPerUser)}
	}
	if refusal = plan.chooseLLM(r); refusal != nil {
		return plan, refusal
	}
	keepsNothing := isTrue(payload["zeroDataRetention"]) || isTrue(payload["ephemeral"])
	plan.Answer = "wait"
	switch {
	case r.WantsStream || payload["stream"] == true:
		plan.Answer = "stream"
	case payload["async"] == true && !keepsNothing:
		plan.Answer = "later"
	}
	schema, _ := payload["schema"].(map[string]any)
	if payload["artifactId"] != nil {
		artifactID, _ := payload["artifactId"].(string)
		question, _ := payload["prompt"].(string)
		plan.Question = &ArtifactQAInput{
			ArtifactID: artifactID, Question: question, Schema: schema, Effort: textField(payload, "effort"),
			MaxSteps: numberField(payload, "maxSteps"), MaxPages: numberField(payload, "maxPages"), MaxCredits: numberField(payload, "maxCredits"),
			ZeroDataRetention: keepsNothing, HasLLM: plan.LLM != nil, Request: payload,
		}
		return plan, nil
	}
	mayCallMCP := r.MayCallMCP
	if r.Principal != "" {
		needsScope := strings.HasPrefix(r.Principal, "oauth:") || strings.HasPrefix(r.Principal, "key:")
		mayCallMCP = !needsScope || slices.Contains(r.Scopes, "mcp:call")
	}
	if plan.MCP, refusal = mcpWishes(payload, mayCallMCP); refusal != nil {
		return plan, refusal
	}
	if !keepsNothing {
		plan.ThreadID = textField(payload, "threadId")
	}
	strict := payload["strictConstrainToURLs"]
	if strict == nil {
		strict = payload["strictConstrainToUrls"]
	}
	location, _ := payload["location"].(map[string]any)
	plan.Research = &ResearchInput{
		UserID: r.UserID, Prompt: textField(payload, "prompt"), SeedURLs: seeds, StrictConstrainToURLs: isTrue(strict),
		Effort: textField(payload, "effort"), MaxSteps: numberField(payload, "maxSteps"), MaxPages: numberField(payload, "maxPages"),
		MaxCredits: numberField(payload, "maxCredits"), ZeroDataRetention: keepsNothing, Private: plan.Private,
		SafeSearch: isTrue(payload["safe"]), Country: textField(location, "country"), Languages: textsIn(location["languages"]), Schema: schema,
	}
	return plan, nil
}

func (p *AgentPlan) chooseLLM(r AgentRequest) *AgentRefusal {
	var requested json.RawMessage
	if r.Payload["llm"] != nil {
		requested, _ = json.Marshal(r.Payload["llm"])
	}
	llm := ResolveLLMConfig(ResolveLLMConfigInput{Env: r.Env, RequestLLM: requested, SelfHost: r.SelfHost})
	if !llm.OK {
		return &AgentRefusal{Status: 400, Code: llm.Error, Message: llm.Message}
	}
	if llm.Config == nil {
		if r.Payload["requireLlm"] == true {
			return &AgentRefusal{Status: 503, Code: "llm_not_configured", Message: noLLMMessage}
		}
		return nil
	}
	c := llm.Config
	p.LLM = c
	p.LLMInfo = RedactLLMConfigForLog(&LoggableLLMConfigInput{
		Provider: c.Provider, BaseURL: c.BaseURL, APIKey: c.APIKey, Model: c.Model, IsOfflineLocal: c.IsOfflineLocal,
	})
	return nil
}

func seedURLs(raw any, check func(string) PublicURLCheckResult) ([]string, *AgentRefusal) {
	list, _ := raw.([]any)
	var seeds []string
	for _, item := range list[:min(len(list), maxSeedURLs)] {
		address, _ := item.(string)
		checked := check(address)
		if !checked.OK {
			return nil, &AgentRefusal{Status: 400, Code: "invalid_url", Message: checked.Message}
		}
		if !slices.Contains(seeds, checked.Normalized) {
			seeds = append(seeds, checked.Normalized)
		}
	}
	return seeds, nil
}

func agentWebhook(raw any, check func(string) PublicURLCheckResult) (*AgentWebhook, *AgentRefusal) {
	wanted, isObject := raw.(map[string]any)
	if address, isText := raw.(string); isText && address != "" {
		wanted, isObject = map[string]any{"url": address}, true
	}
	if !isObject {
		return nil, nil
	}
	address, _ := wanted["url"].(string)
	checked := check(address)
	if !checked.OK {
		return nil, &AgentRefusal{Status: 400, Code: "invalid_webhook_url", Message: checked.Message}
	}
	metadata, _ := wanted["metadata"].(map[string]any)
	return &AgentWebhook{URL: checked.Normalized, Secret: textField(wanted, "secret"), Metadata: metadata}, nil
}

func mcpWishes(payload map[string]any, mayCall bool) (*MCPWishes, *AgentRefusal) {
	wishes := &MCPWishes{Selectors: []string{}, AllowedTools: []string{}, PreferMCP: payload["preferMcp"] == true}
	for _, selector := range textsIn(payload["mcpServers"]) {
		if len(selector) <= 253 {
			wishes.Selectors = append(wishes.Selectors, selector)
		}
	}
	tools := payload["allowedMcpTools"]
	list, isList := tools.([]any)
	namesTools := tools != nil && (!isList || len(list) > 0)
	asks := len(wishes.Selectors) > 0 || wishes.PreferMCP || payload["useConnectedMcp"] == true || payload["allowWriteMcpTools"] == true || namesTools
	if asks && !mayCall {
		return nil, &AgentRefusal{Status: 403, Code: "insufficient_scope", Message: "Scope mcp:call is required to use connected MCP servers in /v1/agent."}
	}
	if tools == nil {
		return wishes, nil
	}
	text, _ := json.Marshal(tools)
	allowed, ok, code, message := mcpfed.ParseAllowedMCPTools(text)
	if !ok {
		return nil, &AgentRefusal{Status: 400, Code: code, Message: message}
	}
	wishes.AllowedTools = append(wishes.AllowedTools, allowed...)
	return wishes, nil
}

// isTrue is how JavaScript clients of /v1/agent have always had their flags read: anything but an empty value counts.
func isTrue(v any) bool {
	switch v := v.(type) {
	case nil:
		return false
	case bool:
		return v
	case string:
		return v != ""
	case float64:
		return v != 0
	}
	return true
}

func textField(fields map[string]any, name string) string {
	text, _ := fields[name].(string)
	return strings.TrimSpace(text)
}

func textsIn(raw any) []string {
	list, _ := raw.([]any)
	var out []string
	for _, item := range list {
		if text, isText := item.(string); isText && strings.TrimSpace(text) != "" {
			out = append(out, strings.TrimSpace(text))
		}
	}
	return out
}

func numberField(fields map[string]any, name string) *float64 {
	if n, isNumber := fields[name].(float64); isNumber && !math.IsNaN(n) && !math.IsInf(n, 0) {
		return &n
	}
	return nil
}

// StartedReply is the answer to a call whose run goes on in the background.
func StartedReply(rec AgentRunRecord) map[string]any {
	out := map[string]any{
		"ok": true, "success": true, "id": rec.ID, "threadId": rec.ThreadID, "status": StatusProcessing,
		"routedAdapters": append([]string{}, rec.RoutedAdapters...),
		"url":            "/v1/agent/" + rec.ID, "traceUrl": "/v1/agent/" + rec.ID + "/trace",
	}
	if rec.Visibility == "private" {
		out["visibility"] = "private"
	}
	return out
}

// TraceReply is the answer to a caller who asks for the steps of a run.
func TraceReply(rec AgentRunRecord) map[string]any {
	steps := append([]AgentTraceSpan{}, rec.Trace...)
	out := map[string]any{
		"ok": true, "success": true, "id": rec.ID, "threadId": rec.ThreadID, "status": rec.Status,
		"count": len(steps), "spans": steps, "trace": steps, "events": steps,
	}
	if rec.Visibility == "private" {
		out["visibility"] = "private"
	}
	return out
}

// StepsReply is the shorter answer of the MCP tool, which names the steps once.
func StepsReply(rec AgentRunRecord) map[string]any {
	out := TraceReply(rec)
	for _, field := range []string{"success", "count", "trace", "events"} {
		delete(out, field)
	}
	return out
}

// RefusalReply is the answer to a refused request.
func RefusalReply(refusal AgentRefusal) map[string]any {
	return map[string]any{"ok": false, "success": false, "error": refusal.Code, "message": refusal.Message}
}

// ReplyStatus is the HTTP status of a finished run.
func ReplyStatus(rec AgentRunRecord) int {
	if rec.Status == StatusFailed {
		return 502
	}
	return 200
}

func sliceUTF16Max(s string, maxUnits int) string {
	if maxUnits <= 0 || s == "" {
		return ""
	}
	units := 0
	for i, r := range s {
		n := utf16.RuneLen(r)
		if n < 0 {
			n = 1
		}
		if units+n > maxUnits {
			return s[:i]
		}
		units += n
	}
	return s
}

// StartedWebhookData returns the payload emitted for the agent.started webhook event.
func StartedWebhookData(rec AgentRunRecord) map[string]any {
	return map[string]any{
		"agentId": rec.ID,
		"status":  string(StatusProcessing),
		"prompt":  sliceUTF16Max(rec.Prompt, 200),
	}
}

// EndedWebhookEvent returns the webhook event name for a finished run.
func EndedWebhookEvent(rec AgentRunRecord) string {
	switch rec.Status {
	case StatusCompleted, StatusCancelled:
		return "agent." + string(rec.Status)
	default:
		return "agent.failed"
	}
}

// IsActiveStatus reports whether a run status is still in progress.
func IsActiveStatus(status AgentStatus) bool {
	return status == StatusQueued || status == StatusProcessing
}

// CancelRunRecord transitions an active run to cancelled and builds the cancel reply.
func CancelRunRecord(rec *AgentRunRecord, nowMs int64) (mutated bool, reply map[string]any) {
	if rec == nil {
		return false, map[string]any{"ok": false, "status": 404}
	}
	if IsActiveStatus(rec.Status) {
		rec.Status = StatusCancelled
		rec.StopReason = "cancelled"
		rec.UpdatedAt = nowMs
		finished := nowMs
		rec.FinishedAt = &finished
		mutated = true
	}
	reply = map[string]any{"ok": true, "status": 200}
	if rec.Status != StatusCancelled {
		reply["runStatus"] = string(rec.Status)
	}
	if rec.Visibility == "private" {
		reply["visibility"] = "private"
	}
	return mutated, reply
}

// ReplyAdapterID extracts the adapter label for a tool-call span from an extractorId or jobs sources list.
func ReplyAdapterID(extractorID string, jobSources []string) string {
	if extractorID != "" {
		return extractorID
	}
	if len(jobSources) == 0 {
		return ""
	}
	seen := make(map[string]struct{}, len(jobSources))
	out := make([]string, 0, len(jobSources))
	for _, s := range jobSources {
		if s == "" {
			continue
		}
		if _, dup := seen[s]; !dup {
			seen[s] = struct{}{}
			out = append(out, s)
		}
	}
	return strings.Join(out, ",")
}

// MCPAgentCallPlan describes how the MCP `agent` tool should route an incoming call.
type MCPAgentCallPlan struct {
	RunID     string `json:"runId"`
	IsPrivate bool   `json:"isPrivate"`
	IsMember  bool   `json:"isMember"`
	Cancel    bool   `json:"cancel"`
	Trace     bool   `json:"trace"`
}

// PlanMCPAgentCall reads the routing, visibility, and action flags for an MCP `agent` tool call.
func PlanMCPAgentCall(args map[string]any, userID string) MCPAgentCallPlan {
	runID, _ := args["agentId"].(string)
	return MCPAgentCallPlan{
		RunID:     strings.TrimSpace(runID),
		IsPrivate: callerinput.IsPrivate(args, userID),
		IsMember:  tenant.User(userID) != tenant.Owner,
		Cancel:    args["cancel"] == true,
		Trace:     args["trace"] == true,
	}
}

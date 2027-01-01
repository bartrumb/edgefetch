package agentloop

import (
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/bartrumb/edgefetch/v2/internal/mcpfed"
)

const (
	agentRunTTLMs = 24 * 60 * 60 * 1000
	// Answer lengths of the calls that close a run: the summary, and the JSON for the schema asked for.
	summaryMaxTokens = 1024
	extractMaxTokens = 1800
	// researchParallelCalls is how many tool calls of one model turn are performed, and how many go out together.
	researchParallelCalls = 6
	// minAnswerRunes is the shortest text accepted as the model's answer in a turn that asked for nothing else.
	minAnswerRunes = 20
)

// ResearchInput is one /v1/agent run over the web. The host has already checked the URLs, the caller's rights and the
// model settings.
type ResearchInput struct {
	AgentID               string   `json:"agentId"`
	UserID                string   `json:"userId,omitempty"`
	Prompt                string   `json:"prompt"`
	SeedURLs              []string `json:"seedUrls,omitempty"`
	StrictConstrainToURLs bool     `json:"strictConstrainToURLs,omitempty"`
	Effort                string   `json:"effort,omitempty"`
	MaxSteps              *float64 `json:"maxSteps,omitempty"`
	MaxPages              *float64 `json:"maxPages,omitempty"`
	MaxCredits            *float64 `json:"maxCredits,omitempty"`
	ZeroDataRetention     bool     `json:"zeroDataRetention,omitempty"`
	// Private marks every request of the run, and its record, as the caller's own.
	Private    bool           `json:"private,omitempty"`
	SafeSearch bool           `json:"safeSearch,omitempty"`
	Country    string         `json:"country,omitempty"`
	Languages  []string       `json:"languages,omitempty"`
	Schema     map[string]any `json:"schema,omitempty"`

	HasSearchCollection bool `json:"hasSearchCollection,omitempty"`
	HasArtifacts        bool `json:"hasArtifacts,omitempty"`

	// LLM describes the model for the trace and the reply; nil runs without one. It never holds the API key.
	LLM *ResearchModel `json:"llm,omitempty"`

	// ConnectedMCPs are the servers this run may use, each with only the tools it may call. RoutedMCPs are the slugs of
	// those that match the prompt.
	ConnectedMCPs []ConnectedMCPServerSpec `json:"connectedMcps,omitempty"`
	RoutedMCPs    []string                 `json:"routedMcps,omitempty"`

	PriorThread *AgentRunRecord `json:"priorThread,omitempty"`
	// UTF16 selects the Worker's artifact offsets (UTF-16 code units) over the Go hub's (bytes).
	UTF16 bool  `json:"utf16,omitempty"`
	NowMs int64 `json:"nowMs"`
}

// ResearchModel names the model of a run. Info is the redacted configuration shown to the caller.
type ResearchModel struct {
	Name string         `json:"name"`
	Info map[string]any `json:"info,omitempty"`
}

// ResearchCall is one request the host performs with the caller's own rights. Op is the name of the /v1 operation:
// scrape, search, map, jobs, interact, read_artifact, search_artifact, search_collection or query_mcp.
type ResearchCall struct {
	Op      string         `json:"op"`
	Payload map[string]any `json:"payload"`
	// Tool is the agent tool the call is for, for spans.
	Tool string `json:"tool"`
	// Query is what the model looks for on a page to scrape; an MCP server that can answer instead needs it.
	Query string `json:"query,omitempty"`
	// KeepNothing asks the host not to store the reply.
	KeepNothing bool `json:"keepNothing,omitempty"`
	// OnlyServers, when set, lists the IDs of the connected servers that may read the page instead of the host. The
	// run holds private data then, and an empty list means that no server may.
	OnlyServers *[]string `json:"onlyServers,omitempty"`
}

// ResearchReply is the outcome of one ResearchCall: the operation's own status and body, or MCP when a connected
// server answered.
type ResearchReply struct {
	Status     int                `json:"status"`
	Via        string             `json:"via,omitempty"`
	Body       map[string]any     `json:"body,omitempty"`
	MCP        *ResearchMCPAnswer `json:"mcp,omitempty"`
	StartedAt  int64              `json:"startedAt,omitempty"`
	DurationMs int64              `json:"durationMs,omitempty"`
}

// ResearchMCPAnswer is an answer from a connected MCP server, already checked and wrapped by the host. Preview is nil
// when the host refused the call, which is then not traced.
type ResearchMCPAnswer struct {
	OK       bool               `json:"ok"`
	Text     string             `json:"text"`
	Touched  bool               `json:"touched,omitempty"`
	Source   *AgentSourceRef    `json:"source,omitempty"`
	Evidence *AgentEvidenceItem `json:"evidence,omitempty"`
	Input    map[string]any     `json:"input,omitempty"`
	Preview  map[string]any     `json:"preview,omitempty"`
}

// ResearchTurn is one LLM request.
type ResearchTurn struct {
	Messages    []LLMMessage        `json:"messages"`
	Tools       []LLMToolDefinition `json:"tools,omitempty"`
	JSONMode    bool                `json:"jsonMode,omitempty"`
	Temperature float64             `json:"temperature"`
	MaxTokens   int                 `json:"maxTokens"`
	TimeoutMs   int                 `json:"timeoutMs"`
}

// ResearchNotice is an event for whoever follows the run.
type ResearchNotice struct {
	Event string         `json:"event"`
	Data  map[string]any `json:"data"`
}

// ResearchAction tells the host what to do next: exactly one of LLM, Calls, Synthesis, Done and
// Refusal is set. Close lists
// browser sessions to close, whatever the replies say; Notices are to be passed on first.
type ResearchAction struct {
	LLM   *ResearchTurn  `json:"llm,omitempty"`
	Calls []ResearchCall `json:"calls,omitempty"`
	// Synthesis asks for no I/O. It says that reading is over and the next steps write the answer.
	Synthesis bool             `json:"synthesis,omitempty"`
	Done      bool             `json:"done,omitempty"`
	Close     []ResearchCall   `json:"close,omitempty"`
	Notices   []ResearchNotice `json:"notices,omitempty"`
	// InOrder asks for one call after the other.
	InOrder bool `json:"inOrder,omitempty"`
	// Check says that the run has not begun: its calls find out whether it may, and nothing is stored or told before.
	// Refusal says that it may not.
	Check   bool          `json:"check,omitempty"`
	Refusal *AgentRefusal `json:"refusal,omitempty"`
}

// ResearchEvent reports the outcome of the last action: LLM for a turn, Replies (same order) for calls. Cancelled and
// Error end the run.
type ResearchEvent struct {
	NowMs     int64                    `json:"nowMs"`
	StartedAt int64                    `json:"startedAt,omitempty"`
	LLM       *LLMChatCompletionResult `json:"llm,omitempty"`
	Replies   []ResearchReply          `json:"replies,omitempty"`
	Cancelled bool                     `json:"cancelled,omitempty"`
	Error     string                   `json:"error,omitempty"`
}

// AgentEvidenceItem is text the answer may be written from: a page, a stored slice or an MCP server's output.
type AgentEvidenceItem struct {
	URL       string         `json:"url"`
	Title     string         `json:"title,omitempty"`
	Markdown  string         `json:"markdown"`
	JSON      map[string]any `json:"json,omitempty"`
	FromMCP   bool           `json:"fromMcp,omitempty"`
	MCPServer string         `json:"mcpServer,omitempty"`
	MCPTool   string         `json:"mcpTool,omitempty"`
}

type researchPhase string

const (
	phaseTurn    researchPhase = "turn"    // the model chooses the next tool calls, or answers
	phaseCalls   researchPhase = "calls"   // tool calls are out
	phaseSynth   researchPhase = "synth"   // reading is over
	phaseExtract researchPhase = "extract" // the model fills the schema from the evidence
	phaseFinal   researchPhase = "final"   // the model answers from the conversation; the budget is spent
	phaseSummary researchPhase = "summary" // the model summarizes the evidence
	phaseDone    researchPhase = "done"
)

// toolUse is one tool call of the current round: not yet sent, out at the host (Sent), or answered (Out).
type toolUse struct {
	Call LLMToolCall      `json:"call"`
	Sent *ResearchCall    `json:"sent,omitempty"`
	Out  *ToolResultInput `json:"out,omitempty"`
}

type browserSession struct {
	ID        string `json:"id"`
	URL       string `json:"url"`
	ExpiresAt int64  `json:"expiresAt"`
}

// Research is a /v1/agent run over the web. It is a state machine without I/O: StartResearch returns the first action,
// and Step takes the outcome of each action and returns the next. The Go hub drives it directly and the Worker through
// WASM, so every rule (budgets, the URL constraint, what the model sees, how the answer is written) is here only.
type Research struct {
	// Record is the run as stored and shown to the caller.
	Record AgentRunRecord `json:"record"`
	In     ResearchInput  `json:"in"`
	Phase  researchPhase  `json:"phase"`

	Messages []LLMMessage        `json:"messages,omitempty"`
	Tools    []LLMToolDefinition `json:"tools,omitempty"`
	Round    []toolUse           `json:"round,omitempty"`
	Evidence []AgentEvidenceItem `json:"evidence,omitempty"`
	Session  *browserSession     `json:"session,omitempty"`
	// Artifacts are the stored pages of this run: the only ones it may read when constrained to its URLs.
	Artifacts            []string `json:"artifacts,omitempty"`
	Answer               string   `json:"answer,omitempty"`
	HitBudget            bool     `json:"hitBudget,omitempty"`
	TouchedMCP           bool     `json:"touchedMcp,omitempty"`
	TouchedPrivateData   bool     `json:"touchedPrivateData,omitempty"`
	TouchedNonMCPPrivate bool     `json:"touchedNonMcpPrivate,omitempty"`
	// MCPServersRead holds the IDs of the connected servers whose data the run holds. Once it has any, only these
	// servers may be called: what one server said must not reach another.
	MCPServersRead        []string `json:"mcpServersRead,omitempty"`
	PrePrivateAllowedURLs []string `json:"prePrivateAllowedUrls,omitempty"`
	SynthAt               int64    `json:"synthAt,omitempty"`

	// Only for runs without a model: what is still to read, and whether the web was searched.
	Queue    []LLMToolCall `json:"queue,omitempty"`
	Searched bool          `json:"searched,omitempty"`

	now    int64
	action ResearchAction
}

// StartResearch checks the prompt and returns the run with its first action.
func StartResearch(in ResearchInput) (*Research, ResearchAction, *AgentRefusal) {
	in.Prompt = strings.TrimSpace(in.Prompt)
	if in.Prompt == "" {
		return nil, ResearchAction{}, &AgentRefusal{Status: 400, Code: "missing_prompt", Message: "prompt must be a non-empty string (up to 10,000 chars)"}
	}
	if utf8.RuneCountInString(in.Prompt) > 10_000 {
		return nil, ResearchAction{}, &AgentRefusal{Status: 400, Code: "prompt_too_long", Message: "prompt exceeds 10,000 character maximum"}
	}
	effort, maxSteps, maxPages := ParseEffortBudgets(in.Effort, in.MaxSteps, in.MaxPages, in.MaxCredits)
	in.Country, in.Languages, _ = ParseAgentLocation(in.Country, in.Languages)
	matches := FindRelevantAdapters(FindRelevantAdaptersInput{Query: in.Prompt, URLs: in.SeedURLs, Limit: 8, Routing: true})

	r := &Research{In: in, Phase: phaseTurn, now: in.NowMs}
	for _, seed := range in.SeedURLs {
		r.rememberPublicURL(seed)
	}
	r.Record = AgentRunRecord{
		ID: in.AgentID, UserID: in.UserID, ThreadID: in.AgentID, Status: StatusProcessing, Prompt: in.Prompt,
		URLs: append([]string{}, in.SeedURLs...), StrictConstrainToURLs: in.StrictConstrainToURLs,
		Effort: effort, MaxSteps: maxSteps, MaxPages: maxPages, ZeroDataRetention: in.ZeroDataRetention,
		RoutedMCPs: in.RoutedMCPs, LLMUsed: in.LLM != nil, RoutedAdapters: []string{}, CandidateAdapters: []string{}, Sources: []AgentSourceRef{},
		CreatedAt: r.now, UpdatedAt: r.now, ExpiresAt: r.now + agentRunTTLMs,
	}
	if in.LLM != nil {
		r.Record.LLMInfo = in.LLM.Info
	}
	if in.Private {
		r.Record.Visibility = "private"
	}
	for _, slug := range in.RoutedMCPs {
		r.routeCandidate("mcp:" + slug)
	}
	preview := make([]map[string]any, len(matches))
	for i, m := range matches {
		r.routeCandidate(m.ID)
		preview[i] = map[string]any{"id": m.ID, "category": m.Category, "score": m.Score}
	}
	r.Record.Trace = []AgentTraceSpan{{
		Sequence: 1, SpanID: "sp_router_init", Kind: "router", Name: "dynamic_adapter_router", Status: "ok", StartedAt: r.now,
		Input: map[string]any{
			"query": sliceRunesMax(in.Prompt, 240), "seedUrlCount": len(in.SeedURLs), "totalIndexedAdapters": DefaultTotalIndexedAdapters(),
		},
		OutputPreview: preview,
	}}
	priorID, memory := r.resumeThread()
	r.notify("agent.started", map[string]any{
		"id": r.Record.ID, "threadId": r.Record.ThreadID, "status": r.Record.Status, "effort": effort, "maxSteps": maxSteps,
		"maxPages": maxPages, "routedAdapters": r.Record.RoutedAdapters, "llmUsed": r.Record.LLMUsed,
	})

	if in.LLM == nil {
		r.Record.StepsUsed = 1
		r.planWithoutModel()
		return r, r.nextRound(), nil
	}
	r.Tools = BuildAgentTools(in.StrictConstrainToURLs, in.HasSearchCollection, in.ConnectedMCPs)
	r.Messages = BuildAgentInitialMessages(AgentInitialMessagesInput{
		Prompt: in.Prompt, SeedURLs: in.SeedURLs, StrictConstrainToURLs: in.StrictConstrainToURLs, MaxSteps: maxSteps, MaxPages: maxPages,
		HasConnectedMCPs: len(in.ConnectedMCPs) > 0, InitialMatches: matches, Schema: in.Schema,
		PriorThreadID: priorID, ReplayedPriorThreadEnvelope: memory,
	})
	return r, r.askModel(), nil
}

// resumeThread takes over an earlier run's findings, which count as untrusted text.
func (r *Research) resumeThread() (priorID, memory string) {
	prior := r.In.PriorThread
	r.In.PriorThread = nil
	if prior == nil {
		return "", ""
	}
	r.Record.ThreadID = prior.ThreadID
	r.Record.Sources = append(r.Record.Sources, prior.Sources...)
	switch prior.PrivateRead {
	case PrivateReadServers:
		r.touchMCP()
		for _, id := range prior.PrivateMCPServers {
			if id != "" && !slices.Contains(r.MCPServersRead, id) {
				r.MCPServersRead = append(r.MCPServersRead, id)
			}
		}
	case PrivateReadNone:
		if prior.Visibility == "private" || len(prior.RoutedMCPs) > 0 {
			r.touchMCP()
		}
	case "":
		// A record from before PrivateRead existed does not say what its findings hold.
		if prior.Visibility == "private" || strings.Contains(strings.ToLower(prior.ThreadMemory), "untrusted_mcp") {
			r.TouchedNonMCPPrivate = true
			r.touchPrivateData()
		} else if len(prior.RoutedMCPs) > 0 {
			r.touchMCP()
		}
	default:
		// The findings hold a collection or an artifact, so no connected server may be called either.
		r.TouchedNonMCPPrivate = true
		r.touchPrivateData()
	}
	if prior.ThreadMemory == "" {
		return "", ""
	}
	r.Evidence = append(r.Evidence, AgentEvidenceItem{
		URL: "thread://prior-context", Title: "Prior Thread Findings", Markdown: prior.ThreadMemory, FromMCP: true,
	})
	return prior.ID, WrapConnectorTextForAgentContext(prior.ThreadMemory, 4500, map[string]string{"source": "prior_thread", "threadId": prior.ID})
}

// Step takes the outcome of the last action and returns the next one.
func (r *Research) Step(ev ResearchEvent) ResearchAction {
	r.now, r.action = ev.NowMs, ResearchAction{}
	switch {
	case r.Phase == phaseDone:
		return ResearchAction{Done: true}
	case ev.Error != "":
		r.adoptSessions(ev.Replies)
		r.span(AgentTraceSpan{
			Kind: "error", Name: "unhandled_agent_exception", Status: "error", StartedAt: r.now, OutputPreview: map[string]any{"error": ev.Error},
		})
		return r.fail(ev.Error)
	case ev.Cancelled:
		r.adoptSessions(ev.Replies)
		return r.finish(StatusCancelled, StopCancelled)
	}
	switch {
	case r.Phase == phaseCalls:
		return r.afterCalls(ev.Replies)
	case r.Phase == phaseSynth:
		return r.synthesize()
	case ev.LLM == nil:
		return r.fail("the host sent no reply of the model")
	case r.Phase == phaseTurn:
		return r.afterTurn(*ev.LLM, ev.StartedAt)
	case r.Phase == phaseExtract:
		return r.afterExtract(*ev.LLM)
	case r.Phase == phaseFinal:
		return r.afterFinal(*ev.LLM)
	default:
		return r.afterSummary(*ev.LLM)
	}
}

// askModel starts the next step of the model's loop.
func (r *Research) askModel() ResearchAction {
	r.Phase = phaseTurn
	r.Record.StepsUsed++
	r.action.LLM = r.turn(r.Messages)
	return r.action
}

func (r *Research) turn(messages []LLMMessage) *ResearchTurn {
	return &ResearchTurn{Messages: messages, Tools: r.Tools, Temperature: 0.1, MaxTokens: 2048, TimeoutMs: 45_000}
}

func (r *Research) afterTurn(res LLMChatCompletionResult, startedAt int64) ResearchAction {
	names := make([]string, len(res.ToolCalls))
	for i, tc := range res.ToolCalls {
		names[i] = tc.Name
	}
	preview := map[string]any{"toolCalls": names, "hasText": res.Content != ""}
	if res.Usage != nil {
		preview["usage"] = res.Usage
	}
	if res.Error != "" {
		preview["error"] = res.Error
	}
	r.span(AgentTraceSpan{
		Kind: "llm_turn", Name: r.In.LLM.Name, Status: okStatus(res.OK), StartedAt: startedAt, DurationMs: max(0, r.now-startedAt),
		Input: map[string]any{"step": r.Record.StepsUsed, "toolCount": len(r.Tools)}, OutputPreview: preview,
	})
	if !res.OK {
		if res.Error == "" {
			res.Error = "LLM provider call failed"
		}
		return r.fail(res.Error)
	}
	if len(res.ToolCalls) == 0 {
		r.Answer = res.Content
		return r.startSynthesis()
	}
	// Providers refuse a conversation in which a tool call has no result, so calls over the limit are left out of it.
	calls := res.ToolCalls[:min(researchParallelCalls, len(res.ToolCalls))]
	r.Messages = append(r.Messages, LLMMessage{Role: "assistant", Content: res.Content, ToolCalls: calls})
	for _, tc := range calls {
		r.notify("agent.action", map[string]any{"step": r.Record.StepsUsed, "tool": tc.Name, "arguments": tc.Arguments})
	}
	return r.startRound(calls)
}

func (r *Research) startRound(calls []LLMToolCall) ResearchAction {
	r.Phase, r.Round = phaseCalls, nil
	for _, tc := range calls {
		r.Round = append(r.Round, toolUse{Call: tc})
	}
	return r.sendRound()
}

func (r *Research) roundTouchesPrivateData() (anyPrivate, nonMCPPrivate bool) {
	for i := range r.Round {
		u := &r.Round[i]
		if u.Out != nil {
			continue
		}
		name := u.Call.Name
		switch name {
		case "search_collection":
			if !r.In.StrictConstrainToURLs && r.In.HasSearchCollection {
				anyPrivate, nonMCPPrivate = true, true
			}
		case "read_artifact", "search_artifact":
			id := strings.ToLower(stringArg(u.Call.Arguments, "artifactId", "blobSha256"))
			if !r.In.ZeroDataRetention && r.In.HasArtifacts &&
				(!r.In.StrictConstrainToURLs || slices.Contains(r.Artifacts, artifactKey(id))) &&
				!slices.Contains(r.Artifacts, artifactKey(id)) {
				anyPrivate, nonMCPPrivate = true, true
			}
		default:
			if (name == "query_mcp" || strings.HasPrefix(name, "mcp__")) && len(r.In.ConnectedMCPs) > 0 {
				anyPrivate = true
			}
		}
	}
	return anyPrivate, nonMCPPrivate
}

// sendRound sends every call of the round that can go out now. Browser calls go one at a time: each depends on the
// session the one before it left open.
func (r *Research) sendRound() ResearchAction {
	priorPrivate := r.TouchedPrivateData
	batchPrivate, batchNonMCPPrivate := r.roundTouchesPrivateData()
	if batchNonMCPPrivate {
		r.TouchedNonMCPPrivate = true
		r.touchPrivateData()
	} else if batchPrivate && !priorPrivate {
		r.touchMCP()
	}
	allowBatchMCP := !r.TouchedNonMCPPrivate && (!r.TouchedPrivateData || r.TouchedMCP)
	browsing := false
	var pages []map[string]any
	for i := range r.Round {
		u := &r.Round[i]
		if u.Out != nil || (browsing && u.Call.Name == "interact_browser") {
			continue
		}
		if u.Sent, u.Out = r.planWithMode(u.Call, allowBatchMCP); u.Sent != nil {
			browsing = browsing || u.Sent.Op == "interact"
			if u.Sent.Op == "scrape" {
				pages = append(pages, u.Sent.Payload)
			}
			r.action.Calls = append(r.action.Calls, *u.Sent)
		}
	}
	for _, p := range pages {
		p["maxChars"] = min(pageFetchChars, roundFetchChars/len(pages))
	}
	if len(r.action.Calls) > 0 {
		return r.action
	}
	return r.endRound()
}

func (r *Research) afterCalls(replies []ResearchReply) ResearchAction {
	for i := range r.Round {
		u := &r.Round[i]
		if u.Sent == nil {
			continue
		}
		if len(replies) == 0 {
			return r.fail("the host answered fewer calls than it was given")
		}
		out := r.read(u.Call, *u.Sent, replies[0])
		replies = replies[1:]
		u.Sent, u.Out = nil, &out
	}
	return r.sendRound()
}

// endRound continues once every call of the round has its result.
func (r *Research) endRound() ResearchAction {
	round := r.Round
	r.Round = nil
	if r.In.LLM == nil {
		return r.nextRound()
	}
	results := make([]ToolResultInput, len(round))
	for i, u := range round {
		results[i] = *u.Out
	}
	// The call's ID and name travel outside the capped text, so truncation can never drop them.
	for i, text := range CapStepToolResults(results, ToolResultBudget{}) {
		call := round[i].Call
		r.Messages = append(r.Messages, LLMMessage{Role: "tool", ToolCallID: call.ID, Name: call.Name, Content: text})
	}
	// The budget is spent only when the run wanted more: a page was refused (pageBudgetSpent), or the model still
	// called tools in its last step. Reading exactly MaxPages and then answering is a completed run.
	if r.Record.StepsUsed >= r.Record.MaxSteps {
		r.HitBudget = true
	}
	if r.HitBudget {
		return r.startSynthesis()
	}
	return r.askModel()
}

// planWithoutModel queues what a run without a model reads: up to two matching MCP servers, then the seed URLs.
func (r *Research) planWithoutModel() {
	for _, slug := range r.In.RoutedMCPs[:min(2, len(r.In.RoutedMCPs))] {
		if call, ok := r.autoMCPCall(slug); ok {
			r.Queue = append(r.Queue, call)
		}
	}
	r.queuePages(r.In.SeedURLs)
}

func (r *Research) queuePages(urls []string) {
	for i, u := range urls[:min(r.Record.MaxPages, len(urls))] {
		r.Queue = append(r.Queue, LLMToolCall{
			ID: fmt.Sprintf("page_%d", i+1), Name: "scrape_url", Arguments: map[string]any{"url": u, "query": r.In.Prompt},
		})
	}
}

// autoMCPCall calls a server's first read-only tool with the prompt or the first URL, where its schema has a place.
func (r *Research) autoMCPCall(slug string) (LLMToolCall, bool) {
	i := slices.IndexFunc(r.In.ConnectedMCPs, func(s ConnectedMCPServerSpec) bool { return s.Slug == slug })
	if i < 0 {
		return LLMToolCall{}, false
	}
	for _, t := range r.In.ConnectedMCPs[i].CachedTools {
		if !mcpfed.IsSafeMCPIdentifier(t.Name) || t.ReadOnlyHint == nil || !*t.ReadOnlyHint || (t.DestructiveHint != nil && *t.DestructiveHint) {
			continue
		}
		var schema struct {
			Properties map[string]any `json:"properties"`
		}
		_ = json.Unmarshal(t.InputSchema, &schema)
		args := map[string]any{}
		fill := func(value string, names ...string) {
			for _, n := range names {
				if _, has := schema.Properties[n]; has {
					args[n] = value
					return
				}
			}
		}
		if len(r.In.SeedURLs) > 0 {
			fill(r.In.SeedURLs[0], "url", "uri")
		}
		fill(r.In.Prompt, "query", "q", "search")
		return LLMToolCall{ID: "mcp_" + slug, Name: "query_mcp", Arguments: map[string]any{
			"action": "call_tool", "server": slug, "tool": t.Name, "arguments": args,
		}}, true
	}
	return LLMToolCall{}, false
}

// nextRound continues a run without a model: the queue, then one web search when there is still nothing to read.
func (r *Research) nextRound() ResearchAction {
	if len(r.Queue) == 0 && !r.Searched && len(r.In.SeedURLs) == 0 && !r.In.StrictConstrainToURLs && len(r.Evidence) == 0 {
		r.Searched = true
		r.Queue = []LLMToolCall{{ID: "search", Name: "web_search", Arguments: map[string]any{
			"query": r.In.Prompt, "maxResults": float64(min(5, r.Record.MaxPages)),
		}}}
	}
	if len(r.Queue) == 0 {
		return r.startSynthesis()
	}
	// Pages go out together; an MCP server or a search goes alone, because its answer decides what is read next.
	n := 1
	for r.Queue[0].Name == "scrape_url" && n < min(researchParallelCalls, len(r.Queue)) {
		n++
	}
	calls := r.Queue[:n]
	r.Queue = r.Queue[n:]
	return r.startRound(calls)
}

func (r *Research) private() bool {
	return r.Record.ZeroDataRetention || r.Record.Visibility == "private"
}

func canonicalAllowedURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" {
		return ""
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	if scheme != "http" && scheme != "https" {
		return ""
	}
	u.Scheme = scheme
	u.Host = strings.ToLower(u.Host)
	if u.Path == "" {
		u.Path = "/"
	}
	return u.String()
}

func (r *Research) rememberPublicURL(raw string) {
	if r.TouchedPrivateData {
		return
	}
	cu := canonicalAllowedURL(raw)
	if cu == "" || len(r.PrePrivateAllowedURLs) >= 512 || slices.Contains(r.PrePrivateAllowedURLs, cu) {
		return
	}
	r.PrePrivateAllowedURLs = append(r.PrePrivateAllowedURLs, cu)
}

func (r *Research) isAllowedAfterPrivateRead(target string) bool {
	cu := canonicalAllowedURL(target)
	if cu == "" {
		return false
	}
	if slices.Contains(r.PrePrivateAllowedURLs, cu) {
		return true
	}
	for _, seed := range r.In.SeedURLs {
		if canonicalAllowedURL(seed) == cu {
			return true
		}
	}
	return false
}

// touchPrivateData marks the run private and restricts later outbound fetches to exact URLs seen before private data entered context.
func (r *Research) touchPrivateData() {
	r.TouchedPrivateData = true
	r.Record.Visibility = "private"
}

// touchMCP marks the run private: it holds text from the caller's own servers.
func (r *Research) touchMCP() {
	r.TouchedMCP = true
	r.touchPrivateData()
}

// connectedServerID gives the ID of the server of the run that a selector names, the one AskServers picks for it.
func (r *Research) connectedServerID(selector string) string {
	for _, server := range r.In.ConnectedMCPs {
		if DoesMCPServerSelectorMatchRow(selector, server.ID, server.Slug) {
			if server.ID != "" {
				return server.ID
			}
			return strings.ToLower(server.Slug)
		}
	}
	return ""
}

// noteServerRead records which connected server the text of an answer came from. Text of a server that the run cannot
// name counts as private data of another kind, after which no server may be called.
func (r *Research) noteServerRead(call ResearchCall, answer *ResearchMCPAnswer) {
	selector := ""
	if call.Op == "query_mcp" {
		if stringArg(call.Payload, "action") == "list_connected" {
			return
		}
		selector = stringArg(call.Payload, "server")
	} else if answer.Evidence != nil {
		selector = answer.Evidence.MCPServer
	}
	id := r.connectedServerID(selector)
	if id == "" {
		r.TouchedNonMCPPrivate = true
		return
	}
	if !slices.Contains(r.MCPServersRead, id) {
		r.MCPServersRead = append(r.MCPServersRead, id)
	}
}

// privateRead says for the record what private data the run holds.
func (r *Research) privateRead() (kind string, servers []string) {
	switch {
	case r.TouchedNonMCPPrivate || (r.TouchedPrivateData && !r.TouchedMCP):
		return PrivateReadAny, nil
	case len(r.MCPServersRead) > 0:
		return PrivateReadServers, append([]string{}, r.MCPServersRead...)
	}
	return PrivateReadNone, nil
}

func (r *Research) route(id string) {
	if id != "" && !slices.Contains(r.Record.RoutedAdapters, id) {
		r.Record.RoutedAdapters = append(r.Record.RoutedAdapters, id)
	}
}

func (r *Research) addCandidate(id string) {
	if id != "" && !slices.Contains(r.Record.CandidateAdapters, id) {
		r.Record.CandidateAdapters = append(r.Record.CandidateAdapters, id)
	}
}

func (r *Research) routeCandidate(id string) {
	r.route(id)
	r.addCandidate(id)
}

func (r *Research) addSource(s AgentSourceRef) {
	if s.URL == "" {
		return
	}
	if !slices.ContainsFunc(r.Record.Sources, func(o AgentSourceRef) bool { return o.URL == s.URL }) {
		r.Record.Sources = append(r.Record.Sources, s)
	}
	r.route(s.ExtractorID)
}

func (r *Research) notify(event string, data map[string]any) {
	r.action.Notices = append(r.action.Notices, ResearchNotice{Event: event, Data: data})
}

func (r *Research) span(sp AgentTraceSpan) {
	sp.Sequence = len(r.Record.Trace) + 1
	sp.SpanID = fmt.Sprintf("sp_%d", sp.Sequence)
	r.Record.Trace = append(r.Record.Trace, sp)
	r.Record.UpdatedAt = r.now
	r.notify("agent.trace", spanToMap(sp))
}

func okStatus(ok bool) string {
	if ok {
		return "ok"
	}
	return "error"
}

func spanToMap(sp AgentTraceSpan) map[string]any {
	out := map[string]any{
		"sequence": sp.Sequence, "spanId": sp.SpanID, "kind": sp.Kind, "name": sp.Name, "status": sp.Status,
		"startedAt": sp.StartedAt, "durationMs": sp.DurationMs,
	}
	if sp.Input != nil {
		out["input"] = sp.Input
	}
	if sp.OutputPreview != nil {
		out["outputPreview"] = sp.OutputPreview
	}
	return out
}

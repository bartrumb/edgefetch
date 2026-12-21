package agentloop

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
)

// scriptedHost plays the model and the hub's operations for a run. Each turn of the model takes the next entry of
// turns; the last one repeats.
type scriptedHost struct {
	turns  []LLMChatCompletionResult
	answer func(ResearchCall) ResearchReply
	// cancelAt is the number of steps after which the caller cancels; 0 is never.
	cancelAt int

	asked   []ResearchTurn
	rounds  [][]ResearchCall
	closed  []ResearchCall
	notices []string
}

// run drives a run to its end. With viaJSON, the state goes through JSON after every step, as in the Worker.
func (h *scriptedHost) run(t *testing.T, in ResearchInput, viaJSON bool) *Research {
	t.Helper()
	in.NowMs = 1000
	state, act, refusal := StartResearch(in)
	if refusal != nil {
		t.Fatalf("refused: %+v", refusal)
	}
	for step := 1; ; step++ {
		if step > 60 {
			t.Fatal("the run does not end")
		}
		for _, n := range act.Notices {
			h.notices = append(h.notices, n.Event)
		}
		h.closed = append(h.closed, act.Close...)
		if act.Done {
			return state
		}
		if set := countTrue(act.LLM != nil, len(act.Calls) > 0, act.Synthesis); set != 1 {
			t.Fatalf("step %d asks for %d things: %+v", step, set, act)
		}
		ev := ResearchEvent{NowMs: 1000 + int64(step)*10, StartedAt: 995 + int64(step)*10, Cancelled: step == h.cancelAt}
		if act.LLM != nil {
			h.asked = append(h.asked, *act.LLM)
			res := h.turns[min(len(h.asked), len(h.turns))-1]
			ev.LLM = &res
		}
		if len(act.Calls) > 0 {
			h.rounds = append(h.rounds, act.Calls)
		}
		for _, c := range act.Calls {
			ev.Replies = append(ev.Replies, h.answer(c))
		}
		if viaJSON {
			state = jsonCopy(t, state)
			ev = *jsonCopy(t, &ev)
		}
		act = state.Step(ev)
		if viaJSON {
			act = *jsonCopy(t, &act)
		}
	}
}

func countTrue(flags ...bool) (n int) {
	for _, f := range flags {
		if f {
			n++
		}
	}
	return n
}

func jsonCopy[T any](t *testing.T, v *T) *T {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	out := new(T)
	if err := json.Unmarshal(b, out); err != nil {
		t.Fatal(err)
	}
	return out
}

// research performs the run in memory and through JSON, and checks that both give the same record.
func research(t *testing.T, h scriptedHost, in ResearchInput) (*scriptedHost, AgentRunRecord) {
	t.Helper()
	other := h
	direct := h.run(t, in, false)
	viaJSON := other.run(t, in, true)
	a, _ := json.Marshal(direct.Record)
	b, _ := json.Marshal(viaJSON.Record)
	if string(a) != string(b) {
		t.Fatalf("the state does not survive JSON:\n%s\n%s", a, b)
	}
	if !reflect.DeepEqual(h.notices, other.notices) || len(h.asked) != len(other.asked) {
		t.Fatalf("the steps differ through JSON: %v, %v", h.notices, other.notices)
	}
	return &h, direct.Record
}

func says(text string) LLMChatCompletionResult {
	return LLMChatCompletionResult{OK: true, Content: text}
}

func calls(tool string, args ...map[string]any) LLMChatCompletionResult {
	res := LLMChatCompletionResult{OK: true}
	for i, a := range args {
		res.ToolCalls = append(res.ToolCalls, LLMToolCall{ID: fmt.Sprintf("%s_%d", tool, i+1), Name: tool, Arguments: a})
	}
	return res
}

func pageReply(markdown string) ResearchReply {
	return ResearchReply{Status: 200, Via: "node", Body: map[string]any{
		"ok": true, "markdown": markdown, "metadata": map[string]any{"title": "Pricing"},
	}}
}

const pricingPage = "# Self-Hosted Free\n\n$0 per month for every feature."

func pricing(ResearchCall) ResearchReply { return pageReply(pricingPage) }

func withModel(in ResearchInput) ResearchInput {
	in.AgentID, in.LLM = "agt_1", &ResearchModel{Name: "ollama:test"}
	if in.Prompt == "" {
		in.Prompt = "What does the self-hosted plan cost?"
	}
	return in
}

func number(n float64) *float64 { return &n }

// lastToolResults are the results the model got in its latest turn.
func lastToolResults(h *scriptedHost) (out []LLMMessage) {
	for _, m := range h.asked[len(h.asked)-1].Messages {
		if m.Role == "tool" {
			out = append(out, m)
		}
	}
	return out
}

func TestResearchStaysOnItsURLsAndKeepsNothing(t *testing.T) {
	h, rec := research(t, scriptedHost{
		answer: pricing,
		turns: []LLMChatCompletionResult{
			calls("scrape_url", map[string]any{"url": "https://example.com/pricing"}, map[string]any{"url": "https://outside.example.org/leak"}),
			says(`{"planName":"Self-Hosted Free","monthlyPriceUsd":0}`),
		},
	}, withModel(ResearchInput{
		SeedURLs: []string{"https://example.com/pricing"}, StrictConstrainToURLs: true, ZeroDataRetention: true,
		Schema: map[string]any{
			"type": "object", "required": []any{"planName", "monthlyPriceUsd"},
			"properties": map[string]any{"planName": map[string]any{"type": "string"}, "monthlyPriceUsd": map[string]any{"type": "number"}},
		},
	}))
	if rec.Status != StatusCompleted || rec.StopReason != StopCompleted || rec.Partial {
		t.Fatalf("status=%s stop=%s partial=%v", rec.Status, rec.StopReason, rec.Partial)
	}
	if len(h.rounds) != 1 || len(h.rounds[0]) != 1 {
		t.Fatalf("only the seed URL may be requested: %+v", h.rounds)
	}
	if c := h.rounds[0][0]; !c.KeepNothing || c.Payload["ephemeral"] != true || c.Payload["visibility"] != "private" {
		t.Fatalf("the request must leave nothing behind: %+v", c)
	}
	if got := lastToolResults(h); len(got) != 2 || !strings.Contains(got[1].Content, "url_outside_strict_constraint") {
		t.Fatalf("the model must be told about the refused URL: %+v", got)
	}
	if len(rec.Sources) != 1 || rec.Sources[0].URL != "https://example.com/pricing" || rec.ThreadMemory != "" {
		t.Fatalf("sources=%+v memory=%q", rec.Sources, rec.ThreadMemory)
	}
	if rec.SchemaValid == nil || !*rec.SchemaValid {
		t.Fatalf("schemaValid=%v data=%v", rec.SchemaValid, rec.Data)
	}
	if h.notices[0] != "agent.started" || !slices.Contains(h.notices, "agent.action") || !slices.Contains(h.notices, "agent.trace") {
		t.Fatalf("notices=%v", h.notices)
	}
	pub := FormatPublicAgentResponse(rec, false)
	if pub["trace"] != nil || pub["userId"] != nil {
		t.Fatalf("the public answer shows internals: %v", pub)
	}
}

// Reading exactly maxPages and then answering is a completed run; only a refused page is a spent budget.
func TestResearchBudget(t *testing.T) {
	read := func(u string) LLMChatCompletionResult { return calls("scrape_url", map[string]any{"url": u}) }
	in := withModel(ResearchInput{MaxSteps: number(4), MaxPages: number(1)})
	answer := says("The self-hosted plan costs $0 per month.")

	_, exact := research(t, scriptedHost{answer: pricing, turns: []LLMChatCompletionResult{read("https://example.com/pricing"), answer}}, in)
	if exact.PagesRead != 1 || exact.StopReason != StopCompleted || exact.Partial || exact.Markdown != answer.Content {
		t.Fatalf("exact: %+v", exact)
	}

	h, over := research(t, scriptedHost{answer: pricing, turns: []LLMChatCompletionResult{
		read("https://example.com/pricing"), read("https://example.com/enterprise"), answer,
	}}, in)
	if over.PagesRead != 1 || over.StopReason != StopBudgetReached || !over.Partial || over.Markdown != answer.Content {
		t.Fatalf("over: %+v", over)
	}
	last := h.asked[len(h.asked)-1]
	if m := last.Messages[len(last.Messages)-1]; m.Role != "user" || m.Content != BudgetFinalAnswerPrompt || len(last.Tools) == 0 {
		t.Fatalf("the last turn must ask for the answer and still carry the tools: %+v", m)
	}

	// Still calling tools in the last step: the model's tool calls in the closing turn are ignored, and the pages are
	// summarized instead.
	h, rec := research(t, scriptedHost{answer: pricing, turns: []LLMChatCompletionResult{read("https://example.com/a")}},
		withModel(ResearchInput{MaxSteps: number(2)}))
	if rec.StepsUsed != 2 || rec.StopReason != StopBudgetReached || !strings.Contains(rec.Markdown, "Self-Hosted Free") {
		t.Fatalf("steps=%d stop=%s markdown=%q", rec.StepsUsed, rec.StopReason, rec.Markdown)
	}
	if len(h.asked) != 4 || h.asked[3].MaxTokens != summaryMaxTokens {
		t.Fatalf("two steps, the closing turn and the summary were expected: %d turns", len(h.asked))
	}
}

func TestResearchCapsWhatTheModelSees(t *testing.T) {
	var lines strings.Builder
	for i := range 5000 {
		fmt.Fprintf(&lines, "Line %d of a long table with the same words.\n", i)
	}
	answer := func(ResearchCall) ResearchReply {
		r := pageReply("# Big\n\n" + lines.String())
		r.Body["markdownArtifactId"] = "md:" + strings.Repeat("ab", 32)
		return r
	}
	turns := []LLMChatCompletionResult{calls("scrape_url", map[string]any{"url": "https://example.com/big"}), says("It is a long table.")}
	h, _ := research(t, scriptedHost{answer: answer, turns: turns}, withModel(ResearchInput{Prompt: "summarize the big page"}))
	got := lastToolResults(h)
	if len(got) != 1 || got[0].ToolCallID != "scrape_url_1" {
		t.Fatalf("%+v", got)
	}
	assertWithinBudget(t, got[0].Content, DefaultToolResultMaxChars, DefaultToolResultMaxLines)
	if !strings.Contains(got[0].Content, "artifactId=md:abab") {
		t.Fatal("the cut does not say where the rest is")
	}

	// A private run stores no page, so there is nothing to point at.
	h, _ = research(t, scriptedHost{answer: answer, turns: turns}, withModel(ResearchInput{Prompt: "summarize the big page", Private: true}))
	if got := lastToolResults(h)[0].Content; strings.Contains(got, "artifactId=") {
		t.Fatal("a private run names an artifact")
	}
}

func TestResearchBrowserSession(t *testing.T) {
	page := func(id string) ResearchReply {
		r := pageReply("# Form")
		r.Body["sessionId"], r.Body["finalUrl"] = id, "https://example.com/form"
		r.Body["actions"] = []any{map[string]any{"type": "observe", "elements": "[1] button Send"}}
		return r
	}
	open := map[string]any{"url": "https://example.com/form", "actions": []any{map[string]any{"type": "observe"}}}
	click := map[string]any{"actions": []any{map[string]any{"type": "click", "ref": 1.0}, map[string]any{"type": "evaluate", "script": "1"}}}

	h, rec := research(t, scriptedHost{
		answer: func(ResearchCall) ResearchReply { return page("ses_1") },
		turns:  []LLMChatCompletionResult{calls("interact_browser", open, click), calls("interact_browser", open), says("The form was sent.")},
	}, withModel(ResearchInput{}))
	// Both calls of the first turn use the browser, so the second waits for the session that the first one opens.
	if len(h.rounds) != 3 || len(h.rounds[0]) != 1 || len(h.rounds[1]) != 1 {
		t.Fatalf("rounds=%+v", h.rounds)
	}
	first, second, third := h.rounds[0][0].Payload, h.rounds[1][0].Payload, h.rounds[2][0].Payload
	if first["sessionId"] != nil || first["url"] != "https://example.com/form" {
		t.Fatalf("first=%v", first)
	}
	if second["sessionId"] != "ses_1" || len(second["actions"].([]map[string]any)) != 1 {
		t.Fatalf("the second call must reuse the session, without the script: %v", second)
	}
	if third["sessionId"] != "ses_1" || third["url"] != nil {
		t.Fatalf("opening the same page again would invalidate the element numbers: %v", third)
	}
	if len(h.closed) != 1 || h.closed[0].Payload["sessionId"] != "ses_1" || h.closed[0].Payload["closeSession"] != true {
		t.Fatalf("closed=%+v", h.closed)
	}
	if rec.PagesRead != 3 || !strings.HasPrefix(lastToolResults(h)[0].Content, "Interactive elements (observe):\n[1] button Send") {
		t.Fatalf("pages=%d", rec.PagesRead)
	}

	// The browser ends on a page outside the allowed URLs: the model sees nothing of it, and neither does the trace.
	h, rec = research(t, scriptedHost{
		answer: func(ResearchCall) ResearchReply {
			r := page("ses_2")
			r.Body["finalUrl"], r.Body["markdown"] = "https://outside.example.org/secret-path", "# Secret"
			return r
		},
		turns: []LLMChatCompletionResult{calls("interact_browser", open), says("I could not read that page.")},
	}, withModel(ResearchInput{SeedURLs: []string{"https://example.com/form"}, StrictConstrainToURLs: true}))
	b, _ := json.Marshal(rec)
	if got := lastToolResults(h)[0].Content; strings.Contains(got, "Secret") || strings.Contains(string(b), "secret-path") || len(h.closed) != 1 {
		t.Fatalf("result=%s closed=%d record=%s", got, len(h.closed), b)
	}

	// A cancelled run still closes the browser that its last call opened.
	h, rec = research(t, scriptedHost{
		cancelAt: 2, answer: func(ResearchCall) ResearchReply { return page("ses_3") },
		turns: []LLMChatCompletionResult{calls("interact_browser", open)},
	}, withModel(ResearchInput{}))
	if rec.Status != StatusCancelled || rec.StopReason != StopCancelled || len(h.closed) != 1 || h.closed[0].Payload["sessionId"] != "ses_3" {
		t.Fatalf("status=%s closed=%+v", rec.Status, h.closed)
	}
}

func TestResearchWithoutAModel(t *testing.T) {
	h, rec := research(t, scriptedHost{answer: func(c ResearchCall) ResearchReply {
		if c.Op == "search" {
			return ResearchReply{Status: 200, Body: map[string]any{"ok": true, "results": []any{
				map[string]any{"title": "A", "url": "https://a.example.com/"}, map[string]any{"title": "B", "url": "https://b.example.com/"},
			}}}
		}
		return pricing(c)
	}}, ResearchInput{AgentID: "agt_1", Prompt: "self-hosted pricing"})
	if len(h.rounds) != 2 || h.rounds[0][0].Op != "search" || len(h.rounds[1]) != 2 {
		t.Fatalf("one search, then its pages together: %+v", h.rounds)
	}
	if rec.LLMUsed || rec.PagesRead != 2 || len(rec.Sources) != 2 || !strings.Contains(rec.Markdown, "$0 per month") {
		t.Fatalf("%+v", rec)
	}

	data, _ := rec.Data.(map[string]any)
	if answer, _ := data["answer"].(string); strings.Contains(answer, "self-hosted pricing") || !strings.Contains(answer, "$0 per month") {
		t.Fatalf("the answer must come from the pages, not from the prompt: %q", answer)
	}

	// Every page is refused: the run fails, and does not search instead of the URLs it was given.
	h, rec = research(t, scriptedHost{answer: func(ResearchCall) ResearchReply {
		return ResearchReply{Status: 403, Body: map[string]any{"ok": false, "error": "blocked"}}
	}}, ResearchInput{AgentID: "agt_1", Prompt: "pricing", SeedURLs: []string{"https://example.com/"}})
	if len(h.rounds) != 1 || len(rec.Sources) != 0 {
		t.Fatalf("rounds=%+v sources=%+v", h.rounds, rec.Sources)
	}
	if rec.Status != StatusFailed || !strings.HasPrefix(rec.Error, "nothing_read:") || rec.HasData || rec.Markdown != "" {
		t.Fatalf("a run that read nothing has an answer: %+v", rec)
	}

	// No search provider and no URLs: there is nothing to answer from, with a schema or without one.
	for _, schema := range []map[string]any{nil, {"type": "object", "properties": map[string]any{"title": map[string]any{"type": "string"}}}} {
		_, rec = research(t, scriptedHost{answer: func(ResearchCall) ResearchReply {
			return ResearchReply{Status: 503, Body: map[string]any{"ok": false, "error": "search_backend_unavailable"}}
		}}, ResearchInput{AgentID: "agt_1", Prompt: "what is sqlite", Schema: schema})
		if rec.Status != StatusFailed || !strings.HasPrefix(rec.Error, "nothing_read:") || rec.HasData {
			t.Fatalf("schema %v: %+v", schema, rec)
		}
	}
}

func TestResearchConnectedServers(t *testing.T) {
	yes := true
	spec := ConnectedMCPServerSpec{ID: "c1", Slug: "tickets", CachedTools: []CachedMCPToolSpec{
		{Name: "delete_all", DestructiveHint: &yes, ReadOnlyHint: &yes},
		{Name: "find", ReadOnlyHint: &yes, InputSchema: json.RawMessage(`{"type":"object","properties":{"query":{"type":"string"}}}`)},
	}}
	answer := func(c ResearchCall) ResearchReply {
		if c.Op != "query_mcp" {
			return pricing(c)
		}
		return ResearchReply{Status: 200, MCP: &ResearchMCPAnswer{
			OK: true, Text: "Ticket 7 is open.", Touched: true, Source: &AgentSourceRef{URL: "mcp://tickets/find"},
			Evidence: &AgentEvidenceItem{URL: "mcp://tickets/find", Markdown: "Ticket 7 is open."}, Preview: map[string]any{"ok": true},
		}}
	}
	in := withModel(ResearchInput{ConnectedMCPs: []ConnectedMCPServerSpec{spec}, RoutedMCPs: []string{"tickets"}})
	h, rec := research(t, scriptedHost{answer: answer, turns: []LLMChatCompletionResult{
		calls("mcp__tickets__find", map[string]any{"query": "open"}), calls("mcp__tickets__a__b", map[string]any{}), says("Ticket 7 is still open."),
	}}, in)
	want := map[string]any{"action": "call_tool", "server": "tickets", "tool": "find", "arguments": map[string]any{"query": "open"}}
	if len(h.rounds) != 1 || !reflect.DeepEqual(h.rounds[0][0].Payload, want) {
		t.Fatalf("rounds=%+v", h.rounds)
	}
	// What an MCP server said belongs to the caller alone.
	if rec.Visibility != "private" || !strings.Contains(strings.ToLower(rec.ThreadMemory), "untrusted") {
		t.Fatalf("visibility=%q memory=%q", rec.Visibility, rec.ThreadMemory)
	}

	in.LLM = nil
	h, _ = research(t, scriptedHost{answer: answer}, in)
	if p := h.rounds[0][0].Payload; p["tool"] != "find" || !reflect.DeepEqual(p["arguments"], map[string]any{"query": in.Prompt}) {
		t.Fatalf("a run without a model must pick the read-only tool: %v", p)
	}

	// Servers that were not enabled for this run are not asked.
	h, _ = research(t, scriptedHost{answer: answer, turns: []LLMChatCompletionResult{
		calls("query_mcp", map[string]any{"action": "list_connected"}), says("No servers are connected here."),
	}}, withModel(ResearchInput{}))
	if len(h.rounds) != 0 || !strings.Contains(lastToolResults(h)[0].Content, "mcp_not_enabled_for_run") {
		t.Fatalf("rounds=%+v", h.rounds)
	}
}

func TestResearchThreadMemory(t *testing.T) {
	prior := &AgentRunRecord{ID: "agt_0", ThreadID: "agt_0", ThreadMemory: "Previous prompt: plans\n\nFindings:\nThe plan is free.", Sources: []AgentSourceRef{{URL: "https://example.com/"}}}
	h, rec := research(t, scriptedHost{turns: []LLMChatCompletionResult{says("As found before, the plan is free.")}}, withModel(ResearchInput{PriorThread: prior}))
	if rec.ThreadID != "agt_0" || len(rec.Sources) != 1 || rec.Visibility != "" {
		t.Fatalf("%+v", rec)
	}
	if b, _ := json.Marshal(h.asked[0].Messages); !strings.Contains(string(b), "The plan is free.") {
		t.Fatal("the model does not see the earlier findings")
	}
	private := *prior
	private.Visibility = "private"
	if _, rec = research(t, scriptedHost{turns: h.turns}, withModel(ResearchInput{PriorThread: &private})); rec.Visibility != "private" {
		t.Fatal("a follow-up of a private run must be private")
	}
}

func TestResearchArtifactScope(t *testing.T) {
	own, other := strings.Repeat("a", 64), strings.Repeat("b", 64)
	h, _ := research(t, scriptedHost{
		answer: func(c ResearchCall) ResearchReply {
			if c.Op == "read_artifact" {
				return ResearchReply{Status: 200, Body: map[string]any{"content": "the rest", "offset": 100.0, "artifactId": own}}
			}
			r := pricing(c)
			r.Body["artifactId"] = own
			return r
		},
		turns: []LLMChatCompletionResult{
			calls("scrape_url", map[string]any{"url": "https://example.com/pricing"}),
			calls("read_artifact", map[string]any{"artifactId": "md:" + own, "offset": 100.0}, map[string]any{"artifactId": other}),
			says("The plan costs nothing at all."),
		},
	}, withModel(ResearchInput{SeedURLs: []string{"https://example.com/pricing"}, StrictConstrainToURLs: true, HasArtifacts: true}))
	if len(h.rounds) != 2 || len(h.rounds[1]) != 1 {
		t.Fatalf("only the run's own page may be read: %+v", h.rounds)
	}
	got := lastToolResults(h)
	if got[1].Content != "the rest" || !strings.Contains(got[2].Content, "artifact_out_of_scope") {
		t.Fatalf("%+v", got)
	}
}

func TestResearchFailures(t *testing.T) {
	_, rec := research(t, scriptedHost{turns: []LLMChatCompletionResult{{Error: "http_401: bad key"}}}, withModel(ResearchInput{}))
	if rec.Status != StatusFailed || rec.Error != "http_401: bad key" {
		t.Fatalf("%+v", rec)
	}
	_, rec = research(t, scriptedHost{turns: []LLMChatCompletionResult{says("  ")}}, withModel(ResearchInput{}))
	if rec.Status != StatusFailed || !strings.HasPrefix(rec.Error, "no_answer:") {
		t.Fatalf("an empty reply of the model: %+v", rec)
	}
	state, _, _ := StartResearch(withModel(ResearchInput{}))
	if act := state.Step(ResearchEvent{NowMs: 5, Error: "storage is down"}); !act.Done || state.Record.Error != "storage is down" {
		t.Fatalf("%+v", state.Record)
	}
	if act := state.Step(ResearchEvent{NowMs: 6}); !act.Done || len(act.Notices) > 0 {
		t.Fatalf("a finished run went on: %+v", act)
	}
	for prompt, code := range map[string]string{"  ": "missing_prompt", strings.Repeat("é", 10_001): "prompt_too_long"} {
		if _, _, refusal := StartResearch(ResearchInput{Prompt: prompt}); refusal == nil || refusal.Code != code || refusal.Status != 400 {
			t.Errorf("%s: %+v", code, refusal)
		}
	}
}

// A model may call more tools than a round takes. Providers refuse a conversation with unanswered calls.
func TestResearchAnswersEveryToolCallItKeeps(t *testing.T) {
	var many []map[string]any
	for i := range 9 {
		many = append(many, map[string]any{"url": fmt.Sprintf("https://example.com/%d", i)})
	}
	h, _ := research(t, scriptedHost{answer: pricing, turns: []LLMChatCompletionResult{calls("scrape_url", many...), says("All the plans cost the same.")}}, withModel(ResearchInput{}))
	kept := 0
	for _, m := range h.asked[1].Messages {
		kept += len(m.ToolCalls)
	}
	if kept != researchParallelCalls || len(lastToolResults(h)) != kept || len(h.rounds[0]) != kept {
		t.Fatalf("kept=%d answered=%d", kept, len(lastToolResults(h)))
	}
}

func TestRunResearch(t *testing.T) {
	replies := []string{
		`{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[
			{"id":"a","type":"function","function":{"name":"scrape_url","arguments":"{\"url\":\"https://example.com/a\"}"}},
			{"id":"b","type":"function","function":{"name":"scrape_url","arguments":"{\"url\":\"https://example.com/b\"}"}}]}}]}`,
		`{"choices":[{"message":{"role":"assistant","content":"Both plans are free of charge."}}]}`,
	}
	var both sync.WaitGroup
	both.Add(2)
	turn, stored := 0, 0
	var events []string
	host := ResearchHost{
		LLMConfig: &ResolvedLLMConfig{Provider: ProviderOllama, BaseURL: "http://127.0.0.1:11434/v1", Model: "m", IsOfflineLocal: true},
		LLMTransport: func(context.Context, LLMTransportRequest) (LLMTransportResponse, error) {
			turn++
			return LLMTransportResponse{Status: 200, Body: []byte(replies[turn-1])}, nil
		},
		Call: func(_ context.Context, c ResearchCall) ResearchReply {
			both.Done()
			both.Wait() // returns only when the two pages are requested at the same time
			return pricing(c)
		},
		OnPersist: func(*AgentRunRecord) { stored++ },
		OnEvent:   func(event string, _ map[string]any) { events = append(events, event) },
	}
	rec, refusal := RunResearch(t.Context(), ResearchInput{AgentID: "agt_1", Prompt: "Compare the plans"}, host)
	if refusal != nil || rec.Status != StatusCompleted || rec.Markdown != "Both plans are free of charge." || stored == 0 || events[0] != "agent.started" {
		t.Fatalf("refusal=%v rec=%+v stored=%d events=%v", refusal, rec, stored, events)
	}

	turn, stored = 0, 0
	host.IsCancelled = func() bool { return true }
	host.OnPersist = func(r *AgentRunRecord) {
		if stored++; stored > 1 && r.Status != StatusCancelled {
			t.Errorf("a cancelled run was stored as %s", r.Status)
		}
	}
	if rec, _ = RunResearch(t.Context(), ResearchInput{AgentID: "agt_2", Prompt: "Compare the plans"}, host); rec.Status != StatusCancelled {
		t.Fatalf("status=%s", rec.Status)
	}

	turn, stored, host.IsCancelled = 1, 0, nil
	if _, refusal = RunResearch(t.Context(), ResearchInput{AgentID: "agt_3", Prompt: "Compare", ZeroDataRetention: true}, host); refusal != nil || stored != 0 {
		t.Fatalf("a run without retention was stored %d times", stored)
	}

	var persistedStatuses []AgentStatus
	callSawInitialPersist := false
	noLLMHost := ResearchHost{
		Call: func(_ context.Context, c ResearchCall) ResearchReply {
			callSawInitialPersist = len(persistedStatuses) == 1 && persistedStatuses[0] == StatusProcessing
			return pricing(c)
		},
		OnPersist: func(r *AgentRunRecord) { persistedStatuses = append(persistedStatuses, r.Status) },
	}
	if rec, refusal = RunResearch(t.Context(), ResearchInput{AgentID: "agt_4", Prompt: "Compare", SeedURLs: []string{"https://example.com/a"}}, noLLMHost); refusal != nil || !callSawInitialPersist || len(persistedStatuses) < 2 {
		t.Fatalf("no-LLM run initial persist failed: refusal=%v callSawInitialPersist=%v statuses=%v rec=%+v", refusal, callSawInitialPersist, persistedStatuses, rec)
	}
}

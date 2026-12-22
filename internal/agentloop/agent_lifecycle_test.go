package agentloop

import (
	"strings"
	"testing"
)

func TestAgentLifecycleHelpersAndPrincipalScope(t *testing.T) {
	// Principal + Scopes controls MCP access when Principal is set.
	_, refusal := PlanAgentRun(AgentRequest{
		Payload:   map[string]any{"prompt": "find docs", "useConnectedMcp": true},
		UserID:    "gh_1",
		Principal: "oauth:client-1",
		Scopes:    []string{"crawl:read", "crawl:fetch"},
	})
	if refusal == nil || refusal.Status != 403 || refusal.Code != "insufficient_scope" {
		t.Fatalf("expected 403 insufficient_scope for oauth caller without mcp:call, got %+v", refusal)
	}
	plan, refusal := PlanAgentRun(AgentRequest{
		Payload:   map[string]any{"prompt": "find docs", "useConnectedMcp": true},
		UserID:    "gh_1",
		Principal: "oauth:client-1",
		Scopes:    []string{"crawl:fetch", "mcp:call"},
	})
	if refusal != nil || plan.MCP == nil {
		t.Fatalf("expected allowed MCP plan with mcp:call, got plan=%+v refusal=%+v", plan, refusal)
	}

	// StartedWebhookData slices prompt at 200 UTF-16 code units without splitting surrogate pairs.
	longPrompt := strings.Repeat("a", 199) + "😀tail"
	wh := StartedWebhookData(AgentRunRecord{ID: "agt_1", Prompt: longPrompt})
	if wh["agentId"] != "agt_1" || wh["status"] != "processing" {
		t.Fatalf("unexpected started webhook header: %+v", wh)
	}
	if got := wh["prompt"].(string); got != strings.Repeat("a", 199) {
		t.Fatalf("expected surrogate-safe 199-char prefix, got len=%d %q", len(got), got)
	}

	// EndedWebhookEvent maps status -> event name.
	if got := EndedWebhookEvent(AgentRunRecord{Status: StatusCompleted}); got != "agent.completed" {
		t.Fatalf("got %q", got)
	}
	if got := EndedWebhookEvent(AgentRunRecord{Status: StatusCancelled}); got != "agent.cancelled" {
		t.Fatalf("got %q", got)
	}
	if got := EndedWebhookEvent(AgentRunRecord{Status: StatusFailed}); got != "agent.failed" {
		t.Fatalf("got %q", got)
	}

	// IsActiveStatus and CancelRunRecord.
	if !IsActiveStatus(StatusQueued) || !IsActiveStatus(StatusProcessing) || IsActiveStatus(StatusCompleted) {
		t.Fatalf("unexpected IsActiveStatus results")
	}
	if mut, rep := CancelRunRecord(nil, 100); mut || rep["ok"] != false || rep["status"] != 404 {
		t.Fatalf("nil cancel got mut=%v rep=%+v", mut, rep)
	}
	rec := &AgentRunRecord{ID: "agt_2", Status: StatusProcessing, Visibility: "private"}
	mut, rep := CancelRunRecord(rec, 12345)
	if !mut || rec.Status != StatusCancelled || rec.StopReason != "cancelled" || rec.FinishedAt == nil || *rec.FinishedAt != 12345 {
		t.Fatalf("cancel did not transition active record: mut=%v rec=%+v", mut, rec)
	}
	if rep["ok"] != true || rep["status"] != 200 || rep["visibility"] != "private" {
		t.Fatalf("unexpected cancel reply: %+v", rep)
	}
	mut2, _ := CancelRunRecord(rec, 99999)
	if mut2 {
		t.Fatalf("second cancel should not mutate terminal record")
	}

	// ReplyAdapterID deduplicates job sources and prefers extractorId.
	if got := ReplyAdapterID("lever", []string{"ashby", "greenhouse"}); got != "lever" {
		t.Fatalf("expected lever, got %q", got)
	}
	if got := ReplyAdapterID("", []string{"ashby", "", "greenhouse", "ashby"}); got != "ashby,greenhouse" {
		t.Fatalf("expected ashby,greenhouse, got %q", got)
	}

	// PlanMCPAgentCall.
	mcpPlan := PlanMCPAgentCall(map[string]any{"agentId": "  agt_9  ", "cancel": true, "trace": false}, "gh_42")
	if mcpPlan.RunID != "agt_9" || !mcpPlan.IsMember || !mcpPlan.IsPrivate || !mcpPlan.Cancel || mcpPlan.Trace {
		t.Fatalf("unexpected MCP plan: %+v", mcpPlan)
	}

	// BuildProviderHTTPRequest sets default and explicit TimeoutMs.
	req, err := BuildProviderHTTPRequest(LLMProviderTurnParams{
		Config:   ResolvedLLMConfig{Provider: ProviderOpenAI, BaseURL: "https://api.openai.com/v1", Model: "gpt-4o-mini"},
		Messages: []LLMMessage{{Role: "user", Content: "hi"}},
	})
	if err != nil || req.TimeoutMs != DefaultTurnTimeoutMs {
		t.Fatalf("expected default timeout %d, got req=%+v err=%v", DefaultTurnTimeoutMs, req, err)
	}
	customTimeout := 12_000
	req2, err := BuildProviderHTTPRequest(LLMProviderTurnParams{
		Config:    ResolvedLLMConfig{Provider: ProviderOpenAI, BaseURL: "https://api.openai.com/v1", Model: "gpt-4o-mini"},
		Messages:  []LLMMessage{{Role: "user", Content: "hi"}},
		TimeoutMs: &customTimeout,
	})
	if err != nil || req2.TimeoutMs != 12_000 {
		t.Fatalf("expected custom timeout 12000, got req=%+v err=%v", req2, err)
	}
}

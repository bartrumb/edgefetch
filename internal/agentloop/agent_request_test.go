package agentloop

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func planOf(t *testing.T, body string, change func(*AgentRequest)) (AgentPlan, *AgentRefusal) {
	t.Helper()
	r := AgentRequest{UserID: "owner", MayCallMCP: true, SelfHost: "hub.example.com", Env: LLMEnvConfig{OpenAIAPIKey: "sk-test"}}
	if err := json.Unmarshal([]byte(body), &r.Payload); err != nil {
		t.Fatal(err)
	}
	if change != nil {
		change(&r)
	}
	return PlanAgentRun(r)
}

func TestPlanAgentRunRefusals(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		change     func(*AgentRequest)
		status     int
		code       string
	}{
		{"cookies", `{"prompt":"p","headers":{"cookie":"a=b"}}`, nil, 400, ""},
		{"a private address", `{"prompt":"p","urls":["http://127.0.0.1/"]}`, nil, 400, "invalid_url"},
		{"the hub itself", `{"prompt":"p","urls":["https://hub.example.com/admin"]}`, nil, 400, "invalid_url"},
		{"an address that is no text", `{"prompt":"p","urls":[5]}`, nil, 400, "invalid_url"},
		{"a private webhook", `{"prompt":"p","webhook":"https://10.0.0.1/x"}`, nil, 400, "invalid_webhook_url"},
		{"too many runs", `{"prompt":"p"}`, func(r *AgentRequest) { r.ActiveRuns = 4 }, 429, "user_quota_exceeded"},
		{"a model is required", `{"prompt":"p","requireLlm":true}`, func(r *AgentRequest) { r.Env = LLMEnvConfig{} }, 503, "llm_not_configured"},
		{"connected servers without the scope", `{"prompt":"p","useConnectedMcp":true}`, func(r *AgentRequest) { r.MayCallMCP = false }, 403, "insufficient_scope"},
		{"tool names without the scope", `{"prompt":"p","allowedMcpTools":["a/b"]}`, func(r *AgentRequest) { r.MayCallMCP = false }, 403, "insufficient_scope"},
		{"tool names that are no list", `{"prompt":"p","allowedMcpTools":{"a":1}}`, nil, 400, ""},
	} {
		_, refusal := planOf(t, tc.body, tc.change)
		if refusal == nil || refusal.Status != tc.status || tc.code != "" && refusal.Code != tc.code || refusal.Message == "" {
			t.Errorf("%s: %+v", tc.name, refusal)
		}
	}
}

func TestPlanAgentRunAccepts(t *testing.T) {
	plan, refusal := planOf(t, `{"prompt":" p ","urls":["https://a.example/x","https://a.example/x"],"maxSteps":3,"strictConstrainToUrls":true,
		"mcpServers":[" notion ",""],"allowedMcpTools":["notion/search"],"webhook":{"url":"https://w.example/h","secret":"s","metadata":{"k":1}},"threadId":"agt_0"}`, nil)
	if refusal != nil {
		t.Fatalf("%+v", refusal)
	}
	r := plan.Research
	if r.Prompt != "p" || !reflect.DeepEqual(r.SeedURLs, []string{"https://a.example/x"}) || *r.MaxSteps != 3 || !r.StrictConstrainToURLs || r.UserID != "owner" {
		t.Errorf("research = %+v", r)
	}
	if !reflect.DeepEqual(plan.MCP, &MCPWishes{Selectors: []string{"notion"}, AllowedTools: []string{"notion/search"}}) {
		t.Errorf("wishes = %+v", plan.MCP)
	}
	if plan.Webhook.Secret != "s" || plan.Webhook.Metadata["k"] != 1.0 || plan.ThreadID != "agt_0" {
		t.Errorf("plan = %+v", plan)
	}
	if text, _ := json.Marshal(plan.LLMInfo); strings.Contains(string(text), "sk-test") {
		t.Errorf("the key is in what the run stores about its model: %s", text)
	}
	if plan, refusal := planOf(t, `{"prompt":"which row?","artifactId":"a1"}`, nil); refusal != nil || plan.Question == nil || plan.Research != nil || plan.Question.Question != "which row?" {
		t.Errorf("a question about an artifact: %+v, %+v", plan, refusal)
	}
	// The operator of a hub can allow addresses that are not public.
	plan, refusal = planOf(t, `{"prompt":"p","urls":["http://wiki.lan/"]}`, func(r *AgentRequest) {
		r.CheckURL = func(raw string) PublicURLCheckResult { return PublicURLCheckResult{OK: true, Normalized: raw} }
	})
	if refusal != nil || len(plan.Research.SeedURLs) != 1 {
		t.Errorf("%+v, %+v", plan, refusal)
	}
}

func TestPlanAgentRunAnswer(t *testing.T) {
	stream := func(r *AgentRequest) { r.WantsStream = true }
	for _, tc := range []struct {
		body   string
		change func(*AgentRequest)
		want   string
	}{
		{`{"prompt":"p"}`, nil, "wait"},
		{`{"prompt":"p","async":true}`, nil, "later"},
		{`{"prompt":"p","async":true,"stream":true}`, nil, "stream"},
		{`{"prompt":"p"}`, stream, "stream"},
		{`{"prompt":"p","async":true,"zeroDataRetention":true}`, nil, "wait"}, // nothing is stored that could be asked for later
		{`{"prompt":"p","async":true,"ephemeral":true}`, nil, "wait"},
	} {
		if plan, _ := planOf(t, tc.body, tc.change); plan.Answer != tc.want {
			t.Errorf("%s = %q, want %q", tc.body, plan.Answer, tc.want)
		}
	}
	if plan, _ := planOf(t, `{"prompt":"p","threadId":"t","zeroDataRetention":true}`, nil); plan.ThreadID != "" {
		t.Error("a run that keeps nothing reads no earlier run")
	}
	if plan, _ := planOf(t, `{"prompt":"p","threadId":"t","ephemeral":true}`, nil); plan.ThreadID != "" || !plan.Research.ZeroDataRetention {
		t.Errorf("ephemeral run must not read prior thread and must set ZeroDataRetention: %+v", plan)
	}
	if plan, _ := planOf(t, `{"prompt":"p"}`, func(r *AgentRequest) { r.UserID = "gh_7" }); !plan.Private || !plan.Research.Private {
		t.Error("the run of a member is private")
	}
}

func TestAgentReplies(t *testing.T) {
	rec := AgentRunRecord{ID: "agt_1", ThreadID: "t1", Status: StatusCompleted, Visibility: "private", UserID: "gh_7", Trace: []AgentTraceSpan{{}}}
	started, trace, steps := StartedReply(rec), TraceReply(rec), StepsReply(rec)
	if started["status"] != StatusProcessing || started["url"] != "/v1/agent/agt_1" || started["visibility"] != "private" {
		t.Errorf("started = %v", started)
	}
	if trace["count"] != 1 || trace["events"] == nil || steps["spans"] == nil || steps["events"] != nil {
		t.Errorf("trace = %v, steps = %v", trace, steps)
	}
	for _, reply := range []map[string]any{started, trace, steps} {
		if text, _ := json.Marshal(reply); strings.Contains(string(text), "gh_7") {
			t.Errorf("a reply names the user: %s", text)
		}
	}
	if ReplyStatus(AgentRunRecord{Status: StatusFailed}) != 502 || ReplyStatus(rec) != 200 {
		t.Error("only a failed run answers with an error status")
	}
}

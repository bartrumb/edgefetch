package agentloop

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
)

func TestBuildProviderHTTPRequestMergesConsecutiveUserAndToolTurns(t *testing.T) {
	parallelMsgs := []LLMMessage{
		{Role: "system", Content: "System rules"},
		{Role: "user", Content: "Initial prompt"},
		{Role: "user", Content: "Follow-up clarification"},
		{
			Role:    "assistant",
			Content: "Calling two tools",
			ToolCalls: []LLMToolCall{
				{ID: "call_1", Name: "scrape_url", Arguments: map[string]any{"url": "https://a.example"}},
				{ID: "call_2", Name: "scrape_url", Arguments: map[string]any{"url": "https://b.example"}},
			},
		},
		{Role: "tool", ToolCallID: "call_1", Name: "scrape_url", Content: `{"ok":true,"n":1}`},
		{Role: "tool", ToolCallID: "call_2", Name: "scrape_url", Content: `{"ok":true,"n":2}`},
		BuildBudgetFinalAnswerMessage(),
	}

	// Anthropic: consecutive user/tool messages must merge into single user turns with block arrays.
	anthReq, err := BuildProviderHTTPRequest(LLMProviderTurnParams{
		Config:   ResolvedLLMConfig{Provider: ProviderAnthropic, BaseURL: "https://api.anthropic.com/v1", APIKey: "k", Model: "claude-haiku-4-5"},
		Messages: parallelMsgs,
	})
	if err != nil {
		t.Fatalf("anthropic BuildProviderHTTPRequest: %v", err)
	}
	var anthBody struct {
		Messages []struct {
			Role    string `json:"role"`
			Content any    `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal([]byte(anthReq.Body), &anthBody); err != nil {
		t.Fatalf("unmarshal anthropic body: %v", err)
	}
	if len(anthBody.Messages) != 3 {
		t.Fatalf("expected 3 merged anthropic turns (user, assistant, user), got %d: %s", len(anthBody.Messages), anthReq.Body)
	}
	for i := 1; i < len(anthBody.Messages); i++ {
		if anthBody.Messages[i].Role == "user" && anthBody.Messages[i-1].Role == "user" {
			t.Fatalf("consecutive user roles in anthropic payload: %s", anthReq.Body)
		}
	}
	firstBlocks, ok := anthBody.Messages[0].Content.([]any)
	if !ok || len(firstBlocks) != 2 {
		t.Fatalf("expected 2 merged text blocks in first anthropic user turn, got %#v", anthBody.Messages[0].Content)
	}
	lastBlocks, ok := anthBody.Messages[2].Content.([]any)
	if !ok || len(lastBlocks) != 3 {
		t.Fatalf("expected 3 merged blocks (2 tool_result + 1 text) in final anthropic user turn, got %#v", anthBody.Messages[2].Content)
	}
	if lastBlocks[0].(map[string]any)["type"] != "tool_result" || lastBlocks[1].(map[string]any)["type"] != "tool_result" || lastBlocks[2].(map[string]any)["type"] != "text" {
		t.Fatalf("unexpected block types in final anthropic user turn: %#v", lastBlocks)
	}

	// Anthropic: user followed directly by tool normalizes string user content to text block.
	userThenToolReq, err := BuildProviderHTTPRequest(LLMProviderTurnParams{
		Config: ResolvedLLMConfig{Provider: ProviderAnthropic, BaseURL: "https://api.anthropic.com/v1", APIKey: "k", Model: "claude-haiku-4-5"},
		Messages: []LLMMessage{
			{Role: "user", Content: "Seed text"},
			{Role: "tool", ToolCallID: "t1", Name: "scrape_url", Content: "tool out"},
		},
	})
	if err != nil {
		t.Fatalf("anthropic user+tool request: %v", err)
	}
	var utBody struct {
		Messages []struct {
			Role    string           `json:"role"`
			Content []map[string]any `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal([]byte(userThenToolReq.Body), &utBody); err != nil {
		t.Fatalf("unmarshal user+tool body: %v", err)
	}
	if len(utBody.Messages) != 1 || len(utBody.Messages[0].Content) != 2 ||
		utBody.Messages[0].Content[0]["type"] != "text" || utBody.Messages[0].Content[0]["text"] != "Seed text" ||
		utBody.Messages[0].Content[1]["type"] != "tool_result" {
		t.Fatalf("unexpected user+tool merge: %+v", utBody.Messages)
	}

	// Gemini: consecutive user/tool messages must merge into single user contents entries with combined parts.
	gemReq, err := BuildProviderHTTPRequest(LLMProviderTurnParams{
		Config:   ResolvedLLMConfig{Provider: ProviderGemini, BaseURL: "https://generativelanguage.googleapis.com/v1beta", APIKey: "k", Model: "gemini-2.5-flash"},
		Messages: parallelMsgs,
	})
	if err != nil {
		t.Fatalf("gemini BuildProviderHTTPRequest: %v", err)
	}
	var gemBody struct {
		Contents []struct {
			Role  string           `json:"role"`
			Parts []map[string]any `json:"parts"`
		} `json:"contents"`
	}
	if err := json.Unmarshal([]byte(gemReq.Body), &gemBody); err != nil {
		t.Fatalf("unmarshal gemini body: %v", err)
	}
	if len(gemBody.Contents) != 3 {
		t.Fatalf("expected 3 merged gemini turns (user, model, user), got %d: %s", len(gemBody.Contents), gemReq.Body)
	}
	for i := 1; i < len(gemBody.Contents); i++ {
		if gemBody.Contents[i].Role == "user" && gemBody.Contents[i-1].Role == "user" {
			t.Fatalf("consecutive user roles in gemini payload: %s", gemReq.Body)
		}
	}
	if len(gemBody.Contents[0].Parts) != 2 || gemBody.Contents[0].Parts[0]["text"] != "Initial prompt" || gemBody.Contents[0].Parts[1]["text"] != "Follow-up clarification" {
		t.Fatalf("unexpected merged gemini initial user parts: %+v", gemBody.Contents[0].Parts)
	}
	finalParts := gemBody.Contents[2].Parts
	if len(finalParts) != 3 || finalParts[0]["functionResponse"] == nil || finalParts[1]["functionResponse"] == nil || finalParts[2]["text"] == nil {
		t.Fatalf("expected 2 functionResponse + 1 text in final gemini user turn, got %+v", finalParts)
	}
}

func TestIsURLAllowedByConstraintRejectsBypassAndNormalizesPaths(t *testing.T) {
	seeds := []string{"https://docs.example.com/guide/", "https://docs.example.com/v1/old/../v2"}
	allowed := []string{
		"https://docs.example.com/guide",
		"https://docs.example.com/guide/",
		"https://docs.example.com/guide/getting-started",
		"https://docs.example.com/guide/sub/../intro",
		"https://docs.example.com:443/guide/page",
		"https://docs.example.com/v1/v2/reference",
		"https://docs.example.com/guide?next=https%3A%2F%2Fother.example%2Fa%2Eb",
	}
	for _, u := range allowed {
		if !IsURLAllowedByConstraint(u, seeds, true) {
			t.Errorf("expected allowed URL %q", u)
		}
	}

	blocked := []string{
		"https://docs.example.com/guide/../admin",
		"https://docs.example.com/guide/..",
		"https://docs.example.com/guide/%2e%2e/admin",
		"https://docs.example.com/guide/%2E%2E/admin",
		"https://docs.example.com/guide/%2f../admin",
		"https://docs.example.com/guide/%2F../admin",
		"https://docs.example.com/guide/%5c../admin",
		"https://docs.example.com/guide/%5C../admin",
		`https://docs.example.com/guide\..\admin`,
		"https://docs.example.com/guide-other",
		"https://docs.example.com/v1/old/page",
		"https://docs.example.com@evil.example/guide",
		"ftp://docs.example.com/guide",
		"file:///etc/passwd",
		"javascript:alert(1)",
	}
	for _, u := range blocked {
		if IsURLAllowedByConstraint(u, seeds, true) {
			t.Errorf("expected blocked URL %q", u)
		}
	}
}

func TestIntClampingAndEffortBudgetsRejectOverflowAndInf(t *testing.T) {
	// intArg with math.MaxInt must not wrap negative on huge floats or 0x1p63.
	for _, raw := range []float64{1e30, math.Ldexp(1, 63), float64(math.MaxInt)} {
		got := intArg(map[string]any{"offset": raw}, "offset", 0, 0, math.MaxInt)
		if got != math.MaxInt {
			t.Errorf("intArg(%g, MaxInt) = %d, want %d", raw, got, math.MaxInt)
		}
	}
	nearMax := math.Nextafter(float64(math.MaxInt), 0)
	if got := intArg(map[string]any{"offset": nearMax}, "offset", 0, 0, math.MaxInt); got <= 0 || got > math.MaxInt {
		t.Errorf("intArg(nextafter(MaxInt)) = %d, want positive <= MaxInt", got)
	}
	for _, bad := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		if got := intArg(map[string]any{"n": bad}, "n", 7, 1, 10); got != 7 {
			t.Errorf("intArg(%v) = %d, want default 7", bad, got)
		}
		if got := argInt(bad, 7, 1, 10); got != 7 {
			t.Errorf("argInt(%v) = %d, want default 7", bad, got)
		}
	}
	for _, badStr := range []string{"Inf", "+Inf", "-Inf", "NaN"} {
		if got := argInt(badStr, 7, 1, 10); got != 7 {
			t.Errorf("argInt(%q) = %d, want default 7", badStr, got)
		}
	}
	if got := argInt(1e30, 0, 0, math.MaxInt); got != math.MaxInt {
		t.Errorf("argInt(1e30, MaxInt) = %d, want %d", got, math.MaxInt)
	}

	// ParseEffortBudgets must clamp huge values in float64 before int conversion.
	huge := 1e30
	negHuge := -1e30
	_, steps, pages := ParseEffortBudgets("medium", &huge, &huge, nil)
	if steps != 20 || pages != 40 {
		t.Fatalf("ParseEffortBudgets(+1e30) = steps:%d pages:%d, want 20/40", steps, pages)
	}
	_, _, creditPages := ParseEffortBudgets("medium", nil, nil, &huge)
	if creditPages != 40 {
		t.Fatalf("ParseEffortBudgets(credits=+1e30) pages = %d, want 40", creditPages)
	}
	_, minSteps, minPages := ParseEffortBudgets("medium", &negHuge, &negHuge, nil)
	if minSteps != 1 || minPages != 1 {
		t.Fatalf("ParseEffortBudgets(-1e30) = steps:%d pages:%d, want 1/1", minSteps, minPages)
	}
}

func TestSearchJobsPlanAllowlistsSchemaKeys(t *testing.T) {
	r := &Research{
		In:     ResearchInput{Prompt: "find jobs", Private: true},
		Record: AgentRunRecord{MaxPages: 5, Visibility: "private"},
	}
	call, refused := r.plan(LLMToolCall{
		Name: "search_jobs",
		Arguments: map[string]any{
			"query":      "staff engineer",
			"company":    "stripe",
			"domains":    []any{"stripe.com"},
			"remote":     true,
			"target":     "local",
			"site":       map[string]any{"id": "attacker"},
			"ephemeral":  false,
			"verify":     false,
			"mode":       "unsafe",
			"visibility": "public",
		},
	})
	if refused != nil || call == nil {
		t.Fatalf("expected planned jobs call, got call=%+v refused=%+v", call, refused)
	}
	for _, want := range []string{"query", "company", "domains", "remote"} {
		if _, ok := call.Payload[want]; !ok {
			t.Errorf("expected allowlisted key %q in payload: %+v", want, call.Payload)
		}
	}
	for _, forbidden := range []string{"target", "site", "verify", "mode"} {
		if _, ok := call.Payload[forbidden]; ok {
			t.Errorf("smuggled key %q leaked into jobs payload: %+v", forbidden, call.Payload)
		}
	}
	if call.Payload["ephemeral"] != true || call.Payload["visibility"] != "private" {
		t.Fatalf("private run flags must not be overridden by smuggled args: %+v", call.Payload)
	}
}

func TestArtifactQACheckUsesReplyPageOffsetForLineLookup(t *testing.T) {
	text := "line one\nline two\nquoted fact here\nline four\n"
	quoteOffset := strings.Index(text, "quoted fact here")
	q := &ArtifactQA{
		Shown:  []shownText{{Offset: 0, Line: 1, Text: text}},
		Quotes: []quoteState{{Text: "quoted fact here", Offset: 0}},
	}
	act := q.afterCheck([]ArtifactQAReply{{
		OK: true,
		Page: &ArtifactQAPage{
			Offset:  quoteOffset,
			Content: "quoted fact here",
		},
	}})
	if act.Result == nil || len(act.Result.Citations) != 1 {
		t.Fatalf("expected verified citation, got %+v", act)
	}
	got := act.Result.Citations[0]
	if got.Offset != quoteOffset || got.Line != 3 {
		t.Fatalf("expected offset=%d line=3, got %+v", quoteOffset, got)
	}
}

func TestParseGeminiUsageMetadata(t *testing.T) {
	body := []byte(`{
		"candidates":[{"content":{"parts":[{"text":"Answer"}]}}],
		"usageMetadata":{
			"promptTokenCount":120,
			"candidatesTokenCount":30,
			"thoughtsTokenCount":45,
			"totalTokenCount":195
		}
	}`)
	res := ParseProviderHTTPResponse(ProviderGemini, 200, body, nil)
	if !res.OK || res.Usage == nil {
		t.Fatalf("expected OK with usage, got %+v", res)
	}
	if res.Usage.PromptTokens == nil || *res.Usage.PromptTokens != 120 ||
		res.Usage.CompletionTokens == nil || *res.Usage.CompletionTokens != 75 ||
		res.Usage.TotalTokens == nil || *res.Usage.TotalTokens != 195 {
		t.Fatalf("unexpected usage: %+v", res.Usage)
	}

	// Missing totalTokenCount is derived from prompt + candidates + thoughts.
	noTotal := []byte(`{
		"candidates":[{"content":{"parts":[{"text":"Ok"}]}}],
		"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":4,"thoughtsTokenCount":6}
	}`)
	res2 := ParseProviderHTTPResponse(ProviderGemini, 200, noTotal, nil)
	if !res2.OK || res2.Usage == nil || res2.Usage.TotalTokens == nil || *res2.Usage.TotalTokens != 20 {
		t.Fatalf("expected derived totalTokens=20, got %+v", res2.Usage)
	}

	// Empty 200 body remains ok:true.
	empty := ParseProviderHTTPResponse(ProviderGemini, 200, nil, nil)
	if !empty.OK || empty.Usage != nil {
		t.Fatalf("expected empty 200 ok:true with nil usage, got %+v", empty)
	}
}

func TestValidateJSONSchemaTypedSlicesAndArrays(t *testing.T) {
	strArrSchema := map[string]any{
		"type":  "array",
		"items": map[string]any{"type": "string"},
	}
	if got := ValidateDataAgainstJSONSchema([]string{"alpha", "beta"}, true, strArrSchema); !got.Valid {
		t.Fatalf("expected []string valid against string array schema, got %+v", got)
	}
	if got := ValidateDataAgainstJSONSchema([2]string{"alpha", "beta"}, true, strArrSchema); !got.Valid {
		t.Fatalf("expected [2]string valid against string array schema, got %+v", got)
	}
	if got := ValidateDataAgainstJSONSchema([]int{1, 2}, true, strArrSchema); got.Valid || len(got.Errors) != 2 {
		t.Fatalf("expected []int invalid against string array schema with 2 item errors, got %+v", got)
	}
	intArrSchema := map[string]any{
		"type":  "array",
		"items": map[string]any{"type": "integer"},
	}
	if got := ValidateDataAgainstJSONSchema([]int{1, 2, 3}, true, intArrSchema); !got.Valid {
		t.Fatalf("expected []int valid against integer array schema, got %+v", got)
	}
	if got := ValidateDataAgainstJSONSchema([]string{}, true, nil); got.Valid {
		t.Fatalf("expected empty []string non-valid when schema is nil, got %+v", got)
	}
}

func TestAskServersTrimsWhitespaceBeforeObjectArguments(t *testing.T) {
	servers, _ := ServersForRun(runServers(), MCPWishes{Selectors: []string{"notes"}}, "alice", "", nil)
	raw := json.RawMessage("{\"action\":\"call_tool\",\"server\":\"notes\",\"tool\":\"read_note\",\"arguments\":  \n\t {\"id\":\"42\"} }")
	q := AskServers(raw, servers, "alice", true)
	if q.Call == nil || string(q.Call.Arguments) != `{"id":"42"}` {
		t.Fatalf("expected whitespace-padded object arguments preserved, got %+v", q.Call)
	}
	// Non-object arguments (array/string) are still ignored.
	bad := json.RawMessage(`{"action":"call_tool","server":"notes","tool":"read_note","arguments": [1,2]}`)
	qBad := AskServers(bad, servers, "alice", true)
	if qBad.Call == nil || len(qBad.Call.Arguments) != 0 {
		t.Fatalf("expected non-object arguments omitted, got %+v", qBad.Call)
	}
}

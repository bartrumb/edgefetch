package agentloop

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestPlanPageTurn(t *testing.T) {
	if PlanPageTurn(PageTurnRequest{Mode: "summarize", Markdown: " \n"}) != nil {
		t.Error("a page without text is not worth a turn")
	}
	sum := PlanPageTurn(PageTurnRequest{Mode: "summarize", Markdown: strings.Repeat("\U0001F600", 20_000), Title: "T"})
	if sum.JSONMode || sum.MaxTokens != 1024 || sum.TimeoutMs != 25_000 || strings.Count(sum.Messages[1].Content, "\U0001F600") != 16_000 {
		t.Errorf("summary turn: %d tokens, %d ms", sum.MaxTokens, sum.TimeoutMs)
	}
	ext := PlanPageTurn(PageTurnRequest{Mode: "extract_json", Markdown: "Count: 2", URL: "https://example.com/w", Prompt: "the count"})
	if !ext.JSONMode || ext.MaxTokens != 1800 || !strings.Contains(ext.Messages[1].Content, "https://example.com/w") {
		t.Errorf("extraction turn: %+v", ext)
	}
}

func TestPageTurnAnswers(t *testing.T) {
	if got := SummaryOf("  too short "); got != "" {
		t.Errorf("a short answer is no summary: %q", got)
	}
	if got := SummaryOf(" A summary of more than twenty letters. "); got != "A summary of more than twenty letters." {
		t.Errorf("summary = %q", got)
	}
	found := map[string]any{"name": "from the page", "sku": "A1"}
	if got := FieldsOf("```json\n{\"name\":\"Widget\"}\n```", found); !reflect.DeepEqual(got, map[string]any{"name": "Widget", "sku": "A1"}) {
		t.Errorf("fields = %v", got)
	}
	if found["name"] != "from the page" {
		t.Error("the fields that were found before must not change")
	}
	for _, content := range []string{"", "no JSON here", "{}"} {
		if got := FieldsOf(content, found); got != nil {
			t.Errorf("FieldsOf(%q) = %v", content, got)
		}
	}
}

func TestParseLooseJSONObjectCases(t *testing.T) {
	for raw, want := range map[string]map[string]any{
		`prefix {"a":1,"b":"ok"} trailing`: {"a": 1.0, "b": "ok"},
		"```\n{\"a\":1}\n```":              {"a": 1.0},
		"<think>unclosed":                  nil,
		"<think>thought</think>   ":        nil,
		"```\n[1,2]\n```":                  nil,
	} {
		if got := ParseLooseJSONObject(raw); len(got) != len(want) || len(want) > 0 && !reflect.DeepEqual(got, want) {
			t.Errorf("ParseLooseJSONObject(%q) = %v, want %v", raw, got, want)
		}
	}
}

func TestBuildDeterministicSummaryCases(t *testing.T) {
	if got := BuildDeterministicSummary("   ", "Fallback Title"); got != "Fallback Title." {
		t.Errorf("an empty page has its title for a summary: %q", got)
	}
	if got := BuildDeterministicSummary("## Heading\nFirst sentence here. Second sentence follows. Third sentence ends.", "Doc"); !strings.Contains(got, "First sentence") {
		t.Errorf("summary = %q", got)
	}
	messy := "~~~ts\nunclosed fence\n# Title\n# Title\n# S1\n- Bullet one that is long enough to keep\n| col | val |\n" +
		"![img](https://example.com/a.png)\nThis is a sufficiently long paragraph with more than forty five characters for summary extraction."
	if got := BuildDeterministicSummary(messy, "Title"); got == "" {
		t.Error("a page with an unclosed fence still has a summary")
	}
	for _, hostile := range []string{strings.Repeat("[", 100_000), strings.Repeat("[a](", 80_000)} {
		started := time.Now()
		BuildDeterministicSummary(hostile, "Hostile")
		if took := time.Since(started); took > 100*time.Millisecond {
			t.Errorf("%q...: %v, so the time is not linear", hostile[:4], took)
		}
	}
}

func TestRedactLLMConfigSecretsInPaths(t *testing.T) {
	for _, path := range []string{
		"/tok/S3CRET/v1", "/S3CRETpassword/v1", "/550e8400-e29b-41d4-a716-446655440000/v1",
		"/eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJ0ZW5hbnQifQ.SflKxwRJSMeKKF2QT4fwpMeJf36POk6yJV_adQssw5c/v1", // gitleaks:allow
		"/p/hunter2hunter2/v1", "/correct-horse-battery-staple-9/v1", "/v1/tenant.4f9a8b7c6d5e4f3a2b1c0d9e8f7a6b5c",
		"/abcdefghijklmnopqrstuvwxyzabcdef/v1", "/ABCDEFGHJKLMNPQRSTUVWXYZ234567AB/v1", "/a1b2c3d4e5f6a7b/v1",
		"/v1;token=S3CRETS3CRETS3CRET", "/k=S3CRETS3CRETS3CRET/v1", "/hooks/T0001/B0002/XXXXXXXXXXXXXXXXXXXXXXXX",
		"/%73%6b-live-abcdefghijklmnop/v1", "/sk-live-abcdefghijklmnop/v1", "/ghp_abcdefghijklmnopqrstuvwxyz0123456789/v1",
		"/proxy/user:pass/v1", "/MySecretGateway2024/v1", "/mysecretgateway2024/v1",
	} {
		base := "https://gw.example.com" + path
		endpoint := base + "/chat/completions"
		red := RedactLLMConfigForLog(&LoggableLLMConfigInput{Provider: ProviderOpenAI, BaseURL: base, Endpoint: &endpoint, APIKey: "sk-secret"})
		if !strings.Contains(red["baseUrl"].(string), "[REDACTED]") || !strings.Contains(red["endpoint"].(string), "[REDACTED]") {
			t.Errorf("%s is shown as %v and %v", path, red["baseUrl"], red["endpoint"])
		}
	}
	for raw, want := range map[string]string{
		"https://api.openai.com/v1/chat/completions":                                                "https://api.openai.com/v1/chat/completions",
		"https://user:pw@generativelanguage.googleapis.com/v1beta/openai?key=AIzaSecretKey123#frag": "https://generativelanguage.googleapis.com/v1beta/openai",
	} {
		if got := RedactLLMURLForLog(raw); got != want {
			t.Errorf("RedactLLMURLForLog(%q) = %q", raw, got)
		}
	}
	if RedactLLMConfigForLog(nil) != nil {
		t.Error("no configuration has nothing to show")
	}
}

func TestReplaceBoundedSummaryLinksLinearEdgeAndHostileCases(t *testing.T) {
	longUnclosed := "[Alpha](" + strings.Repeat("x", 2050)
	for _, tc := range []struct {
		in   string
		want string
	}{
		{"[Alpha](https://example.com/a) and [Beta](https://example.com/b)", "Alpha and Beta"},
		{"[x][Alpha](https://example.com)", "[x]Alpha"},
		{"[](https://example.com) and [Alpha]()", "[](https://example.com) and [Alpha]()"},
		{"[Alpha](https://example.com\nbroken) [Beta](https://example.com/ok)", "[Alpha](https://example.com\nbroken) Beta"},
		{longUnclosed + "[Beta](https://example.com)", longUnclosed + "Beta"},
	} {
		if got := replaceBoundedSummaryLinksLinear(tc.in); got != tc.want {
			t.Errorf("replaceBoundedSummaryLinksLinear(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	hostileWithClose := strings.Repeat("[a](", 80_000) + ")"
	started := time.Now()
	BuildDeterministicSummary(hostileWithClose, "Hostile")
	if took := time.Since(started); took > 100*time.Millisecond {
		t.Errorf("hostile with trailing ')': %v, so the time is not linear", took)
	}
}

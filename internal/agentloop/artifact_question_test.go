package agentloop

import (
	"context"
	"strings"
	"testing"
)

func TestStartQuestionNilLLMWithHasLLMDoesNotPanic(t *testing.T) {
	_, _, refusal := StartQuestion(QuestionInput{
		ArtifactQAInput: ArtifactQAInput{
			ArtifactID: strings.Repeat("a", 64),
			Question:   "what is inside?",
			HasLLM:     true,
		},
		AgentID:      "ag_1",
		HasArtifacts: true,
		LLM:          nil,
		NowMs:        1_000,
	})
	if refusal == nil || refusal.Status != 503 || refusal.Code != "llm_not_configured" {
		t.Fatalf("refusal = %+v, want 503 llm_not_configured", refusal)
	}
}

func TestRunQuestionDerivesHasLLMFromHostConfig(t *testing.T) {
	_, refusal := RunQuestion(context.Background(), QuestionInput{
		ArtifactQAInput: ArtifactQAInput{
			ArtifactID: strings.Repeat("b", 64),
			Question:   "what is inside?",
		},
		AgentID:      "ag_2",
		HasArtifacts: true,
	}, ResearchHost{
		LLMConfig: &ResolvedLLMConfig{Provider: ProviderOpenAI, Model: "gpt-4o-mini", APIKey: "sk-test"},
		Call: func(_ context.Context, _ ResearchCall) ResearchReply {
			return ResearchReply{Status: 404, Body: map[string]any{"error": "artifact_not_found"}}
		},
	})
	if refusal == nil || refusal.Status != 404 {
		t.Fatalf("refusal = %+v, want 404 from probe (not 503 llm_not_configured)", refusal)
	}
}

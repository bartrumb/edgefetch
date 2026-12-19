package agentloop

import (
	"maps"
	"strings"
)

// PageTurn is one question to a model about a page that is already read. Both answer what a scrape asked for.
type PageTurn struct {
	Messages    []LLMMessage `json:"messages"`
	JSONMode    bool         `json:"jsonMode"`
	MaxTokens   int          `json:"maxTokens"`
	Temperature float64      `json:"temperature"`
	TimeoutMs   int          `json:"timeoutMs"`
}

// PageTurnRequest says what is asked about the page: a summary, or the fields of a JSON object.
type PageTurnRequest struct {
	Mode     string         `json:"mode"` // "summarize" or "extract_json"
	Markdown string         `json:"markdown"`
	Title    string         `json:"title"`
	URL      string         `json:"url"`
	Prompt   string         `json:"prompt"`
	Schema   map[string]any `json:"schema"`
}

// PlanPageTurn returns nothing for a page without text.
func PlanPageTurn(r PageTurnRequest) *PageTurn {
	if strings.TrimSpace(r.Markdown) == "" {
		return nil
	}
	if r.Mode == "extract_json" {
		return &PageTurn{
			Messages: BuildExtractJSONMessages(r.URL, r.Title, r.Prompt, r.Schema, r.Markdown),
			JSONMode: true, MaxTokens: 1800, TimeoutMs: 30_000,
		}
	}
	// The summary itself is 2-4 sentences. With a cap of a few hundred tokens, current models stop in the middle of a word.
	return &PageTurn{Messages: BuildSummarizeMessages(r.Markdown, r.Title), MaxTokens: 1024, Temperature: 0.1, TimeoutMs: 25_000}
}

const minModelSummaryBytes = 20

// SummaryOf returns the summary a model wrote, or "" when the answer is too short to be one.
func SummaryOf(content string) string {
	if content = strings.TrimSpace(content); len(content) >= minModelSummaryBytes {
		return content
	}
	return ""
}

// FieldsOf returns the fields a model found, over those that were found without one, or nil when it found none.
func FieldsOf(content string, found map[string]any) map[string]any {
	fromModel := ParseLooseJSONObject(content)
	if len(fromModel) == 0 {
		return nil
	}
	out := maps.Clone(found)
	if out == nil {
		out = map[string]any{}
	}
	maps.Copy(out, fromModel)
	return out
}

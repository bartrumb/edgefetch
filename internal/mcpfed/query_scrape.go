package mcpfed

import (
	"encoding/json"
	"strings"
)

// ScrapeAnswer is a page that a connected server read.
type ScrapeAnswer struct {
	OK              bool            `json:"ok"`
	Cached          bool            `json:"cached"`
	Visibility      string          `json:"visibility"`
	URL             string          `json:"url"`
	FinalURL        string          `json:"finalUrl"`
	Status          int             `json:"status"`
	Via             string          `json:"via"`
	ExtractorID     string          `json:"extractorId"`
	Markdown        string          `json:"markdown"`
	Sanitized       bool            `json:"sanitized"`
	FullySanitized  bool            `json:"fullySanitized"`
	PromptInjection json.RawMessage `json:"promptInjection"`
	Metadata        ScrapeMetadata  `json:"metadata"`
}

// ScrapeMetadata says which server and tool read a page.
type ScrapeMetadata struct {
	Title      string `json:"title"`
	Server     string `json:"sourceMcpServer"`
	Tool       string `json:"sourceMcpTool"`
	Visibility string `json:"visibility"`
}

// Answer turns the reply to the planned tool call into a page. ok is false when the call failed or gave no text, so that
// the page is read in another way.
func (p ScrapeMCPPlan) Answer(status int, body json.RawMessage) (page ScrapeAnswer, ok bool) {
	var reply struct {
		OK              bool            `json:"ok"`
		Sanitized       bool            `json:"sanitized"`
		FullySanitized  *bool           `json:"fullySanitized"`
		PromptInjection json.RawMessage `json:"promptInjection"`
	}
	if json.Unmarshal(body, &reply) != nil || status != 200 || !reply.OK {
		return ScrapeAnswer{}, false
	}
	markdown := ExtractMarkdownFromQueryMCPBody(body)
	if strings.TrimSpace(markdown) == "" {
		return ScrapeAnswer{}, false
	}
	via := "mcp:" + p.ServerSlug
	page = ScrapeAnswer{
		OK: true, Visibility: "private", URL: p.NormalizedTarget, FinalURL: p.NormalizedTarget, Status: 200,
		Via: via, ExtractorID: via + ":" + p.ToolName, Markdown: markdown,
		Sanitized:       reply.Sanitized,
		FullySanitized:  reply.Sanitized && (reply.FullySanitized == nil || *reply.FullySanitized),
		PromptInjection: reply.PromptInjection,
		Metadata:        ScrapeMetadata{Title: p.ServerSlug + " — " + p.ToolName, Server: p.ServerSlug, Tool: p.ToolName, Visibility: "private"},
	}
	if len(page.PromptInjection) == 0 {
		page.PromptInjection = json.RawMessage(`{"detected":false,"scrubbed":false,"triggers":[]}`)
	}
	return page, true
}

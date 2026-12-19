package agentloop

import (
	"maps"
	"strings"
	"unicode/utf8"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

func (r *Research) startSynthesis() ResearchAction {
	r.Phase, r.SynthAt = phaseSynth, r.now
	r.action.Synthesis = true
	return r.action
}

// synthesize turns what was read into the answer, with at most two more turns of the model.
func (r *Research) synthesize() ResearchAction {
	switch {
	case len(r.Evidence) == 0 && strings.TrimSpace(r.Answer) == "":
		return r.fail(r.nothingFound())
	case r.In.LLM == nil:
		r.answerWithoutModel()
		return r.complete()
	case r.In.Schema != nil:
		return r.fillSchema()
	case r.Answer == "" && r.HitBudget && len(r.Evidence) > 0:
		// The model never got to answer: ask once more, with the whole conversation. The tools stay in the request,
		// because some providers refuse earlier tool calls without them.
		r.Phase = phaseFinal
		r.action.LLM = r.turn(append(r.Messages[:len(r.Messages):len(r.Messages)], BuildBudgetFinalAnswerMessage()))
		return r.action
	default:
		return r.summarize()
	}
}

func (r *Research) nothingFound() string {
	switch {
	case r.In.LLM != nil:
		return "no_answer: the model gave no answer, and nothing could be read"
	case len(r.In.SeedURLs) > 0:
		return "nothing_read: none of the URLs could be read"
	default:
		return "nothing_read: the web search found no page that could be read. Without a language model, a run needs URLs or a search provider"
	}
}

func (r *Research) fillSchema() ResearchAction {
	if direct := ParseLooseJSONObject(r.Answer); len(direct) > 0 && !r.HitBudget {
		return r.completeSchema(direct)
	}
	text := formatEvidenceForLLMSynthesis(r.Evidence, 5000, true)
	if text == "" {
		text = r.Answer
		if r.TouchedMCP && text != "" {
			text = WrapConnectorTextForAgentContext(text, 5000, map[string]string{"source": "assistant_draft"})
		}
	}
	if strings.TrimSpace(text) == "" {
		return r.completeSchema(r.pageJSON())
	}
	source := "https://edgefetch.local/agent"
	if len(r.In.SeedURLs) > 0 {
		source = r.In.SeedURLs[0]
	}
	r.Phase = phaseExtract
	r.action.LLM = &ResearchTurn{
		Messages: BuildExtractJSONMessages(source, "", r.In.Prompt, r.In.Schema, text),
		JSONMode: true, MaxTokens: extractMaxTokens, TimeoutMs: 30_000,
	}
	return r.action
}

// pageJSON is the schema data a page gave without a model.
func (r *Research) pageJSON() map[string]any {
	out := map[string]any{}
	for _, e := range r.Evidence {
		if len(e.JSON) > 0 {
			maps.Copy(out, e.JSON)
			break
		}
	}
	return out
}

func (r *Research) afterExtract(res LLMChatCompletionResult) ResearchAction {
	data := r.pageJSON()
	if res.OK {
		maps.Copy(data, ParseLooseJSONObject(res.Content))
	}
	return r.completeSchema(data)
}

func (r *Research) completeSchema(data map[string]any) ResearchAction {
	r.setSchemaData(data)
	return r.complete()
}

func (r *Research) setSchemaData(data map[string]any) {
	r.Record.Data, r.Record.HasData = data, true
	check := ValidateDataAgainstJSONSchema(data, true, r.In.Schema)
	r.Record.SchemaValid = &check.Valid
	if r.HitBudget {
		r.Record.PartialSchemaValid = &check.PartialValid
	}
}

func (r *Research) afterFinal(res LLMChatCompletionResult) ResearchAction {
	r.Answer = acceptedAnswer(res)
	return r.summarize()
}

// acceptedAnswer is the text of a turn that was asked for nothing but text, or "" when there is too little of it.
func acceptedAnswer(res LLMChatCompletionResult) string {
	text := strings.TrimSpace(res.Content)
	if !res.OK || utf8.RuneCountInString(text) < minAnswerRunes {
		return ""
	}
	return text
}

// summarize asks for a summary of the evidence when the model gave no answer of its own.
func (r *Research) summarize() ResearchAction {
	if r.Answer != "" || len(r.Evidence) == 0 {
		return r.completeText()
	}
	r.Phase = phaseSummary
	r.action.LLM = &ResearchTurn{
		Messages:    BuildSummarizeMessages(r.evidenceToSummarize(), sliceRunesMax(r.In.Prompt, 120)),
		Temperature: 0.1, MaxTokens: summaryMaxTokens, TimeoutMs: 25_000,
	}
	return r.action
}

func (r *Research) evidenceToSummarize() string {
	return formatEvidenceForLLMSynthesis(r.Evidence, 4000, false)
}

func (r *Research) afterSummary(res LLMChatCompletionResult) ResearchAction {
	if r.Answer = acceptedAnswer(res); r.Answer == "" {
		r.Answer = BuildDeterministicSummary(r.evidenceToSummarize(), sliceRunesMax(r.In.Prompt, 120))
	}
	return r.completeText()
}

func (r *Research) completeText() ResearchAction {
	r.Record.Markdown = r.Answer
	r.Record.Data, r.Record.HasData = map[string]any{"answer": r.Answer, "sources": r.Record.Sources}, true
	return r.complete()
}

// answerWithoutModel answers with the text that was read, and fills a schema from the structure of the pages.
func (r *Research) answerWithoutModel() {
	text := formatEvidenceDeterministic(r.Evidence)
	summary := ""
	if strings.TrimSpace(text) != "" {
		summary = BuildDeterministicSummary(text, sliceRunesMax(r.In.Prompt, 100))
	}
	r.Record.Markdown = text
	if r.In.Schema == nil {
		r.Record.Data, r.Record.HasData = map[string]any{
			"answer": summary, "markdown": text, "sources": r.Record.Sources,
		}, true
		return
	}
	links := make([]string, len(r.Record.Sources))
	for i, s := range r.Record.Sources {
		links[i] = s.URL
	}
	var titles []string
	for _, e := range r.Evidence {
		if e.Title != "" {
			titles = append(titles, e.Title)
		}
	}
	data, _, _ := extract.ExtractStructuredJSONFromPageWithDiagnostics("", extract.ExtractedDocumentFull{
		Markdown: text, Text: text, Title: strings.Join(titles, " | "), Links: links, Images: []extract.ImageInfo{},
	}, r.In.Schema, "")
	if data == nil {
		data = map[string]any{}
	}
	for _, e := range r.Evidence {
		for k, v := range e.JSON {
			if cur := data[k]; cur == nil || cur == "" {
				data[k] = v
			}
		}
	}
	props, _ := r.In.Schema["properties"].(map[string]any)
	if _, want := props["sources"]; want && isEmptyList(data["sources"]) {
		data["sources"] = links
	}
	if _, want := props["summary"]; want && summary != "" {
		data["summary"] = summary
	}
	r.setSchemaData(data)
}

// isEmptyList reports whether v holds no list items: an empty list, or no list at all.
func isEmptyList(v any) bool {
	switch l := v.(type) {
	case []any:
		return len(l) == 0
	case []string:
		return len(l) == 0
	default:
		return true
	}
}

// complete ends a run that has its answer.
func (r *Research) complete() ResearchAction {
	r.Record.Partial = r.HitBudget
	preview := map[string]any{"partial": r.Record.Partial}
	if r.Record.SchemaValid != nil {
		preview["schemaValid"] = *r.Record.SchemaValid
	}
	r.span(AgentTraceSpan{
		Kind: "synthesis", Name: "final_synthesis", Status: "ok", StartedAt: r.SynthAt, DurationMs: max(0, r.now-r.SynthAt), OutputPreview: preview,
	})
	if r.HitBudget {
		return r.finish(StatusCompleted, StopBudgetReached)
	}
	return r.finish(StatusCompleted, StopCompleted)
}

func (r *Research) fail(reason string) ResearchAction {
	r.Record.Error = reason
	return r.finish(StatusFailed, StopFailed)
}

func (r *Research) finish(status AgentStatus, reason AgentStopReason) ResearchAction {
	r.Phase = phaseDone
	r.closeSession()
	now := r.now
	r.Record.Status, r.Record.StopReason, r.Record.UpdatedAt, r.Record.FinishedAt = status, reason, now, &now
	if !r.Record.ZeroDataRetention {
		r.Record.ThreadMemory = r.threadMemory()
	}
	// Only the record is still needed.
	r.Messages, r.Tools, r.Round, r.Queue, r.Evidence = nil, nil, nil, nil, nil
	return ResearchAction{Done: true, Close: r.action.Close, Notices: r.action.Notices}
}

// threadMemory is what a follow-up run with this thread ID gets to see.
func (r *Research) threadMemory() string {
	memory := "Previous prompt: " + r.In.Prompt
	findings := ""
	if r.Record.Markdown != "" {
		findings = "Findings:\n" + sliceRunesMax(r.Record.Markdown, 4000)
	} else if r.Record.Data != nil {
		if b, err := marshalCompactJSONNoEscape(r.Record.Data); err == nil {
			findings = "Structured data:\n" + sliceRunesMax(b, 4000)
		}
	}
	if findings == "" {
		return memory
	}
	if r.TouchedMCP || r.Record.Visibility == "private" {
		return memory + "\n\n" + WrapConnectorTextForAgentContext(findings, 4000, map[string]string{"source": "thread_memory", "agentId": r.Record.ID})
	}
	return memory + "\n\n" + SanitizeMCPMarkdownOutput(findings, "", 4100)
}

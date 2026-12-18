package agentloop

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestFindQuote(t *testing.T) {
	for _, tc := range []struct {
		text, quote, want string
		ok                bool
	}{
		{"The limit is 500 EUR.", "limit is 500", "limit is 500", true},
		{"The limit\n\tis  500 EUR.", "limit is 500", "limit\n\tis  500", true}, // whitespace runs fold
		{"The limit is 500 EUR.", "  limit   is\n500  ", "limit is 500", true},  // also in the quote
		{"Größe 😀  Wert 7", "😀 Wert 7", "😀  Wert 7", true},                      // multi-byte runes keep their bytes
		{"The limit is 500 EUR.", "limit is 900", "", false},
		{"The limit is 500 EUR.", "Limit is 500", "", false}, // case is kept
		{"The limit is 500 EUR.", " \n ", "", false},         // nothing to find
		{"ab", "abc", "", false},
	} {
		start, end, ok := findQuote(tc.text, tc.quote)
		if ok != tc.ok || (ok && tc.text[start:end] != tc.want) {
			t.Errorf("findQuote(%q, %q) = %d, %d, %v", tc.text, tc.quote, start, end, ok)
		}
	}
}

// Offsets count bytes, or UTF-16 units for a Worker artifact. A cut never splits a rune.
func TestArtifactQAUnits(t *testing.T) {
	s := "a😀Größe"
	for _, tc := range []struct {
		utf16        bool
		total        int
		units, index []int
	}{
		{false, len(s), []int{0, 1, 2, 5, 8, 99}, []int{0, 1, 1, 5, 7, len(s)}},                   // inside a rune: its start
		{true, 8, []int{0, 1, 2, 3, 4, 5, 7, 8, 99}, []int{0, 1, 5, 5, 6, 7, 11, len(s), len(s)}}, // inside a pair: after it
	} {
		if got := textUnits(s, tc.utf16); got != tc.total {
			t.Errorf("utf16 %v: %d units, want %d", tc.utf16, got, tc.total)
		}
		for i, u := range tc.units {
			if got := unitIndex(s, u, tc.utf16); got != tc.index[i] {
				t.Errorf("utf16 %v: unitIndex(%d) = %d, want %d", tc.utf16, u, got, tc.index[i])
			}
		}
	}
}

// A model's offsets are hints: wrong, negative, fractional, textual or past the end, each quote ends at its true place.
func TestArtifactQAOffsets(t *testing.T) {
	text := "Intro 😀 line\nRule 14. The daily limit is 500 EUR.\nOutro 😀 line\n"
	for _, utf := range []bool{false, true} {
		at := textUnits(text[:strings.Index(text, "The daily")], utf)
		for _, offset := range []any{at, 0, -5, float64(at) + 0.7, fmt.Sprint(at), float64(1 << 40), nil, "x"} {
			h := &qaHost{t: t, text: text, utf16: utf}
			b, _ := json.Marshal(map[string]any{"answer": "500 EUR.", "citations": []any{map[string]any{"quote": "The daily limit is 500 EUR.", "offset": offset}}})
			r := h.run(ArtifactQAInput{}, func(turn int, _ []LLMMessage) LLMChatCompletionResult {
				if turn == 1 {
					return use("read_artifact", map[string]any{"offset": 0, "limit": 200})
				}
				return say(string(b))
			}).Result
			want := []AgentCitation{{Quote: "The daily limit is 500 EUR.", Offset: at, Line: 2}}
			if r == nil || fmt.Sprint(r.Citations) != fmt.Sprint(want) || r.CitationsDropped != 0 {
				t.Errorf("utf16 %v, offset %v: %+v", utf, offset, r)
			}
		}
	}
}

// A quote from deep in a large artifact that the model never read is found by one search, and is not shown to the
// model to do so. Quotes over the limits are dropped and counted, and only a few whole-artifact searches run.
func TestArtifactQALargeArtifact(t *testing.T) {
	var sb strings.Builder
	for i := range 200_000 { // ~12 MB
		fmt.Fprintf(&sb, "row %06d: Größe 😀 %s\n", i, strings.Repeat("x", 40))
	}
	sb.WriteString("Appendix: the fee is 3 EUR per withdrawal.\n")
	text := sb.String()
	for _, utf := range []bool{false, true} {
		h := &qaHost{t: t, text: text, utf16: utf}
		cites := []any{map[string]any{"quote": "the fee is 3 EUR per withdrawal", "offset": 0}}
		for i := range 11 { // 5 found where the model said, 4 not, then two too many
			row := fmt.Sprintf("row %06d: Größe", i*1000)
			offset := 0
			if i < 5 {
				offset = textUnits(text[:strings.Index(text, row)], utf)
			}
			cites = append(cites, map[string]any{"quote": row, "offset": offset})
		}
		b, _ := json.Marshal(map[string]any{"answer": "3 EUR.", "citations": cites})
		r := h.run(ArtifactQAInput{}, func(int, []LLMMessage) LLMChatCompletionResult { return say(string(b)) }).Result
		if r == nil || len(h.turns) != 1 || h.state.Chars != 0 {
			t.Fatalf("utf16 %v: %d turns, %d chars shown: %+v", utf, len(h.turns), h.state.Chars, r)
		}
		searches := 0
		for _, c := range h.calls {
			if c.Search != nil {
				searches++
			} else if c.Limit > artifactQAMaxQuoteRunes*2 {
				t.Errorf("check read of %d units", c.Limit)
			}
		}
		// 1 probe + 10 checked quotes, then searches for the first 4 of the 5 quotes not where the model said (the fee
		// and 3 rows): the 4th row has no search left.
		if searches != artifactQAMaxQuoteSearches || len(h.calls) != 1+artifactQAMaxQuotes+artifactQAMaxQuoteSearches {
			t.Errorf("utf16 %v: %d accesses, %d searches", utf, len(h.calls), searches)
		}
		fee := strings.Index(text, "the fee")
		if len(r.Citations) != 9 || r.CitationsDropped != 3 || r.Citations[0].Offset != textUnits(text[:fee], utf) || r.Citations[0].Line != 200_001 {
			t.Errorf("utf16 %v: %d citations, %d dropped, first %+v", utf, len(r.Citations), r.CitationsDropped, r.Citations[0])
		}
		for _, c := range r.Citations {
			if got := text[unitIndex(text, c.Offset, utf):unitIndex(text, c.Offset+textUnits(c.Quote, utf), utf)]; got != c.Quote {
				t.Errorf("utf16 %v: offset %d holds %q, not %q", utf, c.Offset, got, c.Quote)
			}
		}
	}
}

// An artifact that expires during a run: the model is told, and a quote that can no longer be checked is dropped.
func TestArtifactQAArtifactGoneMidRun(t *testing.T) {
	in := ArtifactQAInput{ArtifactID: qaID, Question: "How much?", HasLLM: true}
	q, act := StartArtifactQA(in)
	if len(act.Calls) != 1 {
		t.Fatalf("probe: %+v", act)
	}
	act = q.Step(ArtifactQAEvent{Replies: []ArtifactQAReply{{OK: true, Page: &ArtifactQAPage{Content: "T", TotalChars: 40}}}})
	if act.LLM == nil {
		t.Fatalf("first turn: %+v", act)
	}
	res := use("read_artifact", nil)
	if act = q.Step(ArtifactQAEvent{LLM: &res}); len(act.Calls) != 1 {
		t.Fatalf("read: %+v", act)
	}
	gone := ArtifactQAReply{Status: 404, Error: "artifact_not_found", Message: "Artifact was not found or has expired."}
	if act = q.Step(ArtifactQAEvent{Replies: []ArtifactQAReply{gone}}); act.LLM == nil {
		t.Fatalf("after read: %+v", act)
	}
	if got := act.LLM.Messages[len(act.LLM.Messages)-1]; got.Role != "tool" || !strings.Contains(got.Content, `"error":"artifact_not_found"`) {
		t.Fatalf("model was told %+v", got)
	}
	res = say(`{"answer":"500 EUR.","citations":[{"quote":"The limit is 500 EUR.","offset":0}]}`)
	if act = q.Step(ArtifactQAEvent{LLM: &res}); len(act.Calls) != 1 {
		t.Fatalf("check: %+v", act)
	}
	if act = q.Step(ArtifactQAEvent{Replies: []ArtifactQAReply{gone}}); len(act.Calls) != 1 || act.Calls[0].Search == nil {
		t.Fatalf("search: %+v", act)
	}
	act = q.Step(ArtifactQAEvent{Replies: []ArtifactQAReply{gone}})
	r := act.Result
	if r == nil || r.Status != StatusCompleted || len(r.Citations) != 0 || r.CitationsDropped != 1 || !strings.HasSuffix(r.Markdown, artifactQAUnsupported) {
		t.Fatalf("%+v", act)
	}
	// Fewer replies than calls, as from a Worker that stopped early, also ends the run.
	q, _ = StartArtifactQA(in)
	q.Step(ArtifactQAEvent{Replies: []ArtifactQAReply{{OK: true, Page: &ArtifactQAPage{Content: "T", TotalChars: 40}}}})
	q.Step(ArtifactQAEvent{LLM: &res})
	if act = q.Step(ArtifactQAEvent{}); len(act.Calls) != 1 {
		t.Fatalf("no check replies: %+v", act)
	}
	if r := q.Step(ArtifactQAEvent{}).Result; r == nil || r.CitationsDropped != 1 {
		t.Fatalf("no search replies: %+v", r)
	}
}

// On a file near the 256 MiB limit, searches stop at the scan budget: the model is told, the answer is partial, and a
// quote that would need another whole-artifact search is dropped instead.
func TestArtifactQAScanBudget(t *testing.T) {
	const total = 300 << 20
	q, _ := StartArtifactQA(ArtifactQAInput{ArtifactID: qaID, Question: "How much?", HasLLM: true, Effort: "high"})
	act := q.Step(ArtifactQAEvent{Replies: []ArtifactQAReply{{OK: true, Page: &ArtifactQAPage{Content: "T", TotalChars: total}}}})
	search := use("search_artifact", map[string]any{"text": "fee"})
	for range 5 {
		search.ToolCalls = append(search.ToolCalls, search.ToolCalls[0])
	}
	if act = q.Step(ArtifactQAEvent{LLM: &search}); len(act.Calls) != artifactQAMaxScanUnits/total || len(act.Refused) != 6-artifactQAMaxScanUnits/total {
		t.Fatalf("%d searches, %+v refused", len(act.Calls), act.Refused)
	}
	for _, r := range act.Refused {
		if r.Error != "budget_reached" {
			t.Fatalf("refused: %+v", act.Refused)
		}
	}
	replies := make([]ArtifactQAReply, len(act.Calls))
	for i := range replies {
		replies[i] = ArtifactQAReply{OK: true, Result: &ArtifactQASearch{}}
	}
	act = q.Step(ArtifactQAEvent{Replies: replies})
	if act.LLM == nil || act.LLM.Messages[len(act.LLM.Messages)-1].Content != artifactQAFinalPrompt {
		t.Fatalf("no final turn: %+v", act)
	}
	answer := say(`{"answer":"3 EUR.","citations":[{"quote":"the fee is 3 EUR","offset":5}]}`)
	if act = q.Step(ArtifactQAEvent{LLM: &answer}); len(act.Calls) != 1 || act.Calls[0].Search != nil {
		t.Fatalf("check: %+v", act)
	}
	r := q.Step(ArtifactQAEvent{Replies: []ArtifactQAReply{{OK: true, Page: &ArtifactQAPage{Offset: 5, Content: "something else"}}}}).Result
	if r == nil || !r.Partial || r.StopReason != StopBudgetReached || r.CitationsDropped != 1 || q.Scanned > artifactQAMaxScanUnits {
		t.Fatalf("%+v, scanned %d", r, q.Scanned)
	}

	// A small file is never near it.
	q, _ = StartArtifactQA(ArtifactQAInput{ArtifactID: qaID, Question: "How much?", HasLLM: true})
	q.Step(ArtifactQAEvent{Replies: []ArtifactQAReply{{OK: true, Page: &ArtifactQAPage{Content: "T", TotalChars: 10 << 20}}}})
	if act = q.Step(ArtifactQAEvent{LLM: &search}); len(act.Calls) != 6 {
		t.Fatalf("small file: %d searches", len(act.Calls))
	}
}

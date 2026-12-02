package agentloop

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

func numberedLines(n int, width int) string {
	var sb strings.Builder
	for i := 1; i <= n; i++ {
		line := fmt.Sprintf("line %05d ", i)
		if pad := width - len(line); pad > 0 {
			line += strings.Repeat("x", pad)
		}
		sb.WriteString(line)
		if i < n {
			sb.WriteByte('\n')
		}
	}
	return sb.String()
}

func assertWithinBudget(t *testing.T, out string, maxChars, maxLines int) {
	t.Helper()
	if !utf8.ValidString(out) {
		t.Fatalf("output is not valid UTF-8")
	}
	if n := utf8.RuneCountInString(out); n > maxChars {
		t.Fatalf("output has %d runes, cap %d", n, maxChars)
	}
	if maxLines > 0 {
		if n := countLines(out); n > maxLines {
			t.Fatalf("output has %d lines, cap %d", n, maxLines)
		}
	}
}

func TestCapToolResultUnderCapsIsByteForByte(t *testing.T) {
	inputs := []string{
		"",
		"URL: https://example.com\n\n# Title\nbody",
		`{"matches": [ {"id": "a"} ]}`,
		strings.Repeat("é", DefaultToolResultMaxChars), // exactly at the rune cap (2 bytes each)
		numberedLines(DefaultToolResultMaxLines, 20),
		numberedLines(DefaultToolResultMaxLines, 20) + "\n", // trailing newline is not an extra line
	}
	for i, s := range inputs {
		for _, ok := range []bool{true, false} {
			got := CapToolResult(ToolResultInput{ToolName: "scrape_url", OK: ok, Content: s}, ToolResultBudget{})
			if got != s {
				t.Fatalf("input %d ok=%v changed under caps", i, ok)
			}
		}
	}
	outs := CapStepToolResults([]ToolResultInput{{ToolName: "scrape_url", OK: true, Content: inputs[1]}, {ToolName: "web_search", OK: true, Content: inputs[2]}}, ToolResultBudget{})
	if outs[0] != inputs[1] || outs[1] != inputs[2] {
		t.Fatalf("step budget changed results under caps: %q", outs)
	}
}

func TestCapToolResultHeadForDocumentsTailForErrors(t *testing.T) {
	doc := numberedLines(2000, 60) // ~120k chars, 2000 lines
	b := ToolResultBudget{}

	head := CapToolResult(ToolResultInput{ToolName: "scrape_url", OK: true, Content: doc}, b)
	assertWithinBudget(t, head, DefaultToolResultMaxChars, DefaultToolResultMaxLines)
	if !strings.HasPrefix(head, "line 00001 ") {
		t.Fatalf("document truncation must keep the head, got prefix %q", head[:40])
	}
	if strings.Contains(head, "line 02000") {
		t.Fatal("document truncation must drop the tail")
	}
	lines := strings.Split(head, "\n")
	last := lines[len(lines)-1]
	if !strings.HasPrefix(last, "[truncated: ") || !strings.HasSuffix(last, "chars omitted]") {
		t.Fatalf("head truncation must end with a marker line, got %q", last)
	}
	// Every kept line is whole (cut on a line boundary).
	for _, ln := range lines[:len(lines)-1] {
		if len(ln) != 60 {
			t.Fatalf("partial line kept: %q", ln)
		}
	}

	tail := CapToolResult(ToolResultInput{ToolName: "scrape_url", OK: false, Content: doc}, b)
	assertWithinBudget(t, tail, DefaultToolResultMaxChars, DefaultToolResultMaxLines)
	if !strings.HasPrefix(tail, "[truncated: first ") {
		t.Fatalf("tail truncation must start with a marker, got %q", tail[:60])
	}
	if !strings.HasSuffix(tail, "line 02000 "+strings.Repeat("x", 49)) {
		t.Fatal("error truncation must keep the tail")
	}
	if strings.Contains(tail, "line 00001 ") {
		t.Fatal("error truncation must drop the head")
	}
	for _, ln := range strings.Split(tail, "\n")[1:] {
		if len(ln) != 60 {
			t.Fatalf("partial line kept in tail: %q", ln)
		}
	}

	// Explicit kind beats the OK-derived default.
	forced := CapToolResult(ToolResultInput{ToolName: "scrape_url", OK: true, Kind: ToolResultKindLog, Content: doc}, b)
	if !strings.HasPrefix(forced, "[truncated: first ") {
		t.Fatal("ResultKind=log must keep the tail")
	}
	if ToolResultKindFor("web_search", true) != ToolResultKindDocument || ToolResultKindFor("web_search", false) != ToolResultKindLog {
		t.Fatal("unexpected ToolResultKindFor mapping")
	}
}

func TestCapToolResultLineCap(t *testing.T) {
	// Short lines: well under the char cap but far over the line cap.
	s := numberedLines(1000, 12)
	if utf8.RuneCountInString(s) > DefaultToolResultMaxChars {
		t.Fatal("fixture should be under the char cap")
	}
	head := CapToolResult(ToolResultInput{ToolName: "scrape_url", OK: true, Content: s}, ToolResultBudget{})
	assertWithinBudget(t, head, DefaultToolResultMaxChars, DefaultToolResultMaxLines)
	if got := countLines(head); got != DefaultToolResultMaxLines {
		t.Fatalf("expected exactly %d lines (199 kept + marker), got %d", DefaultToolResultMaxLines, got)
	}
	if !strings.Contains(head, "line 00199") || strings.Contains(head, "line 00200") {
		t.Fatal("line cap kept the wrong lines")
	}

	tail := CapToolResult(ToolResultInput{ToolName: "x", OK: false, Content: s}, ToolResultBudget{MaxLines: 10})
	if got := countLines(tail); got != 10 {
		t.Fatalf("expected 10 lines, got %d: %q", got, tail)
	}
	if !strings.Contains(tail, "line 00992") || strings.Contains(tail, "line 00991") || !strings.HasSuffix(tail, "line 01000 x") {
		t.Fatalf("tail line cap kept the wrong lines: %q", tail)
	}
}

func TestCapToolResultRuneSafeAtCut(t *testing.T) {
	// A single long line of multi-byte runes (2, 3 and 4 byte) so the cut cannot snap to a newline.
	unit := "é中😀"
	s := strings.Repeat(unit, 20000)
	for _, ok := range []bool{true, false} {
		for _, maxChars := range []int{1000, 1001, 1002, 1003, 15000} {
			out := CapToolResult(ToolResultInput{ToolName: "scrape_url", OK: ok, Content: s}, ToolResultBudget{MaxChars: maxChars})
			assertWithinBudget(t, out, maxChars, DefaultToolResultMaxLines)
			body := out
			if ok {
				body = out[:strings.LastIndexByte(out, '\n')]
				if !strings.HasPrefix(s, body) {
					t.Fatalf("head body is not a prefix of the input (maxChars=%d)", maxChars)
				}
			} else {
				body = out[strings.IndexByte(out, '\n')+1:]
				if !strings.HasSuffix(s, body) {
					t.Fatalf("tail body is not a suffix of the input (maxChars=%d)", maxChars)
				}
			}
			if utf8.RuneCountInString(body) < maxChars/2 {
				t.Fatalf("kept too little: %d runes for cap %d", utf8.RuneCountInString(body), maxChars)
			}
		}
	}
}

func TestCapToolResultJSONStaysValid(t *testing.T) {
	type hit struct {
		URL     string `json:"url"`
		Title   string `json:"title"`
		Snippet string `json:"snippet"`
	}
	var hits []hit
	for i := 0; i < 40; i++ {
		hits = append(hits, hit{
			URL:     fmt.Sprintf("https://example.com/%d", i),
			Title:   fmt.Sprintf("Result <%d> & co", i),
			Snippet: strings.Repeat("snippet text 中文 \"quoted\" ", 200),
		})
	}
	raw, _ := json.Marshal(hits)
	if utf8.RuneCount(raw) <= DefaultToolResultMaxChars {
		t.Fatal("fixture should exceed the cap")
	}
	out := CapToolResult(ToolResultInput{ToolName: "web_search", OK: true, Content: string(raw), ArtifactID: "art_123"}, ToolResultBudget{})
	assertWithinBudget(t, out, DefaultToolResultMaxChars, DefaultToolResultMaxLines)
	var decoded []any
	if err := json.Unmarshal([]byte(out), &decoded); err != nil {
		t.Fatalf("capped JSON is invalid: %v\n%s", err, out[:200])
	}
	first, ok := decoded[0].(map[string]any)
	if !ok || first["url"] != "https://example.com/0" || first["title"] != "Result <0> & co" {
		t.Fatalf("short fields must survive intact and unescaped, got %+v", decoded[0])
	}
	if sn, _ := first["snippet"].(string); !strings.Contains(sn, "…[+") {
		t.Fatalf("long string should carry an inline omitted-count, got %q", sn)
	}
	lastEl, _ := decoded[len(decoded)-1].(string)
	if !strings.HasPrefix(lastEl, "[truncated: ") || !strings.Contains(lastEl, "artifactId=art_123") {
		t.Fatalf("top-level array must end with the truncation marker, got %q", lastEl)
	}

	// Object root: marker goes in a `_truncated` key; key order is preserved.
	objRaw, _ := json.Marshal(map[string]any{"error": "boom", "results": hits})
	objOut := CapToolResult(ToolResultInput{ToolName: "search_jobs", OK: true, Content: string(objRaw)}, ToolResultBudget{MaxChars: 5000})
	assertWithinBudget(t, objOut, 5000, 0)
	var obj map[string]any
	if err := json.Unmarshal([]byte(objOut), &obj); err != nil {
		t.Fatalf("capped JSON object is invalid: %v", err)
	}
	if obj["error"] != "boom" {
		t.Fatal("error field must survive capping")
	}
	if m, _ := obj["_truncated"].(string); !strings.HasPrefix(m, "[truncated: ") {
		t.Fatalf("missing _truncated marker: %v", obj["_truncated"])
	}
	if !strings.HasPrefix(objOut, `{"error":"boom","results":[`) {
		t.Fatalf("key order changed: %q", objOut[:40])
	}

	// Huge array of short items: arrays are shortened, and each kept URL stays whole.
	var links []string
	for i := 0; i < 5000; i++ {
		links = append(links, fmt.Sprintf("https://example.com/page/%d", i))
	}
	linksRaw, _ := json.Marshal(links)
	linksOut := CapToolResult(ToolResultInput{ToolName: "map_site", OK: true, Content: string(linksRaw)}, ToolResultBudget{})
	assertWithinBudget(t, linksOut, DefaultToolResultMaxChars, 0)
	var gotLinks []string
	if err := json.Unmarshal([]byte(linksOut), &gotLinks); err != nil {
		t.Fatalf("capped link list invalid: %v", err)
	}
	if gotLinks[0] != "https://example.com/page/0" || !strings.Contains(gotLinks[len(gotLinks)-2], "items omitted") {
		t.Fatalf("unexpected link capping: first=%q tail=%q", gotLinks[0], gotLinks[len(gotLinks)-2:])
	}

	// Pretty-printed JSON over only the line cap is compacted with nothing lost and no marker.
	pretty, _ := json.MarshalIndent(map[string]any{"matches": links[:250]}, "", "  ")
	prettyOut := CapToolResult(ToolResultInput{ToolName: "find_extractors", OK: true, Content: string(pretty)}, ToolResultBudget{})
	if strings.Contains(prettyOut, "truncated") || countLines(prettyOut) != 1 {
		t.Fatalf("expected lossless compaction, got %d lines", countLines(prettyOut))
	}
	var round map[string][]string
	if err := json.Unmarshal([]byte(prettyOut), &round); err != nil || len(round["matches"]) != 250 {
		t.Fatalf("compaction lost data: %v", err)
	}

	// Error JSON (OK=false) keeps the tail of long strings and stays valid.
	errRaw, _ := json.Marshal(map[string]any{"error": strings.Repeat("noise ", 5000) + "FINAL_CAUSE"})
	errOut := CapToolResult(ToolResultInput{ToolName: "scrape_url", OK: false, Content: string(errRaw)}, ToolResultBudget{MaxChars: 2000})
	assertWithinBudget(t, errOut, 2000, 0)
	var errObj map[string]any
	if err := json.Unmarshal([]byte(errOut), &errObj); err != nil {
		t.Fatalf("capped error JSON invalid: %v", err)
	}
	if e, _ := errObj["error"].(string); !strings.HasSuffix(e, "FINAL_CAUSE") {
		t.Fatalf("error JSON must keep the tail of its message, got %q", e)
	}
}

func TestCapToolResultArtifactHint(t *testing.T) {
	doc := strings.Repeat("a", 63210)
	out := CapToolResult(ToolResultInput{ToolName: "scrape_url", OK: true, Content: doc, ArtifactID: "sha_abc"}, ToolResultBudget{})
	assertWithinBudget(t, out, DefaultToolResultMaxChars, DefaultToolResultMaxLines)
	idx := strings.LastIndexByte(out, '\n')
	kept, marker := out[:idx], out[idx+1:]
	want := fmt.Sprintf("[truncated: %s of 63,210 chars omitted; use read_artifact with artifactId=sha_abc offset=%d to read more]",
		groupThousands(63210-len(kept)), len(kept))
	if marker != want {
		t.Fatalf("marker mismatch\n got: %s\nwant: %s", marker, want)
	}

	plain := CapToolResult(ToolResultInput{ToolName: "scrape_url", OK: true, Content: doc}, ToolResultBudget{})
	if strings.Contains(plain, "read_artifact") || !strings.HasSuffix(plain, " of 63,210 chars omitted]") {
		t.Fatalf("no-artifact marker should be a plain omitted count, got %q", plain[strings.LastIndexByte(plain, '\n')+1:])
	}

	tail := CapToolResult(ToolResultInput{ToolName: "scrape_url", OK: false, Content: doc, ArtifactID: "sha_abc"}, ToolResultBudget{})
	if !strings.Contains(tail[:strings.IndexByte(tail, '\n')], "artifactId=sha_abc offset=0") {
		t.Fatal("tail marker should point at offset 0")
	}
	if groupThousands(48210) != "48,210" || groupThousands(999) != "999" || groupThousands(1000000) != "1,000,000" {
		t.Fatal("groupThousands formatting")
	}
}

func TestCapStepToolResultsTotalBudget(t *testing.T) {
	big := numberedLines(150, 99) // ~15k chars, under line cap
	small := "short result"
	ins := []ToolResultInput{
		{ToolName: "scrape_url", OK: true, Content: big},
		{ToolName: "scrape_url", OK: true, Content: small},
		{ToolName: "scrape_url", OK: true, Content: strings.Repeat("y", 90000)},
		{ToolName: "scrape_url", OK: false, Content: `{"error":"maxPages budget reached"}`},
		{ToolName: "web_search", OK: true, Content: strings.Repeat("z", 40000)},
		{ToolName: "scrape_url", OK: true, Content: numberedLines(150, 99)},
	}
	b := ToolResultBudget{MaxStepChars: 30000}
	outs := CapStepToolResults(ins, b)
	if len(outs) != len(ins) {
		t.Fatalf("result count changed: %d", len(outs))
	}
	total := 0
	for _, o := range outs {
		total += utf8.RuneCountInString(o)
	}
	if total > 30000 {
		t.Fatalf("step total %d exceeds budget", total)
	}
	if outs[1] != small || outs[3] != ins[3].Content {
		t.Fatal("small results must be left untouched by the step budget")
	}
	for _, i := range []int{0, 2, 4, 5} {
		if !strings.Contains(outs[i], "[truncated: ") {
			t.Fatalf("large result %d should be shrunk", i)
		}
	}
	// The originally 90k result reports its full original size, not the per-result-capped size.
	if !strings.Contains(outs[2], "of 90,000 chars omitted") {
		t.Fatalf("omitted count should reference the original size: %q", outs[2][len(outs[2])-80:])
	}

	// Default step budget with six max-size results.
	var six []ToolResultInput
	for i := 0; i < 6; i++ {
		six = append(six, ToolResultInput{ToolName: "scrape_url", OK: true, Content: strings.Repeat("q", 50000)})
	}
	total = 0
	for _, o := range CapStepToolResults(six, ToolResultBudget{}) {
		total += utf8.RuneCountInString(o)
	}
	if total > DefaultStepToolResultMaxChars {
		t.Fatalf("default step total %d exceeds %d", total, DefaultStepToolResultMaxChars)
	}
}

func TestRunAgentLoopCapsToolResultsBeforeModel(t *testing.T) {
	var secondTurn []byte
	turn := 0
	huge := "URL: https://example.com/big\n\n" + numberedLines(5000, 50)
	_, err := RunAgentLoop(context.Background(), RunAgentLoopInput{
		AgentID:           "agt_cap",
		Prompt:            "summarize the big page",
		SeedURLs:          []string{"https://example.com/big"},
		ZeroDataRetention: true,
		MaxSteps:          2,
		MaxPages:          5,
		ToolResultBudget:  ToolResultBudget{MaxChars: 4000},
		LLMConfig: &ResolvedLLMConfig{
			Provider: ProviderOllama, BaseURL: "http://127.0.0.1:11434/v1", Model: "m", IsOfflineLocal: true,
		},
	}, AgentLoopCallbacks{
		LLMTransport: func(_ context.Context, req LLMTransportRequest) (LLMTransportResponse, error) {
			turn++
			if turn == 1 {
				return LLMTransportResponse{Status: 200, Body: []byte(`{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[
					{"id":"tc_big","type":"function","function":{"name":"scrape_url","arguments":"{\"url\":\"https://example.com/big\"}"}}]}}]}`)}, nil
			}
			if req.HTTP != nil {
				secondTurn = []byte(req.HTTP.Body)
			}
			return LLMTransportResponse{Status: 200, Body: []byte(`{"choices":[{"message":{"role":"assistant","content":"done"}}]}`)}, nil
		},
		ExecuteTool: func(_ context.Context, _ AgentToolInvocation) (AgentToolExecutionOutput, error) {
			return AgentToolExecutionOutput{OK: true, SummaryForLLM: huge, ArtifactID: "art_big"}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	var body struct {
		Messages []struct {
			Role       string `json:"role"`
			Content    string `json:"content"`
			ToolCallID string `json:"tool_call_id"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(secondTurn, &body); err != nil {
		t.Fatalf("decode second turn: %v", err)
	}
	found := false
	for _, m := range body.Messages {
		if m.Role == "tool" {
			found = true
			if m.ToolCallID != "tc_big" {
				t.Fatalf("tool_call_id lost: %q", m.ToolCallID)
			}
			assertWithinBudget(t, m.Content, 4000, DefaultToolResultMaxLines)
			if !strings.Contains(m.Content, "artifactId=art_big") {
				t.Fatal("artifact hint missing from capped tool message")
			}
		}
	}
	if !found {
		t.Fatal("no tool message reached the model")
	}
}

func TestCapToolResultPrefixAndBaseOffsetAndToolSchema(t *testing.T) {
	tools := BuildAgentTools(true, false, nil)
	hasReadArtifact := false
	for _, tl := range tools {
		if tl.Name == "read_artifact" {
			hasReadArtifact = true
		}
	}
	if !hasReadArtifact {
		t.Fatal("BuildAgentTools must expose read_artifact even under strictConstrainToURLs")
	}

	prefix := "URL: https://docs.example.com/spec\nTitle: Spec\n\n"
	body := strings.Repeat("b", 25000)
	out := CapToolResult(ToolResultInput{
		ToolName:           "scrape_url",
		OK:                 true,
		Content:            prefix + body,
		ArtifactID:         "md:0123456789abcdef",
		ContentPrefixBytes: len(prefix),
	}, ToolResultBudget{})
	idx := strings.LastIndexByte(out, '\n')
	kept, marker := out[:idx], out[idx+1:]
	wantOff := len(kept) - len(prefix)
	if !strings.Contains(marker, fmt.Sprintf("offset=%d", wantOff)) {
		t.Fatalf("expected prefix-adjusted offset=%d in marker %q", wantOff, marker)
	}

	page2 := CapToolResult(ToolResultInput{
		ToolName:           "read_artifact",
		OK:                 true,
		Content:            strings.Repeat("c", 25000),
		ArtifactID:         "md:0123456789abcdef",
		ArtifactBaseOffset: 15000,
	}, ToolResultBudget{})
	pIdx := strings.LastIndexByte(page2, '\n')
	pKept, pMarker := page2[:pIdx], page2[pIdx+1:]
	if !strings.Contains(pMarker, fmt.Sprintf("offset=%d", 15000+len(pKept))) {
		t.Fatalf("expected base-adjusted offset=%d in marker %q", 15000+len(pKept), pMarker)
	}
}

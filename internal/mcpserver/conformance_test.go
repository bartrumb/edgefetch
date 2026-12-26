package mcpserver

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// simulateChatGPTMCPBridge models the ChatGPT MCP connector result unwrapper:
// it reads result.content[0].text, parses JSON when the text is a JSON object,
// and if that parsed object itself contains a top-level "content" key (colliding
// with MCP CallToolResult.content: ContentBlock[]), attempts to unwrap it as an
// inner CallToolResult — dropping non-array "content" and returning {}.
func simulateChatGPTMCPBridge(reply object) map[string]any {
	result, _ := reply["result"].(object)
	if result == nil {
		return map[string]any{}
	}
	blocks, _ := result["content"].([]object)
	if len(blocks) == 0 {
		return map[string]any{}
	}
	text, _ := blocks[0]["text"].(string)
	if text == "" {
		return map[string]any{}
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(text), &parsed); err != nil || parsed == nil {
		if sc, ok := result["structuredContent"]; ok {
			raw, _ := json.Marshal(sc)
			var out map[string]any
			if json.Unmarshal(raw, &out) == nil && out != nil {
				return out
			}
		}
		return map[string]any{"_rawText": text}
	}
	if innerContent, hasContent := parsed["content"]; hasContent {
		if sc, ok := parsed["structuredContent"].(map[string]any); ok {
			return sc
		}
		if innerBlocks, ok := innerContent.([]any); ok {
			for _, b := range innerBlocks {
				if m, ok := b.(map[string]any); ok && m["type"] == "text" {
					if s, ok := m["text"].(string); ok {
						return map[string]any{"_rawText": s}
					}
				}
			}
		}
		return map[string]any{}
	}
	return parsed
}

// TestMCPReadArtifactAvoidsContentKeyCollisionAndEchoesMetadata proves that
// read_artifact MCP replies rename "content" -> "text", omit reserved
// CallToolResult envelope keys ("content", "structuredContent", "isError", "_meta"),
// always echo ok:true + artifactId, and survive ChatGPT's MCP bridge unwrapper.
func TestMCPReadArtifactAvoidsContentKeyCollisionAndEchoesMetadata(t *testing.T) {
	cases := []struct {
		name       string
		artifactID string
		argsJSON   string
		body       map[string]any
		wantClamp  bool
	}{
		{
			name:       "markdown artifact unclamped",
			artifactID: "md:fb34aa0b133b302b5fc57acafab9bb5d0cbc630e76c71d38e38c8baa427581de",
			argsJSON:   `{"artifactId":"md:fb34aa0b133b302b5fc57acafab9bb5d0cbc630e76c71d38e38c8baa427581de","offset":422,"limit":1000}`,
			body: map[string]any{
				"blobSha256":    "md:fb34aa0b133b302b5fc57acafab9bb5d0cbc630e76c71d38e38c8baa427581de",
				"contentSha256": "fb34aa0b133b302b5fc57acafab9bb5d0cbc630e76c71d38e38c8baa427581de",
				"retention":     "stored",
				"format":        "markdown",
				"totalChars":    4441,
				"totalBytes":    4447,
				"offset":        422,
				"limit":         1000,
				"nextOffset":    1422,
				"hasMore":       true,
				"bodyEncoding":  "utf-8",
				"content":       "## Read pages\n\nFull paged markdown slice.",
			},
		},
		{
			name:       "raw JSON artifact from fetch_batch",
			artifactID: "e72ff4400b09d3118bc094ea94cadc2e865041e00de2b46d0e818c14e9fd2538",
			argsJSON:   `{"artifactId":"e72ff4400b09d3118bc094ea94cadc2e865041e00de2b46d0e818c14e9fd2538"}`,
			body: map[string]any{
				"blobSha256":    "e72ff4400b09d3118bc094ea94cadc2e865041e00de2b46d0e818c14e9fd2538",
				"contentSha256": "bab3dfd2a6c992e4bf589eee05fc9650cc9d6988660b947a7a87b99420d108f9",
				"retention":     "transient",
				"format":        "raw",
				"totalChars":    42,
				"totalBytes":    42,
				"offset":        0,
				"limit":         40000,
				"nextOffset":    nil,
				"hasMore":       false,
				"bodyEncoding":  "utf-8",
				"content":       `{"slideshow":{"title":"Sample Slide Show"}}`,
			},
		},
		{
			name:       "artifact set clamped above 40000 chars",
			artifactID: "set:1111111111111111111111111111111111111111111111111111111111111111",
			argsJSON:   `{"artifactId":"set:1111111111111111111111111111111111111111111111111111111111111111","limit":262144}`,
			body: map[string]any{
				"blobSha256":   "set:1111111111111111111111111111111111111111111111111111111111111111",
				"format":       "raw",
				"totalChars":   100000,
				"offset":       0,
				"limit":        40000,
				"nextOffset":   40000,
				"hasMore":      true,
				"bodyEncoding": "utf-8",
				"content":      "first 40000 chars of set",
				"markdown":     "duplicate markdown field from store",
			},
			wantClamp: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			plan := Open(requestFrom(fullScopes, map[string]string{"version": "2025-11-25"}), []byte(callOf("read_artifact", tc.argsJSON)))
			if len(plan.Steps) != 1 || plan.Steps[0].Call == nil {
				t.Fatalf("expected runnable read_artifact call, got %+v", plan)
			}
			call := plan.Steps[0].Call
			answer := Finish(call.State, Outcome{Status: 200}, call.Body(tc.body))
			answer.FillIn(tc.body)

			unwrapped := simulateChatGPTMCPBridge(answer.Reply)
			if len(unwrapped) == 0 {
				t.Fatalf("ChatGPT MCP bridge collapsed read_artifact output to {}; raw text=%s", textIn(answer.Reply))
			}
			if unwrapped["ok"] != true {
				t.Errorf("expected ok=true, got %v", unwrapped["ok"])
			}
			if unwrapped["artifactId"] != tc.artifactID {
				t.Errorf("expected artifactId=%q, got %v", tc.artifactID, unwrapped["artifactId"])
			}
			if unwrapped["text"] != tc.body["content"] {
				t.Errorf("expected text=%q, got %v", tc.body["content"], unwrapped["text"])
			}
			for _, forbidden := range []string{"content", "markdown", "structuredContent", "isError", "_meta"} {
				if _, exists := unwrapped[forbidden]; exists {
					t.Errorf("forbidden top-level key %q present in MCP read_artifact output: %v", forbidden, unwrapped)
				}
			}
			if tc.wantClamp && unwrapped["limitClamped"] != true {
				t.Errorf("expected limitClamped=true on clamped slice, got %v", unwrapped["limitClamped"])
			}
		})
	}
}

// TestMCPAll20ToolsOutputSerializationInvariants verifies every MCP tool across
// all supported protocol versions emits non-empty text blocks and never leaks
// reserved MCP CallToolResult top-level keys inside its serialized JSON payload.
func TestMCPAll20ToolsOutputSerializationInvariants(t *testing.T) {
	sampleBodies := map[string]map[string]any{
		"scrape":            {"ok": true, "url": "https://example.com/", "status": 200, "markdown": "# Example", "sourceUsed": "origin_html"},
		"extract":           {"ok": true, "query": "install", "results": []any{map[string]any{"url": "https://example.com/", "chunks": []any{"step 1"}}}},
		"map":               {"ok": true, "baseUrl": "https://example.com/", "links": []any{"https://example.com/docs"}},
		"crawl":             {"ok": true, "crawlId": "crw_1", "status": "completed", "pages": []any{}},
		"interact":          {"ok": true, "url": "https://example.com/", "finalUrl": "https://example.com/2", "markdown": "Page 2", "actions": []any{}},
		"fetch_url":         {"ok": true, "httpStatus": 200, "results": []any{map[string]any{"url": "https://httpbin.org/json", "status": 200, "outcome": "ok"}}},
		"fetch_batch":       {"ok": true, "httpStatus": 200, "results": []any{map[string]any{"url": "https://httpbin.org/json", "status": 200, "outcome": "ok"}}},
		"search":            {"ok": true, "query": "edgefetch", "results": []any{map[string]any{"url": "https://edgefetch.dev/", "content": "nested snippet"}}},
		"jobs":              {"ok": true, "jobs": []any{}, "total": 0},
		"catalog":           {"ok": true, "products": []any{}, "total": 0},
		"agent":             {"ok": true, "id": "agt_1", "status": "completed", "routedAdapters": []any{}, "candidateAdapters": []any{}, "usedAdapters": []any{}, "sources": []any{}},
		"company":           {"ok": true, "domain": "example.com", "name": "Example Inc"},
		"salaries":          {"ok": true, "role": "Engineer", "observations": []any{}},
		"list_agents":       {"connected": 1, "agents": []any{map[string]any{"siteId": "node-1", "browserSandbox": "off", "capabilities": []any{"browser-v1"}}}, "affinities": []any{}},
		"read_artifact":     {"blobSha256": "a" + strings.Repeat("0", 63), "format": "raw", "offset": 0, "limit": 100, "nextOffset": nil, "hasMore": false, "totalChars": 5, "content": "hello"},
		"search_artifact":   {"ok": true, "artifactId": "a" + strings.Repeat("0", 63), "format": "raw", "matches": []any{map[string]any{"offset": 0, "line": 1, "length": 5, "text": "hello"}}},
		"search_collection": {"hits": []any{map[string]any{"url": "https://example.com/", "snippet": "hello"}}},
		"find_extractors":   {"matches": []any{map[string]any{"id": "github", "name": "GitHub"}}},
		"discover_mcps":     {"ok": true, "servers": []any{map[string]any{"name": "docs", "description": "Docs server"}}},
		"query_mcp":         {"ok": true, "server": "docs", "sanitized": true, "data": map[string]any{"answer": "ok"}},
	}

	allNames := ToolNames()
	if len(allNames) != 20 {
		t.Fatalf("expected 20 canonical MCP tools, got %d (%v)", len(allNames), allNames)
	}
	for _, version := range supportedVersions {
		for _, toolName := range allNames {
			body, ok := sampleBodies[toolName]
			if !ok {
				t.Fatalf("missing sample body for canonical tool %q", toolName)
			}
			headers := map[string]string{"version": version}
			if version == modernVersion {
				headers["method"] = "tools/call"
				headers["name"] = toolName
			}
			argsJSON := `{}`
			switch toolName {
			case "scrape":
				argsJSON = `{"url":"https://example.com/"}`
			case "read_artifact":
				argsJSON = `{"artifactId":"` + strings.Repeat("a", 64) + `"}`
			case "search_artifact":
				argsJSON = `{"artifactId":"` + strings.Repeat("a", 64) + `","text":"hello"}`
			case "search_collection":
				argsJSON = `{"query":"hello"}`
			case "find_extractors":
				argsJSON = `{"query":"github"}`
			}
			plan := Open(requestFrom(fullScopes, headers), []byte(callOf(toolName, argsJSON)))
			if plan.Problem != nil || len(plan.Steps) != 1 || plan.Steps[0].Call == nil {
				t.Fatalf("version=%s tool=%s failed to open: %+v", version, toolName, plan)
			}
			call := plan.Steps[0].Call
			answer := Finish(call.State, Outcome{Status: 200}, call.Body(body))
			answer.FillIn(body)

			text := textIn(answer.Reply)
			if strings.TrimSpace(text) == "" {
				t.Fatalf("version=%s tool=%s emitted empty content[0].text", version, toolName)
			}
			unwrapped := simulateChatGPTMCPBridge(answer.Reply)
			if len(unwrapped) == 0 {
				t.Fatalf("version=%s tool=%s collapsed to {} under ChatGPT MCP bridge; text=%s", version, toolName, text)
			}
			if toolName == "discover_mcps" || toolName == "query_mcp" {
				if !strings.HasPrefix(text, "<untrusted_mcp_output ") {
					t.Errorf("version=%s tool=%s expected untrusted envelope, got %q", version, toolName, text[:min(40, len(text))])
				}
				continue
			}
			var parsed map[string]any
			if err := json.Unmarshal([]byte(text), &parsed); err != nil || len(parsed) == 0 {
				t.Fatalf("version=%s tool=%s did not emit a non-empty JSON object: err=%v text=%s", version, toolName, err, text)
			}
			for _, reserved := range []string{"content", "structuredContent", "isError", "_meta"} {
				if _, exists := parsed[reserved]; exists {
					t.Errorf("version=%s tool=%s emitted reserved CallToolResult key %q at top level: %s", version, toolName, reserved, text)
				}
			}
		}
	}
}

func TestMCPPass3ErgonomicsScrapeNextCallAndJobsSuggestionAndBoardURL(t *testing.T) {
	// 1. Truncated scrape emits ready-to-use nextCall for read_artifact.
	scrapePlan := Open(requestFrom(fullScopes, map[string]string{"version": "2025-11-25"}), []byte(callOf("scrape", `{"url":"https://example.com/","maxChars":500}`)))
	if len(scrapePlan.Steps) != 1 || scrapePlan.Steps[0].Call == nil {
		t.Fatalf("expected scrape call, got %+v", scrapePlan)
	}
	scrapeBody := map[string]any{
		"ok": true, "url": "https://example.com/", "status": 200, "markdown": "partial",
		"truncated": true, "markdownArtifactId": "md:" + strings.Repeat("a", 64), "nextOffset": 500,
	}
	scrapeCall := scrapePlan.Steps[0].Call
	scrapeAns := Finish(scrapeCall.State, Outcome{Status: 200}, scrapeCall.Body(scrapeBody))
	scrapeAns.FillIn(scrapeBody)
	scrapeOut := simulateChatGPTMCPBridge(scrapeAns.Reply)
	nextCall, _ := scrapeOut["nextCall"].(map[string]any)
	nextArgs, _ := nextCall["arguments"].(map[string]any)
	if nextCall["tool"] != "read_artifact" || nextArgs["artifactId"] != "md:"+strings.Repeat("a", 64) || nextArgs["offset"] != float64(500) {
		t.Fatalf("expected scrape nextCall for read_artifact, got %#v", scrapeOut["nextCall"])
	}

	// 2. jobs with coverage="none" and no unverifiedLeads emits an actionable suggestion.
	jobsPlan := Open(requestFrom(fullScopes, map[string]string{"version": "2025-11-25"}), []byte(callOf("jobs", `{"company":"NoBoardCo","boardUrl":"https://boards.greenhouse.io/noboardco"}`)))
	if len(jobsPlan.Steps) != 1 || jobsPlan.Steps[0].Call == nil {
		t.Fatalf("expected jobs call, got %+v", jobsPlan)
	}
	jobsCall := jobsPlan.Steps[0].Call
	if jobsCall.State.Warning != "" {
		t.Fatalf("boardUrl must be accepted without unknown-argument warning, got %q", jobsCall.State.Warning)
	}
	if _, hasBoardURL := jobsCall.Args["boardUrl"]; hasBoardURL {
		t.Fatalf("boardUrl should be mapped into urls for older node compatibility, got args=%v", jobsCall.Args)
	}
	var forwardedURLs []string
	if err := json.Unmarshal(jobsCall.Args["urls"], &forwardedURLs); err != nil || len(forwardedURLs) != 1 || forwardedURLs[0] != "https://boards.greenhouse.io/noboardco" {
		t.Fatalf("expected boardUrl mapped to urls, got %s (%v)", string(jobsCall.Args["urls"]), err)
	}
	jobsBody := map[string]any{"ok": true, "coverage": "none", "count": 0, "jobs": []any{}}
	jobsAns := Finish(jobsCall.State, Outcome{Status: 200}, jobsCall.Body(jobsBody))
	jobsAns.FillIn(jobsBody)
	jobsOut := simulateChatGPTMCPBridge(jobsAns.Reply)
	if s, _ := jobsOut["suggestion"].(string); !strings.Contains(s, "fallbackSearch:true") || !strings.Contains(s, "boardUrl") {
		t.Fatalf("expected recovery suggestion when coverage=none, got %#v", jobsOut["suggestion"])
	}
}

func TestMCPNextCallPayloadsMatchToolSchemas(t *testing.T) {
	rawTools, err := os.ReadFile(filepath.Join("..", "..", "docs", "mcp-tools.json"))
	if err != nil {
		t.Fatalf("read mcp-tools.json: %v", err)
	}
	var toolDefs []struct {
		Name        string `json:"name"`
		InputSchema struct {
			Required   []string       `json:"required"`
			Properties map[string]any `json:"properties"`
		} `json:"inputSchema"`
	}
	if err := json.Unmarshal(rawTools, &toolDefs); err != nil {
		t.Fatalf("unmarshal mcp-tools.json: %v", err)
	}
	byName := make(map[string]struct {
		Required   []string
		Properties map[string]any
	}, len(toolDefs))
	for _, td := range toolDefs {
		byName[td.Name] = struct {
			Required   []string
			Properties map[string]any
		}{Required: td.InputSchema.Required, Properties: td.InputSchema.Properties}
	}

	validateNextCall := func(label string, out map[string]any) {
		t.Helper()
		nc, ok := out["nextCall"].(map[string]any)
		if !ok {
			t.Fatalf("%s: expected nextCall object, got %#v", label, out["nextCall"])
		}
		toolName, _ := nc["tool"].(string)
		def, exists := byName[toolName]
		if !exists {
			t.Fatalf("%s: nextCall tool %q not in docs/mcp-tools.json", label, toolName)
		}
		args, ok := nc["arguments"].(map[string]any)
		if !ok {
			t.Fatalf("%s: nextCall arguments must be an object, got %#v", label, nc["arguments"])
		}
		for _, req := range def.Required {
			if _, ok := args[req]; !ok {
				t.Fatalf("%s: nextCall missing required arg %q for %s", label, req, toolName)
			}
		}
		for k := range args {
			if _, ok := def.Properties[k]; !ok {
				t.Fatalf("%s: nextCall emits unknown arg %q for %s", label, k, toolName)
			}
		}
	}

	// Truncated scrape nextCall.
	scrapePlan := Open(requestFrom(fullScopes, map[string]string{"version": "2025-11-25"}), []byte(callOf("scrape", `{"url":"https://example.com/","maxChars":500}`)))
	scrapeBody := map[string]any{
		"ok": true, "url": "https://example.com/", "status": 200, "markdown": "partial",
		"truncated": true, "markdownArtifactId": "md:" + strings.Repeat("a", 64), "nextOffset": 500,
	}
	scrapeAns := Finish(scrapePlan.Steps[0].Call.State, Outcome{Status: 200}, scrapePlan.Steps[0].Call.Body(scrapeBody))
	scrapeAns.FillIn(scrapeBody)
	validateNextCall("scrape truncated", simulateChatGPTMCPBridge(scrapeAns.Reply))

	// Screenshot note must omit format so stale pre-v2.9.12 clients can still read the image artifact.
	shotPlan := Open(requestFrom(fullScopes, map[string]string{"version": "2025-11-25"}), []byte(callOf("scrape", `{"url":"https://example.com/","formats":["screenshot"]}`)))
	shotBody := map[string]any{
		"ok": true, "url": "https://example.com/", "status": 200, "markdown": "<b>",
		"screenshotBase64": "AAAA", "screenshotArtifactId": strings.Repeat("b", 64),
	}
	shotAns := Finish(shotPlan.Steps[0].Call.State, Outcome{Status: 200}, shotPlan.Steps[0].Call.Body(shotBody))
	shotAns.FillIn(shotBody)
	shotOut := simulateChatGPTMCPBridge(shotAns.Reply)
	note, _ := shotOut["screenshotNote"].(string)
	if !strings.Contains(note, "read_artifact({ artifactId: screenshotArtifactId })") {
		t.Fatalf("screenshotNote must recommend omitting format for client compatibility, got %q", note)
	}

	// Action screenshot note must also omit format so stale clients can still read actionScreenshotArtifacts.
	actPlan := Open(requestFrom(fullScopes, map[string]string{"version": "2025-11-25"}), []byte(callOf("scrape", `{"url":"https://example.com/"}`)))
	actBody := map[string]any{
		"ok": true, "url": "https://example.com/", "status": 200, "markdown": "<b>",
		"actionScreenshots": float64(1), "actionScreenshotArtifacts": float64(1),
	}
	actAns := Finish(actPlan.Steps[0].Call.State, Outcome{Status: 200}, actPlan.Steps[0].Call.Body(actBody))
	actAns.FillIn(actBody)
	actOut := simulateChatGPTMCPBridge(actAns.Reply)
	actNote, _ := actOut["actionScreenshotsNote"].(string)
	if !strings.Contains(actNote, "read_artifact({ artifactId: actionScreenshotArtifacts[i].artifactId })") {
		t.Fatalf("actionScreenshotsNote must recommend omitting format for client compatibility, got %q", actNote)
	}
}

func TestMCPCompanyAndSalariesOmitMarkdownUnlessRequested(t *testing.T) {
	for _, tc := range []struct {
		tool string
		args string
		body map[string]any
	}{
		{"company", `{"domain":"example.com"}`, map[string]any{"ok": true, "domain": "example.com", "name": "Example", "markdown": "# Example"}},
		{"salaries", `{"title":"Software Engineer"}`, map[string]any{"ok": true, "matched": 1, "markdown": "## Software Engineer"}},
	} {
		// Default omits markdown.
		p1 := Open(requestFrom(fullScopes, map[string]string{"version": "2025-11-25"}), []byte(callOf(tc.tool, tc.args)))
		if len(p1.Steps) != 1 || p1.Steps[0].Call == nil {
			t.Fatalf("%s default open failed: %+v", tc.tool, p1)
		}
		a1 := Finish(p1.Steps[0].Call.State, Outcome{Status: 200}, p1.Steps[0].Call.Body(tc.body))
		a1.FillIn(tc.body)
		out1 := simulateChatGPTMCPBridge(a1.Reply)
		if _, hasMD := out1["markdown"]; hasMD {
			t.Fatalf("%s default MCP response should omit duplicate markdown, got %#v", tc.tool, out1)
		}

		// Opt-in includeMarkdown: true keeps markdown and does not forward includeMarkdown to backend args.
		withMD := strings.TrimSuffix(tc.args, "}") + `,"includeMarkdown":true}`
		p2 := Open(requestFrom(fullScopes, map[string]string{"version": "2025-11-25"}), []byte(callOf(tc.tool, withMD)))
		if len(p2.Steps) != 1 || p2.Steps[0].Call == nil {
			t.Fatalf("%s includeMarkdown open failed: %+v", tc.tool, p2)
		}
		if p2.Steps[0].Call.State.Warning != "" {
			t.Fatalf("%s includeMarkdown should not warn as unknown arg: %q", tc.tool, p2.Steps[0].Call.State.Warning)
		}
		if _, forwarded := p2.Steps[0].Call.Args["includeMarkdown"]; forwarded {
			t.Fatalf("%s should strip includeMarkdown before forwarding backend args", tc.tool)
		}
		a2 := Finish(p2.Steps[0].Call.State, Outcome{Status: 200}, p2.Steps[0].Call.Body(tc.body))
		a2.FillIn(tc.body)
		out2 := simulateChatGPTMCPBridge(a2.Reply)
		if out2["markdown"] != tc.body["markdown"] {
			t.Fatalf("%s includeMarkdown=true should keep markdown %q, got %#v", tc.tool, tc.body["markdown"], out2["markdown"])
		}
	}

	// Rename ("content" -> "text") must stay deterministic even when body also has "text": nil.
	pRead := Open(requestFrom(fullScopes, map[string]string{"version": "2025-11-25"}), []byte(callOf("read_artifact", `{"artifactId":"`+strings.Repeat("a", 64)+`"}`)))
	bodyWithNilText := map[string]any{"blobSha256": strings.Repeat("a", 64), "format": "raw", "content": "slice-data", "text": nil}
	for range 20 {
		ans := Finish(pRead.Steps[0].Call.State, Outcome{Status: 200}, pRead.Steps[0].Call.Body(bodyWithNilText))
		ans.FillIn(bodyWithNilText)
		out := simulateChatGPTMCPBridge(ans.Reply)
		if out["text"] != "slice-data" {
			t.Fatalf("expected rename content->text to win over nil text, got %#v", out)
		}
	}
}

func TestMCPV2910JobsFallbackLoopStrictPayAndCrawlSingleCap(t *testing.T) {
	// 1. jobs with fallbackSearch:true and coverage:none must NEVER tell caller to retry with fallbackSearch:true.
	pJobs := Open(requestFrom(fullScopes, map[string]string{"version": "2025-11-25"}), []byte(callOf("jobs", `{"company":"NotARealCompanyXYZ123","query":"engineer","limit":3,"fallbackSearch":true}`)))
	if len(pJobs.Steps) != 1 || pJobs.Steps[0].Call == nil {
		t.Fatalf("expected jobs call, got %+v", pJobs)
	}
	bodyJobs := map[string]any{
		"ok": true, "coverage": "none", "count": 0, "jobs": []any{}, "unverifiedLeads": []any{},
		"fallbackSearch": true, "fallbackRan": true, "leadsDropped": 3,
		"leadsDroppedReasons": map[string]any{"redirect_url": 1, "company_token_missing": 2},
	}
	ansJobs := Finish(pJobs.Steps[0].Call.State, Outcome{Status: 200}, pJobs.Steps[0].Call.Body(bodyJobs))
	ansJobs.FillIn(bodyJobs)
	outJobs := simulateChatGPTMCPBridge(ansJobs.Reply)
	if s, _ := outJobs["suggestion"].(string); strings.Contains(s, "fallbackSearch:true") {
		t.Fatalf("fallbackSearch already ran; suggestion must not loop with fallbackSearch:true, got %q", s)
	}
	if outJobs["fallbackSearch"] != true || outJobs["fallbackRan"] != true || outJobs["leadsDropped"] != float64(3) {
		t.Fatalf("expected fallback telemetry preserved, got %#v", outJobs)
	}

	// 2. jobs with strictPay:true always emits explicit integer payUnknownExcludedCount (even when 0).
	pStrict := Open(requestFrom(fullScopes, map[string]string{"version": "2025-11-25"}), []byte(callOf("jobs", `{"company":"Cloudflare","strictPay":true,"basis":"base"}`)))
	if len(pStrict.Steps) != 1 || pStrict.Steps[0].Call == nil {
		t.Fatalf("expected strictPay jobs call, got %+v", pStrict)
	}
	if pStrict.Steps[0].Call.State.Warning != "" {
		t.Fatalf("basis should be accepted without warning, got %q", pStrict.Steps[0].Call.State.Warning)
	}
	bodyStrict := map[string]any{"ok": true, "coverage": "full", "count": 1, "strictPay": true, "jobs": []any{map[string]any{"title": "Eng"}}}
	ansStrict := Finish(pStrict.Steps[0].Call.State, Outcome{Status: 200}, pStrict.Steps[0].Call.Body(bodyStrict))
	ansStrict.FillIn(bodyStrict)
	outStrict := simulateChatGPTMCPBridge(ansStrict.Reply)
	if v, ok := outStrict["payUnknownExcludedCount"]; !ok || v != float64(0) {
		t.Fatalf("expected explicit payUnknownExcludedCount=0 when strictPay=true, got %#v", outStrict)
	}

	// 3. crawl strips legacy pageLimit from MCP payload, keeping limit and maxDepth unambiguous.
	pCrawl := Open(requestFrom(fullScopes, map[string]string{"version": "2025-11-25"}), []byte(callOf("crawl", `{"url":"https://example.com","limit":2,"maxDepth":1}`)))
	if len(pCrawl.Steps) != 1 || pCrawl.Steps[0].Call == nil {
		t.Fatalf("expected crawl call, got %+v", pCrawl)
	}
	bodyCrawl := map[string]any{"ok": true, "crawlId": "crw_1", "status": "completed", "limit": 2, "maxDepth": 1, "pageLimit": 25, "pages": []any{}}
	ansCrawl := Finish(pCrawl.Steps[0].Call.State, Outcome{Status: 200}, pCrawl.Steps[0].Call.Body(bodyCrawl))
	ansCrawl.FillIn(bodyCrawl)
	outCrawl := simulateChatGPTMCPBridge(ansCrawl.Reply)
	if _, hasPageLimit := outCrawl["pageLimit"]; hasPageLimit {
		t.Fatalf("crawl MCP payload must strip pageLimit, got %#v", outCrawl)
	}
	if outCrawl["limit"] != float64(2) || outCrawl["maxDepth"] != float64(1) {
		t.Fatalf("crawl limit/maxDepth must remain intact, got %#v", outCrawl)
	}
}

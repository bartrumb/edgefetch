package hub

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/browser"
	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
)

func assertPortableSchemaGo(t *testing.T, node any, path string) {
	t.Helper()
	obj, ok := node.(map[string]any)
	if !ok {
		return
	}
	if _, isArr := obj["type"].([]any); isArr {
		t.Fatalf("%s: JSON Schema type arrays are rejected by strict LLM providers", path)
	}
	for _, forbidden := range []string{"$ref", "$defs", "oneOf", "not"} {
		if _, exists := obj[forbidden]; exists {
			t.Fatalf("%s: %s is unsupported by strict provider validators", path, forbidden)
		}
	}
	if obj["type"] == "array" {
		if _, hasItems := obj["items"].(map[string]any); !hasItems {
			t.Fatalf("%s: array schema must declare items", path)
		}
	}
	if reqs, ok := obj["required"].([]any); ok {
		props, _ := obj["properties"].(map[string]any)
		for _, r := range reqs {
			k, _ := r.(string)
			if k == "" || props == nil {
				t.Fatalf("%s: required field %q missing properties", path, k)
			}
			if _, ok := props[k]; !ok {
				t.Fatalf("%s: required field %q missing from properties", path, k)
			}
		}
	}
	if props, ok := obj["properties"].(map[string]any); ok {
		for k, v := range props {
			assertPortableSchemaGo(t, v, path+".properties."+k)
		}
	}
	if items, ok := obj["items"]; ok {
		assertPortableSchemaGo(t, items, path+".items")
	}
	if anyOf, ok := obj["anyOf"].([]any); ok {
		for i, branch := range anyOf {
			assertPortableSchemaGo(t, branch, path+".anyOf["+string(rune('0'+i))+"]")
		}
	}
}

func findInternalKeysGo(val any, path string, out *[]string) {
	switch v := val.(type) {
	case map[string]any:
		for k, child := range v {
			next := path + "." + k
			if strings.HasPrefix(k, "_") {
				*out = append(*out, next)
			}
			findInternalKeysGo(child, next, out)
		}
	case []any:
		for _, item := range v {
			findInternalKeysGo(item, path+"[]", out)
		}
	}
}

func TestGoHubMCPContractInvariantsAll20ToolsAndArtifacts(t *testing.T) {
	// 1x1 valid PNG header + IHDR bytes (enough for PNG magic sniffing and base64 decode).
	tinyPNG := base64.StdEncoding.EncodeToString([]byte{
		0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a,
		0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52,
		0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
		0x08, 0x02,
	})

	rte := newRouteTestEnv(t, nil)
	realSrv := NewServer(Config{CallerToken: strings.Repeat("t", 32), DataDir: t.TempDir(), DisableOAuth: true, DisableUpdateCheck: true})
	t.Cleanup(func() { _ = realSrv.Close() })
	rte.handler.deps.PersistRawArtifact = realSrv.persistRawArtifact
	rte.handler.deps.PersistMarkdownArtifact = realSrv.persistMarkdownArtifact
	rte.handler.deps.StoreText = realSrv.storeText
	rte.handler.deps.OpenArtifactSet = realSrv.openArtifactSet
	rte.handler.deps.ReadArtifactPage = realSrv.readArtifactPage
	rte.handler.deps.OpenArtifactText = realSrv.openArtifactText
	rte.handler.deps.IngestCollectionPage = realSrv.ingestCollectionPage
	rte.handler.deps.SearchCollection = realSrv.searchCollection
	rte.mu.Lock()
	rte.hasBrowser = true
	rte.mockHandler = func(rq crawl.Request, _ crawl.Options) crawl.Result {
		if strings.Contains(rq.URL, ".invalid") {
			return crawl.Result{
				URL: rq.URL, Outcome: classify.OutcomeDNSNotFound, Problem: "domain does not exist (DNS NXDOMAIN)",
			}
		}
		if strings.Contains(rq.URL, "/products.json") {
			return crawl.Result{
				URL:         rq.URL,
				FinalURL:    rq.URL,
				Status:      http.StatusOK,
				Outcome:     classify.OutcomeOK,
				ContentType: "application/json",
				Body:        `{"products":[]}`,
			}
		}
		if rq.Interact != nil {
			return crawl.Result{
				URL:               rq.URL,
				FinalURL:          "https://quotes.toscrape.com/js/page/2/",
				Status:            http.StatusOK,
				Outcome:           classify.OutcomeOK,
				Rendered:          true,
				Body:              `<html><body><main><p>Page 2</p></main></body></html>`,
				ActionResults:     []browser.ActionResult{{Index: 0, Type: "click", URLChanged: true, DOMChanged: true}},
				ActionScreenshots: []string{tinyPNG},
			}
		}
		return crawl.Result{
			URL:         rq.URL,
			FinalURL:    rq.URL,
			Status:      http.StatusOK,
			Outcome:     classify.OutcomeOK,
			ContentType: "text/html; charset=utf-8",
			Body:        `<html><head><title>Example</title></head><body><main><h1>Example</h1><p>EdgeFetch parity test content.</p></main></body></html>`,
		}
	}
	rte.mu.Unlock()

	// Seed one raw text artifact so read_artifact clamp/fallback + search_artifact execute on real hubstore data.
	artID, err := rte.handler.deps.PersistRawArtifact(t.Context(), "hello world edgefetch artifact body", "owner", "public")
	if err != nil || len(artID) != 64 {
		t.Fatalf("PersistRawArtifact failed: id=%q err=%v", artID, err)
	}

	callRPC := func(method string, params any) map[string]any {
		reqBody, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
		req := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(reqBody))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		rte.handler.HandleMCP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("MCP %s HTTP %d: %s", method, rec.Code, rec.Body.String())
		}
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("MCP %s invalid JSON: %v", method, err)
		}
		if out["error"] != nil {
			t.Fatalf("MCP %s JSON-RPC error: %+v", method, out["error"])
		}
		res, _ := out["result"].(map[string]any)
		return res
	}

	// 1. tools/list: exact 20 tools with portable cross-provider schemas.
	listRes := callRPC("tools/list", nil)
	toolsAny, _ := listRes["tools"].([]any)
	if len(toolsAny) != 20 {
		t.Fatalf("expected 20 canonical MCP tools, got %d", len(toolsAny))
	}
	listedNames := make([]string, 0, len(toolsAny))
	for _, raw := range toolsAny {
		tool, _ := raw.(map[string]any)
		name, _ := tool["name"].(string)
		listedNames = append(listedNames, name)
		assertPortableSchemaGo(t, tool["inputSchema"], name)
	}
	slices.Sort(listedNames)

	// 2. tools/call across all 20 canonical tools.
	cases := []struct {
		name         string
		args         map[string]any
		allowError   bool
		checkPayload func(t *testing.T, payload map[string]any, content []any)
	}{
		{name: "list_agents", args: map[string]any{}},
		{name: "find_extractors", args: map[string]any{"query": "pypi", "limit": 3}},
		{
			name: "read_artifact",
			args: map[string]any{"artifactId": artID, "format": "markdown", "offset": 99999999},
			checkPayload: func(t *testing.T, payload map[string]any, _ []any) {
				if payload["offsetClamped"] != true {
					t.Fatalf("expected offsetClamped=true, got %+v", payload)
				}
				if payload["formatFallback"] != "raw_no_derived_markdown" {
					t.Fatalf("expected formatFallback=raw_no_derived_markdown, got %+v", payload)
				}
				if payload["hasMore"] != false {
					t.Fatalf("expected hasMore=false on clamped artifact page, got %+v", payload)
				}
			},
		},
		{name: "search_artifact", args: map[string]any{"artifactId": artID, "text": "edgefetch"}},
		{
			name: "scrape",
			args: map[string]any{"url": "https://example.com/", "collectionId": "docs"},
			checkPayload: func(t *testing.T, payload map[string]any, _ []any) {
				if payload["collectionId"] != "docs" {
					t.Fatalf("expected scrape to echo collectionId=docs, got %+v", payload)
				}
			},
		},
		{
			name: "search_collection",
			args: map[string]any{"collectionId": "docs", "query": "EdgeFetch parity"},
			checkPayload: func(t *testing.T, payload map[string]any, _ []any) {
				hits, _ := payload["hits"].([]any)
				if len(hits) < 1 {
					t.Fatalf("expected search_collection to return indexed scrape hit, got %+v", payload)
				}
			},
		},
		{
			name: "fetch_url",
			args: map[string]any{"url": "https://example.com/", "includeBody": false},
			checkPayload: func(t *testing.T, payload map[string]any, _ []any) {
				results, _ := payload["results"].([]any)
				if len(results) != 1 {
					t.Fatalf("expected 1 fetch_url result, got %+v", payload)
				}
				r0, _ := results[0].(map[string]any)
				setID, _ := r0["artifactId"].(string)
				if r0["bodyOmitted"] != true || r0["hasMore"] != true || setID == "" {
					t.Fatalf("expected fetch_url(includeBody=false) bodyOmitted+hasMore+artifactId, got %+v", r0)
				}
				setRead := callRPC("tools/call", map[string]any{
					"name":      "read_artifact",
					"arguments": map[string]any{"artifactId": setID, "format": "markdown", "offset": 99999999},
				})
				blocks, _ := setRead["content"].([]any)
				b0, _ := blocks[0].(map[string]any)
				var sp map[string]any
				_ = json.Unmarshal([]byte(strField(b0["text"])), &sp)
				if sp["offsetClamped"] != true || sp["formatFallback"] != "raw_no_derived_markdown" || sp["hasMore"] != false {
					t.Fatalf("expected set: read_artifact clamp+fallback+hasMore=false, got %+v", sp)
				}
			},
		},
		{
			name: "fetch_batch",
			args: map[string]any{"urls": []string{"https://example.com/1", "https://example.com/2"}, "includeBody": false},
			checkPayload: func(t *testing.T, payload map[string]any, _ []any) {
				results, _ := payload["results"].([]any)
				if len(results) != 2 {
					t.Fatalf("expected 2 fetch_batch results, got %+v", payload)
				}
				for i, item := range results {
					m, _ := item.(map[string]any)
					if m["bodyOmitted"] != true || m["hasMore"] != true || strField(m["artifactId"]) == "" {
						t.Fatalf("fetch_batch[%d] expected bodyOmitted+hasMore+artifactId, got %+v", i, m)
					}
				}
			},
		},
		{name: "extract", args: map[string]any{"urls": []string{"https://example.com/"}}},
		{
			name: "interact",
			args: map[string]any{
				"url":                "https://quotes.toscrape.com/js/",
				"includeScreenshots": true,
				"actions":            []any{map[string]any{"type": "click", "text": "Next"}},
			},
			checkPayload: func(t *testing.T, payload map[string]any, _ []any) {
				if _, leakedInline := payload["actionScreenshots"]; leakedInline {
					t.Fatalf("MCP interact must drop inline actionScreenshots once stored as artifacts: %+v", payload)
				}
				shots, _ := payload["actionScreenshotArtifacts"].([]any)
				if len(shots) != 1 {
					t.Fatalf("expected 1 actionScreenshotArtifacts entry, got %+v", payload)
				}
				shot0, _ := shots[0].(map[string]any)
				shotID, _ := shot0["artifactId"].(string)
				imgRes := callRPC("tools/call", map[string]any{
					"name":      "read_artifact",
					"arguments": map[string]any{"artifactId": shotID, "format": "image"},
				})
				blocks, _ := imgRes["content"].([]any)
				foundImg := false
				for _, b := range blocks {
					bm, _ := b.(map[string]any)
					if bm["type"] == "image" && bm["mimeType"] == "image/png" && bm["data"] == tinyPNG {
						foundImg = true
					}
				}
				if !foundImg {
					t.Fatalf("read_artifact(format=image) missing native image/png block: %+v", blocks)
				}
			},
		},
		{name: "map", args: map[string]any{"url": "https://example.com/"}},
		{name: "crawl", args: map[string]any{"url": "https://example.com/", "limit": 2, "maxDepth": 1}},
		{name: "search", args: map[string]any{"query": "edgefetch"}, allowError: true},
		{name: "jobs", args: map[string]any{"query": "engineer", "company": "Example"}, allowError: true},
		{name: "company", args: map[string]any{"domain": "example.com"}, allowError: true},
		{name: "salaries", args: map[string]any{"title": "Software Engineer"}},
		{name: "catalog", args: map[string]any{"url": "https://example.com/"}},
		{name: "agent", args: map[string]any{"prompt": "Summarize", "urls": []string{"https://example.com/"}}, allowError: true},
		{name: "discover_mcps", args: map[string]any{"query": "docs"}, allowError: true},
		{name: "query_mcp", args: map[string]any{"action": "list_connected"}},
	}

	seenMap := map[string]bool{}
	for _, tc := range cases {
		seenMap[tc.name] = true
	}
	testedNames := make([]string, 0, len(seenMap))
	for k := range seenMap {
		testedNames = append(testedNames, k)
	}
	slices.Sort(testedNames)
	if !slices.Equal(testedNames, listedNames) {
		t.Fatalf("tested tools %v != tools/list %v", testedNames, listedNames)
	}

	untrustedRe := regexp.MustCompile(`(?s)^<untrusted[^>]*>\s*(.*?)\s*</untrusted[^>]*>$`)
	fenceRe := regexp.MustCompile("(?s)^```[a-z]*\\r?\\n(.*?)\\r?\\n```$")

	for _, tc := range cases {
		res := callRPC("tools/call", map[string]any{"name": tc.name, "arguments": tc.args})
		if !tc.allowError && res["isError"] == true {
			t.Fatalf("%s unexpected isError=true: %+v", tc.name, res)
		}
		blocks, _ := res["content"].([]any)
		var text string
		for _, b := range blocks {
			bm, _ := b.(map[string]any)
			if bm["type"] == "text" {
				text, _ = bm["text"].(string)
				break
			}
		}
		if strings.TrimSpace(text) == "" {
			t.Fatalf("%s missing text content block", tc.name)
		}
		rawJSON := strings.TrimSpace(text)
		if tc.name == "discover_mcps" || tc.name == "query_mcp" {
			m := untrustedRe.FindStringSubmatch(rawJSON)
			if m == nil {
				t.Fatalf("%s must wrap external MCP output in <untrusted...> tags: %s", tc.name, rawJSON)
			}
			rawJSON = strings.TrimSpace(m[1])
			if fm := fenceRe.FindStringSubmatch(rawJSON); fm != nil {
				rawJSON = strings.TrimSpace(fm[1])
			}
		}
		var payload map[string]any
		if err := json.Unmarshal([]byte(rawJSON), &payload); err != nil {
			t.Fatalf("%s non-JSON text payload: %v (%s)", tc.name, err, rawJSON)
		}
		if via, _ := payload["via"].(string); strings.TrimSpace(via) == "" {
			t.Fatalf("%s missing top-level via: %+v", tc.name, payload)
		}
		if dur, ok := payload["durationMs"].(float64); !ok || dur < 0 {
			t.Fatalf("%s missing numeric durationMs >= 0: %+v", tc.name, payload)
		}
		var leaks []string
		findInternalKeysGo(payload, "$", &leaks)
		if len(leaks) > 0 {
			t.Fatalf("%s leaked internal _* keys: %v", tc.name, leaks)
		}
		if tc.checkPayload != nil {
			tc.checkPayload(t, payload, blocks)
		}
	}
}

func TestPersistResponseScreenshotsRespectsRelayEphemeralAndInteractPrivacy(t *testing.T) {
	tinyPNG := base64.StdEncoding.EncodeToString([]byte{
		0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a,
		0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52,
		0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
		0x08, 0x02,
	})
	rte := newRouteTestEnv(t, nil)
	realSrv := NewServer(Config{CallerToken: strings.Repeat("t", 32), DataDir: t.TempDir(), DisableOAuth: true, DisableUpdateCheck: true})
	t.Cleanup(func() { _ = realSrv.Close() })
	rte.handler.deps.PersistRawArtifact = realSrv.persistRawArtifact
	rte.handler.deps.ReadArtifactPage = realSrv.readArtifactPage
	rte.handler.deps.OpenArtifactText = realSrv.openArtifactText
	rte.mu.Lock()
	rte.hasBrowser = true
	rte.mockHandler = func(rq crawl.Request, _ crawl.Options) crawl.Result {
		return crawl.Result{
			URL:               rq.URL,
			FinalURL:          rq.URL,
			Status:            http.StatusOK,
			Outcome:           classify.OutcomeOK,
			Rendered:          true,
			ContentType:       "text/html; charset=utf-8",
			Body:              `<html><body><main><p>Interactive page</p></main></body></html>`,
			ScreenshotBase64:  tinyPNG,
			ActionScreenshots: []string{tinyPNG},
		}
	}
	rte.mu.Unlock()

	// 1. Relayed calls must NOT persist screenshots locally on the node.
	relayCtx := WithRelayCaller(t.Context(), RelayCaller{UserID: "owner", Principal: "cloudflare-hub"})
	relayedOut, _, relayedSt := rte.handler.ExecuteScrape(relayCtx, ScrapeRequest{
		URL: "https://example.com/relay", Formats: []any{"markdown", "screenshot"},
	}, http.Header{}, "owner")
	if relayedSt != http.StatusOK {
		t.Fatalf("relayed scrape status=%d body=%+v", relayedSt, relayedOut)
	}
	if _, hasID := relayedOut["screenshotArtifactId"]; hasID {
		t.Fatalf("relayed scrape must not attach node-local screenshotArtifactId: %+v", relayedOut)
	}

	// 2. Ephemeral scrapes must NOT persist screenshots to disk.
	ephOut, _, ephSt := rte.handler.ExecuteScrape(t.Context(), ScrapeRequest{
		URL: "https://example.com/ephemeral", Formats: []any{"markdown", "screenshot"}, Ephemeral: true,
	}, http.Header{}, "owner")
	if ephSt != http.StatusOK {
		t.Fatalf("ephemeral scrape status=%d body=%+v", ephSt, ephOut)
	}
	if _, hasID := ephOut["screenshotArtifactId"]; hasID {
		t.Fatalf("ephemeral scrape must not persist screenshotArtifactId: %+v", ephOut)
	}

	// 3. Interactive session main screenshot must be private (404 for another tenant, 200 for owner).
	interOut, _, interSt := rte.handler.ExecuteInteract(t.Context(), map[string]any{
		"url":                "https://example.com/interact",
		"formats":            []any{"markdown", "screenshot"},
		"includeScreenshots": true,
		"actions":            []any{map[string]any{"type": "observe"}},
	}, http.Header{}, "owner")
	if interSt != http.StatusOK {
		t.Fatalf("interact status=%d body=%+v", interSt, interOut)
	}
	shotID, _ := interOut["screenshotArtifactId"].(string)
	if len(shotID) != 64 {
		t.Fatalf("expected 64-hex screenshotArtifactId on non-ephemeral interact, got %+v", interOut)
	}
	if _, bobStatus, _ := realSrv.store.OpenArtifactText("bob", false, shotID); bobStatus != http.StatusNotFound {
		t.Fatalf("interactive main screenshot must be private (404 for bob), got status=%d", bobStatus)
	}
	if _, ownerStatus, _ := realSrv.store.OpenArtifactText("owner", true, shotID); ownerStatus != http.StatusOK {
		t.Fatalf("interactive main screenshot must be readable by owner, got status=%d", ownerStatus)
	}
}

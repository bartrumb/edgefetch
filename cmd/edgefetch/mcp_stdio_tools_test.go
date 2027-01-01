package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

type stdioLocalRT func(*http.Request) (*http.Response, error)

func (f stdioLocalRT) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestMCPStdioExposesEightToolsAndLocalArtifacts(t *testing.T) {
	longParagraphs := strings.Repeat("<p>EdgeFetch documentation section with needle_token_42 inside.</p>\n", 40)
	tr := stdioLocalRT(func(r *http.Request) (*http.Response, error) {
		ct := "text/html"
		body := "<html><head><title>Long Doc</title></head><body><main><h1>Long Doc</h1>" + longParagraphs + "</main></body></html>"
		if r.URL.Path == "/robots.txt" {
			ct = "text/plain"
			body = "User-agent: *\nAllow: /\n"
		}
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": []string{ct}},
			Request:    r,
			Body:       io.NopCloser(strings.NewReader(body)),
		}, nil
	})
	deps := cliDeps{
		transport: tr,
		allow:     func(*url.URL) error { return nil },
		getenv:    func(string) string { return "" },
	}

	var input strings.Builder
	input.WriteString(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}` + "\n")
	input.WriteString(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"scrape","arguments":{"url":"https://docs.example.test/long","maxChars":200}}}` + "\n")
	input.WriteString(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"extract","arguments":{"urls":["https://docs.example.test/long"],"query":"needle_token_42","maxCharsPerSource":600}}}` + "\n")

	var out bytes.Buffer
	if rc := runMCPStdio(context.Background(), strings.NewReader(input.String()), &out, io.Discard, deps); rc != 0 {
		t.Fatalf("runMCPStdio rc=%d", rc)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("expected 3 JSON-RPC replies, got %d: %s", len(lines), out.String())
	}

	// 1. tools/list has all 8 local tools.
	var listResp struct {
		Result struct {
			Tools []struct {
				Name        string `json:"name"`
				InputSchema struct {
					Properties map[string]map[string]any `json:"properties"`
				} `json:"inputSchema"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[0]), &listResp); err != nil {
		t.Fatalf("decode tools/list: %v", err)
	}
	gotTools := map[string]bool{}
	for _, tl := range listResp.Result.Tools {
		gotTools[tl.Name] = true
		if tl.Name == "search_artifact" {
			csProp, ok := tl.InputSchema.Properties["caseSensitive"]
			if !ok {
				t.Fatalf("search_artifact schema missing caseSensitive property")
			}
			if _, hasDefault := csProp["default"]; hasDefault {
				t.Fatalf("search_artifact caseSensitive schema must not claim a fixed default: %v", csProp)
			}
		}
	}
	for _, want := range []string{"scrape", "fetch_url", "fetch_batch", "map", "extract", "read_artifact", "search_artifact", "doctor"} {
		if !gotTools[want] {
			t.Fatalf("missing local stdio tool %q in %v", want, gotTools)
		}
	}
	if len(listResp.Result.Tools) != 8 {
		t.Fatalf("expected 8 local stdio tools, got %d", len(listResp.Result.Tools))
	}

	// 2. Truncated scrape emits markdownArtifactId + nextCall -> read_artifact & search_artifact work in same session.
	var scrapeRPC struct {
		Result struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[1]), &scrapeRPC); err != nil {
		t.Fatalf("decode scrape rpc: %v", err)
	}
	var scrapeBody struct {
		Markdown           string `json:"markdown"`
		Truncated          bool   `json:"truncated"`
		MarkdownArtifactID string `json:"markdownArtifactId"`
		NextOffset         int    `json:"nextOffset"`
		NextCall           struct {
			Tool string `json:"tool"`
		} `json:"nextCall"`
	}
	if err := json.Unmarshal([]byte(scrapeRPC.Result.Content[0].Text), &scrapeBody); err != nil {
		t.Fatalf("decode scrape body: %v (%s)", err, scrapeRPC.Result.Content[0].Text)
	}
	if !scrapeBody.Truncated || scrapeBody.MarkdownArtifactID == "" || scrapeBody.NextCall.Tool != "read_artifact" {
		t.Fatalf("expected truncated scrape with local markdownArtifactId and nextCall, got %+v", scrapeBody)
	}

	// 3. extract returns query-ranked passages.
	if !strings.Contains(lines[2], "needle_token_42") {
		t.Fatalf("expected extract reply to include ranked passage with needle_token_42: %s", lines[2])
	}

	// Test direct read_artifact seam and search_artifact against a shared localArtifactStore.
	store := newLocalArtifactStore(localArtifactMaxBytes)
	artID := store.put(strings.Repeat("alpha ", 100)+"TARGET_MARKER "+strings.Repeat("beta ", 100), true)
	readRPC := executeMCPStdioToolCallWithArtifacts(
		context.Background(), 10, "read_artifact",
		json.RawMessage(`{"artifactId":"`+artID+`","offset":600,"limit":50}`),
		nil, nil, nil, deps, nil, store,
	)
	readTxt := readRPC["result"].(map[string]any)["content"].([]map[string]any)[0]["text"].(string)
	if !strings.Contains(readTxt, "TARGET_MARKER") {
		t.Fatalf("expected read_artifact slice to contain TARGET_MARKER, got %s", readTxt)
	}

	searchRPC := executeMCPStdioToolCallWithArtifacts(
		context.Background(), 11, "search_artifact",
		json.RawMessage(`{"artifactId":"`+artID+`","text":"TARGET_MARKER"}`),
		nil, nil, nil, deps, nil, store,
	)
	searchTxt := searchRPC["result"].(map[string]any)["content"].([]map[string]any)[0]["text"].(string)
	if !strings.Contains(searchTxt, `"totalMatches": 1`) {
		t.Fatalf("expected search_artifact to find 1 match, got %s", searchTxt)
	}
}

func TestMCPStdioMapFollowsRobotsSitemapDirective(t *testing.T) {
	tr := stdioLocalRT(func(r *http.Request) (*http.Response, error) {
		var status int
		var ct, body string
		switch r.URL.Path {
		case "/robots.txt":
			status, ct, body = 200, "text/plain", "User-agent: *\nAllow: /\nSitemap: https://docs.example.test/custom-sitemap.xml\n"
		case "/custom-sitemap.xml":
			status, ct, body = 200, "application/xml", `<?xml version="1.0"?><urlset><url><loc>https://docs.example.test/from-robots-sitemap</loc></url></urlset>`
		case "/sitemap.xml", "/llms.txt":
			status, ct, body = 404, "text/plain", "not found"
		default:
			status, ct, body = 200, "text/html", "<html><head><title>Home</title></head><body><main><h1>Home</h1></main></body></html>"
		}
		return &http.Response{
			StatusCode: status,
			Header:     http.Header{"Content-Type": []string{ct}},
			Request:    r,
			Body:       io.NopCloser(strings.NewReader(body)),
		}, nil
	})
	deps := cliDeps{
		transport: tr,
		allow:     func(*url.URL) error { return nil },
		getenv:    func(string) string { return "" },
	}
	var out bytes.Buffer
	in := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"map","arguments":{"url":"https://docs.example.test/"}}}` + "\n"
	if rc := runMCPStdio(context.Background(), strings.NewReader(in), &out, io.Discard, deps); rc != 0 {
		t.Fatalf("runMCPStdio rc=%d", rc)
	}
	if !strings.Contains(out.String(), "https://docs.example.test/from-robots-sitemap") {
		t.Fatalf("expected map to discover URL from /robots.txt Sitemap directive, got: %s", out.String())
	}
}

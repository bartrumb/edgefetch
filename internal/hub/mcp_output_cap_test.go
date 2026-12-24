package hub

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/hub/hubstore"
)

func decodeMCPToolText(t *testing.T, res map[string]any) map[string]any {
	t.Helper()
	content, _ := res["content"].([]any)
	if len(content) == 0 {
		t.Fatalf("tool result has no content: %+v", res)
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(content[0].(map[string]any)["text"].(string)), &out); err != nil {
		t.Fatalf("tool text is not JSON: %v", err)
	}
	return out
}

// callToolAs sends a tools/call to the hub. A call that the hub refuses as a whole reads as a failed one.
func callToolAs(t *testing.T, h *RouteHandler, p AuthPrincipal, name string, args map[string]any) map[string]any {
	t.Helper()
	_, reply := doJSONReq(t, h, "POST", "/mcp", map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": name, "arguments": args},
	}, nil, &p)
	if result, ok := reply["result"].(map[string]any); ok {
		return result
	}
	return map[string]any{"isError": true, "refused": reply["error"]}
}

func fullScopeMCPPrincipal() AuthPrincipal {
	return AuthPrincipal{Authenticated: true, Kind: "owner", UserID: "owner", Scopes: []string{"crawl:read", "crawl:fetch"}}
}

// MCP clients cap a tool result near 25K tokens, so read_artifact must not return 256K characters unless the caller
// opts in with allowLarge:true.
func TestMCPReadArtifactClampsLimitUnlessAllowLarge(t *testing.T) {
	rte := newRouteTestEnv(t, nil)
	ctx := WithPrincipal(context.Background(), fullScopeMCPPrincipal())
	doc := strings.Repeat("synthetic paragraph of filler text for paging.\n", 6000) // ~288K chars
	artID := rte.handler.persistArtifact(ctx, doc, "owner", "public")

	res := callToolAs(t, rte.handler, fullScopeMCPPrincipal(), "read_artifact", map[string]any{"artifactId": artID, "limit": 262144})
	if res["isError"] == true {
		t.Fatalf("read_artifact failed: %+v", res)
	}
	page := decodeMCPToolText(t, res)
	if _, hasContent := page["content"]; hasContent {
		t.Fatalf("MCP read_artifact must not emit top-level content key (collides with CallToolResult.content)")
	}
	if page["ok"] != true {
		t.Fatalf("MCP read_artifact must set ok=true; got %v", page["ok"])
	}
	content, _ := page["text"].(string)
	if len(content) > extract.MCPSafeInlineChars {
		t.Fatalf("read_artifact returned %d chars without allowLarge; want <= %d", len(content), extract.MCPSafeInlineChars)
	}
	next, ok := page["nextOffset"].(float64)
	if !ok || int(next) != len(content) {
		t.Fatalf("clamped page must carry nextOffset == returned length; got %v (len %d)", page["nextOffset"], len(content))
	}
	if page["artifactId"] != artID || page["limitClamped"] != true {
		t.Fatalf("clamped page must echo artifactId and limitClamped:true; got artifactId=%v limitClamped=%v", page["artifactId"], page["limitClamped"])
	}

	resLarge := callToolAs(t, rte.handler, fullScopeMCPPrincipal(), "read_artifact", map[string]any{"artifactId": artID, "limit": 262144, "allowLarge": true})
	large := decodeMCPToolText(t, resLarge)
	if _, hasContent := large["content"]; hasContent {
		t.Fatalf("MCP read_artifact allowLarge must not emit top-level content key")
	}
	if got := len(large["text"].(string)); got <= extract.MCPSafeInlineChars {
		t.Fatalf("allowLarge:true should return more than the safe cap; got %d", got)
	}
	if _, has := large["limitClamped"]; has {
		t.Fatalf("allowLarge:true page must not report limitClamped")
	}
}

func TestMCPScrapeClampsMaxCharsUnlessAllowLarge(t *testing.T) {
	rte := newRouteTestEnv(t, nil)
	para := strings.Repeat("Synthetic body sentence for a long article page. ", 40)
	var sb strings.Builder
	sb.WriteString("<!doctype html><html><head><title>Long</title></head><body><main><h1>Long</h1>")
	for range 120 {
		sb.WriteString("<p>" + para + "</p>")
	}
	sb.WriteString("</main></body></html>")
	html := sb.String()
	rte.mockHandler = func(rq crawl.Request, _ crawl.Options) crawl.Result {
		return crawl.Result{URL: rq.URL, FinalURL: rq.URL, Status: 200, Outcome: classify.OutcomeOK, ContentType: "text/html", Body: html}
	}
	res := callToolAs(t, rte.handler, fullScopeMCPPrincipal(), "scrape", map[string]any{"url": "https://example.com/long", "maxChars": 200000})
	out := decodeMCPToolText(t, res)
	md, _ := out["markdown"].(string)
	if len(md) > extract.MCPSafeInlineChars {
		t.Fatalf("scrape returned %d chars inline without allowLarge; want <= %d", len(md), extract.MCPSafeInlineChars)
	}
	if out["truncated"] != true || out["nextOffset"] == nil || strField(out["markdownArtifactId"]) == "" {
		t.Fatalf("clamped scrape must return truncated + nextOffset + markdownArtifactId; got truncated=%v nextOffset=%v id=%v", out["truncated"], out["nextOffset"], out["markdownArtifactId"])
	}
}

func TestMCPFetchURLCapsInlineBodyUnlessAllowLarge(t *testing.T) {
	rte := newRouteTestEnv(t, nil)
	store, err := hubstore.NewStore(t.TempDir(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	rte.handler.deps.StoreText = (&Server{store: store}).storeText
	body := strings.Repeat("x", 120000)
	rte.mockHandler = func(rq crawl.Request, _ crawl.Options) crawl.Result {
		return crawl.Result{URL: rq.URL, Status: 200, Outcome: classify.OutcomeOK, ContentType: "text/plain", Body: body,
			Artifact: &crawl.ArtifactRef{BlobSHA256: strings.Repeat("a", 64), ContentBytes: len(body)}}
	}
	for _, tool := range []string{"fetch_url", "fetch_batch"} {
		args := map[string]any{"url": "https://example.com/big.txt"}
		large := len(body)
		if tool == "fetch_batch" {
			args = map[string]any{"urls": []any{"https://example.com/big.txt"}, "includeBody": true, "previewBytes": 1e6}
			large = 64 << 10
		}
		out := decodeMCPToolText(t, callToolAs(t, rte.handler, fullScopeMCPPrincipal(), tool, args))
		results, _ := out["results"].([]any)
		if len(results) != 1 {
			t.Fatalf("%s: expected 1 result, got %+v", tool, out)
		}
		r0 := results[0].(map[string]any)
		if got := len(strField(r0["body"])); got > extract.MCPSafeInlineChars {
			t.Fatalf("%s: inline body %d chars; want <= %d", tool, got, extract.MCPSafeInlineChars)
		}
		if id, _ := r0["artifactId"].(string); r0["nextOffset"] == nil || !strings.HasPrefix(id, "set:") {
			t.Fatalf("%s: capped body must carry nextOffset + artifactId; got %+v", tool, r0)
		}

		largeArgs := map[string]any{"allowLarge": true}
		for k, v := range args {
			largeArgs[k] = v
		}
		outL := decodeMCPToolText(t, callToolAs(t, rte.handler, fullScopeMCPPrincipal(), tool, largeArgs))
		rL := outL["results"].([]any)[0].(map[string]any)
		if got := len(strField(rL["body"])); got != large {
			t.Fatalf("%s allowLarge: expected %d chars of the body, got %d", tool, large, got)
		}
	}
}

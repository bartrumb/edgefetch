package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/agentloop"
)

func getSearch(t *testing.T, base, token, artID string, params map[string]string) (int, map[string]any) {
	t.Helper()
	q := url.Values{}
	for k, v := range params {
		q.Set(k, v)
	}
	req, _ := http.NewRequest(http.MethodGet, base+"/v1/artifacts/"+artID+"/search?"+q.Encode(), nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var out map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, out
}

// Every match's textOffset/length must read back, through read_artifact's own route, as exactly the text returned.
func TestSearchArtifactOverHTTPMatchesReadArtifact(t *testing.T) {
	const ownerTok, mcpTok = "owner_caller_secret_0123456789abcdef", "mcp_shared_secret_0123456789abcdef"
	srv := NewServer(Config{CallerToken: ownerTok, McpToken: mcpTok, DataDir: t.TempDir()})
	defer func() { _ = srv.Close() }()
	doc := "# Guide\n\n" + strings.Repeat("Intro 😀 日本語 prose.\n\n", 900) +
		"```go\nx := \"<b>needle one</b>\"\n```\n\nProse needle two <script>evil()</script> end.\n"
	artID, _, _, err := srv.store.PersistMarkdownArtifact("owner", "", "", doc, false)
	if err != nil {
		t.Fatal(err)
	}
	privID, _, _, err := srv.store.PersistMarkdownArtifact("gh:9999", "", "", "TOP SECRET needle", true)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	defer ts.Close()

	for _, ctxChars := range []string{"0", "12", "200"} {
		st, out := getSearch(t, ts.URL, ownerTok, "md:"+artID, map[string]string{"text": "NEEDLE", "context": ctxChars})
		matches, _ := out["matches"].([]any)
		if st != 200 || out["ok"] != true || len(matches) != 2 || out["totalMatches"] != 2.0 || out["totalMatchesComplete"] != true || out["nextCursor"] != nil {
			t.Fatalf("search: %d %+v", st, out)
		}
		art, _, _ := srv.store.OpenArtifactText("owner", true, artID)
		for _, raw := range matches {
			m := raw.(map[string]any)
			off := int(m["offset"].(float64))
			if !strings.HasPrefix(art.Text[off:], "needle") || int(m["line"].(float64)) != 1+strings.Count(art.Text[:off], "\n") {
				t.Fatalf("offset/line wrong: %+v", m)
			}
			if strings.Contains(m["text"].(string), "<script>") {
				t.Fatalf("unsanitized text: %q", m["text"])
			}
			from := int(m["textOffset"].(float64))
			same := false
			for n := 1; n <= 600 && !same; n++ {
				pg, _, _ := srv.store.ReadArtifactPage("owner", true, artID, from, n)
				same = pg["content"] == m["text"]
			}
			if !same {
				t.Fatalf("text is not a read_artifact slice at %d: %q", from, m["text"])
			}
		}
	}

	// Another tenant's private artifact answers exactly like one that does not exist.
	stPriv, outPriv := getSearch(t, ts.URL, mcpTok, privID, map[string]string{"text": "needle"})
	stNone, outNone := getSearch(t, ts.URL, mcpTok, strings.Repeat("0", 64), map[string]string{"text": "needle"})
	if stPriv != 404 || stNone != 404 || outPriv["error"] != outNone["error"] || outPriv["message"] != outNone["message"] {
		t.Fatalf("isolation: %d %+v / %d %+v", stPriv, outPriv, stNone, outNone)
	}
	if st, out := getSearch(t, ts.URL, ownerTok, artID, map[string]string{"pattern": "(x"}); st != 400 || out["error"] != "invalid_pattern" {
		t.Fatalf("bad pattern: %d %+v", st, out)
	}
	if st, out := getSearch(t, ts.URL, ownerTok, artID, map[string]string{"text": "absent"}); st != 200 || len(out["matches"].([]any)) != 0 {
		t.Fatalf("no match: %d %+v", st, out)
	}
	if st, _ := getSearch(t, ts.URL, "wrong-token", artID, map[string]string{"text": "needle"}); st != 401 {
		t.Fatalf("unauthenticated: %d", st)
	}
}

func TestSearchArtifactMCPAndAgentTools(t *testing.T) {
	rte := newRouteTestEnv(t, nil)
	owner := fullScopeMCPPrincipal()
	ctx := WithPrincipal(context.Background(), owner)
	rows := make([]string, 3000)
	for i := range rows {
		rows[i] = `{"id":"r` + strings.Repeat("x", i%5) + `","status":"` + []string{"open", "closed"}[i%2] + `","note":"<` + strings.Repeat("n", 300) + `>"}`
	}
	artID := rte.handler.persistArtifact(ctx, strings.Join(rows, "\n"), "owner", "public")

	res := rte.handler.executeMCPToolCall(ctx, http.Header{}, "search_artifact", map[string]any{"artifactId": artID, "filter": "status=open", "limit": 100}, owner)
	text := res["content"].([]map[string]any)[0]["text"].(string)
	out := decodeMCPToolText(t, res)
	if res["isError"] == true || len(text) > 40_000 || out["totalMatches"] != 1500.0 || out["nextCursor"] == nil {
		t.Fatalf("isError %v, %d chars, total %v", res["isError"], len(text), out["totalMatches"])
	}
	bad := rte.handler.executeMCPToolCall(ctx, http.Header{}, "search_artifact", map[string]any{"artifactId": artID}, owner)
	if bad["isError"] != true || decodeMCPToolText(t, bad)["status"] != 400.0 {
		t.Fatalf("missing query: %+v", bad)
	}
	noScope := AuthPrincipal{Authenticated: true, Kind: "oauth", UserID: "u", Scopes: []string{"mcp:call"}}
	if r := rte.handler.executeMCPToolCall(ctx, http.Header{}, "search_artifact", map[string]any{"artifactId": artID, "text": "a"}, noScope); r["isError"] != true {
		t.Fatal("crawl:read must be required")
	}

	call := agentloop.ResearchCall{Op: "search_artifact", Payload: map[string]any{"artifactId": artID, "filter": "status=open", "limit": 100}}
	ag := rte.handler.agentCall(ctx, call, nil, owner)
	matches, _ := ag.Body["matches"].([]any)
	if b, _ := json.Marshal(ag.Body); ag.Status != http.StatusOK || len(b) > agentloop.DefaultToolResultMaxChars || ag.Body["nextCursor"] == nil || len(matches) == 0 {
		t.Fatalf("agent tool: status %d, %d bytes, %d matches", ag.Status, len(b), len(matches))
	}
	call.Payload["artifactId"] = strings.Repeat("0", 64)
	if r := rte.handler.agentCall(ctx, call, nil, owner); r.Status != http.StatusNotFound || r.Body["error"] != "artifact_not_found" {
		t.Fatalf("unknown artifact: %+v", r)
	}
}

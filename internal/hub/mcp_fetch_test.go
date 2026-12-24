package hub

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func callMCPTool(t *testing.T, hubURL, name string, args map[string]any) map[string]any {
	t.Helper()
	call, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": name, "arguments": args}})
	_, reply := getJSON(t, http.MethodPost, hubURL+"/mcp", strings.NewReader(string(call)))
	result, _ := reply["result"].(map[string]any)
	content, _ := result["content"].([]any)
	if len(content) == 0 {
		t.Fatalf("%s: %.400v", name, reply)
	}
	text, _ := content[0].(map[string]any)["text"].(string)
	var out map[string]any
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatalf("%s: %v in %.400s", name, err, text)
	}
	return out
}

// What fetch_batch leaves out and fetch_url cuts can be read with the artifact ID in the reply.
func TestTextLeftOutOfAReplyCanBeRead(t *testing.T) {
	page := "<!doctype html><title>Größe</title><script>var a = 1</script><p>short page</p>"
	long := `{"rows":"` + strings.Repeat("0123456789", 6000) + `"}`
	origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/page":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = io.WriteString(w, page)
		case "/long.json":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, long)
		default:
			http.NotFound(w, r)
		}
	}))
	defer origin.Close()
	for _, via := range []string{"agent", "auto"} {
		t.Run(via, func(t *testing.T) {
			hubURL := hubWithOrigin(t, origin, via)
			result := func(out map[string]any, i int) map[string]any {
				results, _ := out["results"].([]any)
				if len(results) <= i {
					t.Fatalf("results: %.400v", out)
				}
				return results[i].(map[string]any)
			}
			read := func(res map[string]any) string {
				var text strings.Builder
				for next := any(0); next != nil; {
					pg := callMCPTool(t, hubURL, "read_artifact", map[string]any{"artifactId": res["artifactId"], "offset": next})
					if _, hasContent := pg["content"]; hasContent {
						t.Fatalf("MCP read_artifact must not emit top-level content key: %.300v", pg)
					}
					part, _ := pg["text"].(string)
					if part == "" {
						t.Fatalf("read_artifact at %v: %.300v", next, pg)
					}
					text.WriteString(part)
					next = pg["nextOffset"]
				}
				return text.String()
			}

			batch := callMCPTool(t, hubURL, "fetch_batch", map[string]any{"urls": []string{"https://data.example.com/page", "https://data.example.com/long.json", "https://data.example.com/gone"}, "pauseMs": 1})
			for i, want := range []string{page, long} {
				res := result(batch, i)
				if res["body"] != nil || res["hasMore"] != true || res["nextOffset"] != 0.0 {
					t.Fatalf("result %d: %.400v", i, res)
				}
				if got := read(res); got != want {
					t.Errorf("artifact of result %d: %.200q", i, got)
				}
			}
			if res := result(batch, 2); res["artifactId"] != nil {
				t.Errorf("a missing page has an artifact: %.300v", res)
			}

			res := result(callMCPTool(t, hubURL, "fetch_url", map[string]any{"url": "https://data.example.com/long.json"}), 0)
			if body, _ := res["body"].(string); body != long[:40_000] || res["nextOffset"] != 40_000.0 || read(res) != long {
				t.Errorf("cut body: %.300v", res)
			}
		})
	}
}

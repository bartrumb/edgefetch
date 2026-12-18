package hub

import (
	"encoding/base64"
	"net/http"
	"strings"
	"testing"
)

// A page that is larger than what is read says so. Its bytes are returned whole or not at all.
func TestLargePages(t *testing.T) {
	const u, lastLine = "https://docs.example.com/large", "The last line."
	repeat := func(s string, size int) string { return strings.Repeat(s, size/len(s)) }
	html := func(size int) string {
		return "<html><body><main><h1>Large</h1>" + repeat("<p>A row of text.</p>", size) + "<p>" + lastLine + "</p></main></body></html>"
	}
	for name, tc := range map[string]struct {
		contentType, body string
		format            string
		status            int
		cut, warned       bool
	}{
		"page read whole":       {"text/html", html(1 << 20), "markdown", 200, false, false},
		"page cut":              {"text/html", html(5 << 20), "markdown", 200, true, true},
		"XML cut":               {"application/xml", "<root>" + repeat("<row>A row of text.</row>", 5<<20) + "<row>" + lastLine + "</row></root>", "markdown", 200, true, true},
		"Markdown read whole":   {"text/markdown", "# Large\n\n" + repeat("A row of text.\n", 5<<20) + lastLine, "markdown", 200, false, false},
		"page over the limit":   {"text/html", html(9 << 20), "markdown", 413, false, false},
		"bytes of a large page": {"text/html", html(12 << 20), "rawBase64", 200, true, true},
		"bytes of a file":       {"application/zip", "PK\x03\x04" + repeat("\xff\xfe", 12<<20), "rawBase64", 200, false, false},
		"too many bytes":        {"application/zip", "PK\x03\x04" + repeat("\xff\xfe", 15<<20), "rawBase64", 200, false, true},
		"file over the limit":   {"application/zip", "PK\x03\x04" + repeat("\xff\xfe", 17<<20), "rawBase64", 413, false, false},
	} {
		t.Run(name, func(t *testing.T) {
			out, status := scrapeInternet(t, internet{"docs.example.com/large": page(tc.contentType, tc.body)}, ScrapeRequest{URL: u, Formats: []any{tc.format}})
			if warned := len(stringSliceField(out["warnings"])) > 0; status != tc.status || (out["sourceTruncated"] == true) != tc.cut || warned != tc.warned {
				t.Fatalf("status %d, sourceTruncated %v, warnings %v, problem %v", status, out["sourceTruncated"], out["warnings"], out["problem"])
			}
			if status != http.StatusOK {
				return
			}
			if tc.format == "markdown" {
				if strings.Contains(strField(out["markdown"]), lastLine) == tc.cut {
					t.Errorf("%d characters, the last line is wrong", len(strField(out["markdown"])))
				}
				return
			}
			raw, err := base64.StdEncoding.DecodeString(strField(out["rawBase64"]))
			if whole := string(raw) == tc.body; err != nil || whole == (tc.warned && !tc.cut) || !whole && len(raw) > 0 {
				t.Errorf("%d of %d bytes, %v", len(raw), len(tc.body), err)
			}
		})
	}
}

func TestExtractSaysThatAPageWasCut(t *testing.T) {
	large := page("text/html", "<html><body><main><h1>Large</h1>"+strings.Repeat("<p>A row about blue widgets.</p>", 100_000)+"</main></body></html>")
	h := internetHandler(t, internet{"docs.example.com/large": large})
	out, _, status := h.ExecuteExtract(t.Context(), map[string]any{"urls": []any{"https://docs.example.com/large"}, "query": "widgets"}, http.Header{}, "owner")
	results, _ := out["results"].([]map[string]any)
	if status != http.StatusOK || len(results) != 1 || results[0]["sourceTruncated"] != true || len(stringSliceField(results[0]["warnings"])) != 1 {
		t.Fatalf("%d: %v", status, out)
	}
}

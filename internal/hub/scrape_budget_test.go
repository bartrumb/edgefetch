package hub

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// An answer is never larger than the caller asked for, and says what was left out.
func TestLongAnswersAreCutToMaxChars(t *testing.T) {
	var list, feed strings.Builder
	for i := range 60 {
		fmt.Fprintf(&list, `<li class="part"><h3><a href="/parts/%d">Part %d</a></h3><p>%s</p></li>`, i, i, strings.Repeat("Moves forty litres an hour. ", 4))
		fmt.Fprintf(&feed, `{"id":%d,"name":"Part %d","note":"%s"},`, i, i, strings.Repeat("n", 500))
	}
	sites := internet{
		"docs.example.com/parts":      page("text/html", `<html><head><title>Parts</title></head><body><main><h1>Parts</h1><ul>`+list.String()+"</ul></main></body></html>"),
		"docs.example.com/parts.json": page("application/json", "["+strings.TrimSuffix(feed.String(), ",")+"]"),
	}
	read := func(path string, maxChars int) map[string]any {
		out, _ := scrapeInternet(t, sites, ScrapeRequest{URL: "https://docs.example.com" + path, Formats: []any{"markdown", "records"}, MaxChars: maxChars})
		return out
	}

	full := read("/parts.json", 0)
	chunks := len(jsonList(full["chunks"]))
	if chunks < 3 || full["chunksTruncated"] != nil || full["truncated"] == true {
		t.Fatalf("%d chunks without maxChars, cut %v", chunks, full["chunksTruncated"])
	}
	out := read("/parts.json", 4000)
	kept := len(jsonList(out["chunks"]))
	if md := strField(out["markdown"]); len(md) == 0 || len(md) > 4000 || out["truncated"] != true {
		t.Errorf("%d characters of Markdown, truncated %v", len(md), out["truncated"])
	}
	if kept == 0 || kept >= chunks || out["chunksTruncated"] != true || out["chunksReturned"] != kept || out["chunksTotal"] != chunks || !strings.Contains(strField(out["chunksHint"]), "maxChars 4000") {
		t.Errorf("%d of %d chunks: %v", kept, chunks, out["chunksHint"])
	}

	// The records get up to half of the room, and the Markdown gets the rest.
	if n := len(jsonList(read("/parts", 0)["records"])); n != 60 {
		t.Fatalf("%d records without maxChars", n)
	}
	out = read("/parts", 3000)
	if n := len(jsonList(out["records"])); n < 3 || n >= 60 || out["total"] != 60 || out["returned"] != n || out["truncated"] != true {
		t.Errorf("%d records, total %v, returned %v", n, out["total"], out["returned"])
	}
	if size := len(strField(out["markdown"])) + len(toJSONText(t, out["records"])); size > 3000 {
		t.Errorf("%d characters of Markdown and records", size)
	}
}

// The software of a site shows in its headers, whatever their case. Headers that could hold a secret are not passed on.
func TestSiteSoftwareIsReadFromHeaders(t *testing.T) {
	for want, header := range map[string][2]string{
		"shopify":   {"X-ShopId", "123"},
		"drupal":    {"X-Generator", "Drupal 11 (https://www.drupal.org)"},
		"wordpress": {"Link", `<https://blog.example.com/wp-json/>; rel="https://api.w.org/"`},
		"nextjs":    {"X-Powered-By", "Next.js"},
	} {
		out, _ := scrapeInternet(t, internet{"blog.example.com/a": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set(header[0], header[1])
			w.Header().Set("X-Internal-Token", "do-not-pass-on")
			page("text/html", "<html><body><main><h1>Post</h1><p>A post about pumps and valves for the garden.</p></main></body></html>")(w, r)
		}}, ScrapeRequest{URL: "https://blog.example.com/a"})
		if text := toJSONText(t, out); !strings.Contains(text, `"`+want+`"`) || strings.Contains(text, "do-not-pass-on") {
			t.Errorf("%s: %s", want, text)
		}
	}
}

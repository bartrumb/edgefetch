package hub

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
)

func testMapCheck() mapTargetCheck { return newMapTargetCheck(crawl.PublicHTTPS) }

func gzipBase64(t *testing.T, s string) string {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write([]byte(s)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}

func TestParseSitemapXMLUrlsetAndIndex(t *testing.T) {
	urlset := `<?xml version="1.0"?><urlset>` +
		`<url><loc> https://a.example.com/x?p=1&amp;q=2 </loc></url>` +
		`<url><LOC><![CDATA[https://a.example.com/y#frag]]></LOC></url>` +
		`<url><loc>https://a.example.com/x?p=1&amp;q=2</loc></url>` +
		`<url><loc/></url>` +
		`<url><loc>http://a.example.com/insecure</loc></url>` +
		`<url><loc>https://127.0.0.1/private</loc></url>` +
		`<url><location>https://a.example.com/not-a-loc</location></url>` +
		`</urlset>`
	isIndex, locs := parseSitemapXML(urlset, testMapCheck())
	if isIndex {
		t.Fatal("urlset reported as index")
	}
	want := []string{"https://a.example.com/x?p=1&q=2", "https://a.example.com/y"}
	if !reflect.DeepEqual(locs, want) {
		t.Fatalf("locs = %q, want %q", locs, want)
	}

	index := `<sitemapindex xmlns="http://www.sitemaps.org/schemas/sitemap/0.9"><sitemap><loc>https://a.example.com/s-1.xml</loc></sitemap><sitemap><loc>https://a.example.com/s-2.xml.gz</loc></sitemap></sitemapindex>`
	isIndex, locs = parseSitemapXML(index, testMapCheck())
	if !isIndex || !reflect.DeepEqual(locs, []string{"https://a.example.com/s-1.xml", "https://a.example.com/s-2.xml.gz"}) {
		t.Fatalf("index = %v locs = %q", isIndex, locs)
	}
}

func TestDecodeXMLOrGzipBody(t *testing.T) {
	xml := `<urlset><url><loc>https://a.example.com/z</loc></url></urlset>`
	if got := decodeXMLOrGzipBody(gzipBase64(t, xml), "base64", "https://a.example.com/s.xml.gz"); got != xml {
		t.Fatalf("gzip body = %q", got)
	}
	plain := base64.StdEncoding.EncodeToString([]byte(xml))
	if got := decodeXMLOrGzipBody(plain, "base64", "https://a.example.com/s.xml"); got != xml {
		t.Fatalf("base64 body = %q", got)
	}
	// A plain XML body at a `.gz` URL is not base64: it comes back unchanged.
	if got := decodeXMLOrGzipBody(xml, "", "https://a.example.com/s.xml.gz"); got != xml {
		t.Fatalf("plain body at .gz = %q", got)
	}
	if got := decodeXMLOrGzipBody(xml, "", "https://a.example.com/s.xml"); got != xml {
		t.Fatalf("plain body = %q", got)
	}
}

func TestExtractRobotsSitemaps(t *testing.T) {
	robots := "User-agent: *\r\nDisallow: /private\r\nSITEMAP: /sitemap_index.xml # main\nsitemap:https://a.example.com/news.xml\n# Sitemap: https://a.example.com/commented.xml\nSitemap: http://a.example.com/insecure.xml\nSitemap: https://a.example.com/news.xml\n"
	got := extractRobotsSitemaps(robots, "https://a.example.com", testMapCheck())
	want := []string{"https://a.example.com/sitemap_index.xml", "https://a.example.com/news.xml"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("sitemaps = %q, want %q", got, want)
	}
	var many strings.Builder
	for i := 0; i < 15; i++ {
		many.WriteString("Sitemap: https://a.example.com/s" + strings.Repeat("x", i) + ".xml\n")
	}
	if n := len(extractRobotsSitemaps(many.String(), "https://a.example.com", testMapCheck())); n != 10 {
		t.Fatalf("expected at most 10 sitemaps, got %d", n)
	}
}

func TestValidateCrawlPathPatternsAndPathAllowed(t *testing.T) {
	for _, tc := range []struct {
		raw  any
		msg  string
		want []string
	}{
		{nil, "", []string{}},
		{[]any{"/docs", " ^/blog/.*$ ", "(?i)/API/"}, "", []string{"/docs", "^/blog/.*$", "(?i)/API/"}},
		{"/docs", "includePaths must be an array of pattern strings", nil},
		{[]any{"/ok", 3}, "includePaths[1] must be a non-empty pattern string up to 160 characters", nil},
		{[]any{"  "}, "includePaths[0] must be a non-empty pattern string up to 160 characters", nil},
		{[]any{"/" + strings.Repeat("a", 160)}, "includePaths[0] must be a non-empty pattern string up to 160 characters", nil},
		{[]any{"(unclosed"}, "includePaths[0] is an invalid or unsafe regular expression: (unclosed", nil},
		{[]any{`(a)\1`}, `includePaths[0] is an invalid or unsafe regular expression: (a)\1`, nil},
		{[]any{"/x(?=y)"}, "includePaths[0] is an invalid or unsafe regular expression: /x(?=y)", nil},
	} {
		got, msg, ok := validateCrawlPathPatterns(tc.raw, "includePaths")
		if msg != tc.msg || ok != (tc.msg == "") || (ok && !reflect.DeepEqual(got, tc.want)) {
			t.Errorf("validate(%v) = %q, %q, %v", tc.raw, got, msg, ok)
		}
	}
	tooMany := make([]any, 21)
	for i := range tooMany {
		tooMany[i] = "/a"
	}
	if _, msg, ok := validateCrawlPathPatterns(tooMany, "excludePaths"); ok || msg != "excludePaths exceeds maximum of 20 patterns" {
		t.Fatalf("21 patterns: %q %v", msg, ok)
	}

	u, _ := url.Parse("https://a.example.com/docs/api/intro?x=1")
	for _, tc := range []struct {
		inc, exc []string
		full     bool
		want     bool
	}{
		{nil, nil, false, true},
		{[]string{"/docs"}, nil, false, true},
		{[]string{"/blog"}, nil, false, false},
		{[]string{"^/docs/[a-z]+/intro$"}, nil, false, true},
		{[]string{"(?i)/API/"}, nil, false, true},
		{[]string{"/docs"}, []string{"/docs/api"}, false, false},
		{nil, []string{`x=1$`}, true, false},
		{nil, []string{`x=1$`}, false, true},
		{[]string{"^https://a\\.example\\.com/docs"}, nil, true, true},
	} {
		if got := pathAllowed(u, tc.inc, tc.exc, tc.full); got != tc.want {
			t.Errorf("pathAllowed(inc=%q exc=%q full=%v) = %v, want %v", tc.inc, tc.exc, tc.full, got, tc.want)
		}
	}
}

func TestMatchesHostScope(t *testing.T) {
	for _, tc := range []struct {
		cand, root string
		sub, want  bool
	}{
		{"example.com", "example.com", false, true},
		{"www.example.com", "example.com", false, true},
		{"example.com", "www.example.com", false, true},
		{"EXAMPLE.com.", "example.com", false, true},
		{"docs.example.com", "example.com", false, false},
		{"docs.example.com", "example.com", true, true},
		{"docs.example.com", "www.example.com", true, true},
		{"badexample.com", "example.com", true, false},
		{"example.com.evil.net", "example.com", true, false},
	} {
		if got := matchesHostScope(tc.cand, tc.root, tc.sub); got != tc.want {
			t.Errorf("matchesHostScope(%q, %q, %v) = %v", tc.cand, tc.root, tc.sub, got)
		}
	}
	if !matchesSingleScopedHost("a.example.com", "example.com", true, false) || matchesSingleScopedHost("a.example.com", "example.com", true, true) {
		t.Fatal("exactOnly must disable subdomain and www matching")
	}
	if !isSharedMultiTenantHost("user.github.com") || !isSharedMultiTenantHost("GitHub.com.") || isSharedMultiTenantHost("notgithub.com") {
		t.Fatal("shared multi-tenant host detection")
	}
}

func TestStripTrackingParams(t *testing.T) {
	for in, want := range map[string]string{
		"https://a.example.com/p?id=1&utm_source=x&UTM_Medium=y":  "https://a.example.com/p?id=1",
		"https://a.example.com/p?gclid=1&fbclid=2&spm=3":          "https://a.example.com/p",
		"https://a.example.com/p?q=a%20b&ref_src=t":               "https://a.example.com/p?q=a+b",
		"https://a.example.com/p?q=a%20b&keep=1":                  "https://a.example.com/p?q=a%20b&keep=1",
		"https://a.example.com/p?_hsenc=x&mc_cid=y&mc_eid=z&x=~*": "https://a.example.com/p?x=%7E*",
	} {
		u, _ := jsParseURL(in, "")
		stripTrackingParams(u)
		if got := u.String(); got != want {
			t.Errorf("strip(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestJSParseURLNormalizes(t *testing.T) {
	for _, tc := range []struct{ raw, base, want string }{
		{"https://A.Example.COM", "", "https://a.example.com/"},
		{"https://a.example.com:443/x#h", "", "https://a.example.com/x#h"},
		{"../b", "https://a.example.com/x/y/z", "https://a.example.com/x/b"},
		{"//b.example.com/p", "https://a.example.com/", "https://b.example.com/p"},
		{" /p\n", "https://a.example.com", "https://a.example.com/p"},
	} {
		u, ok := jsParseURL(tc.raw, tc.base)
		if !ok || u.String() != tc.want {
			t.Errorf("jsParseURL(%q, %q) = %v %v, want %q", tc.raw, tc.base, u, ok, tc.want)
		}
	}
	if _, ok := jsParseURL("not a url", ""); ok {
		t.Fatal("relative URL without base must not parse")
	}
}

func TestMapSearchTokensAndScores(t *testing.T) {
	toks := tokenizeMapSegment("/billing/manage/invoices/ voiceAgent")
	if m, _ := matchesWholeMapToken(toks, "voice"); !m {
		t.Fatalf("camelCase split should expose voice: %q", toks)
	}
	if m, _ := matchesWholeMapToken(tokenizeMapSegment("/billing/manage/invoices/"), "voice"); m {
		t.Fatal("voice must not match inside invoices")
	}
	if m, exact := matchesWholeMapToken([]string{"voices"}, "voice"); !m || exact {
		t.Fatal("plural suffix should match, not exactly")
	}
	if m, _ := matchesWholeMapToken([]string{"apis"}, "api"); m {
		t.Fatal("terms shorter than 4 only match exactly")
	}
	if got := tokenizeMapSegment("%E2%9C%93-Caf%C3%A9 %ZZ"); !reflect.DeepEqual(got, []string{"e2", "9c", "93", "caf", "c3", "a9", "zz", "9", "c"}) {
		// a malformed escape keeps the raw text, like decodeURIComponent throwing
		t.Fatalf("tokens = %q", got)
	}
	if scoreMapURLQuality("https://a.example.com/login", "", "") != -30 ||
		scoreMapURLQuality("https://github.com/o/r/stargazers", "", "") != -15 ||
		scoreMapURLQuality("https://a.example.com/docs/x", "", "") != 10 ||
		scoreMapURLQuality("https://a.example.com/de/docs/x", "", "") != -8 ||
		scoreMapURLQuality("https://a.example.com/de/docs/x", "", "de") != 10 ||
		scoreMapURLQuality("https://a.example.com/de/docs/x", "de", "") != 10 ||
		scoreMapURLQuality("https://github.com/o/r/blob/main/.github", "", "") != -10 {
		t.Fatal("scoreMapURLQuality table")
	}
	if extractSitemapSeq("https://a.example.com/sitemap-12.xml") != 12 || extractSitemapSeq("https://a.example.com/post_3.xml.gz") != 3 || extractSitemapSeq("https://a.example.com/pages.xml") != -1 {
		t.Fatal("extractSitemapSeq")
	}
	if scoreChildSitemap("https://a.example.com/docs-sitemap.xml", []string{"docs"}, []string{"api"}) != 10 ||
		scoreChildSitemap("https://a.example.com/api-docs.xml", []string{"docs"}, []string{"api"}) != 16 ||
		scoreChildSitemap("https://a.example.com/tag-sitemap.xml", nil, nil) != -8 {
		t.Fatal("scoreChildSitemap")
	}
}

func TestExpiringCacheEvictsAndExpires(t *testing.T) {
	c := newExpiringCache[int](mapProbeMissTTL, 2, false)
	now := time.Now()
	c.set("a", 1, now)
	c.set("b", 2, now)
	c.set("c", 3, now)
	if _, ok := c.get("a", now); ok {
		t.Fatal("oldest entry should be evicted")
	}
	if v, ok := c.get("c", now); !ok || v != 3 {
		t.Fatal("newest entry missing")
	}
	if _, ok := c.get("c", now.Add(mapProbeMissTTL)); ok {
		t.Fatal("entry should expire after its TTL")
	}
}

// mapTestSite is a fake origin answered by the test dispatcher: a body per URL, a 404 otherwise.
type mapTestSite map[string]crawl.Result

func (s mapTestSite) handler(t *testing.T, calls *[][]crawl.Request) *RouteHandler {
	t.Helper()
	var mu sync.Mutex
	return NewRouteHandler(RouteDeps{
		AllowURL: crawl.PublicHTTPS,
		DispatchFetch: func(_ context.Context, call crawl.FetchCall, _, _ string, _ http.Header) (crawl.FetchReply, string, int, error) {
			mu.Lock()
			defer mu.Unlock()
			*calls = append(*calls, call.Requests)
			var rep crawl.FetchReply
			for _, rq := range call.Requests {
				res, ok := s[rq.URL]
				if !ok {
					res = crawl.Result{Status: 404, Outcome: classify.OutcomeSkip}
				} else if res.Status == 0 {
					res.Status, res.Outcome = 200, classify.OutcomeOK
				}
				res.ID, res.URL = rq.ID, rq.URL
				rep.Results = append(rep.Results, res)
			}
			return rep, "agent:test", 200, nil
		},
	})
}

func mapJSON(t *testing.T, v any) map[string]any {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestExecuteMapDiscoversMergesAndOrders(t *testing.T) {
	mapProbeMisses.reset()
	const o = "https://maptest.example.com"
	gzChildXML := `<urlset><url><loc>` + o + `/guide/</loc></url></urlset>`
	site := mapTestSite{
		o + "/": {Body: `<!doctype html><html><head><title>Home</title></head><body><nav>` +
			`<a href="/guide">Getting Started Guide</a> <a href="/blog/post?utm_source=x&amp;id=1">Blog post</a> ` +
			`<a href="/voice-agents">Voice agents</a> <a href="/billing/invoices">Invoices</a> <a href="https://other.example.net/x">Elsewhere</a>` +
			`</nav><main><p>Hi</p></main></body></html>`},
		o + "/llms.txt":             {Body: "# Docs\n\n## Guides\n\n- [Voice Agents](" + o + "/voice-agents.md): Build voice bots\n- [The Guide](" + o + "/guide): Start here\n"},
		o + "/robots.txt":           {Body: "User-agent: *\nSitemap: " + o + "/sitemap-pages.xml.gz\n"},
		o + "/sitemap-index.xml":    {Body: `<sitemapindex><sitemap><loc>` + o + `/sitemap-2.xml</loc></sitemap></sitemapindex>`},
		o + "/sitemap-2.xml":        {Body: `<urlset><url><loc>` + o + `/api/ref</loc></url></urlset>`},
		o + "/sitemap-pages.xml.gz": {Body: gzipBase64(t, gzChildXML), BodyEncoding: "base64"},
	}
	var calls [][]crawl.Request
	h := site.handler(t, &calls)
	out, via, st := h.ExecuteMap(context.Background(), map[string]any{"url": o}, nil)
	if st != http.StatusOK || via != "agent:test" {
		t.Fatalf("status %d via %q: %v", st, via, out)
	}
	got := mapJSON(t, out)
	wantLinks := []any{o + "/api/ref", o + "/guide", o + "/", o + "/billing/invoices", o + "/blog/post?id=1", o + "/voice-agents"}
	if !reflect.DeepEqual(got["links"], wantLinks) {
		t.Fatalf("links = %v\nwant    %v", got["links"], wantLinks)
	}
	wantEntries := []any{
		map[string]any{"url": o + "/api/ref", "source": "sitemap"},
		map[string]any{"url": o + "/guide", "title": "The Guide", "description": "Guides — Start here", "source": "llms.txt"},
		map[string]any{"url": o + "/", "source": "seed"},
		map[string]any{"url": o + "/billing/invoices", "title": "Invoices", "source": "homepage"},
		map[string]any{"url": o + "/blog/post?id=1", "title": "Blog post", "source": "homepage"},
		map[string]any{"url": o + "/voice-agents", "title": "Voice agents", "description": "Guides — Build voice bots", "source": "homepage"},
	}
	if !reflect.DeepEqual(got["entries"], wantEntries) {
		t.Fatalf("entries = %v\nwant      %v", got["entries"], wantEntries)
	}
	wantSources := []any{
		map[string]any{"source": "homepage", "url": o + "/", "status": 200.0, "outcome": "ok", "urlsFound": 4.0},
		map[string]any{"source": "llms.txt", "url": o + "/llms.txt", "status": 200.0, "outcome": "ok", "urlsFound": 2.0},
		map[string]any{"source": "robots.txt", "url": o + "/robots.txt", "status": 200.0, "outcome": "ok", "urlsFound": 1.0},
		map[string]any{"source": "sitemap", "url": o + "/sitemap.xml", "status": 404.0, "outcome": "skip", "urlsFound": 0.0},
		map[string]any{"source": "sitemap-index", "url": o + "/sitemap-index.xml", "status": 200.0, "outcome": "ok", "urlsFound": 1.0},
		// Numbered child sitemaps are fetched first.
		map[string]any{"source": "child-sitemap", "url": o + "/sitemap-2.xml", "status": 200.0, "outcome": "ok", "urlsFound": 1.0},
		map[string]any{"source": "child-sitemap", "url": o + "/sitemap-pages.xml.gz", "status": 200.0, "outcome": "ok", "urlsFound": 1.0},
	}
	if !reflect.DeepEqual(got["sources"], wantSources) || got["total"] != 6.0 || got["url"] != o+"/" || got["ok"] != true {
		t.Fatalf("body = %v", got)
	}
	if len(calls) != 2 || len(calls[0]) != 5 || calls[0][0].Kind != classify.KindPage || calls[0][1].ID != "llms" || calls[1][0].ID != "csm-0" {
		t.Fatalf("dispatch calls = %+v", calls)
	}

	// The 404 probe is remembered: the next run skips it and reports it as a cached miss.
	calls = nil
	out, _, _ = h.ExecuteMap(context.Background(), map[string]any{"url": o, "search": "voice", "limit": 1}, nil)
	got = mapJSON(t, out)
	if len(calls[0]) != 4 {
		t.Fatalf("expected the 404 sitemap probe to be skipped, sent %d requests", len(calls[0]))
	}
	srcs := got["sources"].([]any)
	if sm := srcs[3].(map[string]any); sm["source"] != "sitemap" || sm["cached"] != true || sm["outcome"] != "skip" || sm["status"] != 404.0 {
		t.Fatalf("cached sitemap source = %v", sm)
	}
	// search=voice: /voice-agents ranks first; /billing/invoices never matches.
	if !reflect.DeepEqual(got["links"], []any{o + "/voice-agents"}) {
		t.Fatalf("search links = %v", got["links"])
	}
}

func TestExecuteMapRequestErrors(t *testing.T) {
	var calls [][]crawl.Request
	h := mapTestSite{}.handler(t, &calls)
	for _, tc := range []struct {
		payload map[string]any
		status  int
		want    map[string]any
	}{
		{map[string]any{}, 400, map[string]any{"ok": false, "error": "invalid_url", "message": "url must be a non-empty https:// string"}},
		{map[string]any{"url": "http://maptest.example.com/"}, 400, map[string]any{"ok": false, "error": "invalid_url", "message": "only public https:// URLs on port 443 without credentials are permitted"}},
		{map[string]any{"url": "https://127.0.0.1/"}, 400, map[string]any{"ok": false, "error": "invalid_url", "message": "disallowed hostname: 127.0.0.1"}},
		{map[string]any{"url": "https://maptest.example.com/", "includePaths": "/x"}, 400, map[string]any{"ok": false, "status": 400, "error": "invalid_pattern", "message": "includePaths must be an array of pattern strings"}},
		{map[string]any{"url": "https://maptest.example.com/", "excludePaths": []any{"(x"}}, 400, map[string]any{"ok": false, "status": 400, "error": "invalid_pattern", "message": "excludePaths[0] is an invalid or unsafe regular expression: (x"}},
	} {
		out, _, st := h.ExecuteMap(context.Background(), tc.payload, nil)
		if st != tc.status || !reflect.DeepEqual(out, tc.want) {
			t.Errorf("ExecuteMap(%v) = %d %v, want %d %v", tc.payload, st, out, tc.status, tc.want)
		}
	}
	if out, _, st := h.ExecuteMap(context.Background(), map[string]any{"url": "https://maptest.example.com/", "cookies": []any{"a=b"}}, nil); st != 400 || out["error"] != "session_cookies_not_supported" {
		t.Fatalf("cookies: %d %v", st, out)
	}
	if len(calls) != 0 {
		t.Fatalf("rejected requests must not fetch: %v", calls)
	}
}

func TestExecuteMapAllSourcesNotTried(t *testing.T) {
	mapProbeMisses.reset()
	h := NewRouteHandler(RouteDeps{
		AllowURL: crawl.PublicHTTPS,
		DispatchFetch: func(_ context.Context, call crawl.FetchCall, _, _ string, _ http.Header) (crawl.FetchReply, string, int, error) {
			var rep crawl.FetchReply
			for _, rq := range call.Requests {
				rep.Results = append(rep.Results, crawl.Result{ID: rq.ID, URL: rq.URL, Outcome: classify.OutcomeNotTried})
			}
			return rep, "agent:test", 200, nil
		},
	})
	out, _, st := h.ExecuteMap(context.Background(), map[string]any{"url": "https://notried.example.com/docs", "includePaths": []any{"/docs"}}, nil)
	if st != http.StatusServiceUnavailable || out["error"] != "map_sources_not_tried" || out["retryable"] != true || out["url"] != "https://notried.example.com/docs" {
		t.Fatalf("not_tried: %d %v", st, out)
	}
	if n := len(out["sources"].([]mapSourceReport)); n != 6 { // homepage, llms.txt, subpath-llms.txt, robots, sitemap, sitemap-index
		t.Fatalf("sources = %v", out["sources"])
	}
}

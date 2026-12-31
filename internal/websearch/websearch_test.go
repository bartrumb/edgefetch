package websearch

import (
	"encoding/json"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestManifestsLoad(t *testing.T) {
	if err := LoadError(); err != nil {
		t.Fatal(err)
	}
	want := []string{"brave", "brave-images", "ceramic", "cloudflare", "searxng", "searxng-images", "serper", "serper-images", "tavily"}
	if got := IDs(); !slices.Equal(got, want) {
		t.Fatalf("providers = %v, want %v", got, want)
	}
	for _, id := range want {
		s, _ := Lookup(id)
		if s.Cost.Basis == "" || s.Capabilities.Freshness == "" {
			t.Errorf("%s: cost and capabilities are required", id)
		}
	}
}

func body(t *testing.T, r *Request) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(r.Body), &m); err != nil {
		t.Fatalf("body %q: %v", r.Body, err)
	}
	return m
}

func TestBuildSerperAddsSiteForOneDomainAndKeepsOneCredit(t *testing.T) {
	r, err := BuildRequest("serper", Input{Query: "pricing", Count: 10, TimeRange: "w", IncludeDomains: []string{"example.com"}})
	if err != nil {
		t.Fatal(err)
	}
	b := body(t, r)
	if r.URL != "https://google.serper.dev/search" || r.Method != "POST" || b["q"] != "site:example.com pricing" || b["num"] != float64(10) || b["tbs"] != "qdr:w" {
		t.Fatalf("request = %+v body = %v", r, b)
	}
	if r.SecretEnv != "SERPER_API_KEY" || r.SecretHeader != "x-api-key" || r.Headers["content-type"] != "application/json" {
		t.Fatalf("auth/headers = %+v", r)
	}
	if !strings.HasPrefix(r.Body, `{"q":`) {
		t.Fatalf("body keeps manifest order: %s", r.Body)
	}
	r, _ = BuildRequest("serper", Input{Query: "site:a.com x", IncludeDomains: []string{"b.com"}})
	if body(t, r)["q"] != "site:a.com x" {
		t.Fatalf("an inline site: wins: %s", r.Body)
	}
}

func TestBuildBraveGetWithOptionalExtraSnippetsRetry(t *testing.T) {
	r, err := BuildRequest("brave", Input{Query: "a b&c", Count: 40, TimeRange: "day", Country: "us"})
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(r.URL)
	q := u.Query()
	if r.Method != "GET" || u.Host != "api.search.brave.com" || q.Get("q") != "a b&c" || q.Get("count") != "20" || q.Get("freshness") != "pd" ||
		q.Get("country") != "US" || q.Get("extra_snippets") != "true" {
		t.Fatalf("url = %s", r.URL)
	}
	if !strings.HasPrefix(u.RawQuery, "q=") {
		t.Fatalf("params keep manifest order: %s", u.RawQuery)
	}
	ru, _ := url.Parse(r.RetryURL)
	if ru.Query().Has("extra_snippets") || !slices.Equal(r.RetryOn, []int{400, 422}) || r.MinGapMs != 1050 {
		t.Fatalf("retry = %s %v gap %d", r.RetryURL, r.RetryOn, r.MinGapMs)
	}
}

func TestBuildTavilyCeramicSearxngCloudflare(t *testing.T) {
	r, _ := BuildRequest("tavily", Input{Query: "q", Count: 30, IncludeDomains: []string{"a.com"}, ExcludeDomains: []string{"b.com"}, TimeRange: "m"})
	b := body(t, r)
	if b["max_results"] != float64(10) || b["search_depth"] != "basic" || b["time_range"] != "month" ||
		len(b["include_domains"].([]any)) != 1 || r.SecretPrefix != "Bearer " {
		t.Fatalf("tavily = %v", b)
	}
	r, _ = BuildRequest("tavily", Input{Query: "q", Count: 2})
	if _, ok := body(t, r)["include_domains"]; ok {
		t.Fatal("empty domain lists are omitted")
	}

	r, _ = BuildRequest("ceramic", Input{Query: strings.Repeat("w ", 60), Count: 10})
	if n := len(strings.Fields(body(t, r)["query"].(string))); n != 50 {
		t.Fatalf("ceramic keeps 50 words, got %d", n)
	}
	r, _ = BuildRequest("ceramic", Input{Query: "   ", Count: 10})
	if !r.Skip {
		t.Fatal("an empty query skips the provider")
	}

	if _, err := BuildRequest("searxng", Input{Query: "q"}); err == nil {
		t.Fatal("searxng needs a base URL")
	}
	r, err := BuildRequest("searxng", Input{Query: "q", TimeRange: "y", Vars: map[string]string{"baseUrl": "https://searx.example/sub/"}})
	if err != nil || !strings.HasPrefix(r.URL, "https://searx.example/sub/search?q=q&format=json&time_range=year") || r.SecretEnv != "" {
		t.Fatalf("searxng = %+v %v", r, err)
	}
	if _, err := BuildRequest("searxng", Input{Query: "q", Vars: map[string]string{"baseUrl": "ftp://x"}}); err == nil {
		t.Fatal("non-http base rejected")
	}

	acct := strings.Repeat("a", 32)
	r, err = BuildRequest("cloudflare", Input{Query: "q", Count: 30, Vars: map[string]string{"accountId": acct, "engine": "EXA", "byokAlias": "bad alias!"}})
	if err != nil {
		t.Fatal(err)
	}
	b = body(t, r)
	if r.URL != "https://api.cloudflare.com/client/v4/accounts/"+acct+"/ai/websearch/" || b["provider"] != "exa" || b["limit"] != float64(10) ||
		b["byokAlias"] != nil || b["options"].(map[string]any)["gateway"].(map[string]any)["id"] != "default" || b["gatewayId"] != nil {
		t.Fatalf("cloudflare rest = %s %v", r.URL, b)
	}
	if _, err := BuildRequest("cloudflare", Input{Query: "q", Vars: map[string]string{"accountId": "nope"}}); err == nil {
		t.Fatal("REST needs a valid account id")
	}
	r, err = BuildRequest("cloudflare", Input{Query: "q", Count: 4, UseBinding: true, Vars: map[string]string{"gatewayId": "gw"}})
	if err != nil || r.Binding != "AI.websearch" || r.URL != "" || r.BindingBody["gatewayId"] != "gw" || r.BindingBody["options"] != nil || r.BindingBody["provider"] != "ceramic" {
		t.Fatalf("binding = %+v %v", r, err)
	}
}

func TestParseRepliesNormalizeHits(t *testing.T) {
	serper := `{"knowledgeGraph":{"title":"Acme","website":"https://acme.com/","description":"Maker"},
	  "organic":[{"link":"https://acme.com/docs/?utm_source=x&a=1#top","title":"<b>Docs</b> &amp; more","snippet":"Read\u200b me","date":"Mar 3, 2026"},
	             {"link":"http://insecure.com/","title":"x"},{"link":"https://acme.com/blog/","title":"","snippet":"s","date":"2 days ago"}]}`
	r := ParseReply("serper", Input{}, 200, "", []byte(serper))
	if r.Error != "" || len(r.Hits) != 3 {
		t.Fatalf("serper = %+v", r)
	}
	if h := r.Hits[1]; h.URL != "https://acme.com/docs?a=1" || h.FetchURL != "https://acme.com/docs/?a=1" || h.Title != "Docs & more" || h.Snippet != "Mar 3, 2026 — Read me" {
		t.Fatalf("organic hit = %+v", h)
	}
	if h := r.Hits[2]; h.Title != "Blog — acme.com" || h.Snippet != "s" {
		t.Fatalf("relative age dropped, title humanized: %+v", h)
	}
	if h := r.Hits[0]; h.URL != "https://acme.com/" || h.FetchURL != "" {
		t.Fatalf("knowledge graph = %+v", h)
	}

	brave := `{"web":{"results":[{"url":"https://b.com/x","title":"T","description":"one","extra_snippets":["two","one","three"],"page_age":"2025-07-01T10:00:00"}]}}`
	r = ParseReply("brave", Input{}, 200, "", []byte(brave))
	if r.Hits[0].Snippet != "2025-07-01 — one … two … three" {
		t.Fatalf("brave snippet = %q", r.Hits[0].Snippet)
	}

	searx := `{"results":[{"url":"https://1.com"},{"url":"https://2.com"},{"url":"https://3.com"}]}`
	if r = ParseReply("searxng", Input{Count: 1}, 200, "", []byte(searx)); len(r.Hits) != 2 {
		t.Fatalf("searxng keeps count*2 rows, got %d", len(r.Hits))
	}

	long := strings.Repeat("x", 3000)
	cf := `{"result":{"items":[{"url":"https://c.com/p","title":"C","description":"` + long + `"}]}}`
	if r = ParseReply("cloudflare", Input{}, 200, "", []byte(cf)); len(r.Hits) != 1 || len(r.Hits[0].Snippet) != 2000 {
		t.Fatalf("cloudflare alternate path + snippet bound: %+v", r)
	}

	if r = ParseReply("ceramic", Input{}, 429, "", []byte(`{"retry_after_seconds":7}`)); !r.RateLimited || r.RetryAfterMs != 7000 {
		t.Fatalf("ceramic 429 = %+v", r)
	}
	if r = ParseReply("brave", Input{}, 429, "9999", nil); r.RetryAfterMs != MaxRateLimitCooldownMs || r.Error != "brave_http_429" {
		t.Fatalf("brave 429 = %+v", r)
	}
	if r = ParseReply("tavily", Input{}, 502, "", nil); r.Error != "tavily_http_502" || r.RateLimited {
		t.Fatalf("502 = %+v", r)
	}
	if r = ParseReply("tavily", Input{}, 200, "", []byte("nope")); r.Error != "tavily_parse_error" {
		t.Fatalf("bad json = %+v", r)
	}
}

func TestRetryAfter(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for h, want := range map[string]int{
		"": DefaultRateLimitCooldownMs, "1": 2_000, "30": 30_000, "x": DefaultRateLimitCooldownMs,
		"Thu, 01 Jan 2026 00:01:00 GMT": 60_000, "Wed, 31 Dec 2025 00:00:00 GMT": DefaultRateLimitCooldownMs,
	} {
		if got := RetryAfterMs(h, now); got != want {
			t.Errorf("RetryAfterMs(%q) = %d, want %d", h, got, want)
		}
	}
}

func TestTextHelpers(t *testing.T) {
	if got := HumanizeURLTitle("https://x.com/docs/getting_started/index.html"); got != "Docs › Getting Started — x.com" {
		t.Fatalf("humanize = %q", got)
	}
	if got := MergeSnippets("a … b", "b … c"); got != "a … b … c" {
		t.Fatalf("merge = %q", got)
	}
	if got := CapSnippet(strings.Repeat("word ", 400)); len([]rune(got)) > SnippetMaxChars+1 || !strings.HasSuffix(got, "…") {
		t.Fatalf("cap = %d", len([]rune(got)))
	}
	if _, ok := CanonicalizeURL("https://u:p@x.com/"); ok {
		t.Fatal("credentials are refused")
	}
	if got, _ := CanonicalizeURL("https://X.COM./a/?gclid=1&b=2&utm_x=3"); got != "https://x.com/a?b=2" {
		t.Fatalf("canonical = %q", got)
	}
	for raw, want := range map[string]string{
		"https://Docs.Example.com/manuals/m620/?utm_source=google&gclid=123&rev=2#page=4": "https://docs.example.com/manuals/m620?rev=2",
		"https://Example.COM/p/?utm_source=x&id=1#frag":                                   "https://example.com/p?id=1",
		"http://insecure.com/p": "", "not-a-url": "",
	} {
		if got, _ := CanonicalizeURL(raw); got != want {
			t.Errorf("CanonicalizeURL(%q) = %q, want %q", raw, got, want)
		}
	}
	for _, tc := range [][3]string{
		{"https://Docs.Example.com/do/limits/?utm_source=x&v=2#top", "https://docs.example.com/do/limits?v=2", "https://docs.example.com/do/limits/?v=2"},
		{"https://docs.example.com/do/limits", "https://docs.example.com/do/limits", ""},
		{"https://docs.example.com/", "https://docs.example.com/", ""},
		{"not a url", "https://docs.example.com/x", ""},
	} {
		if got := FetchURL(tc[0], tc[1]); got != tc[2] {
			t.Errorf("FetchURL(%q) = %q, want %q", tc[0], got, tc[2])
		}
	}
	if spec := ExtractEdgeMap("site:velotricbike.com Discover 2 manual", nil); !slices.Equal(spec.Domains, []string{"velotricbike.com"}) ||
		!slices.Equal(spec.SiteURLs, []string{"https://velotricbike.com/"}) || len(spec.SitePrefixes) != 0 || spec.FilterTerms != "Discover 2 manual" {
		t.Errorf("edge map = %+v", spec)
	}
	if spec := ExtractEdgeMap("site:docs.example.com/en/guide rust", []string{"extra.example.com", "third.example.com"}); len(spec.Domains) != 0 {
		t.Errorf("three domains are too many to crawl: %+v", spec)
	}
}

func plan(t *testing.T, payload string, in PlanInput) Plan {
	t.Helper()
	in.Payload = json.RawMessage(payload)
	if in.Configured == nil {
		in.Configured = map[string]bool{"serper": true, "brave": true, "tavily": true}
	}
	return MakePlan(in)
}

func TestPlanModesAndPhases(t *testing.T) {
	p := plan(t, `{"query":"x"}`, PlanInput{DefaultMode: "rrf"})
	if p.Mode != "rrf" || !slices.Equal(p.Phases[0], []string{"serper", "brave"}) || !slices.Equal(p.Fallback, []string{"tavily"}) {
		t.Fatalf("direct surface = %+v", p)
	}
	p = plan(t, `{"query":"x"}`, PlanInput{})
	if p.Mode != "waterfall" || len(p.Phases) != 2 || p.Phases[0][0] != "serper" || p.Phases[1][0] != "brave" {
		t.Fatalf("internal fan-out = %+v", p.Phases)
	}
	p = plan(t, `{"query":"x","providers":["serper"]}`, PlanInput{DefaultMode: "rrf"})
	if p.Mode != "waterfall" || len(p.Phases) != 1 || len(p.Fallback) != 0 {
		t.Fatalf("explicit providers = %+v", p)
	}
	p = plan(t, `{"query":"x"}`, PlanInput{DefaultMode: "rrf", EnvDefaultMode: "waterfall"})
	if p.Mode != "waterfall" {
		t.Fatal("SEARCH_DEFAULT_MODE=waterfall wins")
	}
	p = plan(t, `{"query":"x","providers":["ceramic","serper"]}`, PlanInput{Configured: map[string]bool{"serper": true, "ceramic": true, "cloudflare": true}})
	if !slices.Equal(p.Phases[1], []string{"ceramic"}) {
		t.Fatalf("opt-in ceramic = %+v", p.Phases)
	}
	p = plan(t, `{"query":"site:x.com y","providers":["ceramic","serper"]}`, PlanInput{Configured: map[string]bool{"serper": true, "ceramic": true}})
	if len(p.Phases) != 1 {
		t.Fatalf("site: queries never go to Ceramic: %+v", p.Phases)
	}
	p = plan(t, `{"query":"x"}`, PlanInput{Configured: map[string]bool{"serper": true, "cloudflare": true}, CloudflareEngine: "exa"})
	if len(p.Phases) != 2 || p.Phases[1][0] != "cloudflare" {
		t.Fatalf("a non-Ceramic Cloudflare engine joins the chain: %+v", p.Phases)
	}
	if p = plan(t, `{"query":""}`, PlanInput{}); p.OK || p.Status != 400 {
		t.Fatalf("empty query = %+v", p)
	}
	if p = plan(t, `{"query":"x"}`, PlanInput{Configured: map[string]bool{}}); p.Status != 503 {
		t.Fatalf("nothing configured = %+v", p)
	}
}

func TestPlanInputsWikipediaAndCache(t *testing.T) {
	p := plan(t, `{"query":"x","include_domains":["Docs.Example.com","bad domain"],"exclude_domains":["spam.com"],"maxResults":7,"noCache":true}`, PlanInput{})
	if !slices.Equal(p.IncludeDomains, []string{"docs.example.com"}) || p.MaxResults != 7 || p.CacheMaxAgeMs != 0 {
		t.Fatalf("plan = %+v", p)
	}
	if in := p.Inputs["serper"]; !slices.Equal(in.IncludeDomains, []string{"docs.example.com"}) || in.Count != 14 {
		t.Fatalf("serper input = %+v", in)
	}
	if in := p.Inputs["tavily"]; !slices.Equal(in.ExcludeDomains, []string{"spam.com"}) {
		t.Fatalf("tavily input = %+v", in)
	}
	p = plan(t, `{"query":"Alan Turing","wikipedia":true,"lang":"de"}`, PlanInput{AllowLiveFetch: true})
	if !p.Wikipedia.Resolver || p.Wikipedia.Host != "de.wikipedia.org" || p.SerpQuery != "site:de.wikipedia.org Alan Turing" ||
		!slices.Equal(p.EffectiveIncludeDomains, []string{"de.wikipedia.org"}) || p.CanEdgeMap || p.Wikipedia.GuessURL != "https://de.wikipedia.org/wiki/Alan_Turing" {
		t.Fatalf("wikipedia = %+v", p)
	}
	p = plan(t, `{"query":"site:docs.python.org/3/library asyncio"}`, PlanInput{AllowLiveFetch: true})
	if !p.CanEdgeMap || p.EdgeMap.FilterTerms != "asyncio" || !slices.Equal(p.EdgeMap.SitePrefixes, []string{"https://docs.python.org/3/library"}) {
		t.Fatalf("edge map = %+v", p.EdgeMap)
	}
	p = plan(t, `{"query":"x","max_age_ms":5000,"include_answer":true}`, PlanInput{})
	if p.CacheMaxAgeMs != 5000 || !slices.Contains(p.Unhonored, "include_answer") {
		t.Fatalf("cache/unhonored = %+v", p)
	}
}

func TestFuseRanksMergesFiltersAndDemotesMirrors(t *testing.T) {
	lists := []List{
		{Provider: "serper", Items: []Item{{URL: "https://a.com/x", Title: "A", Snippet: "one"}, {URL: "https://docs.com/ja/guide", Title: "JA"}, {URL: "https://spam.com/", Title: "S"}}},
		{Provider: "brave", Items: []Item{{URL: "https://docs.com/en/guide", Title: "EN"}, {URL: "https://a.com/x", Title: "A2", Snippet: "two"}}},
	}
	pool := Fuse(FuseInput{Lists: lists, Filters: Filters{ExcludeDomains: []string{"spam.com"}}, Query: "guide", MaxResults: 2})
	if pool[0].URL != "https://a.com/x" || !slices.Equal(pool[0].Providers, []string{"serper", "brave"}) || pool[0].Content != "one … two" {
		t.Fatalf("top = %+v", pool[0])
	}
	for _, e := range pool {
		if e.URL == "https://spam.com/" || e.URL == "https://docs.com/ja/guide" {
			t.Fatalf("excluded or mirrored entry kept in the non-filler pool: %+v", pool)
		}
	}
	res := Finalize(pool, 2, nil, nil, FinalizeOptions{Diversity: true, Detail: DetailFull})
	if len(res) != 2 || res[0].Score != 0.95 {
		t.Fatalf("finalize = %+v", res)
	}
	res = Finalize(pool, 2, []int{1, 0}, []float64{0.4, 0.9}, FinalizeOptions{Diversity: true, Detail: DetailFull})
	if res[0].URL != pool[1].URL || res[0].Score != 0.9 {
		t.Fatalf("rerank order = %+v", res)
	}
	if res = Finalize(pool, 2, []int{0, 0}, []float64{1, 1}, FinalizeOptions{Diversity: true, Detail: DetailFull}); res[0].URL != pool[0].URL {
		t.Fatal("a bad rerank order keeps the fused order")
	}

	wiki := Fuse(FuseInput{Lists: []List{{Provider: "serper", Items: []Item{
		{URL: "https://en.wikipedia.org/wiki/Special:Search"}, {URL: "https://en.wikipedia.org/wiki/Alan_Turing"}, {URL: "https://b.com/"},
	}}}, WikipediaResolver: true, MaxResults: 5})
	if len(wiki) != 1 || wiki[0].CanonicalTitle == "" {
		t.Fatalf("wikipedia resolver keeps articles only: %+v", wiki)
	}
}

func TestShapeEdgeMapAndCollections(t *testing.T) {
	spec := ExtractEdgeMap("site:docs.example.com install configure deploy", nil)
	items := ShapeEdgeMapEntries([]MapEntry{
		{URL: "https://docs.example.com/install", Title: "Install and configure", Source: "llms.txt"},
		{URL: "https://docs.example.com/plans", Title: "Plans", Source: "sitemap"},
		{URL: "https://docs.example.com/", Source: "seed"},
	}, spec, true, "docs.example.com")
	if len(items) != 2 || items[0].Weight != 1 || items[1].Weight != 0.2 || !items[1].IsFiller {
		t.Fatalf("edge map items = %+v", items)
	}
	hits := ShapeCollectionHits([]CollectionHit{
		{URL: "https://k.com/a/", Heading: "H", Text: strings.Repeat("t", 400)},
		{URL: "https://k.com/a"}, {URL: "https://other.com/"},
	}, Filters{IncludeDomains: []string{"k.com"}})
	if len(hits) != 1 || hits[0].Title != "H" || len(hits[0].Snippet) != 320 {
		t.Fatalf("collection hits = %+v", hits)
	}
	if n := CountMatching([]List{{Items: []Item{{URL: "https://k.com/a"}, {URL: "https://k.com/a"}, {URL: "https://z.com/"}}}}, Filters{IncludeDomains: []string{"k.com"}}); n != 1 {
		t.Fatalf("count = %d", n)
	}
}

func TestFuseBestRankBreakdownAndDedupeKey(t *testing.T) {
	lists := []List{
		{Provider: "serper", Items: []Item{{URL: "https://www.a.com/x/"}, {URL: "https://a.com/x"}, {URL: "https://b.com/"}}},
		{Provider: "brave", Items: []Item{{URL: "https://A.com:443/y/../x?utm_source=z"}}},
	}
	pool := Fuse(FuseInput{Lists: lists, Query: "q", MaxResults: 5})
	top := pool[0]
	if len(top.Breakdown) != 2 || top.Breakdown[0].Rank != 1 || top.Breakdown[1].Provider != "brave" {
		t.Fatalf("one contribution per source at its best rank: %+v", top.Breakdown)
	}
	sum := 0.0
	for _, c := range top.Breakdown {
		sum += c.Score
	}
	if diff := sum - top.RRFScore; diff > 1e-12 || diff < -1e-12 {
		t.Fatalf("breakdown %v does not sum to %v", sum, top.RRFScore)
	}
	for raw, want := range map[string]string{
		"https://WWW.Example.com.:443/a/./b/../c/?utm_medium=x&id=%7e1": "example.com/a/c?id=~1",
		"https://example.com":        "example.com/",
		"https://example.com:8443/p": "example.com:8443/p",
	} {
		if got := DedupeKey(raw); got != want {
			t.Errorf("DedupeKey(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestFinalizeDiversityCapsSites(t *testing.T) {
	var pool []Entry
	for i, u := range []string{"https://docs.a.com/1", "https://a.com/2", "https://blog.a.com/3", "https://b.com/1", "https://a.com/4"} {
		pool = append(pool, Entry{URL: u, RRFScore: 1 - float64(i)*0.1, Providers: []string{"p"}})
	}
	sites := func(rs []Result) []string {
		var out []string
		for _, r := range rs {
			out = append(out, siteOf(r.URL))
		}
		return out
	}
	if got := sites(Finalize(pool, 4, nil, nil, FinalizeOptions{Diversity: true, Detail: DetailFull})); !slices.Equal(got, []string{"a.com", "a.com", "b.com", "a.com"}) {
		t.Fatalf("diversity order = %v", got)
	}
	if got := sites(Finalize(pool, 4, nil, nil, FinalizeOptions{Diversity: false, Detail: DetailFull})); !slices.Equal(got, []string{"a.com", "a.com", "a.com", "b.com"}) {
		t.Fatalf("diversity:false keeps RRF order = %v", got)
	}
	if p := plan(t, `{"query":"x","diversity":false}`, PlanInput{}); p.Diversity {
		t.Fatal("diversity:false is honored")
	}
}

func TestFinalizeWithANegativeLimitReturnsNothing(t *testing.T) {
	pool := []Entry{{URL: "https://a.example/1", RRFScore: 1}}
	if got := Finalize(pool, -1, nil, nil, FinalizeOptions{Detail: DetailFull}); len(got) != 0 {
		t.Fatalf("got %v", got)
	}
}

func TestBreakerOpensProbesAndCloses(t *testing.T) {
	var s BreakerState
	for i := 0; i < BreakerThreshold; i++ {
		s = BreakerRecord(s, true, 1000)
	}
	if ok, _ := BreakerAllow(s, 1000+BreakerOpenMs-1); ok || BreakerLabel(s, 1000) != "open" {
		t.Fatalf("open circuit refuses: %+v", s)
	}
	ok, probing := BreakerAllow(s, 1000+BreakerOpenMs)
	if !ok || !probing.Probing {
		t.Fatalf("one half-open probe: %+v", probing)
	}
	if ok2, _ := BreakerAllow(probing, 1000+BreakerOpenMs+1); ok2 {
		t.Fatal("only one probe at a time")
	}
	if re := BreakerRecord(probing, true, 70_000); re.OpenUntil != 70_000+BreakerOpenMs {
		t.Fatalf("a failed probe reopens: %+v", re)
	}
	if closed := BreakerRecord(probing, false, 70_000); closed != (BreakerState{}) {
		t.Fatalf("a good probe closes: %+v", closed)
	}
	if !SoftFailure(CallRecord{Provider: "x", Ms: 100}) || !SoftFailure(CallRecord{Hits: 3, Ms: SlowCallMs}) || SoftFailure(CallRecord{Hits: 3, Ms: 10}) {
		t.Fatal("empty or slow answers are soft failures")
	}
}

func TestPlanBudgetsBreakersAndCaps(t *testing.T) {
	cfg := map[string]bool{"serper": true, "brave": true, "tavily": true}
	p := plan(t, `{"query":"x","budgetUsd":0.002}`, PlanInput{Configured: cfg, DefaultMode: "rrf"})
	if !slices.Equal(p.Phases[0], []string{"serper"}) || len(p.Fallback) != 0 || len(p.Skipped) != 2 {
		t.Fatalf("budget keeps the cheapest in order: phases %v fallback %v skipped %+v", p.Phases, p.Fallback, p.Skipped)
	}
	open := map[string]BreakerState{"serper": {Failures: 5, OpenUntil: 99_999}}
	p = plan(t, `{"query":"x"}`, PlanInput{Configured: cfg, Breakers: open, NowMs: 1})
	if p.Phases[0][0] != "brave" || p.Skipped[0].Code != "breaker_open" {
		t.Fatalf("open circuit skipped: %+v %+v", p.Phases, p.Skipped)
	}
	p = plan(t, `{"query":"x"}`, PlanInput{Configured: cfg, Breakers: open, NowMs: 100_000})
	if p.Phases[0][0] != "serper" {
		t.Fatalf("half-open probe planned: %+v", p.Phases)
	}
	p = plan(t, `{"query":"x"}`, PlanInput{Configured: cfg, MonthCaps: map[string]string{"tavily": "5"}})
	if len(p.Fallback) != 0 {
		t.Fatal("a cap with unknown spend fails closed")
	}
	p = plan(t, `{"query":"x"}`, PlanInput{Configured: cfg, MonthCaps: map[string]string{"tavily": "5"}, MonthSpentUSD: map[string]float64{"tavily": 1}, SpendKnown: true})
	if len(p.Fallback) != 1 {
		t.Fatal("under the cap the provider stays")
	}
	if p = plan(t, `{"query":"x","timeoutMs":500}`, PlanInput{Configured: cfg}); p.TimeoutMs != 1000 {
		t.Fatalf("timeout clamps to 1 s, got %d", p.TimeoutMs)
	}
}

func TestSummarizeAndErrorCodes(t *testing.T) {
	for raw, want := range map[string]string{
		"serper_http_429": "rate_limited", "brave_http_503": "upstream_error", "TimeoutError: signal timed out": "timeout",
		"tavily_http_401": "auth_rejected", "websearch: searxng: missing baseUrl": "misconfigured", "TypeError: fetch failed for host x": "unavailable",
	} {
		if got := ErrorCode(raw); got != want {
			t.Errorf("ErrorCode(%q) = %q, want %q", raw, got, want)
		}
	}
	s := Summarize(SummaryInput{Mode: "rrf", Cache: "miss", TotalMs: 900, ResultCount: 5, RerankModel: "m", RerankMs: 200, RerankApplied: true, Calls: []CallRecord{
		{Provider: "serper", Ms: 400, Hits: 10}, {Provider: "brave", Code: "brave_http_500 upstream said secret-host", Ms: 300},
		{Provider: "tavily", Code: "budget_exceeded", Skipped: true},
	}})
	if s.CostUSD != 0.006 || s.Providers[1].Code != "upstream_error" || len(s.Trace) != 5 || s.Trace[4].Step != "rerank" {
		t.Fatalf("summary = %+v", s)
	}
	for _, st := range s.Trace {
		if strings.Contains(st.Code, "secret-host") {
			t.Fatal("raw provider error text leaked into the trace")
		}
	}
}

func TestClassifyRoutesAndCacheKeys(t *testing.T) {
	for q, want := range map[string]string{
		"latest iPhone announcement":                    ClassNews,
		"how to configure nginx reverse proxy error":    ClassDocs,
		"arxiv paper on retrieval augmented generation": ClassAcademic,
		"what is the capital of Australia":              ClassReference,
		"best hiking boots":                             ClassGeneral,
		"useEffect() cleanup":                           ClassDocs,
	} {
		if got := Classify(q, "", ""); got != want {
			t.Errorf("Classify(%q) = %s, want %s", q, got, want)
		}
	}
	if Classify("anything", "week", "") != ClassNews || Classify("anything", "", "news") != ClassNews {
		t.Fatal("a time range or news topic is news")
	}
	if a, b := NormalizeQuery("  Ｗhat  is RUST?? "), "what is rust"; a != b {
		t.Fatalf("normalize = %q", a)
	}
	cfg := map[string]bool{"serper": true, "searxng": true, "cloudflare": true}
	p := plan(t, `{"query":"latest rust release news"}`, PlanInput{Configured: cfg, CloudflareEngine: "exa"})
	if p.Class != ClassNews || p.CacheTTLMs != 3_600_000 {
		t.Fatalf("news plan = %s %d", p.Class, p.CacheTTLMs)
	}
	for _, ph := range p.Phases {
		if slices.Contains(ph, "cloudflare") {
			t.Fatalf("low-freshness engine dropped for news: %v", p.Phases)
		}
	}
	p = plan(t, `{"query":"what is a monad","cacheTtl":60}`, PlanInput{})
	if p.Class != ClassReference || p.CacheTTLMs != 60_000 || p.CacheKeys["serper"] == "" || p.CacheKeys["serper"] == p.CacheKeys["brave"] {
		t.Fatalf("reference plan = %s %d %v", p.Class, p.CacheTTLMs, p.CacheKeys)
	}
	if CacheMaterial("serper", Input{Query: "What is a Monad?"}) != CacheMaterial("serper", Input{Query: "what is a monad"}) {
		t.Fatal("cache identity ignores case and trailing punctuation")
	}
}

func TestSearxngReplicasHTMLFallbackAndDetail(t *testing.T) {
	r, err := BuildRequest("searxng", Input{Query: "q", Vars: map[string]string{"baseUrl": "https://a.example/ ; https://b.example/sx"}})
	if err != nil || len(r.Replicas) != 2 || !strings.HasPrefix(r.Replicas[1].URL, "https://b.example/sx/search?q=q&format=json") {
		t.Fatalf("replicas = %+v %v", r.Replicas, err)
	}
	if r.HTMLURL != "https://a.example/search?q=q" || strings.Contains(r.Replicas[1].HTMLURL, "format") {
		t.Fatalf("html urls drop format=json: %q %q", r.HTMLURL, r.Replicas[1].HTMLURL)
	}
	page := `<html><article class="result result-default"><a class="url_header" href="https://x.example/a/?utm_source=s">x</a>
	<h3><a href="https://x.example/a/?utm_source=s&amp;id=2" rel="noreferrer">X <span>Title</span></a></h3>
	<p class="content">First &amp; best</p></article>
	<article class="other"><h3><a href="https://skip.example/">no</a></h3></article>
	<article class="result"><h3><a href="http://insecure.example/">i</a></h3></article></html>`
	h := ParseHTMLReply("searxng", Input{Count: 5}, 200, []byte(page))
	if len(h.Hits) != 1 || h.Hits[0].URL != "https://x.example/a?id=2" || h.Hits[0].Title != "X Title" || h.Hits[0].Snippet != "First & best" {
		t.Fatalf("html hits = %+v", h)
	}
	pool := []Entry{{URL: "https://a.com/", Title: "A", Content: strings.Repeat("word ", 100), RRFScore: 1, Providers: []string{"p"}, Breakdown: []Contribution{{Provider: "p", Score: 1}}}}
	c := Finalize(pool, 1, nil, nil, FinalizeOptions{Detail: DetailCompact})[0]
	if c.Provider != "p" || c.Providers != nil || c.ScoreBreakdown != nil || len([]rune(c.Content)) > CompactSnippetChars {
		t.Fatalf("compact = %+v", c)
	}
	rawCompact, err := json.Marshal(c)
	if err != nil {
		t.Fatalf("marshal compact result: %v", err)
	}
	if !strings.Contains(string(rawCompact), `"provider":"p"`) || strings.Contains(string(rawCompact), `"providers"`) {
		t.Fatalf("compact JSON must keep provider and omit null providers: %s", rawCompact)
	}
	if s := Finalize(pool, 1, nil, nil, FinalizeOptions{})[0]; s.ScoreBreakdown != nil || s.Providers == nil {
		t.Fatalf("standard = %+v", s)
	}
	if p := plan(t, `{"query":"x","detail":"FULL"}`, PlanInput{}); p.Detail != DetailFull {
		t.Fatalf("detail = %s", p.Detail)
	}
}

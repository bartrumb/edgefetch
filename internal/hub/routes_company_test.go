package hub

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/jobs"
)

// fakeAPIs answers public API requests by URL prefix and records what was asked.
type fakeAPIs struct {
	mu      sync.Mutex
	replies map[string]string
	asked   []*http.Request
}

func (f *fakeAPIs) RoundTrip(r *http.Request) (*http.Response, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, r)
	status, body := http.StatusNotFound, "{}"
	for prefix, reply := range f.replies {
		if strings.HasPrefix(r.URL.String(), prefix) {
			status, body = http.StatusOK, reply
		}
	}
	return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
}

// attachCompanyAPIReplies wraps h.deps.DispatchFetch so JSON API URLs matching replies by prefix
// are answered through DispatchFetch while verifying RespectRobots is enabled on every API call.
func attachCompanyAPIReplies(t *testing.T, h *RouteHandler, apis *fakeAPIs) {
	t.Helper()
	base := h.deps.DispatchFetch
	h.deps.DispatchFetch = func(ctx context.Context, call crawl.FetchCall, target, site string, hdr http.Header) (crawl.FetchReply, string, int, error) {
		if len(call.Requests) == 1 && call.Requests[0].ID == "company-api-1" {
			rq := call.Requests[0]
			if call.Options.RespectRobots == nil || !*call.Options.RespectRobots {
				t.Errorf("companyAPI fetch %s must enforce RespectRobots=true", rq.URL)
			}
			req, _ := http.NewRequestWithContext(ctx, http.MethodGet, rq.URL, nil)
			req.Header.Set("User-Agent", crawl.ResolveEffectiveUserAgent(rq.UserAgentProfile, req.URL.Hostname(), crawl.DefaultUserAgent))
			for k, v := range rq.Headers {
				req.Header.Set(k, v)
			}
			resp, err := apis.RoundTrip(req)
			if err != nil {
				return crawl.FetchReply{}, "agent:test", http.StatusBadGateway, err
			}
			defer func() { _ = resp.Body.Close() }()
			raw, _ := io.ReadAll(resp.Body)
			outcome := classify.OutcomeOK
			if resp.StatusCode != http.StatusOK {
				outcome = classify.OutcomeSkip
			}
			return crawl.FetchReply{Results: []crawl.Result{{
				ID: rq.ID, URL: rq.URL, Status: resp.StatusCode, Outcome: outcome, Body: string(raw),
			}}}, "agent:test", http.StatusOK, nil
		}
		return base(ctx, call, target, site, hdr)
	}
}

const wikidataAPI = "https://www.wikidata.org/w/api.php?action="

func TestExecuteCompanyMergesItsSources(t *testing.T) {
	var calls [][]crawl.Request
	h := mapTestSite{
		"https://examplecorp.com/": {ContentType: "text/html", Body: `<html><head><title>Examplecorp</title><script type="application/ld+json">` +
			`{"@context":"https://schema.org","@type":"Organization","name":"Examplecorp","url":"https://examplecorp.com","foundingDate":"2009-07-01"}` +
			`</script></head><body><main><h1>Examplecorp</h1><p>We build example infrastructure for everyone.</p></main></body></html>`},
		"https://examplecorp.com/careers": {Body: `<html><body><a href="https://boards.greenhouse.io/examplecorp">Open roles</a></body></html>`},
		"https://boards-api.greenhouse.io/v1/boards/examplecorp/jobs": {
			Body: `{"jobs":[{"id":7,"title":"Staff Engineer","absolute_url":"https://boards.greenhouse.io/examplecorp/jobs/7","location":{"name":"Remote"}}]}`,
		},
		"https://boards-api.greenhouse.io/v1/boards/examplecorp/jobs/7?content=true": {
			Body: `{"id":7,"title":"Staff Engineer","absolute_url":"https://boards.greenhouse.io/examplecorp/jobs/7","location":{"name":"Remote"},"content":"Build things."}`,
		},
		"https://en.wikipedia.org/wiki/Examplecorp": {
			ContentType: "text/html",
			Body:        `<html><head><title>Examplecorp - Wikipedia</title><script>RLCONF={"wgWikibaseItemId":"Q2"};</script></head><body><h1>Examplecorp</h1></body></html>`,
		},
	}.handler(t, &calls)
	apis := &fakeAPIs{replies: map[string]string{
		"https://www.wikidata.org/wiki/Special:EntityData/Q2.json": `{"entities":{"Q2":{"id":"Q2","labels":{"en":{"value":"Examplecorp"}},"claims":{"P856":[{"rank":"normal","mainsnak":{"snaktype":"value","datavalue":{"type":"string","value":"https://www.examplecorp.com/"}}}]}}}}`,
	}}
	attachCompanyAPIReplies(t, h, apis)
	h.pubCli = &http.Client{Transport: apis}
	h.deps.Getenv = func(k string) string { return map[string]string{"SEC_CONTACT": "ops@example.com\r\nX-Evil: 1"}[k] }

	out, status := h.ExecuteCompany(context.Background(), map[string]any{"name": "Examplecorp", "domain": "https://www.examplecorp.com"}, http.Header{}, "owner")
	if status != http.StatusOK || out["ok"] != true {
		t.Fatalf("status=%d out=%v", status, out)
	}
	if out["wikidataId"] != "Q2" {
		t.Errorf("wikidataId = %v, want the entry whose website is the company's", out["wikidataId"])
	}
	if out["founded"] != float64(2009) || out["googleMaps"] != "not_connected" {
		t.Errorf("founded=%v googleMaps=%v", out["founded"], out["googleMaps"])
	}
	hiring, _ := out["hiring"].(map[string]any)
	if hiring["openRoles"] != float64(1) {
		t.Errorf("hiring = %v", hiring)
	}
	for _, r := range apis.asked {
		ua := r.Header.Get("User-Agent")
		if strings.ContainsAny(ua, "\r\n") || strings.Contains(ua, "EdgeFetch-Company-Profile") {
			t.Errorf("unexpected User-Agent for %s = %q", r.URL, ua)
		}
		if strings.HasSuffix(r.URL.Hostname(), "sec.gov") && ua != extract.AllowlistedUserAgentProfiles["sec-edgar"] {
			t.Errorf("SEC User-Agent = %q, want %q", ua, extract.AllowlistedUserAgentProfiles["sec-edgar"])
		}
	}
}

func TestExecuteCompanyUsesThePlacesKeyOnlyAtGoogle(t *testing.T) {
	var calls [][]crawl.Request
	h := mapTestSite{
		"https://examplecorp.com/": {ContentType: "text/html", Body: `<html><head><title>Examplecorp</title></head><body><h1>Examplecorp</h1></body></html>`},
	}.handler(t, &calls)
	apis := &fakeAPIs{replies: map[string]string{
		"https://places.googleapis.com/v1/places:searchText": `{"places":[{"displayName":{"text":"Examplecorp"},"formattedAddress":"1 Example St, Austin, TX","websiteUri":"https://examplecorp.com/"}]}`,
	}}
	h.pubCli = &http.Client{Transport: apis}
	h.deps.Getenv = func(k string) string { return map[string]string{"GOOGLE_MAPS_API_KEY": "test-key"}[k] }
	out, _ := h.ExecuteCompany(context.Background(), map[string]any{"domain": "examplecorp.com", "includeHiring": false}, http.Header{}, "owner")
	if out["googleMaps"] != "used" {
		t.Errorf("googleMaps = %v", out["googleMaps"])
	}
	for _, r := range apis.asked {
		if has, google := r.Header.Get("X-Goog-Api-Key") != "", r.URL.Host == "places.googleapis.com"; has != google {
			t.Errorf("%s: key sent = %v", r.URL.Host, has)
		}
	}
	apis.asked = nil
	if out, _ := h.ExecuteCompany(context.Background(), map[string]any{"domain": "examplecorp.com", "includePlaces": false}, http.Header{}, "owner"); out["googleMaps"] != "skipped" {
		t.Errorf("includePlaces=false: googleMaps = %v", out["googleMaps"])
	}
	for _, r := range apis.asked {
		if r.URL.Host == "places.googleapis.com" {
			t.Error("includePlaces=false still asked Google")
		}
	}
}

// For a relayed request the forwarding hub has already asked Google Maps, so this node's own key stays unused.
func TestRelayedCompanyUsesTheHubsMapsAnswer(t *testing.T) {
	found := `{"places":[{"displayName":{"text":"Examplecorp"},"formattedAddress":"1 Example St, Austin, TX","websiteUri":"https://examplecorp.com/"}]}`
	none := ""
	for want, places := range map[string]*string{"used": &found, "no_result": &none, "not_connected": nil} {
		var calls [][]crawl.Request
		h := mapTestSite{
			"https://examplecorp.com/": {ContentType: "text/html", Body: `<html><head><title>Examplecorp</title></head><body><h1>Examplecorp</h1></body></html>`},
		}.handler(t, &calls)
		apis := &fakeAPIs{}
		attachCompanyAPIReplies(t, h, apis)
		h.pubCli = &http.Client{Transport: apis}
		h.deps.Getenv = func(k string) string { return map[string]string{"GOOGLE_MAPS_API_KEY": "node-key"}[k] }
		ctx := WithRelayCaller(context.Background(), RelayCaller{UserID: "gh_7", MapsPlaces: places, SECContact: "ops@example.com"})
		out, status := h.ExecuteCompany(ctx, map[string]any{"domain": "examplecorp.com", "includeHiring": false}, http.Header{}, "gh_7")
		if status != http.StatusOK || out["googleMaps"] != want {
			t.Errorf("status=%d googleMaps=%v, want %s", status, out["googleMaps"], want)
		}
		skippedOut, skippedStatus := h.ExecuteCompany(ctx, map[string]any{"domain": "examplecorp.com", "includeHiring": false, "includePlaces": false}, http.Header{}, "gh_7")
		if skippedStatus != http.StatusOK || skippedOut["googleMaps"] != "skipped" {
			t.Errorf("includePlaces=false (maps=%s): status=%d googleMaps=%v, want skipped", want, skippedStatus, skippedOut["googleMaps"])
		}
		for _, r := range apis.asked {
			if r.URL.Host == "places.googleapis.com" {
				t.Errorf("asked %s with node key", r.URL.Host)
			}
			if strings.HasSuffix(r.URL.Hostname(), "sec.gov") && r.Header.Get("User-Agent") != extract.AllowlistedUserAgentProfiles["sec-edgar"] {
				t.Errorf("asked %s as %q", r.URL.Host, r.Header.Get("User-Agent"))
			}
		}
	}
}

func TestExecuteCompanyRefusesBadInput(t *testing.T) {
	var calls [][]crawl.Request
	h := mapTestSite{}.handler(t, &calls)
	for _, c := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{}, "missing_company"},
		{map[string]any{"domain": "localhost"}, "invalid_company"},
		{map[string]any{"domain": "169.254.169.254"}, "invalid_company"},
	} {
		out, status := h.ExecuteCompany(context.Background(), c.args, http.Header{}, "owner")
		if status != http.StatusBadRequest || out["error"] != c.want {
			t.Errorf("%v: status=%d error=%v, want %s", c.args, status, out["error"], c.want)
		}
	}
	if len(calls) != 0 {
		t.Errorf("refused input still fetched %v", calls)
	}
}

func TestSalariesUsesTheRangesThatJobsFound(t *testing.T) {
	var calls [][]crawl.Request
	h := mapTestSite{
		"https://api.ashbyhq.com/posting-api/job-board/examplecorp?includeCompensation=true": {
			Body: `{"jobs":[{"id":"a1","title":"Senior Software Engineer","jobUrl":"https://jobs.ashbyhq.com/examplecorp/a1","location":"New York, NY","isListed":true,` +
				`"compensation":{"summaryComponents":[{"compensationType":"Salary","interval":"1 YEAR","currencyCode":"USD","minValue":180000,"maxValue":220000}]}}]}`,
		},
	}.handler(t, &calls)
	ctx := context.Background()
	out, status := h.ExecuteSalaries(ctx, map[string]any{"title": "Senior Software Engineer", "company": "Examplecorp"}, http.Header{}, "owner")
	if status != http.StatusOK || out["refreshed"] != true || out["matched"] != float64(1) || out["currency"] != "USD" {
		t.Fatalf("status=%d matched=%v currency=%v refreshed=%v", status, out["matched"], out["currency"], out["refreshed"])
	}
	if len(h.salaries.Read("software engineer", 0)) != 1 {
		t.Errorf("stored ranges = %v", h.salaries.Read("software engineer", 0))
	}
	for args, want := range map[string]string{"": "missing_title", "!!!": "unrecognized_title"} {
		if out, status := h.ExecuteSalaries(ctx, map[string]any{"title": args}, http.Header{}, "owner"); status != http.StatusBadRequest || out["error"] != want {
			t.Errorf("title %q: status=%d error=%v", args, status, out["error"])
		}
	}
}

func TestSummarizeHiring(t *testing.T) {
	total := 40
	got := summarizeHiring(map[string]any{
		"jobs": []jobs.StructuredJobRecord{
			{Title: "A", URL: "https://jobs.example.com/acme/1", Source: "ashby", Locations: []string{"Remote", "Hybrid", "London"}},
			{Title: "B", URL: "https://jobs.example.com/acme/2", Source: "ashby", Locations: []string{"London"}},
		},
		"discoveredBoards": []jobs.DiscoveredATSBoard{{Total: &total}}, "postingsEvaluated": 2,
	})
	if got.OpenRoles != 40 || got.Platform != "ashby" || strings.Join(got.BoardURLs, " ") != "https://jobs.example.com/acme" ||
		strings.Join(got.Locations, ",") != "London" || strings.Join(got.SampleRoles, ",") != "A,B" {
		t.Errorf("got %+v", got)
	}
	if summarizeHiring(map[string]any{}) != nil {
		t.Error("no jobs must give no summary")
	}
}

func TestExecuteCompanyReportsSECSkippedWithoutContact(t *testing.T) {
	var calls [][]crawl.Request
	h := mapTestSite{
		"https://examplecorp.com/": {ContentType: "text/html", Body: `<html><head><title>Examplecorp</title></head><body><h1>Examplecorp</h1></body></html>`},
		"https://en.wikipedia.org/wiki/Examplecorp": {
			ContentType: "text/html",
			Body:        `<html><head><title>Examplecorp - Wikipedia</title><script>RLCONF={"wgWikibaseItemId":"Q2"};</script></head><body><h1>Examplecorp</h1></body></html>`,
		},
	}.handler(t, &calls)
	apis := &fakeAPIs{replies: map[string]string{
		"https://www.wikidata.org/wiki/Special:EntityData/Q2.json": `{"entities":{"Q2":{"id":"Q2","labels":{"en":{"value":"Examplecorp"}},"claims":{` +
			`"P856":[{"rank":"normal","mainsnak":{"snaktype":"value","datavalue":{"type":"string","value":"https://examplecorp.com/"}}}],` +
			`"P5531":[{"rank":"normal","mainsnak":{"snaktype":"value","datavalue":{"type":"string","value":"0001477333"}}}]}}}}`,
	}}
	attachCompanyAPIReplies(t, h, apis)
	h.pubCli = &http.Client{Transport: apis}
	h.deps.Getenv = func(string) string { return "" }

	out, status := h.ExecuteCompany(context.Background(), map[string]any{"name": "Examplecorp", "domain": "examplecorp.com", "includeHiring": false}, http.Header{}, "owner")
	if status != http.StatusOK || out["ok"] != true {
		t.Fatalf("status=%d out=%v", status, out)
	}
	for _, r := range apis.asked {
		if r.URL.Host == "data.sec.gov" {
			t.Errorf("should not call data.sec.gov when SEC_CONTACT is unset")
		}
	}
	skipped, _ := out["skippedSources"].([]any)
	if len(skipped) != 1 {
		t.Fatalf("expected 1 skippedSource, got %#v", out["skippedSources"])
	}
	entry, _ := skipped[0].(map[string]any)
	if entry["source"] != "sec_edgar" || entry["reason"] != "sec_contact_not_configured" {
		t.Fatalf("unexpected skippedSource entry: %#v", entry)
	}
}

func TestExecuteCompanyHonorsRobotsTxtAndFallsBackToEntityData(t *testing.T) {
	var mu sync.Mutex
	var requested []string
	var seenUAs []string

	rt := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		mu.Lock()
		requested = append(requested, req.URL.String())
		seenUAs = append(seenUAs, req.Header.Get("User-Agent"))
		mu.Unlock()
		switch req.URL.String() {
		case "https://www.wikidata.org/robots.txt":
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/plain"}},
				Body:       io.NopCloser(strings.NewReader("User-agent: *\nDisallow: /w/\nAllow: /wiki/Special:EntityData/\n")),
				Request:    req,
			}, nil
		case "https://en.wikipedia.org/robots.txt", "https://examplecorp.com/robots.txt", "https://api.github.com/robots.txt":
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/plain"}},
				Body:       io.NopCloser(strings.NewReader("User-agent: *\nAllow: /\n")),
				Request:    req,
			}, nil
		case "https://examplecorp.com/":
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/html; charset=utf-8"}},
				Body:       io.NopCloser(strings.NewReader(`<html><head><title>Examplecorp</title></head><body><h1>Examplecorp</h1></body></html>`)),
				Request:    req,
			}, nil
		case "https://en.wikipedia.org/wiki/Examplecorp":
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/html; charset=utf-8"}},
				Body:       io.NopCloser(strings.NewReader(`<html><head><title>Examplecorp - Wikipedia</title><script>RLCONF={"wgWikibaseItemId":"Q2"};</script></head><body><h1>Examplecorp</h1><p>Examplecorp is a software company.</p></body></html>`)),
				Request:    req,
			}, nil
		case "https://www.wikidata.org/wiki/Special:EntityData/Q2.json":
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body: io.NopCloser(strings.NewReader(`{"entities":{"Q2":{"id":"Q2","labels":{"en":{"value":"Examplecorp"}},"descriptions":{"en":{"value":"American software company"}},"claims":{` +
					`"P856":[{"rank":"normal","mainsnak":{"snaktype":"value","datavalue":{"type":"string","value":"https://www.examplecorp.com/"}}}]}}}}`)),
				Request: req,
			}, nil
		default:
			return &http.Response{
				StatusCode: http.StatusNotFound,
				Header:     http.Header{"Content-Type": []string{"text/plain"}},
				Body:       io.NopCloser(strings.NewReader("not found")),
				Request:    req,
			}, nil
		}
	})

	crawler := crawl.NewCrawler(rt, func(*url.URL) error { return nil }, crawl.DefaultUserAgent, slog.New(slog.NewTextHandler(io.Discard, nil)))
	crawler.Sleep = func(context.Context, time.Duration) error { return nil }
	h := NewRouteHandler(RouteDeps{
		AllowURL: func(*url.URL) error { return nil },
		DispatchFetch: func(ctx context.Context, call crawl.FetchCall, _, _ string, _ http.Header) (crawl.FetchReply, string, int, error) {
			return crawl.ExecuteCallWithTrace(ctx, crawler, call, nil, slog.New(slog.NewTextHandler(io.Discard, nil)), nil), "local", http.StatusOK, nil
		},
	})

	out, status := h.ExecuteCompany(context.Background(), map[string]any{"name": "Examplecorp", "domain": "examplecorp.com", "includeHiring": false, "includePlaces": false}, http.Header{}, "owner")
	if status != http.StatusOK || out["ok"] != true {
		t.Fatalf("status=%d out=%+v", status, out)
	}
	if out["wikidataId"] != "Q2" {
		t.Fatalf("expected wikidataId=Q2 via robots-allowed Wikipedia + Special:EntityData, got %+v", out)
	}
	for _, u := range requested {
		if strings.Contains(u, "wikidata.org/w/api.php") {
			t.Fatalf("company tool dialed robots-disallowed path %s", u)
		}
	}
	for _, ua := range seenUAs {
		if ua != extract.DefaultPolicyUserAgent {
			t.Fatalf("expected standard User-Agent %q on all company fetches, got %q", extract.DefaultPolicyUserAgent, ua)
		}
	}
}

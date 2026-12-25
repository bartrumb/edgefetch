package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"unicode/utf16"

	"github.com/bartrumb/edgefetch/v2/internal/agent"
	"github.com/bartrumb/edgefetch/v2/internal/artifactset"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/jobs"
)

func TestLocalHubRelayServesAPIThroughInProcessGoHub(t *testing.T) {
	allow := func(*url.URL) error { return nil }
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	crawler := crawl.NewCrawler(http.DefaultTransport, allow, crawl.DefaultUserAgent, log)
	defer func() { _ = crawler.Close() }()
	relay := newLocalHubRelay(crawler, allow, log)

	res := relay(context.Background(), agent.RelayRequest{Method: "GET", Path: "/openapi.json", Headers: map[string]string{"accept": "application/json"}})
	body, _ := base64.StdEncoding.DecodeString(res.BodyB64)
	if res.Status != http.StatusOK || !strings.Contains(string(body), `"openapi"`) {
		t.Fatalf("GET /openapi.json via relay: status %d body %.200s", res.Status, body)
	}

	rpc := `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`
	res = relay(context.Background(), agent.RelayRequest{
		Method:  "POST",
		Path:    "/mcp",
		Headers: map[string]string{"content-type": "application/json", "accept": "application/json, text/event-stream"},
		BodyB64: base64.StdEncoding.EncodeToString([]byte(rpc)),
	})
	body, _ = base64.StdEncoding.DecodeString(res.BodyB64)
	if res.Status != http.StatusOK {
		t.Fatalf("MCP tools/list via relay: status %d body %.300s", res.Status, body)
	}
	text := string(body)
	if i := strings.Index(text, "{"); i > 0 { // tolerate an SSE "data:" frame
		text = text[i:]
	}
	text = strings.TrimSpace(strings.SplitN(text, "\n\n", 2)[0])
	var out struct {
		Result struct {
			Tools []struct{ Name string } `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(text), &out); err != nil || len(out.Result.Tools) == 0 {
		t.Fatalf("MCP tools/list via relay returned no tools (err=%v): %.300s", err, body)
	}
	if res.Headers["set-cookie"] != "" || res.Headers["www-authenticate"] != "" {
		t.Fatalf("response headers not filtered: %v", res.Headers)
	}
}

// relayLargeFile is over the byte cap of a scrape.
var relayLargeFile = strings.Repeat(`{"id":1,"name":"a row of a large export"}`+"\n", 300_000)

// relayFileStore stands in for the hub's upload route.
type relayFileStore struct{ bytes int }

func (s *relayFileStore) StoreSet(_ context.Context, _, _ string, body io.Reader) (*artifactset.Summary, string, error) {
	text, err := io.ReadAll(body)
	s.bytes = len(text)
	return &artifactset.Summary{ID: "set:made-up", Bytes: len(text)}, string(text[:min(len(text), 1000)]), err
}

// relayPageTransport answers every request with one page long enough to be cut.
type relayPageTransport struct{}

func (relayPageTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	status, body := http.StatusNotFound, ""
	if r.URL.Path == "/guide" {
		status, body = http.StatusOK, "<html><body><main><h1>Guide</h1><p>"+strings.Repeat("Useful text about the product. ", 40)+"</p></main></body></html>"
	}
	if r.URL.Path == "/multilingual" {
		status, body = http.StatusOK, `<html lang="en"><body><main><p lang="fr">Il ne s’agit pas d’un service ; son utilisation à des fins de test ou de surveillance est à éviter.</p><p lang="ru">Этот домен предназначен для использования в иллюстративных примерах.</p></main></body></html>`
	}
	if r.URL.Path == "/rows.ndjson" {
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/x-ndjson"}}, Body: io.NopCloser(strings.NewReader(relayLargeFile)), Request: r}, nil
	}
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"text/html; charset=utf-8"}}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
}

func TestLocalHubRelayActsForTheCaller(t *testing.T) {
	allow := func(*url.URL) error { return nil }
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	crawler := crawl.NewCrawler(relayPageTransport{}, allow, crawl.DefaultUserAgent, log)
	defer func() { _ = crawler.Close() }()
	relay := newLocalHubRelay(crawler, allow, log)
	scrape := func(userID, body string) (map[string]any, agent.RelayResponse) {
		t.Helper()
		res := relay(context.Background(), agent.RelayRequest{
			Method: "POST", Path: "/v1/scrape", UserID: userID,
			// A request cannot name its own caller.
			Headers: map[string]string{"content-type": "application/json", "x-user-id": "owner"},
			BodyB64: base64.StdEncoding.EncodeToString([]byte(body)),
		})
		raw, _ := base64.StdEncoding.DecodeString(res.BodyB64)
		var out map[string]any
		if err := json.Unmarshal(raw, &out); err != nil || res.Status != http.StatusOK {
			t.Fatalf("status %d: %.300s", res.Status, raw)
		}
		return out, res
	}

	out, res := scrape("gh_7", `{"url":"https://docs.example.com/guide","maxChars":50}`)
	if len(res.Artifacts) != 1 || !res.Artifacts[0].Private || out["visibility"] != "private" {
		t.Fatalf("a member's page must come back as one private page: %+v %+v", res.Artifacts, out)
	}
	sum := sha256.Sum256([]byte(res.Artifacts[0].Markdown))
	// The hub learns how the page was fetched, for its activity log.
	if res.Trace["crawler.outcome"] != "ok" {
		t.Errorf("the reply's trace = %v, want the page's outcome", res.Trace)
	}
	if i := slices.IndexFunc(res.Fetches, func(f crawl.FetchReport) bool { return f.URL == "https://docs.example.com/guide" }); i < 0 {
		t.Fatalf("the fetch of the page is not reported: %+v", res.Fetches)
	} else if f := res.Fetches[i]; f.Status != 200 || f.Outcome != "ok" || f.Bytes == 0 || len(f.ContentSHA256) != 64 {
		t.Fatalf("fetch report: %+v", f)
	}
	if id := "md:" + hex.EncodeToString(sum[:]); out["markdownArtifactId"] != id || out["totalChars"] != float64(len(res.Artifacts[0].Markdown)) {
		t.Fatalf("the body names %v, the page is %s", out["markdownArtifactId"], id)
	}

	// The owner does not get the member's cached answer, and a page that is not cut is not sent twice.
	out, res = scrape("", `{"url":"https://docs.example.com/guide","maxAge":60000}`)
	if out["cached"] == true || out["visibility"] != nil || len(res.Artifacts) != 0 {
		t.Fatalf("owner: %+v %+v", out, res.Artifacts)
	}
	// From the cache, the page is sent again: the hub may no longer have it.
	out, res = scrape("owner", `{"url":"https://docs.example.com/guide","maxAge":60000,"maxChars":50}`)
	if out["cached"] != true || len(res.Artifacts) != 1 || res.Artifacts[0].Private || len(res.Fetches) != 0 {
		t.Fatalf("cached: %+v %+v", out, res.Artifacts)
	}

	// A hub that takes large files gets the whole file, and the answer names it.
	files := &relayFileStore{}
	res = relay(context.Background(), agent.RelayRequest{
		Method: "POST", Path: "/v1/scrape", UserID: "gh_7", SetStore: files,
		Headers: map[string]string{"content-type": "application/json"},
		BodyB64: base64.StdEncoding.EncodeToString([]byte(`{"url":"https://docs.example.com/rows.ndjson"}`)),
	})
	raw, _ := base64.StdEncoding.DecodeString(res.BodyB64)
	if files.bytes != len(relayLargeFile) || !strings.Contains(string(raw), `"artifactId":"set:made-up"`) {
		t.Fatalf("kept %d of %d bytes: %.300s", files.bytes, len(relayLargeFile), raw)
	}

	// A hub that keeps nothing gets no page, and no ID that it could not serve.
	res = relay(context.Background(), agent.RelayRequest{
		Method: "POST", Path: "/v1/scrape", KeepNothing: true,
		Headers: map[string]string{"content-type": "application/json"},
		BodyB64: base64.StdEncoding.EncodeToString([]byte(`{"url":"https://docs.example.com/guide","maxChars":50}`)),
	})

	// formats:["html"] with maxChars emits a raw 64-hex pre-gzipped artifact (no md: prefix, no unrequested markdownArtifactId)
	// and a nextCall whose UTF-16 offset seamlessly joins the inline HTML prefix with the raw unpacked continuation.
	outHTML, resHTML := scrape("gh_7", `{"url":"https://docs.example.com/multilingual","formats":["html"],"maxChars":80}`)
	if outHTML["markdownArtifactId"] != nil || outHTML["markdown"] != nil || outHTML["truncated"] != nil {
		t.Fatalf("formats:[html] must not emit markdownArtifactId/markdown/truncated: %+v", outHTML)
	}
	htmlID, _ := outHTML["htmlArtifactId"].(string)
	if len(htmlID) != 64 || strings.HasPrefix(htmlID, "md:") {
		t.Fatalf("expected 64-hex raw htmlArtifactId, got %q", htmlID)
	}
	if len(resHTML.Artifacts) != 1 || resHTML.Artifacts[0].BlobSHA256 != htmlID || resHTML.Artifacts[0].RawGzipB64 == "" || !resHTML.Artifacts[0].Private {
		t.Fatalf("expected 1 private raw gzipped RelayArtifact matching htmlArtifactId, got %+v", resHTML.Artifacts)
	}
	gzBytes, err := base64.StdEncoding.DecodeString(resHTML.Artifacts[0].RawGzipB64)
	if err != nil {
		t.Fatalf("decode rawGzipB64: %v", err)
	}
	blobSum := sha256.Sum256(gzBytes)
	if hex.EncodeToString(blobSum[:]) != htmlID {
		t.Fatalf("blob sha mismatch: got %x want %s", blobSum, htmlID)
	}
	zr, err := gzip.NewReader(bytes.NewReader(gzBytes))
	if err != nil {
		t.Fatalf("gzip.NewReader: %v", err)
	}
	unpacked, err := io.ReadAll(zr)
	_ = zr.Close()
	if err != nil {
		t.Fatalf("gunzip: %v", err)
	}
	contentSum := sha256.Sum256(unpacked)
	if hex.EncodeToString(contentSum[:]) != resHTML.Artifacts[0].ContentSHA256 || len(unpacked) != resHTML.Artifacts[0].ContentBytes {
		t.Fatalf("content metadata mismatch: sha=%x bytes=%d artifact=%+v", contentSum, len(unpacked), resHTML.Artifacts[0])
	}
	nc, _ := outHTML["nextCall"].(map[string]any)
	ncArgs, _ := nc["arguments"].(map[string]any)
	if nc == nil || nc["tool"] != "read_artifact" || ncArgs["artifactId"] != htmlID || ncArgs["format"] != "raw" {
		t.Fatalf("unexpected nextCall: %+v", nc)
	}
	prefixHTML, _ := outHTML["html"].(string)
	prefixU16 := len(utf16.Encode([]rune(prefixHTML)))
	if gotOff, _ := ncArgs["offset"].(float64); int(gotOff) != prefixU16 {
		t.Fatalf("nextCall UTF-16 offset=%v, want %d", gotOff, prefixU16)
	}
	fullU16 := utf16.Encode([]rune(string(unpacked)))
	tailHTML := string(utf16.Decode(fullU16[prefixU16:]))
	if !strings.Contains(tailHTML, `</p><p lang="ru">`) || prefixHTML+tailHTML != string(unpacked) {
		t.Fatalf("raw HTML seam mismatch: prefix=%q tail=%q", prefixHTML, tailHTML)
	}
	raw, _ = base64.StdEncoding.DecodeString(res.BodyB64)
	if res.Status != http.StatusOK || len(res.Artifacts) != 0 || strings.Contains(string(raw), "md:") {
		t.Fatalf("status %d, %d pages: %.300s", res.Status, len(res.Artifacts), raw)
	}

	// A hub that indexes the page gets all of it, whatever part the caller asked for, from the site and from the cache.
	for _, opts := range []string{`"noCache":true,"maxChars":50`, `"maxAge":60000,"maxChars":50`, `"query":"nothing here"`} {
		res = relay(context.Background(), agent.RelayRequest{
			Method: "POST", Path: "/v1/scrape", WantPages: true,
			Headers: map[string]string{"content-type": "application/json"},
			BodyB64: base64.StdEncoding.EncodeToString([]byte(`{"url":"https://docs.example.com/guide",` + opts + `}`)),
		})
		if len(res.Pages) != 1 || len(res.Pages[0].Markdown) < 200 || res.Pages[0].URL != "https://docs.example.com/guide" {
			t.Fatalf("%s: pages %+v", opts, res.Pages)
		}
	}
}

// A jobs request searches the web through the hub that forwarded it, and returns the pay ranges it read to that hub.
func TestLocalHubRelaySearchesThroughTheHub(t *testing.T) {
	for _, key := range []string{"SERPER_API_KEY", "BRAVE_API_KEY", "TAVILY_API_KEY", "SEARXNG_URL", "CERAMIC_API_KEY", "CLOUDFLARE_WEBSEARCH_API_TOKEN"} {
		t.Setenv(key, "")
	}
	allow := func(*url.URL) error { return nil }
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	crawler := crawl.NewCrawler(relayBoardTransport{}, allow, crawl.DefaultUserAgent, log)
	defer func() { _ = crawler.Close() }()
	relay := newLocalHubRelay(crawler, allow, log)

	var mu sync.Mutex
	var asked []agent.RelaySearch
	res := relay(context.Background(), agent.RelayRequest{
		Method: "POST", Path: "/v1/jobs", Headers: map[string]string{"content-type": "application/json"},
		BodyB64: base64.StdEncoding.EncodeToString([]byte(`{"query":"software engineer","limit":5}`)),
		Search:  "serper",
		SearchHub: func(_ context.Context, q agent.RelaySearch) (agent.RelaySearchReply, error) {
			mu.Lock()
			defer mu.Unlock()
			asked = append(asked, q)
			return agent.RelaySearchReply{Status: http.StatusOK, Results: []agent.RelaySearchHit{{Title: "Software Engineer", URL: "https://jobs.lever.co/example/" + relayPostingID}}}, nil
		},
	})
	body, _ := base64.StdEncoding.DecodeString(res.BodyB64)
	if res.Status != http.StatusOK || len(asked) == 0 || asked[0].Mode != "serper" {
		t.Fatalf("status %d, searches %+v, body %.600s", res.Status, asked, body)
	}
	if !strings.Contains(string(body), relayPostingID) {
		t.Fatalf("the posting the search found is missing: %.900s", body)
	}
	seen, _ := res.Salaries.([]jobs.SalaryObservation)
	if len(seen) != 1 || seen[0].URL == "" {
		t.Fatalf("salaries %+v, body %.900s", res.Salaries, body)
	}
}

const relayPostingID = "11111111-2222-4333-8444-555555555555"

// relayBoardTransport is a Lever board with one posting.
type relayBoardTransport struct{}

func (relayBoardTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	status, body := http.StatusNotFound, "{}"
	if r.URL.Host == "api.lever.co" {
		posting := `{"id":"` + relayPostingID + `","text":"Software Engineer","hostedUrl":"https://jobs.lever.co/example/` + relayPostingID + `",` +
			`"applyUrl":"https://jobs.lever.co/example/` + relayPostingID + `/apply","createdAt":1700000000000,"descriptionPlain":"Build things.",` +
			`"categories":{"location":"Denver, CO","team":"Engineering","commitment":"Full-time"},"country":"US","workplaceType":"onsite",` +
			`"salaryRange":{"min":150000,"max":190000,"currency":"USD","interval":"per-year-salary"}}`
		switch {
		case strings.HasSuffix(r.URL.Path, relayPostingID):
			status, body = http.StatusOK, posting
		case strings.HasSuffix(r.URL.Path, "/example"):
			status, body = http.StatusOK, "["+posting+"]"
		}
	}
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
}

// closedTransport is a site whose robots.txt lets nobody in.
type closedTransport struct{}

func (closedTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Path != "/robots.txt" {
		return relayPageTransport{}.RoundTrip(r)
	}
	return &http.Response{
		StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"text/plain"}},
		Body: io.NopCloser(strings.NewReader("User-agent: *\nDisallow: /\n")), Request: r,
	}, nil
}

func TestLocalHubRelayIgnoresRobotsOnlyWhereTheHubsOwnerSaysSo(t *testing.T) {
	allow := func(*url.URL) error { return nil }
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	crawler := crawl.NewCrawler(closedTransport{}, allow, crawl.DefaultUserAgent, log)
	defer func() { _ = crawler.Close() }()
	crawler.SetRobotsBypassHosts([]string{"node-owner.com"}) // this node's own list, which is not the hub's
	relay := newLocalHubRelay(crawler, allow, log)
	for _, tc := range []struct {
		name, host, robots string
		hosts              []string
		ok                 bool
	}{
		{"listed, and asked for", "listed-shop.com", `,"respectRobots":false`, []string{"listed-shop.com"}, true},
		{"listed, not asked for", "listed-shop.com", ``, []string{"listed-shop.com"}, false},
		{"not listed", "other-shop.com", `,"respectRobots":false`, []string{"listed-shop.com"}, false},
		{"nothing listed", "other-shop.com", `,"respectRobots":false`, nil, false},
		{"listed on the node only", "node-owner.com", `,"respectRobots":false`, nil, false},
	} {
		res := relay(context.Background(), agent.RelayRequest{
			Method: "POST", Path: "/v1/scrape", RobotsBypassHosts: tc.hosts, Headers: map[string]string{"content-type": "application/json"},
			BodyB64: base64.StdEncoding.EncodeToString([]byte(`{"url":"https://` + tc.host + `/guide","renderMode":"off"` + tc.robots + `}`)),
		})
		raw, _ := base64.StdEncoding.DecodeString(res.BodyB64)
		if read := strings.Contains(string(raw), "Useful text about the product."); read != tc.ok {
			t.Errorf("%s: read %v: %.300s", tc.name, read, raw)
		}
	}
}

// An API that needs a key was asked by the hub. The node formats the answer and does not ask the API again.
func TestLocalHubRelayFormatsTheOfficialAPIAnswerOfTheHub(t *testing.T) {
	const apod = "https://api.nasa.gov/planetary/apod?date=2024-07-04"
	allow := func(*url.URL) error { return nil }
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	crawler := crawl.NewCrawler(relayPageTransport{}, allow, crawl.DefaultUserAgent, log)
	defer func() { _ = crawler.Close() }()
	relay := newLocalHubRelay(crawler, allow, log)
	for path, payload := range map[string]string{"/v1/scrape": `{"url":"` + apod + `"}`, "/v1/extract": `{"urls":["` + apod + `"]}`} {
		res := relay(context.Background(), agent.RelayRequest{
			Method: "POST", Path: path, Headers: map[string]string{"content-type": "application/json"},
			BodyB64: base64.StdEncoding.EncodeToString([]byte(payload)),
			OfficialAPIs: []agent.RelayOfficialAPI{{
				URL: apod, Status: http.StatusOK, ContentType: "application/json",
				Body: `{"date":"2024-07-04","title":"NGC 6188","explanation":"Cosmic sculpture in Ara.","media_type":"image","url":"https://apod.nasa.gov/a.jpg"}`,
			}},
		})
		body, _ := base64.StdEncoding.DecodeString(res.BodyB64)
		if res.Status != http.StatusOK || !strings.Contains(string(body), "Cosmic sculpture") || !strings.Contains(string(body), "nasa-apis") {
			t.Fatalf("%s: status %d, body %.500s", path, res.Status, body)
		}
	}
}

func TestLocalHubRelayIsolatesStatePerController(t *testing.T) {
	const (
		apod     = "https://api.nasa.gov/planetary/apod?date=2024-07-04"
		hubOne   = "https://hub-one.example"
		hubTwo   = "https://hub-two.example"
		hubOneSl = "https://hub-one.example/"
	)
	allow := func(*url.URL) error { return nil }
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	crawler := crawl.NewCrawler(relayPageTransport{}, allow, crawl.DefaultUserAgent, log)
	defer func() { _ = crawler.Close() }()
	relay := newLocalHubRelay(crawler, allow, log)

	for _, user := range []string{"", "user_demo"} {
		// Controller one supplies an OfficialAPIs answer that populates its in-process cache.
		resOne := relay(context.Background(), agent.RelayRequest{
			Method: "POST", Path: "/v1/scrape", UserID: user, ControllerURL: hubOne,
			Headers: map[string]string{"content-type": "application/json"},
			BodyB64: base64.StdEncoding.EncodeToString([]byte(`{"url":"` + apod + `"}`)),
			OfficialAPIs: []agent.RelayOfficialAPI{{
				URL: apod, Status: http.StatusOK, ContentType: "application/json",
				Body: `{"date":"2024-07-04","title":"Controller One","explanation":"Controller one answer.","media_type":"image","url":"https://apod.nasa.gov/a.jpg"}`,
			}},
		})
		bodyOne, _ := base64.StdEncoding.DecodeString(resOne.BodyB64)
		if resOne.Status != http.StatusOK || !strings.Contains(string(bodyOne), "Controller one answer.") {
			t.Fatalf("user=%q controller one initial scrape failed: status=%d body=%.300s", user, resOne.Status, bodyOne)
		}

		// Controller two asks for the same URL with maxAge; it must never receive controller one's cached answer.
		resTwo := relay(context.Background(), agent.RelayRequest{
			Method: "POST", Path: "/v1/scrape", UserID: user, ControllerURL: hubTwo,
			Headers: map[string]string{"content-type": "application/json"},
			BodyB64: base64.StdEncoding.EncodeToString([]byte(`{"url":"` + apod + `","maxAge":3600000}`)),
		})
		bodyTwo, _ := base64.StdEncoding.DecodeString(resTwo.BodyB64)
		if strings.Contains(string(bodyTwo), "Controller one answer.") || strings.Contains(string(bodyTwo), `"cached":true`) {
			t.Fatalf("user=%q controller two received controller one cached state: status=%d body=%.300s", user, resTwo.Status, bodyTwo)
		}

		// Controller one (even with a trailing slash) still hits its own cache.
		resOneRepeat := relay(context.Background(), agent.RelayRequest{
			Method: "POST", Path: "/v1/scrape", UserID: user, ControllerURL: hubOneSl,
			Headers: map[string]string{"content-type": "application/json"},
			BodyB64: base64.StdEncoding.EncodeToString([]byte(`{"url":"` + apod + `","maxAge":3600000}`)),
		})
		bodyOneRepeat, _ := base64.StdEncoding.DecodeString(resOneRepeat.BodyB64)
		if resOneRepeat.Status != http.StatusOK || !strings.Contains(string(bodyOneRepeat), "Controller one answer.") || !strings.Contains(string(bodyOneRepeat), `"cached":true`) {
			t.Fatalf("user=%q controller one repeat expected cache hit: status=%d body=%.300s", user, resOneRepeat.Status, bodyOneRepeat)
		}
	}
}

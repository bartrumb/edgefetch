package hub

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

// recordedPage is one adapter's recorded page, and the error pages that must not pass as content.
type recordedPage struct {
	AdapterID         string `json:"adapterId"`
	Mode              string `json:"mode"`
	InputURL          string `json:"inputUrl"`
	ExpectedFetchURL  string `json:"expectedFetchUrl"`
	MockPayload       string `json:"mockPayload"`
	AllowPageKeyTwins *bool  `json:"allowPageKeyTwins"`
	NegativeCases     []struct {
		Name     string `json:"name"`
		Payload  string `json:"payload"`
		Status   int    `json:"status"`
		FinalURL string `json:"finalUrl"`
		InputURL string `json:"inputUrl"`
	} `json:"negativeCases"`
}

// Recorded pages with so little text that the classifier calls them empty although the adapter read them.
var tooShortToBeActive = map[string]bool{
	"farcaster-hub/profile-page.json": true, "laserfiche-weblink/missing-repository.json": true,
	"public-booking/html.json": true, "square-online/shop-links-only.json": true,
}

// Pages that the named adapter refuses, but that the general extractor can read.
var readWithoutTheAdapter = map[string]bool{"litespeed/default.json article-jsonld-but-no-body": true}

// anySite answers every address with the same reply, as a site whose pages all look like the recorded one. It sends a
// page's first request on to moved when that is set.
type anySite struct {
	status      int
	contentType string
	body        string
	moved       string
	asked       []*http.Request
}

func (s *anySite) RoundTrip(r *http.Request) (*http.Response, error) {
	reply := func(status int, h http.Header, body string) (*http.Response, error) {
		return &http.Response{StatusCode: status, Header: h, Body: io.NopCloser(strings.NewReader(body)), ContentLength: int64(len(body)), Request: r, ProtoMajor: 1, ProtoMinor: 1}, nil
	}
	if r.URL.Path == "/robots.txt" {
		return reply(http.StatusOK, http.Header{"Content-Type": {"text/plain"}}, "User-agent: *\nAllow: /\n")
	}
	s.asked = append(s.asked, r)
	if s.moved != "" && r.URL.String() != s.moved {
		return reply(http.StatusFound, http.Header{"Location": {s.moved}}, "")
	}
	return reply(s.status, http.Header{"Content-Type": {s.contentType}}, s.body)
}

func recordedContentType(payload string, html bool) string {
	head := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(payload, "\ufeff")))
	switch {
	case html, strings.HasPrefix(head, "<!doctype html"), strings.HasPrefix(head, "<html"):
		return "text/html"
	case strings.HasPrefix(head, "{"), strings.HasPrefix(head, "["):
		return "application/json"
	case strings.HasPrefix(head, "<"):
		return "application/xml"
	}
	return "text/plain"
}

// Every recorded page goes through the whole scrape, not only through the adapter: TestAdapterGoldens holds what each
// adapter prints.
func TestScrapeReadsEveryAdaptersRecordedPage(t *testing.T) {
	files, err := filepath.Glob("../extract/adapters/*/*/fixtures/*.json")
	if err != nil || len(files) < 400 {
		t.Fatalf("%d fixtures, %v", len(files), err)
	}
	// Recorded fixtures are historical snapshots whose JobPosting validThrough dates
	// must be evaluated against the snapshot epoch rather than wall-clock time.
	recordedFixtureClock := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for _, file := range files {
		name := filepath.Base(filepath.Dir(filepath.Dir(file))) + "/" + filepath.Base(file)
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		var fx recordedPage
		if err := json.Unmarshal(raw, &fx); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			scrape := func(u string, site *anySite) (map[string]any, int) {
				ctx := t.Context()
				// An API that needs a key is asked by the hub, which sends the answer along.
				twin, _ := extract.ResolveDeclarativeTwinWithOptions(u, extract.DeclarativeResolveOptions{AllowPageKeyTwins: fx.AllowPageKeyTwins})
				if fx.Mode == "twin" && twin != nil && twin.AuthMode == "key" {
					res := crawl.Result{URL: twin.FetchURL, FinalURL: twin.FetchURL, Status: site.status, Outcome: classify.OutcomeOK, ContentType: site.contentType, Body: site.body}
					ctx = WithRelayCaller(ctx, RelayCaller{UserID: "owner", OfficialAPIs: map[string]crawl.Result{twin.FetchURL: res}})
				}
				req := ScrapeRequest{URL: u, NoCache: true, Formats: []any{"markdown", "records"}}
				if fx.AllowPageKeyTwins != nil {
					req.AllowPageKeyTwins = *fx.AllowPageKeyTwins
				}
				return scrapeInternetAt(ctx, t, site, req, recordedFixtureClock)
			}
			twin, _ := extract.ResolveDeclarativeTwinWithOptions(fx.InputURL, extract.DeclarativeResolveOptions{AllowPageKeyTwins: fx.AllowPageKeyTwins})
			site := &anySite{status: http.StatusOK, contentType: recordedContentType(fx.MockPayload, fx.Mode == "html"), body: fx.MockPayload}
			out, status := scrape(fx.InputURL, site)
			want := fx.AdapterID
			if fx.Mode == "twin" && twin != nil {
				want = twin.ID // a twin may have an id of its own, such as neogov-rss
				if want == "gem-ats" {
					want = "gem-board" // answered as a job board
				}
				asked := false
				for _, r := range site.asked {
					asked = asked || sameAddress(r.URL.String(), twin.FetchURL)
				}
				if asked == (twin.AuthMode == "key") {
					t.Errorf("asked for %s: %v", twin.FetchURL, asked)
				}
			}
			if status != http.StatusOK || out["extractorId"] != want {
				t.Errorf("status %d, adapter %v, want %s: %v", status, out["extractorId"], want, out["problem"])
			}
			// A list with no results may be reported either way.
			mayBeEmpty := out["total"] == float64(0) || out["total"] == 0 || tooShortToBeActive[name]
			if state := out["contentState"]; state != "active" && (!mayBeEmpty || state != "empty_shell") {
				t.Errorf("contentState %v", state)
			}
			for _, nc := range fx.NegativeCases {
				if readWithoutTheAdapter[name+" "+nc.Name] {
					continue
				}
				u := nc.InputURL
				if u == "" {
					u = fx.InputURL
				}
				code := nc.Status
				if code == 0 {
					code = http.StatusOK
				}
				out, _ := scrape(u, &anySite{status: code, contentType: recordedContentType(nc.Payload, fx.Mode == "html"), body: nc.Payload, moved: nc.FinalURL})
				if out["ok"] == true && out["contentState"] == "active" {
					t.Errorf("%s: an error page is reported as active", nc.Name)
				}
			}
		})
	}
}

// sameAddress compares the host and the path, with or without percent-encoding.
func sameAddress(a, b string) bool {
	ua, errA := url.Parse(a)
	ub, errB := url.Parse(b)
	return errA == nil && errB == nil && ua.Host == ub.Host && ua.Path == ub.Path
}

func TestScrapeValidThroughExpiryRespectsRouteClock(t *testing.T) {
	body := `<!doctype html><html><head><title>Staff Engineer</title>` +
		`<script type="application/ld+json">{"@context":"https://schema.org","@type":"JobPosting",` +
		`"title":"Staff Engineer","datePosted":"2026-12-01","validThrough":"2026-12-22T23:55:00.000Z",` +
		`"hiringOrganization":{"@type":"Organization","name":"Acme Labs"},` +
		`"jobLocation":{"@type":"Place","address":{"@type":"PostalAddress","addressLocality":"Austin","addressRegion":"TX","addressCountry":"US"}},` +
		`"description":"<p>Design reliable distributed web extraction services and API adapters for production traffic.</p>"}</script>` +
		`</head><body><main><h1>Staff Engineer</h1><p>Design reliable distributed web extraction services and API adapters for production traffic.</p></main></body></html>`
	req := ScrapeRequest{URL: "https://jobs.example.com/roles/staff-engineer", NoCache: true, Formats: []any{"markdown"}}

	// Within the 24-hour grace window after validThrough: still active.
	withinGrace := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	outActive, statusActive := scrapeInternetAt(t.Context(), t, &anySite{status: http.StatusOK, contentType: "text/html", body: body}, req, withinGrace)
	if statusActive != http.StatusOK || outActive["contentState"] != "active" {
		t.Fatalf("within grace: status=%d contentState=%v reason=%v", statusActive, outActive["contentState"], outActive["contentStateReason"])
	}

	// Past the 24-hour grace window after validThrough: closed_posting.
	pastGrace := time.Date(2026, 12, 24, 0, 5, 0, 0, time.UTC)
	outClosed, statusClosed := scrapeInternetAt(t.Context(), t, &anySite{status: http.StatusOK, contentType: "text/html", body: body}, req, pastGrace)
	if statusClosed != http.StatusOK || outClosed["contentState"] != "closed_posting" {
		t.Fatalf("past grace: status=%d contentState=%v reason=%v", statusClosed, outClosed["contentState"], outClosed["contentStateReason"])
	}
}

// TestScrapeConcurrentAdapterLRURace runs 96 distinct adapters (> 64-slot dsl/lazy.go LRU capacity)
// concurrently through ExecuteScrape under `go test -race ./...` so LRU eviction and route dispatch
// stay race-tested on every PR while keeping total -race wall time fast.
func TestScrapeConcurrentAdapterLRURace(t *testing.T) {
	files, err := filepath.Glob("../extract/adapters/*/*/fixtures/default.json")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) < 96 {
		t.Fatalf("expected >= 96 adapter default fixtures, got %d", len(files))
	}
	files = files[:96]
	recordedFixtureClock := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for _, file := range files {
		name := filepath.Base(filepath.Dir(filepath.Dir(file)))
		raw, rErr := os.ReadFile(file)
		if rErr != nil {
			t.Fatal(rErr)
		}
		var fx recordedPage
		if uErr := json.Unmarshal(raw, &fx); uErr != nil {
			t.Fatalf("%s: %v", name, uErr)
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			site := &anySite{status: http.StatusOK, contentType: recordedContentType(fx.MockPayload, fx.Mode == "html"), body: fx.MockPayload}
			twin, _ := extract.ResolveDeclarativeTwinWithOptions(fx.InputURL, extract.DeclarativeResolveOptions{AllowPageKeyTwins: fx.AllowPageKeyTwins})
			if fx.Mode == "twin" && twin != nil && twin.AuthMode == "key" {
				res := crawl.Result{URL: twin.FetchURL, FinalURL: twin.FetchURL, Status: site.status, Outcome: classify.OutcomeOK, ContentType: site.contentType, Body: site.body}
				ctx = WithRelayCaller(ctx, RelayCaller{UserID: "owner", OfficialAPIs: map[string]crawl.Result{twin.FetchURL: res}})
			}
			req := ScrapeRequest{URL: fx.InputURL, NoCache: true, Formats: []any{"markdown"}}
			if fx.AllowPageKeyTwins != nil {
				req.AllowPageKeyTwins = *fx.AllowPageKeyTwins
			}
			out, status := scrapeInternetAt(ctx, t, site, req, recordedFixtureClock)
			if status != http.StatusOK {
				t.Fatalf("status=%d problem=%v", status, out["problem"])
			}
		})
	}
}

package hub

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
)

func fakeTwinFetch(bodies map[string]string, seen *[]string) TwinFetch {
	return func(_ context.Context, call crawl.FetchCall) (crawl.FetchReply, string, error) {
		u := call.Requests[0].URL
		*seen = append(*seen, u)
		if strings.Contains(u, "registry.npmjs.org") && call.Requests[0].SiteDoc != nil {
			return crawl.FetchReply{}, "", errors.New("the README companion needs the raw feed, so the node must not finish it")
		}
		if call.Options.RespectRobots == nil || !*call.Options.RespectRobots {
			return crawl.FetchReply{}, "", nil // twin fetches must stay robots-checked
		}
		body, ok := bodies[u]
		if !ok {
			return crawl.FetchReply{Results: []crawl.Result{{URL: u, Status: http.StatusNotFound, Outcome: classify.Outcome("http_error")}}}, "fake", nil
		}
		return crawl.FetchReply{Results: []crawl.Result{{URL: u, FinalURL: u, Status: http.StatusOK, Outcome: classify.OutcomeOK, Body: body}}}, "fake", nil
	}
}

func TestResolvePreFetchTwinServesAdapterAPI(t *testing.T) {
	// Full packument available: one fetch, README included.
	var seen []string
	fetch := fakeTwinFetch(map[string]string{
		"https://registry.npmjs.org/left-pad": `{"name":"left-pad","dist-tags":{"latest":"1.3.0"},"versions":{"1.3.0":{"name":"left-pad","version":"1.3.0","description":"String left pad","license":"WTFPL"}},"readme":"# left-pad\n\nPads strings on the left."}`,
	}, &seen)
	doc, ok := ResolvePreFetchTwin(context.Background(), "https://www.npmjs.com/package/left-pad", nil, fetch, nil)
	if !ok {
		t.Fatalf("expected npm twin hit (fetched %v)", seen)
	}
	if doc.AdapterID != "npm-registry" || !strings.Contains(doc.Markdown, "1.3.0") || !strings.Contains(doc.Markdown, "Pads strings on the left") {
		t.Fatalf("expected version and README from the packument: %+v", doc)
	}
	if len(seen) != 1 || seen[0] != "https://registry.npmjs.org/left-pad" {
		t.Fatalf("expected a single fetch of the full packument, got %v", seen)
	}

	// Packument unavailable (e.g. over the size cap): retry the adapter's fallbackFetchUrl, the per-version document.
	seen = nil
	fetch = fakeTwinFetch(map[string]string{
		"https://registry.npmjs.org/left-pad/latest": `{"name":"left-pad","version":"1.3.0","description":"String left pad","license":"WTFPL"}`,
	}, &seen)
	doc, ok = ResolvePreFetchTwin(context.Background(), "https://www.npmjs.com/package/left-pad", nil, fetch, nil)
	if !ok || !strings.Contains(doc.Markdown, "1.3.0") || doc.FetchURL != "https://registry.npmjs.org/left-pad/latest" {
		t.Fatalf("expected the per-version fallback to serve the page (fetched %v, doc %+v)", seen, doc)
	}
	if len(seen) != 3 || seen[2] != "https://cdn.jsdelivr.net/npm/left-pad@latest/README.md" {
		t.Fatalf("expected packument, fallback, then the README companion, got %v", seen)
	}
	if strings.Contains(doc.Markdown, "Pads strings") {
		t.Fatalf("a missing companion must leave the fallback doc without a README: %q", doc.Markdown)
	}

	// Fallback hit with the README companion available: Go splices it in as the packument's readme field.
	seen = nil
	fetch = fakeTwinFetch(map[string]string{
		"https://registry.npmjs.org/left-pad/latest":             `{"name":"left-pad","version":"1.3.0","description":"String left pad","license":"WTFPL"}`,
		"https://cdn.jsdelivr.net/npm/left-pad@latest/README.md": "# left-pad\n\nPads strings on the left.",
	}, &seen)
	doc, ok = ResolvePreFetchTwin(context.Background(), "https://www.npmjs.com/package/left-pad", nil, fetch, nil)
	if !ok || !strings.Contains(doc.Markdown, "1.3.0") || !strings.Contains(doc.Markdown, "Pads strings on the left") {
		t.Fatalf("expected per-version metadata plus the jsDelivr README (fetched %v, doc %+v)", seen, doc)
	}

	// Full packument served but its readme is empty (react): the companion fills it, with no fallback fetch.
	seen = nil
	fetch = fakeTwinFetch(map[string]string{
		"https://registry.npmjs.org/left-pad":                    `{"name":"left-pad","dist-tags":{"latest":"1.3.0"},"versions":{"1.3.0":{"name":"left-pad","version":"1.3.0","description":"String left pad"}},"readme":""}`,
		"https://cdn.jsdelivr.net/npm/left-pad@latest/README.md": "# left-pad\n\nPads strings on the left.",
	}, &seen)
	doc, ok = ResolvePreFetchTwin(context.Background(), "https://www.npmjs.com/package/left-pad", nil, fetch, nil)
	if !ok || !strings.Contains(doc.Markdown, "Pads strings on the left") || len(seen) != 2 {
		t.Fatalf("expected packument then companion with the README spliced in (fetched %v, doc %+v)", seen, doc)
	}

	if _, ok := ResolvePreFetchTwin(context.Background(), "https://plain.example.org/page", nil, fetch, nil); ok {
		t.Fatal("a URL without an adapter must not resolve a twin")
	}
	denyAll := func(*url.URL) error { return http.ErrNotSupported }
	if _, ok := ResolvePreFetchTwin(context.Background(), "https://www.npmjs.com/package/left-pad", denyAll, fetch, nil); ok {
		t.Fatal("a twin URL the allow policy rejects must not be fetched")
	}
}

func TestResolvePreFetchTwinRetriesFallbackURL(t *testing.T) {
	var seen []string
	_, _ = ResolvePreFetchTwin(context.Background(), "https://wknd.site/content/wknd/us/en.html", nil, fakeTwinFetch(nil, &seen), nil)
	if len(seen) != 2 || !strings.HasSuffix(seen[0], ".model.json") || !strings.HasSuffix(seen[1], ".infinity.json") {
		t.Fatalf("expected primary then fallbackFetchUrl after a failed primary, got %v", seen)
	}
}

// TestResolvePreFetchTwinOversizedBody: an adapter that allows truncated streams formats the prefix of a body over the
// size cap (NEOGOV feeds reach 13 MB); any other adapter still rejects it.
func TestResolvePreFetchTwinOversizedBody(t *testing.T) {
	oversized := func(body string) TwinFetch {
		return func(_ context.Context, call crawl.FetchCall) (crawl.FetchReply, string, error) {
			u := call.Requests[0].URL
			return crawl.FetchReply{Results: []crawl.Result{{URL: u, FinalURL: u, Status: http.StatusOK, Outcome: classify.OutcomeTooLarge, Truncated: true, Body: body}}}, "fake", nil
		}
	}
	feed := `<?xml version="1.0"?><rss version="2.0"><channel><title>City</title><item><title>Lifeguard</title><link>https://www.governmentjobs.com/careers/seattle/jobs/1-0</link><joblisting:department>Parks</joblisting:department></item><item><title>Cut off mid-it` + "\xe2\x80"
	doc, ok := ResolvePreFetchTwin(context.Background(), "https://www.governmentjobs.com/careers/seattle/rss", nil, oversized(feed), nil)
	if !ok || doc.AdapterID != "neogov-rss" || doc.FetchURL != "https://www.governmentjobs.com/SearchEngine/JobsFeed?agency=seattle" {
		t.Fatalf("expected the feed prefix to be served: ok=%v doc=%+v", ok, doc)
	}
	if !strings.Contains(doc.Markdown, "Lifeguard") || !strings.Contains(doc.Markdown, "Parks") || strings.Contains(doc.Markdown, "Cut off") {
		t.Fatalf("want complete items only, got %q", doc.Markdown)
	}

	packument := `{"name":"left-pad","dist-tags":{"latest":"1.3.0"},"versions":{"1.3.0":{"name":"left-pad","version":"1.3.0"}},"readme":"x"}`
	if doc, ok := ResolvePreFetchTwin(context.Background(), "https://www.npmjs.com/package/left-pad", nil, oversized(packument), nil); ok {
		t.Fatalf("a JSON twin must not be served from a truncated body: %+v", doc)
	}
}

func TestResolvePreFetchTwinCompanionTrustedRedirect(t *testing.T) {
	crateJSON := `{"crate":{"name":"serde","max_stable_version":"1.0.230","description":"Serialization framework","downloads":100},"versions":[{"num":"1.0.230","license":"MIT","rust_version":"1.71","created_at":"2026-12-08T00:00:00Z"}]}`
	readmeHTML := `<p><strong>Serde is a framework for serializing Rust data structures.</strong></p>`

	runWithFinal := func(companionFinal string) (*PreFetchTwinDoc, bool, string, int, int) {
		var companionRedirectsTo string
		primaryRetries, companionRetries := -1, -1
		fetch := func(_ context.Context, call crawl.FetchCall) (crawl.FetchReply, string, error) {
			req := call.Requests[0]
			switch req.URL {
			case "https://crates.io/api/v1/crates/serde":
				primaryRetries = call.Options.Retries
				return crawl.FetchReply{Results: []crawl.Result{{URL: req.URL, FinalURL: req.URL, Status: http.StatusOK, Outcome: classify.OutcomeOK, Body: crateJSON}}}, "fake", nil
			case "https://crates.io/api/v1/crates/serde/1.0.230/readme":
				companionRedirectsTo = req.RedirectsTo
				companionRetries = call.Options.Retries
				return crawl.FetchReply{Results: []crawl.Result{{URL: req.URL, FinalURL: companionFinal, Status: http.StatusOK, Outcome: classify.OutcomeOK, Body: readmeHTML}}}, "fake", nil
			default:
				return crawl.FetchReply{Results: []crawl.Result{{URL: req.URL, Status: http.StatusNotFound, Outcome: classify.OutcomeNotFound}}}, "fake", nil
			}
		}
		doc, ok := ResolvePreFetchTwin(context.Background(), "https://crates.io/crates/serde", nil, fetch, nil)
		return doc, ok, companionRedirectsTo, primaryRetries, companionRetries
	}

	// Trusted subdomain redirect (crates.io -> static.crates.io) must succeed and splice ## README.
	doc, ok, redirectsTo, primaryRetries, companionRetries := runWithFinal("https://static.crates.io/readmes/serde/serde-1.0.230.html")
	if !ok || doc == nil {
		t.Fatalf("expected crates-io twin to succeed: ok=%v doc=%+v", ok, doc)
	}
	if redirectsTo != "crates-io" {
		t.Fatalf("companion RedirectsTo = %q, want %q", redirectsTo, "crates-io")
	}
	if primaryRetries != 1 || companionRetries != 1 {
		t.Fatalf("expected 1 transient retry on GET twin/companion, got primary=%d companion=%d", primaryRetries, companionRetries)
	}
	if !strings.Contains(doc.Markdown, "## README") || !strings.Contains(doc.Markdown, "Serde is a framework for serializing Rust data structures.") {
		t.Fatalf("expected static.crates.io companion README in output:\n%s", doc.Markdown)
	}

	// Untrusted external redirect must be rejected while serving the primary crate doc.
	docBad, okBad, _, _, _ := runWithFinal("https://evil.example.com/readme.html")
	if !okBad || docBad == nil {
		t.Fatalf("expected primary crates-io doc even when companion redirect is untrusted")
	}
	if strings.Contains(docBad.Markdown, "## README") || strings.Contains(docBad.Markdown, "Serde is a framework") {
		t.Fatalf("untrusted companion redirect must not splice README:\n%s", docBad.Markdown)
	}
}

package hub

import (
	"context"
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
	if len(seen) != 2 {
		t.Fatalf("expected packument then fallback, got %v", seen)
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

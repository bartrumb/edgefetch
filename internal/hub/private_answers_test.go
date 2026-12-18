package hub

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/crawl"
)

// A page read with the caller's own header is theirs, whichever way the answer was made.
func TestCallerHeadersMakeEveryAnswerPrivate(t *testing.T) {
	const commit = "0123456789abcdef0123456789abcdef01234567"
	for u, sites := range map[string]internet{
		"https://boards.greenhouse.io/acme/jobs/12345": {
			"boards-api.greenhouse.io/v1/boards/acme/jobs/12345": page("application/json",
				`{"id":12345,"title":"Staff Engineer","absolute_url":"https://boards.greenhouse.io/acme/jobs/12345","location":{"name":"Remote"},"content":"<p>Build resilient systems.</p>"}`),
		},
		"https://github.com/octo/repo/blob/main/README.md": {
			"raw.githubusercontent.com/octo/repo/main/README.md": page("text/plain", "# Octo Repo\n\nThe contents of the README."),
		},
		"https://github.com/octo/repo/commit/" + commit: {
			"github.com/octo/repo/commit/" + commit + ".patch": page("text/plain",
				"From "+commit+" Mon Sep 17 00:00:00 2001\nFrom: A <a@example.com>\nSubject: [PATCH] Fix\n\n---\n README.md | 1 +\n 1 file changed, 1 insertion(+)\n\ndiff --git a/README.md b/README.md\n--- a/README.md\n+++ b/README.md\n@@ -0,0 +1 @@\n+Fixed.\n"),
		},
		"https://docs.example.com/data.json": {"docs.example.com/data.json": page("application/json", `{"plan":"gold"}`)},
	} {
		out, status := scrapeInternet(t, sites, ScrapeRequest{URL: u, Headers: map[string]any{"X-Region": "north"}})
		if status != http.StatusOK || out["visibility"] != "private" {
			t.Errorf("%s: status %d: %s", u, status, toJSONText(t, out))
		}
	}
}

// The caller's own Accept-Language wins over the one that belongs to a country, and is sent once.
func TestCallerLanguageHeaderIsSentOnce(t *testing.T) {
	var got http.Header
	_, status := scrapeInternet(t, internet{"docs.example.com/a": func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		page("text/html", "<html><body><main><p>Hola a todos.</p></main></body></html>")(w, r)
	}}, ScrapeRequest{
		URL:      "https://docs.example.com/a",
		Headers:  map[string]any{"accept-language": "es-ES", "x-region": "north", "accept": "text/plain"},
		Location: map[string]any{"languages": []any{"en-US"}},
	})
	if status != http.StatusOK {
		t.Fatalf("status %d", status)
	}
	for name, want := range map[string]string{"Accept-Language": "es-ES", "X-Region": "north", "Accept": "text/plain"} {
		if v := got.Values(name); len(v) != 1 || v[0] != want {
			t.Errorf("%s: %q", name, v)
		}
	}
}

// Both scrape routes say how long the site asked to wait.
func TestScrapeRoutesPassOnRetryAfter(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	busy := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "120")
		w.WriteHeader(http.StatusTooManyRequests)
	}
	c := crawl.NewCrawler(internet{"v1.example.com/item": busy, "v2.example.com/item": busy}, crawl.PublicHTTPS, crawl.DefaultUserAgent, log)
	defer func() { _ = c.Close() }()
	h := NewRouteHandler(RouteDeps{
		DispatchFetch: func(ctx context.Context, call crawl.FetchCall, _, _ string, hdr http.Header) (crawl.FetchReply, string, int, error) {
			return crawl.ExecuteCallWithTrace(ctx, c, call, hdr, log, nil), "agent:n", http.StatusOK, nil
		},
	})
	for _, v := range []string{"v1", "v2"} {
		path := "/" + v + "/scrape"
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"url":"https://`+v+`.example.com/item"}`)))
		if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") != "120" {
			t.Errorf("%s: status %d, Retry-After %q", path, w.Code, w.Header().Get("Retry-After"))
		}
	}
}

// An address inside a network is refused before anything is read, also when it is one of several.
func TestExtractRefusesPrivateAddresses(t *testing.T) {
	h := NewRouteHandler(RouteDeps{AllowURL: crawl.PublicHTTPS, DispatchFetch: func(_ context.Context, call crawl.FetchCall, _, _ string, _ http.Header) (crawl.FetchReply, string, int, error) {
		t.Errorf("read %v", call.Requests)
		return crawl.FetchReply{}, "", http.StatusOK, nil
	}})
	for _, u := range []string{"http://127.0.0.1/private", "https://169.254.169.254/latest", "https://localhost/x"} {
		out, _, status := h.ExecuteExtract(t.Context(), map[string]any{"urls": []any{"https://docs.example.com/a", u}}, http.Header{}, "owner")
		if status != http.StatusBadRequest || out["error"] != "invalid_urls" {
			t.Errorf("%s: status %d, %v", u, status, out)
		}
	}
}

// A browser action cannot leave the public web either, and nothing is done before it is refused.
func TestInteractRefusesPrivateAddresses(t *testing.T) {
	rte, seen := interactTestEnv(t, "")
	for _, u := range []string{"http://127.0.0.1/", "https://127.0.0.1/", "https://169.254.169.254/latest/meta-data/", "https://[::1]/", "ftp://example.com/"} {
		for want, payload := range map[string]map[string]any{
			"invalid_url":    {"url": u},
			"invalid_action": {"url": "https://example.com/", "actions": []any{map[string]any{"type": "click", "selector": "a"}, map[string]any{"type": " Navigate ", "url": u}}},
		} {
			out, _, status := rte.handler.ExecuteInteract(t.Context(), payload, http.Header{}, "bob")
			if status != http.StatusBadRequest || out["error"] != want || out["visibility"] != "private" {
				t.Errorf("%s to %s: status %d, %v", want, u, status, out)
			}
		}
	}
	if len(*seen) != 0 {
		t.Errorf("read %v", *seen)
	}
}

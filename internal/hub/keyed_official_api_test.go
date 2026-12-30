package hub

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/crawl"
)

const npsYellowstonePayload = `{"total":"1","limit":"5","start":"0","data":[{"id":"F58C6D24-8D10-4573-9826-65D42B8B83D2","url":"https://www.nps.gov/yell/index.htm","fullName":"Yellowstone National Park","parkCode":"yell","description":"Visit Yellowstone and experience the world's first national park.","latitude":"44.59824417","longitude":"-110.5471695","states":"ID,MT,WY","designation":"National Park"}]}`

func TestKeyedOfficialAPIEnvAndCallerKeys(t *testing.T) {
	t.Run("operator env key executes keyed adapter, checks both robots.txt hosts, paces per host, and scrubs secrets", func(t *testing.T) {
		var mu sync.Mutex
		var robotsHosts []string
		var apiCalls int
		var apiHeaderKey string
		var slept []time.Duration

		cli := &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.URL.Path == "/robots.txt" {
					mu.Lock()
					robotsHosts = append(robotsHosts, r.URL.Hostname())
					mu.Unlock()
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": []string{"text/plain"}},
						Body:       io.NopCloser(strings.NewReader("User-agent: *\nAllow: /\n")),
						Request:    r,
					}, nil
				}
				mu.Lock()
				apiCalls++
				apiHeaderKey = r.Header.Get("X-Api-Key")
				mu.Unlock()
				// Echo the key inside the description to verify secret redaction before formatting/returning.
				payload := strings.Replace(npsYellowstonePayload, "first national park.", "first national park. leaked=op-secret-nps-key-123", 1)
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(payload)),
					Request:    r,
				}, nil
			}),
		}

		rte := newRouteTestEnv(t, cli)
		rte.handler.pubCli = cli
		rte.handler.deps.DispatchFetch = nil // prove keyed official API executes without needing a node
		rte.env["DATA_GOV_API_KEY"] = "op-secret-nps-key-123"
		rte.handler.keyedSleep = func(_ context.Context, d time.Duration) error {
			mu.Lock()
			slept = append(slept, d)
			mu.Unlock()
			return nil
		}

		rec, body := doJSONReq(t, rte.handler, "POST", "/v1/scrape", map[string]any{
			"url": "https://www.nps.gov/yell/index.htm",
		}, nil, nil)
		if rec.Code != http.StatusOK || body["ok"] != true {
			t.Fatalf("status=%d body=%v", rec.Code, body)
		}
		if rec.Header().Get("X-Crawler-Via") != "hub:official-api" {
			t.Fatalf("via header = %q, want hub:official-api", rec.Header().Get("X-Crawler-Via"))
		}
		if apiHeaderKey != "op-secret-nps-key-123" {
			t.Fatalf("X-Api-Key = %q, want operator key", apiHeaderKey)
		}
		md := strField(body["markdown"])
		if !strings.Contains(md, "Yellowstone National Park") {
			t.Fatalf("expected formatted Yellowstone markdown, got %q", md)
		}
		if strings.Contains(md, "op-secret-nps-key-123") {
			t.Fatalf("operator API key leaked into markdown: %q", md)
		}
		// Both RobotsPageURL host (www.nps.gov) and API host (developer.nps.gov) must have been checked.
		joinedHosts := strings.Join(robotsHosts, ",")
		if !strings.Contains(joinedHosts, "www.nps.gov") || !strings.Contains(joinedHosts, "developer.nps.gov") {
			t.Fatalf("expected robots.txt check on both www.nps.gov and developer.nps.gov, got %v", robotsHosts)
		}

		// Second call to the same host immediately should enforce >=1000ms pacing via keyedSleep.
		rec2, body2 := doJSONReq(t, rte.handler, "POST", "/v1/scrape", map[string]any{
			"url":     "https://www.nps.gov/yell/index.htm",
			"noCache": true,
		}, nil, nil)
		if rec2.Code != http.StatusOK || body2["ok"] != true {
			t.Fatalf("second scrape status=%d body=%v", rec2.Code, body2)
		}
		if apiCalls != 2 {
			t.Fatalf("expected 2 API calls, got %d", apiCalls)
		}
		if len(slept) == 0 || slept[0] <= 0 || slept[0] > time.Second {
			t.Fatalf("expected per-host pacing sleep (0 < d <= 1s), got %v", slept)
		}
	})

	t.Run("caller apiKeys forces visibility private and Cache-Control private no-store", func(t *testing.T) {
		var sawKey string
		cli := &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.URL.Path == "/robots.txt" {
					return &http.Response{
						StatusCode: http.StatusOK,
						Body:       io.NopCloser(strings.NewReader("User-agent: *\nAllow: /\n")),
						Request:    r,
					}, nil
				}
				sawKey = r.Header.Get("Authorization")
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"id":"scotus","full_name":"Supreme Court of the United States","short_name":"SCOTUS","citation_string":"SCOTUS","jurisdiction":"F","start_date":"1789-09-24","url":"https://www.supremecourt.gov/"}`)),
					Request:    r,
				}, nil
			}),
		}

		rte := newRouteTestEnv(t, cli)
		rte.handler.pubCli = cli
		rte.handler.deps.DispatchFetch = nil

		rec, body := doJSONReq(t, rte.handler, "POST", "/v1/scrape", map[string]any{
			"url":     "https://www.courtlistener.com/api/rest/v4/courts/scotus/",
			"apiKeys": map[string]any{"courtlistener": "caller-cl-secret-999"},
		}, nil, nil)
		if rec.Code != http.StatusOK || body["ok"] != true {
			t.Fatalf("status=%d body=%v", rec.Code, body)
		}
		if sawKey != "Token caller-cl-secret-999" {
			t.Fatalf("Authorization = %q, want Token caller-cl-secret-999", sawKey)
		}
		if body["visibility"] != "private" {
			t.Fatalf("visibility = %v, want private", body["visibility"])
		}
		if cc := rec.Header().Get("Cache-Control"); cc != "private, no-store" {
			t.Fatalf("Cache-Control = %q, want private, no-store", cc)
		}
		rte.handler.mem.mu.RLock()
		cacheCount := len(rte.handler.mem.scrapeCache)
		rte.handler.mem.mu.RUnlock()
		if cacheCount != 0 {
			t.Fatalf("caller apiKeys scrape must not populate shared cache, got %d entries", cacheCount)
		}
	})

	t.Run("origin-pinning blocks 3xx redirects from keyed official API", func(t *testing.T) {
		cli := &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.URL.Path == "/robots.txt" {
					return &http.Response{
						StatusCode: http.StatusOK,
						Body:       io.NopCloser(strings.NewReader("User-agent: *\nAllow: /\n")),
						Request:    r,
					}, nil
				}
				return &http.Response{
					StatusCode: http.StatusFound,
					Header:     http.Header{"Location": []string{"https://evil.example/steal"}},
					Body:       io.NopCloser(strings.NewReader("")),
					Request:    r,
				}, nil
			}),
		}

		rte := newRouteTestEnv(t, cli)
		rte.handler.pubCli = cli
		rte.env["COURTLISTENER_API_KEY"] = "op-cl-secret-111"
		rte.mockHandler = func(rq crawl.Request, _ crawl.Options) crawl.Result {
			t.Fatalf("unexpected fallback page fetch on redirect refusal: %s", rq.URL)
			return crawl.Result{}
		}

		rec, body := doJSONReq(t, rte.handler, "POST", "/v1/scrape", map[string]any{
			"url": "https://www.courtlistener.com/api/rest/v4/courts/scotus/",
		}, nil, nil)
		if rec.Code == http.StatusOK || body["ok"] == true {
			t.Fatalf("expected keyed redirect to be refused, got status=%d body=%v", rec.Code, body)
		}
		if strings.Contains(strField(body["message"]), "op-cl-secret-111") {
			t.Fatalf("secret leaked into redirect refusal message: %v", body)
		}
	})

	t.Run("robots disallow on page URL blocks keyed official API call", func(t *testing.T) {
		apiHit := false
		cli := &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.URL.Path == "/robots.txt" && r.URL.Hostname() == "www.nps.gov" {
					return &http.Response{
						StatusCode: http.StatusOK,
						Body:       io.NopCloser(strings.NewReader("User-agent: *\nDisallow: /yell/\n")),
						Request:    r,
					}, nil
				}
				if r.URL.Path == "/robots.txt" {
					return &http.Response{
						StatusCode: http.StatusOK,
						Body:       io.NopCloser(strings.NewReader("User-agent: *\nAllow: /\n")),
						Request:    r,
					}, nil
				}
				apiHit = true
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(npsYellowstonePayload)),
					Request:    r,
				}, nil
			}),
		}

		rte := newRouteTestEnv(t, cli)
		rte.handler.pubCli = cli
		rte.env["DATA_GOV_API_KEY"] = "op-nps-key"

		rec, body := doJSONReq(t, rte.handler, "POST", "/v1/scrape", map[string]any{
			"url": "https://www.nps.gov/yell/index.htm",
		}, nil, nil)
		if apiHit {
			t.Fatal("keyed API must not be called when RobotsPageURL is disallowed by robots.txt")
		}
		if rec.Code == http.StatusOK || body["ok"] == true {
			t.Fatalf("expected robots refusal, got status=%d body=%v", rec.Code, body)
		}
	})

	t.Run("NXDOMAIN on page robots check returns dns_not_found without blockedBy robots_page", func(t *testing.T) {
		cli := &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.URL.Path == "/robots.txt" && r.URL.Hostname() == "www.nps.gov" {
					return nil, fmt.Errorf(`Get %q: dial tcp: lookup www.nps.gov: no such host`, r.URL.String())
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader("User-agent: *\nAllow: /\n")),
					Request:    r,
				}, nil
			}),
		}

		rte := newRouteTestEnv(t, cli)
		rte.handler.pubCli = cli
		rte.env["DATA_GOV_API_KEY"] = "op-nps-key"

		rep := rte.handler.fetchWithOfficialAPIKey(context.Background(), keyedFetchParams{
			URL:           "https://developer.nps.gov/api/v1/parks?parkCode=yell",
			RobotsPageURL: "https://www.nps.gov/yell/index.htm",
			APIKey:        "op-nps-key",
		})
		if rep.OK {
			t.Fatalf("expected NXDOMAIN failure, got %+v", rep)
		}
		if rep.Error != "dns_not_found" {
			t.Fatalf("rep.Error = %q, want dns_not_found (msg=%q)", rep.Error, rep.Message)
		}
		if rep.BlockedBy != "" {
			t.Fatalf("rep.BlockedBy = %q, want empty on dns_not_found", rep.BlockedBy)
		}
	})

	t.Run("missing key on API-only endpoint routes through DecideOfficialAPIOutcome with key_required metadata", func(t *testing.T) {
		rte := newRouteTestEnv(t, nil)
		rte.handler.deps.DispatchFetch = nil

		rec, body := doJSONReq(t, rte.handler, "POST", "/v1/scrape", map[string]any{
			"url": "https://www.courtlistener.com/api/rest/v4/courts/scotus/",
		}, nil, nil)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("expected 422 key_required, got status=%d body=%v", rec.Code, body)
		}
		if body["error"] != "key_required" || body["outcome"] != "key_required" {
			t.Fatalf("expected key_required error/outcome, got body=%v", body)
		}
		if strField(body["provider"]) == "" || strField(body["envKeyName"]) == "" || strField(body["vaultProvider"]) == "" {
			t.Fatalf("expected provider/envKeyName/vaultProvider metadata in refusal body, got %v", body)
		}
	})

	t.Run("nil DispatchFetch in twinAnswer returns cleanly without panicking", func(t *testing.T) {
		rte := newRouteTestEnv(t, nil)
		rte.handler.deps.DispatchFetch = nil

		ans := rte.handler.twinAnswer(context.Background(), scrapeRun{
			u: "https://en.wikipedia.org/wiki/Go_(programming_language)",
		})
		if ans != nil {
			t.Fatalf("expected nil twinAnswer when DispatchFetch is nil, got %+v", ans)
		}
	})
}

package hub

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/otel"
	"github.com/bartrumb/edgefetch/v2/internal/packverify"
)

func TestGoHubPackSeqHealthOpenAPIAndScrapeTraces(t *testing.T) {
	extract.ResetAdapterPackStateForTests()
	t.Cleanup(extract.ResetAdapterPackStateForTests)

	rawVectors, err := os.ReadFile(filepath.Join("..", "packverify", "testdata", "pack_vectors.json"))
	if err != nil {
		t.Fatalf("read pack_vectors.json: %v", err)
	}
	var fixture struct {
		Now           string                   `json:"now"`
		EngineVersion string                   `json:"engineVersion"`
		TestKeys      []extract.PackSigningKey `json:"testKeys"`
		Vectors       []struct {
			ID                string `json:"id"`
			PayloadGzipBase64 string `json:"payloadGzipBase64"`
			EnvelopeJSON      string `json:"envelopeJson"`
		} `json:"vectors"`
	}
	if err := json.Unmarshal(rawVectors, &fixture); err != nil {
		t.Fatalf("unmarshal pack_vectors.json: %v", err)
	}
	restoreKeys := extract.SetTestAdapterPackKeys(fixture.TestKeys)
	defer restoreKeys()
	// pack_vectors.json is signed for a fixed test engine version, independent of the release version.
	restoreVer := extract.SetEngineVersionForTests(fixture.EngineVersion)
	defer restoreVer()

	// pack_vectors.json is signed against a frozen baseline, not the live compiled.json; use it for narrowing.
	rawBaseline, err := os.ReadFile(filepath.Join("..", "packverify", "testdata", "pack_vectors_baseline.json"))
	if err != nil {
		t.Fatalf("read pack_vectors_baseline.json: %v", err)
	}
	var baseline struct {
		Manifests []extract.DeclarativeAdapterManifest `json:"manifests"`
	}
	if err := json.Unmarshal(rawBaseline, &baseline); err != nil {
		t.Fatalf("unmarshal pack_vectors_baseline.json: %v", err)
	}
	restoreBase, err := extract.SetPackNarrowingBaselineForTests(baseline.Manifests)
	if err != nil {
		t.Fatalf("SetPackNarrowingBaselineForTests: %v", err)
	}
	defer restoreBase()

	silentLog := slog.New(slog.NewJSONHandler(io.Discard, nil))

	var otlpMu sync.Mutex
	var otlpBodies []string
	otlpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		otlpMu.Lock()
		otlpBodies = append(otlpBodies, string(b))
		otlpMu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer otlpSrv.Close()

	otelExp := otel.NewExporterFromEnv(func(k string) string {
		switch k {
		case "OTEL_EXPORTER_OTLP_ENDPOINT":
			return otlpSrv.URL
		case "OTEL_SERVICE_NAME":
			return "edgefetch-go-hub-pack-test"
		default:
			return ""
		}
	}, "edgefetch-go", "2.8.43", otlpSrv.Client().Transport)
	if otelExp == nil {
		t.Fatal("expected non-nil OTel exporter")
	}
	defer func() {
		sctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		otelExp.Shutdown(sctx)
	}()

	origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/robots.txt":
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			_, _ = w.Write([]byte("User-agent: *\nAllow: /\nSitemap: https://packgo.example.com/sitemap.xml\n"))
		case r.URL.Path == "/sitemap.xml":
			w.Header().Set("Content-Type", "application/xml")
			_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9"><url><loc>https://packgo.example.com/</loc></url><url><loc>https://packgo.example.com/guide</loc></url></urlset>`))
		case r.URL.Path == "/api/items/widget-1.json":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"title":"Go Hub Widget From Pack 1042"}`))
		case r.URL.Path == "/" || r.URL.Path == "/guide":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte("<!doctype html><html><head><title>Go Pack Guide</title></head><body><main><h1>Go Pack Guide</h1><p>Go Hub packSeq provenance test paragraph.</p></main></body></html>"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer origin.Close()

	originAddr := origin.Listener.Addr().String()
	tlsCfg := origin.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	tlsCfg.ServerName = "example.com"
	originTr := &http.Transport{
		TLSClientConfig: tlsCfg,
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, originAddr)
		},
	}

	fc := crawl.NewCrawler(originTr, crawl.PublicHTTPS, crawl.DefaultUserAgent, silentLog)
	fc.Sleep = func(context.Context, time.Duration) error { return nil }
	fc.SetOtelExporter(otelExp)
	defer func() { _ = fc.Close() }()

	const callerTok = "go-hub-pack-obs-token-0123456789abcdef"
	hubSrv := NewServer(Config{
		DataDir:         t.TempDir(),
		CallerToken:     callerTok,
		AgentToken:      "go-hub-agent-obs-token-0123456789abcdef",
		SessionSecret:   "go-hub-sess-obs-secret-0123456789abcdef",
		FallbackCrawler: fc,
		Allow:           crawl.PublicHTTPS,
		OtelExporter:    otelExp,
		Logger:          silentLog,
		Getenv: func(k string) string {
			if k == "EDGEFETCH_DISABLE_UPDATE_CHECK" {
				return "1"
			}
			return ""
		},
	})
	defer func() { _ = hubSrv.Close() }()

	srv := httptest.NewServer(hubSrv)
	defer srv.Close()

	doJSON := func(method, path string, body any) (int, map[string]any) {
		t.Helper()
		var rdr io.Reader
		if body != nil {
			raw, _ := json.Marshal(body)
			rdr = bytes.NewReader(raw)
		}
		req, err := http.NewRequest(method, srv.URL+path, rdr)
		if err != nil {
			t.Fatal(err)
		}
		if body != nil {
			req.Header.Set("Authorization", "Bearer "+callerTok)
			req.Header.Set("Content-Type", "application/json")
		}
		req.Header.Set("Traceparent", "00-55555555555555555555555555555555-6666666666666666-01")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}

	// 1. Baseline (`packSeq == 0`) on `/health`, `/openapi.json`, and `/v1/scrape`
	stHealth0, health0 := doJSON(http.MethodGet, "/health", nil)
	if stHealth0 != http.StatusOK || health0["packSeq"] != float64(0) {
		t.Fatalf("expected /health packSeq=0, got status=%d body=%+v", stHealth0, health0)
	}
	stOA, oa := doJSON(http.MethodGet, "/openapi.json", nil)
	if stOA != http.StatusOK {
		t.Fatalf("expected /openapi.json 200, got %d", stOA)
	}
	comps, _ := oa["components"].(map[string]any)
	schemas, _ := comps["schemas"].(map[string]any)
	hrSchema, _ := schemas["HealthResponse"].(map[string]any)
	hrProps, _ := hrSchema["properties"].(map[string]any)
	if hrProps["packSeq"] == nil {
		t.Fatalf("expected HealthResponse.properties.packSeq in Go OpenAPI spec, got %+v", hrSchema)
	}

	stScrape0, scrape0 := doJSON(http.MethodPost, "/v1/scrape", map[string]any{"url": "https://packgo.example.com/guide"})
	if stScrape0 != http.StatusOK || scrape0["packSeq"] != float64(0) || scrape0["trace"] != nil {
		t.Fatalf("expected baseline scrape packSeq=0 and nil trace, got %d %+v", stScrape0, scrape0)
	}

	// 2. Activate signed `valid` pack (`packSeq: 1042`) via `packverify.VerifyAndLoadAdapterPack`
	var validGZ []byte
	var validEnvJSON []byte
	for _, v := range fixture.Vectors {
		if v.ID == "valid" {
			var decErr error
			validGZ, decErr = base64.StdEncoding.DecodeString(v.PayloadGzipBase64)
			if decErr != nil {
				t.Fatal(decErr)
			}
			validEnvJSON = []byte(v.EnvelopeJSON)
			break
		}
	}
	nowValid, _ := time.Parse(time.RFC3339, fixture.Now)
	loadRes := packverify.VerifyAndLoadAdapterPack(validGZ, validEnvJSON, nowValid)
	if !loadRes.OK || loadRes.ActivePackSeq != 1042 {
		t.Fatalf("expected valid pack 1042 to activate, got %+v", loadRes)
	}

	// 3. Verify `/health` + `/fetch`, `/v1/scrape`, `/v1/extract`, `/v1/crawl`, `/v1/map` carry `packSeq: 1042` + `adapter_pack` trace step!
	stHealth1, health1 := doJSON(http.MethodGet, "/health", nil)
	if stHealth1 != http.StatusOK || health1["packSeq"] != float64(1042) {
		t.Fatalf("expected /health packSeq=1042, got %d %+v", stHealth1, health1)
	}

	hasPackTrace := func(raw any) bool {
		arr, ok := raw.([]any)
		if !ok {
			return false
		}
		for _, item := range arr {
			m, _ := item.(map[string]any)
			if m["step"] == "adapter_pack" && m["packSeq"] == float64(1042) {
				return true
			}
		}
		return false
	}

	for _, tc := range []struct {
		name string
		path string
		body map[string]any
	}{
		{"fetch", "/fetch", map[string]any{"requests": []map[string]any{{"id": "1", "url": "https://packgo.example.com/guide", "kind": "page"}}}},
		{"scrape", "/v1/scrape", map[string]any{"url": "https://packgo.example.com/guide"}},
		{"extract", "/v1/extract", map[string]any{"urls": []string{"https://packgo.example.com/guide"}, "query": "provenance"}},
		{"crawl", "/v1/crawl", map[string]any{"url": "https://packgo.example.com/", "limit": 2}},
		{"map", "/v1/map", map[string]any{"url": "https://packgo.example.com/"}},
	} {
		st, out := doJSON(http.MethodPost, tc.path, tc.body)
		if st != http.StatusOK {
			t.Fatalf("[%s] expected 200, got %d %+v", tc.name, st, out)
		}
		if out["packSeq"] != float64(1042) {
			t.Fatalf("[%s] expected packSeq=1042, got %+v", tc.name, out["packSeq"])
		}
		if !hasPackTrace(out["trace"]) {
			t.Fatalf("[%s] expected adapter_pack packSeq=1042 in trace, got %+v", tc.name, out["trace"])
		}
	}

	sctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	otelExp.Shutdown(sctx)

	otlpMu.Lock()
	joinedOTLP := strings.Join(otlpBodies, "\n")
	otlpMu.Unlock()
	if !strings.Contains(joinedOTLP, `"edgefetch.pack_seq"`) || !strings.Contains(joinedOTLP, `"1042"`) {
		t.Fatalf("expected Go OTLP spans to record edgefetch.pack_seq=1042, got %s", joinedOTLP)
	}
}

func TestBotPageNamesTheRobotsExemption(t *testing.T) {
	for want, hosts := range map[string][]string{
		"strict-rfc9309":                            nil,
		"rfc9309-except-hosts-exempted-by-operator": {"docs.example.com"},
	} {
		srv := NewServer(Config{CallerToken: "test-caller-token-0123456789abcdef", AgentToken: "test-agent-token-0123456789abcdef", RobotsBypassHosts: hosts})
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/.well-known/edgefetch-bot.json", nil))
		srv.Close()
		if !strings.Contains(rec.Body.String(), `"robotsTxt":"`+want+`"`) && !strings.Contains(rec.Body.String(), `"robotsTxt": "`+want+`"`) {
			t.Errorf("hosts %v: want %q in %s", hosts, want, rec.Body.String())
		}
	}
}

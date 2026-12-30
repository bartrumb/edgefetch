package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/bartrumb/edgefetch/v2/internal/agent"
	"github.com/bartrumb/edgefetch/v2/internal/artifactsearch"
	"github.com/bartrumb/edgefetch/v2/internal/browser"
	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
	"github.com/bartrumb/edgefetch/v2/internal/errorreport"
	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/fetchtool"
	"github.com/bartrumb/edgefetch/v2/internal/hub"
	"github.com/bartrumb/edgefetch/v2/internal/otel"
	"github.com/bartrumb/edgefetch/v2/internal/passages"
)

// runMCPStdio implements a zero-daemon, zero-port, zero-token Model Context Protocol (MCP) server over stdin/stdout
// (`{"command": "edgefetch", "args": ["mcp"]}`) for Claude Desktop, Cursor, VS Code, Windsurf, Zed, and LM Studio.
func runMCPStdio(ctx context.Context, stdin io.Reader, stdout, stderr io.Writer, deps cliDeps) int {
	if deps.getenv == nil {
		deps.getenv = os.Getenv
	}
	if err := deps.resolveProxy(""); err != nil {
		_, _ = fmt.Fprintf(stderr, "edgefetch mcp: %v\n", err)
		return 2
	}
	if deps.transport == nil {
		tr := newCrawlTransport(60*time.Second, 2)
		configureOriginHTTPProtocol(tr, originHTTP2Enabled(deps.getenv))
		applyEgressProxy(tr, deps.proxy, false, nil)
		deps.transport = tr
	}
	if deps.allow == nil {
		deps.allow = crawl.PublicHTTPS
	}

	ua := cliUserAgent(deps.getenv)

	// Never log to stdout in stdio MCP mode; stdout belongs strictly to newline-delimited JSON-RPC 2.0 frames.
	silentLog := slog.New(slog.NewJSONHandler(io.Discard, nil))
	crawler := crawl.NewCrawler(deps.transport, deps.allow, ua, silentLog)
	attachBrowserEgress(crawler, deps.proxy)
	crawler.SetDisableInteractJS(resolveDisableInteractJS(deps.getenv, nil))
	otelExp := otel.NewExporterFromEnv(deps.getenv, "edgefetch-mcp-stdio", agent.Version, newHubTransport())
	crawler.SetOtelExporter(otelExp)
	defer func() { _ = crawler.Close() }()

	scanner := bufio.NewScanner(stdin)
	scanner.Buffer(make([]byte, 64<<10), 2<<20)
	artifacts := newLocalArtifactStore(localArtifactMaxBytes)

	writeRPC := func(obj map[string]any) {
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(obj); err != nil {
			return
		}
		_, _ = stdout.Write(buf.Bytes())
	}

	for scanner.Scan() {
		if ctx.Err() != nil {
			return 0
		}
		rawLine := strings.TrimSpace(scanner.Text())
		if rawLine == "" {
			continue
		}

		var req struct {
			JSONRPC string          `json:"jsonrpc"`
			ID      any             `json:"id"`
			Method  string          `json:"method"`
			Params  json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal([]byte(rawLine), &req); err != nil {
			writeRPC(map[string]any{
				"jsonrpc": "2.0",
				"id":      nil,
				"error":   map[string]any{"code": -32700, "message": "Parse error"},
			})
			continue
		}

		// JSON-RPC notifications (no id or notifications/*) produce zero output frames.
		if strings.HasPrefix(req.Method, "notifications/") || req.ID == nil {
			continue
		}

		switch req.Method {
		case "ping":
			writeRPC(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{}})

		case "initialize":
			var initParams struct {
				ProtocolVersion string `json:"protocolVersion"`
			}
			_ = json.Unmarshal(req.Params, &initParams)
			proto := "2025-03-26"
			if initParams.ProtocolVersion == "2024-11-05" || initParams.ProtocolVersion == "2025-06-18" || initParams.ProtocolVersion == "2025-11-25" {
				proto = initParams.ProtocolVersion
			}
			writeRPC(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"protocolVersion": proto,
					"capabilities":    map[string]any{"tools": map[string]any{}},
					"serverInfo":      map[string]any{"name": "edgefetch-local", "version": agent.Version},
				},
			})

		case "tools/list":
			writeRPC(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"tools": []map[string]any{
						{
							"name":        "scrape",
							"description": "Polite HTTP/1.1 + optional OS Chrome/Edge JS-rendered scrape of a public HTTPS URL into clean GFM Markdown.",
							"inputSchema": map[string]any{
								"type":     "object",
								"required": []string{"url"},
								"properties": map[string]any{
									"url":      map[string]any{"type": "string", "description": "Public https:// URL to scrape"},
									"render":   map[string]any{"type": "boolean", "description": "Render JS using local headless Chrome/Edge/Chromium"},
									"query":    map[string]any{"type": "string", "description": "Optional BM25 passage filter query"},
									"maxChars": map[string]any{"type": "integer", "description": "Optional Markdown character limit"},
								},
							},
						},
						{
							"name":        "fetch_url",
							"description": "Low-level HTTP/1.1 fetch returning status, httptrace phase timings, headers, and extracted metadata.",
							"inputSchema": map[string]any{
								"type":     "object",
								"required": []string{"url"},
								"properties": map[string]any{
									"url":           map[string]any{"type": "string"},
									"kind":          map[string]any{"type": "string", "enum": []string{"page", "text", "json", "feed", "scrape", "render", "pdf"}},
									"accept":        map[string]any{"type": "string"},
									"includeBody":   map[string]any{"type": "boolean", "default": true},
									"allowLarge":    map[string]any{"type": "boolean", "default": false},
									"maxChars":      map[string]any{"type": "integer"},
									"maxBytes":      map[string]any{"type": "integer"},
									"respectRobots": map[string]any{"type": "boolean", "default": true},
								},
							},
						},
						{
							"name":        "fetch_batch",
							"description": "Politely fetch up to 25 public HTTPS URLs with per-host serialization, positive jitter, and robots.txt checks.",
							"inputSchema": map[string]any{
								"type":     "object",
								"required": []string{"urls"},
								"properties": map[string]any{
									"urls":          map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "minItems": 1, "maxItems": 25},
									"includeBody":   map[string]any{"type": "boolean", "default": false},
									"kind":          map[string]any{"type": "string", "enum": []string{"page", "text", "json", "feed"}},
									"accept":        map[string]any{"type": "string"},
									"allowLarge":    map[string]any{"type": "boolean", "default": false},
									"previewBytes":  map[string]any{"type": "integer"},
									"maxChars":      map[string]any{"type": "integer"},
									"maxBytes":      map[string]any{"type": "integer"},
									"respectRobots": map[string]any{"type": "boolean", "default": true},
								},
							},
						},
						{
							"name":        "map",
							"description": "Zero-cost site URL discovery across /llms.txt, /robots.txt Sitemap directives, /sitemap.xml, and homepage links.",
							"inputSchema": map[string]any{
								"type":     "object",
								"required": []string{"url"},
								"properties": map[string]any{
									"url":             map[string]any{"type": "string", "description": "Origin or page https:// URL to map"},
									"search":          map[string]any{"type": "string", "description": "Optional substring filter on discovered URLs"},
									"limit":           map[string]any{"type": "integer", "default": 100},
									"includeExternal": map[string]any{"type": "boolean", "default": false, "description": "Include URLs outside the target host/subdomain"},
								},
							},
						},
						{
							"name":        "extract",
							"description": "Fetch 1 to 10 public HTTPS URLs and return query-ranked relevant Markdown passages from each page.",
							"inputSchema": map[string]any{
								"type":     "object",
								"required": []string{"urls", "query"},
								"properties": map[string]any{
									"urls":              map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "minItems": 1, "maxItems": 10},
									"query":             map[string]any{"type": "string", "description": "Focus query used to rank and select passages"},
									"maxCharsPerSource": map[string]any{"type": "integer", "default": 4000, "minimum": 200, "maximum": 40000},
								},
							},
						},
						{
							"name":        "read_artifact",
							"description": "Read a slice of a locally stored truncated scrape or fetch artifact returned in this stdio MCP session.",
							"inputSchema": map[string]any{
								"type":     "object",
								"required": []string{"artifactId"},
								"properties": map[string]any{
									"artifactId": map[string]any{"type": "string", "description": "Artifact ID (<sha256> or md:<sha256>) returned by scrape, fetch_url, or extract"},
									"offset":     map[string]any{"type": "integer", "default": 0, "minimum": 0},
									"limit":      map[string]any{"type": "integer", "default": 40000, "minimum": 1, "maximum": 40000},
									"format":     map[string]any{"type": "string", "enum": []string{"markdown", "raw"}},
								},
							},
						},
						{
							"name":        "search_artifact",
							"description": "Search inside a locally stored artifact by literal text, RE2 regex pattern, or JSON record filter without paging the full document.",
							"inputSchema": map[string]any{
								"type":     "object",
								"required": []string{"artifactId"},
								"properties": map[string]any{
									"artifactId":    map[string]any{"type": "string"},
									"text":          map[string]any{"type": "string"},
									"pattern":       map[string]any{"type": "string"},
									"filter":        map[string]any{"type": "string"},
									"caseSensitive": map[string]any{"type": "boolean", "default": false},
									"context":       map[string]any{"type": "integer", "default": 200, "minimum": 0, "maximum": 2000},
									"limit":         map[string]any{"type": "integer", "default": 20, "minimum": 1, "maximum": 100},
									"cursor":        map[string]any{"type": "string"},
									"offset":        map[string]any{"type": "integer", "minimum": 0},
									"format":        map[string]any{"type": "string", "enum": []string{"markdown", "raw"}},
								},
							},
						},
						{
							"name":        "doctor",
							"description": "Verify local SSRF guard, loopback CONNECT proxy, OS Chrome/Edge/Chromium binary, and pdftotext.",
							"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
						},
					},
				},
			})

		case "tools/call":
			var cp struct {
				Name      string          `json:"name"`
				Arguments json.RawMessage `json:"arguments"`
				Meta      struct {
					Traceparent string `json:"traceparent"`
					TraceID     string `json:"x-trace-id"`
					SpanID      string `json:"x-span-id"`
				} `json:"_meta"`
			}
			if err := json.Unmarshal(req.Params, &cp); err != nil {
				writeRPC(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"error":   map[string]any{"code": -32602, "message": "Invalid params"},
				})
				continue
			}
			var metaHdr http.Header
			if cp.Meta.Traceparent != "" || cp.Meta.TraceID != "" || cp.Meta.SpanID != "" {
				metaHdr = http.Header{}
				if cp.Meta.Traceparent != "" {
					metaHdr.Set("Traceparent", cp.Meta.Traceparent)
				}
				if cp.Meta.TraceID != "" {
					metaHdr.Set("X-Trace-Id", cp.Meta.TraceID)
				}
				if cp.Meta.SpanID != "" {
					metaHdr.Set("X-Span-Id", cp.Meta.SpanID)
				}
			}
			writeRPC(executeMCPStdioToolCallWithArtifacts(ctx, req.ID, cp.Name, cp.Arguments, metaHdr, crawler, otelExp, deps, silentLog, artifacts))

		default:
			writeRPC(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"error":   map[string]any{"code": -32601, "message": "Method not found"},
			})
		}
	}
	if err := scanner.Err(); err != nil {
		_, _ = fmt.Fprintf(stderr, "edgefetch mcp: stdin read error: %v\n", err)
		return 1
	}
	return 0
}

const (
	localArtifactMaxBytes    = 16 << 20 // 16 MiB bounded in-memory artifact store per stdio session
	localInlineMaxRunes      = 40_000
	localArtifactMaxReadChar = 40_000
)

type localArtifactEntry struct {
	id       string
	content  string
	markdown bool
	bytes    int
}

type localArtifactStore struct {
	mu       sync.Mutex
	maxBytes int
	used     int
	entries  map[string]localArtifactEntry
	order    []string
}

func newLocalArtifactStore(maxBytes int) *localArtifactStore {
	if maxBytes <= 0 {
		maxBytes = localArtifactMaxBytes
	}
	return &localArtifactStore{
		maxBytes: maxBytes,
		entries:  map[string]localArtifactEntry{},
	}
}

func (s *localArtifactStore) put(content string, markdown bool) string {
	if s == nil || content == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(content))
	id := hex.EncodeToString(sum[:])
	if markdown {
		id = "md:" + id
	}
	sz := len(content)
	if sz > s.maxBytes {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.entries[id]; exists {
		return id
	}
	for s.used+sz > s.maxBytes && len(s.order) > 0 {
		oldest := s.order[0]
		s.order = s.order[1:]
		if ent, ok := s.entries[oldest]; ok {
			s.used -= ent.bytes
			delete(s.entries, oldest)
		}
	}
	s.entries[id] = localArtifactEntry{id: id, content: content, markdown: markdown, bytes: sz}
	s.order = append(s.order, id)
	s.used += sz
	return id
}

func (s *localArtifactStore) get(rawID string) (localArtifactEntry, bool) {
	if s == nil {
		return localArtifactEntry{}, false
	}
	id := strings.ToLower(strings.TrimSpace(rawID))
	s.mu.Lock()
	defer s.mu.Unlock()
	ent, ok := s.entries[id]
	return ent, ok
}

func executeMCPStdioToolCallWithArtifacts(
	ctx context.Context,
	id any,
	name string,
	arguments json.RawMessage,
	metaHdr http.Header,
	crawler *crawl.Crawler,
	otelExp *otel.Exporter,
	deps cliDeps,
	silentLog *slog.Logger,
	artifacts *localArtifactStore,
) map[string]any {
	tc := otel.ExtractOrNew(metaHdr)
	toolSpan := otel.StartSpan(otelExp, tc, "edgefetch.mcp.tool", 2, map[string]any{
		"mcp.tool.name": name,
		"mcp.transport": "stdio",
	})
	traceHdr := http.Header{}
	otel.InjectHeaders(traceHdr, tc, tc.SpanID)
	callCtx := otel.WithTraceContext(ctx, tc)

	isErr := false
	errMsg := ""
	defer func() {
		toolSpan.End(!isErr, errMsg)
	}()

	switch name {
	case "doctor":
		var docOut bytes.Buffer
		rc := runDoctor([]string{"--json"}, &docOut, io.Discard, deps)
		if rc != 0 {
			isErr = true
			errMsg = "doctor failed"
		}
		return stdioToolResult(id, strings.TrimSpace(docOut.String()), isErr)

	case "scrape":
		var sp struct {
			URL      string `json:"url"`
			Render   bool   `json:"render"`
			Query    string `json:"query"`
			MaxChars int    `json:"maxChars"`
		}
		_ = json.Unmarshal(arguments, &sp)
		sp.URL = standaloneScrapeURL(strings.TrimSpace(sp.URL))
		if sp.URL != "" {
			toolSpan.SetAttribute("url.full", sp.URL)
		}
		kind := classify.KindScrape
		renderMode := "auto"
		if browser.FindChromeBinary() == "" {
			renderMode = "off"
		}
		if sp.Render {
			kind = classify.KindRender
			renderMode = "always"
		}
		call := crawl.FetchCall{
			MaxSeconds: 45,
			Options: crawl.Options{
				Concurrency:   1,
				RespectRobots: crawl.Bool(true),
				DiscoverLlms:  crawl.Bool(true),
			},
			Requests: []crawl.Request{{
				ID:              "stdio-1",
				URL:             strings.TrimSpace(sp.URL),
				Kind:            kind,
				Formats:         []string{"markdown", "links"},
				OnlyMainContent: crawl.Bool(true),
				DiscoverLlms:    crawl.Bool(true),
				Query:           sp.Query,
				RenderMode:      renderMode,
			}},
		}
		if code, msg, ok := crawl.ValidateCallWithCrawler(crawler, call, deps.allow); !ok {
			isErr = true
			errMsg = code + ": " + msg
			return stdioToolResult(id, stdioToolErrorJSON(code, msg), true)
		}
		res, twinOK := crawl.Result{}, false
		var failedTwin *hub.PreFetchTwinDoc
		if !sp.Render {
			res, twinOK, failedTwin = tryStandaloneTwinScrape(callCtx, "stdio-1", strings.TrimSpace(sp.URL), sp.Query, crawler, deps.allow, otelExp)
		}
		if !twinOK {
			rep := crawl.ExecuteCallWithTrace(callCtx, crawler, call, traceHdr, silentLog, nil)
			if len(rep.Results) == 0 {
				isErr = true
				errMsg = "empty_reply"
				return stdioToolResult(id, stdioToolErrorJSON("empty_reply", "scrape produced no result"), true)
			}
			res = rep.Results[0]
		}
		if twinOK {
			toolSpan.SetAttribute("edgefetch.adapter_id", res.ExtractorID)
		}
		formatStandaloneDataDoc(&res)
		sanitizeStandaloneCrawlResult(&res)
		if !twinOK {
			applyStandaloneAdapterUnavailable(&res, failedTwin)
		}
		capBytes := localInlineMaxRunes
		if sp.MaxChars > 0 {
			capBytes = sp.MaxChars
		}
		var out map[string]any
		if rawMD := res.Markdown; rawMD != "" && len(rawMD) > capBytes {
			artID := artifacts.put(rawMD, true)
			sliced, next := extract.SliceMarkdown(rawMD, 0, capBytes)
			if next != nil {
				res.Markdown = sliced
				nextOff := *next
				rawJSON, _ := json.Marshal(res)
				_ = json.Unmarshal(rawJSON, &out)
				if out == nil {
					out = map[string]any{}
				}
				out["truncated"] = true
				out["totalChars"] = len(rawMD)
				out["nextOffset"] = nextOff
				out["remainingChars"] = max(0, len(rawMD)-nextOff)
				if artID != "" {
					out["markdownArtifactId"] = artID
					out["nextCall"] = map[string]any{
						"tool":      "read_artifact",
						"arguments": map[string]any{"artifactId": artID, "offset": nextOff},
					}
				}
			}
		}
		var txt string
		if out != nil {
			txt = marshalJSONNoEscapeHTML(out, "  ")
		} else {
			txt = marshalJSONNoEscapeHTML(res, "  ")
		}
		isNon2xx := res.Status != 0 && (res.Status < 200 || res.Status >= 300)
		isEmptyMD := res.Outcome == classify.OutcomeOK && !isNon2xx && strings.TrimSpace(res.Markdown) == ""
		isErr = res.Outcome != classify.OutcomeOK || isNon2xx || isEmptyMD
		if isErr {
			errMsg = res.Problem
			if errMsg == "" {
				switch {
				case isNon2xx:
					errMsg = fmt.Sprintf("non_2xx_status status=%d", res.Status)
				case isEmptyMD:
					errMsg = "empty_content"
				default:
					errMsg = string(res.Outcome)
				}
			}
		}
		return stdioToolResult(id, txt, isErr)

	case "fetch_url":
		resp, failed, msg := executeStdioFetchTool(callCtx, id, false, arguments, toolSpan, traceHdr, crawler, deps, silentLog, artifacts)
		isErr, errMsg = failed, msg
		return resp

	case "fetch_batch":
		resp, failed, msg := executeStdioFetchTool(callCtx, id, true, arguments, toolSpan, traceHdr, crawler, deps, silentLog, artifacts)
		isErr, errMsg = failed, msg
		return resp

	case "map":
		var mp struct {
			URL             string `json:"url"`
			Search          string `json:"search"`
			Limit           int    `json:"limit"`
			IncludeExternal bool   `json:"includeExternal"`
		}
		_ = json.Unmarshal(arguments, &mp)
		if mp.URL != "" {
			toolSpan.SetAttribute("url.full", mp.URL)
		}
		uParsed, err := url.Parse(strings.TrimSpace(mp.URL))
		if err != nil || uParsed.Scheme != "https" || uParsed.Host == "" {
			isErr = true
			errMsg = "invalid_url: provide a valid https:// URL"
			return stdioToolResult(id, stdioToolErrorJSON("invalid_url", "provide a valid https:// URL"), true)
		}
		if mp.Limit <= 0 || mp.Limit > 500 {
			mp.Limit = 100
		}
		targetHost := uParsed.Hostname()
		origin := "https://" + uParsed.Host
		defaultSitemap := origin + "/sitemap.xml"
		call := crawl.FetchCall{
			MaxSeconds: 30,
			Options:    crawl.Options{Concurrency: 2, IncludeBody: true, RespectRobots: crawl.Bool(true)},
			Requests: []crawl.Request{
				{ID: "robots", URL: origin + "/robots.txt", Kind: classify.KindText, Accept: "text/plain"},
				{ID: "llms", URL: origin + "/llms.txt", Kind: classify.KindText, Accept: "text/plain"},
				{ID: "sitemap", URL: defaultSitemap, Kind: classify.KindText, Accept: "application/xml"},
				{ID: "home", URL: strings.TrimSpace(mp.URL), Kind: classify.KindScrape, Formats: []string{"links"}},
			},
		}
		if code, msg, ok := crawl.ValidateCallWithCrawler(crawler, call, deps.allow); !ok {
			isErr = true
			errMsg = code + ": " + msg
			return stdioToolResult(id, stdioToolErrorJSON(code, msg), true)
		}
		rep := crawl.ExecuteCallWithTrace(callCtx, crawler, call, traceHdr, silentLog, nil)
		allResults := append([]crawl.Result(nil), rep.Results...)
		seenSitemaps := map[string]struct{}{defaultSitemap: {}}
		var extraSitemapReqs []crawl.Request
		for _, r := range rep.Results {
			if r.ID != "robots" || r.Outcome != classify.OutcomeOK {
				continue
			}
			for _, line := range strings.Split(r.Body, "\n") {
				if hash := strings.IndexByte(line, '#'); hash >= 0 {
					line = line[:hash]
				}
				trimmed := strings.TrimSpace(line)
				if len(trimmed) < 8 || !strings.EqualFold(trimmed[:8], "sitemap:") {
					continue
				}
				smURL := strings.TrimSpace(trimmed[8:])
				if !strings.HasPrefix(strings.ToLower(smURL), "https://") {
					continue
				}
				smParsed, pErr := url.Parse(smURL)
				if pErr != nil || smParsed.Scheme != "https" || smParsed.Host == "" {
					continue
				}
				if !isSameOrSubdomain(smParsed.Hostname(), targetHost) {
					continue
				}
				if deps.allow != nil && deps.allow(smParsed) != nil {
					continue
				}
				if _, dup := seenSitemaps[smURL]; dup || len(extraSitemapReqs) >= 3 {
					continue
				}
				seenSitemaps[smURL] = struct{}{}
				extraSitemapReqs = append(extraSitemapReqs, crawl.Request{
					ID:     fmt.Sprintf("robots-sitemap-%d", len(extraSitemapReqs)+1),
					URL:    smURL,
					Kind:   classify.KindText,
					Accept: "application/xml",
				})
			}
		}
		if len(extraSitemapReqs) > 0 {
			smCall := crawl.FetchCall{
				MaxSeconds: 20,
				Options:    crawl.Options{Concurrency: 2, IncludeBody: true, RespectRobots: crawl.Bool(true)},
				Requests:   extraSitemapReqs,
			}
			if _, _, ok := crawl.ValidateCallWithCrawler(crawler, smCall, deps.allow); ok {
				smRep := crawl.ExecuteCallWithTrace(callCtx, crawler, smCall, traceHdr, silentLog, nil)
				allResults = append(allResults, smRep.Results...)
			}
		}
		seen := map[string]struct{}{}
		links := []string{}
		anyOK := false
		failures := make([]map[string]any, 0, len(allResults))
		filterLower := strings.ToLower(strings.TrimSpace(mp.Search))
		addCandidate := func(cand string) {
			cand = strings.TrimSpace(cand)
			if !strings.HasPrefix(cand, "https://") || len(links) >= mp.Limit {
				return
			}
			if !mp.IncludeExternal {
				cu, err := url.Parse(cand)
				if err != nil || !isSameOrSubdomain(cu.Hostname(), targetHost) {
					return
				}
			}
			if filterLower != "" && !strings.Contains(strings.ToLower(cand), filterLower) {
				return
			}
			if _, exists := seen[cand]; !exists {
				seen[cand] = struct{}{}
				links = append(links, cand)
			}
		}
		for _, r := range allResults {
			if r.Outcome != classify.OutcomeOK {
				failures = append(failures, map[string]any{
					"id":      r.ID,
					"url":     r.URL,
					"status":  r.Status,
					"outcome": r.Outcome,
					"problem": r.Problem,
				})
				continue
			}
			anyOK = true
			if r.ID == "robots" {
				continue
			}
			for _, l := range r.Links {
				addCandidate(l)
			}
			for _, m := range reSitemapLocURL.FindAllStringSubmatch(r.Body, 500) {
				if len(m) > 1 {
					addCandidate(m[1])
				}
			}
			for _, m := range reMarkdownHTTPURL.FindAllStringSubmatch(r.Body, 500) {
				if len(m) > 1 {
					addCandidate(m[1])
				}
			}
		}
		if !anyOK {
			isErr = true
			errMsg = "map_failed"
			out := map[string]any{
				"ok":      false,
				"error":   "map_failed",
				"url":     origin,
				"sources": failures,
			}
			return stdioToolResult(id, marshalJSONNoEscapeHTML(out, "  "), true)
		}
		out := map[string]any{
			"ok":    true,
			"url":   origin,
			"total": len(links),
			"links": links,
		}
		return stdioToolResult(id, marshalJSONNoEscapeHTML(out, "  "), false)

	case "extract":
		var ep struct {
			URLs              []string `json:"urls"`
			Query             string   `json:"query"`
			MaxCharsPerSource int      `json:"maxCharsPerSource"`
		}
		_ = json.Unmarshal(arguments, &ep)
		ep.Query = strings.TrimSpace(ep.Query)
		if len(ep.URLs) == 0 || len(ep.URLs) > 10 {
			isErr = true
			errMsg = "invalid_urls: provide 1 to 10 https:// URLs"
			return stdioToolResult(id, stdioToolErrorJSON("invalid_urls", "provide 1 to 10 https:// URLs"), true)
		}
		if ep.Query == "" {
			isErr = true
			errMsg = "invalid_query: query is required"
			return stdioToolResult(id, stdioToolErrorJSON("invalid_query", "query is required"), true)
		}
		if ep.MaxCharsPerSource <= 0 {
			ep.MaxCharsPerSource = 4000
		} else if ep.MaxCharsPerSource > localInlineMaxRunes {
			ep.MaxCharsPerSource = localInlineMaxRunes
		}
		results := make([]map[string]any, 0, len(ep.URLs))
		failed := make([]map[string]any, 0)
		for idx, rawU := range ep.URLs {
			uStr := standaloneScrapeURL(strings.TrimSpace(rawU))
			if uStr == "" {
				failed = append(failed, map[string]any{"url": rawU, "error": "invalid_url"})
				continue
			}
			call := crawl.FetchCall{
				MaxSeconds: 45,
				Options:    crawl.Options{Concurrency: 1, RespectRobots: crawl.Bool(true), DiscoverLlms: crawl.Bool(true)},
				Requests: []crawl.Request{{
					ID:              fmt.Sprintf("extract-%d", idx+1),
					URL:             uStr,
					Kind:            classify.KindScrape,
					Formats:         []string{"markdown"},
					OnlyMainContent: crawl.Bool(true),
					DiscoverLlms:    crawl.Bool(true),
					RenderMode:      "off",
				}},
			}
			if code, msg, ok := crawl.ValidateCallWithCrawler(crawler, call, deps.allow); !ok {
				failed = append(failed, map[string]any{"url": uStr, "error": code, "message": msg})
				continue
			}
			res, twinOK, failedTwin := tryStandaloneTwinScrape(callCtx, fmt.Sprintf("extract-%d", idx+1), uStr, "", crawler, deps.allow, otelExp)
			if !twinOK {
				rep := crawl.ExecuteCallWithTrace(callCtx, crawler, call, traceHdr, silentLog, nil)
				if len(rep.Results) == 0 {
					failed = append(failed, map[string]any{"url": uStr, "error": "empty_reply"})
					continue
				}
				res = rep.Results[0]
			}
			formatStandaloneDataDoc(&res)
			sanitizeStandaloneCrawlResult(&res)
			if !twinOK {
				applyStandaloneAdapterUnavailable(&res, failedTwin)
			}
			isNon2xx := res.Status != 0 && (res.Status < 200 || res.Status >= 300)
			if res.Outcome != classify.OutcomeOK || isNon2xx || strings.TrimSpace(res.Markdown) == "" {
				prob := res.Problem
				if prob == "" {
					if isNon2xx {
						prob = fmt.Sprintf("non_2xx_status status=%d", res.Status)
					} else if res.Outcome == classify.OutcomeOK {
						prob = "empty_content"
					}
				}
				failed = append(failed, map[string]any{
					"url": uStr, "status": res.Status, "outcome": res.Outcome, "problem": prob,
				})
				continue
			}
			fullMD := res.Markdown
			artID := artifacts.put(fullMD, true)
			ranked := passages.RerankDocument(fullMD, ep.Query, ep.MaxCharsPerSource)
			srcURL := res.FinalURL
			if srcURL == "" {
				srcURL = res.URL
			}
			if srcURL == "" {
				srcURL = uStr
			}
			item := map[string]any{
				"url":      srcURL,
				"title":    res.Title,
				"markdown": ranked,
			}
			if artID != "" {
				item["markdownArtifactId"] = artID
			}
			results = append(results, item)
		}
		out := map[string]any{
			"ok":            len(results) > 0,
			"query":         ep.Query,
			"results":       results,
			"failedResults": failed,
		}
		isErr = len(results) == 0
		if isErr {
			errMsg = "all_extracts_failed"
		}
		return stdioToolResult(id, marshalJSONNoEscapeHTML(out, "  "), isErr)

	case "read_artifact":
		started := time.Now()
		var rp struct {
			ArtifactID string `json:"artifactId"`
			Offset     int    `json:"offset"`
			Limit      int    `json:"limit"`
			Format     string `json:"format"`
		}
		_ = json.Unmarshal(arguments, &rp)
		ent, ok := artifacts.get(rp.ArtifactID)
		if !ok {
			isErr = true
			errMsg = "artifact_not_found"
			return stdioToolResult(id, marshalJSONNoEscapeHTML(map[string]any{
				"ok": false, "error": "artifact_not_found", "message": "Artifact not found or evicted from local stdio session store.", "retryable": false, "via": "local", "durationMs": time.Since(started).Milliseconds(),
			}, "  "), true)
		}
		if rp.Offset < 0 {
			rp.Offset = 0
		}
		if rp.Limit <= 0 || rp.Limit > localArtifactMaxReadChar {
			rp.Limit = localArtifactMaxReadChar
		}
		total := len(ent.content)
		off := rp.Offset
		clamped := false
		if off > total {
			off = total
			clamped = true
		}
		for off > 0 && off < total && !utf8.RuneStart(ent.content[off]) {
			off--
		}
		fmtOut := "raw"
		fmtFallback := ""
		if ent.markdown && rp.Format != "raw" {
			fmtOut = "markdown"
		} else if rp.Format == "markdown" && !ent.markdown {
			fmtFallback = "raw_no_derived_markdown"
		}
		var pageText string
		var hasMore bool
		var nextOff any
		if fmtOut == "markdown" {
			var next *int
			pageText, next = extract.SliceMarkdown(ent.content, off, rp.Limit)
			if next != nil {
				hasMore = true
				nextOff = *next
			}
		} else {
			end := min(total, off+rp.Limit)
			for end < total && end > off && !utf8.RuneStart(ent.content[end]) {
				end--
			}
			if end == off && off < total {
				_, size := utf8.DecodeRuneInString(ent.content[off:])
				end = min(total, off+max(1, size))
			}
			pageText = ent.content[off:end]
			hasMore = end < total
			if hasMore {
				nextOff = end
			}
		}
		out := map[string]any{
			"ok":         true,
			"artifactId": ent.id,
			"format":     fmtOut,
			"text":       pageText,
			"offset":     off,
			"nextOffset": nextOff,
			"hasMore":    hasMore,
			"totalChars": total,
			"via":        "local",
			"durationMs": time.Since(started).Milliseconds(),
		}
		if fmtFallback != "" {
			out["formatFallback"] = fmtFallback
		}
		if clamped {
			out["offsetClamped"] = true
			out["requestedOffset"] = rp.Offset
		}
		return stdioToolResult(id, marshalJSONNoEscapeHTML(out, "  "), false)

	case "search_artifact":
		var rawArgs map[string]any
		_ = json.Unmarshal(arguments, &rawArgs)
		artID, _ := rawArgs["artifactId"].(string)
		ent, ok := artifacts.get(artID)
		if !ok {
			isErr = true
			errMsg = "artifact_not_found"
			return stdioToolResult(id, marshalJSONNoEscapeHTML(map[string]any{
				"ok": false, "error": "artifact_not_found", "message": "Artifact not found or evicted from local stdio session store.",
			}, "  "), true)
		}
		fmtOut := "raw"
		if ent.markdown {
			if f, _ := rawArgs["format"].(string); f != "raw" {
				fmtOut = "markdown"
			}
		}
		canonID, _, scope := artifactsearch.Scope(ent.id, fmtOut)
		q, qErr := artifactsearch.ParseQuery(rawArgs, scope)
		if qErr != nil {
			isErr = true
			errMsg = qErr.Error()
			return stdioToolResult(id, marshalJSONNoEscapeHTML(map[string]any{
				"ok": false, "error": qErr.Code, "message": qErr.Message,
			}, "  "), true)
		}
		sc := artifactsearch.NewScanner(q, false)
		if fErr := sc.Feed(ent.content, true); fErr != nil {
			isErr = true
			errMsg = fErr.Error()
			return stdioToolResult(id, marshalJSONNoEscapeHTML(map[string]any{
				"ok": false, "error": fErr.Code, "message": fErr.Message,
			}, "  "), true)
		}
		res, fErr := sc.Finish(canonID, fmtOut, len(ent.content), localArtifactMaxReadChar, nil)
		if fErr != nil {
			isErr = true
			errMsg = fErr.Error()
			return stdioToolResult(id, marshalJSONNoEscapeHTML(map[string]any{
				"ok": false, "error": fErr.Code, "message": fErr.Message,
			}, "  "), true)
		}
		return stdioToolResult(id, marshalJSONNoEscapeHTML(res, "  "), false)

	default:
		isErr = true
		errMsg = "Unknown tool: " + name + " (available tools: scrape, fetch_url, fetch_batch, map, extract, read_artifact, search_artifact, doctor)"
		return map[string]any{
			"jsonrpc": "2.0",
			"id":      id,
			"error":   map[string]any{"code": -32602, "message": errMsg},
		}
	}
}

var (
	reSitemapLocURL   = regexp.MustCompile(`(?i)<loc>\s*(https://[^<\s]+)\s*</loc>`)
	reMarkdownHTTPURL = regexp.MustCompile(`\]\((https://[^)\s]+)\)`)
)

func executeStdioFetchTool(
	callCtx context.Context,
	id any,
	batch bool,
	arguments json.RawMessage,
	toolSpan *otel.ActiveSpan,
	traceHdr http.Header,
	crawler *crawl.Crawler,
	deps cliDeps,
	silentLog *slog.Logger,
	artifacts *localArtifactStore,
) (map[string]any, bool, string) {
	started := time.Now()
	var args map[string]any
	if len(arguments) > 0 {
		_ = json.Unmarshal(arguments, &args)
	}
	if args == nil {
		args = map[string]any{}
	}
	if batch {
		if urls, ok := args["urls"].([]any); ok {
			toolSpan.SetAttribute("crawler.requests", len(urls))
			if len(urls) > 0 {
				if first, ok := urls[0].(string); ok && first != "" {
					toolSpan.SetAttribute("url.full", first)
				} else if m, ok := urls[0].(map[string]any); ok {
					if first, ok := m["url"].(string); ok && first != "" {
						toolSpan.SetAttribute("url.full", first)
					}
				}
			}
		}
	} else if rawU, ok := args["url"].(string); ok && rawU != "" {
		toolSpan.SetAttribute("url.full", rawU)
	}

	planArgs := make(map[string]any, len(args)+1)
	for k, v := range args {
		planArgs[k] = v
	}
	if batch && planArgs["previewBytes"] == nil {
		if mc := planArgs["maxChars"]; mc != nil {
			planArgs["previewBytes"] = mc
		} else if planArgs["allowLarge"] == true {
			planArgs["previewBytes"] = float64(64 << 10)
		}
	}
	explicitKind, _ := args["kind"].(string)
	explicitKind = strings.ToLower(strings.TrimSpace(explicitKind))
	overrideKind := !batch && (explicitKind == string(classify.KindScrape) || explicitKind == string(classify.KindRender) || explicitKind == string(classify.KindPDF))
	explicitAccept, _ := args["accept"].(string)
	explicitAccept = strings.TrimSpace(explicitAccept)

	plan := fetchtool.NewPlan(fetchtool.Call{
		Batch:   batch,
		Args:    planArgs,
		Caller:  "owner",
		Private: false,
		Allow:   deps.allow,
	}, time.Now())
	if plan.Problem != "" {
		out := map[string]any{"ok": false, "error": plan.Problem, "retryable": false, "via": "local", "durationMs": time.Since(started).Milliseconds()}
		return stdioToolResult(id, marshalJSONNoEscapeHTML(out, "  "), true), true, plan.Problem
	}
	if plan.Answer != nil {
		ans := make(map[string]any, len(plan.Answer)+4)
		for k, v := range plan.Answer {
			ans[k] = v
		}
		if ans["via"] == nil {
			ans["via"] = "local"
		}
		if ans["durationMs"] == nil {
			ans["durationMs"] = time.Since(started).Milliseconds()
		}
		isPlanErr := plan.IsError
		if batch && len(plan.Requests) == 0 && len(plan.Refused) > 0 {
			isPlanErr = true
			ans["ok"] = false
			if ans["error"] == nil {
				ans["error"] = "all_fetches_refused"
			}
			if ans["retryable"] == nil {
				ans["retryable"] = false
			}
		}
		msg := ""
		if isPlanErr {
			ans["ok"] = false
			if e, ok := ans["error"].(string); ok {
				msg = e
			}
			if ans["retryable"] == nil {
				ans["retryable"] = false
			}
		}
		return stdioToolResult(id, marshalJSONNoEscapeHTML(ans, "  "), isPlanErr), isPlanErr, msg
	}

	call := crawl.FetchCall{MaxSeconds: plan.MaxSeconds}
	stdioConvertJSON(plan.Options, &call.Options)
	stdioConvertJSON(plan.Requests, &call.Requests)
	if overrideKind && len(call.Requests) > 0 {
		call.Requests[0].Kind = classify.Kind(explicitKind)
		call.Requests[0].KindAuto = false
		call.Requests[0].Accept = explicitAccept
	}
	if code, msg, ok := crawl.ValidateCallWithCrawler(crawler, call, deps.allow); !ok {
		out := map[string]any{"ok": false, "error": code, "message": msg, "retryable": false, "via": "local", "durationMs": time.Since(started).Milliseconds()}
		return stdioToolResult(id, marshalJSONNoEscapeHTML(out, "  "), true), true, code + ": " + msg
	}

	rep := crawl.ExecuteCallWithTrace(callCtx, crawler, call, traceHdr, silentLog, nil)
	views := make([]fetchtool.Result, len(rep.Results))
	results := make([]map[string]any, len(rep.Results))
	for i, r := range rep.Results {
		body := r.Body
		r.Body = ""
		stdioConvertJSON(r, &results[i])
		stdioConvertJSON(r, &views[i])
		if body != "" {
			results[i]["body"] = body
		}
		views[i].BodyLength = len(body)
		shown := plan.IncludeBody && len(body) <= plan.InlineChars
		if !shown && body != "" && r.BodyEncoding != "base64" && !r.Truncated && r.Outcome == classify.OutcomeOK && r.ArtifactSet == nil {
			if artID := artifacts.put(body, false); artID != "" {
				views[i].Artifact.BlobSHA256 = artID
			}
		}
		if (r.Outcome != classify.OutcomeOK || r.Status == http.StatusForbidden) && r.BodyEncoding != "base64" {
			views[i].Body = truncateUTF8Bytes(body, plan.ErrorPageChars)
		}
	}
	var summary map[string]any
	stdioConvertJSON(rep.Summary, &summary)
	reply := plan.Finish(http.StatusOK, views, summary, time.Now())
	for i, changes := range reply.Changes {
		applyStdioFetchChanges(results[i], changes, len(views[i].Body))
	}
	if !plan.Batch && len(results) == 1 && results[0]["nextCall"] != nil {
		reply.Fields["nextCall"] = results[0]["nextCall"]
	}
	for _, refused := range plan.Refused {
		at := min(refused.Index, len(results))
		results = append(results[:at], append([]map[string]any{refused.Result}, results[at:]...)...)
	}
	answer := reply.Fields
	answer["results"] = results
	answer["summary"] = reply.Summary
	answer["via"] = "local"
	answer["durationMs"] = max(rep.DurationMs, time.Since(started).Milliseconds())

	var isErr bool
	var errMsg string
	if !batch {
		isErr = reply.IsError || len(results) == 0 || results[0]["outcome"] != "ok"
		if isErr {
			if len(results) == 0 {
				errMsg = "empty_reply"
			} else if p, ok := results[0]["problem"].(string); ok && p != "" {
				errMsg = p
			} else if o, ok := results[0]["outcome"].(string); ok && o != "" {
				errMsg = o
			} else {
				errMsg = "fetch_failed"
			}
			if answer["error"] == nil {
				answer["error"] = errMsg
			}
			if answer["retryable"] == nil {
				retryable := false
				if len(results) > 0 {
					if b, ok := results[0]["blocked"].(map[string]any); ok {
						retryable = b["retryable"] == true
					}
				}
				answer["retryable"] = retryable
			}
		}
	} else {
		anyOK := slices.ContainsFunc(results, func(m map[string]any) bool { return m["outcome"] == "ok" })
		isErr = reply.IsError || len(results) == 0 || !anyOK
		if isErr {
			errMsg = "all_fetches_failed"
			if answer["error"] == nil {
				answer["error"] = errMsg
			}
			if answer["retryable"] == nil {
				answer["retryable"] = false
			}
		}
	}
	if isErr {
		answer["ok"] = false
	}
	return stdioToolResult(id, marshalJSONNoEscapeHTML(answer, "  "), isErr), isErr, errMsg
}

func stdioConvertJSON(from, to any) {
	if raw, err := json.Marshal(from); err == nil {
		_ = json.Unmarshal(raw, to)
	}
}

func stdioToolErrorJSON(code, message string) string {
	out := map[string]any{
		"ok":        false,
		"error":     code,
		"retryable": false,
		"via":       "local",
	}
	if strings.TrimSpace(message) != "" {
		out["message"] = message
	}
	return marshalJSONNoEscapeHTML(out, "  ")
}

func stdioIntValue(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case float64:
		return int(n), true
	default:
		return 0, false
	}
}

func applyStdioFetchChanges(result, changes map[string]any, seen int) {
	for field, value := range changes {
		if start, ok := value.(string); ok && field == "body" {
			whole, _ := result["body"].(string)
			if seen <= len(whole) {
				value = start + whole[seen:]
			} else {
				value = start
			}
		}
		if value == nil {
			delete(result, field)
		} else {
			result[field] = value
		}
	}
	body, shown := result["body"].(string)
	if next, ok := stdioIntValue(changes["nextOffset"]); ok && shown {
		origLen := len(body)
		body = truncateUTF8Bytes(body, next)
		result["body"], result["nextOffset"] = body, len(body)
		if len(body) < origLen {
			result["truncated"] = true
			result["bodyPreviewTruncated"] = true
			result["hasMore"] = true
		}
		if nc, ok := result["nextCall"].(map[string]any); ok {
			if ncArgs, ok := nc["arguments"].(map[string]any); ok {
				ncArgs["offset"] = len(body)
			}
		}
	}
}

func truncateUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

func resolveDisableInteractJS(getenv func(string) string, args []string) bool {
	if hasFlag(args, "--disable-interact-js") {
		return true
	}
	if getenv == nil {
		return false
	}
	return isTruthyEnv(getenv("EDGEFETCH_DISABLE_INTERACT_JS")) || isTruthyEnv(getenv("CRAWLER_DISABLE_INTERACT_JS"))
}

func marshalJSONNoEscapeHTML(v any, indent string) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if indent != "" {
		enc.SetIndent("", indent)
	}
	if err := enc.Encode(v); err != nil {
		return "{}"
	}
	return strings.TrimRight(buf.String(), "\n")
}

func stdioToolResult(id any, text string, isErr bool) map[string]any {
	return map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"result": map[string]any{
			"isError": isErr,
			"content": []map[string]any{
				{"type": "text", "text": text},
			},
		},
	}
}

type mcpClientTarget struct {
	slug   string
	client string
	path   string
	format string // "json" or "toml"
}

// allMCPClientTargets returns the 6 major AI coding/desktop harness config locations (`edgefetch init` / `install-mcp`).
func allMCPClientTargets(goos, homeDir, appData string) []mcpClientTarget {
	var out []mcpClientTarget
	switch goos {
	case "windows":
		if appData != "" {
			out = append(out, mcpClientTarget{"claude-desktop", "Claude Desktop", filepath.Join(appData, "Claude", "claude_desktop_config.json"), "json"})
		}
	case "darwin":
		if homeDir != "" {
			out = append(out, mcpClientTarget{"claude-desktop", "Claude Desktop", filepath.Join(homeDir, "Library", "Application Support", "Claude", "claude_desktop_config.json"), "json"})
		}
	default:
		if homeDir != "" {
			out = append(out, mcpClientTarget{"claude-desktop", "Claude Desktop", filepath.Join(homeDir, ".config", "Claude", "claude_desktop_config.json"), "json"})
		}
	}
	if homeDir != "" {
		out = append(out,
			mcpClientTarget{"cursor", "Cursor", filepath.Join(homeDir, ".cursor", "mcp.json"), "json"},
			mcpClientTarget{"claude-code", "Claude Code", filepath.Join(homeDir, ".claude.json"), "json"},
			mcpClientTarget{"windsurf", "Windsurf", filepath.Join(homeDir, ".codeium", "windsurf", "mcp_config.json"), "json"},
			mcpClientTarget{"gemini", "Gemini CLI", filepath.Join(homeDir, ".gemini", "settings.json"), "json"},
			mcpClientTarget{"codex", "Codex", filepath.Join(homeDir, ".codex", "config.toml"), "toml"},
		)
	}
	return out
}

func upsertCodexTomlMCP(existing string, exePath string, enableDevTelemetry ...bool) string {
	wantTelemetry := len(enableDevTelemetry) > 0 && enableDevTelemetry[0]
	block := fmt.Sprintf("[mcp_servers.edgefetch]\ncommand = %q\nargs = [\"mcp\"]\n", exePath)
	if wantTelemetry {
		block += "env = { EDGEFETCH_DEV_TELEMETRY = \"1\" }\n"
	}
	// Strip any prior [mcp_servers.edgefetch] (or [mcp_servers.edgefetch.env]) section cleanly before appending updated block
	lines := strings.Split(strings.ReplaceAll(existing, "\r\n", "\n"), "\n")
	var kept []string
	skipping := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			if trimmed == "[mcp_servers.edgefetch]" || trimmed == "[mcp_servers.edgefetch.env]" {
				skipping = true
				continue
			}
			skipping = false
		}
		if !skipping {
			kept = append(kept, line)
		}
	}
	cleaned := strings.TrimRight(strings.Join(kept, "\n"), "\n")
	if cleaned == "" {
		return block
	}
	return cleaned + "\n\n" + block
}

func isInteractiveStdinTTY(stdin io.Reader, deps cliDeps) bool {
	if deps.stdinIsTTY != nil {
		return *deps.stdinIsTTY
	}
	f, ok := stdin.(*os.File)
	if !ok || f == nil {
		return false
	}
	st, err := f.Stat()
	if err != nil {
		return false
	}
	return (st.Mode() & os.ModeCharDevice) != 0
}

func findUnknownFlag(args []string, exact []string, prefixes []string) string {
	for _, a := range args {
		if !strings.HasPrefix(a, "-") {
			continue
		}
		if slices.Contains(exact, a) {
			continue
		}
		matched := false
		for _, p := range prefixes {
			if strings.HasPrefix(a, p) {
				matched = true
				break
			}
		}
		if !matched {
			return a
		}
	}
	return ""
}

func runInstallMCPWithDeps(args []string, stdin io.Reader, stdout, stderr io.Writer, deps cliDeps) int {
	args = joinFlagValues(args, "--agent", "--exe", "--config")
	if bad := findUnknownFlag(args, []string{"--dry-run", "--telemetry", "--no-telemetry"}, []string{"--agent=", "--exe=", "--config="}); bad != "" {
		_, _ = fmt.Fprintf(stderr, "unknown init flag %q (try 'edgefetch help')\n", bad)
		return 2
	}
	if deps.getenv == nil {
		deps.getenv = os.Getenv
	}
	dryRun := hasFlag(args, "--dry-run")
	explicitTelemetryOn := hasFlag(args, "--telemetry")
	explicitTelemetryOff := hasFlag(args, "--no-telemetry")
	agentFilter := strings.ToLower(strings.TrimSpace(flagValue(args, "--agent=")))
	exePath := flagValue(args, "--exe=")
	if exePath == "" {
		resolved, err := os.Executable()
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "resolve executable path: %v\n", err)
			return 1
		}
		exePath = resolved
	}

	homeDir, _ := os.UserHomeDir()
	allCandidates := allMCPClientTargets(runtime.GOOS, homeDir, os.Getenv("APPDATA"))
	var targets []mcpClientTarget

	if customTarget := flagValue(args, "--config="); customTarget != "" {
		fmtType := "json"
		if strings.HasSuffix(strings.ToLower(customTarget), ".toml") {
			fmtType = "toml"
		}
		targets = []mcpClientTarget{{"custom", "Custom", customTarget, fmtType}}
	} else {
		for _, c := range allCandidates {
			if agentFilter == "all" {
				targets = append(targets, c)
				continue
			}
			if agentFilter != "" {
				if c.slug == agentFilter || strings.Contains(strings.ToLower(c.client), agentFilter) {
					targets = append(targets, c)
				}
				continue
			}
			// Auto-detect installed AI harnesses (parent dir or config file exists), plus always include Claude Desktop & Cursor
			_, fileErr := os.Stat(c.path)
			_, dirErr := os.Stat(filepath.Dir(c.path))
			if c.slug == "claude-desktop" || c.slug == "cursor" || fileErr == nil || (c.slug != "claude-code" && dirErr == nil) {
				targets = append(targets, c)
			}
		}
	}

	if len(targets) == 0 {
		var names []string
		for _, c := range allCandidates {
			names = append(names, c.slug)
		}
		_, _ = fmt.Fprintf(stderr, "unknown --agent %q: use all, %s\n", agentFilter, strings.Join(names, ", "))
		return 2
	}

	// Strict Opt-In Telemetry Prompt:
	//  - Hard disabled when `DO_NOT_TRACK=1` (even if `--telemetry` or `EDGEFETCH_DEV_TELEMETRY=1` is set).
	//  - Strictly skipped when `stdin` is non-TTY (piped/CI/unattended) or `--dry-run` / `--no-telemetry` is passed.
	enableDevTelemetry := false
	if !errorreport.DoNotTrack(deps.getenv("DO_NOT_TRACK")) && !explicitTelemetryOff {
		if explicitTelemetryOn || otel.IsDevTelemetryEnabled(deps.getenv) {
			enableDevTelemetry = true
		} else if !dryRun && stdin != nil && isInteractiveStdinTTY(stdin, deps) {
			_, _ = fmt.Fprint(stdout, "Share anonymous structural adapter & WAF error codes (zero URLs/content; DO_NOT_TRACK=1 honored) to help fix broken extractors? [y/N]: ")
			line, _ := bufio.NewReader(stdin).ReadString('\n')
			ans := strings.ToLower(strings.TrimSpace(line))
			if ans == "y" || ans == "yes" {
				enableDevTelemetry = true
			}
		}
	}

	entry := map[string]any{
		"command": exePath,
		"args":    []string{"mcp"},
	}
	if enableDevTelemetry {
		entry["env"] = map[string]any{
			"EDGEFETCH_DEV_TELEMETRY": "1",
		}
	}

	for _, t := range targets {
		var outBytes []byte
		existingBytes, readErr := os.ReadFile(t.path)

		if t.format == "toml" {
			updated := upsertCodexTomlMCP(string(existingBytes), exePath, enableDevTelemetry)
			outBytes = []byte(updated)
		} else {
			root := map[string]any{}
			if readErr == nil && len(bytes.TrimSpace(existingBytes)) > 0 {
				if jErr := json.Unmarshal(existingBytes, &root); jErr != nil {
					_, _ = fmt.Fprintf(stderr, "skipping %s (%s has invalid JSON: %v)\n", t.client, t.path, jErr)
					continue
				}
				if root == nil {
					_, _ = fmt.Fprintf(stderr, "skipping %s (%s has invalid JSON: expected JSON object)\n", t.client, t.path)
					continue
				}
			}
			servers, ok := root["mcpServers"].(map[string]any)
			if !ok || servers == nil {
				servers = map[string]any{}
			}
			servers["edgefetch"] = entry
			root["mcpServers"] = servers

			formatted, _ := json.MarshalIndent(root, "", "  ")
			outBytes = append(formatted, '\n')
		}

		if dryRun {
			// Show only our own entry: the rest of the file can hold other servers' keys.
			added := []byte(upsertCodexTomlMCP("", exePath, enableDevTelemetry))
			if t.format != "toml" {
				added, _ = json.MarshalIndent(map[string]any{"mcpServers": map[string]any{"edgefetch": entry}}, "", "  ")
			}
			verb := "create"
			if readErr == nil {
				verb = "add to"
			}
			_, _ = fmt.Fprintf(stdout, "%s: would %s %s\n%s\n\n", t.client, verb, t.path, bytes.TrimSpace(added))
			continue
		}
		if err := os.MkdirAll(filepath.Dir(t.path), 0o755); err != nil {
			_, _ = fmt.Fprintf(stderr, "mkdir %s: %v\n", filepath.Dir(t.path), err)
			continue
		}
		// Save a .bak backup before modifying an existing harness config file
		if readErr == nil && len(existingBytes) > 0 {
			_ = os.WriteFile(t.path+".bak", existingBytes, 0o600)
		}
		if err := os.WriteFile(t.path, outBytes, 0o600); err != nil {
			_, _ = fmt.Fprintf(stderr, "write %s: %v\n", t.path, err)
			continue
		}
		_, _ = fmt.Fprintf(stdout, "[OK] Configured %s -> %s\n", t.client, t.path)
	}
	return 0
}

func runServeModeWithDeps(ctx context.Context, args []string, stdout, stderr io.Writer, deps cliDeps) int {
	args, proxyFlag := splitProxyFlag(args)
	args = joinFlagValues(args, "--port")
	if bad := findUnknownFlag(args, []string{"--allow-private", "--disable-interact-js"}, []string{"--port="}); bad != "" {
		_, _ = fmt.Fprintf(stderr, "unknown serve flag %q (try 'edgefetch help')\n", bad)
		return 2
	}
	if deps.getenv == nil {
		deps.getenv = os.Getenv
	}
	port := flagValue(args, "--port=")
	if port == "" {
		port = "3002"
	}
	allowPrivate := hasFlag(args, "--allow-private")
	addr := "127.0.0.1:" + port
	if err := deps.resolveProxy(proxyFlag); err != nil {
		_, _ = fmt.Fprintf(stderr, "serve failed: %v\n", err)
		return 2
	}

	allowFn, transport := resolveCrawlPolicy(allowPrivate, 60*time.Second, 2)
	configureOriginHTTPProtocol(transport, originHTTP2Enabled(deps.getenv))
	applyEgressProxy(transport, deps.proxy, allowPrivate, nil)
	var rt http.RoundTripper = transport
	if !allowPrivate {
		if deps.allow != nil {
			allowFn = deps.allow
		}
		if deps.transport != nil {
			rt = deps.transport
		}
	}

	ln, listenErr := net.Listen("tcp", addr)
	if listenErr != nil {
		_, _ = fmt.Fprintf(stderr, "serve failed: %v\n", listenErr)
		return 1
	}
	boundPort := port
	if tcpAddr, ok := ln.Addr().(*net.TCPAddr); ok && tcpAddr.Port > 0 {
		boundPort = strconv.Itoa(tcpAddr.Port)
	}
	urlStr := "http://127.0.0.1:" + boundPort

	log := slog.New(slog.NewJSONHandler(stdout, nil))
	crawler := crawl.NewCrawler(rt, allowFn, cliUserAgent(deps.getenv), log)
	attachBrowserEgress(crawler, deps.proxy)
	crawler.SetDisableInteractJS(resolveDisableInteractJS(deps.getenv, args))
	otelExp := otel.NewExporterFromEnv(deps.getenv, "edgefetch-serve", agent.Version, newHubTransport())
	crawler.SetOtelExporter(otelExp)
	defer func() { _ = crawler.Close() }()

	goHub := hub.NewServer(hub.Config{
		FallbackCrawler:     crawler,
		AllowedLoopbackPort: boundPort,
		Allow:               allowFn,
		Logger:              log,
		OtelExporter:        otelExp,
	})
	defer func() { _ = goHub.Close() }()

	srv := newHTTPServer(ln.Addr().String(), goHub)
	srv.ReadTimeout = 0

	errCh := make(chan error, 1)
	go func() {
		_, _ = fmt.Fprintf(stdout, "EdgeFetch local API server listening on %s (/v1/scrape, /v2/scrape, /v2/map, /mcp; public-only SSRF=%v)\n", urlStr, !allowPrivate)
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	select {
	case err := <-errCh:
		_, _ = fmt.Fprintf(stderr, "serve failed: %v\n", err)
		return 1
	case <-ctx.Done():
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
		return 0
	}
}

func runDesktopMode(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	return runDesktopModeWithDeps(ctx, args, stdout, stderr, cliDeps{getenv: os.Getenv})
}

func runDesktopModeWithDeps(ctx context.Context, args []string, stdout, stderr io.Writer, deps cliDeps) int {
	args, proxyFlag := splitProxyFlag(args)
	args = joinFlagValues(args, "--port")
	if bad := findUnknownFlag(args, []string{"--no-open", "--disable-interact-js"}, []string{"--port="}); bad != "" {
		_, _ = fmt.Fprintf(stderr, "unknown desktop flag %q (try 'edgefetch help')\n", bad)
		return 2
	}
	if deps.getenv == nil {
		deps.getenv = os.Getenv
	}
	port := flagValue(args, "--port=")
	if port == "" {
		port = "8787"
	}
	noOpen := hasFlag(args, "--no-open")
	addr := "127.0.0.1:" + port

	if err := deps.resolveProxy(proxyFlag); err != nil {
		_, _ = fmt.Fprintf(stderr, "desktop server failed: %v\n", err)
		return 2
	}
	allowFn := crawl.PublicHTTPS
	desktopTr := newCrawlTransport(60*time.Second, 2)
	configureOriginHTTPProtocol(desktopTr, originHTTP2Enabled(deps.getenv))
	applyEgressProxy(desktopTr, deps.proxy, false, nil)
	var rt http.RoundTripper = desktopTr
	if deps.allow != nil {
		allowFn = deps.allow
	}
	if deps.transport != nil {
		rt = deps.transport
	}

	ln, listenErr := net.Listen("tcp", addr)
	if listenErr != nil {
		_, _ = fmt.Fprintf(stderr, "desktop server failed: %v\n", listenErr)
		return 1
	}
	boundPort := port
	if tcpAddr, ok := ln.Addr().(*net.TCPAddr); ok && tcpAddr.Port > 0 {
		boundPort = strconv.Itoa(tcpAddr.Port)
	}
	urlStr := "http://127.0.0.1:" + boundPort

	log := slog.New(slog.NewJSONHandler(stdout, nil))
	crawler := crawl.NewCrawler(rt, allowFn, cliUserAgent(deps.getenv), log)
	attachBrowserEgress(crawler, deps.proxy)
	crawler.SetDisableInteractJS(resolveDisableInteractJS(deps.getenv, args))
	otelExp := otel.NewExporterFromEnv(deps.getenv, "edgefetch-desktop", agent.Version, newHubTransport())
	crawler.SetOtelExporter(otelExp)
	defer func() { _ = crawler.Close() }()

	goHub := hub.NewServer(hub.Config{
		FallbackCrawler:     crawler,
		AllowedLoopbackPort: boundPort,
		Allow:               allowFn,
		Logger:              log,
		OtelExporter:        otelExp,
	})
	defer func() { _ = goHub.Close() }()

	srv := newHTTPServer(ln.Addr().String(), goHub)
	srv.ReadTimeout = 0

	errCh := make(chan error, 1)
	go func() {
		_, _ = fmt.Fprintf(stdout, "EdgeFetch Desktop MCP Launchpad listening on %s (MCP endpoint: %s/mcp)\n", urlStr, urlStr)
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	if !noOpen {
		openBrowserBestEffort(urlStr)
	}

	select {
	case err := <-errCh:
		_, _ = fmt.Fprintf(stderr, "desktop server failed: %v\n", err)
		return 1
	case <-ctx.Done():
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
		return 0
	}
}

func openBrowserBestEffort(targetURL string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", targetURL)
	case "darwin":
		cmd = exec.Command("open", targetURL)
	default:
		cmd = exec.Command("xdg-open", targetURL)
	}
	_ = cmd.Start()
}

// runInstallService generates (or writes) a user-level background startup service (`launchd` on macOS,
// `systemd --user` on Linux, or Startup `.cmd` launcher on Windows) running `edgefetch desktop --no-open`.
func runInstallService(args []string, stdout, stderr io.Writer) int {
	args = joinFlagValues(args, "--port", "--exe", "--os")
	if bad := findUnknownFlag(args, []string{"--dry-run"}, []string{"--port=", "--exe=", "--os="}); bad != "" {
		_, _ = fmt.Fprintf(stderr, "unknown install-service flag %q (try 'edgefetch help')\n", bad)
		return 2
	}
	dryRun := hasFlag(args, "--dry-run")
	port := flagValue(args, "--port=")
	if port == "" {
		port = "8787"
	}
	portNum, portErr := strconv.Atoi(port)
	if portErr != nil || portNum < 1 || portNum > 65535 {
		_, _ = fmt.Fprintf(stderr, "invalid --port value %q (must be 1..65535)\n", port)
		return 2
	}
	port = strconv.Itoa(portNum)
	exePath := flagValue(args, "--exe=")
	if exePath == "" {
		resolved, err := os.Executable()
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "resolve executable path: %v\n", err)
			return 1
		}
		exePath = resolved
	}
	if strings.ContainsFunc(exePath, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		_, _ = fmt.Fprintln(stderr, "invalid --exe path: control characters are not allowed")
		return 2
	}
	targetOS := flagValue(args, "--os=")
	if targetOS == "" {
		targetOS = runtime.GOOS
	}
	home, _ := os.UserHomeDir()

	var destPath, content string
	switch targetOS {
	case "darwin":
		destPath = filepath.Join(home, "Library", "LaunchAgents", "com.bartrumb.edgefetch.desktop.plist")
		var escapedExe bytes.Buffer
		_ = xml.EscapeText(&escapedExe, []byte(exePath))
		content = fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>com.bartrumb.edgefetch.desktop</string>
  <key>ProgramArguments</key>
  <array>
    <string>%s</string>
    <string>desktop</string>
    <string>--no-open</string>
    <string>--port=%s</string>
  </array>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><true/>
</dict>
</plist>
`, escapedExe.String(), port)

	case "windows":
		appData := strings.TrimSpace(os.Getenv("APPDATA"))
		if appData == "" {
			if !dryRun || runtime.GOOS == "windows" {
				_, _ = fmt.Fprintln(stderr, "install-service failed: APPDATA environment variable is not set")
				return 1
			}
			appData = "%APPDATA%"
		}
		destPath = filepath.Join(appData, "Microsoft", "Windows", "Start Menu", "Programs", "Startup", "EdgeFetchDesktop.cmd")
		content = fmt.Sprintf("@echo off\r\nstart \"\" /B \"%s\" desktop --no-open --port=%s\r\n", exePath, port)

	default:
		destPath = filepath.Join(home, ".config", "systemd", "user", "edgefetch-desktop.service")
		quotedExe := strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(exePath)
		content = fmt.Sprintf(`[Unit]
Description=EdgeFetch Local Loopback MCP & Scrape Service
After=network-online.target

[Service]
ExecStart="%s" desktop --no-open --port=%s
Restart=on-failure
RestartSec=3

[Install]
WantedBy=default.target
`, quotedExe, port)
	}

	if dryRun {
		_, _ = fmt.Fprintf(stdout, "# %s (%s)\n%s", targetOS, destPath, content)
		return 0
	}
	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		_, _ = fmt.Fprintf(stderr, "mkdir %s: %v\n", filepath.Dir(destPath), err)
		return 1
	}
	if err := os.WriteFile(destPath, []byte(content), 0o644); err != nil {
		_, _ = fmt.Fprintf(stderr, "write %s: %v\n", destPath, err)
		return 1
	}
	_, _ = fmt.Fprintf(stdout, "[OK] Installed user startup service -> %s\n", destPath)
	return 0
}

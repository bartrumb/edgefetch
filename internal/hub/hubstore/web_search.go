package hubstore

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/otel"
	"github.com/bartrumb/edgefetch/v2/internal/rerank"
	"github.com/bartrumb/edgefetch/v2/internal/websearch"
)

// ErrInvalidSearchQuery indicates an empty or oversized search query.
var ErrInvalidSearchQuery = errors.New("hubstore: search query must be 1..500 characters")

// ErrSearchNotConfigured indicates no search provider or collection is available.
var ErrSearchNotConfigured = errors.New("hubstore: no search providers configured")

// SearchConfig holds provider credentials, the local BM25 collection index, the HTTP client and the OTLP exporter.
// Provider request building, reply parsing, planning and fusion are shared with the Cloudflare hub (package websearch).
type SearchConfig struct {
	SearxngURL    string
	SerperAPIKey  string
	BraveAPIKey   string
	TavilyAPIKey  string
	CeramicAPIKey string
	// Cloudflare Web Search over REST (CLOUDFLARE_ACCOUNT_ID + CLOUDFLARE_WEBSEARCH_API_TOKEN).
	CloudflareAccountID string
	CloudflareAPIToken  string
	CloudflareEngine    string
	CloudflareGatewayID string
	CloudflareBYOKAlias string
	CollectionIndex     *CollectionIndex
	OperatorClient      *http.Client
	OtelExporter        *otel.Exporter
	// DefaultMode is the strategy when a request names none: "rrf" for direct search surfaces.
	DefaultMode string
	// EnvDefaultMode is SEARCH_DEFAULT_MODE; BraveDisabled is SEARCH_DISABLE_BRAVE.
	EnvDefaultMode string
	BraveDisabled  bool
	// OpenRouterAPIKey and RerankModel (SEARCH_RERANK_MODEL) enable a cross-encoder rerank of the fused head; any
	// rerank failure keeps the fused order.
	OpenRouterAPIKey string
	RerankModel      string
	// MonthCaps are the operator's SEARCH_BUDGET_<PROVIDER>_USD_MONTH settings by provider.
	MonthCaps map[string]string
	// DataDir persists search spend and provider health under `<DataDir>/state/search_health.json` when non-empty.
	DataDir string
	// State overrides the default/DataDir SearchState when explicitly provided.
	State *SearchState
}

// SearchParams configures one search. Payload, when set, is the caller's JSON body and wins over the typed fields.
type SearchParams struct {
	Query     string   `json:"query"`
	Limit     int      `json:"limit"`
	Sources   []string `json:"sources,omitempty"`
	Providers []string `json:"providers,omitempty"`
	Category  string   `json:"category,omitempty"`
	TimeRange string   `json:"timeRange,omitempty"`
	Country   string   `json:"country,omitempty"`
	Language  string   `json:"language,omitempty"`
	// Rerank is the per-request rerank option (false, true or a model ID; see rerank.Choose). Absent uses
	// SearchConfig.RerankModel.
	Rerank  json.RawMessage `json:"rerank,omitempty"`
	Payload json.RawMessage `json:"-"`
	// Collections are the stored collections to read, and CollectionsChosen is set when the caller named them.
	Collections       []websearch.StoredCollection `json:"-"`
	CollectionsChosen bool                         `json:"-"`
	// Private keeps this search out of the cache that all users share.
	Private bool   `json:"-"`
	UserID  string `json:"-"`
}

func (p SearchParams) payload() (json.RawMessage, error) {
	if len(p.Payload) > 0 {
		return p.Payload, nil
	}
	m := map[string]any{"query": p.Query}
	if p.Limit > 0 {
		m["maxResults"] = p.Limit
	}
	if list := append(slices.Clone(p.Sources), p.Providers...); len(list) > 0 {
		m["providers"] = list
	}
	for k, v := range map[string]string{"timeRange": p.TimeRange, "country": p.Country, "language": p.Language, "category": p.Category} {
		if v != "" {
			m[k] = v
		}
	}
	if len(p.Rerank) > 0 {
		m["rerank"] = p.Rerank
	}
	return json.Marshal(m)
}

func (cfg SearchConfig) configured() map[string]bool {
	return map[string]bool{
		"serper":     strings.TrimSpace(cfg.SerperAPIKey) != "",
		"brave":      strings.TrimSpace(cfg.BraveAPIKey) != "",
		"tavily":     strings.TrimSpace(cfg.TavilyAPIKey) != "",
		"searxng":    strings.TrimSpace(cfg.SearxngURL) != "",
		"ceramic":    strings.TrimSpace(cfg.CeramicAPIKey) != "",
		"cloudflare": strings.TrimSpace(cfg.CloudflareAccountID) != "" && strings.TrimSpace(cfg.CloudflareAPIToken) != "",
	}
}

func (cfg SearchConfig) secret(env string) string {
	switch env {
	case "SERPER_API_KEY":
		return strings.TrimSpace(cfg.SerperAPIKey)
	case "BRAVE_API_KEY":
		return strings.TrimSpace(cfg.BraveAPIKey)
	case "TAVILY_API_KEY":
		return strings.TrimSpace(cfg.TavilyAPIKey)
	case "CERAMIC_API_KEY":
		return strings.TrimSpace(cfg.CeramicAPIKey)
	case "CLOUDFLARE_WEBSEARCH_API_TOKEN":
		return strings.TrimSpace(cfg.CloudflareAPIToken)
	}
	return ""
}

func (cfg SearchConfig) vars() map[string]string {
	return map[string]string{
		"baseUrl":   cfg.SearxngURL,
		"accountId": cfg.CloudflareAccountID,
		"engine":    cfg.CloudflareEngine,
		"gatewayId": cfg.CloudflareGatewayID,
		"byokAlias": cfg.CloudflareBYOKAlias,
	}
}

// outcome is how a call of a search ended.
type outcome = websearch.SearchEvent

// call makes one call of a search.
func (cfg SearchConfig) call(ctx context.Context, client *http.Client, c websearch.SearchCall) outcome {
	switch {
	case c.Cache != nil:
		if c.Cache.Provider == "__fused__" {
			snap, hit := fusedCacheGet(c.Cache.Key, time.Duration(c.Cache.MaxAgeMs)*time.Millisecond, time.Now())
			return outcome{StoredFused: snap, CacheHit: hit}
		}
		items, hit := cacheGet(c.Cache.Key, time.Duration(c.Cache.MaxAgeMs)*time.Millisecond, time.Now())
		return outcome{Stored: items, CacheHit: hit}
	case c.Collection != nil:
		var out outcome
		for _, h := range cfg.CollectionIndex.Search(c.Collection.Key, c.Collection.Query, c.Collection.Limit, "") {
			out.Hits = append(out.Hits, websearch.CollectionHit{URL: h.URL, Title: h.Title, Snippet: h.Snippet})
		}
		return out
	case c.Provider != nil:
		return cfg.askProvider(ctx, client, c.Provider)
	case c.Rerank != nil:
		status, body, failure := rerank.Send(ctx, client, cfg.OpenRouterAPIKey, c.Rerank)
		return outcome{Status: status, Body: string(body), Failure: failure}
	}
	return outcome{Failure: "unavailable"}
}

// askProvider sends one request to a provider, with its secret and under a span.
func noRedirectHTTPClient(client *http.Client) *http.Client {
	base := http.DefaultClient
	if client != nil {
		base = client
	}
	cp := *base
	cp.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return &cp
}

func (cfg SearchConfig) askProvider(ctx context.Context, client *http.Client, c *websearch.ProviderCall) outcome {
	targetURL := c.URL
	headers := c.Headers
	parsedURL, parseErr := url.Parse(targetURL)
	hasCreds := false
	if parseErr == nil && parsedURL.User != nil {
		hasCreds = true
		user := parsedURL.User.Username()
		pass, _ := parsedURL.User.Password()
		parsedURL.User = nil
		targetURL = parsedURL.String()
		if _, exists := headers["Authorization"]; !exists {
			headers = maps.Clone(headers)
			if headers == nil {
				headers = map[string]string{}
			}
			headers["Authorization"] = "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+pass))
		}
	}
	spanURL := targetURL
	if parseErr != nil {
		spanURL = ""
	}
	ctx, span, _ := otel.StartChildSpan(ctx, cfg.OtelExporter, "edgefetch.search."+c.Provider, 3, map[string]any{
		"search.provider": c.Provider, "http.request.method": c.Method, "url.full": spanURL,
	})
	ctx, cancel := context.WithTimeout(ctx, time.Duration(c.TimeoutMs)*time.Millisecond)
	defer cancel()
	fail := func(what string) outcome {
		span.End(false, c.Provider+what)
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			what = "_timeout"
		}
		return outcome{Failure: c.Provider + what}
	}
	req, err := http.NewRequestWithContext(ctx, c.Method, targetURL, strings.NewReader(c.Body))
	if err != nil {
		return fail("_request_build_error")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	doClient := client
	if c.SecretEnv != "" || hasCreds || req.Header.Get("Authorization") != "" {
		if c.SecretEnv != "" {
			req.Header.Set(c.SecretHeader, c.SecretPrefix+cfg.secret(c.SecretEnv))
		}
		doClient = noRedirectHTTPClient(client)
	}
	resp, err := doClient.Do(req)
	if err != nil {
		return fail("_transport_error")
	}
	defer func() { _ = resp.Body.Close() }()
	span.SetAttribute("http.response.status_code", resp.StatusCode)
	body, err := io.ReadAll(io.LimitReader(resp.Body, websearch.MaxReplyBytes))
	if err != nil {
		return fail("_read_error")
	}
	span.End(resp.StatusCode >= 200 && resp.StatusCode < 300, "")
	return outcome{Status: resp.StatusCode, RetryAfter: resp.Header.Get("Retry-After"), Body: string(body)}
}

// ExecuteWebSearch runs a search (websearch.Search): it makes the calls that the search asks for, and reports how each
// one ended.
func ExecuteWebSearch(ctx context.Context, cfg SearchConfig, p SearchParams) (*websearch.SearchReply, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel() // ends the calls that the reply did not wait for
	payload, err := p.payload()
	if err != nil {
		return nil, ErrInvalidSearchQuery
	}
	client := cfg.OperatorClient
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	now := time.Now()
	st := cfg.State
	if st == nil {
		if strings.TrimSpace(cfg.DataDir) != "" {
			st = searchStateForDir(cfg.DataDir)
		} else {
			st = defaultSearchState
		}
	}
	health := st.Health()
	search, next := websearch.StartSearch(health, websearch.SearchInput{
		PlanInput: websearch.PlanInput{
			NowMs: now.UnixMilli(), Payload: payload, Configured: cfg.configured(), CloudflareEngine: cfg.CloudflareEngine,
			MonthCaps: cfg.MonthCaps, MonthSpentUSD: st.MonthSpend(now), SpendKnown: true, EnvDefaultMode: cfg.EnvDefaultMode,
			BraveDisabled: cfg.BraveDisabled, DefaultMode: cfg.DefaultMode, HasCollectionSearch: cfg.CollectionIndex != nil,
		},
		Collections: p.Collections, CollectionsChosen: p.CollectionsChosen, Private: p.Private, UserID: p.UserID, CacheName: "cache:memory", Vars: cfg.vars(),
		RerankModel: cfg.RerankModel, HasRerankKey: strings.TrimSpace(cfg.OpenRouterAPIKey) != "",
	})
	ended, isOver := make(chan outcome), make(chan struct{})
	defer close(isOver)
	for next.Reply == nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		for _, c := range next.Calls {
			go func() {
				out := cfg.call(ctx, client, c)
				out.ID = c.ID
				select {
				case ended <- out:
				case <-isOver:
				}
			}()
		}
		var timer *time.Timer
		var waited <-chan time.Time
		if next.WaitMs > 0 {
			timer = time.NewTimer(time.Duration(next.WaitMs) * time.Millisecond)
			waited = timer.C
		}
		var out outcome
		select {
		case out = <-ended:
			if timer != nil {
				timer.Stop()
			}
		case <-waited:
		case <-ctx.Done():
			if timer != nil {
				timer.Stop()
			}
			return nil, ctx.Err()
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		out.NowMs = time.Now().UnixMilli()
		next = search.Step(health, out)
		if next.Store != nil {
			cachePut(next.Store.Key, next.Store.Items, time.Duration(next.Store.TTLMs)*time.Millisecond, time.Now())
		}
		if next.StoreFused != nil {
			fusedCachePut(next.StoreFused.Key, next.StoreFused.Snapshot, time.Duration(next.StoreFused.TTLMs)*time.Millisecond, time.Now())
		}
	}
	doneAt := time.Now()
	st.AddSpend(next.Reply.Spend, doneAt)
	st.RecordReply(next.Reply, doneAt)
	switch next.Reply.Status {
	case http.StatusOK:
		return next.Reply, nil
	case http.StatusBadRequest:
		return nil, ErrInvalidSearchQuery
	case http.StatusBadGateway, http.StatusServiceUnavailable:
		if next.Reply.Body["error"] == websearch.NotConfiguredError {
			return nil, ErrSearchNotConfigured
		}
		return next.Reply, nil
	}
	return nil, ErrSearchNotConfigured
}

package hubstore

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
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
	Collections       []SearchCollection `json:"-"`
	CollectionsChosen bool               `json:"-"`
	// Private keeps this search out of the cache that all users share.
	Private bool `json:"-"`
}

// SearchCollection is a stored collection, and what its user calls it.
type SearchCollection struct{ Key, Name string }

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

// callProvider sends one manifest-built request and parses the reply. A status listed in RetryOn repeats the request
// without its optional parameters (Brave plans without extra snippets).
func callProvider(ctx context.Context, cfg SearchConfig, client *http.Client, id string, in websearch.Input) ([]websearch.Hit, error) {
	in.Vars = cfg.vars()
	req, err := websearch.BuildRequest(id, in)
	if err != nil {
		return nil, err
	}
	if req.Skip {
		return nil, nil
	}
	headers := map[string]string{}
	for k, v := range req.Headers {
		headers[k] = v
	}
	if req.SecretEnv != "" {
		headers[req.SecretHeader] = req.SecretPrefix + cfg.secret(req.SecretEnv)
	}
	send := func(u, body string) (int, string, []byte, error) {
		return doTracedProviderRequest(ctx, cfg.OtelExporter, client, id, req.Method, u, headers, []byte(body), time.Duration(req.TimeoutMs)*time.Millisecond)
	}
	replicas := req.Replicas
	if len(replicas) == 0 {
		replicas = []websearch.Replica{{URL: req.URL, Body: req.Body, RetryURL: req.RetryURL, RetryBody: req.RetryBody, HTMLURL: req.HTMLURL}}
	}
	var lastErr error
	for _, rep := range replicas {
		status, retryAfter, body, err := send(rep.URL, rep.Body)
		if err == nil && rep.RetryURL != "" && slices.Contains(req.RetryOn, status) {
			status, retryAfter, body, err = send(rep.RetryURL, rep.RetryBody)
		}
		if err != nil || status >= 500 {
			// A transport error or 5xx moves on to the next replica.
			lastErr = err
			if err == nil {
				lastErr = errors.New(id + "_http_" + strconv.Itoa(status))
			}
			continue
		}
		reply := websearch.ParseReply(id, in, status, retryAfter, body)
		if rep.HTMLURL != "" && (reply.Error == id+"_parse_error" || status == http.StatusForbidden || status == http.StatusNotAcceptable) {
			// JSON output disabled on this instance: read its HTML results page instead.
			hs, _, hb, herr := send(rep.HTMLURL, "")
			if herr == nil {
				if hr := websearch.ParseHTMLReply(id, in, hs, hb); hr.Error == "" {
					return hr.Hits, nil
				}
			}
		}
		if reply.Error != "" {
			return nil, errors.New(reply.Error)
		}
		return reply.Hits, nil
	}
	return nil, lastErr
}

func doTracedProviderRequest(
	ctx context.Context,
	exp *otel.Exporter,
	client *http.Client,
	provider, method, reqURL string,
	headers map[string]string,
	bodyBytes []byte,
	timeout time.Duration,
) (status int, retryAfter string, body []byte, err error) {
	spanCtx, span, _ := otel.StartChildSpan(ctx, exp, "edgefetch.search."+provider, 3, map[string]any{
		"search.provider":     provider,
		"http.request.method": method,
		"url.full":            reqURL,
	})
	if timeout <= 0 {
		timeout = 12 * time.Second
	}
	reqCtx, cancel := context.WithTimeout(spanCtx, timeout)
	defer cancel()
	var rd io.Reader
	if len(bodyBytes) > 0 {
		rd = bytes.NewReader(bodyBytes)
	}
	req, rErr := http.NewRequestWithContext(reqCtx, method, reqURL, rd)
	if rErr != nil {
		span.End(false, provider+"_request_build_error")
		return 0, "", nil, errors.New(provider + "_request_build_error")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, dErr := client.Do(req)
	if dErr != nil {
		span.End(false, provider+"_transport_error")
		return 0, "", nil, errors.New(provider + "_transport_error")
	}
	defer func() { _ = resp.Body.Close() }()
	span.SetAttribute("http.response.status_code", resp.StatusCode)
	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, websearch.MaxReplyBytes))
	if readErr != nil {
		span.End(false, provider+"_read_error")
		return 0, "", nil, errors.New(provider + "_read_error")
	}
	span.End(resp.StatusCode >= 200 && resp.StatusCode < 300, "")
	return resp.StatusCode, resp.Header.Get("Retry-After"), raw, nil
}

// ExecuteWebSearch searches local BM25 collections and the configured providers with the shared plan (waterfall or
// parallel phases, Tavily as the paid fallback), fuses the lists with RRF, optionally reranks the head, and returns the
// top results.
func ExecuteWebSearch(ctx context.Context, cfg SearchConfig, p SearchParams) (map[string]any, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	payload, err := p.payload()
	if err != nil {
		return nil, ErrInvalidSearchQuery
	}
	collections := p.Collections
	if cfg.CollectionIndex == nil {
		collections = nil
	}
	started := time.Now()
	plan := websearch.MakePlan(websearch.PlanInput{
		Breakers:             health.snapshot(),
		NowMs:                started.UnixMilli(),
		MonthCaps:            cfg.MonthCaps,
		MonthSpentUSD:        health.monthSpent(started),
		SpendKnown:           true,
		Payload:              payload,
		Configured:           cfg.configured(),
		CloudflareEngine:     cfg.CloudflareEngine,
		EnvDefaultMode:       cfg.EnvDefaultMode,
		BraveDisabled:        cfg.BraveDisabled,
		DefaultMode:          cfg.DefaultMode,
		AllowLiveFetch:       false,
		CollectionsRequested: len(collections),
		HasCollectionSearch:  cfg.CollectionIndex != nil,
	})
	if !plan.OK {
		if plan.Status == http.StatusBadRequest {
			return nil, ErrInvalidSearchQuery
		}
		return nil, ErrSearchNotConfigured
	}
	health.store(plan.Breakers)
	client := cfg.OperatorClient
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	if plan.TimeoutMs > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(plan.TimeoutMs)*time.Millisecond)
		defer cancel()
	}
	filters := websearch.Filters{IncludeDomains: plan.EffectiveIncludeDomains, ExcludeDomains: plan.ExcludeDomains, SitePrefixes: plan.EdgeMap.SitePrefixes}

	var collectionLists []websearch.List
	var usedCollections []string
	for _, c := range collections {
		var hits []websearch.CollectionHit
		for _, h := range cfg.CollectionIndex.Search(c.Key, cmp.Or(plan.EdgeMap.FilterTerms, plan.Query), plan.MaxResults*3, "") {
			hits = append(hits, websearch.CollectionHit{URL: h.URL, Title: h.Title, Snippet: h.Snippet})
		}
		items := websearch.ShapeCollectionHits(hits, filters)
		if len(items) > 0 {
			usedCollections = append(usedCollections, "collection:"+c.Name)
		}
		if len(items) > 0 || p.CollectionsChosen {
			collectionLists = append(collectionLists, websearch.List{Provider: "collection:" + c.Name, Items: items})
		}
	}

	maxAge := time.Duration(plan.CacheMaxAgeMs) * time.Millisecond
	useCache := maxAge > 0 && !p.Private
	calls := slices.Clone(plan.Skipped)
	ask := func(id string) (websearch.Answer, websearch.CallRecord) {
		key := plan.CacheKeys[id]
		if useCache && key != "" {
			if hits, ok := cacheGet(key, maxAge, time.Now()); ok {
				return websearch.Answer{Provider: id, Items: itemsOf(hits), Cached: true}, websearch.CallRecord{Provider: id, Hits: len(hits), Cached: true}
			}
		}
		callStart := time.Now()
		hits, err := callProvider(ctx, cfg, client, id, plan.Inputs[id])
		rec := websearch.CallRecord{Provider: id, Ms: time.Since(callStart).Milliseconds(), Hits: len(hits), CostUSD: websearch.CostOf(id)}
		if err != nil {
			rec.Code = websearch.ErrorCode(err.Error())
		}
		rec.Breaker = health.record(rec, time.Now())
		if err == nil && useCache && key != "" {
			cachePut(key, hits, time.Duration(plan.CacheTTLMs)*time.Millisecond, time.Now())
		}
		return websearch.Answer{Provider: id, Items: itemsOf(hits), Failed: err != nil}, rec
	}
	var answers []websearch.Answer
	for step := 0; ctx.Err() == nil; {
		var ids []string
		if ids, step = plan.Next(step, answers, filters); len(ids) == 0 {
			break
		}
		found, records := make([]websearch.Answer, len(ids)), make([]websearch.CallRecord, len(ids))
		var wg sync.WaitGroup
		for i, id := range ids {
			wg.Go(func() { found[i], records[i] = ask(id) })
		}
		wg.Wait()
		answers, calls = append(answers, found...), append(calls, records...)
	}
	sources := websearch.SourcesOf(websearch.SourcesInput{
		Plan: plan, Filters: filters, Answers: answers, Collections: usedCollections, Caching: useCache && plan.HasExternal, CacheName: "cache:memory",
	})
	var lists []websearch.List
	for _, a := range answers {
		if !a.Failed {
			lists = append(lists, websearch.List{Provider: a.Provider, Items: a.Items})
		}
	}

	lists = append(lists, collectionLists...)
	pool := websearch.Fuse(websearch.FuseInput{Lists: lists, Filters: filters, Query: plan.Query, WikipediaResolver: plan.Wikipedia.Resolver, MaxResults: plan.MaxResults})

	var spentUSD float64
	for _, c := range calls {
		spentUSD += c.CostUSD
	}
	var rawRerank struct {
		Rerank json.RawMessage `json:"rerank"`
	}
	_ = json.Unmarshal(payload, &rawRerank)
	cands := make([]rerank.Candidate, len(pool))
	for i, e := range pool {
		cands[i] = rerank.Candidate{Title: e.Title, URL: e.URL, Snippet: e.Content}
	}
	decision := rerank.Decide(rerank.Asked{
		Option: rawRerank.Rerank, OperatorDefault: cfg.RerankModel, HasKey: strings.TrimSpace(cfg.OpenRouterAPIKey) != "",
		SpentUSD: spentUSD, BudgetUSD: plan.BudgetUSD, Query: plan.Query, Candidates: cands,
	})
	if decision.Unhonored {
		plan.Unhonored = append(plan.Unhonored, "rerank")
	}
	rerankInfo := decision.Info
	var order []int
	var blended []float64
	if req := decision.Request; req != nil {
		rerankStart := time.Now()
		var rErr error
		order, blended, rErr = rerank.Rerank(ctx, client, cfg.OpenRouterAPIKey, req)
		rerankInfo = &rerank.Info{Model: req.Model, Applied: rErr == nil, Candidates: req.N, LatencyMs: time.Since(rerankStart).Milliseconds()}
		if rErr != nil {
			rerankInfo.Fallback = rErr.Error()
		}
	}
	final := websearch.Finalize(pool, plan.MaxResults, order, blended, websearch.FinalizeOptions{Diversity: plan.Diversity, Detail: plan.Detail})

	providersUsed := []string{}
	for _, l := range lists {
		providersUsed = append(providersUsed, l.Provider)
	}
	out := make([]map[string]any, len(final))
	for i, r := range final {
		m := map[string]any{
			"url": r.URL, "title": r.Title, "description": r.Content, "content": r.Content, "snippet": r.Content,
			"score": r.Score, "provider": r.Provider, "providers": r.Providers,
		}
		if r.CanonicalTitle != "" {
			m["canonicalTitle"] = r.CanonicalTitle
		}
		if r.Lang != "" {
			m["lang"] = r.Lang
		}
		out[i] = m
	}
	resp := map[string]any{
		"ok": true, "query": plan.Query, "providersUsed": providersUsed, "via": cmp.Or(strings.Join(sources.Via, "+"), strings.Join(providersUsed, "+"), "search"), "cached": sources.Cached,
		"total": len(out), "results": out, "web": out,
	}
	if len(plan.Unhonored) > 0 {
		resp["unhonoredOptions"] = plan.Unhonored
	}
	var providerErrors []map[string]string
	for _, c := range calls {
		if c.Code != "" && !c.Skipped {
			providerErrors = append(providerErrors, map[string]string{"provider": c.Provider, "error": c.Code, "code": c.Code})
		}
	}
	if len(providerErrors) > 0 {
		resp["providerErrors"] = providerErrors
	}
	if rerankInfo != nil {
		resp["rerank"] = rerankInfo
	}
	resp["class"] = plan.Class
	sum := websearch.SummaryInput{Mode: plan.Mode, Class: plan.Class, Cache: sources.Cache, Calls: calls, TotalMs: time.Since(started).Milliseconds(), ResultCount: len(out)}
	if rerankInfo != nil {
		sum.RerankModel, sum.RerankMs, sum.RerankApplied = rerankInfo.Model, rerankInfo.LatencyMs, rerankInfo.Applied
	}
	summary := websearch.Summarize(sum)
	resp["trace"] = summary.Trace
	resp["costUsd"] = summary.CostUSD
	return resp, nil
}

func itemsOf(hits []websearch.Hit) []websearch.Item {
	items := make([]websearch.Item, len(hits))
	for i, h := range hits {
		items[i] = websearch.Item{URL: h.URL, FetchURL: h.FetchURL, Title: h.Title, Snippet: h.Snippet}
	}
	return items
}

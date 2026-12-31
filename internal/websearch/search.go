package websearch

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/rerank"
)

const (
	// siteMapGraceMs is how long a site map may still take once the search providers have found enough.
	siteMapGraceMs = 2_500
	// pageTextBudgetMs is the time for include_raw_content. A page that misses it keeps its snippet.
	pageTextBudgetMs = 15_000
	// maxPagesPerHost bounds the pages read of one host for include_raw_content. A node reads them one after the other,
	// so more would use up the time of the other hosts.
	maxPagesPerHost         = 2
	pageTextMaxAgeMs        = 3_600_000
	emptyProviderCacheTTLMs = 10 * 60 * 1000
)

// net/http would add megabytes to the WASM engine.
const (
	statusOK              = 200
	statusBadRequest      = 400
	statusForbidden       = 403
	statusNotAcceptable   = 406
	statusTooManyRequests = 429
)

// SearchInput is one search, and what the hub has for it.
type SearchInput struct {
	PlanInput
	// Collections are the stored collections to read. CollectionsChosen is set when the caller named them.
	Collections       []StoredCollection `json:"collections,omitempty"`
	CollectionsChosen bool               `json:"collectionsChosen,omitempty"`
	// Private keeps the search out of the cache and the statistics that all users share.
	Private bool `json:"private,omitempty"`
	// UserID scopes per-user cache keys for non-owner callers when they did not explicitly ask for visibility:"private".
	UserID string `json:"userId,omitempty"`
	// CacheName is what replies call the hub's cache of provider lists. Empty: the hub has none for this search.
	CacheName string `json:"cacheName,omitempty"`
	// IsUnpaced is for a caller that answers the provider requests itself.
	IsUnpaced bool `json:"isUnpaced,omitempty"`
	// Vars are the operator's settings for the providers (see Input.Vars).
	Vars map[string]string `json:"vars,omitempty"`
	// HasBinding is set when the hub reaches Cloudflare's search through its Workers AI binding.
	HasBinding   bool   `json:"hasBinding,omitempty"`
	RerankModel  string `json:"rerankModel,omitempty"` // the operator's default
	HasRerankKey bool   `json:"hasRerankKey,omitempty"`
}

// StoredCollection is a stored collection, and what its user calls it.
type StoredCollection struct {
	Key  string `json:"key"`
	Name string `json:"name"`
}

// Search is one web search without any I/O. It says which calls to make, takes their outcomes one by one, and ends with
// the reply. Both hubs run it: the Go hub in memory, and the Cloudflare hub through WASM with the state as JSON.
type Search struct {
	Plan    Plan    `json:"plan"`
	Filters Filters `json:"filters"`
	Want    wanted  `json:"want"`
	Phase   phase   `json:"phase"`

	LastID int               `json:"lastId"`
	Open   map[int]*openCall `json:"open"`

	// The sources, each in its own place, so that the order in which they answer does not matter.
	Answers     []Answer        `json:"answers"`
	Calls       []CallRecord    `json:"calls"` // Plan.Skipped, then one for each answer
	Maps        []List          `json:"maps"`
	Collections []List          `json:"collections"`
	MapErrors   []ProviderError `json:"mapErrors,omitempty"`
	NextStep    int             `json:"nextStep"`
	AllAsked    bool            `json:"allAsked"`
	GraceUntil  int64           `json:"graceUntil,omitempty"`

	Sources Sources      `json:"sources"`
	Lists   []List       `json:"lists,omitempty"`
	Pool    []Entry      `json:"pool,omitempty"`
	Rerank  *rerank.Info `json:"rerank,omitempty"`
	Order   []int        `json:"order,omitempty"`
	Scores  []float64    `json:"scores,omitempty"`
	Results []Result     `json:"results,omitempty"`
	// TextVia is what read the pages for include_raw_content.
	TextVia         string              `json:"textVia,omitempty"`
	FusedCacheKey   string              `json:"fusedCacheKey,omitempty"`
	FusedCacheAsked bool                `json:"fusedCacheAsked,omitempty"`
	PendingFused    *FusedCacheSnapshot `json:"pendingFused,omitempty"`

	health *Health
}

// wanted is what the request and the hub say about a search beyond its plan.
type wanted struct {
	StartedAt         int64             `json:"startedAt"`
	Private           bool              `json:"private,omitempty"`
	TenantCache       bool              `json:"tenantCache,omitempty"`
	CacheName         string            `json:"cacheName,omitempty"`
	IsUnpaced         bool              `json:"isUnpaced,omitempty"`
	Vars              map[string]string `json:"vars,omitempty"`
	HasBinding        bool              `json:"hasBinding,omitempty"`
	RerankModel       string            `json:"rerankModel,omitempty"`
	HasRerankKey      bool              `json:"hasRerankKey,omitempty"`
	CollectionsChosen bool              `json:"collectionsChosen,omitempty"`

	LiveFetch   bool            `json:"liveFetch,omitempty"`
	Rerank      json.RawMessage `json:"rerank,omitempty"`
	Target      any             `json:"target,omitempty"`
	Site        any             `json:"site,omitempty"`
	PageText    bool            `json:"pageText,omitempty"`
	Chunks      int             `json:"chunks,omitempty"`
	DropFlagged bool            `json:"dropFlagged,omitempty"`
}

type phase string

const (
	asksSources  phase = "sources"
	triesArticle phase = "article"
	reranks      phase = "rerank"
	readsPages   phase = "pages"
	isDone       phase = "done"
)

type callKind string

const (
	toFusedCache callKind = "fusedCache"
	toCache      callKind = "cache"
	toProvider   callKind = "provider"
	toCollection callKind = "collection"
	toSiteMap    callKind = "siteMap"
	toArticle    callKind = "article"
	toReranker   callKind = "rerank"
	toPages      callKind = "pages"
)

// openCall is a call that has not ended.
type openCall struct {
	Kind      callKind `json:"kind"`
	Slot      int      `json:"slot"` // its place in Answers, Maps or Collections
	StartedAt int64    `json:"startedAt"`
	// A provider call can take several requests: the reduced one, the next replica, the HTML page.
	Provider   string   `json:"provider,omitempty"`
	Request    *Request `json:"request,omitempty"`
	Replica    int      `json:"replica,omitempty"`
	Retried    bool     `json:"retried,omitempty"`
	Calls      int      `json:"calls,omitempty"`
	LastMs     int64    `json:"lastMs,omitempty"`
	PriorError string   `json:"priorError,omitempty"`
	// JSONFailure is set while the HTML page is read instead of JSON.
	JSONFailure string `json:"jsonFailure,omitempty"`
	// Queued waits for its turn at the provider, until SendAt.
	Queued *ProviderCall `json:"queued,omitempty"`
	SendAt int64         `json:"sendAt,omitempty"`

	SiteMap string          `json:"siteMap,omitempty"` // the host
	Rerank  *rerank.Request `json:"rerank,omitempty"`
}

// SearchCall is a call for the hub to make. One of its parts is set.
type SearchCall struct {
	ID         int             `json:"id"`
	Cache      *CacheCall      `json:"cache,omitempty"`
	Provider   *ProviderCall   `json:"provider,omitempty"`
	Collection *CollectionCall `json:"collection,omitempty"`
	Node       *NodeCall       `json:"node,omitempty"`
	Rerank     *rerank.Request `json:"rerank,omitempty"`
}

// CacheCall reads a provider's stored list, if it is no older than MaxAgeMs.
type CacheCall struct {
	Provider string `json:"provider"`
	Key      string `json:"key"`
	MaxAgeMs int64  `json:"maxAgeMs"`
}

// ProviderCall is a request to a search provider, without its secret.
type ProviderCall struct {
	Provider     string            `json:"provider"`
	Method       string            `json:"method"`
	URL          string            `json:"url,omitempty"`
	Headers      map[string]string `json:"headers,omitempty"`
	Body         string            `json:"body,omitempty"`
	SecretEnv    string            `json:"secretEnv,omitempty"`
	SecretHeader string            `json:"secretHeader,omitempty"`
	SecretPrefix string            `json:"secretPrefix,omitempty"`
	TimeoutMs    int               `json:"timeoutMs"`
	// Binding names the Workers AI method to call with BindingBody instead.
	Binding     string         `json:"binding,omitempty"`
	BindingBody map[string]any `json:"bindingBody,omitempty"`
}

// CollectionCall searches a stored collection.
type CollectionCall struct {
	Key   string `json:"key"`
	Query string `json:"query"`
	Limit int    `json:"limit"`
}

// NodeCall is a call that a node answers. Texts holds, by address, what a result says besides the text of its page.
type NodeCall struct {
	Path    string            `json:"path"`
	Purpose string            `json:"purpose"`
	Payload map[string]any    `json:"payload"`
	Texts   map[string]string `json:"texts,omitempty"`
}

// SearchEvent is how a call ended. ID 0 says that SearchAction.WaitMs is over.
type SearchEvent struct {
	ID    int   `json:"id"`
	NowMs int64 `json:"nowMs"`
	// Failure says why there is no reply.
	Failure string `json:"failure,omitempty"`

	// From a provider or the reranker.
	Status     int    `json:"status,omitempty"`
	RetryAfter string `json:"retryAfter,omitempty"`
	Body       string `json:"body,omitempty"`

	Stored      []Item              `json:"stored,omitempty"`      // from the cache
	StoredFused *FusedCacheSnapshot `json:"storedFused,omitempty"` // from the post-rerank fused cache
	CacheHit    bool                `json:"cacheHit,omitempty"`    // true when the cache held an entry (even an empty 0-hit list)

	Hits []CollectionHit `json:"hits,omitempty"` // of a collection

	// From a node.
	Via      string       `json:"via,omitempty"`
	Entries  []MapEntry   `json:"entries,omitempty"`
	FinalURL string       `json:"finalUrl,omitempty"`
	Pages    []PageMarkup `json:"pages,omitempty"`
}

// PageMarkup names the signs of prompt injection in a result and the text of its page.
type PageMarkup struct {
	URL      string   `json:"url"`
	Triggers []string `json:"triggers"`
}

// SearchAction is what the hub does next. It starts Calls, and reports the first of all open calls that ends, or that
// WaitMs is over. The search is over when Reply is set, whatever is still open.
type SearchAction struct {
	Calls []SearchCall `json:"calls,omitempty"`
	// WaitMs is the longest wait for an open call. 0 is no limit.
	WaitMs     int64        `json:"waitMs,omitempty"`
	Store      *StoredList  `json:"store,omitempty"`      // for the provider cache
	StoreFused *StoredFused `json:"storeFused,omitempty"` // for the post-rerank fused cache
	Reply      *SearchReply `json:"reply,omitempty"`
}

// FusedProviderHit records one external provider's hit count inside a cached post-rerank search snapshot.
type FusedProviderHit struct {
	Provider string `json:"provider"`
	Hits     int    `json:"hits"`
}

// FusedCacheSnapshot is the complete post-fusion, post-rerank search output stored in search_cache so warm repeat
// queries skip live edge-map discovery and live reranker API calls.
type FusedCacheSnapshot struct {
	Results         []Result           `json:"results"`
	Providers       []FusedProviderHit `json:"providers,omitempty"`
	Maps            []string           `json:"maps,omitempty"`
	WikiVia         string             `json:"wikiVia,omitempty"`
	Rerank          *rerank.Info       `json:"rerank,omitempty"`
	RerankUnhonored bool               `json:"rerankUnhonored,omitempty"`
}

// StoredFused is a post-rerank fused search snapshot for the cache.
type StoredFused struct {
	Key      string             `json:"key"`
	Snapshot FusedCacheSnapshot `json:"snapshot"`
	TTLMs    int64              `json:"ttlMs"`
}

// StoredList is a provider's list for the cache.
type StoredList struct {
	Key   string `json:"key"`
	Items []Item `json:"items"`
	TTLMs int64  `json:"ttlMs"`
}

// ProviderError names a source that failed, with a stable code.
type ProviderError struct {
	Provider string `json:"provider"`
	Error    string `json:"error"`
}

// SearchReply is the answer to the caller.
type SearchReply struct {
	Status int            `json:"status"`
	Via    string         `json:"via"`
	Body   map[string]any `json:"body"`
	// Sources are all that was asked, whether or not it helped.
	Sources []string `json:"sources,omitempty"`
	// Attributes are for the span of the search.
	Attributes map[string]any `json:"attributes,omitempty"`
	// Telemetry is the row to store, unless the search was private. Query is what to hash for it.
	Telemetry *Summary `json:"telemetry,omitempty"`
	Query     string   `json:"query,omitempty"`
	// Spend counts against the operator's monthly budgets, also when the search was private.
	Spend []ProviderSpend `json:"spend,omitempty"`
	// OperatorHint is for hub server logs only when search_backend_unavailable; never echoed inside Body.
	OperatorHint string `json:"operatorHint,omitempty"`
}

// ProviderSpend is what a call to a provider cost.
type ProviderSpend struct {
	Provider string  `json:"provider"`
	CostUSD  float64 `json:"costUsd"`
}

// StartSearch plans a search and returns its first calls, or at once the reply that refuses it.
func StartSearch(h *Health, in SearchInput) (*Search, SearchAction) {
	in.PlanInput.normalizeSurfacePolicy()
	if !in.HasCollectionSearch {
		in.Collections = nil
	}
	in.CollectionsRequested = len(in.Collections)
	plan := h.plan(in.PlanInput)
	if !plan.OK {
		return &Search{Phase: isDone}, SearchAction{Reply: refusal(plan, in.Private)}
	}
	want := readWanted(in)
	if want.TenantCache {
		uid := strings.TrimSpace(in.UserID)
		for id, key := range plan.CacheKeys {
			if key != "" {
				plan.CacheKeys[id] = "private:" + uid + ":" + key
			}
		}
	}
	s := &Search{
		Plan:    plan,
		Filters: Filters{IncludeDomains: plan.EffectiveIncludeDomains, ExcludeDomains: plan.ExcludeDomains, SitePrefixes: plan.EdgeMap.SitePrefixes},
		Want:    want,
		Phase:   asksSources,
		Open:    map[int]*openCall{},
		Calls:   slices.Clone(plan.Skipped),
		health:  h,
	}
	var act SearchAction
	for i, c := range in.Collections {
		s.Collections = append(s.Collections, List{Provider: "collection:" + c.Name})
		s.start(&act, &openCall{Kind: toCollection, Slot: i}, SearchCall{Collection: &CollectionCall{
			Key: c.Key, Query: cmp.Or(plan.EdgeMap.FilterTerms, plan.Query), Limit: plan.MaxResults * 3,
		}})
	}
	if s.isCaching() && !want.CollectionsChosen {
		s.FusedCacheKey = buildFusedCacheKey(plan, want, strings.TrimSpace(in.UserID))
		s.FusedCacheAsked = true
		s.start(&act, &openCall{Kind: toFusedCache, Provider: "__fused__"}, SearchCall{
			Cache: &CacheCall{Provider: "__fused__", Key: s.FusedCacheKey, MaxAgeMs: plan.CacheMaxAgeMs},
		})
		return s, act
	}
	s.startSiteMaps(&act)
	s.goOn(in.NowMs, &act)
	return s, act
}

func buildFusedCacheKey(plan Plan, want wanted, uid string) string {
	b, _ := json.Marshal(struct {
		Q          string           `json:"q"`
		Mode       string           `json:"mode"`
		Class      string           `json:"class"`
		Max        int              `json:"max"`
		Div        bool             `json:"div"`
		Detail     string           `json:"detail"`
		Phases     [][]string       `json:"phases"`
		Fallback   []string         `json:"fallback"`
		Inc        []string         `json:"inc"`
		Exc        []string         `json:"exc"`
		EdgeMap    any              `json:"edgeMap"`
		CanEdgeMap bool             `json:"canEdgeMap"`
		Wiki       bool             `json:"wiki"`
		WikiGuess  string           `json:"wikiGuess"`
		Inputs     map[string]Input `json:"inputs"`
		RerankKey  bool             `json:"rerankKey"`
		RerankMod  string           `json:"rerankMod"`
		RerankOpt  string           `json:"rerankOpt"`
		Budget     float64          `json:"budget"`
		Target     any              `json:"target"`
		Site       any              `json:"site"`
		LiveFetch  bool             `json:"liveFetch"`
		SearchType string           `json:"searchType,omitempty"`
	}{
		Q: NormalizeQuery(plan.Query), Mode: plan.Mode, Class: plan.Class, Max: plan.MaxResults,
		Div: plan.Diversity, Detail: plan.Detail, Phases: plan.Phases, Fallback: plan.Fallback,
		Inc: plan.EffectiveIncludeDomains, Exc: plan.ExcludeDomains, EdgeMap: plan.EdgeMap,
		CanEdgeMap: plan.CanEdgeMap, Wiki: plan.Wikipedia.Resolver, WikiGuess: plan.Wikipedia.GuessURL,
		Inputs: plan.Inputs, RerankKey: want.HasRerankKey, RerankMod: want.RerankModel,
		RerankOpt: string(want.Rerank), Budget: plan.BudgetUSD,
		Target: want.Target, Site: want.Site, LiveFetch: want.LiveFetch,
		SearchType: plan.SearchType,
	})
	prefix := "fused:v1:"
	if want.TenantCache {
		prefix = "private:" + uid + ":fused:v1:"
	}
	return prefix + string(b)
}

func refusal(plan Plan, isPrivate bool) *SearchReply {
	body := map[string]any{"ok": false, "error": plan.Error, "message": plan.Message}
	if plan.Retryable {
		body["retryable"] = true
	}
	status := cmp.Or(plan.Status, statusBadRequest)
	if isPrivate && status == statusBadRequest {
		body["visibility"] = "private"
	}
	out := &SearchReply{Status: status, Via: "hub", Body: body}
	if plan.Error == NotConfiguredError {
		out.OperatorHint = NotConfiguredOperatorHint
	}
	return out
}

func readWanted(in SearchInput) wanted {
	var p struct {
		Rerank           json.RawMessage `json:"rerank"`
		Target           any             `json:"target"`
		Site             any             `json:"site"`
		RawContent       any             `json:"includeRawContent"`
		RawContentSnake  any             `json:"include_raw_content"`
		Chunks           any             `json:"chunksPerSource"`
		ChunksSnake      any             `json:"chunks_per_source"`
		CheckForInjected any             `json:"checkPromptInjection"`
		Visibility       string          `json:"visibility"`
	}
	_ = json.Unmarshal(in.Payload, &p) // MakePlan has read it
	explicitPrivate := strings.EqualFold(strings.TrimSpace(p.Visibility), "private")
	uid := strings.TrimSpace(in.UserID)
	tenantCache := in.Private && !explicitPrivate && uid != "" && uid != "owner" && uid != "anonymous"
	w := wanted{
		StartedAt: in.NowMs, Private: in.Private, TenantCache: tenantCache, CacheName: in.CacheName, IsUnpaced: in.IsUnpaced, Vars: in.Vars, HasBinding: in.HasBinding,
		RerankModel: in.RerankModel, HasRerankKey: in.HasRerankKey, CollectionsChosen: in.CollectionsChosen,
		LiveFetch: in.AllowLiveFetch, Rerank: p.Rerank, Target: firstNonNil(p.Target, "auto"), Site: p.Site, Chunks: 3,
		PageText: in.AllowLiveFetch && truthy(firstNonNil(p.RawContentSnake, p.RawContent)), DropFlagged: p.CheckForInjected == true,
	}
	if n, ok := firstNonNil(p.ChunksSnake, p.Chunks).(float64); ok && !math.IsNaN(n) && !math.IsInf(n, 0) {
		f := math.Floor(n)
		if f < 1 {
			w.Chunks = 1
		} else if f > 10 {
			w.Chunks = 10
		} else {
			w.Chunks = int(f)
		}
	}
	return w
}

// Step takes how a call ended, and returns what to do next.
func (s *Search) Step(h *Health, ev SearchEvent) SearchAction {
	s.health = h
	var act SearchAction
	if s.Phase == isDone {
		return act
	}
	if c := s.Open[ev.ID]; c != nil {
		delete(s.Open, ev.ID)
		switch c.Kind {
		case toFusedCache:
			s.fusedCacheReplied(ev, &act)
		case toCache:
			s.cacheReplied(c, ev, &act)
		case toProvider:
			s.providerReplied(c, ev, &act)
		case toCollection:
			if ev.Failure == "" { // a collection that was never written to can have no tables yet
				s.Collections[c.Slot].Items = ShapeCollectionHits(ev.Hits, s.Filters)
			} else if !strings.Contains(strings.ToLower(ev.Failure), "no such table") {
				s.MapErrors = append(s.MapErrors, ProviderError{s.Collections[c.Slot].Provider, ErrorCode(ev.Failure)})
			}
		case toSiteMap:
			s.siteMapReplied(c, ev)
		case toArticle:
			s.articleReplied(ev)
		case toReranker:
			s.rerankerReplied(c, ev)
		case toPages:
			s.pagesRead(ev)
		}
	}
	s.goOn(ev.NowMs, &act)
	return act
}

func (s *Search) start(act *SearchAction, c *openCall, call SearchCall) {
	s.LastID++
	call.ID = s.LastID
	s.Open[call.ID] = c
	act.Calls = append(act.Calls, call)
}

func (s *Search) isWaitingFor(kind callKind) bool {
	for _, c := range s.Open {
		if c.Kind == kind {
			return true
		}
	}
	return false
}

// goOn moves the search forward until it has to wait.
func (s *Search) goOn(now int64, act *SearchAction) {
	if s.isWaitingFor(toFusedCache) {
		return
	}
	if s.PendingFused != nil {
		if s.isWaitingFor(toCollection) {
			return
		}
		snap := s.PendingFused
		s.PendingFused = nil
		if !hasCollectionHits(s.Collections) {
			s.FusedCacheAsked = false
			s.applyFusedSnapshot(snap, act)
		}
	}
	if s.FusedCacheAsked {
		s.FusedCacheAsked = false
		s.startSiteMaps(act)
	}
	if s.Phase == asksSources {
		s.sendQueued(now, act)
		s.askProviders(now, act)
		for _, c := range s.Open {
			if c.Queued != nil {
				act.waitUntil(c.SendAt, now)
			}
		}
		if s.isAsking() || s.isWaitingFor(toCollection) || s.waitsForSiteMap(now, act) {
			return
		}
		s.gather()
		s.Phase = triesArticle
		s.tryArticle(act)
	}
	if s.Phase == triesArticle && !s.isWaitingFor(toArticle) {
		s.Pool = Fuse(FuseInput{Lists: s.Lists, Filters: s.Filters, Query: s.Plan.Query, WikipediaResolver: s.Plan.Wikipedia.Resolver, MaxResults: s.Plan.MaxResults, SearchType: s.Plan.SearchType})
		s.Phase = reranks
		if s.Plan.SearchType != "images" {
			s.askReranker(now, act)
		}
	}
	if s.Phase == reranks && !s.isWaitingFor(toReranker) {
		s.Results = Finalize(s.Pool, s.Plan.MaxResults, s.Order, s.Scores, FinalizeOptions{Diversity: s.Plan.Diversity, Detail: s.Plan.Detail})
		s.markInjected()
		s.maybeStoreFused(act)
		s.Phase = readsPages
		if s.Plan.SearchType != "images" {
			s.readPages(act)
		}
	}
	if s.Phase == readsPages && !s.isWaitingFor(toPages) {
		s.Phase = isDone
		act.Reply = s.reply(now)
	}
}

// Sources

func (s *Search) until() int64 {
	if s.Plan.TimeoutMs == 0 {
		return 0
	}
	return s.Want.StartedAt + int64(s.Plan.TimeoutMs)
}

func (s *Search) isCaching() bool {
	return s.Want.CacheName != "" && (!s.Want.Private || s.Want.TenantCache) && s.Plan.HasExternal && s.Plan.CacheMaxAgeMs > 0
}

func (s *Search) isAsking() bool { return s.isWaitingFor(toCache) || s.isWaitingFor(toProvider) }

// askProviders starts the next providers when the ones before have answered.
func (s *Search) askProviders(now int64, act *SearchAction) {
	for s.Plan.HasExternal && !s.AllAsked && !s.isAsking() {
		ids, next := s.Plan.Next(s.NextStep, s.Answers, s.Filters)
		if len(ids) == 0 || (s.until() > 0 && now >= s.until()) {
			s.AllAsked = true
			return
		}
		s.NextStep = next
		for _, id := range ids {
			slot := len(s.Answers)
			s.Answers = append(s.Answers, Answer{Provider: id, Failed: true})
			s.Calls = append(s.Calls, CallRecord{Provider: id, Skipped: true}) // until it is asked
			if key := s.Plan.CacheKeys[id]; key != "" && s.isCaching() {
				s.start(act, &openCall{Kind: toCache, Slot: slot, Provider: id}, SearchCall{Cache: &CacheCall{id, key, s.Plan.CacheMaxAgeMs}})
			} else {
				s.askProvider(id, slot, now, act)
			}
		}
	}
}

func hasCollectionHits(cols []List) bool {
	return slices.ContainsFunc(cols, func(l List) bool { return len(l.Items) > 0 })
}

func (s *Search) fusedCacheReplied(ev SearchEvent, _ *SearchAction) {
	if ev.CacheHit && ev.StoredFused != nil {
		s.PendingFused = ev.StoredFused
	}
}

func (s *Search) applyFusedSnapshot(snap *FusedCacheSnapshot, act *SearchAction) {
	s.Results = slices.Clone(snap.Results)
	var viaParts []string
	cachedNames := make([]string, 0, len(snap.Providers)+1)
	if len(snap.Maps) > 0 {
		hasMap := false
		for _, m := range snap.Maps {
			if m != "" {
				hasMap = true
				s.Lists = append(s.Lists, List{Provider: m})
			}
		}
		if hasMap {
			cachedNames = append(cachedNames, "edge-map")
		}
	}
	for _, p := range snap.Providers {
		if p.Provider == "" {
			continue
		}
		s.Calls = append(s.Calls, CallRecord{Provider: p.Provider, Hits: p.Hits, Cached: true})
		s.Lists = append(s.Lists, List{Provider: p.Provider})
		cachedNames = append(cachedNames, p.Provider)
	}
	if len(cachedNames) > 0 {
		viaParts = append(viaParts, s.Want.CacheName+"("+strings.Join(cachedNames, "+")+")")
	} else if s.Want.CacheName != "" {
		viaParts = append(viaParts, s.Want.CacheName)
	}
	if snap.WikiVia != "" {
		viaParts = append(viaParts, snap.WikiVia)
		s.Lists = append(s.Lists, List{Provider: snap.WikiVia})
	}
	s.Sources = Sources{Via: viaParts, Cache: "hit", Cached: true}
	if snap.Rerank != nil {
		r := *snap.Rerank
		r.LatencyMs = 0
		s.Rerank = &r
	}
	if snap.RerankUnhonored && !slices.Contains(s.Plan.Unhonored, "rerank") {
		s.Plan.Unhonored = append(s.Plan.Unhonored, "rerank")
	}
	s.Phase = readsPages
	s.readPages(act)
}

func (s *Search) maybeStoreFused(act *SearchAction) {
	if s.FusedCacheKey == "" || !s.isCaching() || s.Want.CollectionsChosen || hasCollectionHits(s.Collections) || len(s.errors()) > 0 || (s.Rerank != nil && s.Rerank.Fallback != "") {
		return
	}
	ttl := s.Plan.CacheTTLMs
	if len(s.Results) == 0 {
		ttl = min(ttl, emptyProviderCacheTTLMs)
	}
	if ttl <= 0 {
		return
	}
	var providers []FusedProviderHit
	for _, c := range s.Calls[len(s.Plan.Skipped):] {
		if !c.Skipped && c.Code == "" && c.Provider != "" {
			providers = append(providers, FusedProviderHit{Provider: c.Provider, Hits: c.Hits})
		}
	}
	if len(providers) == 0 {
		return
	}
	var mapLabels []string
	for _, l := range s.Maps {
		if len(l.Items) > 0 && l.Provider != "" {
			mapLabels = append(mapLabels, l.Provider)
		}
	}
	wikiVia := ""
	for _, l := range s.Lists {
		if strings.HasPrefix(l.Provider, "wikipedia-direct:") {
			wikiVia = l.Provider
			break
		}
	}
	act.StoreFused = &StoredFused{
		Key: s.FusedCacheKey,
		Snapshot: FusedCacheSnapshot{
			Results:         slices.Clone(s.Results),
			Providers:       providers,
			Maps:            mapLabels,
			WikiVia:         wikiVia,
			Rerank:          s.Rerank,
			RerankUnhonored: slices.Contains(s.Plan.Unhonored, "rerank"),
		},
		TTLMs: ttl,
	}
}

func (s *Search) cacheReplied(c *openCall, ev SearchEvent, act *SearchAction) {
	if !ev.CacheHit && len(ev.Stored) == 0 {
		s.askProvider(c.Provider, c.Slot, ev.NowMs, act)
		return
	}
	items := ev.Stored
	if items == nil {
		items = []Item{}
	}
	s.Answers[c.Slot] = Answer{Provider: c.Provider, Items: items, Cached: true}
	*s.record(c.Slot) = CallRecord{Provider: c.Provider, Hits: len(items), Cached: true}
}

func (s *Search) askProvider(id string, slot int, now int64, act *SearchAction) {
	in := s.Plan.Inputs[id]
	in.Vars, in.UseBinding = s.Want.Vars, id == "cloudflare" && s.Want.HasBinding
	req, err := BuildRequest(id, in)
	if err != nil {
		s.record(slot).Code = ErrorCode(err.Error())
		return
	}
	if req.Skip {
		s.Answers[slot].Failed = false
		return
	}
	if len(req.Replicas) == 0 {
		req.Replicas = []Replica{{URL: req.URL, Body: req.Body, RetryURL: req.RetryURL, RetryBody: req.RetryBody, HTMLURL: req.HTMLURL}}
	}
	if !s.health.mayAsk(id, now) { // another search is finding out whether it works again
		s.record(slot).Code, s.record(slot).Breaker = "breaker_open", "open"
		return
	}
	c := &openCall{Kind: toProvider, Slot: slot, StartedAt: now, Provider: id, Request: req}
	if failure := s.send(c, req.Replicas[0].URL, req.Replicas[0].Body, now, act); failure != "" {
		s.health.releaseProbe(id)
		s.record(slot).Code = ErrorCode(failure)
	}
}

func (s *Search) record(slot int) *CallRecord { return &s.Calls[len(s.Plan.Skipped)+slot] }

// send sends a request of the call when it is the provider's turn, or returns why it cannot.
func (s *Search) send(c *openCall, address, body string, now int64, act *SearchAction) (failure string) {
	if s.until() > 0 && now >= s.until() {
		return "timeout"
	}
	r := c.Request
	call := &ProviderCall{
		Provider: c.Provider, Method: r.Method, URL: address, Headers: r.Headers, Body: body,
		SecretEnv: r.SecretEnv, SecretHeader: r.SecretHeader, SecretPrefix: r.SecretPrefix,
		TimeoutMs: s.timeLeft(r.TimeoutMs, now), Binding: r.Binding, BindingBody: r.BindingBody,
	}
	if !s.Want.IsUnpaced {
		at, failure := s.health.reserve(c.Provider, r.MinGapMs, now, s.until())
		if failure != "" {
			return failure
		}
		if at > now {
			s.LastID++
			c.Queued, c.SendAt = call, at
			s.Open[s.LastID] = c
			return ""
		}
	}
	c.StartedAt = now
	s.start(act, c, SearchCall{Provider: call})
	return ""
}

// timeLeft cuts a timeout to what is left of the search.
func (s *Search) timeLeft(timeoutMs int, now int64) int {
	if s.until() == 0 {
		return timeoutMs
	}
	return int(max(1, min(int64(timeoutMs), s.until()-now)))
}

// sendQueued sends the requests whose turn it is.
func (s *Search) sendQueued(now int64, act *SearchAction) {
	for _, id := range slices.Sorted(maps.Keys(s.Open)) {
		c := s.Open[id]
		if c.Queued == nil || c.SendAt > now {
			continue
		}
		call := c.Queued
		c.Queued = nil
		var abortErr string
		if s.until() > 0 && now >= s.until() {
			abortErr = "timeout"
		} else if failure := s.health.cooling(c.Provider, now); failure != "" {
			abortErr = failure
		}
		if abortErr != "" {
			delete(s.Open, id)
			if c.Calls > 0 {
				c.StartedAt = now - c.LastMs
				s.finishProvider(c, Reply{Error: cmp.Or(c.PriorError, abortErr)}, now, act)
			} else {
				s.health.releaseProbe(c.Provider)
				s.record(c.Slot).Code = ErrorCode(abortErr)
			}
			continue
		}
		c.StartedAt = now
		call.TimeoutMs = s.timeLeft(call.TimeoutMs, now)
		act.Calls = append(act.Calls, SearchCall{ID: id, Provider: call})
	}
}

// waitUntil makes the hub report back at a time (ms epoch), or before it.
func (act *SearchAction) waitUntil(at, now int64) {
	wait := max(1, at-now)
	if act.WaitMs == 0 || wait < act.WaitMs {
		act.WaitMs = wait
	}
}

func (s *Search) providerReplied(c *openCall, ev SearchEvent, act *SearchAction) {
	c.Calls++
	c.LastMs = max(int64(0), ev.NowMs-c.StartedAt)
	reply, again := s.readProviderReply(c, ev)
	if again != nil {
		failure := s.send(c, again.address, again.body, ev.NowMs, act)
		if failure == "" {
			return
		}
		reply = Reply{Error: cmp.Or(c.PriorError, failure)}
	}
	if reply.RateLimited {
		s.health.coolDown(c.Provider, ev.NowMs+int64(reply.RetryAfterMs))
	}
	s.finishProvider(c, reply, ev.NowMs, act)
}

func (s *Search) finishProvider(c *openCall, reply Reply, now int64, act *SearchAction) {
	rec := CallRecord{
		Provider: c.Provider, Ms: now - c.StartedAt, Hits: len(reply.Hits), CostUSD: CostOf(c.Provider), Code: ErrorCode(reply.Error),
	}
	rec.Breaker = s.health.report(rec, now)
	*s.record(c.Slot) = rec
	if reply.Error != "" {
		return
	}
	items := make([]Item, len(reply.Hits))
	for i, h := range reply.Hits {
		items[i] = Item{
			URL: h.URL, FetchURL: h.FetchURL, Title: h.Title, Snippet: h.Snippet,
			ImageURL: h.ImageURL, ThumbnailURL: h.ThumbnailURL,
			ImageWidth: h.ImageWidth, ImageHeight: h.ImageHeight,
			ImageFormat: h.ImageFormat, Source: h.Source,
		}
	}
	s.Answers[c.Slot] = Answer{Provider: c.Provider, Items: items}
	if key := s.Plan.CacheKeys[c.Provider]; key != "" && s.isCaching() {
		ttl := s.Plan.CacheTTLMs
		if len(items) == 0 {
			ttl = min(ttl, emptyProviderCacheTTLMs)
		}
		if ttl > 0 {
			act.Store = &StoredList{Key: key, Items: items, TTLMs: ttl}
		}
	}
}

// resend is another request for the same call.
type resend struct{ address, body string }

// readProviderReply reads a reply, or returns the request to send instead: one without its optional parameters, one to
// the next replica after an error, or one for the HTML page of an instance that has JSON turned off.
func (s *Search) readProviderReply(c *openCall, ev SearchEvent) (Reply, *resend) {
	in := s.Plan.Inputs[c.Provider]
	replica := c.Request.Replicas[c.Replica]
	if c.JSONFailure != "" {
		if ev.Failure == "" {
			if ev.Status == statusTooManyRequests {
				now := time.Now()
				if ev.NowMs > 0 {
					now = time.UnixMilli(ev.NowMs)
				}
				return Reply{
					Error:        fmt.Sprintf("%s_http_429", c.Provider),
					RateLimited:  true,
					RetryAfterMs: RetryAfterMs(ev.RetryAfter, now),
				}, nil
			}
			if page := ParseHTMLReply(c.Provider, in, ev.Status, []byte(ev.Body)); page.Error == "" {
				return page, nil
			}
		}
		if c.Replica+1 < len(c.Request.Replicas) {
			c.PriorError = cmp.Or(ev.Failure, c.JSONFailure)
			c.JSONFailure = ""
			c.Replica++
			c.Retried = false
			next := c.Request.Replicas[c.Replica]
			return Reply{}, &resend{next.URL, next.Body}
		}
		return Reply{Error: c.JSONFailure}, nil
	}
	if ev.Failure == "" && !c.Retried && replica.RetryURL != "" && slices.Contains(c.Request.RetryOn, ev.Status) {
		c.Retried = true
		c.PriorError = fmt.Sprintf("%s_http_%d", c.Provider, ev.Status)
		return Reply{}, &resend{replica.RetryURL, replica.RetryBody}
	}
	if (ev.Failure != "" || ev.Status >= 500) && c.Replica+1 < len(c.Request.Replicas) {
		if ev.Failure != "" {
			c.PriorError = ev.Failure
		} else {
			c.PriorError = fmt.Sprintf("%s_http_%d", c.Provider, ev.Status)
		}
		c.Replica++
		c.Retried = false
		next := c.Request.Replicas[c.Replica]
		return Reply{}, &resend{next.URL, next.Body}
	}
	if ev.Failure != "" {
		return Reply{Error: ev.Failure}, nil
	}
	reply := ParseReply(c.Provider, in, ev.Status, ev.RetryAfter, []byte(ev.Body))
	hasNoJSON := reply.Error == c.Provider+"_parse_error" || ev.Status == statusForbidden || ev.Status == statusNotAcceptable
	if replica.HTMLURL != "" && hasNoJSON {
		c.JSONFailure = reply.Error
		c.PriorError = reply.Error
		return Reply{}, &resend{replica.HTMLURL, ""}
	}
	return reply, nil
}

// startSiteMaps asks for the llms.txt and sitemap of the one or two sites that the search names.
func (s *Search) startSiteMaps(act *SearchAction) {
	if !s.Plan.CanEdgeMap {
		return
	}
	sites := s.Plan.EdgeMap.SiteURLs
	if len(sites) == 0 {
		for _, d := range s.Plan.EdgeMap.Domains {
			sites = append(sites, "https://"+d+"/")
		}
	}
	for i, site := range sites {
		host := site
		if u, err := url.Parse(site); err == nil && u.Hostname() != "" {
			host = u.Hostname()
		}
		payload := s.nodePayload(map[string]any{"url": site, "limit": max(10, s.Plan.MaxResults*2), "fastEdgeMap": s.Plan.HasExternal, "ephemeral": true})
		if s.Want.Private {
			payload["visibility"] = "private"
		}
		if terms := s.Plan.EdgeMap.FilterTerms; terms != "" {
			payload["search"] = terms
		}
		s.Maps = append(s.Maps, List{})
		s.start(act, &openCall{Kind: toSiteMap, Slot: i, SiteMap: host}, SearchCall{Node: &NodeCall{Path: "/v1/map", Purpose: "edge-map", Payload: payload}})
	}
}

func (s *Search) nodePayload(payload map[string]any) map[string]any {
	payload["target"] = s.Want.Target
	if s.Want.Site != nil {
		payload["site"] = s.Want.Site
	}
	return payload
}

func (s *Search) siteMapReplied(c *openCall, ev SearchEvent) {
	if ev.Failure != "" {
		s.MapErrors = append(s.MapErrors, ProviderError{"edge-map:" + c.SiteMap, "unavailable"})
		return
	}
	if ev.Status != statusOK {
		s.MapErrors = append(s.MapErrors, ProviderError{"edge-map:" + c.SiteMap, fmt.Sprintf("http_%d", ev.Status)})
		return
	}
	if len(ev.Entries) > 0 {
		s.Maps[c.Slot] = List{Provider: "edge-map:" + ev.Via, Items: ShapeEdgeMapEntries(ev.Entries, s.Plan.EdgeMap, s.Plan.HasExternal, c.SiteMap)}
	}
}

// waitsForSiteMap reports whether the search waits on for a site map: not for long when there is enough without it.
func (s *Search) waitsForSiteMap(now int64, act *SearchAction) bool {
	if !s.isWaitingFor(toSiteMap) {
		return false
	}
	if s.GraceUntil == 0 && s.Plan.HasExternal && HasEnough(CountMatching(goodLists(s.Answers), s.Filters), s.Plan.MaxResults) {
		s.GraceUntil = now + siteMapGraceMs
	}
	if s.GraceUntil == 0 {
		return true
	}
	if now >= s.GraceUntil {
		maps.DeleteFunc(s.Open, func(_ int, c *openCall) bool { return c.Kind == toSiteMap })
		return false
	}
	act.waitUntil(s.GraceUntil, now)
	return true
}

// gather puts together what the sources found.
func (s *Search) gather() {
	in := SourcesInput{Plan: s.Plan, Filters: s.Filters, Answers: s.Answers, Caching: s.isCaching(), CacheName: s.Want.CacheName}
	for _, l := range s.Maps {
		if len(l.Items) > 0 {
			in.Maps = append(in.Maps, l.Provider)
			s.Lists = append(s.Lists, l)
		}
	}
	s.Lists = append(s.Lists, goodLists(s.Answers)...)
	for _, l := range s.Collections {
		if len(l.Items) > 0 {
			in.Collections = append(in.Collections, l.Provider)
		}
		if len(l.Items) > 0 || s.Want.CollectionsChosen { // a chosen collection without hits is named too
			s.Lists = append(s.Lists, l)
		}
	}
	s.Sources = SourcesOf(in)
}

// tryArticle asks for the one Wikipedia page whose title the query suggests, when no search found an article.
func (s *Search) tryArticle(act *SearchAction) {
	w := s.Plan.Wikipedia
	if !w.Resolver || w.GuessURL == "" || !s.Want.LiveFetch {
		return
	}
	searched := slices.DeleteFunc(slices.Clone(s.Lists), func(l List) bool { return strings.HasPrefix(l.Provider, "edge-map:") })
	if CountWikipediaArticles(searched) > 0 {
		return
	}
	payload := s.nodePayload(map[string]any{"url": w.GuessURL, "ephemeral": true})
	if s.Want.Private {
		payload["visibility"] = "private"
	}
	s.start(act, &openCall{Kind: toArticle}, SearchCall{Node: &NodeCall{Path: "/v1/scrape", Purpose: "wiki-direct", Payload: payload}})
}

func (s *Search) articleReplied(ev SearchEvent) {
	if ev.Failure != "" {
		s.MapErrors = append(s.MapErrors, ProviderError{"wikipedia-direct", ErrorCode(ev.Failure)})
		return
	}
	if ev.Status != statusOK {
		if ev.Status != 404 {
			s.MapErrors = append(s.MapErrors, ProviderError{"wikipedia-direct", fmt.Sprintf("http_%d", ev.Status)})
		}
		return
	}
	article := extract.ParseWikipediaArticleURL(cmp.Or(ev.FinalURL, s.Plan.Wikipedia.GuessURL))
	if article == nil {
		return
	}
	provider := "wikipedia-direct:" + ev.Via
	s.Lists = append(s.Lists, List{Provider: provider, Items: []Item{{
		URL: article.CanonicalURL, Title: article.CanonicalTitle + " — Wikipedia", Snippet: "Wikipedia (" + article.Lang + ") article: " + article.CanonicalTitle,
	}}})
	s.Sources.Via = append(s.Sources.Via, provider)
}

// Results

func (s *Search) askReranker(now int64, act *SearchAction) {
	candidates := make([]rerank.Candidate, len(s.Pool))
	for i, e := range s.Pool {
		candidates[i] = rerank.Candidate{Title: e.Title, URL: e.URL, Snippet: e.Content}
	}
	var spent float64
	for _, c := range s.Calls {
		spent += c.CostUSD
	}
	d := rerank.Decide(rerank.Asked{
		Option: s.Want.Rerank, OperatorDefault: s.Want.RerankModel, HasKey: s.Want.HasRerankKey,
		SpentUSD: spent, BudgetUSD: s.Plan.BudgetUSD, Query: s.Plan.Query, Candidates: candidates,
	})
	if d.Unhonored {
		s.Plan.Unhonored = append(s.Plan.Unhonored, "rerank")
	}
	s.Rerank = d.Info
	if d.Request != nil {
		if s.until() > 0 && now >= s.until() {
			s.Rerank = &rerank.Info{Model: d.Request.Model, Candidates: d.Request.N, Fallback: "timeout"}
			return
		}
		d.Request.TimeoutMs = int64(s.timeLeft(int(d.Request.TimeoutMs), now))
		s.start(act, &openCall{Kind: toReranker, StartedAt: now, Rerank: &rerank.Request{Model: d.Request.Model, N: d.Request.N}}, SearchCall{Rerank: d.Request})
	}
}

// rerankerReplied takes the new order. After any failure the order stays.
func (s *Search) rerankerReplied(c *openCall, ev SearchEvent) {
	s.Rerank = &rerank.Info{Model: c.Rerank.Model, Candidates: c.Rerank.N, LatencyMs: ev.NowMs - c.StartedAt, Fallback: ev.Failure}
	if ev.Failure != "" {
		return
	}
	order, scores, err := rerank.ReadReply(c.Rerank.N, ev.Status, []byte(ev.Body))
	if err != nil {
		s.Rerank.Fallback = err.Error()
		return
	}
	s.Order, s.Scores, s.Rerank.Applied = order, scores, true
}

func (r Result) ownText() string { return strings.TrimSpace(r.Title + "\n" + r.Content) }

// markInjected marks the results that carry instructions for the agent that will read them.
func (s *Search) markInjected() {
	for i := range s.Results {
		if found := extract.DetectPromptInjection(s.Results[i].ownText(), ""); found.Detected {
			s.Results[i].PromptInjection = &Injection{Detected: true, Triggers: found.Triggers}
		}
	}
}

// readPages asks for the text of the result pages (include_raw_content).
func (s *Search) readPages(act *SearchAction) {
	if !s.Want.PageText || len(s.Results) == 0 {
		return
	}
	urls, texts := make([]string, len(s.Results)), make(map[string]string, len(s.Results))
	for i, r := range s.Results {
		urls[i], texts[r.URL] = r.URL, r.ownText()
	}
	payload := s.nodePayload(map[string]any{
		"urls": urls, "query": s.Plan.Query, "chunksPerSource": s.Want.Chunks, "includeRawContent": true, "maxAgeMs": pageTextMaxAgeMs,
		"ephemeral": true, "budgetMs": pageTextBudgetMs, "maxPerHost": maxPagesPerHost,
	})
	if s.Want.Private {
		payload["visibility"] = "private"
	}
	s.start(act, &openCall{Kind: toPages}, SearchCall{Node: &NodeCall{Path: "/v1/extract", Purpose: "enrich", Payload: payload, Texts: texts}})
}

func (s *Search) pagesRead(ev SearchEvent) {
	if ev.Failure != "" || ev.Status != statusOK {
		return
	}
	s.TextVia = ev.Via
	for _, p := range ev.Pages {
		for i := range s.Results {
			if s.Results[i].URL == p.URL && len(p.Triggers) > 0 {
				s.Results[i].PromptInjection = &Injection{Detected: true, Triggers: p.Triggers}
			}
		}
	}
}

func (s *Search) reply(now int64) *SearchReply {
	flagged := 0
	results := []Result{}
	for _, r := range s.Results {
		if r.PromptInjection != nil {
			flagged++
			if s.Want.DropFlagged {
				continue
			}
		}
		results = append(results, r)
	}
	var names []string
	for _, l := range s.Lists {
		names = append(names, l.Provider)
	}
	via := cmp.Or(strings.Join(s.Sources.Via, "+"), strings.Join(names, "+"), "search")
	if s.TextVia != "" {
		via += "+" + s.TextVia
	}

	sum := SummaryInput{Mode: s.Plan.Mode, Class: s.Plan.Class, Cache: s.Sources.Cache, Calls: s.Calls, TotalMs: now - s.Want.StartedAt, ResultCount: len(results)}
	durationMs := max(int64(0), now-s.Want.StartedAt)
	body := map[string]any{"ok": true, "query": s.Plan.Query, "mode": s.Plan.Mode, "cached": s.Sources.Cached, "results": results, "class": s.Plan.Class, "durationMs": durationMs}
	if s.Plan.SearchType == "images" {
		body["searchType"] = "images"
		body["images"] = results
	}
	providerTimings := map[string]int64{}
	for _, c := range s.Calls {
		if !c.Skipped && c.Provider != "" {
			providerTimings[c.Provider] = max(int64(0), c.Ms)
		}
	}
	if len(providerTimings) > 0 {
		body["providerTimings"] = providerTimings
	}
	attributes := map[string]any{
		"search.prompt_injection_flagged": flagged, "search.mode": s.Plan.Mode, "search.query_length": len([]rune(s.Plan.Query)),
		"search.cached": s.Sources.Cached, "search.result_count": len(s.Results),
	}
	if r := s.Rerank; r != nil {
		sum.RerankModel, sum.RerankMs, sum.RerankApplied = r.Model, r.LatencyMs, r.Applied
		body["rerank"] = r
		maps.Copy(attributes, map[string]any{"search.rerank.model": r.Model, "search.rerank.applied": r.Applied, "search.rerank.latency_ms": r.LatencyMs})
		if r.Fallback != "" {
			attributes["search.rerank.fallback"] = r.Fallback
		}
	}
	summary := Summarize(sum)
	body["costUsd"], body["trace"] = summary.CostUSD, summary.Trace
	if s.Want.Private {
		body["visibility"] = "private"
	}
	if flagged > 0 {
		marks := map[string]any{"flagged": flagged}
		if s.Want.DropFlagged {
			marks["dropped"] = flagged
		}
		body["promptInjection"] = marks
	}
	if len(s.Plan.Unhonored) > 0 {
		body["unhonoredOptions"] = s.Plan.Unhonored
	}
	failed := s.errors()
	status := statusOK
	if s.Plan.HasExternal && len(s.Results) == 0 && !s.Want.CollectionsChosen {
		attemptedExternal, succeededExternal := 0, 0
		allTransient := true
		for _, c := range s.Calls {
			switch {
			case c.Cached:
				attemptedExternal++
				succeededExternal++
			case c.Code != "":
				attemptedExternal++
				if !slices.Contains([]string{"rate_limited", "cooling_down", "pacing_timeout", "breaker_open", "timeout", "unavailable"}, c.Code) {
					allTransient = false
				}
			case !c.Skipped:
				attemptedExternal++
				succeededExternal++
			}
		}
		if attemptedExternal > 0 && succeededExternal == 0 {
			if allTransient {
				status = 503
			} else {
				status = 502
			}
			body["ok"] = false
			body["error"] = "search_providers_failed"
			body["retryable"] = status == 503
			for _, c := range s.Calls[:len(s.Plan.Skipped)] {
				if c.Code != "" {
					failed = append(failed, ProviderError{c.Provider, c.Code})
				}
			}
		}
	}
	if len(failed) > 0 {
		body["providerErrors"] = failed
	}
	out := &SearchReply{Status: status, Via: via, Body: body, Sources: names, Attributes: attributes}
	if !s.Want.Private {
		out.Telemetry, out.Query = &summary, s.Plan.Query
	}
	for _, c := range s.Calls {
		if !c.Skipped && !c.Cached {
			out.Spend = append(out.Spend, ProviderSpend{c.Provider, c.CostUSD})
		}
	}
	return out
}

func (s *Search) errors() []ProviderError {
	out := slices.Clone(s.MapErrors)
	for _, c := range s.Calls[len(s.Plan.Skipped):] {
		if c.Code != "" {
			out = append(out, ProviderError{c.Provider, c.Code})
		}
	}
	return out
}

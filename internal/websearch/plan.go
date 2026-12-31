package websearch

import (
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

// DefaultMaxResults is the result count when a request names none. With the reranker on, three results already
// carry the answer for 99% of the search-bench questions (AR@3); five leaves headroom.
const DefaultMaxResults = 5

// MaxMaxResults bounds maxResults.
const MaxMaxResults = 20

var reSafeDomain = lazyRegexp(`(?i)^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)+$`)

// PlanInput is a search request plus what the hub has configured. Payload is the caller's JSON body.
type PlanInput struct {
	Payload json.RawMessage `json:"payload"`
	// Configured lists the providers the hub has credentials or endpoints for (by manifest id).
	Configured map[string]bool `json:"configured"`
	// CloudflareEngine is CLOUDFLARE_WEBSEARCH_PROVIDER (ceramic, exa or linkup).
	CloudflareEngine string `json:"cloudflareEngine,omitempty"`
	// EnvDefaultMode is SEARCH_DEFAULT_MODE; "waterfall" forces the waterfall everywhere.
	EnvDefaultMode  string `json:"envDefaultMode,omitempty"`
	EnvDisableBrave string `json:"envDisableBrave,omitempty"`
	BraveDisabled   bool   `json:"braveDisabled,omitempty"`
	// DirectSurface selects "rrf" when DefaultMode is empty (direct search surfaces: MCP search, /v1/search, compat).
	DirectSurface bool `json:"directSurface,omitempty"`
	// DefaultMode is the surface's strategy when the payload names none: "rrf" for direct search surfaces (MCP
	// search, /v1/search), "" (waterfall) for internal fan-out that must not queue behind Brave's pacing.
	DefaultMode string `json:"defaultMode,omitempty"`
	// CallerScopes, when non-nil, requires "crawl:fetch" to allow live site fetches.
	CallerScopes *[]string `json:"callerScopes,omitempty"`
	// AllowLiveFetch is false for a crawl:read-only caller: no edge-map crawl or Wikipedia title guess.
	AllowLiveFetch bool `json:"allowLiveFetch"`
	// CollectionsRequested is how many stored collections the hub will search (after access checks).
	CollectionsRequested int `json:"collectionsRequested"`
	// HasCollectionSearch is true when the hub can search stored collections at all.
	HasCollectionSearch bool `json:"hasCollectionSearch"`
	// Breakers are the circuits of the providers (see Health); NowMs is the hub's clock.
	Breakers map[string]BreakerState `json:"-"`
	NowMs    int64                   `json:"nowMs,omitempty"`
	// MonthCaps are the operator's SEARCH_BUDGET_<PROVIDER>_USD_MONTH by provider, and MonthSpentUSD this month's spend.
	// SpendKnown false with a cap set skips the provider (fail closed).
	MonthCaps     map[string]string  `json:"monthCaps,omitempty"`
	MonthSpentUSD map[string]float64 `json:"monthSpentUsd,omitempty"`
	SpendKnown    bool               `json:"spendKnown,omitempty"`
}

// EdgeMapSpec is what a query's site: operators and include_domains say about crawling the target site directly.
type EdgeMapSpec struct {
	Domains      []string `json:"domains"`
	SiteDomains  []string `json:"siteDomains"`
	SiteURLs     []string `json:"siteUrls"`
	SitePrefixes []string `json:"sitePrefixes"`
	FilterTerms  string   `json:"filterTerms"`
}

// WikipediaPlan is set when the search resolves Wikipedia articles only.
type WikipediaPlan struct {
	Resolver bool   `json:"resolver"`
	Lang     string `json:"lang"`
	Host     string `json:"host"`
	// GuessURL is the one /wiki/<Title> page the hub may fetch when no search source returned an article.
	GuessURL string `json:"guessUrl,omitempty"`
}

// Plan is everything the hub needs to run one search.
type Plan struct {
	OK      bool   `json:"ok"`
	Status  int    `json:"status,omitempty"`
	Error   string `json:"error,omitempty"`
	Message string `json:"message,omitempty"`
	// Retryable marks a failure the client may retry later (the backend may come back), not a bad request.
	Retryable bool `json:"retryable,omitempty"`

	Query          string   `json:"query"`
	MaxResults     int      `json:"maxResults"`
	IncludeDomains []string `json:"includeDomains"`
	ExcludeDomains []string `json:"excludeDomains"`
	TimeRange      string   `json:"timeRange"`
	// Mode is "waterfall" (call providers one phase at a time while results are thin) or "rrf" (call them together).
	Mode string `json:"mode"`
	// Phases are provider ids in call order: each phase runs in parallel; in waterfall mode a phase runs only while
	// fewer than MinSatisfiedHits results match. Fallback runs last, under the same thin-results rule, in both modes.
	Phases   [][]string `json:"phases"`
	Fallback []string   `json:"fallback"`
	// SkipCloudflareUnlessCeramicFailed: Cloudflare Web Search defaults to the Ceramic engine, so it only runs when a
	// direct Ceramic call in the same search failed.
	SkipCloudflareUnlessCeramicFailed bool `json:"skipCloudflareUnlessCeramicFailed,omitempty"`
	MinSatisfiedHits                  int  `json:"minSatisfiedHits"`
	HasExternal                       bool `json:"hasExternal"`
	// Inputs are the per-provider call inputs (query rewritten for Wikipedia, provider-specific domain filters).
	Inputs map[string]Input `json:"inputs"`

	Wikipedia               WikipediaPlan `json:"wikipedia"`
	EffectiveIncludeDomains []string      `json:"effectiveIncludeDomains"`
	SerpQuery               string        `json:"serpQuery"`
	EdgeMap                 EdgeMapSpec   `json:"edgeMap"`
	CanEdgeMap              bool          `json:"canEdgeMap"`

	// Skipped are providers the plan left out (open circuit, budget).
	Skipped []CallRecord `json:"skipped,omitempty"`
	// BudgetUSD (request budgetUsd) and TimeoutMs (request timeoutMs, 1-60 s) bound this search; 0 = none.
	BudgetUSD float64 `json:"budgetUsd,omitempty"`
	TimeoutMs int     `json:"timeoutMs,omitempty"`
	// Class is the query class (news, docs, academic, reference, general); it orders providers for news and sets the
	// cache lifetime. CacheTTLMs is how long fresh provider lists are kept (class default or the request's cacheTtl), and
	// CacheKeys hold each planned provider's cache identity (hubs hash and store each provider's list separately).
	Class      string            `json:"class"`
	CacheTTLMs int64             `json:"cacheTtlMs"`
	CacheKeys  map[string]string `json:"cacheKeys,omitempty"`
	// Diversity caps results per site (websearch.MaxPerSite); a request turns it off with `diversity: false`.
	Diversity bool `json:"diversity"`
	// Detail is compact, standard (default) or full (see FinalizeOptions).
	Detail string `json:"detail"`
	// CacheMaxAgeMs is the caller's cache bound (0 = bypass): noCache, or max_age_ms, or the default.
	CacheMaxAgeMs int64 `json:"cacheMaxAgeMs"`
	// Unhonored lists request options this hub could not honor.
	Unhonored []string `json:"unhonored,omitempty"`
	// SearchType is "images" for image searches and empty for standard web/news searches.
	SearchType string `json:"searchType,omitempty"`
	// CacheImages asks the hub to validate and store image bytes for image searches (defaults to true).
	CacheImages bool `json:"cacheImages,omitempty"`
	// RequestedSources holds the ordered, deduplicated group names from sources ("web", "images", "news").
	RequestedSources []string `json:"requestedSources,omitempty"`
}

// flexFloat accepts both JSON numbers (5) and trimmed numeric strings ("5") so MCP clients
// that serialize untyped or aliased numeric parameters as strings still parse cleanly.
type flexFloat float64

func (f *flexFloat) UnmarshalJSON(b []byte) error {
	var n float64
	if err := json.Unmarshal(b, &n); err == nil {
		*f = flexFloat(n)
		return nil
	}
	var s string
	if err := json.Unmarshal(b, &s); err == nil {
		s = strings.TrimSpace(s)
		if s == "" {
			return fmt.Errorf("expected number, got empty string")
		}
		v, err := strconv.ParseFloat(s, 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
			return fmt.Errorf("expected number, got %q", s)
		}
		*f = flexFloat(v)
		return nil
	}
	return fmt.Errorf("expected number")
}

func firstFlexFloat(vs ...*flexFloat) *float64 {
	for _, v := range vs {
		if v != nil {
			f := float64(*v)
			return &f
		}
	}
	return nil
}

// searchPayload is the subset of the request body that shapes a search. Hub-only options (collections, raw content,
// visibility) are read by the hub.
type searchPayload struct {
	Query                  *string    `json:"query"`
	Q                      *string    `json:"q"`
	MaxResults             *flexFloat `json:"maxResults"`
	MaxResultsSnake        *flexFloat `json:"max_results"`
	Limit                  *flexFloat `json:"limit"`
	IncludeDomains         any        `json:"includeDomains"`
	IncludeDomainsSnake    any        `json:"include_domains"`
	ExcludeDomains         any        `json:"excludeDomains"`
	ExcludeDomainsSnake    any        `json:"exclude_domains"`
	TimeRange              any        `json:"timeRange"`
	TimeRangeSnake         any        `json:"time_range"`
	Mode                   any        `json:"mode"`
	Federate               *bool      `json:"federate"`
	Providers              any        `json:"providers"`
	Sources                any        `json:"sources"`
	Wikipedia              *bool      `json:"wikipedia"`
	Lang                   any        `json:"lang"`
	NoCache                *bool      `json:"noCache"`
	MaxAgeMs               *flexFloat `json:"maxAgeMs"`
	MaxAgeMsSnake          *flexFloat `json:"max_age_ms"`
	IncludeAnswer          any        `json:"includeAnswer"`
	IncludeAnswerSnake     any        `json:"include_answer"`
	IncludeRawContent      any        `json:"includeRawContent"`
	IncludeRawContentSnake any        `json:"include_raw_content"`
	Country                any        `json:"country"`
	Language               any        `json:"language"`
	Category               any        `json:"category"`
	Diversity              *bool      `json:"diversity"`
	BudgetUSD              *flexFloat `json:"budgetUsd"`
	Topic                  any        `json:"topic"`
	Detail                 any        `json:"detail"`
	CacheTTL               *flexFloat `json:"cacheTtl"`
	TimeoutMs              *flexFloat `json:"timeoutMs"`
	SearchType             any        `json:"searchType"`
	SearchTypeSnake        any        `json:"search_type"`
	CacheImages            *bool      `json:"cacheImages"`
	CacheImagesSnake       *bool      `json:"cache_images"`
}

// DefaultCacheMaxAgeMs bounds a cached result's age when the request names no max_age_ms.
const DefaultCacheMaxAgeMs = int64(24 * 60 * 60 * 1000)

// normalizeSurfacePolicy applies raw env/surface/scope inputs onto PlanInput so callers do not repeat them in TS.
func (in *PlanInput) normalizeSurfacePolicy() {
	if s := strings.TrimSpace(in.EnvDisableBrave); s == "true" || s == "1" {
		in.BraveDisabled = true
	}
	if in.DirectSurface && in.DefaultMode == "" {
		in.DefaultMode = "rrf"
	}
	if in.CallerScopes != nil && !slices.Contains(*in.CallerScopes, "crawl:fetch") {
		in.AllowLiveFetch = false
	}
}

// MakePlan resolves a search request into providers, phases, inputs and filters.
func MakePlan(in PlanInput) Plan {
	in.normalizeSurfacePolicy()
	var p searchPayload
	if len(in.Payload) > 0 {
		if err := json.Unmarshal(in.Payload, &p); err != nil {
			var probe map[string]json.RawMessage
			if json.Unmarshal(in.Payload, &probe) == nil && probe != nil {
				return Plan{Status: 400, Error: "invalid_argument", Message: "invalid search parameter: " + err.Error()}
			}
			return Plan{Status: 400, Error: "invalid_payload", Message: "search body must be a JSON object"}
		}
	}
	query := ""
	switch {
	case p.Query != nil:
		query = *p.Query
	case p.Q != nil:
		query = *p.Q
	}
	query = strings.TrimSpace(query)
	if query == "" || len([]rune(query)) > 500 {
		return Plan{Status: 400, Error: "invalid_query", Message: "query must be 1..500 characters"}
	}
	out := Plan{OK: true, Query: query, MaxResults: DefaultMaxResults, Inputs: map[string]Input{}}
	if v := firstFlexFloat(p.MaxResultsSnake, p.MaxResults, p.Limit); v != nil {
		if !math.IsNaN(*v) && !math.IsInf(*v, 0) {
			f := math.Floor(*v)
			if f < 1 {
				out.MaxResults = 1
			} else if f > float64(MaxMaxResults) {
				out.MaxResults = MaxMaxResults
			} else {
				out.MaxResults = int(f)
			}
		}
	}
	out.IncludeDomains = normalizeDomainList(firstNonNil(p.IncludeDomainsSnake, p.IncludeDomains))
	out.ExcludeDomains = normalizeDomainList(firstNonNil(p.ExcludeDomainsSnake, p.ExcludeDomains))
	if s, ok := firstNonNil(p.TimeRangeSnake, p.TimeRange).(string); ok {
		out.TimeRange = strings.ToLower(strings.TrimSpace(s))
	}
	topic, _ := p.Topic.(string)
	out.Class = Classify(query, out.TimeRange, topic)
	out.RequestedSources = RequestedSourceGroups(p.Sources)
	if isImageSearchRequest(p, out.RequestedSources) {
		out.SearchType = "images"
		out.CacheImages = true
		if p.CacheImages != nil {
			out.CacheImages = *p.CacheImages
		} else if p.CacheImagesSnake != nil {
			out.CacheImages = *p.CacheImagesSnake
		}
	}
	requestedMode, _ := p.Mode.(string)
	requestedMode = strings.ToLower(strings.TrimSpace(requestedMode))
	var explicit map[string]bool
	if list, ok := firstNonNil(p.Providers, p.Sources).([]any); ok {
		explicit = map[string]bool{}
		for _, v := range list {
			if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
				explicit[strings.ToLower(strings.TrimSpace(s))] = true
			}
		}
		if explicit["web"] || explicit["all"] {
			explicit = nil
		} else if out.SearchType == "images" {
			delete(explicit, "images")
			delete(explicit, "image")
			delete(explicit, "news")
			for _, base := range []string{"serper", "brave", "searxng"} {
				if explicit[base] {
					explicit[base+"-images"] = true
					delete(explicit, base)
				}
			}
			if len(explicit) == 0 {
				explicit = nil
			}
		}
	}
	allows := func(id string) bool { return explicit == nil || explicit[id] }
	configured := deriveImageConfigured(in.Configured)
	cfg := func(id string) bool { return configured[id] }

	isImages := out.SearchType == "images"
	serperKey, braveKey := "serper", "brave"
	if isImages {
		serperKey, braveKey = "serper-images", "brave-images"
	}
	rrfDefault := requestedMode == "" && p.Federate == nil && explicit == nil && in.DefaultMode == "rrf" &&
		strings.ToLower(strings.TrimSpace(in.EnvDefaultMode)) != "waterfall" &&
		cfg(serperKey) && cfg(braveKey) && !in.BraveDisabled
	mode := requestedMode
	if rrfDefault {
		mode = "rrf"
	}
	waterfall := !(p.Federate != nil && *p.Federate) && mode != "rrf"
	out.Mode = "rrf"
	if waterfall {
		out.Mode = "waterfall"
	}
	braveOff := in.BraveDisabled || mode == "serper" || (explicit != nil && !explicit[braveKey])
	inlineSite := HasInlineSite(query)
	unscoped := len(out.IncludeDomains) == 0 && !inlineSite && out.TimeRange == ""
	engine := strings.ToLower(strings.TrimSpace(in.CloudflareEngine))
	if engine == "" {
		engine = "ceramic"
	}

	var has map[string]bool
	if isImages {
		has = map[string]bool{
			"serper-images":  cfg("serper-images") && allows("serper-images"),
			"brave-images":   cfg("brave-images") && !braveOff,
			"searxng-images": cfg("searxng-images") && allows("searxng-images"),
		}
	} else {
		has = map[string]bool{
			"serper":  cfg("serper") && allows("serper"),
			"brave":   cfg("brave") && !braveOff,
			"tavily":  cfg("tavily") && mode != "serper" && allows("tavily"),
			"searxng": cfg("searxng") && allows("searxng"),
			// Cloudflare Web Search and Ceramic document no domain/date filters: unscoped queries only. With its default
			// Ceramic engine Cloudflare is opt-in like direct Ceramic; another engine (exa, linkup) joins the default chain.
			"cloudflare": cfg("cloudflare") && mode != "serper" && unscoped &&
				((explicit == nil && engine != "ceramic") || (explicit != nil && explicit["cloudflare"])),
			// Ceramic direct is opt-in: on recent, how-to, local and news queries its index was stale and it returned
			// confident off-topic hits, which the thin-results waterfall never falls back from.
			"ceramic": cfg("ceramic") && explicit != nil && explicit["ceramic"] && mode != "serper" && unscoped,
		}
	}
	out.SkipCloudflareUnlessCeramicFailed = !isImages && has["ceramic"] && engine == "ceramic"
	for _, v := range has {
		out.HasExternal = out.HasExternal || v
	}

	// Edge map, Wikipedia and the effective domain scope.
	out.EdgeMap = ExtractEdgeMap(query, out.IncludeDomains)
	explicitWiki := p.Wikipedia != nil && *p.Wikipedia
	allWiki := func(ds []string) bool {
		if len(ds) == 0 {
			return false
		}
		for _, d := range ds {
			if !extract.IsWikipediaHost(d) {
				return false
			}
		}
		return true
	}
	out.Wikipedia.Resolver = !isImages && (explicitWiki || allWiki(out.EdgeMap.Domains) || allWiki(out.IncludeDomains))
	langHost := ""
	if len(out.EdgeMap.Domains) > 0 {
		langHost = out.EdgeMap.Domains[0]
	} else if len(out.IncludeDomains) > 0 {
		langHost = out.IncludeDomains[0]
	}
	fallbackLang := extract.ExtractWikipediaLangFromHost(langHost)
	if fallbackLang == "" {
		fallbackLang = "en"
	}
	rawLang, _ := p.Lang.(string)
	out.Wikipedia.Lang = normalizeWikiLang(rawLang, fallbackLang)
	out.Wikipedia.Host = out.Wikipedia.Lang + ".wikipedia.org"
	anyWikiDomain := slices.ContainsFunc(out.EdgeMap.Domains, extract.IsWikipediaHost)
	out.CanEdgeMap = !isImages && in.AllowLiveFetch && len(out.EdgeMap.Domains) > 0 && !out.Wikipedia.Resolver && !anyWikiDomain
	switch {
	case out.Wikipedia.Resolver && explicitWiki && len(out.IncludeDomains) == 0 && len(out.EdgeMap.SiteDomains) == 0:
		out.EffectiveIncludeDomains = []string{out.Wikipedia.Host}
	case out.Wikipedia.Resolver && len(out.IncludeDomains) > 0:
		out.EffectiveIncludeDomains = slices.Clone(out.IncludeDomains)
	case out.Wikipedia.Resolver && len(out.EdgeMap.SiteDomains) > 0:
		for _, d := range out.EdgeMap.SiteDomains {
			if d == "wikipedia.org" {
				d = out.Wikipedia.Host
			}
			out.EffectiveIncludeDomains = append(out.EffectiveIncludeDomains, d)
		}
	case out.Wikipedia.Resolver:
		out.EffectiveIncludeDomains = []string{out.Wikipedia.Host}
	case len(out.IncludeDomains) > 0:
		out.EffectiveIncludeDomains = slices.Clone(out.IncludeDomains)
	default:
		out.EffectiveIncludeDomains = slices.Clone(out.EdgeMap.SiteDomains)
	}
	if out.EffectiveIncludeDomains == nil {
		out.EffectiveIncludeDomains = []string{}
	}
	if out.Wikipedia.Resolver {
		bare := out.EdgeMap.FilterTerms
		if bare == "" {
			bare = strings.TrimSpace(reSiteToken().ReplaceAllString(query, ""))
		}
		out.Wikipedia.GuessURL = extract.BuildWikipediaDirectTitleGuessURL(bare, out.Wikipedia.Lang)
	}
	out.SerpQuery = query
	if out.Wikipedia.Resolver && !inlineSite {
		out.SerpQuery = "site:" + out.Wikipedia.Host + " " + query
	}

	// Phases. Waterfall: quality first (Serper, then Brave, then the opt-in engines and SearXNG), each only while thin.
	// RRF: everything together, Cloudflare after (it may only be the Ceramic fallback). Tavily is the paid fallback in
	// both modes. Wikipedia resolution never uses Ceramic or Cloudflare (no site: support).
	usable := func(id string) bool {
		return has[id] && !(out.Wikipedia.Resolver && (id == "ceramic" || id == "cloudflare"))
	}
	if isImages {
		if waterfall {
			for _, id := range []string{"serper-images", "brave-images", "searxng-images"} {
				if has[id] {
					out.Phases = append(out.Phases, []string{id})
				}
			}
		} else {
			var first []string
			for _, id := range []string{"serper-images", "brave-images", "searxng-images"} {
				if has[id] {
					first = append(first, id)
				}
			}
			if len(first) > 0 {
				out.Phases = append(out.Phases, first)
			}
		}
	} else if waterfall {
		for _, id := range []string{"serper", "brave", "ceramic", "cloudflare", "searxng"} {
			if usable(id) {
				out.Phases = append(out.Phases, []string{id})
			}
		}
	} else {
		var first []string
		for _, id := range []string{"ceramic", "serper", "brave", "searxng"} {
			if usable(id) {
				first = append(first, id)
			}
		}
		if len(first) > 0 {
			out.Phases = append(out.Phases, first)
		}
		if usable("cloudflare") {
			out.Phases = append(out.Phases, []string{"cloudflare"})
		}
	}
	if !isImages && out.Class == ClassNews {
		out.Phases = orderForFreshness(out.Phases, explicit == nil, waterfall)
	}
	if out.Phases == nil {
		out.Phases = [][]string{}
	}
	out.Fallback = []string{}
	if !isImages && has["tavily"] {
		out.Fallback = []string{"tavily"}
	}
	out.MinSatisfiedHits = min(3, out.MaxResults)

	country, _ := p.Country.(string)
	language, _ := p.Language.(string)
	category, _ := p.Category.(string)
	if isImages {
		category = ""
	}
	base := Input{Query: out.SerpQuery, Count: out.MaxResults * 2, TimeRange: out.TimeRange, Country: country, Language: language, Category: category}
	for id, ok := range has {
		if !ok {
			continue
		}
		pin := base
		switch id {
		case "serper", "serper-images":
			if !out.Wikipedia.Resolver {
				pin.IncludeDomains = slices.Clone(out.IncludeDomains)
			}
		case "tavily":
			if out.Wikipedia.Resolver {
				pin.IncludeDomains = slices.Clone(out.EffectiveIncludeDomains)
			} else {
				pin.IncludeDomains = slices.Clone(out.IncludeDomains)
			}
			pin.ExcludeDomains = slices.Clone(out.ExcludeDomains)
		case "cloudflare":
			pin.Vars = map[string]string{"engine": engine}
		}
		out.Inputs[id] = pin
	}

	out.Diversity = p.Diversity == nil || *p.Diversity
	detail, _ := p.Detail.(string)
	out.Detail = NormalizeDetail(detail)
	if p.TimeoutMs != nil && !math.IsNaN(float64(*p.TimeoutMs)) && !math.IsInf(float64(*p.TimeoutMs), 0) && *p.TimeoutMs > 0 {
		f := math.Floor(float64(*p.TimeoutMs))
		if f < 1_000 {
			out.TimeoutMs = 1_000
		} else if f > 60_000 {
			out.TimeoutMs = 60_000
		} else {
			out.TimeoutMs = int(f)
		}
	}
	if p.BudgetUSD != nil && !math.IsNaN(float64(*p.BudgetUSD)) && !math.IsInf(float64(*p.BudgetUSD), 0) && *p.BudgetUSD >= 0 {
		out.BudgetUSD = float64(*p.BudgetUSD)
		if out.BudgetUSD == 0 {
			out.BudgetUSD = 1e-12 // a zero budget allows only free providers
		}
	}
	out.HasExternal = len(out.Phases) > 0 || len(out.Fallback) > 0
	applyHealthAndBudgets(&out, in)
	out.CacheTTLMs = ClassTTLMs(out.Class)
	if p.CacheTTL != nil && !math.IsNaN(float64(*p.CacheTTL)) && !math.IsInf(float64(*p.CacheTTL), 0) {
		ttlMs := float64(*p.CacheTTL) * 1000
		if ttlMs <= 0 {
			out.CacheTTLMs = 0
		} else if ttlMs >= float64(MaxCacheTTLMs) {
			out.CacheTTLMs = MaxCacheTTLMs
		} else {
			out.CacheTTLMs = int64(ttlMs)
		}
	}
	out.CacheKeys = map[string]string{}
	for _, ph := range append(slices.Clone(out.Phases), out.Fallback) {
		for _, id := range ph {
			out.CacheKeys[id] = CacheMaterial(id, out.Inputs[id])
		}
	}

	// Cache bound.
	out.CacheMaxAgeMs = DefaultCacheMaxAgeMs
	if p.NoCache != nil && *p.NoCache {
		out.CacheMaxAgeMs = 0
	} else if v := firstFlexFloat(p.MaxAgeMsSnake, p.MaxAgeMs); v != nil && !math.IsNaN(*v) && !math.IsInf(*v, 0) {
		f := math.Floor(*v)
		if f <= 0 {
			out.CacheMaxAgeMs = 0
		} else if f >= 9223372036854774784.0 {
			out.CacheMaxAgeMs = math.MaxInt64
		} else {
			out.CacheMaxAgeMs = int64(f)
		}
	}

	// Unhonored options.
	if truthy(firstNonNil(p.IncludeAnswerSnake, p.IncludeAnswer)) {
		out.Unhonored = append(out.Unhonored, "include_answer")
	}
	if !in.AllowLiveFetch {
		if truthy(firstNonNil(p.IncludeRawContentSnake, p.IncludeRawContent)) {
			out.Unhonored = append(out.Unhonored, "include_raw_content")
		}
		if len(out.EdgeMap.Domains) > 0 && !out.Wikipedia.Resolver {
			out.Unhonored = append(out.Unhonored, "site_crawl")
		}
	}
	if out.TimeRange != "" && in.CollectionsRequested > 0 && !out.HasExternal {
		out.Unhonored = append(out.Unhonored, "time_range")
	}

	if !out.HasExternal && !out.CanEdgeMap && !out.Wikipedia.Resolver && (!in.HasCollectionSearch || in.CollectionsRequested == 0) {
		return Plan{
			Status: 503, Error: NotConfiguredError, Message: NotConfiguredMessage, Retryable: true,
		}
	}
	return out
}

// NotConfiguredError and NotConfiguredMessage answer a search when nothing can serve it: no web provider is
// configured and no collection index is available. Both go to clients, so they never name server env vars;
// the jobs tool answers the same condition with the same code.
const (
	NotConfiguredError   = "search_backend_unavailable"
	NotConfiguredMessage = "Open-web search is not available on this Hub right now. Site-scoped (site:) queries, Wikipedia lookups and indexed collections may still work; retry later or contact the Hub operator."
)

// NotConfiguredOperatorHint tells an operator what to set. It goes to server logs and docs only.
const NotConfiguredOperatorHint = "web search has no provider: set SERPER_API_KEY, BRAVE_API_KEY, TAVILY_API_KEY or SEARXNG_URL, or bind the SEARCH D1 collection index"

func normalizeWikiLang(raw, fallback string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s != "" && extract.IsWikipediaHost(s+".wikipedia.org") && extract.ExtractWikipediaLangFromHost(s+".wikipedia.org") != "" {
		return s
	}
	return strings.ToLower(strings.TrimSpace(fallback))
}

func normalizeDomainList(raw any) []string {
	list, ok := raw.([]any)
	out := []string{}
	if !ok {
		return out
	}
	for _, v := range list {
		s, ok := v.(string)
		if !ok {
			continue
		}
		d := strings.TrimRight(strings.TrimPrefix(strings.ToLower(strings.TrimSpace(s)), "*."), ".")
		if reSafeDomain().MatchString(d) {
			out = append(out, d)
		}
		if len(out) == 30 {
			break
		}
	}
	return out
}

var reSiteOperator = lazyRegexp(`(?i)\bsite:([A-Za-z0-9.-]+\.[A-Za-z]{2,})((?:/[^\s"')]*)?)`)
var reTrailingPunct = lazyRegexp(`[.,;:!?]+$`)
var reSiteToken = lazyRegexp(`(?i)\bsite:\S+`)

// ExtractEdgeMap reads site: operators (with optional paths) and include_domains: with one or two target domains the
// hub may crawl the site's /llms.txt and sitemap directly. FilterTerms is the query without its site: operators.
func ExtractEdgeMap(query string, includeDomains []string) EdgeMapSpec {
	spec := EdgeMapSpec{Domains: []string{}, SiteDomains: []string{}, SiteURLs: []string{}, SitePrefixes: []string{}}
	stripped := reSiteOperator().ReplaceAllStringFunc(query, func(m string) string {
		sub := reSiteOperator().FindStringSubmatch(m)
		dom := strings.TrimRight(strings.TrimPrefix(strings.ToLower(sub[1]), "*."), ".")
		if reSafeDomain().MatchString(dom) {
			if !slices.Contains(spec.SiteDomains, dom) {
				spec.SiteDomains = append(spec.SiteDomains, dom)
			}
			cleanPath := strings.TrimRight(reTrailingPunct().ReplaceAllString(sub[2], ""), "/")
			target := "https://" + dom + "/"
			if cleanPath != "" {
				target = "https://" + dom + cleanPath + "/"
			}
			if !slices.Contains(spec.SiteURLs, target) {
				spec.SiteURLs = append(spec.SiteURLs, target)
			}
			if cleanPath != "" {
				prefix := strings.ToLower("https://" + dom + cleanPath)
				if !slices.Contains(spec.SitePrefixes, prefix) {
					spec.SitePrefixes = append(spec.SitePrefixes, prefix)
				}
			}
		}
		return " "
	})
	spec.FilterTerms = strings.Join(strings.Fields(stripped), " ")
	combined := slices.Clone(spec.SiteDomains)
	for _, d := range includeDomains {
		if !slices.Contains(combined, d) {
			combined = append(combined, d)
		}
	}
	if len(combined) == 0 || len(combined) > 2 {
		spec.SiteURLs = []string{}
		return spec
	}
	spec.Domains = combined
	urls := slices.Clone(spec.SiteURLs)
	for _, d := range includeDomains {
		if !slices.Contains(spec.SiteDomains, d) {
			urls = append(urls, "https://"+d+"/")
		}
	}
	spec.SiteURLs = urls[:min(2, len(urls))]
	return spec
}

func firstNonNil(vals ...any) any {
	for _, v := range vals {
		if v != nil {
			return v
		}
	}
	return nil
}

func truthy(v any) bool {
	switch t := v.(type) {
	case bool:
		return t
	case string:
		return t != ""
	case float64:
		return t != 0
	case nil:
		return false
	}
	return true
}

// RequestedSourceGroups returns the ordered, deduplicated subset of ["web", "images", "news"] named in raw.
// It accepts strings or Firecrawl-style objects ({"type":"images"}).
func RequestedSourceGroups(raw any) []string {
	var out []string
	add := func(v any) {
		if m, ok := v.(map[string]any); ok {
			v = m["type"]
		}
		s, ok := v.(string)
		if !ok {
			return
		}
		var group string
		switch strings.ToLower(strings.TrimSpace(s)) {
		case "web":
			group = "web"
		case "image", "images":
			group = "images"
		case "news":
			group = "news"
		default:
			return
		}
		if !slices.Contains(out, group) {
			out = append(out, group)
		}
	}
	switch list := raw.(type) {
	case []any:
		for _, item := range list {
			add(item)
		}
	case []string:
		for _, item := range list {
			add(item)
		}
	}
	return out
}

func isImageToken(v any) bool {
	s, ok := v.(string)
	if !ok {
		return false
	}
	t := strings.ToLower(strings.TrimSpace(s))
	return t == "images" || t == "image"
}

func onlyImageProviders(raw any) bool {
	list, ok := raw.([]any)
	if !ok || len(list) == 0 {
		return false
	}
	found := 0
	for _, v := range list {
		s, ok := v.(string)
		if !ok {
			return false
		}
		t := strings.ToLower(strings.TrimSpace(s))
		if !strings.HasSuffix(t, "-images") {
			return false
		}
		found++
	}
	return found > 0
}

func isImageSearchRequest(p searchPayload, groups []string) bool {
	if isImageToken(p.SearchType) || isImageToken(p.SearchTypeSnake) || isImageToken(p.Topic) || isImageToken(p.Category) {
		return true
	}
	if onlyImageProviders(p.Providers) {
		return true
	}
	return len(groups) == 1 && groups[0] == "images"
}

func deriveImageConfigured(in map[string]bool) map[string]bool {
	out := maps.Clone(in)
	if out == nil {
		out = map[string]bool{}
	}
	for _, base := range []string{"serper", "brave", "searxng"} {
		img := base + "-images"
		if _, set := out[img]; !set && out[base] {
			out[img] = true
		}
	}
	return out
}

func baseProviderID(id string) string {
	return strings.TrimSuffix(id, "-images")
}

// applyHealthAndBudgets drops providers whose monthly cap is spent (or unknown with a cap set), whose cost would exceed
// the request budget (worst case: every phase and the fallback run), or whose circuit is open, recording why.
func applyHealthAndBudgets(out *Plan, in PlanInput) {
	spent := 0.0
	keep := func(id string) bool {
		cost := CostOf(id)
		baseID := baseProviderID(id)
		capRaw := in.MonthCaps[id]
		spentUSD := in.MonthSpentUSD[id]
		if capRaw == "" && baseID != id {
			capRaw = in.MonthCaps[baseID]
			spentUSD = in.MonthSpentUSD[baseID] + in.MonthSpentUSD[id]
		} else if baseID == id {
			spentUSD = in.MonthSpentUSD[baseID] + in.MonthSpentUSD[baseID+"-images"]
		}
		if capUSD := monthCap(capRaw); capUSD > 0 && (!in.SpendKnown || spentUSD >= capUSD) {
			out.Skipped = append(out.Skipped, CallRecord{Provider: id, Code: "budget_exceeded", Skipped: true})
			return false
		}
		if out.BudgetUSD > 0 && spent+cost > out.BudgetUSD+1e-12 {
			out.Skipped = append(out.Skipped, CallRecord{Provider: id, Code: "budget_exceeded", Skipped: true})
			return false
		}
		if ok, _ := BreakerAllow(in.Breakers[id], in.NowMs); !ok {
			out.Skipped = append(out.Skipped, CallRecord{Provider: id, Code: "breaker_open", Skipped: true, Breaker: "open"})
			return false
		}
		spent += cost
		return true
	}
	var phases [][]string
	for _, ph := range out.Phases {
		var kept []string
		for _, id := range ph {
			if keep(id) {
				kept = append(kept, id)
			}
		}
		if len(kept) > 0 {
			phases = append(phases, kept)
		}
	}
	if phases == nil {
		phases = [][]string{}
	}
	out.Phases = phases
	var fb []string
	for _, id := range out.Fallback {
		if keep(id) {
			fb = append(fb, id)
		}
	}
	if fb == nil {
		fb = []string{}
	}
	out.Fallback = fb
}

// orderForFreshness drops low-freshness engines for news queries when the caller named no providers (stale indexes
// answer recent questions confidently and wrongly) and, in waterfall mode, calls high-freshness providers first.
// Parallel phases keep their shape.
func orderForFreshness(phases [][]string, dropLow, waterfall bool) [][]string {
	if !waterfall {
		var out [][]string
		for _, ph := range phases {
			kept := slices.DeleteFunc(slices.Clone(ph), func(id string) bool { return dropLow && freshnessRank(id) == 2 })
			if len(kept) > 0 {
				out = append(out, kept)
			}
		}
		return out
	}
	var ids []string
	for _, ph := range phases {
		ids = append(ids, ph...)
	}
	if dropLow {
		ids = slices.DeleteFunc(ids, func(id string) bool { return freshnessRank(id) == 2 })
	}
	slices.SortStableFunc(ids, func(a, b string) int { return freshnessRank(a) - freshnessRank(b) })
	out := make([][]string, 0, len(ids))
	for _, id := range ids {
		out = append(out, []string{id})
	}
	return out
}

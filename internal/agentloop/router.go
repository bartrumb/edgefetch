package agentloop

import (
	"math"
	"net/url"
	"sort"
	"strings"
	"sync"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

// AdapterCatalogItem describes an indexed keyless site or ATS adapter for dynamic intent routing.
type AdapterCatalogItem struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Category    string   `json:"category"`
	Description string   `json:"description"`
	Domains     []string `json:"domains"`
	ExampleURLs []string `json:"exampleUrls"`
}

// RankedAdapterMatch represents a scored adapter returned by FindRelevantAdapters.
type RankedAdapterMatch struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Category    string   `json:"category"`
	Description string   `json:"description"`
	Domains     []string `json:"domains"`
	ExampleURLs []string `json:"exampleUrls"`
	Score       float64  `json:"score"`
}

// FindRelevantAdaptersInput configures a dynamic adapter search query.
type FindRelevantAdaptersInput struct {
	Query    string               `json:"query"`
	URLs     []string             `json:"urls,omitempty"`
	Category string               `json:"category,omitempty"`
	Limit    int                  `json:"limit,omitempty"`
	Adapters []AdapterCatalogItem `json:"adapters,omitempty"`
	// Routing selects the stricter agent-routing mode (routedAdapters): adapters whose domain matches a seed URL host
	// rank first, filler words are ignored, and keyword-only matches must reach RoutingMinKeywordScore.
	// find_extractors-style lookups leave it false and keep the permissive ranking.
	Routing bool `json:"routing,omitempty"`
}

type indexedAdapterEntry struct {
	item             AdapterCatalogItem
	idLower          string
	idSpaced         string
	nameLower        string
	searchable       string
	cleanDomains     []string
	idNameTokens     map[string]bool
	searchableTokens map[string]bool
}

var categoryIntentKeywords = map[string][]string{
	"jobs": {
		"job", "jobs", "career", "careers", "hiring", "salary", "compensation", "role", "roles",
		"engineer", "ashby", "greenhouse", "lever", "workday", "workable", "rippling", "ats", "remote",
	},
	"finance": {
		"sec", "edgar", "10-k", "10-q", "8-k", "cik", "filing", "filings", "yc", "ycombinator",
		"startup", "founders", "batch", "polymarket", "odds", "prediction", "market",
	},
	"public-records": {
		"dataset", "open-data", "socrata", "ckan", "data.gov", "city", "municipal", "council",
		"ordinance", "legistar", "arcgis", "gis", "usaspending", "federal", "contract", "grant",
	},
	"research-health": {
		"paper", "preprint", "arxiv", "doi", "crossref", "citation", "citations", "openalex",
		"pubmed", "clinical", "trial", "nct", "fda", "recall", "adverse", "pubchem", "compound", "chemical",
	},
	"developer": {
		"github", "gitlab", "npm", "pypi", "crate", "crates", "rust", "rubygems", "packagist",
		"cve", "vulnerability", "nvd", "rfc", "ietf", "stackoverflow", "wayback", "archive", "app-store", "play-store",
	},
	"genai": {
		"huggingface", "openrouter", "llm", "models", "context-length", "pricing", "weights",
	},
	"commerce-social": {
		"shopify", "product", "price", "sku", "variant", "food", "barcode", "nutrition",
		"reddit", "hackernews", "hn", "bluesky", "mastodon", "youtube", "wikipedia",
	},
}

// RoutingMinKeywordScore is the minimum score a keyword-only (no seed-URL host match) adapter needs to be routed in
// Routing mode: roughly an adapter id phrase in the prompt, or two id/name tokens.
const RoutingMinKeywordScore = 12

var (
	reStripHTTPScheme = newLazyRegexp(`https?://`)
	reTokenSplit      = newLazyRegexp(`[^a-z0-9._-]+`)
	reBoundarySplit   = newLazyRegexp(`[^a-z0-9]+`)

	shortTokenAdapterAliases = map[string]string{
		"yc": "ycombinator",
		"hn": "hackernews",
	}

	// genericSearchTokens match many unrelated adapters (e.g. "news" in "Hacker News" matching 9 news outlets).
	genericSearchTokens = map[string]bool{
		"news": true, "api": true, "data": true, "docs": true, "store": true, "feed": true, "search": true,
	}

	// fixtureCDNHosts host sample data files in exampleUrls without identifying the adapter's real site.
	fixtureCDNHosts = map[string]bool{
		"raw.githubusercontent.com":  true,
		"gist.githubusercontent.com": true,
	}

	// routingStopwords are prompt filler words ignored in Routing mode: they substring-match many adapter names
	// ("the" in "The Movie Database", "site" in "websites") and their weak hits used to add up to a route.
	routingStopwords = map[string]bool{
		"the": true, "and": true, "for": true, "with": true, "from": true, "what": true, "which": true, "who": true,
		"how": true, "many": true, "much": true, "are": true, "was": true, "were": true, "has": true, "have": true,
		"this": true, "that": true, "these": true, "those": true, "its": true, "their": true, "there": true,
		"into": true, "about": true, "all": true, "any": true, "each": true, "some": true, "most": true, "more": true,
		"does": true, "did": true, "can": true, "should": true, "would": true, "please": true, "also": true,
		"version": true, "versions": true, "site": true, "sites": true, "website": true, "page": true, "pages": true,
		"homepage": true, "total": true, "totals": true, "listed": true, "list": true, "lists": true, "listing": true,
		"number": true, "count": true, "latest": true, "current": true, "today": true, "top": true, "new": true,
		"find": true, "get": true, "show": true, "tell": true, "give": true, "read": true, "check": true,
		"report": true, "summarize": true, "summary": true, "return": true, "extract": true, "fetch": true,
		"retrieve": true, "look": true, "using": true, "use": true, "official": true, "info": true,
		"information": true, "details": true, "data": true, "json": true, "url": true, "urls": true, "link": true,
		"links": true, "web": true, "online": true, "open": true,
		"only": true, "read-only": true, "readonly": true, "without": true, "strictly": true,
		"extractor": true, "extractors": true, "metadata": true, "onsite": true, "form": true, "forms": true,
		"signup": true, "tag": true, "tags": true, "yields": true, "article": true, "articles": true,
		"client": true, "clients": true, "server": true, "servers": true, "local": true, "remote": true,
		"stdio": true, "http": true, "https": true, "transport": true, "schema": true, "tool": true, "tools": true,
		"config": true, "configuration": true, "doc": true, "docs": true, "documentation": true, "guide": true,
		"guides": true, "quickstart": true, "support": true, "supported": true, "connection": true, "connections": true,
		"mode": true, "modes": true, "type": true, "types": true, "name": true, "names": true, "field": true,
		"fields": true, "value": true, "values": true, "object": true, "array": true, "string": true, "boolean": true,
		"table": true, "section": true, "sections": true, "format": true, "formats": true, "source": true,
		"sources": true, "option": true, "options": true,
	}

	defaultCatalogOnce   sync.Once
	cachedIndexedCatalog []indexedAdapterEntry
)

func isASCIIAlphaNum(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

// hasBoundedPhrase reports whether phrase occurs in haystack with non-alphanumeric boundaries on both sides.
func hasBoundedPhrase(haystack, phrase string) bool {
	if phrase == "" || len(phrase) > len(haystack) {
		return false
	}
	for start := 0; start <= len(haystack)-len(phrase); {
		idx := strings.Index(haystack[start:], phrase)
		if idx < 0 {
			return false
		}
		pos := start + idx
		leftOK := pos == 0 || !isASCIIAlphaNum(haystack[pos-1])
		rightPos := pos + len(phrase)
		rightOK := rightPos == len(haystack) || !isASCIIAlphaNum(haystack[rightPos])
		if leftOK && rightOK {
			return true
		}
		start = pos + 1
	}
	return false
}

func buildBoundaryTokenSet(s string) map[string]bool {
	parts := reBoundarySplit.Split(strings.ToLower(s), -1)
	set := make(map[string]bool, len(parts))
	for _, p := range parts {
		if p != "" {
			set[p] = true
		}
	}
	return set
}

func filterExampleURLsForSearch(exampleURLs, domains []string) []string {
	if len(exampleURLs) == 0 {
		return nil
	}
	domSet := make(map[string]bool, len(domains))
	for _, d := range domains {
		domSet[strings.TrimPrefix(strings.TrimPrefix(strings.ToLower(d), "*."), "www.")] = true
	}
	out := make([]string, 0, len(exampleURLs))
	for _, rawU := range exampleURLs {
		u, err := url.Parse(rawU)
		if err == nil {
			h := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
			if fixtureCDNHosts[h] && !domSet[h] {
				continue
			}
		}
		out = append(out, rawU)
	}
	return out
}

func buildIndexedEntry(a AdapterCatalogItem) indexedAdapterEntry {
	idLower := strings.ToLower(a.ID)
	nameLower := strings.ToLower(a.Name)
	descLower := strings.ToLower(a.Description)
	searchableExamples := filterExampleURLsForSearch(a.ExampleURLs, a.Domains)
	searchable := strings.ToLower(idLower + " " + nameLower + " " + descLower + " " +
		strings.Join(a.Domains, " ") + " " + strings.Join(searchableExamples, " "))
	cleanDoms := make([]string, 0, len(a.Domains))
	for _, d := range a.Domains {
		cd := strings.TrimPrefix(strings.TrimPrefix(strings.ToLower(d), "*."), "www.")
		if cd != "" && cd != "*" {
			cleanDoms = append(cleanDoms, cd)
		}
	}
	return indexedAdapterEntry{
		item:             a,
		idLower:          idLower,
		idSpaced:         strings.ReplaceAll(idLower, "-", " "),
		nameLower:        nameLower,
		searchable:       searchable,
		cleanDomains:     cleanDoms,
		idNameTokens:     buildBoundaryTokenSet(idLower + " " + nameLower),
		searchableTokens: buildBoundaryTokenSet(searchable),
	}
}

func loadDefaultIndexedCatalog() []indexedAdapterEntry {
	defaultCatalogOnce.Do(func() {
		all := extract.ListAdapters("")
		entries := make([]indexedAdapterEntry, 0, len(all))
		for _, d := range all {
			entries = append(entries, buildIndexedEntry(AdapterCatalogItem{
				ID:          d.ID,
				Name:        d.Name,
				Category:    d.Category,
				Description: d.Description,
				Domains:     append([]string(nil), d.Domains...),
				ExampleURLs: append([]string(nil), d.ExampleURLs...),
			}))
		}
		cachedIndexedCatalog = entries
	})
	return cachedIndexedCatalog
}

// DefaultTotalIndexedAdapters returns the total count of indexed built-in keyless adapters.
func DefaultTotalIndexedAdapters() int {
	return len(loadDefaultIndexedCatalog())
}

func tokenizeIntent(text string) []string {
	cleaned := reStripHTTPScheme.ReplaceAllString(strings.ToLower(text), " ")
	rawTokens := reTokenSplit.Split(cleaned, -1)
	out := make([]string, 0, len(rawTokens))
	for _, tok := range rawTokens {
		t := strings.TrimSpace(tok)
		if len(t) >= 2 {
			out = append(out, t)
		}
	}
	return out
}

// FindRelevantAdapters ranks all keyless site & ATS adapters against a natural-language query and optional
// seed URLs in <1ms using domain hits, slug/token specificity, and category intent boosting, with zero 3-source cap.
func FindRelevantAdapters(input FindRelevantAdaptersInput) []RankedAdapterMatch {
	var entries []indexedAdapterEntry
	if len(input.Adapters) > 0 {
		entries = make([]indexedAdapterEntry, len(input.Adapters))
		for i, a := range input.Adapters {
			entries[i] = buildIndexedEntry(a)
		}
	} else {
		entries = loadDefaultIndexedCatalog()
	}

	limit := input.Limit
	if limit <= 0 {
		limit = 8
	} else if limit > 50 {
		limit = 50
	}

	qTokens := tokenizeIntent(input.Query)
	qTokenSet := make(map[string]bool, len(qTokens))
	for _, t := range qTokens {
		qTokenSet[t] = true
	}
	qLower := strings.ToLower(input.Query)

	var urlHosts []string
	seenHosts := map[string]bool{}
	for _, rawU := range input.URLs {
		u, err := url.Parse(rawU)
		if err != nil || u.Host == "" {
			continue
		}
		h := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
		if h != "" && !seenHosts[h] {
			seenHosts[h] = true
			urlHosts = append(urlHosts, h)
		}
	}

	boostedCategories := map[string]bool{}
	for cat, kws := range categoryIntentKeywords {
		for _, kw := range kws {
			if qTokenSet[kw] || (len(kw) >= 4 && strings.Contains(qLower, kw)) {
				boostedCategories[cat] = true
				break
			}
		}
	}

	scored := make([]RankedAdapterMatch, 0, 16)
	hostMatchedIDs := map[string]bool{}
	for _, entry := range entries {
		adapter := entry.item
		if input.Category != "" && adapter.Category != input.Category {
			continue
		}
		score := 0.0
		hostMatched := false
		domainInPrompt := false
		for _, cleanDom := range entry.cleanDomains {
			for _, uh := range urlHosts {
				if uh == cleanDom || strings.HasSuffix(uh, "."+cleanDom) {
					score += 25
					hostMatched = true
				}
			}
			if hasBoundedPhrase(qLower, cleanDom) {
				score += 18
				domainInPrompt = true
			}
		}

		qTrim := strings.TrimSpace(qLower)
		qCompact := strings.ReplaceAll(strings.ReplaceAll(qTrim, " ", ""), "-", "")
		idCompact := strings.ReplaceAll(entry.idLower, "-", "")
		if qTrim != "" && (entry.idLower == qTrim || entry.idSpaced == qTrim || (len(qCompact) >= 4 && idCompact == qCompact)) {
			score += 20
		} else if len(qTrim) >= 4 && strings.Contains(qTrim, " ") && hasBoundedPhrase(entry.nameLower, qTrim) {
			score += 18
		}
		explicitIDMatch := (len(entry.idLower) >= 4 && qTokenSet[entry.idLower]) ||
			(len(entry.idSpaced) >= 4 && hasBoundedPhrase(qLower, entry.idSpaced))
		if explicitIDMatch || qTokenSet[entry.idLower] {
			score += 14
		}

		for _, tok := range qTokens {
			if input.Routing && routingStopwords[tok] {
				continue
			}
			weight := 1.0
			if !input.Routing && genericSearchTokens[tok] && len(qTokens) > 1 {
				weight = 0.25
			}
			if len(tok) < 3 {
				aliasID, ok := shortTokenAdapterAliases[tok]
				if !ok {
					continue
				}
				if entry.idNameTokens[tok] || entry.idLower == aliasID {
					score += 6 * weight
				} else if entry.searchableTokens[tok] {
					score += 2.5 * weight
				}
				continue
			}
			if len(tok) == 3 && !strings.ContainsAny(tok, "._-") {
				if entry.idNameTokens[tok] {
					score += 6 * weight
				} else if entry.searchableTokens[tok] {
					score += 2.5 * weight
				}
				continue
			}
			if input.Routing {
				if !strings.ContainsAny(tok, "._-") {
					if entry.idNameTokens[tok] {
						score += 6
					} else if entry.searchableTokens[tok] {
						score += 2.5
					}
				} else {
					if hasBoundedPhrase(entry.idLower, tok) || hasBoundedPhrase(entry.nameLower, tok) {
						score += 6
					} else if hasBoundedPhrase(entry.searchable, tok) {
						score += 2.5
					}
				}
				continue
			}
			if strings.Contains(entry.idLower, tok) || strings.Contains(entry.nameLower, tok) {
				score += 6 * weight
			} else if strings.Contains(entry.searchable, tok) {
				score += 2.5 * weight
			}
		}

		if score > 0 && boostedCategories[adapter.Category] {
			score += 3
		}
		if input.Routing && len(urlHosts) > 0 && !hostMatched && !domainInPrompt && !explicitIDMatch {
			continue
		}
		if input.Routing && !hostMatched && score < RoutingMinKeywordScore {
			continue
		}
		if input.Routing && hostMatched {
			hostMatchedIDs[adapter.ID] = true
		}

		if score > 0 || (input.Category != "" && adapter.Category == input.Category) {
			exCount := min(2, len(adapter.ExampleURLs))
			examples := make([]string, exCount)
			copy(examples, adapter.ExampleURLs[:exCount])
			domains := make([]string, len(adapter.Domains))
			copy(domains, adapter.Domains)
			scored = append(scored, RankedAdapterMatch{
				ID:          adapter.ID,
				Name:        adapter.Name,
				Category:    adapter.Category,
				Description: adapter.Description,
				Domains:     domains,
				ExampleURLs: examples,
				Score:       math.Round(score*10) / 10,
			})
		}
	}

	sort.Slice(scored, func(i, j int) bool {
		// Routing mode: URL-host matches rank ahead of every keyword-only match.
		if hi, hj := hostMatchedIDs[scored[i].ID], hostMatchedIDs[scored[j].ID]; hi != hj {
			return hi
		}
		if scored[i].Score != scored[j].Score {
			return scored[i].Score > scored[j].Score
		}
		return scored[i].ID < scored[j].ID
	})
	if !input.Routing && len(urlHosts) == 0 && len(qTokens) <= 3 && len(scored) > 1 && scored[0].Score >= 20 {
		cutoff := scored[0].Score * 0.35
		kept := scored[:0]
		for _, m := range scored {
			if m.Score >= cutoff {
				kept = append(kept, m)
			}
		}
		scored = kept
	}
	if len(scored) > limit {
		scored = scored[:limit]
	}
	return scored
}

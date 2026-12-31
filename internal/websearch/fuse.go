package websearch

import (
	"math"
	"net/url"
	"slices"
	"strings"
	"unicode"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

// RRFK is the reciprocal-rank-fusion constant.
const RRFK = 60.0

// RerankHead is how many fused candidates a reranker sees (matches rerank.MaxCandidates).
const RerankHead = 25

// Item is one hit in a source list: a provider's result, an edge-map entry or a stored-collection hit.
type Item struct {
	URL          string  `json:"url"`
	FetchURL     string  `json:"fetchUrl,omitempty"`
	Title        string  `json:"title"`
	Snippet      string  `json:"snippet"`
	IsFiller     bool    `json:"isFiller,omitempty"`
	Weight       float64 `json:"rrfWeight,omitempty"`
	ImageURL     string  `json:"imageUrl,omitempty"`
	ThumbnailURL string  `json:"thumbnailUrl,omitempty"`
	ImageWidth   int     `json:"imageWidth,omitempty"`
	ImageHeight  int     `json:"imageHeight,omitempty"`
	ImageFormat  string  `json:"imageFormat,omitempty"`
	Source       string  `json:"source,omitempty"`
}

// List is one source's ranked hits.
type List struct {
	Provider string `json:"provider"`
	Items    []Item `json:"items"`
}

// Filters scope results to the caller's domains and site: paths.
type Filters struct {
	IncludeDomains []string `json:"includeDomains"`
	ExcludeDomains []string `json:"excludeDomains"`
	SitePrefixes   []string `json:"sitePrefixes"`
}

// Entry is one fused result.
type Entry struct {
	URL            string   `json:"url"`
	FetchURL       string   `json:"fetchUrl,omitempty"`
	Title          string   `json:"title"`
	Content        string   `json:"content"`
	RRFScore       float64  `json:"rrfScore"`
	Providers      []string `json:"providers"`
	IsFiller       bool     `json:"isFiller,omitempty"`
	CanonicalTitle string   `json:"canonicalTitle,omitempty"`
	Lang           string   `json:"lang,omitempty"`
	ImageURL       string   `json:"imageUrl,omitempty"`
	ThumbnailURL   string   `json:"thumbnailUrl,omitempty"`
	ImageWidth     int      `json:"imageWidth,omitempty"`
	ImageHeight    int      `json:"imageHeight,omitempty"`
	ImageFormat    string   `json:"imageFormat,omitempty"`
	Source         string   `json:"source,omitempty"`
	// Breakdown lists each source's contribution; the scores sum to RRFScore.
	Breakdown []Contribution `json:"scoreBreakdown,omitempty"`
}

// Contribution is one source's share of a fused score: weight / (k + rank), times any locale penalty.
type Contribution struct {
	Provider string  `json:"provider"`
	Rank     int     `json:"rank"`
	Weight   float64 `json:"weight"`
	Score    float64 `json:"score"`
}

// HostMatches reports whether host equals a rule domain or is a subdomain of one.
func HostMatches(host string, domains []string) bool {
	h := strings.TrimRight(strings.ToLower(host), ".")
	for _, d := range domains {
		if h == d || strings.HasSuffix(h, "."+d) {
			return true
		}
	}
	return false
}

// MatchesSitePrefixes reports whether a URL falls under one of the site: path prefixes (true when there are none).
func MatchesSitePrefixes(rawURL string, prefixes []string) bool {
	if len(prefixes) == 0 {
		return true
	}
	lower := strings.ToLower(rawURL)
	for _, p := range prefixes {
		if lower == p || strings.HasPrefix(lower, p+"/") || strings.HasPrefix(lower, p+"?") || strings.HasPrefix(lower, p+".") {
			return true
		}
	}
	return false
}

func (f Filters) allows(rawURL string) (host string, ok bool) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Hostname() == "" {
		return "", false
	}
	host = u.Hostname()
	if len(f.IncludeDomains) > 0 && !HostMatches(host, f.IncludeDomains) {
		return host, false
	}
	if len(f.ExcludeDomains) > 0 && HostMatches(host, f.ExcludeDomains) {
		return host, false
	}
	return host, MatchesSitePrefixes(rawURL, f.SitePrefixes)
}

// CountMatching counts distinct result URLs across lists that pass the filters; the waterfall stops once it reaches
// Plan.MinSatisfiedHits.
func CountMatching(lists []List, f Filters) int {
	seen := map[string]bool{}
	for _, l := range lists {
		for _, it := range l.Items {
			if _, ok := f.allows(it.URL); ok {
				seen[it.URL] = true
			}
		}
	}
	return len(seen)
}

// CountWikipediaArticles counts hits that are Wikipedia article URLs (the hub tries one direct title guess when none).
func CountWikipediaArticles(lists []List) int {
	n := 0
	for _, l := range lists {
		for _, it := range l.Items {
			if extract.ParseWikipediaArticleURL(it.URL) != nil {
				n++
			}
		}
	}
	return n
}

// CollectionHit is a stored-collection (BM25 / FTS) hit before shaping.
type CollectionHit struct {
	URL     string `json:"url"`
	Title   string `json:"title"`
	Heading string `json:"heading,omitempty"`
	Snippet string `json:"snippet"`
	Text    string `json:"text,omitempty"`
}

// ShapeCollectionHits canonicalizes, filters and dedupes stored-collection hits.
func ShapeCollectionHits(hits []CollectionHit, f Filters) []Item {
	out := []Item{}
	seen := map[string]bool{}
	for _, h := range hits {
		canon, ok := CanonicalizeURL(h.URL)
		if !ok || seen[canon] {
			continue
		}
		if _, ok := f.allows(canon); !ok {
			continue
		}
		seen[canon] = true
		title := CleanText(firstNonEmptyStr(h.Title, h.Heading))
		if title == "" {
			title = HumanizeURLTitle(canon)
		}
		snippet := h.Snippet
		if snippet == "" {
			snippet = truncRunes(h.Text, 320)
		}
		out = append(out, Item{URL: canon, Title: title, Snippet: CleanText(snippet)})
	}
	return out
}

// MapEntry is one entry from the hub's site map (llms.txt, sitemap, homepage links).
type MapEntry struct {
	URL         string `json:"url"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Source      string `json:"source"`
}

var edgeMapStopwords = map[string]bool{
	"the": true, "and": true, "for": true, "with": true, "from": true, "into": true, "that": true, "this": true,
	"how": true, "what": true, "when": true, "where": true, "using": true,
}

// ShapeEdgeMapEntries turns site-map entries into ranked hits. Entries matching few of a multi-word query's terms are
// weak filler (weight 0.2) so full-text hits from search engines and collections outrank them.
func ShapeEdgeMapEntries(entries []MapEntry, spec EdgeMapSpec, hasExternal bool, domain string) []Item {
	var tokens []string
	seenTok := map[string]bool{}
	for _, t := range strings.FieldsFunc(strings.ToLower(spec.FilterTerms), func(r rune) bool {
		return !(unicode.IsLetter(r) || unicode.IsNumber(r) || r == '_')
	}) {
		if len([]rune(t)) >= 2 && !edgeMapStopwords[t] && !seenTok[t] {
			seenTok[t] = true
			tokens = append(tokens, t)
		}
	}
	out := []Item{}
	for _, e := range entries {
		src := e.Source
		if src == "" {
			src = "sitemap"
		}
		title, desc := CleanText(e.Title), CleanText(e.Description)
		if src == "seed" || (src == "homepage" && title == "" && spec.FilterTerms == "") {
			continue
		}
		canon, ok := CanonicalizeURL(e.URL)
		if !ok || !MatchesSitePrefixes(canon, spec.SitePrefixes) {
			continue
		}
		hay := strings.ToLower(canon + " " + title + " " + desc)
		matched := 0
		for _, t := range tokens {
			if strings.Contains(hay, t) {
				matched++
			}
		}
		coverage := 1.0
		if len(tokens) > 0 {
			coverage = float64(matched) / float64(len(tokens))
		}
		weak := len(tokens) >= 3 && coverage < 0.5
		weight := 1.0
		switch {
		case weak:
			weight = 0.2
		case hasExternal && src != "llms.txt":
			weight = 0.8
		}
		snippet := desc
		if snippet == "" && title != "" {
			snippet = "Listed in " + src + " on " + domain
		}
		if title == "" {
			title = HumanizeURLTitle(canon)
		}
		out = append(out, Item{URL: canon, Title: title, Snippet: snippet, IsFiller: CleanText(e.Title) == "" || weak, Weight: weight})
	}
	return out
}

// FuseInput is everything fusion needs.
type FuseInput struct {
	Lists             []List  `json:"lists"`
	Filters           Filters `json:"filters"`
	Query             string  `json:"query"`
	WikipediaResolver bool    `json:"wikipediaResolver"`
	MaxResults        int     `json:"maxResults"`
	SearchType        string  `json:"searchType,omitempty"`
}

var (
	reForeignLocaleSeg = lazyRegexp(`(?i)^/(ja|ko|zh(?:-[a-z]{2,4})?|es(?:-[a-z]{2})?|fr(?:-[a-z]{2})?|de(?:-[a-z]{2})?|pt(?:-[a-z]{2})?|ru|uk|pl|it|tr|vi|id|ar|nl|sv|cs|hu|th|he|hi|ro|el|da|fi|no)/`)
	reEnLocaleSeg      = lazyRegexp(`(?i)^/en(?:-[a-z]{2})?/`)
	reVersionSeg       = lazyRegexp(`(?i)^/(?:dev|latest|stable|main|v?\d+(?:\.\d+){0,2})/`)
	reSyntheticSnippet = lazyRegexp(`(?i)^Listed in \S+ on \S+$`)
	reNonASCII         = lazyRegexp(`[^\x00-\x7f]`)
)

func isCompanionMarkdownURL(rawURL string) bool {
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	p := strings.ToLower(u.Path)
	return strings.HasSuffix(p, "/index.md") || (strings.HasSuffix(p, ".md") && !strings.HasSuffix(p, "/readme.md"))
}

// docTwinDedupeKey maps `/path/index.md` and `/path.md` companion Markdown URLs to the same dedupe key as `/path/`
// so search results do not list both the HTML page and its Markdown twin.
func docTwinDedupeKey(rawURL string) (string, bool) {
	key := DedupeKey(rawURL)
	if key == "" {
		return "", false
	}
	if !isCompanionMarkdownURL(rawURL) {
		return key, false
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.RawQuery != "" {
		return key, false
	}
	p := u.Path
	lp := strings.ToLower(p)
	switch {
	case strings.HasSuffix(lp, "/index.md"):
		u.Path = p[:len(p)-len("/index.md")]
		if u.Path == "" {
			u.Path = "/"
		}
	case strings.HasSuffix(lp, ".md"):
		u.Path = p[:len(p)-len(".md")]
	default:
		return key, false
	}
	if twin := DedupeKey(u.String()); twin != "" {
		return twin, true
	}
	return key, false
}

// Fuse merges source lists with reciprocal-rank fusion (each list's weight / (k + rank)), drops hits outside the
// filters (and non-article Wikipedia pages), merges snippets when engines agree, demotes foreign-locale mirrors of
// English pages for English queries, and returns the candidate pool best-first: non-filler hits when there are enough
// of them, at most max(MaxResults, RerankHead) long.
func Fuse(in FuseInput) []Entry {
	isImage := in.SearchType == "images"
	fused := map[string]*Entry{}
	var orderKeys []string
	for _, l := range in.Lists {
		// A source contributes once per result, at its best (first) rank.
		seenInList := map[string]bool{}
		for rank, it := range l.Items {
			if isImage && it.ImageURL == "" {
				continue
			}
			itemURL := it.URL
			host, err := hostOf(itemURL)
			if err != nil {
				continue
			}
			var wiki *extract.ParsedWikipediaArticle
			if !isImage {
				if extract.IsWikipediaHost(host) {
					if wiki = extract.ParseWikipediaArticleURL(itemURL); wiki == nil {
						if in.WikipediaResolver {
							continue
						}
					} else {
						itemURL, host = wiki.CanonicalURL, wiki.Host
					}
				} else if in.WikipediaResolver {
					continue
				}
			}
			if len(in.Filters.IncludeDomains) > 0 && !HostMatches(host, in.Filters.IncludeDomains) {
				if !isImage {
					continue
				}
				imgHost, imgErr := hostOf(it.ImageURL)
				if imgErr != nil || !HostMatches(imgHost, in.Filters.IncludeDomains) {
					continue
				}
			}
			if len(in.Filters.ExcludeDomains) > 0 {
				if HostMatches(host, in.Filters.ExcludeDomains) {
					continue
				}
				if isImage && it.ImageURL != "" {
					if imgHost, imgErr := hostOf(it.ImageURL); imgErr == nil && HostMatches(imgHost, in.Filters.ExcludeDomains) {
						continue
					}
				}
			}
			if !MatchesSitePrefixes(itemURL, in.Filters.SitePrefixes) {
				continue
			}
			weight := it.Weight
			if weight == 0 {
				weight = 1
			}
			var key string
			var isCompanionMD bool
			if isImage {
				key = DedupeKey(it.ImageURL)
			} else {
				key, isCompanionMD = docTwinDedupeKey(itemURL)
			}
			if key == "" || seenInList[key] {
				continue
			}
			seenInList[key] = true
			add := weight / (RRFK + float64(rank+1))
			part := Contribution{Provider: l.Provider, Rank: rank + 1, Weight: weight, Score: add}
			if e, ok := fused[key]; ok {
				e.RRFScore += add
				e.Breakdown = append(e.Breakdown, part)
				if !isCompanionMD && isCompanionMarkdownURL(e.URL) {
					e.URL = itemURL
					if it.FetchURL != "" && itemURL == it.URL {
						e.FetchURL = it.FetchURL
					}
				} else if e.FetchURL == "" && it.FetchURL != "" && itemURL == it.URL {
					e.FetchURL = it.FetchURL
				}
				if !slices.Contains(e.Providers, l.Provider) {
					e.Providers = append(e.Providers, l.Provider)
				}
				switch {
				case it.Snippet != "" && (e.Content == "" || (reSyntheticSnippet().MatchString(e.Content) && !reSyntheticSnippet().MatchString(it.Snippet))):
					e.Content = it.Snippet
				case it.Snippet != "" && !reSyntheticSnippet().MatchString(it.Snippet) && !reSyntheticSnippet().MatchString(e.Content):
					// Two engines returned this URL: keep both excerpts (deduplicated, capped).
					e.Content = MergeSnippets(e.Content, it.Snippet)
				}
				if !it.IsFiller {
					e.IsFiller = false
					if it.Title != "" {
						e.Title = it.Title
					}
				}
				if isImage {
					mergeImageMeta(e, it)
				}
				continue
			}
			e := &Entry{
				URL: itemURL, Title: it.Title, Content: it.Snippet, RRFScore: add,
				Providers: []string{l.Provider}, IsFiller: it.IsFiller, Breakdown: []Contribution{part},
				ImageURL: it.ImageURL, ThumbnailURL: it.ThumbnailURL,
				ImageWidth: it.ImageWidth, ImageHeight: it.ImageHeight,
				ImageFormat: it.ImageFormat, Source: it.Source,
			}
			if it.FetchURL != "" && itemURL == it.URL {
				e.FetchURL = it.FetchURL
			}
			if wiki != nil {
				if e.Title == "" {
					e.Title = wiki.CanonicalTitle + " — Wikipedia"
				}
				e.CanonicalTitle, e.Lang = wiki.CanonicalTitle, wiki.Lang
			}
			fused[key] = e
			orderKeys = append(orderKeys, key)
		}
	}
	entries := make([]*Entry, 0, len(orderKeys))
	for _, k := range orderKeys {
		entries = append(entries, fused[k])
	}

	if !isImage && preferEnglish(in.Query, in.Filters.SitePrefixes) && len(entries) > 1 {
		englishKeys := map[string]bool{}
		foreign := make([]bool, len(entries))
		keys := make([]string, len(entries))
		for i, e := range entries {
			isForeign, key := localeKey(e.URL)
			foreign[i], keys[i] = isForeign, key
			if !isForeign {
				englishKeys[key] = true
			} else {
				e.RRFScore *= 0.6
				for j := range e.Breakdown {
					e.Breakdown[j].Score *= 0.6
				}
			}
		}
		var primary, mirrors []*Entry
		for i, e := range entries {
			if foreign[i] && englishKeys[keys[i]] {
				e.IsFiller = true
				mirrors = append(mirrors, e)
			} else {
				primary = append(primary, e)
			}
		}
		entries = append(primary, mirrors...)
	}

	slices.SortStableFunc(entries, func(a, b *Entry) int {
		if a.RRFScore != b.RRFScore {
			if b.RRFScore > a.RRFScore {
				return 1
			}
			return -1
		}
		return strings.Compare(a.URL, b.URL)
	})
	pool := entries
	var nonFiller []*Entry
	for _, e := range entries {
		if !e.IsFiller {
			nonFiller = append(nonFiller, e)
		}
	}
	if len(nonFiller) >= in.MaxResults {
		pool = nonFiller
	}
	pool = pool[:min(len(pool), max(in.MaxResults, RerankHead))]
	out := make([]Entry, len(pool))
	for i, e := range pool {
		out[i] = *e
	}
	return out
}

func mergeImageMeta(e *Entry, it Item) {
	if e.ImageURL == "" && it.ImageURL != "" {
		e.ImageURL = it.ImageURL
	}
	if e.ThumbnailURL == "" && it.ThumbnailURL != "" {
		e.ThumbnailURL = it.ThumbnailURL
	}
	if it.ImageWidth > 0 && it.ImageHeight > 0 && it.ImageWidth*it.ImageHeight > e.ImageWidth*e.ImageHeight {
		e.ImageWidth = it.ImageWidth
		e.ImageHeight = it.ImageHeight
	} else {
		if e.ImageWidth == 0 && it.ImageWidth > 0 {
			e.ImageWidth = it.ImageWidth
		}
		if e.ImageHeight == 0 && it.ImageHeight > 0 {
			e.ImageHeight = it.ImageHeight
		}
	}
	if e.ImageFormat == "" && it.ImageFormat != "" {
		e.ImageFormat = it.ImageFormat
	}
	if e.Source == "" && it.Source != "" {
		e.Source = it.Source
	}
}

func preferEnglish(query string, prefixes []string) bool {
	if reNonASCII().MatchString(query) || reForeignLocaleSeg().MatchString(query) {
		return false
	}
	for _, p := range prefixes {
		if u, err := url.Parse(p); err == nil && reForeignLocaleSeg().MatchString(u.Path) {
			return false
		}
	}
	return true
}

func localeKey(raw string) (bool, string) {
	u, err := url.Parse(raw)
	if err != nil {
		return false, strings.ToLower(raw)
	}
	p := u.Path
	foreign := false
	if loc := reForeignLocaleSeg().FindStringIndex(p); loc != nil {
		foreign = true
		p = p[loc[1]-1:]
	} else if loc := reEnLocaleSeg().FindStringIndex(p); loc != nil {
		p = p[loc[1]-1:]
	}
	if loc := reVersionSeg().FindStringIndex(p); loc != nil {
		p = p[loc[1]-1:]
	}
	p = strings.TrimRight(p, "/")
	if p == "" {
		p = "/"
	}
	search := ""
	if u.RawQuery != "" {
		search = "?" + u.RawQuery
	}
	return foreign, strings.ToLower(u.Hostname()) + strings.ToLower(p) + search
}

// Result is one search result as returned to callers.
type Result struct {
	Title          string   `json:"title"`
	URL            string   `json:"url"`
	Content        string   `json:"content"`
	Score          float64  `json:"score"`
	Provider       string   `json:"provider"`
	Providers      []string `json:"providers,omitempty"`
	CanonicalTitle string   `json:"canonicalTitle,omitempty"`
	Lang           string   `json:"lang,omitempty"`
	// RRFScore is the fused score and ScoreBreakdown its per-source parts (they sum to it); Score is RRFScore
	// normalized (0.95 at the top) or, when reranked, the blended reranker score.
	RRFScore       float64        `json:"rrfScore,omitempty"`
	ScoreBreakdown []Contribution `json:"scoreBreakdown,omitempty"`
	// PromptInjection is set when the title, the snippet or the page carries instructions for the agent that reads it.
	PromptInjection *Injection `json:"promptInjection,omitempty"`
	ImageURL        string     `json:"imageUrl,omitempty"`
	ThumbnailURL    string     `json:"thumbnailUrl,omitempty"`
	ImageWidth      int        `json:"imageWidth,omitempty"`
	ImageHeight     int        `json:"imageHeight,omitempty"`
	ImageFormat     string     `json:"imageFormat,omitempty"`
	Source          string     `json:"source,omitempty"`
	PhotoSHA256     string     `json:"photoSha256,omitempty"`
	ArtifactID      string     `json:"artifactId,omitempty"`
	ArtifactURL     string     `json:"artifactUrl,omitempty"`
	ImageMimeType   string     `json:"imageMimeType,omitempty"`
	ImageBytes      int        `json:"imageBytes,omitempty"`
	PhotoCached     bool       `json:"photoCached,omitempty"`
	PhotoR2Updated  bool       `json:"photoR2Updated,omitempty"`
	PhotoSkipped    string     `json:"photoSkipped,omitempty"`
}

// Injection names the signs of prompt injection in a result.
type Injection struct {
	Detected bool     `json:"detected"`
	Triggers []string `json:"triggers"`
}

// MaxPerSite is the soft cap on results from one registrable domain (with diversity on): further results from that
// site move below results from other sites instead of being dropped.
const MaxPerSite = 2

// Finalize picks the top maxResults of the pool, in rerank order when one is given (indexes into the pool's first
// len(order) entries, with blended scores), and scores them: blended scores as-is, else RRF normalized so the top hit
// is 0.95. With diversity on, at most MaxPerSite results per registrable domain lead the list (the rest follow), so the
// top three span at least two sites whenever the pool has two.
func Finalize(pool []Entry, maxResults int, order []int, blended []float64, opts FinalizeOptions) []Result {
	diversity := opts.Diversity
	type scored struct {
		e       Entry
		blended float64
		has     bool
	}
	ranked := make([]scored, 0, len(pool))
	if len(order) > 0 && len(order) <= len(pool) && len(blended) >= len(order) {
		used := map[int]bool{}
		for _, idx := range order {
			if idx < 0 || idx >= len(order) || used[idx] {
				ranked = ranked[:0]
				break
			}
			used[idx] = true
			ranked = append(ranked, scored{pool[idx], blended[idx], true})
		}
		if len(ranked) == len(order) {
			for _, e := range pool[len(order):] {
				ranked = append(ranked, scored{e: e})
			}
		}
	}
	if len(ranked) == 0 {
		for _, e := range pool {
			ranked = append(ranked, scored{e: e})
		}
	}
	if diversity {
		ranked = diversify(ranked, func(s scored) string { return siteOf(s.e.URL) })
	}
	ranked = ranked[:max(0, min(len(ranked), maxResults))]
	maxRRF := 1.0
	if len(ranked) > 0 {
		maxRRF = ranked[0].e.RRFScore
	}
	out := make([]Result, 0, len(ranked))
	for _, s := range ranked {
		score := math.Min(1, s.e.RRFScore/math.Max(maxRRF, 1e-6)*0.95)
		if s.has {
			score = math.Min(1, s.blended)
		}
		u := s.e.URL
		if s.e.FetchURL != "" {
			u = s.e.FetchURL
		}
		provider := ""
		if len(s.e.Providers) > 0 {
			provider = s.e.Providers[0]
		}
		out = append(out, Result{
			Title: s.e.Title, URL: u, Content: s.e.Content, Score: math.Round(score*1e4) / 1e4,
			Provider: provider, Providers: s.e.Providers, CanonicalTitle: s.e.CanonicalTitle, Lang: s.e.Lang,
			RRFScore: s.e.RRFScore, ScoreBreakdown: s.e.Breakdown,
			ImageURL: s.e.ImageURL, ThumbnailURL: s.e.ThumbnailURL,
			ImageWidth: s.e.ImageWidth, ImageHeight: s.e.ImageHeight,
			ImageFormat: s.e.ImageFormat, Source: s.e.Source,
		})
	}
	return applyDetail(out, opts.Detail)
}

// Detail levels for search results.
const (
	// DetailCompact returns title, URL, a short snippet, score and primary provider only.
	DetailCompact = "compact"
	// DetailStandard (the default) adds the full snippet, providers, canonical title and language.
	DetailStandard = "standard"
	// DetailFull adds rrfScore and the per-source scoreBreakdown.
	DetailFull = "full"
)

// CompactSnippetChars bounds snippets in compact results.
const CompactSnippetChars = 300

// FinalizeOptions shape the final results.
type FinalizeOptions struct {
	Diversity bool   `json:"diversity"`
	Detail    string `json:"detail,omitempty"`
}

// NormalizeDetail maps a request's detail option to compact, standard (default) or full.
func NormalizeDetail(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case DetailCompact:
		return DetailCompact
	case DetailFull:
		return DetailFull
	}
	return DetailStandard
}

func applyDetail(rs []Result, detail string) []Result {
	switch NormalizeDetail(detail) {
	case DetailFull:
		return rs
	case DetailCompact:
		for i := range rs {
			rs[i] = Result{
				Title:          rs[i].Title,
				URL:            rs[i].URL,
				Content:        capRunes(rs[i].Content, CompactSnippetChars),
				Score:          rs[i].Score,
				Provider:       rs[i].Provider,
				ImageURL:       rs[i].ImageURL,
				ThumbnailURL:   rs[i].ThumbnailURL,
				ImageWidth:     rs[i].ImageWidth,
				ImageHeight:    rs[i].ImageHeight,
				ImageFormat:    rs[i].ImageFormat,
				Source:         rs[i].Source,
				PhotoSHA256:    rs[i].PhotoSHA256,
				ArtifactID:     rs[i].ArtifactID,
				ArtifactURL:    rs[i].ArtifactURL,
				ImageMimeType:  rs[i].ImageMimeType,
				ImageBytes:     rs[i].ImageBytes,
				PhotoCached:    rs[i].PhotoCached,
				PhotoR2Updated: rs[i].PhotoR2Updated,
			}
		}
		return rs
	}
	for i := range rs {
		rs[i].RRFScore, rs[i].ScoreBreakdown = 0, nil
	}
	return rs
}

// capRunes cuts text at a word boundary within n runes, adding an ellipsis.
func capRunes(text string, n int) string {
	r := []rune(text)
	if len(r) <= n {
		return text
	}
	cut := n - 1
	for i := n - 1; i > n*6/10; i-- {
		if r[i] == ' ' {
			cut = i
			break
		}
	}
	return strings.TrimRight(string(r[:cut]), " ") + "…"
}

func hostOf(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", err
	}
	if u.Hostname() == "" {
		return "", url.InvalidHostError("")
	}
	return u.Hostname(), nil
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func truncRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

// DedupeKey is the identity used to merge results from different sources: case-insensitive host without a trailing
// dot or a leading "www.", no default port, dot segments resolved, percent-encoding normalized, tracking parameters
// dropped and no trailing slash. It is never shown to callers; results keep the first source's URL.
func DedupeKey(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" {
		return ""
	}
	host := strings.TrimPrefix(strings.TrimRight(strings.ToLower(u.Hostname()), "."), "www.")
	if port := u.Port(); port != "" && port != "443" && port != "80" {
		host += ":" + port
	}
	p := u.Path
	if p == "" {
		p = "/"
	}
	p = cleanDotSegments(p)
	p = (&url.URL{Path: p}).EscapedPath()
	if len(p) > 1 {
		p = strings.TrimRight(p, "/")
	}
	var kept []string
	for _, pair := range strings.Split(u.RawQuery, "&") {
		if pair == "" {
			continue
		}
		k, v, _ := strings.Cut(pair, "=")
		dk, err1 := url.QueryUnescape(k)
		dv, err2 := url.QueryUnescape(v)
		if err1 != nil || err2 != nil {
			kept = append(kept, pair)
			continue
		}
		if lk := strings.ToLower(dk); trackingQueryParams[lk] || strings.HasPrefix(lk, "utm_") {
			continue
		}
		kept = append(kept, url.QueryEscape(dk)+"="+url.QueryEscape(dv))
	}
	key := host + p
	if len(kept) > 0 {
		key += "?" + strings.Join(kept, "&")
	}
	return key
}

// cleanDotSegments resolves "." and ".." path segments (RFC 3986 section 5.2.4), keeping a trailing slash.
func cleanDotSegments(p string) string {
	var out []string
	segs := strings.Split(p, "/")
	for i, s := range segs {
		switch s {
		case ".":
			if i == len(segs)-1 {
				out = append(out, "")
			}
		case "..":
			if len(out) > 1 {
				out = out[:len(out)-1]
			}
			if i == len(segs)-1 {
				out = append(out, "")
			}
		default:
			out = append(out, s)
		}
	}
	r := strings.Join(out, "/")
	if !strings.HasPrefix(r, "/") {
		r = "/" + r
	}
	return r
}

// siteOf is a URL's registrable domain (public suffix list), or its host when the list has no answer.
func siteOf(raw string) string {
	host, err := hostOf(raw)
	if err != nil {
		return raw
	}
	h := strings.TrimRight(strings.ToLower(host), ".")
	if d := extract.GetRegistrableDomain(h); d != "" {
		return d
	}
	return h
}

// diversify keeps the order but lets at most MaxPerSite items per site lead; items over the cap follow in order.
func diversify[T any](items []T, site func(T) string) []T {
	counts := map[string]int{}
	lead := make([]T, 0, len(items))
	var rest []T
	for _, it := range items {
		s := site(it)
		if counts[s] < MaxPerSite {
			counts[s]++
			lead = append(lead, it)
		} else {
			rest = append(rest, it)
		}
	}
	return append(lead, rest...)
}

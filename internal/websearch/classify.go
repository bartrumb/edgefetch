package websearch

import (
	"strconv"
	"strings"
	"unicode"
)

// Query classes. Routing and cache lifetimes follow the class; it is logged with every search.
const (
	ClassNews      = "news"
	ClassDocs      = "docs"
	ClassAcademic  = "academic"
	ClassReference = "reference"
	ClassGeneral   = "general"
)

// Cache lifetimes by class: news goes stale fast, reference answers barely change.
var classTTLMs = map[string]int64{
	ClassNews:      60 * 60 * 1000,
	ClassDocs:      24 * 60 * 60 * 1000,
	ClassAcademic:  24 * 60 * 60 * 1000,
	ClassGeneral:   24 * 60 * 60 * 1000,
	ClassReference: 7 * 24 * 60 * 60 * 1000,
}

// MaxCacheTTLMs bounds a per-request cacheTtl.
const MaxCacheTTLMs = int64(7 * 24 * 60 * 60 * 1000)

var (
	// Strong news words win over every other class; weak ones only when nothing more specific matches.
	reStrongNews = lazyRegexp(`(?i)\b(?:news|today|tonight|yesterday|this (?:week|month|morning)|breaking|just announced|live (?:score|results?)|stock price|price today|election results?|right now)\b`)
	reNews       = lazyRegexp(`(?i)\b(?:latest|announces?|announced|released? (?:today|this)|current(?:ly)?|recent(?:ly)?|20[2-9]\d)\b`)
	reDocs       = lazyRegexp(`(?i)(?:\b(?:api|sdk|docs?|documentation|reference manual|install(?:ation)?|configure|config|error|exception|stack ?trace|function|method|class|module|package|library|cli|command|flag|syntax|example code|tutorial|github|npm|pypi|crate|golang|python|javascript|typescript|rust|java|kotlin|swift|c\+\+|sql|regex|http \d{3})\b|[a-z][a-z0-9]*[A-Z][A-Za-z0-9]*\(|::|\(\)|` + "`" + `|\.(?:js|ts|py|go|rs|java|json|yaml|toml)\b)`)
	reAcademic   = lazyRegexp(`(?i)\b(?:paper|papers|arxiv|doi|journal|study|studies|peer[- ]reviewed|meta-analysis|systematic review|preprint|citation|et al\.?|thesis|dissertation|conference proceedings|pubmed)\b`)
	reReference  = lazyRegexp(`(?i)^(?:what (?:is|are|was|were)|who (?:is|was|were)|define|definition of|meaning of|history of|when was .* (?:born|founded|built)|where is|how (?:many|tall|old|far|big)\b)`)
)

// Classify sorts a query into news, docs, academic, reference or general. A time range or news topic always means news.
func Classify(query, timeRange, topic string) string {
	q := strings.TrimSpace(query)
	switch {
	case NormalizeTimeRange(timeRange) != "" || strings.EqualFold(strings.TrimSpace(topic), "news") || reStrongNews().MatchString(q):
		return ClassNews
	case reAcademic().MatchString(q):
		return ClassAcademic
	case reDocs().MatchString(q):
		return ClassDocs
	case reNews().MatchString(q):
		return ClassNews
	case reReference().MatchString(q):
		return ClassReference
	}
	return ClassGeneral
}

// ClassTTLMs is the cache lifetime for a class.
func ClassTTLMs(class string) int64 {
	if v, ok := classTTLMs[class]; ok {
		return v
	}
	return classTTLMs[ClassGeneral]
}

// freshnessRank orders providers for time-sensitive queries: high first, low last.
func freshnessRank(id string) int {
	if s, ok := Lookup(id); ok {
		switch s.Capabilities.Freshness {
		case "high":
			return 0
		case "normal":
			return 1
		}
	}
	return 2
}

var reTrailingQueryPunct = lazyRegexp(`[\s?!.,;:]+$`)

// NormalizeQuery is the cache identity of a query: compatibility forms folded (the NFKC cases that matter for search
// text: full-width ASCII, compatibility spaces, common ligatures; Go's standard library has no full NFKC), case
// folded, whitespace collapsed and trailing punctuation dropped.
func NormalizeQuery(q string) string {
	var b strings.Builder
	b.Grow(len(q))
	for _, r := range q {
		switch {
		case r >= 0xFF01 && r <= 0xFF5E: // full-width ASCII
			r -= 0xFEE0
		case r == 0x3000 || r == 0x00A0 || r == 0x2007 || r == 0x202F || (r >= 0x2000 && r <= 0x200A):
			r = ' '
		case r == 0xFB00:
			b.WriteString("ff")
			continue
		case r == 0xFB01:
			b.WriteString("fi")
			continue
		case r == 0xFB02:
			b.WriteString("fl")
			continue
		case r == 0x200B || r == 0x200C || r == 0x200D || r == 0xFEFF:
			continue
		}
		b.WriteRune(unicode.ToLower(r))
	}
	s := strings.Join(strings.Fields(b.String()), " ")
	return reTrailingQueryPunct().ReplaceAllString(s, "")
}

// CacheMaterial is the per-provider cache identity: provider, normalized query and the inputs that change its answer.
// Hubs hash it (the Worker with SHA-256) and store each provider's list on its own.
func CacheMaterial(provider string, in Input) string {
	parts := []string{"v4", provider, NormalizeQuery(in.Query), NormalizeTimeRange(in.TimeRange),
		strings.Join(in.IncludeDomains, ","), strings.Join(in.ExcludeDomains, ","),
		strings.ToLower(in.Country), strings.ToLower(in.Language), in.Category}
	if in.Count > 0 {
		parts = append(parts, "n="+strconv.Itoa(in.Count))
	}
	if engine := strings.ToLower(strings.TrimSpace(in.Vars["engine"])); engine != "" {
		parts = append(parts, "engine="+engine)
	}
	return strings.Join(parts, "\x1f")
}

package jobs

import (
	"net/url"
	"strings"
	"unicode/utf8"
)

// FallbackSearchMaxLeads caps how many web-search hits a jobs call returns as unverified leads.
const FallbackSearchMaxLeads = 10

// FallbackSearchWarningBackendUnavailable is the warning code when an opted-in fallback search had no working search
// backend. It is a warning, never a failure: the jobs response itself is still returned.
const FallbackSearchWarningBackendUnavailable = SearchBackendUnavailableError

// FallbackSearchPlanInput is what a jobs call knows when it decides whether to run the opt-in fallback search.
type FallbackSearchPlanInput struct {
	// Enabled is the caller's `fallbackSearch: true` request flag. It defaults to false: the fallback spends
	// search-provider budget, so it never runs unless asked for.
	Enabled  bool         `json:"enabled"`
	Coverage JobsCoverage `json:"coverage"`
	Company  string       `json:"company"`
	Query    string       `json:"query"`
	// Domains are the caller's `domains`; the first one names the company when `company` is empty.
	Domains []string `json:"domains,omitempty"`
}

// FallbackSearchPlan says whether to run the fallback web search and with which query.
type FallbackSearchPlan struct {
	Run   bool   `json:"run"`
	Query string `json:"query,omitempty"`
	Limit int    `json:"limit,omitempty"`
}

// PlanFallbackSearch runs the fallback only when the caller opted in AND coverage is `none` (no posting was
// evaluated, so the zero count says nothing about open roles). The query is `<company> <query> careers`.
func PlanFallbackSearch(in FallbackSearchPlanInput) FallbackSearchPlan {
	if !in.Enabled || in.Coverage != CoverageNone {
		return FallbackSearchPlan{}
	}
	company := collapseFallbackSpaces(in.Company)
	if company == "" {
		for _, d := range in.Domains {
			if h := fallbackDomainHost(d); h != "" {
				company = h
				break
			}
		}
	}
	query := collapseFallbackSpaces(in.Query)
	if company == "" && query == "" {
		return FallbackSearchPlan{}
	}
	parts := make([]string, 0, 3)
	if company != "" {
		parts = append(parts, company)
	}
	if query != "" {
		parts = append(parts, query)
	}
	parts = append(parts, "careers")
	q := strings.Join(parts, " ")
	if utf8.RuneCountInString(q) > 256 {
		q = string([]rune(q)[:256])
	}
	return FallbackSearchPlan{Run: true, Query: q, Limit: FallbackSearchMaxLeads}
}

// FallbackSearchHit is one raw web-search result handed to BuildUnverifiedLeads.
type FallbackSearchHit struct {
	Title       string `json:"title"`
	URL         string `json:"url"`
	Description string `json:"description,omitempty"`
	Snippet     string `json:"snippet,omitempty"`
}

// UnverifiedLead is a web-search hit returned beside, never inside, the verified `jobs` list. No posting was read
// from it, so it carries no title/location/pay claims beyond the search result's own text.
type UnverifiedLead struct {
	Title    string `json:"title"`
	URL      string `json:"url"`
	Snippet  string `json:"snippet,omitempty"`
	Source   string `json:"source"`
	Verified bool   `json:"verified"`
}

// BuildUnverifiedLeads keeps HTTPS hits with a host, de-duplicates them by URL, trims their text and flags each
// lead `verified: false`. It returns an empty (non-nil) slice when nothing usable came back.
func BuildUnverifiedLeads(hits []FallbackSearchHit, limit int) []UnverifiedLead {
	if limit <= 0 || limit > FallbackSearchMaxLeads {
		limit = FallbackSearchMaxLeads
	}
	out := make([]UnverifiedLead, 0, limit)
	seen := map[string]bool{}
	for _, h := range hits {
		if len(out) >= limit {
			break
		}
		raw := strings.TrimSpace(h.URL)
		u, err := url.Parse(raw)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
			continue
		}
		u.Fragment = ""
		key := strings.ToLower(u.String())
		if seen[key] {
			continue
		}
		seen[key] = true
		snippet := h.Snippet
		if strings.TrimSpace(snippet) == "" {
			snippet = h.Description
		}
		title := truncateFallbackText(h.Title, 200)
		if title == "" {
			title = u.Host
		}
		out = append(out, UnverifiedLead{
			Title:    title,
			URL:      u.String(),
			Snippet:  truncateFallbackText(snippet, 300),
			Source:   "web_search",
			Verified: false,
		})
	}
	return out
}

func collapseFallbackSpaces(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func truncateFallbackText(s string, maxRunes int) string {
	s = collapseFallbackSpaces(s)
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	return strings.TrimSpace(string([]rune(s)[:maxRunes])) + "…"
}

func fallbackDomainHost(d string) string {
	d = strings.TrimSpace(d)
	if d == "" {
		return ""
	}
	if !strings.Contains(d, "://") {
		d = "https://" + d
	}
	u, err := url.Parse(d)
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
}

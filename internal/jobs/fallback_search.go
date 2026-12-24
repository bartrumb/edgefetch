package jobs

import (
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/bartrumb/edgefetch/v2/internal/publichost"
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
// evaluated, so the zero count says nothing about open roles). The query is `"<company>" <query> careers`.
func PlanFallbackSearch(in FallbackSearchPlanInput) FallbackSearchPlan {
	if !in.Enabled || in.Coverage != CoverageNone {
		return FallbackSearchPlan{}
	}
	company := collapseFallbackSpaces(strings.ReplaceAll(in.Company, `"`, ""))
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
		parts = append(parts, `"`+company+`"`)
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

// FallbackLeadsReport holds the cleaned unverified leads and counts of any discarded web-search hits.
type FallbackLeadsReport struct {
	Leads          []UnverifiedLead `json:"leads"`
	Dropped        int              `json:"dropped"`
	DroppedReasons map[string]int   `json:"droppedReasons,omitempty"`
}

// BuildUnverifiedLeadsForCompany keeps HTTPS hits with a host (unwrapping/dropping search-engine redirect wrappers),
// filters hits for company relevance when company or domains are given, de-duplicates them by URL, trims their text,
// and flags each lead `verified: false`.
func BuildUnverifiedLeadsForCompany(hits []FallbackSearchHit, limit int, company string, domains []string) []UnverifiedLead {
	return BuildUnverifiedLeadsReport(hits, limit, company, domains).Leads
}

// BuildUnverifiedLeadsReport runs the same filtering as BuildUnverifiedLeadsForCompany and also counts why hits were dropped.
func BuildUnverifiedLeadsReport(hits []FallbackSearchHit, limit int, company string, domains []string) FallbackLeadsReport {
	if limit <= 0 || limit > FallbackSearchMaxLeads {
		limit = FallbackSearchMaxLeads
	}
	companyKey := NormalizeCompanyKey(company)
	compactKey := strings.ReplaceAll(companyKey, " ", "")
	cleanDomains := make([]string, 0, len(domains))
	for _, d := range domains {
		if h := fallbackDomainHost(d); h != "" {
			cleanDomains = append(cleanDomains, h)
		}
	}
	if compactKey == "" && len(cleanDomains) > 0 {
		stem := fallbackHostStem(cleanDomains[0])
		if len(stem) >= 3 {
			companyKey, compactKey = stem, stem
		}
	}

	out := make([]UnverifiedLead, 0, limit)
	seen := map[string]bool{}
	dropped := 0
	reasons := map[string]int{}
	drop := func(reason string) {
		dropped++
		reasons[reason]++
	}
	for _, h := range hits {
		if len(out) >= limit {
			break
		}
		raw := strings.TrimSpace(h.URL)
		u, err := url.Parse(raw)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
			drop("non_https_or_invalid")
			continue
		}
		isRedir, isSERP := isSearchRedirectOrSERPURL(u)
		u, ok := unwrapSearchRedirectURL(u)
		if !ok || u == nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
			if isRedir || isSERP {
				drop("redirect_url")
			} else {
				drop("non_https_or_invalid")
			}
			continue
		}
		if reason, _ := publichost.CheckURL(u, ""); reason != "" {
			drop("non_public_host")
			continue
		}
		u.Fragment = ""
		snippet := h.Snippet
		if strings.TrimSpace(snippet) == "" {
			snippet = h.Description
		}
		title := truncateFallbackText(h.Title, 200)
		if title == "" {
			title = u.Host
		}
		cleanSnippet := truncateFallbackText(snippet, 300)
		if (compactKey != "" || len(cleanDomains) > 0) && !leadMatchesCompany(u, title, cleanSnippet, companyKey, compactKey, cleanDomains) {
			drop("company_token_missing")
			continue
		}
		key := strings.ToLower(u.String())
		if seen[key] {
			drop("duplicate")
			continue
		}
		seen[key] = true
		out = append(out, UnverifiedLead{
			Title:    title,
			URL:      u.String(),
			Snippet:  cleanSnippet,
			Source:   "web_search",
			Verified: false,
		})
	}
	if len(reasons) == 0 {
		reasons = nil
	}
	return FallbackLeadsReport{Leads: out, Dropped: dropped, DroppedReasons: reasons}
}

// CleanUnverifiedLeadMaps re-filters raw unverifiedLeads maps (for example from a relayed node reply)
// using the same redirect-wrapper stripping and company-relevance checks as BuildUnverifiedLeadsForCompany.
func CleanUnverifiedLeadMaps(rawLeads []map[string]any, company string, domains []string) []UnverifiedLead {
	return CleanUnverifiedLeadMapsReport(rawLeads, company, domains).Leads
}

// CleanUnverifiedLeadMapsReport re-filters raw unverifiedLeads maps and reports how many were dropped and why.
func CleanUnverifiedLeadMapsReport(rawLeads []map[string]any, company string, domains []string) FallbackLeadsReport {
	hits := make([]FallbackSearchHit, 0, len(rawLeads))
	for _, m := range rawLeads {
		title, _ := m["title"].(string)
		rawURL, _ := m["url"].(string)
		snippet, _ := m["snippet"].(string)
		desc, _ := m["description"].(string)
		hits = append(hits, FallbackSearchHit{Title: title, URL: rawURL, Snippet: snippet, Description: desc})
	}
	return BuildUnverifiedLeadsReport(hits, FallbackSearchMaxLeads, company, domains)
}

var genericCareerDirectoryStems = map[string]bool{
	"indeed": true, "glassdoor": true, "ziprecruiter": true, "monster": true, "simplyhired": true,
	"careerbuilder": true, "onetonline": true, "mynextmove": true, "bls": true, "nspe": true,
	"talent": true, "jooble": true, "lensa": true, "snagajob": true, "dice": true, "linkedin": true,
}

func isSearchEngineHost(host string) bool {
	h := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(host)), "www.")
	if h == "" {
		return false
	}
	if h == "bing.com" || h == "duckduckgo.com" || h == "baidu.com" ||
		h == "search.yahoo.com" || strings.HasSuffix(h, ".search.yahoo.com") {
		return true
	}
	// Match registrable google.* / yandex.* roots (google.com, google.co.uk, yandex.ru, etc.)
	// without matching unrelated subdomains like careers.google.com or google.wd1.myworkdayjobs.com.
	labels := strings.Split(h, ".")
	if len(labels) == 2 && (labels[0] == "google" || labels[0] == "yandex") && len(labels[1]) >= 2 {
		return true
	}
	if len(labels) == 3 && (labels[0] == "google" || labels[0] == "yandex") &&
		(labels[1] == "co" || labels[1] == "com") && len(labels[2]) == 2 {
		return true
	}
	return false
}

func isSearchRedirectOrSERPURL(u *url.URL) (isRedirect bool, isSERP bool) {
	if !isSearchEngineHost(u.Hostname()) {
		return false, false
	}
	pathLower := strings.ToLower(u.Path)
	if strings.HasPrefix(pathLower, "/goto") || strings.HasPrefix(pathLower, "/url") ||
		strings.HasPrefix(pathLower, "/aclk") || strings.HasPrefix(pathLower, "/l/") ||
		strings.HasPrefix(pathLower, "/ck/a") || strings.HasPrefix(pathLower, "/aclick") ||
		strings.HasPrefix(pathLower, "/link") || strings.HasPrefix(pathLower, "/clck/") ||
		(strings.Contains(strings.ToLower(u.Hostname()), "yahoo.") && strings.Contains(u.Path, "/RU=")) {
		return true, false
	}
	if strings.HasPrefix(pathLower, "/search") || strings.HasPrefix(pathLower, "/web") ||
		((pathLower == "" || pathLower == "/") && u.RawQuery != "") {
		return false, true
	}
	return false, false
}

// unwrapSearchRedirectURL resolves search-engine redirect wrappers (google.com/goto?url=..., google.com/url?q=...,
// duckduckgo.com/l/?uddg=..., bing.com/ck/a?u=..., search.yahoo.com/RU=...) to their real public https:// destination,
// drops opaque redirects and SERP pages, and preserves legitimate employer career pages hosted on search-engine domains
// (such as google.com/about/careers/... or duckduckgo.com/hiring).
func unwrapSearchRedirectURL(u *url.URL) (*url.URL, bool) {
	isRedirect, isSERP := isSearchRedirectOrSERPURL(u)
	if isSERP {
		return nil, false
	}
	if !isRedirect {
		return u, true
	}
	var candidate string
	q := u.Query()
	for _, param := range []string{"url", "q", "uddg", "u"} {
		if val := strings.TrimSpace(q.Get(param)); strings.HasPrefix(strings.ToLower(val), "https://") {
			candidate = val
			break
		}
	}
	if candidate == "" && strings.Contains(strings.ToLower(u.Hostname()), "yahoo.") {
		if idx := strings.Index(u.Path, "/RU="); idx >= 0 {
			rest := u.Path[idx+4:]
			if end := strings.IndexByte(rest, '/'); end >= 0 {
				rest = rest[:end]
			}
			if decoded, err := url.QueryUnescape(rest); err == nil && strings.HasPrefix(strings.ToLower(decoded), "https://") {
				candidate = decoded
			}
		}
	}
	if candidate == "" {
		return nil, false
	}
	target, err := url.Parse(candidate)
	if err != nil || target.Scheme != "https" || target.Host == "" || target.User != nil {
		return nil, false
	}
	if redir, serp := isSearchRedirectOrSERPURL(target); redir || serp {
		return nil, false
	}
	return target, true
}

func fallbackHostStem(host string) string {
	h := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(host)), "www.")
	parts := strings.Split(h, ".")
	if len(parts) < 2 {
		return h
	}
	// Handle common two-part ccTLDs like co.uk, com.au, co.jp.
	if len(parts) >= 3 && len(parts[len(parts)-1]) == 2 && (parts[len(parts)-2] == "co" || parts[len(parts)-2] == "com" || parts[len(parts)-2] == "org") {
		return parts[len(parts)-3]
	}
	return parts[len(parts)-2]
}

func leadMatchesCompany(u *url.URL, title, snippet, companyKey, compactKey string, domains []string) bool {
	host := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
	for _, d := range domains {
		if host == d || strings.HasSuffix(host, "."+d) {
			return true
		}
	}
	urlLower := strings.ToLower(u.String())
	if compactKey != "" && strings.Contains(urlLower, compactKey) {
		return true
	}
	normText := NormalizeCompanyKey(title + " " + snippet)
	compactText := strings.ReplaceAll(normText, " ", "")
	if companyKey != "" && (strings.Contains(normText, companyKey) || (len(compactKey) >= 4 && strings.Contains(compactText, compactKey))) {
		return true
	}
	stem := fallbackHostStem(host)
	if len(stem) >= 4 && !genericCareerDirectoryStems[stem] && len(compactKey) >= 4 {
		if strings.Contains(stem, compactKey) {
			return true
		}
	}
	return false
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

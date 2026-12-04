package jobs

import "strings"

// Board sources reported as the top-level `boardSource` of a scoped jobs search.
const (
	// BoardSourceDiscovered means the board was linked from the company's own careers page (or a verified first-party page).
	BoardSourceDiscovered = "discovered"
	// BoardSourceGuess means the board came only from slug guesses against ATS hosts or from web search hits.
	BoardSourceGuess = "guess"
)

// CompanyCareersDomains returns the first-party domain(s) whose careers pages a `company:` search probes, so that
// `company: "Examplecorp"` resolves through the same careers-page discovery as `domains: ["examplecorp.com"]`.
//
// A company given as a domain or URL resolves to its registrable host. A plain name resolves to `<slug>.com` when its
// collapsed slug is a valid ATS-style slug. Known multi-tenant ATS hosts are never treated as the company's site.
func CompanyCareersDomains(company string) []string {
	bounded := strings.TrimSpace(sliceUTF16Max(company, 256))
	if bounded == "" {
		return []string{}
	}
	low := strings.ToLower(bounded)
	host := ""
	if strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://") {
		if u, ok := parseStrictURL(bounded); ok {
			host = strings.TrimRight(strings.ToLower(u.Hostname()), ".")
		}
	} else if reDomainLikeInput.MatchString(bounded) && !reDottedAbbrevTail.MatchString(bounded) {
		host = strings.TrimRight(low, ".")
	}
	if host != "" {
		if IsKnownMultiTenantATSHost(host) || isAggregatorDomain(host) {
			return []string{}
		}
		if info := ExtractRegistrableBrandInfo(host); info != nil && info.SLD != "" && info.TLD != "" {
			return []string{info.SLD + "." + info.TLD}
		}
		return []string{}
	}
	toks := ExpandCompanyFilterTokens(bounded)
	if len(toks) == 0 || !IsValidATSSlug(toks[0]) {
		return []string{}
	}
	return []string{toks[0] + ".com"}
}

// ClassifyBoardSource reports where a scoped search's boards came from: `discovered` when at least one usable board
// was linked from a first-party page, `guess` when usable boards came only from slug probes / search hits or when
// guessedHit is set, and "" when no board was used.
func ClassifyBoardSource(boards []DiscoveredATSBoard, guessedHit bool) string {
	sawGuess := guessedHit
	for _, b := range boards {
		if b.BoardURL == "" || b.BoardStatus == BoardStatusNotFound || b.BoardStatus == BoardStatusBudgetExhausted {
			continue
		}
		from := b.DiscoveredFrom
		if from == "" || from == "none" || strings.HasPrefix(from, "slug-probe:") || strings.HasPrefix(from, "search:") {
			sawGuess = true
			continue
		}
		return BoardSourceDiscovered
	}
	if sawGuess {
		return BoardSourceGuess
	}
	return ""
}

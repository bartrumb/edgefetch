package classify

import (
	"net/url"
	"strings"
)

// DetectOnlyResult describes a pre-fetch official-API / user-authorized MCP guidance match.
type DetectOnlyResult struct {
	Matched             bool   `json:"matched"`
	ID                  string `json:"id,omitempty"`
	Status              string `json:"status,omitempty"`
	Reason              string `json:"reason,omitempty"`
	Guidance            string `json:"guidance,omitempty"`
	OfficialAPI         string `json:"officialApi,omitempty"`
	RecommendedMCP      string `json:"recommendedMcp,omitempty"`
	HandoffAdapter      string `json:"handoffAdapter,omitempty"`
	AllowJSONLDFallback bool   `json:"allowJsonLdFallback,omitempty"`
}

var (
	reDetectAmazon         = newLazyRegexp(`(?i)(?:^|\.)(?:amazon\.(?:com|co\.uk|ca|de|fr|es|it|co\.jp|com\.au|in|com\.mx|com\.br|nl|se|pl|sg|ae|sa|com\.tr)|amzn\.to|a\.co)$`)
	reDetectLinkedIn       = newLazyRegexp(`(?i)(?:^|\.)(?:linkedin\.com|lnkd\.in)$`)
	reDetectIndeed         = newLazyRegexp(`(?i)(?:^|\.)indeed\.com$`)
	reDetectGlassdoor      = newLazyRegexp(`(?i)(?:^|\.)glassdoor\.(?:com|co\.uk|ca|de|fr|in|com\.au)$`)
	reDetectZillow         = newLazyRegexp(`(?i)(?:^|\.)(?:zillow\.com|zillowgroup\.com)$`)
	reDetectFacebook       = newLazyRegexp(`(?i)(?:^|\.)(?:facebook\.com|fb\.com|fb\.watch|messenger\.com)$`)
	reDetectInstagram      = newLazyRegexp(`(?i)(?:^|\.)instagram\.com$`)
	reDetectXTwitter       = newLazyRegexp(`(?i)(?:^|\.)(?:x\.com|twitter\.com|t\.co)$`)
	reDetectTikTok         = newLazyRegexp(`(?i)(?:^|\.)tiktok\.com$`)
	reDetectYelp           = newLazyRegexp(`(?i)(?:^|\.)yelp\.(?:com|co\.uk|ca)$`)
	reDetectPacer          = newLazyRegexp(`(?i)(?:^|\.)(?:pcl\.uscourts\.gov|pacer\.uscourts\.gov)$|^ecf\.[^.]+\.uscourts\.gov$`)
	reDetectStateCourtHost = newLazyRegexp(`(?i)(?:^|\.)(?:research\.txcourts\.gov|tylerhost\.net|tylertech\.cloud|odysseyportal\.(?:[^.]+\.)+[^.]+|publicaccess\.courts\.(?:[^.]+\.)+[^.]+)$`)
	reDetectStateCourtPath = newLazyRegexp(`(?i)/(?:odyssey|portal|researchtx)(?:/|$)`)
	reDetectFinra          = newLazyRegexp(`(?i)(?:^|\.)brokercheck\.finra\.org$`)
	reDetectTargetHost     = newLazyRegexp(`(?i)(?:^|\.)target\.com$`)
	reDetectTargetRedsky   = newLazyRegexp(`(?i)/redsky(?:_aggregations)?(?:/|$)`)
	reDetectCostcoSams     = newLazyRegexp(`(?i)(?:^|\.)(?:costco\.com|costco\.ca|samsclub\.com)$`)
	reDetectDining         = newLazyRegexp(`(?i)(?:^|\.)(?:opentable\.com|resy\.com|toasttab\.com)$`)
	reDetectSportsAPIHost  = newLazyRegexp(`(?i)^(?:site\.api\.espn\.com|sports\.core\.api\.espn\.com|site\.web\.api\.espn\.com|data\.ncaa\.com|sdataprod\.ncaa\.com)$`)
	reDetectSportsHTMLHost = newLazyRegexp(`(?i)(?:^|\.)(?:espn\.com|ncaa\.com)$`)
	reDetectSportsJSONPath = newLazyRegexp(`(?i)/(?:apis/site|v2/sports|cas/ncaa)(?:/|$)`)
	reDetectWalmartHost    = newLazyRegexp(`(?i)(?:^|\.)walmart\.com$`)
	reDetectWalmartIPRoute = newLazyRegexp(`(?i)^/ip/(?:[0-9]{4,16}/?|[^/]{1,200}/[0-9]{4,16}(?:/.*)?)$`)
)

func normalizeDetectOnlyHostAndPath(rawURL string) (host, path string) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return "", ""
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", ""
	}
	host = strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	path = strings.ToLower(u.EscapedPath())
	return host, path
}

func makeDetectOnlyMatch(id, reason, guidance, officialAPI, recommendedMCP, handoffAdapter string, allowJSONLDFallback bool) DetectOnlyResult {
	return DetectOnlyResult{
		Matched:             true,
		ID:                  id,
		Status:              "detect_only",
		Reason:              reason,
		Guidance:            guidance,
		OfficialAPI:         officialAPI,
		RecommendedMCP:      recommendedMCP,
		HandoffAdapter:      handoffAdapter,
		AllowJSONLDFallback: allowJSONLDFallback,
	}
}

// ClassifyDetectOnly checks whether a URL or adapter ID is classified as `detect_only`
// (forbidden/hostile site or official-API/user-authorized-MCP-only stub).
func ClassifyDetectOnly(rawURL, adapterID string) DetectOnlyResult {
	host, path := normalizeDetectOnlyHostAndPath(rawURL)
	normID := strings.ToLower(strings.TrimSpace(adapterID))

	// Check explicit unofficial JSON bans first for #136 Target and #195 NCAA/ESPN.
	if host == "redsky.target.com" || (reDetectTargetHost.MatchString(host) && reDetectTargetRedsky.MatchString(path)) {
		return makeDetectOnlyMatch(
			"target",
			"Target unofficial Redsky JSON endpoints are disallowed.",
			"Target unofficial Redsky JSON endpoints are disallowed; use the official API or user-authorized MCP.",
			"Target Partner / Affiliate Product API",
			"target",
			"",
			false,
		)
	}
	if reDetectSportsAPIHost.MatchString(host) || (reDetectSportsHTMLHost.MatchString(host) && reDetectSportsJSONPath.MatchString(path)) {
		return makeDetectOnlyMatch(
			"ncaa-espn",
			"Unofficial ESPN/NCAA JSON endpoints are disallowed.",
			"Unofficial ESPN/NCAA JSON endpoints are disallowed; use the official API or user-authorized MCP.",
			"ESPN / NCAA Official Licensed Sports Data API",
			"sports-official",
			"",
			false,
		)
	}

	// Host-based matches for all 10 top-level forbidden hosts + 7 numbered stubs.
	switch {
	case reDetectAmazon.MatchString(host) || normID == "amazon":
		return makeDetectOnlyMatch(
			"amazon",
			"Amazon disallows automated scraping.",
			"Amazon disallows automated scraping; use the official API or user-authorized MCP.",
			"Amazon Product Advertising API (PA-API 5.0) / Selling Partner API",
			"amazon-sp-api",
			"",
			false,
		)
	case reDetectLinkedIn.MatchString(host) || normID == "linkedin":
		return makeDetectOnlyMatch(
			"linkedin",
			"LinkedIn disallows automated scraping.",
			"LinkedIn disallows automated scraping; use the official API or user-authorized MCP.",
			"LinkedIn Official API",
			"linkedin",
			"",
			false,
		)
	case reDetectIndeed.MatchString(host) || normID == "indeed":
		return makeDetectOnlyMatch(
			"indeed",
			"Indeed disallows automated scraping.",
			"Indeed disallows automated scraping; use the official API or user-authorized MCP.",
			"Indeed Employer / Job Sync Official API",
			"indeed",
			"",
			false,
		)
	case reDetectGlassdoor.MatchString(host) || normID == "glassdoor":
		return makeDetectOnlyMatch(
			"glassdoor",
			"Glassdoor disallows automated scraping.",
			"Glassdoor disallows automated scraping; use the official API or user-authorized MCP.",
			"Glassdoor Partner API",
			"glassdoor",
			"",
			false,
		)
	case reDetectZillow.MatchString(host) || normID == "zillow":
		return makeDetectOnlyMatch(
			"zillow",
			"Zillow disallows automated scraping.",
			"Zillow disallows automated scraping; use the official API or user-authorized MCP.",
			"Zillow Bridge Interactive / MLS Official API",
			"zillow",
			"",
			false,
		)
	case reDetectFacebook.MatchString(host) || normID == "facebook":
		return makeDetectOnlyMatch(
			"facebook",
			"Facebook disallows automated scraping.",
			"Facebook disallows automated scraping; use the official API or user-authorized MCP.",
			"Meta Graph API",
			"meta-graph",
			"",
			false,
		)
	case reDetectInstagram.MatchString(host) || normID == "instagram":
		return makeDetectOnlyMatch(
			"instagram",
			"Instagram disallows automated scraping.",
			"Instagram disallows automated scraping; use the official API or user-authorized MCP.",
			"Instagram Graph API",
			"instagram",
			"",
			false,
		)
	case reDetectXTwitter.MatchString(host) || normID == "x" || normID == "twitter" || normID == "x-twitter":
		return makeDetectOnlyMatch(
			"x-twitter",
			"X/Twitter disallows automated scraping.",
			"X/Twitter disallows automated scraping; use the official API or user-authorized MCP.",
			"X (Twitter) Official v2 API",
			"x-twitter",
			"",
			false,
		)
	case reDetectTikTok.MatchString(host) || normID == "tiktok":
		return makeDetectOnlyMatch(
			"tiktok",
			"TikTok disallows automated scraping.",
			"TikTok disallows automated scraping; use the official API or user-authorized MCP.",
			"TikTok Research / Display Official API",
			"tiktok",
			"",
			false,
		)
	case (host != "api.yelp.com" && reDetectYelp.MatchString(host)) || normID == "yelp" || normID == "yelp-html":
		return makeDetectOnlyMatch(
			"yelp-html",
			"Yelp HTML pages disallow automated scraping.",
			"Yelp HTML pages disallow automated scraping; use the official API or user-authorized MCP (Yelp Fusion API via yelp-fusion).",
			"Yelp Fusion Official API (api.yelp.com)",
			"yelp-fusion",
			"",
			false,
		)
	case reDetectPacer.MatchString(host) || normID == "pacer-case-locator":
		return makeDetectOnlyMatch(
			"pacer-case-locator",
			"PACER requires authenticated billing access; hand off to CourtListener RECAP.",
			"PACER requires authenticated billing access; use the official API or user-authorized MCP, or hand off to courtlistener.",
			"PACER Case Locator / CourtListener RECAP API",
			"courtlistener",
			"courtlistener",
			false,
		)
	case reDetectStateCourtHost.MatchString(host) ||
		(strings.Contains(host, "courts.") && reDetectStateCourtPath.MatchString(path)) ||
		normID == "state-court-portals":
		return makeDetectOnlyMatch(
			"state-court-portals",
			"State court Odyssey / re:SearchTX portals disallow automated scraping.",
			"State court portals disallow automated scraping; use the official API or user-authorized MCP.",
			"State Court Official Bulk / Tyler Odyssey Portal API",
			"state-court-portals",
			"",
			false,
		)
	case reDetectFinra.MatchString(host) || normID == "finra-brokercheck":
		return makeDetectOnlyMatch(
			"finra-brokercheck",
			"FINRA BrokerCheck restricts automated scraping.",
			"FINRA BrokerCheck restricts automated scraping; use the official API or user-authorized MCP.",
			"FINRA BrokerCheck Official Data Download / SEC IAPD",
			"finra-brokercheck",
			"",
			false,
		)
	case reDetectTargetHost.MatchString(host) || normID == "target":
		return makeDetectOnlyMatch(
			"target",
			"Target disallows unofficial Redsky JSON scraping.",
			"Target disallows unofficial Redsky JSON scraping; use the official API or user-authorized MCP (bounded static JSON-LD fallback only).",
			"Target Partner / Affiliate Product API",
			"target",
			"",
			true,
		)
	case reDetectCostcoSams.MatchString(host) || normID == "costco-sams-club":
		return makeDetectOnlyMatch(
			"costco-sams-club",
			"Costco and Sam's Club disallow automated scraping.",
			"Costco and Sam's Club disallow automated scraping; use the official API or user-authorized MCP.",
			"Costco / Sam's Club Official Partner API",
			"retail-partner",
			"",
			false,
		)
	case reDetectDining.MatchString(host) || normID == "dining-reservations":
		return makeDetectOnlyMatch(
			"dining-reservations",
			"Dining reservation platforms disallow automated scraping.",
			"OpenTable, Resy, and ToastTab disallow automated scraping; use the official API or user-authorized MCP.",
			"OpenTable / Resy / Toast Official Partner API",
			"dining-reservations",
			"",
			false,
		)
	case reDetectSportsHTMLHost.MatchString(host) || normID == "ncaa-espn":
		return makeDetectOnlyMatch(
			"ncaa-espn",
			"ESPN and NCAA disallow unofficial JSON scraping.",
			"ESPN and NCAA disallow unofficial JSON scraping; use the official API or user-authorized MCP (bounded static JSON-LD fallback only).",
			"ESPN / NCAA Official Licensed Sports Data API",
			"sports-official",
			"",
			true,
		)
	case reDetectWalmartHost.MatchString(host) && host != "developer.api.walmart.com" && !reDetectWalmartIPRoute.MatchString(path):
		return makeDetectOnlyMatch(
			"walmart",
			"Walmart non-/ip/ HTML pages disallow automated scraping.",
			"Walmart HTML scraping is disallowed; use the official API or user-authorized MCP (only /ip/ product URLs with WALMART_API_KEY via developer.api.walmart.com are supported).",
			"Walmart Affiliate / Product Lookup Official API (developer.api.walmart.com)",
			"walmart",
			"",
			false,
		)
	}

	return DetectOnlyResult{Matched: false}
}

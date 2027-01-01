package extract

import (
	"net/url"
	"strings"
)

// DefaultPolicyUserAgent is what EdgeFetch calls itself when nothing else is configured. It names a contact, which
// SEC EDGAR, OpenAlex, Crossref and NCBI ask for.
const DefaultPolicyUserAgent = "EdgeFetch (bot@edgefetch.dev)"

// AllowlistedUserAgentProfiles maps vetted User-Agent profile identifiers to compliant header values.
var AllowlistedUserAgentProfiles = map[string]string{
	"default":       DefaultPolicyUserAgent,
	"weather-gov":   "EdgeFetch (bot@edgefetch.dev; weather-gov-client)",
	"openstreetmap": "EdgeFetch (bot@edgefetch.dev; osm-polite-client)",
	"sec-edgar":     "EdgeFetch (bot@edgefetch.dev; sec-edgar-client)",
	"usajobs":       "EdgeFetch (bot@edgefetch.dev; usajobs-client)",
	"musicbrainz":   "EdgeFetch (bot@edgefetch.dev; musicbrainz-client)",
}

// AdapterPolicy describes per-adapter politeness, User-Agent profile, host pacing, concurrency, strict robots, and cache TTL rules.
type AdapterPolicy struct {
	AdapterID            string `json:"adapterId,omitempty"`
	UserAgentProfile     string `json:"userAgentProfile,omitempty"`
	MinIntervalMs        int    `json:"minIntervalMs,omitempty"`
	MaxCacheTtlMs        int    `json:"maxCacheTtlMs,omitempty"`
	MaxConcurrent        int    `json:"maxConcurrent,omitempty"`
	StrictRobots         bool   `json:"strictRobots,omitempty"`
	MaxFetchBytes        int    `json:"maxFetchBytes,omitempty"`
	AllowTruncatedStream bool   `json:"allowTruncatedStream,omitempty"`
}

// IsValidUserAgentHeaderValue verifies that a User-Agent string is 1..256 printable ASCII characters.
func IsValidUserAgentHeaderValue(ua string) bool {
	trimmed := strings.TrimSpace(ua)
	if trimmed == "" || len(trimmed) > 256 {
		return false
	}
	for i := 0; i < len(ua); i++ {
		b := ua[i]
		if b < 0x20 || b > 0x7E {
			return false
		}
	}
	return true
}

// ResolveHostPolicyDefaults returns built-in host guardrail rules for weather.gov, OSM/Overpass, Yelp, and strict
// cycling hosts.
func ResolveHostPolicyDefaults(host string) AdapterPolicy {
	h := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	switch {
	case h == "weather.gov" || strings.HasSuffix(h, ".weather.gov"):
		return AdapterPolicy{AdapterID: "weather-gov", UserAgentProfile: "weather-gov"}
	case h == "openstreetmap.org" || strings.HasSuffix(h, ".openstreetmap.org") ||
		h == "overpass-api.de" || strings.HasSuffix(h, ".overpass-api.de"):
		return AdapterPolicy{AdapterID: "openstreetmap", UserAgentProfile: "openstreetmap", MinIntervalMs: 1000}
	case h == "api.yelp.com":
		return AdapterPolicy{AdapterID: "yelp-fusion", MaxCacheTtlMs: 86_400_000}
	case h == "rei.com" || strings.HasSuffix(h, ".rei.com") ||
		h == "backcountry.com" || strings.HasSuffix(h, ".backcountry.com") ||
		h == "competitivecyclist.com" || strings.HasSuffix(h, ".competitivecyclist.com"):
		return AdapterPolicy{
			AdapterID:     "outdoor-retail-specs",
			MinIntervalMs: 5000,
			MaxConcurrent: 1,
			StrictRobots:  true,
		}
	case h == "specialized.com" || strings.HasSuffix(h, ".specialized.com"):
		return AdapterPolicy{
			AdapterID:     "specialized",
			MinIntervalMs: 2000,
			StrictRobots:  true,
		}
	case h == "mtbproject.com" || strings.HasSuffix(h, ".mtbproject.com"):
		return AdapterPolicy{
			AdapterID:     "trailforks-mtb-project",
			MinIntervalMs: 60_000,
			MaxConcurrent: 1,
			StrictRobots:  true,
		}
	case h == "trailforks.com" || strings.HasSuffix(h, ".trailforks.com"):
		return AdapterPolicy{
			AdapterID:     "trailforks-mtb-project",
			MinIntervalMs: 1000,
			StrictRobots:  true,
		}
	case h == "homedepot.com" || strings.HasSuffix(h, ".homedepot.com") ||
		h == "lowes.com" || strings.HasSuffix(h, ".lowes.com"):
		return AdapterPolicy{
			AdapterID:     "home-depot-lowes",
			MinIntervalMs: 3000,
			MaxConcurrent: 1,
			StrictRobots:  true,
		}
	case h == "newegg.com" || strings.HasSuffix(h, ".newegg.com") ||
		h == "bhphotovideo.com" || strings.HasSuffix(h, ".bhphotovideo.com") ||
		h == "microcenter.com" || strings.HasSuffix(h, ".microcenter.com"):
		return AdapterPolicy{
			AdapterID:     "electronics-retail-specs",
			MinIntervalMs: 2000,
			StrictRobots:  true,
		}
	case h == "wayfair.com" || strings.HasSuffix(h, ".wayfair.com") ||
		h == "overstock.com" || strings.HasSuffix(h, ".overstock.com"):
		return AdapterPolicy{
			AdapterID:     "home-goods-jsonld",
			MinIntervalMs: 2000,
			StrictRobots:  true,
		}
	case h == "autozone.com" || strings.HasSuffix(h, ".autozone.com") ||
		h == "oreillyauto.com" || strings.HasSuffix(h, ".oreillyauto.com") ||
		h == "napaonline.com" || strings.HasSuffix(h, ".napaonline.com") ||
		h == "advanceautoparts.com" || strings.HasSuffix(h, ".advanceautoparts.com"):
		return AdapterPolicy{
			AdapterID:     "auto-parts-fitment",
			MinIntervalMs: 2000,
			StrictRobots:  true,
		}
	case h == "tractorsupply.com" || strings.HasSuffix(h, ".tractorsupply.com") ||
		h == "harborfreight.com" || strings.HasSuffix(h, ".harborfreight.com"):
		return AdapterPolicy{
			AdapterID:     "hardware-farm-specs",
			MinIntervalMs: 2000,
			StrictRobots:  true,
		}
	case h == "usajobs.gov" || strings.HasSuffix(h, ".usajobs.gov"):
		return AdapterPolicy{
			AdapterID:        "usajobs",
			UserAgentProfile: "usajobs",
		}
	case h == "aur.archlinux.org":
		return AdapterPolicy{
			AdapterID:     "os-package-pack",
			MinIntervalMs: 2000,
			StrictRobots:  true,
		}
	case h == "dblp.org" || h == "www.dblp.org":
		return AdapterPolicy{
			AdapterID:     "dblp",
			MinIntervalMs: 4000,
			MaxConcurrent: 1,
			StrictRobots:  true,
		}
	case h == "medrxiv.org" || h == "www.medrxiv.org":
		return AdapterPolicy{
			AdapterID:     "biorxiv-medrxiv",
			MinIntervalMs: 7000,
			MaxConcurrent: 1,
			StrictRobots:  true,
		}
	case h == "zenodo.org" || h == "www.zenodo.org" ||
		h == "osf.io" || h == "www.osf.io":
		return AdapterPolicy{
			AdapterID:     "research-repo-pack",
			MinIntervalMs: 10000,
			MaxConcurrent: 1,
			StrictRobots:  true,
		}
	case h == "datadryad.org" || h == "www.datadryad.org":
		return AdapterPolicy{
			AdapterID:     "research-repo-pack",
			MinIntervalMs: 5000,
			MaxConcurrent: 1,
			StrictRobots:  true,
		}
	case h == "papers.ssrn.com":
		return AdapterPolicy{
			AdapterID:     "ssrn-nber",
			MinIntervalMs: 5000,
			MaxConcurrent: 1,
			StrictRobots:  true,
		}
	case h == "bgp.he.net":
		return AdapterPolicy{
			AdapterID:            "bgp-asn",
			MaxFetchBytes:        1_048_576,
			AllowTruncatedStream: true,
		}
	default:
		return AdapterPolicy{}
	}
}

// ExtractSafeContactEmail extracts the first safe ASCII contact email (<= 96 chars, stripping anything
// after CR/LF) from an operator-configured SEC_CONTACT or EDGEFETCH_USER_AGENT string.
func ExtractSafeContactEmail(s string) string {
	if idx := strings.IndexAny(s, "\r\n"); idx >= 0 {
		s = s[:idx]
	}
	for _, field := range strings.Fields(s) {
		cand := strings.Trim(field, "()<>[]{},;\"'")
		cand = strings.TrimPrefix(cand, "mailto:")
		if len(cand) < 6 || len(cand) > 96 {
			continue
		}
		at := strings.IndexByte(cand, '@')
		if at <= 0 || at >= len(cand)-3 || strings.IndexByte(cand[at+1:], '@') >= 0 {
			continue
		}
		localPart, domainPart := cand[:at], cand[at+1:]
		dot := strings.LastIndexByte(domainPart, '.')
		if dot <= 0 || dot >= len(domainPart)-2 {
			continue
		}
		valid := true
		for i := 0; i < len(localPart); i++ {
			c := localPart[i]
			if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '.' || c == '_' || c == '%' || c == '+' || c == '-') {
				valid = false
				break
			}
		}
		for i := 0; valid && i < len(domainPart); i++ {
			c := domainPart[i]
			if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '.' || c == '-') {
				valid = false
				break
			}
		}
		if valid {
			return cand
		}
	}
	return ""
}

var (
	placeholderSECDomains = map[string]bool{
		"yourdomain.com":   true,
		"your-domain.com":  true,
		"yourcompany.com":  true,
		"your-company.com": true,
		"placeholder.com":  true,
		"changeme.com":     true,
		"localhost":        true,
		"invalid":          true,
	}
	placeholderSECLocals = map[string]bool{
		"your-email":  true,
		"youremail":   true,
		"your_email":  true,
		"changeme":    true,
		"change-me":   true,
		"placeholder": true,
		"replace-me":  true,
		"replaceme":   true,
		"todo":        true,
		"none":        true,
		"null":        true,
	}
	placeholderSECExact = map[string]bool{
		"you@example.com":   true,
		"user@example.com":  true,
		"email@example.com": true,
		"name@example.com":  true,
		"your@example.com":  true,
		"bot@edgefetch.dev": true,
	}
)

func isSafeEmailLocal(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '.' || c == '_' || c == '%' || c == '+' || c == '-') {
			return false
		}
	}
	return true
}

func isSafeEmailDomainWithAlphaTLD(domain string) bool {
	labels := strings.Split(domain, ".")
	if len(labels) < 2 {
		return false
	}
	for _, label := range labels {
		if label == "" {
			return false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-') {
				return false
			}
		}
	}
	tld := labels[len(labels)-1]
	if len(tld) < 2 {
		return false
	}
	for i := 0; i < len(tld); i++ {
		c := tld[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) {
			return false
		}
	}
	return true
}

// ResolveValidSECContact validates SEC_CONTACT, requiring a safe single-line non-placeholder
// contact email address and rejecting CR/LF, placeholder domains/locals, numeric TLDs, and
// the default EdgeFetch bot address.
func ResolveValidSECContact(raw string) string {
	if strings.ContainsAny(raw, "\r\n") {
		return ""
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	for _, field := range strings.Fields(trimmed) {
		cand := strings.Trim(field, "()<>[]{},;\"'")
		if len(cand) >= 7 && strings.EqualFold(cand[:7], "mailto:") {
			cand = cand[7:]
		}
		if len(cand) < 6 || len(cand) > 96 {
			continue
		}
		at := strings.IndexByte(cand, '@')
		if at <= 0 || at != strings.LastIndexByte(cand, '@') {
			continue
		}
		localPart, domainPart := cand[:at], cand[at+1:]
		if !isSafeEmailLocal(localPart) || !isSafeEmailDomainWithAlphaTLD(domainPart) {
			continue
		}
		localLower := strings.ToLower(localPart)
		domainLower := strings.ToLower(domainPart)
		if placeholderSECLocals[localLower] {
			continue
		}
		if placeholderSECDomains[domainLower] || strings.HasSuffix(domainLower, ".invalid") || strings.HasSuffix(domainLower, ".localhost") {
			continue
		}
		if placeholderSECExact[localLower+"@"+domainLower] {
			continue
		}
		return cand
	}
	return ""
}

// ResolveEffectiveUserAgent resolves an allowlisted User-Agent profile override for a request/host,
// never accepting arbitrary unvetted caller User-Agent strings, while honoring operator-configured
// contact emails (via `profile:email` or operator `fallback` User-Agent).
func ResolveEffectiveUserAgent(profile, host, fallback string) string {
	trimmedProfile := strings.TrimSpace(profile)
	baseKey, rawSuffix, hasSuffix := strings.Cut(trimmedProfile, ":")
	baseKey = strings.ToLower(strings.TrimSpace(baseKey))
	contactEmail := ""
	if hasSuffix {
		contactEmail = ExtractSafeContactEmail(rawSuffix)
	}
	if contactEmail == "" {
		contactEmail = ExtractSafeContactEmail(fallback)
	}
	fromHostDefault := false
	if baseKey == "" && strings.TrimSpace(host) != "" {
		baseKey = ResolveHostPolicyDefaults(host).UserAgentProfile
		fromHostDefault = baseKey != ""
	}
	if mapped, ok := AllowlistedUserAgentProfiles[baseKey]; ok {
		if contactEmail != "" && !strings.EqualFold(contactEmail, "bot@edgefetch.dev") {
			mapped = strings.Replace(mapped, "bot@edgefetch.dev", contactEmail, 1)
		} else if fromHostDefault {
			if fb := strings.TrimSpace(fallback); fb != "" && fb != DefaultPolicyUserAgent && IsValidUserAgentHeaderValue(fb) {
				return fb
			}
		}
		if IsValidUserAgentHeaderValue(mapped) {
			return mapped
		}
	}
	if IsValidUserAgentHeaderValue(fallback) {
		return strings.TrimSpace(fallback)
	}
	return DefaultPolicyUserAgent
}

// ResolveEffectiveMinIntervalMs returns the effective pacing floor for a host in milliseconds.
func ResolveEffectiveMinIntervalMs(reqMinIntervalMs int, host string) int {
	hostDefault := ResolveHostPolicyDefaults(host).MinIntervalMs
	cleanHost := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if cleanHost != "" {
		if adapterMin := ResolveAdapterPolicyForURL("https://" + cleanHost + "/").MinIntervalMs; adapterMin > hostDefault {
			hostDefault = adapterMin
		}
	}
	eff := reqMinIntervalMs
	if eff < hostDefault {
		eff = hostDefault
	}
	if eff > 60_000 {
		eff = 60_000
	}
	if eff < 0 {
		eff = 0
	}
	return eff
}

// ResolveAdapterPolicyForURL resolves merged built-in host policy + manifest policy (including exact/wildcard universal manifests with explicit policy metadata) for a URL.
func ResolveAdapterPolicyForURL(urlStr string) AdapterPolicy {
	u, err := url.Parse(strings.TrimSpace(urlStr))
	if err != nil {
		return AdapterPolicy{}
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if host == "" {
		return AdapterPolicy{}
	}
	merged := ResolveHostPolicyDefaults(host)

	reg := loadRegistry()
	if reg == nil {
		return merged
	}
	var cands []*DeclarativeAdapterManifest
	seen := make(map[*DeclarativeAdapterManifest]bool)
	push := func(a *DeclarativeAdapterManifest, allowUniversal bool) {
		if a == nil || (!allowUniversal && a.UniversalEngine) || seen[a] {
			return
		}
		if a.UserAgentProfile != "" || a.MinIntervalMs > 0 || a.MaxCacheTtlMs > 0 || a.MaxConcurrent > 0 || a.StrictRobots {
			seen[a] = true
			cands = append(cands, a)
		}
	}
	var fallbackAdapterID string
	for _, a := range reg.byHost[host] {
		if fallbackAdapterID == "" && a != nil {
			fallbackAdapterID = a.ID
		}
		push(a, true)
	}
	for _, w := range reg.wildcards {
		switch w.kind {
		case "suffix":
			if strings.HasSuffix(host, w.pattern) && len(host) > len(w.pattern) {
				if fallbackAdapterID == "" && w.adapter != nil && !w.adapter.UniversalEngine {
					fallbackAdapterID = w.adapter.ID
				}
				push(w.adapter, true)
			}
		case "prefix":
			if strings.HasPrefix(host, w.pattern) && len(host) > len(w.pattern) {
				if fallbackAdapterID == "" && w.adapter != nil && !w.adapter.UniversalEngine {
					fallbackAdapterID = w.adapter.ID
				}
				push(w.adapter, true)
			}
		case "infix":
			if matchesHostPatternLinear(host, w.pattern) {
				if fallbackAdapterID == "" && w.adapter != nil && !w.adapter.UniversalEngine {
					fallbackAdapterID = w.adapter.ID
				}
				push(w.adapter, true)
			}
		}
	}

	for _, cand := range cands {
		if merged.AdapterID == "" {
			merged.AdapterID = cand.ID
		}
		if merged.UserAgentProfile == "" && cand.UserAgentProfile != "" {
			merged.UserAgentProfile = cand.UserAgentProfile
		}
		if cand.MinIntervalMs > 0 && cand.MinIntervalMs > merged.MinIntervalMs {
			merged.MinIntervalMs = cand.MinIntervalMs
		}
		if cand.MaxCacheTtlMs > 0 {
			if merged.MaxCacheTtlMs <= 0 || cand.MaxCacheTtlMs < merged.MaxCacheTtlMs {
				merged.MaxCacheTtlMs = cand.MaxCacheTtlMs
			}
		}
		if cand.MaxConcurrent > 0 {
			if merged.MaxConcurrent <= 0 || cand.MaxConcurrent < merged.MaxConcurrent {
				merged.MaxConcurrent = cand.MaxConcurrent
			}
		}
		if cand.StrictRobots {
			merged.StrictRobots = true
		}
	}
	if merged.AdapterID == "" && fallbackAdapterID != "" {
		merged.AdapterID = fallbackAdapterID
	}
	return merged
}

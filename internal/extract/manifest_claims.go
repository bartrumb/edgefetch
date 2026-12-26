package extract

import (
	"cmp"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
)

// The checks in this file run when adapters are compiled (internal/adaptercompile). They compare a manifest with the
// other ones and with the lists of reviewed hosts, so a single manifest loaded at run time does not pass through them.

// ManifestClaims records which manifest owns each host, twin id and catalog platform. Its zero value is ready to use.
type ManifestClaims struct {
	ids, twins, exact, catalogs map[string]string
	wildcards                   []wildcardClaim
}

type wildcardClaim struct{ owner, pattern string }

// Add checks m against the manifests added before it and records what it claims.
func (c *ManifestClaims) Add(m *DeclarativeAdapterManifest) error {
	if c.ids == nil {
		c.ids, c.twins, c.exact, c.catalogs = map[string]string{}, map[string]string{}, map[string]string{}, map[string]string{}
	}
	if c.ids[m.ID] != "" {
		return fmt.Errorf("duplicate declarative adapter manifest id %q", m.ID)
	}
	c.ids[m.ID] = m.ID
	if m.Catalog != nil {
		platform := strings.ToLower(strings.TrimSpace(m.Catalog.Platform))
		if err := claim(c.catalogs, platform, m.ID); err != nil {
			return fmt.Errorf("catalog.platform: duplicate catalog platform %w", err)
		}
	}
	routes := m.Routes
	if len(routes) == 0 && m.Match != nil && m.Twin != nil {
		routes = []DeclarativeRouteSpec{{Match: *m.Match, Twin: *m.Twin}}
	}
	for _, r := range routes {
		if err := claim(c.twins, cmp.Or(r.Twin.ID, m.ID), m.ID); err != nil {
			return fmt.Errorf("duplicate twin id %w", err)
		}
	}
	for i, raw := range m.Domains {
		if err := c.addDomain(m.ID, raw); err != nil {
			return fmt.Errorf("domains[%d]: %w", i, err)
		}
	}
	return checkTwinHosts(m, routes)
}

// claim records owner as the owner of key, unless another manifest owns it.
func claim(owners map[string]string, key, owner string) error {
	if prev := owners[key]; prev != "" && prev != owner {
		return fmt.Errorf("%q already claimed by manifest %q", key, prev)
	}
	owners[key] = owner
	return nil
}

func (c *ManifestClaims) addDomain(owner, raw string) error {
	domain := strings.ToLower(strings.TrimSpace(raw))
	if reservedCoreATSDomains[domain] {
		return fmt.Errorf("domain %q is a reserved core ATS domain, which a built-in adapter serves", raw)
	}
	overlap := func(with, prev string) error {
		return fmt.Errorf("domain %q overlaps %q already claimed by manifest %q", domain, with, prev)
	}
	if !strings.Contains(domain, "*") {
		if prev := c.exact[domain]; prev != "" && prev != owner && !isExemptPathDisjointExactClaim(prev, owner, domain) {
			return fmt.Errorf("duplicate domain %q already claimed by manifest %q", domain, prev)
		}
		for _, w := range c.wildcards {
			if w.owner != owner && MatchesApprovedWildcard(w.pattern, domain) && !isExemptSAPATSExactClaim(w.owner, w.pattern, owner, domain) {
				return overlap(w.pattern, w.owner)
			}
		}
		c.exact[domain] = owner
		return nil
	}
	if !approvedWildcardDomainPatterns[domain] {
		return fmt.Errorf("unapproved wildcard domain %q is forbidden: it must be listed in approvedWildcardDomainPatterns (internal/extract/declarative.go)", raw)
	}
	for _, exact := range slices.Sorted(maps.Keys(c.exact)) {
		prev := c.exact[exact]
		if prev != owner && MatchesApprovedWildcard(domain, exact) && !isExemptSAPATSExactClaim(owner, domain, prev, exact) {
			return overlap(exact, prev)
		}
	}
	for _, w := range c.wildcards {
		if w.owner != owner && (MatchesApprovedWildcard(domain, w.pattern) || MatchesApprovedWildcard(w.pattern, domain)) {
			return overlap(w.pattern, w.owner)
		}
	}
	c.wildcards = append(c.wildcards, wildcardClaim{owner, domain})
	return nil
}

// checkTwinHosts lets a manifest fetch only from the domains it claims, or from hosts reviewed for it by name.
func checkTwinHosts(m *DeclarativeAdapterManifest, routes []DeclarativeRouteSpec) error {
	claimed := claimedRegistrableDomains(m.Domains)
	for i, r := range routes {
		urls := []string{r.Twin.FetchURL}
		if r.Twin.Companion != nil {
			urls = append(urls, r.Twin.Companion.FetchURL)
		}
		for j, fetch := range urls {
			if fetch == "{requestUrl}" || strings.HasPrefix(fetch, "https://{host}/") || strings.HasPrefix(fetch, "{origin}/") {
				continue
			}
			at := fmt.Sprintf("route %d twin.%s", i, []string{"fetchUrl", "companion.fetchUrl"}[j])
			sample, err := url.Parse(sampleURL(fetch))
			if err != nil {
				return fmt.Errorf("%s: invalid URL %q: %w", at, fetch, err)
			}
			host := strings.TrimSuffix(strings.ToLower(sample.Hostname()), ".")
			if reg := GetRegistrableDomain(host); (reg == "" || !claimed[reg]) && !approvedCrossDomainTwinHosts[m.ID][host] {
				return fmt.Errorf("%s: cross-domain twin host %q does not match the manifest's domains and is not listed for it in approvedCrossDomainTwinHosts (internal/extract/declarative.go)", at, host)
			}
		}
	}
	return nil
}

// sampleURL fills every placeholder of a URL template with the word "sample".
func sampleURL(template string) string {
	return expandTemplate(template, func(string) string { return "sample" })
}

// PublicTemplateHost returns the host of an absolute URL template, and whether the template is a public https URL.
func PublicTemplateHost(template string) (string, bool) {
	sample := sampleURL(template)
	u, err := url.Parse(sample)
	if err != nil || !isSafePublicTwinURL(sample) {
		return "", false
	}
	host := strings.ToLower(u.Hostname())
	return host, !IsPublicOrPrivateSuffix(host) && !HasPrivateSharedHostingSuffix(host)
}

// WildcardsCovering lists the wildcard domains that cover host: those an adapter may claim, and those reserved for the
// built-in job boards.
func WildcardsCovering(host string) []string {
	out := []string{}
	for _, patterns := range []map[string]bool{approvedWildcardDomainPatterns, reservedCoreATSDomains} {
		for _, pattern := range slices.Sorted(maps.Keys(patterns)) {
			if MatchesApprovedWildcard(pattern, host) {
				out = append(out, pattern)
			}
		}
	}
	return out
}

var approvedPathDisjointExactExemptions = map[string]bool{
	"cpsc-ebike-incidents|cpsc-recalls:saferproducts.gov":     true,
	"cpsc-ebike-incidents|cpsc-recalls:www.saferproducts.gov": true,
	"github-repo|osv-ghsa:github.com":                         true,
}

var approvedSAPATSExactExemptions = map[string]bool{
	"enterprise-ats:jobs.smartrecruiters.com": true,
	"enterprise-ats:jobs.jobvite.com":         true,
	"gem-ats:jobs.gem.com":                    true,
	"ukg-paylocity-dover:jobs.dover.com":      true,
	"paradox-olivia:jobs.mchire.com":          true,
	"staffing-ats-pack:jobs.crelate.com":      true,
	"smb-ats-full:jobs.manatal.com":           true,
	"edu-job-boards:jobs.chronicle.com":       true,
}

func isExemptPathDisjointExactClaim(ownerA, ownerB, exactDom string) bool {
	if ownerA > ownerB {
		ownerA, ownerB = ownerB, ownerA
	}
	return approvedPathDisjointExactExemptions[ownerA+"|"+ownerB+":"+exactDom]
}

func isExemptSAPATSExactClaim(wildOwnerID, wildPat, exactOwnerID, exactDom string) bool {
	return wildOwnerID == "sap-rmk-jibe" && wildPat == "jobs.*.com" && approvedSAPATSExactExemptions[exactOwnerID+":"+exactDom]
}

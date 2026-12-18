package extract

import (
	"fmt"
	"net/url"
	"strings"
)

// The checks that the repository's adapters must pass together: no two may claim the same host, and none may claim a
// shared hosting domain. hub/scripts/compile-manifests.mjs applies the same rules when it compiles them.

// EmbeddedCompiledManifestJSON returns a fresh copy of the binary's embedded manifests/compiled.json baseline bytes.
func EmbeddedCompiledManifestJSON() ([]byte, error) {
	return gunzipEmbeddedCompiledManifests()
}

// ValidateDeclarativeManifests enforces full compiler-equivalent security invariants across a manifest slice:
// per-manifest schema/host/twin/catalog validation, approved wildcard allowlist, reserved core ATS domains,
// exactOwners uniqueness + MatchesApprovedWildcard collision rejection, and same-registrable-domain twin.fetchUrl
// checks.
func ValidateDeclarativeManifests(manifests []DeclarativeAdapterManifest) error {
	for i := range manifests {
		m := manifests[i]
		if err := validateManifestRulesGo(&m); err != nil {
			return err
		}
	}
	return ValidateDeclarativeManifestSetClaims(manifests)
}

// ValidateDeclarativeManifestSetClaims enforces cross-manifest and host-claim invariants across a manifest slice
// whose per-manifest schema/DSL rules were already validated via ParseDeclarativeManifest / validateManifestRulesGo:
// unique manifest and twin IDs, catalog.platform uniqueness, reserved core ATS domains, approved wildcard allowlist +
// exact/wildcard overlap rejection, and same-registrable-domain twin/companion fetchUrl checks.
func ValidateDeclarativeManifestSetClaims(manifests []DeclarativeAdapterManifest) error {
	seenIDs := make(map[string]bool, len(manifests))
	twinOwners := make(map[string]string, len(manifests))
	exactOwners := make(map[string]string, len(manifests)*2)
	wildcardOwners := make(map[string]string, 32)
	catalogOwners := make(map[string]string, 2)
	type domainClaim struct {
		id      string
		pattern string
	}
	wildcardClaims := make([]domainClaim, 0, 32)

	for i := range manifests {
		m := manifests[i]
		routes := m.Routes
		if len(routes) == 0 && m.Match != nil && m.Twin != nil {
			routes = []DeclarativeRouteSpec{{
				Match: *m.Match,
				Twin:  *m.Twin,
			}}
		}
		if seenIDs[m.ID] {
			return fmt.Errorf("duplicate declarative adapter manifest id %q", m.ID)
		}
		seenIDs[m.ID] = true

		if m.Catalog != nil {
			plat := strings.ToLower(strings.TrimSpace(m.Catalog.Platform))
			if plat != "shopify" && plat != "woocommerce" {
				return fmt.Errorf("manifest %q has unsupported catalog.platform %q", m.ID, m.Catalog.Platform)
			}
			if prev, exists := catalogOwners[plat]; exists && prev != m.ID {
				return fmt.Errorf("duplicate catalog platform %q claimed by both %q and %q", plat, prev, m.ID)
			}
			catalogOwners[plat] = m.ID
		}

		for _, r := range routes {
			tid := r.Twin.ID
			if tid == "" {
				tid = m.ID
			}
			if prev, exists := twinOwners[tid]; exists && prev != m.ID {
				return fmt.Errorf("duplicate twin id %q claimed by both %q and %q", tid, prev, m.ID)
			}
			twinOwners[tid] = m.ID
		}

		manifestRegs := claimedRegistrableDomainsGo(m.Domains)
		for _, rawDom := range m.Domains {
			normDom := strings.ToLower(strings.TrimSpace(rawDom))
			if reservedCoreATSDomainsGo[normDom] {
				return fmt.Errorf("manifest %q claims reserved core ATS domain %q", m.ID, rawDom)
			}
			if strings.Contains(normDom, "*") {
				if !approvedWildcardDomainPatternsGo[normDom] {
					return fmt.Errorf("manifest %q claims unapproved wildcard domain %q", m.ID, rawDom)
				}
				if prev, exists := wildcardOwners[normDom]; exists && prev != m.ID {
					return fmt.Errorf("manifest %q duplicate domain %q overlaps %q already claimed by %q", m.ID, normDom, normDom, prev)
				}
				for prevExact, prevOwner := range exactOwners {
					if prevOwner == m.ID {
						continue
					}
					if MatchesApprovedWildcard(normDom, prevExact) && !isExemptSAPATSExactClaimGo(m.ID, normDom, prevOwner, prevExact) {
						return fmt.Errorf("manifest %q domain %q overlaps %q already claimed by %q", m.ID, normDom, prevExact, prevOwner)
					}
				}
				for _, prevWild := range wildcardClaims {
					if prevWild.id == m.ID {
						continue
					}
					if MatchesApprovedWildcard(normDom, prevWild.pattern) || MatchesApprovedWildcard(prevWild.pattern, normDom) {
						return fmt.Errorf("manifest %q domain %q overlaps %q already claimed by %q", m.ID, normDom, prevWild.pattern, prevWild.id)
					}
				}
				wildcardOwners[normDom] = m.ID
				wildcardClaims = append(wildcardClaims, domainClaim{id: m.ID, pattern: normDom})
			} else {
				if prev, exists := exactOwners[normDom]; exists && prev != m.ID && !isExemptPathDisjointExactClaimGo(prev, m.ID, normDom) {
					return fmt.Errorf("manifest %q duplicate domain %q overlaps claim by %q", m.ID, normDom, prev)
				}
				for _, prevWild := range wildcardClaims {
					if prevWild.id == m.ID {
						continue
					}
					if MatchesApprovedWildcard(prevWild.pattern, normDom) && !isExemptSAPATSExactClaimGo(prevWild.id, prevWild.pattern, m.ID, normDom) {
						return fmt.Errorf("manifest %q domain %q overlaps %q already claimed by %q", m.ID, normDom, prevWild.pattern, prevWild.id)
					}
				}
				exactOwners[normDom] = m.ID
			}
		}

		for rIdx, r := range routes {
			twinURLs := []string{r.Twin.FetchURL}
			if r.Twin.Companion != nil {
				twinURLs = append(twinURLs, r.Twin.Companion.FetchURL)
			}
			for _, fu := range twinURLs {
				if fu == "{requestUrl}" || strings.HasPrefix(fu, "https://{host}/") || strings.HasPrefix(fu, "{origin}/") {
					continue
				}
				sample := expandTemplate(fu, func(string) string { return "sample" })
				parsedSample, pErr := url.Parse(sample)
				if pErr != nil {
					return fmt.Errorf("manifest %q route %d invalid fetchUrl %q: %w", m.ID, rIdx, fu, pErr)
				}
				targetHost := strings.TrimSuffix(strings.ToLower(parsedSample.Hostname()), ".")
				targetReg := GetRegistrableDomain(targetHost)
				approvedCross := approvedCrossDomainTwinHostsGo[m.ID]
				if (targetReg == "" || !manifestRegs[targetReg]) && (approvedCross == nil || !approvedCross[targetHost]) {
					return fmt.Errorf("manifest %q route %d cross-domain twin host %q does not match manifest registrable domains and is not allowlisted", m.ID, rIdx, targetHost)
				}
			}
		}
	}
	return nil
}

var approvedPathDisjointExactExemptionsGo = map[string]bool{
	"cpsc-ebike-incidents|cpsc-recalls:saferproducts.gov":     true,
	"cpsc-ebike-incidents|cpsc-recalls:www.saferproducts.gov": true,
}

var approvedSAPATSExactExemptionsGo = map[string]bool{
	"enterprise-ats:jobs.smartrecruiters.com": true,
	"enterprise-ats:jobs.jobvite.com":         true,
	"gem-ats:jobs.gem.com":                    true,
	"ukg-paylocity-dover:jobs.dover.com":      true,
	"paradox-olivia:jobs.mchire.com":          true,
	"staffing-ats-pack:jobs.crelate.com":      true,
	"smb-ats-full:jobs.manatal.com":           true,
	"edu-job-boards:jobs.chronicle.com":       true,
}

func isExemptPathDisjointExactClaimGo(ownerA, ownerB, exactDom string) bool {
	if ownerA > ownerB {
		ownerA, ownerB = ownerB, ownerA
	}
	return approvedPathDisjointExactExemptionsGo[ownerA+"|"+ownerB+":"+exactDom]
}

func isExemptSAPATSExactClaimGo(wildOwnerID, wildPat, exactOwnerID, exactDom string) bool {
	return wildOwnerID == "sap-rmk-jibe" && wildPat == "jobs.*.com" && approvedSAPATSExactExemptionsGo[exactOwnerID+":"+exactDom]
}

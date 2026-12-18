package extract

import (
	"net/url"
	"strings"
)

// twinPage is the page whose platform offers a companion API endpoint.
type twinPage struct {
	url      *url.URL
	host     string
	selfHost string
	headers  map[string]string
	markers  string // start of the page: enough to recognise the platform
	config   string // longer start of the page: searched for ids and public keys
}

// DiscoverPlatformCompanionTwin inspects bounded HTML and headers to discover a safe companion twin endpoint.
// When `in.AllowPageKeyTwins` is false, `page-key` adapters (`algolia`, `bazaarvoice`, `powerreviews`,
// `yext-locator`, etc.) are NEVER scanned or returned. Domain-specific adapters (and explicit `arc-xp` /
// `smartetailing` / `gs1-us-datahub` / `recharge-bold-subscriptions` / `suspension-cockpit-compat`) suppress
// companion twin discovery so generic platform twins (e.g. `aem`, `shopify-storefront-graphql`) do not preempt them.
func DiscoverPlatformCompanionTwin(rawHTML string, in PlatformTwinDiscoveryInput) PlatformTwinCandidate {
	page := newTwinPage(rawHTML, in)
	if page == nil {
		return PlatformTwinCandidate{}
	}
	if allowPageKeyTwinsEnabled(in.AllowPageKeyTwins) {
		if cfg := extractPageKeyEmbeddedConfig(page.config); cfg != nil {
			if found := page.embeddedConfigTwin(cfg); found.Matched {
				return found
			}
		}
		if found := page.firstTwin(pageKeyTwins); found.Matched {
			return found
		}
	}
	return page.firstTwin(keylessTwins)
}

// newTwinPage returns nil for a page that must not lead to a companion request.
func newTwinPage(rawHTML string, in PlatformTwinDiscoveryInput) *twinPage {
	if existingID := strings.ToLower(strings.TrimSpace(in.ExistingExtractorID)); existingID != "" {
		if !isGenericPlatformFallbackForCompanionTwin(existingID) {
			return nil
		}
	}
	pageU, err := url.Parse(strings.TrimSpace(in.PageURL))
	if err != nil || strings.ToLower(pageU.Scheme) != "https" || pageU.User != nil {
		return nil
	}
	if port := pageU.Port(); port != "" && port != "443" {
		return nil
	}
	pageHost := strings.TrimSuffix(strings.ToLower(pageU.Hostname()), ".")
	if !isOtherPublicHost(pageHost, in.SelfHost) {
		return nil
	}
	// An archived page carries the archived site's platform markers, but its host is the replay host: same-origin
	// candidates would target web.archive.org with the archived path stripped.
	if IsWaybackReplayHost(pageHost) {
		return nil
	}
	if rawHTML == "" && len(in.Headers) == 0 {
		return nil
	}
	return &twinPage{
		url:      pageU,
		host:     pageHost,
		selfHost: in.SelfHost,
		headers:  in.Headers,
		markers:  rawHTML[:min(len(rawHTML), maxPlatformMarkerScanBytes)],
		config:   rawHTML[:min(len(rawHTML), maxPlatformConfigScanBytes)],
	}
}

func (p *twinPage) firstTwin(finders []func(*twinPage) PlatformTwinCandidate) PlatformTwinCandidate {
	for _, find := range finders {
		if found := find(p); found.Matched {
			return found
		}
	}
	return PlatformTwinCandidate{}
}

// twin checks the endpoint and returns an unmatched candidate when the page may not lead there.
func (p *twinPage) twin(adapterID, endpoint string, format PlatformTwinFormat) PlatformTwinCandidate {
	target := validatePlatformCandidateURL(adapterID, endpoint, p.host, p.selfHost)
	if target == "" {
		return PlatformTwinCandidate{}
	}
	return PlatformTwinCandidate{Matched: true, AdapterID: adapterID, FetchURL: target, Accept: "application/json", Format: format}
}

// keyedTwin is a twin that uses a public key found in the page.
func (p *twinPage) keyedTwin(adapterID, endpoint string, format PlatformTwinFormat) PlatformTwinCandidate {
	found := p.twin(adapterID, endpoint, format)
	found.RequiresPageKeyOptIn = found.Matched
	return found
}

// post turns a matched candidate into a JSON POST request.
func (c PlatformTwinCandidate) post(body string) PlatformTwinCandidate {
	if c.Matched {
		c.Method = "POST"
		c.RequestBody = body
		c.ContentType = "application/json"
	}
	return c
}

func (c PlatformTwinCandidate) withHeader(name, value string) PlatformTwinCandidate {
	if c.Matched && value != "" {
		c.Headers = map[string]string{name: value}
	}
	return c
}

func (p *twinPage) hasMarker(markers ...string) bool { return hasAnyMarker(p.markers, markers...) }

// configValue returns the first group that re captures in the page's configuration.
func (p *twinPage) configValue(re *lazyRegexp) (string, bool) { return firstGroup(re, p.config) }

func firstGroup(re *lazyRegexp, s string) (string, bool) {
	if m := re.FindStringSubmatch(s); len(m) == 2 {
		return m[1], true
	}
	return "", false
}

func (p *twinPage) searchQuery() string {
	return firstNonEmpty(p.url.Query().Get("q"), p.url.Query().Get("query"))
}

// withQuery returns the page's own address with one query parameter set.
func (p *twinPage) withQuery(key, value string) string {
	u := *p.url
	u.Fragment = ""
	u.User = nil
	q := u.Query()
	q.Set(key, value)
	u.RawQuery = q.Encode()
	return u.String()
}

package extract

import (
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/extract/dsl"
)

const (
	wave2aMaxJSONBytes       = 4 * 1024 * 1024
	aemMaxWalkDepth          = 24
	aemMaxWalkNodes          = 500
	maxWave2aExtractRecords  = 25
	wave2aCompactRecordChars = 400
)

// ExtractSlugTitleFromURL derives an honest human-readable fallback title from the URL path slug or hostname.
func ExtractSlugTitleFromURL(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	for i := len(parts) - 1; i >= 0; i-- {
		seg := strings.TrimSpace(parts[i])
		if seg == "" {
			continue
		}
		if decoded, dErr := url.PathUnescape(seg); dErr == nil {
			seg = decoded
		}
		low := strings.ToLower(seg)
		for _, ext := range []string{".html", ".htm", ".json", ".xml"} {
			if strings.HasSuffix(low, ext) {
				seg = seg[:len(seg)-len(ext)]
				low = strings.ToLower(seg)
				break
			}
		}
		if seg == "" || low == "all" || low == "query" || low == "search" || low == "summary" || low == "reviews" || low == "locations" || low == "stores" || low == "entities" || low == "api" || low == "v1" || low == "v2" || low == "v3" || low == "pub" || low == "products" || low == "catalog" || low == "indexes" || low == "ccstore" || low == "occ" || low == "wcs" || low == "resources" {
			continue
		}
		if len(seg) >= 3 && strings.ContainsAny(seg, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ") {
			clean := strings.ReplaceAll(strings.ReplaceAll(seg, "-", " "), "_", " ")
			if s := SanitizeSchemaPlainField(clean, 160); s != "" {
				return s
			}
		}
	}
	h := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if h != "" {
		return h
	}
	return ""
}

func normalizeISODateWave2a(raw string) string {
	s := SanitizeSchemaPlainField(raw, 64)
	if s == "" {
		return ""
	}
	if _, ok := waveCommonMatchISODatePrefix(s, false); ok {
		if _, err := time.Parse("2006-01-02", s[:10]); err != nil {
			return ""
		}
		if len(s) == 10 {
			return s
		}
		for _, layout := range []string{
			time.RFC3339,
			time.RFC3339Nano,
			"2006-01-02T15:04:05-0700",
			"2006-01-02T15:04:05.999999999-0700",
			"2006-01-02T15:04:05",
			"2006-01-02T15:04",
			"2006-01-02 15:04:05",
			"2006-01-02 15:04",
		} {
			if _, err := time.Parse(layout, s); err == nil {
				return s
			}
		}
		return ""
	}
	for _, layout := range []string{time.RFC3339, time.RFC3339Nano, time.RFC1123, time.RFC1123Z, time.RFC822, time.RFC822Z} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC().Format(time.RFC3339)
		}
	}
	return ""
}

func wave2aBoolPtr(b bool) *bool {
	v := b
	return &v
}

func firstNonEmptyWave2a(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func wave2aHTMLToMD(frag, baseURL string, htmlToMD func(frag, base string) (string, []string)) (string, []string) {
	trimmed := strings.TrimSpace(frag)
	if trimmed == "" {
		return "", nil
	}
	if !strings.Contains(trimmed, "<") {
		return SanitizeSchemaPlainField(trimmed, 8000), nil
	}
	if htmlToMD != nil {
		return htmlToMD(trimmed, baseURL)
	}
	ext := ExtractHTMLDocumentFull("<!doctype html><html><body>"+trimmed+"</body></html>", FullExtractOptions{
		BaseURL:         baseURL,
		OnlyMainContent: false,
		IncludeImages:   true,
		IsFragment:      true,
	})
	return ext.Markdown, ext.Links
}

func wave2aPlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(jsonScalarToString(v), maxLen)
}

func wave2aIntPtr(n int) *int {
	v := n
	return &v
}

// siteSearchWidgetDSLV2AdapterIDs maps the legacy site-search widget jsonMode names to the adapter whose
// dslV2 twin route now formats them.
var siteSearchWidgetDSLV2AdapterIDs = map[string]string{
	"algolia_search":       "algolia",
	"searchspring_search":  "searchspring",
	"constructor_io":       "constructor-io",
	"bloomreach_discovery": "bloomreach-discovery",
	"klevu":                "klevu",
	"coveo":                "coveo",
}

// formatWave2aJSONMode dispatches Wave 2A jsonMode twin formatters.
func formatWave2aJSONMode(mode string, rawBytes []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if mode == "" || !isWave2aOr2bJSONMode(mode) || len(rawBytes) == 0 || len(rawBytes) > wave2aMaxJSONBytes {
		return nil, false
	}
	parsed, ok := decodeJSONWithNumbers(rawBytes)
	if !ok || parsed == nil {
		return nil, false
	}
	switch mode {
	case "algolia_search", "searchspring_search", "constructor_io", "bloomreach_discovery", "klevu", "coveo":
		// Migrated to the site-search widget adapters' dslV2 specs (PRIMITIVES-RFC P10 policy). The mode names
		// stay so the platform companion twins and packs that still say `uses: legacy/<mode>` keep working.
		return formatAdapterDSLV2CompanionJSON(siteSearchWidgetDSLV2AdapterIDs[mode], rawBytes, origURL)
	case "bazaarvoice_reviews":
		// Migrated to the bazaarvoice adapter's dslV2 spec (DSL v2 batch 2). The mode name stays so the platform
		// companion twin and packs that still say `uses: legacy/bazaarvoice_reviews` keep working.
		return formatAdapterDSLV2CompanionJSON("bazaarvoice", rawBytes, origURL)
	case "powerreviews_reviews":
		// Migrated to the powerreviews adapter's dslV2 spec (DSL v2 batch 2); the mode name stays for the platform
		// companion twin and packs that still say `uses: legacy/powerreviews_reviews`.
		return formatAdapterDSLV2CompanionJSON("powerreviews", rawBytes, origURL)
	case "yotpo_reviews":
		// Migrated to the yotpo adapter's dslV2 spec (DSL v2 batch 2); the mode name stays for the platform
		// companion twin and packs that still say `uses: legacy/yotpo_reviews`.
		return formatAdapterDSLV2CompanionJSON("yotpo", rawBytes, origURL)
	case "stockist_locations":
		return formatAdapterDSLV2CompanionJSON("stockist", rawBytes, origURL)
	case "storemapper_locations":
		return formatAdapterDSLV2CompanionJSON("storemapper", rawBytes, origURL)
	case "storerocket_locations":
		return formatAdapterDSLV2CompanionJSON("storerocket", rawBytes, origURL)
	case "yext_locator":
		// Migrated to the yext-locator adapter's dslV2 spec (PRIMITIVES-RFC P6). The mode name stays so the
		// platform companion twin and packs that still say `uses: legacy/yext_locator` keep working.
		return formatAdapterDSLV2CompanionJSON("yext-locator", rawBytes, origURL)
	case "khoros_message":
		// DSL v2 batch 25: the four khoros-lithium twin routes inherit one shared pure-data dslV2 spec (P35).
		return formatAdapterDSLV2CompanionJSON("khoros-lithium", rawBytes, origURL)
	case "statuspage_v2":
		// DSL v2 batch 28: Atlassian Statuspage uses pure-data dslV2 (`SectionSpec.limitVar`).
		return formatAdapterDSLV2CompanionJSON("atlassian-statuspage", rawBytes, origURL)
	case "status_page_pack":
		// DSL v2 batch 28: both status-page-pack twin routes and the platform twin (`json:status_page_pack`) share one pure-data dslV2 spec.
		return formatAdapterDSLV2CompanionJSON("status-page-pack", rawBytes, origURL)
	case "stamped_loox_junip_reviews":
		// DSL v2 batch 28: the three stamped-loox-junip twin routes share one pure-data dslV2 spec.
		return formatAdapterDSLV2CompanionJSON("stamped-loox-junip", rawBytes, origURL)
	case "vanilla_forums":
		// DSL v2 batch 28: the three vanilla-forums twin routes share one pure-data dslV2 spec.
		return formatAdapterDSLV2CompanionJSON("vanilla-forums", rawBytes, origURL)
	case "aem_model":
		return formatAEMModelJSON(parsed, origURL, nil)
	case "arc_xp_ans":
		// DSL v2 batch 29: the arc-xp twin route, platform twin (`json:arc_xp_ans`), and `arc_xp_html` inline bridge share one pure-data dslV2 spec.
		return formatAdapterDSLV2CompanionJSON("arc-xp", rawBytes, origURL)
	case "changelog_roadmap_json":
		// DSL v2 batch 29: changelog-roadmap-pack uses pure-data dslV2.
		return formatAdapterDSLV2CompanionJSON("changelog-roadmap-pack", rawBytes, origURL)
	case "dealer_locator_pack":
		// DSL v2 batch 29: dealer-locator-pack and the platform twin (`json:dealer_locator_pack`) share one pure-data dslV2 spec.
		return formatAdapterDSLV2CompanionJSON("dealer-locator-pack", rawBytes, origURL)
	case "trailforks_api_json":
		// DSL v2 batch 29: both trailforks-mtb-project twin routes share one pure-data dslV2 spec.
		return formatAdapterDSLV2CompanionJSON("trailforks-mtb-project", rawBytes, origURL)
	case "hubspot_hubdb_json":
		// DSL v2 batch 37: both hubspot-cms HubDB twin routes and the platform twin (`json:hubspot_hubdb_json`) share one pure-data dslV2 spec.
		return formatAdapterDSLV2CompanionJSON("hubspot-cms", rawBytes, origURL)
	case "townnews_blox_json":
		// DSL v2 batch 25: the BLOX twin route uses pure-data dslV2 (`urlSlugTitle`).
		return formatAdapterDSLV2CompanionJSON("townnews-blox", rawBytes, origURL)
	case "confluence_public":
		// Migrated to the confluence-public adapter's dslV2 spec (PRIMITIVES-RFC P3). The mode name stays so packs
		// and manifests that still say `uses: legacy/confluence_public` (the frozen pack baseline) validate.
		return formatAdapterDSLV2CompanionJSON("confluence-public", rawBytes, origURL)
	case "okendo_reviews":
		// Migrated to the okendo adapter's dslV2 spec (DSL v2 batch 2). The mode name stays in isWave2bJSONMode so
		// packs that still say `uses: legacy/okendo_reviews` keep validating and formatting.
		return formatAdapterDSLV2CompanionJSON("okendo", rawBytes, origURL)
	case "judgeme_reviews":
		// Migrated to the judge-me adapter's dslV2 spec (HTML selection over a JSON string field,
		// `source.json.htmlFragments`). The mode name stays so packs that still say `uses: legacy/judgeme_reviews`
		// keep working.
		return formatAdapterDSLV2CompanionJSON("judge-me", rawBytes, origURL)
	case "headless_cms_doc":
		// DSL v2 batch 19: the six headless-cms-delivery twin routes share one pure-data dslV2 spec. The mode name
		// stays for the platform twin (`json:headless_cms_doc`) and packs that still say `uses: legacy/headless_cms_doc`.
		return formatAdapterDSLV2CompanionJSON("headless-cms-delivery", rawBytes, origURL)
	case "small_search":
		// DSL v2 batch 20: the four small-search twin routes inherit one shared pure-data dslV2 spec (PRIMITIVES-RFC
		// P35). The mode name stays for the platform twin (`json:small_search`) and packs that still say
		// `uses: legacy/small_search`.
		return formatAdapterDSLV2CompanionJSON("small-search", rawBytes, origURL)
	case "bike_index_json":
		// DSL v2 batch 22: the three bike-index twin routes inherit one shared pure-data dslV2 spec (P35). The mode
		// name stays for packs that still say `uses: legacy/bike_index_json`.
		return formatAdapterDSLV2CompanionJSON("bike-index", rawBytes, origURL)
	default:
		return formatWave2bJSONMode(mode, parsed, params, origURL)
	}
}

// FormatWave2aJSONPublic exposes Wave 2A jsonMode formatting for companion twin pipelines.
func FormatWave2aJSONPublic(mode string, rawBytes []byte, origURL string, htmlToMD func(frag, base string) (string, []string)) (*DeclarativeFormattedDoc, bool) {
	if mode == "" || len(rawBytes) == 0 || len(rawBytes) > wave2aMaxJSONBytes {
		return nil, false
	}
	if mode == "changelog_beamer_html" {
		return formatChangelogBeamerHTML(rawBytes, origURL, htmlToMD)
	}
	if IsRound2JSONMode(mode) {
		return FormatRound2JSONDoc(mode, rawBytes, nil, origURL)
	}
	if IsWave3StoreAddonsJSONMode(mode) {
		return FormatWave3StoreAddonsJSONDoc(mode, rawBytes, nil, origURL)
	}
	if !isWave2aOr2bJSONMode(mode) {
		return nil, false
	}
	parsed, ok := decodeJSONWithNumbers(rawBytes)
	if !ok || parsed == nil {
		return nil, false
	}
	switch mode {
	case "aem_model":
		return formatAEMModelJSON(parsed, origURL, htmlToMD)
	default:
		return formatWave2aJSONMode(mode, rawBytes, nil, origURL)
	}
}

func effectiveRouteDSLV2Spec(m *DeclarativeAdapterManifest, i int) *dsl.Spec {
	if spec := m.Routes[i].DSLV2.Spec(); spec != nil {
		return spec
	}
	if m.Routes[i].Uses == "" {
		return m.DSLV2.Spec()
	}
	return nil
}

// formatAdapterDSLV2XMLRoute runs the first `dslV2` twin route of a registered adapter whose spec reads an XML
// source. Legacy XML mode names kept for migrated routes use it when the adapter's first dslV2 route reads another
// format (dblp: the JSON search API route comes before the record XML route).
func formatAdapterDSLV2XMLRoute(adapterID string, rawBytes []byte, origURL string) (*DeclarativeFormattedDoc, bool) {
	return formatAdapterDSLV2XMLRouteParams(adapterID, rawBytes, origURL, nil)
}

func formatAdapterDSLV2XMLRouteParams(adapterID string, rawBytes []byte, origURL string, params map[string]string) (*DeclarativeFormattedDoc, bool) {
	reg := loadRegistry()
	if reg == nil || reg.byID == nil {
		return nil, false
	}
	m := reg.byID[adapterID]
	if m == nil {
		return nil, false
	}
	if len(params) == 0 && origURL != "" {
		if tm, ok := ResolveDeclarativeTwin(origURL); ok && tm != nil && tm.AdapterID == adapterID {
			params = tm.params
		}
	}
	for i := range m.Routes {
		if spec := effectiveRouteDSLV2Spec(m, i); spec != nil && spec.Source.Kind == "xml" {
			return formatDSLV2TwinRouteGo(*spec, string(rawBytes), origURL, params)
		}
	}
	return nil, false
}

// formatAdapterDSLV2DelimitedRouteParams runs the first `dslV2` twin route of a registered adapter whose spec reads a
// delimited (CSV/TSV/RDB) source, forwarding route params (or resolving them from origURL when params is nil).
func formatAdapterDSLV2DelimitedRouteParams(adapterID string, rawBody, origURL string, params map[string]string) (*DeclarativeFormattedDoc, bool) {
	reg := loadRegistry()
	if reg == nil || reg.byID == nil {
		return nil, false
	}
	m := reg.byID[adapterID]
	if m == nil {
		return nil, false
	}
	if len(params) == 0 && origURL != "" {
		if tm, ok := ResolveDeclarativeTwin(origURL); ok && tm != nil && tm.AdapterID == adapterID {
			params = tm.params
		}
	}
	for i := range m.Routes {
		if spec := effectiveRouteDSLV2Spec(m, i); spec != nil && spec.Source.Kind == "delimited" {
			return formatDSLV2TwinRouteGo(*spec, rawBody, origURL, params)
		}
	}
	return nil, false
}

// formatAdapterDSLV2HostRouteJSON runs the first `dslV2` twin route of a registered adapter whose match lists
// host. Legacy mode names kept for migrated routes use it when the adapter's first dslV2 route serves another host.
func formatAdapterDSLV2HostRouteJSON(adapterID, host string, rawBytes []byte, origURL string) (*DeclarativeFormattedDoc, bool) {
	reg := loadRegistry()
	if reg == nil || reg.byID == nil {
		return nil, false
	}
	m := reg.byID[adapterID]
	if m == nil {
		return nil, false
	}
	for i := range m.Routes {
		spec := effectiveRouteDSLV2Spec(m, i)
		if spec == nil || (spec.Source.Kind != "" && spec.Source.Kind != "json") {
			continue
		}
		for _, h := range m.Routes[i].Match.Hosts {
			if strings.EqualFold(h, host) {
				return formatDSLV2TwinRouteGo(*spec, string(rawBytes), origURL, nil)
			}
		}
	}
	return nil, false
}

// FormatAdapterDSLV2Twin runs a registered adapter's pure-data `dslV2` twin spec against rawBody and origURL.
// Legacy commerceMode wrappers in internal/catalog delegate migrated modes here so callers that invoke
// FormatWave2aCommerceMode / FormatWave2bCommerceMode / FormatBigCommerceXMLSitemap directly share the single
// manifest dslV2 source of truth.
func FormatAdapterDSLV2Twin(adapterID, rawBody, origURL string) (*DeclarativeFormattedDoc, bool) {
	reg := loadRegistry()
	if reg == nil || reg.byID == nil {
		return nil, false
	}
	m := reg.byID[adapterID]
	if m == nil {
		return nil, false
	}
	var params map[string]string
	if origURL != "" {
		if tm, ok := ResolveDeclarativeTwin(origURL); ok && tm != nil && tm.AdapterID == adapterID {
			if spec := tm.route.DSLV2.Spec(); spec != nil {
				return formatDSLV2TwinRouteGo(*spec, rawBody, origURL, tm.params)
			}
			if tm.route.Uses == "" {
				if spec := m.DSLV2.Spec(); spec != nil {
					return formatDSLV2TwinRouteGo(*spec, rawBody, origURL, tm.params)
				}
			}
			params = tm.params
		}
	}
	for i := range m.Routes {
		if spec := effectiveRouteDSLV2Spec(m, i); spec != nil {
			if doc, ok := formatDSLV2TwinRouteGo(*spec, rawBody, origURL, params); ok && doc != nil {
				return doc, true
			}
		}
	}
	return nil, false
}

// formatAdapterDSLV2CompanionJSON runs the first `dslV2` twin route of a registered adapter. Platform
// companion modes (and the WASM format_wave2a_json entry) use it so they share one DSL spec with the
// adapter's own routes instead of a duplicate Go formatter.
func formatAdapterDSLV2CompanionJSON(adapterID string, rawBytes []byte, origURL string) (*DeclarativeFormattedDoc, bool) {
	return formatAdapterDSLV2CompanionJSONParams(adapterID, rawBytes, origURL, nil)
}

// formatAdapterDSLV2CompanionJSONParams is formatAdapterDSLV2CompanionJSON with the route params the spec's
// templates may read (paylocity_feed: the board `guid`).
func formatAdapterDSLV2CompanionJSONParams(adapterID string, rawBytes []byte, origURL string, params map[string]string) (*DeclarativeFormattedDoc, bool) {
	reg := loadRegistry()
	if reg == nil || reg.byID == nil {
		return nil, false
	}
	m := reg.byID[adapterID]
	if m == nil {
		return nil, false
	}
	for i := range m.Routes {
		if spec := effectiveRouteDSLV2Spec(m, i); spec != nil && (spec.Source.Kind == "" || spec.Source.Kind == "json") {
			return formatDSLV2TwinRouteGo(*spec, string(rawBytes), origURL, params)
		}
	}
	return nil, false
}

// formatAdapterDSLV2PickRouteJSON runs the first `dslV2` twin route of a registered adapter that pick accepts, with
// the route params the spec's templates may read. Legacy mode names kept for migrated routes use it when the adapter
// has several dslV2 routes with different specs (smb-ats-full: the Manatal routes come before the Freshteam / Zoho
// route).
func formatAdapterDSLV2PickRouteJSON(adapterID string, pick func(*DeclarativeRouteSpec) bool, rawBytes []byte, origURL string, params map[string]string) (*DeclarativeFormattedDoc, bool) {
	reg := loadRegistry()
	if reg == nil || reg.byID == nil {
		return nil, false
	}
	m := reg.byID[adapterID]
	if m == nil {
		return nil, false
	}
	for i := range m.Routes {
		spec := effectiveRouteDSLV2Spec(m, i)
		if spec == nil || !pick(&m.Routes[i]) {
			continue
		}
		return formatDSLV2TwinRouteGo(*spec, string(rawBytes), origURL, params)
	}
	return nil, false
}

// dslV2RouteHasTwinID picks the route whose twin `id` is id.
func dslV2RouteHasTwinID(id string) func(*DeclarativeRouteSpec) bool {
	return func(r *DeclarativeRouteSpec) bool { return r.Twin.ID == id }
}

// dslV2RouteHasPathEquals picks the route whose `match.pathEquals` lists path.
func dslV2RouteHasPathEquals(path string) func(*DeclarativeRouteSpec) bool {
	return func(r *DeclarativeRouteSpec) bool { return slices.Contains(r.Match.PathEquals, path) }
}

// formatAdapterDSLV2AnyRouteJSON runs a registered adapter's `dslV2` twin routes in order and returns the first one
// that formats the payload. Legacy mode names that accepted several payload shapes use it when the adapter split
// those shapes across routes (endoflife-date: the v1 API object route and the `/api/*.json` root-array route).
func formatAdapterDSLV2AnyRouteJSON(adapterID string, rawBytes []byte, origURL string) (*DeclarativeFormattedDoc, bool) {
	reg := loadRegistry()
	if reg == nil || reg.byID == nil {
		return nil, false
	}
	m := reg.byID[adapterID]
	if m == nil {
		return nil, false
	}
	for i := range m.Routes {
		if spec := effectiveRouteDSLV2Spec(m, i); spec != nil {
			if doc, ok := formatDSLV2TwinRouteGo(*spec, string(rawBytes), origURL, nil); ok {
				return doc, true
			}
		}
	}
	return nil, false
}

// formatAdapterDSLV2CompanionText runs a migrated text/CSV legacy mode through the adapter's dslV2 twin route. With
// pathEquals set it picks the dslV2 route whose `match.pathEquals` lists that path (adapters with several dslV2
// routes); otherwise the first dslV2 route.
func formatAdapterDSLV2CompanionText(adapterID, pathEquals, rawBody, origURL string) (*DeclarativeFormattedDoc, bool) {
	reg := loadRegistry()
	if reg == nil || reg.byID == nil {
		return nil, false
	}
	m := reg.byID[adapterID]
	if m == nil {
		return nil, false
	}
	for i := range m.Routes {
		spec := effectiveRouteDSLV2Spec(m, i)
		if spec == nil {
			continue
		}
		if pathEquals != "" && !slices.Contains(m.Routes[i].Match.PathEquals, pathEquals) {
			continue
		}
		return formatDSLV2TwinRouteGo(*spec, rawBody, origURL, nil)
	}
	return nil, false
}

func hasAEMSlingMarkers(obj map[string]any) bool {
	if obj == nil {
		return false
	}
	for _, k := range []string{":type", ":items", ":itemsOrder", "jcr:primaryType", "jcr:content", "cq:template", "sling:resourceType"} {
		if _, ok := obj[k]; ok {
			return true
		}
	}
	return false
}

func formatAEMModelJSON(parsed any, origURL string, htmlToMD func(frag, base string) (string, []string)) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || !hasAEMSlingMarkers(obj) {
		return nil, false
	}
	target := obj
	if jc, okJC := obj["jcr:content"].(map[string]any); okJC {
		target = jc
	}

	title := firstNonEmptyWave2a(
		wave2aPlain(target["title"], 350),
		wave2aPlain(target["jcr:title"], 350),
		wave2aPlain(target["pageTitle"], 350),
		wave2aPlain(obj["title"], 350),
		wave2aPlain(obj["jcr:title"], 350),
	)
	desc := firstNonEmptyWave2a(
		wave2aPlain(target["description"], 600),
		wave2aPlain(target["jcr:description"], 600),
	)
	pubTime := firstNonEmptyWave2a(
		normalizeISODateWave2a(jsonScalarToString(target["cq:lastModified"])),
		normalizeISODateWave2a(jsonScalarToString(target["jcr:created"])),
	)

	var bodyParts []string
	var recs []map[string]any
	var links []string
	nodesVisited := 0
	totalComponents := 0

	var walkSling func(node map[string]any, depth int)
	walkSling = func(node map[string]any, depth int) {
		if node == nil || depth > aemMaxWalkDepth || nodesVisited >= aemMaxWalkNodes {
			return
		}
		nodesVisited++
		resType := firstNonEmptyWave2a(wave2aPlain(node[":type"], 160), wave2aPlain(node["sling:resourceType"], 160))
		heading := firstNonEmptyWave2a(wave2aPlain(node["heading"], 240), wave2aPlain(node["jcr:title"], 240))
		if depth > 0 && heading != "" && heading != title {
			bodyParts = append(bodyParts, "## "+escapeDeclMarkdownBrackets(heading))
		}
		if txt := jsonScalarToString(node["text"]); strings.TrimSpace(txt) != "" {
			if isRich, okRich := node["isRichText"].(bool); (okRich && isRich) || strings.Contains(txt, "<") {
				mdFrag, lks := wave2aHTMLToMD(txt, origURL, htmlToMD)
				if mdFrag != "" {
					bodyParts = append(bodyParts, mdFrag)
				}
				links = append(links, lks...)
			} else {
				cleanTxt := SanitizeSchemaPlainField(txt, 8000)
				if cleanTxt != "" {
					bodyParts = append(bodyParts, cleanTxt)
				}
			}
		}
		if lk := SanitizeSchemaHTTPSURL(firstNonEmptyWave2a(wave2aPlain(node["linkURL"], 400), wave2aPlain(node["actionLink"], 400)), origURL); lk != "" {
			links = append(links, lk)
		}
		if resType != "" {
			totalComponents++
			if len(recs) < maxWave2aExtractRecords {
				rec := map[string]any{"component": resType}
				if heading != "" {
					rec["heading"] = heading
				}
				recs = append(recs, rec)
			}
		}

		// Walk ordered `:items` first if present
		if itemsMap, okIM := node[":items"].(map[string]any); okIM {
			var order []string
			seen := make(map[string]bool)
			if ordArr, okOrd := node[":itemsOrder"].([]any); okOrd {
				for _, ro := range ordArr {
					if k, okK := ro.(string); okK && !seen[k] {
						seen[k] = true
						order = append(order, k)
					}
				}
			}
			var rest []string
			for k := range itemsMap {
				if !seen[k] {
					rest = append(rest, k)
				}
			}
			sort.Strings(rest)
			order = append(order, rest...)
			for _, k := range order {
				if child, okC := itemsMap[k].(map[string]any); okC {
					walkSling(child, depth+1)
				}
			}
		}
		// Walk direct child JCR component maps (for `.infinity.json`)
		var childKeys []string
		for k, v := range node {
			if k == ":items" || strings.HasPrefix(k, ":") {
				continue
			}
			if _, isMap := v.(map[string]any); isMap {
				childKeys = append(childKeys, k)
			}
		}
		sort.Strings(childKeys)
		for _, k := range childKeys {
			if child, okC := node[k].(map[string]any); okC {
				walkSling(child, depth+1)
			}
		}
	}

	walkSling(target, 0)
	if title == "" && len(bodyParts) == 0 {
		return nil, false
	}
	if title == "" {
		title = ExtractSlugTitleFromURL(origURL)
	}
	var blocks []string
	if title != "" {
		blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	}
	if desc != "" {
		blocks = append(blocks, desc)
	}
	blocks = append(blocks, bodyParts...)
	outDoc := &DeclarativeFormattedDoc{
		Title:         title,
		Description:   desc,
		PublishedTime: pubTime,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       recs,
	}
	if totalComponents > len(recs) {
		outDoc.Truncated = wave2aBoolPtr(true)
		outDoc.Total = wave2aIntPtr(totalComponents)
		outDoc.Returned = wave2aIntPtr(len(recs))
	}
	return outDoc, true
}

func runWave2aHTMLMode(mode string, ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	if ctx == nil || ctx.rawHTML == "" {
		return nil
	}
	slice := ctx.rawHTML
	if len(slice) > 150_000 {
		slice = slice[:150_000]
	}

	switch mode {
	case "arc_xp_html":
		if idx := strings.Index(ctx.rawHTML, "Fusion.globalContent"); idx >= 0 {
			tail := ctx.rawHTML[idx:]
			if braceRel := strings.IndexByte(tail, '{'); braceRel >= 0 && braceRel <= 64 {
				if rawJSON, _, ok := ExtractBalancedJSONAt(tail, braceRel, 512*1024); ok {
					if doc, okF := formatAdapterDSLV2CompanionJSON("arc-xp", []byte(rawJSON), ctx.baseURL); okF && doc != nil {
						return &DeclarativePostFetchResult{
							ExtractorID:   extractorID,
							Title:         doc.Title,
							Description:   doc.Description,
							Author:        doc.Author,
							PublishedTime: doc.PublishedTime,
							Markdown:      doc.Markdown,
							Links:         doc.Links,
							Records:       doc.Records,
						}
					}
				}
			}
		}
		if !strings.Contains(slice, "Fusion.contextPath") &&
			!strings.Contains(slice, "Fusion.layout") &&
			!strings.Contains(slice, "fusion-metadata") &&
			!strings.Contains(slice, "/pf/resources/") &&
			!strings.Contains(slice, "arcpublishing.com/pf/") &&
			!strings.Contains(slice, "arcpublishing.com/resizer/") {
			return nil
		}
		return extractWave2aSchemaFallbackHTML(ctx, extractorID, []string{"NewsArticle", "Article"})

	case "statuspage_html":
		if !strings.Contains(slice, "cdn.statuspage.io") &&
			!strings.Contains(slice, "statuspage.io/assets/") &&
			!strings.Contains(slice, "statuspage.io/api/v2/") &&
			!strings.Contains(slice, "sp-container") &&
			!strings.Contains(slice, "component-inner-container") &&
			!strings.Contains(slice, "Powered by Statuspage") &&
			!strings.Contains(slice, "data-component-id") {
			return nil
		}
		doc := ParseHTMLDoc(ctx.rawHTML, 512*1024)
		status := SanitizeSchemaPlainField(doc.Text(".page-status .status"), 200)
		allComps := doc.Select(".component-inner-container", 200)
		var compRows [][]string
		var recs []map[string]any
		truncated := false
		for _, comp := range allComps {
			cname := SanitizeSchemaPlainField(comp.Text(".name"), 160)
			if cname == "" {
				continue
			}
			if len(recs) >= maxWave2aExtractRecords {
				truncated = true
				break
			}
			cstat := SanitizeSchemaPlainField(comp.Text(".component-status"), 120)
			if cstat == "" {
				if attrStat, okAS := comp.Attr("data-component-status"); okAS {
					cstat = SanitizeSchemaPlainField(attrStat, 120)
				}
			}
			if cstat != "" {
				compRows = append(compRows, []string{cname, cstat})
			} else {
				compRows = append(compRows, []string{cname, "-"})
			}
			rec := map[string]any{"type": "component", "name": cname}
			if cid, okID := comp.Attr("data-component-id"); okID {
				if cleanID := SanitizeSchemaPlainField(cid, 64); cleanID != "" {
					rec["id"] = cleanID
				}
			}
			if cstat != "" {
				rec["status"] = cstat
			}
			recs = append(recs, rec)
		}
		if status == "" && len(compRows) == 0 {
			return nil
		}
		title := SanitizeSchemaPlainField(firstNonEmptyWave2a(
			doc.Text(".page-name"),
			doc.Text("h1"),
			doc.AttrOf(`meta[property="og:site_name"]`, "content"),
			doc.Text("title"),
			ExtractSlugTitleFromURL(ctx.baseURL),
		), 240)
		var mdParts []string
		if title != "" {
			mdParts = append(mdParts, "# "+escapeDeclMarkdownBrackets(title))
		}
		if status != "" {
			mdParts = append(mdParts, "- **Status**: "+escapeDeclMarkdownBrackets(status))
		}
		if len(compRows) > 0 {
			mdParts = append(mdParts, formatDeclarativeGFMTable([]string{"Component", "Status"}, compRows))
		}
		res := &DeclarativePostFetchResult{
			ExtractorID: extractorID,
			Title:       title,
			Description: status,
			Markdown:    strings.Join(mdParts, "\n\n"),
			Records:     recs,
		}
		if len(recs) > 0 {
			totalComps := len(allComps)
			if totalComps < len(recs) {
				totalComps = len(recs)
			}
			res.Total = wave2aIntPtr(totalComps)
			res.Returned = wave2aIntPtr(len(recs))
			if truncated {
				res.Truncated = wave2aBoolPtr(true)
			}
		}
		return res

	case "townnews_blox_html":
		if !strings.Contains(slice, "cdn.bloxcms.com") &&
			!strings.Contains(slice, "bloxcms.com/shared-content/") &&
			!strings.Contains(slice, "bloxcms.com/content/") &&
			!strings.Contains(slice, "tncms-") &&
			!strings.Contains(slice, "TN.Asset") {
			return nil
		}
		return extractWave2aSchemaFallbackHTML(ctx, extractorID, []string{"NewsArticle", "Article"})

	default:
		return nil
	}
}

func extractWave2aSchemaFallbackHTML(ctx *htmlExtractContextDeclHTML, extractorID string, wantTypes []string) *DeclarativePostFetchResult {
	ldObjs := ExtractJSONLDObjects(ctx.rawHTML, 50)
	for _, ld := range ldObjs {
		t := strings.ToLower(jsonScalarToString(ld["@type"]))
		for _, want := range wantTypes {
			if strings.Contains(t, strings.ToLower(want)) {
				name := firstNonEmptyWave2a(wave2aPlain(ld["headline"], 350), wave2aPlain(ld["name"], 350))
				desc := wave2aPlain(ld["description"], 1000)
				author := wave2aPlain(ld["author"], 200)
				if author == "" {
					if am, okAM := ld["author"].(map[string]any); okAM {
						author = wave2aPlain(am["name"], 200)
					} else if aa, okAA := ld["author"].([]any); okAA && len(aa) > 0 {
						var names []string
						for _, el := range aa {
							if s := wave2aPlain(el, 120); s != "" {
								names = append(names, s)
							} else if am, okAM := el.(map[string]any); okAM {
								if s2 := wave2aPlain(am["name"], 120); s2 != "" {
									names = append(names, s2)
								}
							}
						}
						author = strings.Join(names, ", ")
					}
				}
				pubDate := normalizeISODateWave2a(wave2aPlain(ld["datePublished"], 64))
				artBody := wave2aPlain(ld["articleBody"], 8000)
				if name != "" {
					if curMD := ctx.getMD(); strings.TrimSpace(curMD) != "" {
						return &DeclarativePostFetchResult{
							ExtractorID:   extractorID,
							Title:         name,
							Description:   desc,
							Author:        author,
							PublishedTime: pubDate,
							Markdown:      curMD,
						}
					}
					var parts []string
					parts = append(parts, "# "+escapeDeclMarkdownBrackets(name))
					var meta []string
					if author != "" {
						meta = append(meta, "- **By**: "+escapeDeclMarkdownBrackets(author))
					}
					if pubDate != "" {
						meta = append(meta, "- **Published**: "+pubDate)
					}
					if len(meta) > 0 {
						parts = append(parts, strings.Join(meta, "\n"))
					}
					if desc != "" {
						parts = append(parts, desc)
					}
					if artBody != "" {
						parts = append(parts, artBody)
					}
					return &DeclarativePostFetchResult{
						ExtractorID:   extractorID,
						Title:         name,
						Description:   desc,
						Author:        author,
						PublishedTime: pubDate,
						Markdown:      strings.Join(parts, "\n\n"),
					}
				}
			}
		}
	}
	return extractWave2aGenericHTMLFallback(ctx, extractorID)
}

func extractWave2aGenericHTMLFallback(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	if _, err := url.Parse(ctx.baseURL); err != nil {
		return nil
	}
	if curMD := ctx.getMD(); strings.TrimSpace(curMD) != "" {
		return &DeclarativePostFetchResult{
			ExtractorID: extractorID,
			Markdown:    curMD,
		}
	}
	doc := ParseHTMLDoc(ctx.rawHTML, 512*1024)
	title := SanitizeSchemaPlainField(firstNonEmptyWave2a(
		doc.Text("h1"),
		doc.AttrOf(`meta[property="og:site_name"]`, "content"),
		doc.Text("title"),
		ExtractSlugTitleFromURL(ctx.baseURL),
	), 350)
	bodyText := SanitizeSchemaPlainField(firstNonEmptyWave2a(doc.Text("main"), doc.Text("article"), doc.Text("body")), 8000)
	if title == "" && bodyText == "" {
		return nil
	}
	md := ""
	if title != "" {
		md = "# " + escapeDeclMarkdownBrackets(title)
	}
	if bodyText != "" {
		if md != "" {
			md += "\n\n"
		}
		md += bodyText
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    md,
	}
}

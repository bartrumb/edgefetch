package extract

import (
	"net/url"
	"strings"
)

// registerBuiltinHTMLModesWave3Schema registers this file's HTML modes; called once by ensureBuiltinHTMLModesRegistered.
func registerBuiltinHTMLModesWave3Schema() {
	registerDSLV2DispatchHTMLModes(map[string]string{
		"schema_localbusiness_html": "schema-localbusiness",
		"schema_vehicle_html":       "schema-vehicle",
		"schema_dataset_html":       "schema-dataset",
		"schema_medical_html":       "schema-medical",
		"schema_faq_howto_html":     "schema-faq-howto",
	})
	// Ticketing sites have their own adapters. The mode keeps refusing their hosts for packs that still name it.
	registerExternalHTMLModeLazyBuiltin("schema_event_html", func(rawHTML, baseURL string, getCurrentMD func() string, extractorID string) *DeclarativePostFetchResult {
		if builtInHTMLRouteExcludesHost("schema-event", baseURL) {
			return nil
		}
		return dispatchLegacyHTMLModeToDSLV2("schema-event", rawHTML, baseURL, getCurrentMD, extractorID)
	})
}

// builtInHTMLRouteExcludesHost reports whether an htmlRoute of the built-in adapter lists baseURL's host in
// `match.excludeHosts`.
func builtInHTMLRouteExcludesHost(adapterID, baseURL string) bool {
	m := LookupBuiltInManifest(adapterID)
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if m == nil || err != nil {
		return false
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	for _, hr := range m.HTMLRoutes {
		for _, pattern := range hr.Match.ExcludeHosts {
			if matchesHostPatternLinearGo(host, pattern) {
				return true
			}
		}
	}
	return false
}

// ── Shared JSON-LD Graph & Field Helpers ────────────────────────────────────────────────────────

// ── #234 schema-recipe ──────────────────────────────────────────────────────────────────────────

// ── #237 schema-vehicle ─────────────────────────────────────────────────────────────────────────

// ── #238 schema-faq-howto ───────────────────────────────────────────────────────────────────────

// ── #239 schema-dataset ─────────────────────────────────────────────────────────────────────────

// ── #240 schema-software-app ────────────────────────────────────────────────────────────────────

// ── #241 schema-medical ─────────────────────────────────────────────────────────────────────────

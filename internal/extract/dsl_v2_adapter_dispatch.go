package extract

import (
	"net/url"
	"strings"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/extract/dsl"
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

func normalizeISODate(raw string) string {
	s := SanitizeSchemaPlainField(raw, 64)
	if s == "" {
		return ""
	}
	if _, ok := commonMatchISODatePrefix(s, false); ok {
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

func newBool(b bool) *bool {
	v := b
	return &v
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func convertHTMLFragment(frag, baseURL string, htmlToMD func(frag, base string) (string, []string)) (string, []string) {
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

func newInt(n int) *int {
	v := n
	return &v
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

// FormatAdapterDSLV2Twin formats an API answer with a built-in adapter's rules.
func FormatAdapterDSLV2Twin(adapterID, rawBody, origURL string) (*DeclarativeFormattedDoc, bool) {
	return FormatAdapterDSLV2TwinWithFetchURL(adapterID, rawBody, origURL, "")
}

// FormatAdapterDSLV2TwinWithFetchURL runs a registered adapter's pure-data `dslV2` twin spec against rawBody,
// origURL, and an explicit twin fetchURL (bound to `{twinFetchUrl}` when non-empty, defaulting to the resolved twin's FetchURL).
func FormatAdapterDSLV2TwinWithFetchURL(adapterID, rawBody, origURL, fetchURL string) (*DeclarativeFormattedDoc, bool) {
	return FormatAdapterDSLV2TwinWithFetchURLAndParams(adapterID, rawBody, origURL, fetchURL, nil)
}

// FormatAdapterDSLV2TwinWithFetchURLAndParams is FormatAdapterDSLV2TwinWithFetchURL with optional caller-supplied template parameters
// (such as an explicit storefront `{currency}` override on Shopify catalog feeds).
func FormatAdapterDSLV2TwinWithFetchURLAndParams(adapterID, rawBody, origURL, fetchURL string, extraParams map[string]string) (*DeclarativeFormattedDoc, bool) {
	reg := loadRegistry()
	if reg == nil || reg.byID == nil {
		return nil, false
	}
	m := reg.byID[adapterID]
	if m == nil {
		return nil, false
	}
	m.ensureRoutes()
	mergeParams := func(base map[string]string) map[string]string {
		if len(extraParams) == 0 {
			return base
		}
		out := make(map[string]string, len(base)+len(extraParams))
		for k, v := range base {
			out[k] = v
		}
		for k, v := range extraParams {
			if v != "" {
				out[k] = v
			}
		}
		return out
	}
	var params map[string]string
	effFetch := fetchURL
	if origURL != "" {
		if tm, ok := ResolveDeclarativeTwin(origURL); ok && tm != nil && tm.AdapterID == adapterID {
			if effFetch == "" {
				effFetch = tm.FetchURL
			}
			merged := mergeParams(tm.params)
			if spec := tm.route.DSLV2.Spec(); spec != nil {
				return formatDSLV2TwinRouteWithFetch(*spec, rawBody, origURL, effFetch, merged)
			}
			if tm.route.Uses == "" {
				if spec := m.DSLV2.Spec(); spec != nil {
					return formatDSLV2TwinRouteWithFetch(*spec, rawBody, origURL, effFetch, merged)
				}
			}
			params = merged
		}
	}
	if params == nil && len(extraParams) > 0 {
		params = mergeParams(nil)
	}
	if spec := m.DSLV2.Spec(); spec != nil {
		if doc, ok := formatDSLV2TwinRouteWithFetch(*spec, rawBody, origURL, effFetch, params); ok && doc != nil {
			return doc, true
		}
	}
	for i := range m.Routes {
		if spec := effectiveRouteDSLV2Spec(m, i); spec != nil {
			if doc, ok := formatDSLV2TwinRouteWithFetch(*spec, rawBody, origURL, effFetch, params); ok && doc != nil {
				return doc, true
			}
		}
	}
	return nil, false
}

// formatWithFirstJSONRoute formats a JSON answer with the first route of an adapter that reads JSON.
func formatWithFirstJSONRoute(adapterID, body, pageURL string) (*DeclarativeFormattedDoc, bool) {
	m := LookupBuiltInManifest(adapterID)
	if m == nil {
		return nil, false
	}
	for i := range m.Routes {
		if spec := effectiveRouteDSLV2Spec(m, i); spec != nil && (spec.Source.Kind == "" || spec.Source.Kind == "json") {
			return formatDSLV2TwinRoute(*spec, body, pageURL, nil)
		}
	}
	return nil, false
}

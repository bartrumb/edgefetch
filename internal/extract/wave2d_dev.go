package extract

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"fmt"
	stdhtml "html"
	"io"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	wave2dDevMaxRecords   = 25
	wave2dDevMaxJSONBytes = 4 * 1024 * 1024
	wave2dDevMaxXMLBytes  = 4 * 1024 * 1024
	wave2dDevMaxHTMLBytes = 1024 * 1024
	wave2dDevMaxXMLTokens = 50_000
)

var (
	wave2dDevRxNotFoundTitle       = newLazyRegexp(`(?i)(?:^|\b)(?:404|410|page\s+not\s+found|not\s+found|error\s*404|we\s+couldn'?t\s+find\s+that\s+page|access\s+denied|access\s+restricted|request\s+(?:rejected|blocked)|could\s+not\s+be\s+satisfied|unauthorized|forbidden|attention\s+required|just\s+a\s+moment|human\s+verification|security\s+check|verify\s+you\s+are\s+human)(?:\b|$)`)
	wave2dDevRxMaintTitle          = newLazyRegexp(`(?i)(?:scheduled\s+maintenance|temporarily\s+unavailable|service\s+unavailable|site\s+maintenance|under\s+maintenance|502\s+bad\s+gateway|503\s+service|temporarily\s+down)`)
	wave2dDevRxErrorTitle          = newLazyRegexp(`(?i)^(?:(?:(?:401|402|403|404|410|429|500|502|503)\s+)?(?:internal\s+)?server\s+error|application\s+error|system\s+error|unexpected\s+error|error\s+page|(?:401|402|403|404|410|429|500|502|503|http\s+\d{3})\s+error|error\s+(?:401|402|403|404|410|429|500|502|503)|error)(?:\s*[|\-\x{2013}\x{2014}:]\s*.*)?$`)
	wave2dDevRxGenericTitle        = newLazyRegexp(`(?i)^(?:loading\.{0,3}|please\s+wait\.{0,3}|redirecting\.{0,3}|just\s+a\s+moment\.{0,3}|sign\s+in|log\s+in|login|deps\.dev|civitai|replicate|kaggle|repology|docs\.rs)$`)
	wave2dDevRxISODatePrefix       = newLazyRegexp(`^\d{4}-(?:0[1-9]|1[0-2])-(?:0[1-9]|[12]\d|3[01])(?:$|T\d{2}:\d{2}(?::\d{2})?(?:\.\d+)?(?:Z|[+-]\d{2}:?\d{2})?$| \d{2}:\d{2}(?::\d{2})?)`)
	wave2dDevRxVersionShape        = newLazyRegexp(`^v?(?:\d+)(?:\.\d+)*(?:[-+._][0-9A-Za-z._-]+)?$`)
	wave2dDevRxStrictSemverVersion = newLazyRegexp(`^[vV]?\d+(?:\.\d+)+(?:-([0-9A-Za-z.-]+))?(?:\+([0-9A-Za-z.-]+))?$`)
	wave2dDevRxPrerelease          = newLazyRegexp(`(?i)(?:^|[-._])(?:alpha|beta|rc|dev|pre|preview|nightly|canary|snapshot)(?:[-._0-9]|$)`)
	wave2dDevRxH1Version           = newLazyRegexp(`(?i)^(.+?)\s+v?(\d+\.\d+(?:\.\d+)*(?:[-+][0-9A-Za-z._-]+)?)$`)
)

// ── Exported Integration Entrypoints ──────────────────────────────────────────────────────────────

// IsWave2dDevJSONMode reports whether mode is handled by M4B Group A (Developer Ecosystem) JSON formatters.
func IsWave2dDevJSONMode(mode string) bool {
	switch mode {
	case "deps_dev_json",
		"libraries_io_json",
		"pubdev_json",
		"anaconda_json",
		"flathub_json",
		"snapcraft_json",
		"aur_json",
		"winget_json",
		"repology_json",
		"mcp_registry_json",
		"smithery_registry_json",
		"openapi_postman_json",
		"kaggle_json":
		return true
	default:
		return false
	}
}

// FormatWave2dDevJSONDoc formats an M4B Group A JSON twin payload into a DeclarativeFormattedDoc.
func FormatWave2dDevJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave2dDevJSONMode(mode) || len(raw) == 0 || len(raw) > wave2dDevMaxJSONBytes {
		return nil, false
	}
	payload := bytes.TrimPrefix(raw, []byte("\xEF\xBB\xBF"))
	payload = bytes.TrimSpace(payload)
	if len(payload) == 0 || (payload[0] != '{' && payload[0] != '[') {
		return nil, false
	}
	parsed, ok := decodeJSONWithNumbers(payload)
	if !ok || parsed == nil {
		return nil, false
	}

	var doc *DeclarativeFormattedDoc
	var handled bool
	switch mode {
	case "deps_dev_json":
		doc, handled = wave2dDevFormatDepsDevJSON(parsed, origURL)
	case "libraries_io_json":
		doc, handled = wave2dDevFormatLibrariesIOJSON(parsed, origURL)
	case "pubdev_json":
		doc, handled = wave2dDevFormatPubDevJSON(parsed, origURL)
	case "anaconda_json":
		doc, handled = wave2dDevFormatAnacondaJSON(parsed, origURL)
	case "flathub_json":
		doc, handled = wave2dDevFormatFlathubJSON(parsed, origURL)
	case "snapcraft_json":
		doc, handled = wave2dDevFormatSnapcraftJSON(parsed, origURL)
	case "aur_json":
		doc, handled = wave2dDevFormatAURJSON(parsed, origURL)
	case "winget_json":
		doc, handled = wave2dDevFormatWingetJSON(parsed, origURL)
	case "repology_json":
		doc, handled = wave2dDevFormatRepologyJSON(parsed, origURL)
	case "mcp_registry_json":
		doc, handled = wave2dDevFormatMCPRegistryJSON(parsed, origURL)
	case "smithery_registry_json":
		doc, handled = wave2dDevFormatSmitheryRegistryJSON(parsed, origURL)
	case "openapi_postman_json":
		doc, handled = wave2dDevFormatOpenAPIPostmanJSON(parsed, origURL)
	case "kaggle_json":
		doc, handled = wave2dDevFormatKaggleJSON(parsed, origURL)
	}
	if !handled || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return wave2dDevFinalizeDoc(doc), true
}

// IsWave2dDevTextMode reports whether mode is handled by M4B Group A text/XML formatters.
func IsWave2dDevTextMode(mode string) bool {
	switch mode {
	case "javadoc_element_list_text",
		"chocolatey_xml",
		"edge_cloud_changelog_xml":
		return true
	default:
		return false
	}
}

// FormatWave2dDevTextDoc formats an M4B Group A text/XML payload into a DeclarativeFormattedDoc.
func FormatWave2dDevTextDoc(mode string, rawBody string, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave2dDevTextMode(mode) || len(rawBody) == 0 || len(rawBody) > wave2dDevMaxXMLBytes {
		return nil, false
	}
	var doc *DeclarativeFormattedDoc
	var handled bool
	switch mode {
	case "javadoc_element_list_text":
		doc, handled = wave2dDevFormatJavadocElementListText(rawBody, origURL)
	case "chocolatey_xml":
		doc, handled = wave2dDevFormatChocolateyODataXML(rawBody, origURL)
	case "edge_cloud_changelog_xml":
		doc, handled = wave2dDevFormatChangelogFeedXML(rawBody, origURL)
	}
	if !handled || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return wave2dDevFinalizeDoc(doc), true
}

// IsWave2dDevHTMLMode reports whether mode is handled by M4B Group A HTML extractors.
func IsWave2dDevHTMLMode(mode string) bool {
	switch mode {
	case "deps_dev_html",
		"docs_rs_html",
		"readthedocs_sphinx_html",
		"javadoc_dokka_html",
		"cran_html",
		"cocoapods_html",
		"chocolatey_html",
		"snapcraft_html",
		"repology_html",
		"mcp_directory_html",
		"api_docs_portal_html",
		"kaggle_html",
		"replicate_html",
		"civitai_html",
		"edge_cloud_changelog_html":
		return true
	default:
		return false
	}
}

// Wave2dDevRunHTML executes an M4B Group A post-fetch HTML extractor.
func Wave2dDevRunHTML(mode string, rawHTML string, baseURL string, extractorID string) *DeclarativePostFetchResult {
	if !IsWave2dDevHTMLMode(mode) || rawHTML == "" || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	trimmedStart := strings.TrimLeft(rawHTML, " \t\r\n")
	if trimmedStart == "" || trimmedStart[0] == '{' || trimmedStart[0] == '[' {
		return nil
	}
	if len(rawHTML) > wave2dDevMaxHTMLBytes {
		rawHTML = rawHTML[:wave2dDevMaxHTMLBytes]
	}
	if extractorID == "" {
		extractorID = wave2dDevDefaultExtractorID(mode)
	}
	trimmedBase := strings.TrimSpace(baseURL)
	u, err := url.Parse(trimmedBase)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		return nil
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")

	var out *DeclarativePostFetchResult
	switch mode {
	case "deps_dev_html":
		out = wave2dDevRunDepsDevHTML(rawHTML, trimmedBase, extractorID)
	case "docs_rs_html":
		out = wave2dDevRunDocsRsHTML(rawHTML, trimmedBase, u.Path, extractorID)
	case "readthedocs_sphinx_html":
		out = wave2dDevRunSphinxHTML(rawHTML, trimmedBase, host, extractorID)
	case "javadoc_dokka_html":
		out = wave2dDevRunJavadocDokkaHTML(rawHTML, trimmedBase, host, extractorID)
	case "cran_html":
		out = wave2dDevRunCranHTML(rawHTML, trimmedBase, extractorID)
	case "cocoapods_html":
		out = wave2dDevRunCocoaPodsHTML(rawHTML, trimmedBase, extractorID)
	case "chocolatey_html":
		out = wave2dDevRunChocolateyHTML(rawHTML, trimmedBase, extractorID)
	case "snapcraft_html":
		out = wave2dDevRunSnapcraftHTML(rawHTML, trimmedBase, extractorID)
	case "repology_html":
		out = wave2dDevRunRepologyHTML(rawHTML, trimmedBase, extractorID)
	case "mcp_directory_html":
		out = wave2dDevRunMCPDirectoryHTML(rawHTML, trimmedBase, host, extractorID)
	case "api_docs_portal_html":
		out = wave2dDevRunAPIDocsPortalHTML(rawHTML, trimmedBase, host, extractorID)
	case "kaggle_html":
		out = wave2dDevRunKaggleHTML(rawHTML, trimmedBase, extractorID)
	case "replicate_html":
		out = wave2dDevRunReplicateHTML(rawHTML, trimmedBase, extractorID)
	case "civitai_html":
		out = wave2dDevRunCivitaiHTML(rawHTML, trimmedBase, extractorID)
	case "edge_cloud_changelog_html":
		out = wave2dDevRunChangelogHTML(rawHTML, trimmedBase, extractorID)
	}
	if out == nil || strings.TrimSpace(out.Markdown) == "" {
		return nil
	}
	switch mode {
	case "readthedocs_sphinx_html", "javadoc_dokka_html", "api_docs_portal_html":
	default:
		if wave2dDevHasNegativeHTMLShell(rawHTML, trimmedBase) {
			return nil
		}
	}
	return sanitizePostFetchResultDeclHTML(out)
}

func wave2dDevDefaultExtractorID(mode string) string {
	switch mode {
	case "deps_dev_html":
		return "deps-dev"
	case "docs_rs_html":
		return "docs-rs"
	case "readthedocs_sphinx_html":
		return "readthedocs-sphinx"
	case "javadoc_dokka_html":
		return "javadoc-dokka"
	case "cran_html", "cocoapods_html":
		return "lang-registry-pack"
	case "chocolatey_html", "snapcraft_html":
		return "os-package-pack"
	case "repology_html":
		return "repology"
	case "mcp_directory_html":
		return "mcp-directories"
	case "api_docs_portal_html":
		return "api-docs-portals"
	case "kaggle_html":
		return "kaggle"
	case "replicate_html", "civitai_html":
		return "model-hub-pack"
	case "edge_cloud_changelog_html":
		return "edge-cloud-changelogs"
	default:
		return ""
	}
}

// ── Shared Helpers ──────────────────────────────────────────────────────────────────────────────

func wave2dDevIntPtr(n int) *int {
	v := n
	return &v
}

func wave2dDevBoolPtr(b bool) *bool {
	v := b
	return &v
}

func wave2dDevPlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(jsonScalarToString(v), maxLen)
}

func wave2dDevFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func wave2dDevValidHTTPS(raw string) string {
	s := strings.TrimSpace(raw)
	if isSafePublicHTTPSFeedURL(s) {
		return s
	}
	return ""
}

func wave2dDevNormalizeDate(raw string) string {
	s := SanitizeSchemaPlainField(raw, 64)
	if s == "" {
		return ""
	}
	if wave2dDevRxISODatePrefix.MatchString(s) {
		if _, err := time.Parse("2006-01-02", s[:10]); err != nil {
			return ""
		}
		return s
	}
	for _, layout := range []string{time.RFC3339, time.RFC3339Nano, time.RFC1123, time.RFC1123Z, time.RFC822, time.RFC822Z} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC().Format(time.RFC3339)
		}
	}
	return ""
}

func wave2dDevUnixToISO(v any) string {
	f, ok := jsonValueToFloat(v)
	if !ok || f <= 0 {
		return ""
	}
	sec := int64(f)
	if sec > 10_000_000_000 {
		sec = sec / 1000
	}
	if sec < 946684800 || sec > 4102444800 {
		return ""
	}
	return time.Unix(sec, 0).UTC().Format(time.RFC3339)
}

func wave2dDevLooksLikeVersion(v string) bool {
	s := strings.TrimSpace(v)
	return s != "" && len(s) <= 64 && wave2dDevRxVersionShape.MatchString(s)
}

func wave2dDevIsStrictSemverVersion(v string) bool {
	s := strings.TrimSpace(v)
	return s != "" && len(s) <= 64 && wave2dDevRxStrictSemverVersion.MatchString(s)
}

func wave2dDevIsPrerelease(v string) bool {
	s := strings.TrimSpace(v)
	if s == "" {
		return false
	}
	return wave2dDevRxPrerelease.MatchString(s)
}

func wave2dDevParseSemverCore(v string) ([]int, bool) {
	s := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(v, "v"), "V"))
	if s == "" {
		return nil, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] == '-' || s[i] == '+' {
			s = s[:i]
			break
		}
	}
	parts := strings.Split(s, ".")
	if len(parts) == 0 || len(parts) > 6 {
		return nil, false
	}
	nums := make([]int, 0, len(parts))
	for _, p := range parts {
		if p == "" {
			return nil, false
		}
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return nil, false
		}
		nums = append(nums, n)
	}
	return nums, true
}

func wave2dDevCompareVersions(a, b string) int {
	pa, okA := wave2dDevParseSemverCore(a)
	pb, okB := wave2dDevParseSemverCore(b)
	if okA && okB {
		maxL := len(pa)
		if len(pb) > maxL {
			maxL = len(pb)
		}
		for i := 0; i < maxL; i++ {
			va, vb := 0, 0
			if i < len(pa) {
				va = pa[i]
			}
			if i < len(pb) {
				vb = pb[i]
			}
			if va != vb {
				if va > vb {
					return 1
				}
				return -1
			}
		}
		preA := wave2dDevIsPrerelease(a)
		preB := wave2dDevIsPrerelease(b)
		if preA != preB {
			if !preA {
				return 1
			}
			return -1
		}
		return strings.Compare(a, b)
	}
	if okA != okB {
		if okA {
			return 1
		}
		return -1
	}
	return strings.Compare(a, b)
}

func wave2dDevPickNewestStableVersion(versions []string) string {
	bestStable := ""
	bestAny := ""
	for _, raw := range versions {
		v := SanitizeSchemaPlainField(raw, 64)
		if !wave2dDevLooksLikeVersion(v) {
			continue
		}
		if bestAny == "" || wave2dDevCompareVersions(v, bestAny) > 0 {
			bestAny = v
		}
		if !wave2dDevIsPrerelease(v) {
			if bestStable == "" || wave2dDevCompareVersions(v, bestStable) > 0 {
				bestStable = v
			}
		}
	}
	if bestStable != "" {
		return bestStable
	}
	return bestAny
}

func wave2dDevIsGenericJSONError(obj map[string]any) bool {
	if obj == nil {
		return true
	}
	if succ, ok := obj["success"].(bool); ok && !succ {
		return true
	}
	for _, k := range []string{"error", "errors", "error_code", "errorMessage", "error_message", "fault"} {
		if v, exists := obj[k]; exists && v != nil {
			switch tv := v.(type) {
			case string:
				if strings.TrimSpace(tv) != "" {
					return true
				}
			case []any:
				if len(tv) > 0 {
					return true
				}
			case map[string]any:
				if len(tv) > 0 {
					return true
				}
			case bool:
				if tv {
					return true
				}
			}
		}
	}
	if st, ok := jsonValueToFloat(obj["status"]); ok && int(st) >= 400 {
		return true
	}
	if code, ok := jsonValueToFloat(obj["code"]); ok && int(code) > 0 {
		// gRPC / Google APIs (deps.dev) and Kaggle HTTP error envelopes include integer code >= 3 + message
		if msg := strings.TrimSpace(jsonScalarToString(obj["message"])); msg != "" && (int(code) >= 400 || int(code) == 3 || int(code) == 5 || int(code) == 7 || int(code) == 16) {
			return true
		}
		if int(code) >= 400 {
			return true
		}
	}
	if dataMap, ok := obj["data"].(map[string]any); ok {
		if st, okSt := jsonValueToFloat(dataMap["status"]); okSt && int(st) >= 400 {
			return true
		}
	}
	return false
}

func wave2dDevHTMLFragmentToPlain(frag string, maxLen int) string {
	clean := strings.TrimSpace(frag)
	if clean == "" {
		return ""
	}
	if strings.IndexByte(clean, '<') < 0 {
		return SanitizeSchemaPlainField(clean, maxLen)
	}
	ext := ExtractHTMLDocumentFull("<!doctype html><html><body>"+clean+"</body></html>", FullExtractOptions{
		OnlyMainContent: false,
		IncludeImages:   false,
		IsFragment:      true,
	})
	txt := strings.TrimSpace(ext.Markdown)
	if txt == "" {
		txt = SanitizeSchemaPlainField(stdhtml.UnescapeString(stripTagsInlineLinear(clean)), maxLen)
	}
	if maxLen > 0 && len(txt) > maxLen {
		txt = sliceRunesMax(txt, maxLen)
	}
	return txt
}

func wave2dDevFinalizeDoc(doc *DeclarativeFormattedDoc) *DeclarativeFormattedDoc {
	if doc == nil {
		return nil
	}
	doc.Title = SanitizeScrapedMeta(doc.Title)
	doc.Description = SanitizeScrapedMeta(doc.Description)
	doc.Author = SanitizeScrapedMeta(doc.Author)
	doc.PublishedTime = SanitizeScrapedMeta(doc.PublishedTime)
	doc.Markdown = SanitizeScrapedMarkdown(doc.Markdown)
	if len(doc.Links) > 0 {
		filtered := make([]string, 0, len(doc.Links))
		seen := make(map[string]bool, len(doc.Links))
		for _, lk := range doc.Links {
			u := wave2dDevValidHTTPS(lk)
			if u != "" && !seen[u] {
				seen[u] = true
				filtered = append(filtered, u)
			}
		}
		doc.Links = filtered
	}
	if len(doc.Records) > wave2dDevMaxRecords {
		doc.Records = doc.Records[:wave2dDevMaxRecords]
	}
	return doc
}

func wave2dDevHostMatchesAny(host string, targets ...string) bool {
	h := strings.ToLower(strings.TrimSuffix(host, "."))
	for _, t := range targets {
		if h == t || strings.HasSuffix(h, "."+t) {
			return true
		}
	}
	return false
}

func wave2dDevHasNegativeHTMLShell(rawHTML string, baseURL string) bool {
	if strings.TrimSpace(rawHTML) == "" || strings.IndexByte(rawHTML, '>') < 0 {
		return true
	}
	probe := rawHTML
	if len(probe) > 64*1024 {
		probe = probe[:64*1024]
	}
	low := strings.ToLower(probe)

	hasTurnstile := false
	for _, marker := range []string{
		"just a moment...",
		"attention required! | cloudflare",
		"cf-browser-verification",
		"challenge-platform",
		"we're unable to allow access",
		"you must be logged in",
		"sign in to view",
		"please sign in to continue",
		"geo.captcha-delivery.com",
		"datadome",
		"px-captcha",
	} {
		if strings.Contains(low, marker) {
			return true
		}
	}
	if strings.Contains(low, "cf-turnstile") {
		hasTurnstile = true
	}

	doc := ParseHTMLDoc(probe, 64*1024)
	title := strings.TrimSpace(doc.Text("title"))
	h1 := strings.TrimSpace(doc.Text("h1"))
	if hasTurnstile && (len(rawHTML) < 32*1024 || len(strings.TrimSpace(doc.Text("body"))) < 400) {
		return true
	}
	if title != "" && (wave2dDevRxNotFoundTitle.MatchString(title) || wave2dDevRxMaintTitle.MatchString(title) || wave2dDevRxErrorTitle.MatchString(title)) {
		return true
	}
	if h1 != "" && (wave2dDevRxNotFoundTitle.MatchString(h1) || wave2dDevRxMaintTitle.MatchString(h1) || wave2dDevRxErrorTitle.MatchString(h1)) {
		return true
	}

	if !strings.Contains(low, "application/ld+json") && !strings.Contains(low, "__next_data__") {
		bodyText := strings.TrimSpace(doc.Text("body"))
		if len(bodyText) < 80 && (strings.Contains(low, `id="root"`) || strings.Contains(low, `id="app"`) || strings.Contains(low, `id="__next"`) || strings.Contains(low, "enable javascript")) {
			return true
		}
		if len(bodyText) < 30 && wave2dDevRxGenericTitle.MatchString(title) {
			return true
		}
	}

	if u, err := url.Parse(baseURL); err == nil {
		p := strings.ToLower(u.Path)
		if (p == "/error" || p == "/404" || p == "/not-found" || p == "/login" || p == "/signin") && len(strings.TrimSpace(doc.Text("body"))) < 400 {
			return true
		}
	}
	return false
}

func wave2dDevStringSlice(v any, limit int) []string {
	arr, ok := v.([]any)
	if !ok || len(arr) == 0 {
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, el := range arr {
		if limit > 0 && len(out) >= limit {
			break
		}
		if s := wave2dDevPlain(el, 120); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func wave2dDevDecodePkgName(raw string) string {
	s := strings.TrimSpace(raw)
	if strings.Contains(s, "%") {
		if dec, err := url.PathUnescape(s); err == nil && strings.TrimSpace(dec) != "" {
			s = dec
		}
	}
	return SanitizeSchemaPlainField(s, 200)
}

func wave2dDevExtractTrustedDomainLinksFromDoc(doc *HTMLDoc, host string) []string {
	if doc == nil {
		return nil
	}
	var links []string
	seen := make(map[string]bool)
	for _, a := range doc.Select("a[href]", 60) {
		rawHref, _ := a.Attr("href")
		href := strings.TrimSpace(rawHref)
		if href == "" {
			continue
		}
		if strings.HasPrefix(href, "/") && host != "" {
			href = "https://" + host + href
		}
		u := wave2dDevValidHTTPS(href)
		if u != "" && !seen[u] {
			seen[u] = true
			links = append(links, u)
			if len(links) >= 20 {
				break
			}
		}
	}
	return links
}

// ── #169 deps.dev JSON & HTML ───────────────────────────────────────────────────────────────────

func wave2dDevFormatDepsDevJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2dDevIsGenericJSONError(obj) {
		return nil, false
	}

	// Case 1: Single version endpoint (`/v3/systems/{sys}/packages/{pkg}/versions/{ver}`)
	if vk, okVK := obj["versionKey"].(map[string]any); okVK {
		system := strings.ToLower(wave2dDevPlain(vk["system"], 32))
		pkgName := wave2dDevDecodePkgName(jsonScalarToString(vk["name"]))
		ver := wave2dPlainVersion(vk["version"])
		if pkgName == "" || ver == "" {
			return nil, false
		}
		pubAt := wave2dDevNormalizeDate(wave2dDevPlain(obj["publishedAt"], 48))
		licenses := wave2dDevStringSlice(obj["licenses"], 8)
		advisories := 0
		if adv, okA := obj["advisoryKeys"].([]any); okA {
			advisories = len(adv)
		}
		isDef, _ := obj["isDefault"].(bool)
		isDep, _ := obj["isDeprecated"].(bool)

		title := pkgName + " " + ver
		if system != "" {
			title = system + ": " + title
		}
		var blocks []string
		blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
		var bullets []string
		if system != "" {
			bullets = append(bullets, "- **System**: `"+system+"`")
		}
		bullets = append(bullets, "- **Version**: `"+ver+"`")
		if isDef {
			bullets = append(bullets, "- **Default**: true")
		}
		if isDep {
			bullets = append(bullets, "- **Deprecated**: true")
		}
		if pubAt != "" {
			bullets = append(bullets, "- **Published**: "+pubAt)
		}
		if len(licenses) > 0 {
			bullets = append(bullets, "- **Licenses**: "+strings.Join(licenses, ", "))
		}
		bullets = append(bullets, "- **Advisories**: "+strconv.Itoa(advisories))
		blocks = append(blocks, strings.Join(bullets, "\n"))

		rec := map[string]any{
			"source":     "deps-dev",
			"system":     system,
			"name":       pkgName,
			"version":    ver,
			"isDefault":  isDef,
			"advisories": advisories,
		}
		if pubAt != "" {
			rec["publishedAt"] = pubAt
		}
		if len(licenses) > 0 {
			rec["licenses"] = licenses
		}
		return &DeclarativeFormattedDoc{
			Title:         title,
			PublishedTime: pubAt,
			Markdown:      strings.Join(blocks, "\n\n"),
			Records:       []map[string]any{rec},
			Total:         wave2dDevIntPtr(1),
			Returned:      wave2dDevIntPtr(1),
			Truncated:     wave2dDevBoolPtr(false),
		}, true
	}

	// Case 2: Package endpoint (`/v3/systems/{sys}/packages/{pkg}`)
	pk, okPK := obj["packageKey"].(map[string]any)
	if !okPK {
		return nil, false
	}
	system := strings.ToLower(wave2dDevPlain(pk["system"], 32))
	pkgName := wave2dDevDecodePkgName(jsonScalarToString(pk["name"]))
	if pkgName == "" {
		return nil, false
	}
	rawVers, _ := obj["versions"].([]any)
	if len(rawVers) == 0 {
		return nil, false
	}

	type depsVer struct {
		version      string
		publishedAt  string
		isDefault    bool
		isDeprecated bool
	}
	var parsedVers []depsVer
	var defaultVer *depsVer
	var latestNonDepStable *depsVer
	var latestNonDep *depsVer
	var latestAny *depsVer

	for _, el := range rawVers {
		vm, okVM := el.(map[string]any)
		if !okVM {
			continue
		}
		vkMap, _ := vm["versionKey"].(map[string]any)
		ver := wave2dPlainVersion(vkMap["version"])
		if ver == "" {
			continue
		}
		item := depsVer{
			version:      ver,
			publishedAt:  wave2dDevNormalizeDate(wave2dDevPlain(vm["publishedAt"], 48)),
			isDefault:    vm["isDefault"] == true,
			isDeprecated: vm["isDeprecated"] == true,
		}
		parsedVers = append(parsedVers, item)
		cp := item
		latestAny = &cp
		if item.isDefault {
			defaultVer = &cp
		}
		if !item.isDeprecated {
			if latestNonDep == nil || wave2dDevCompareVersions(item.version, latestNonDep.version) > 0 {
				latestNonDep = &cp
			}
			if !wave2dDevIsPrerelease(item.version) {
				if latestNonDepStable == nil || wave2dDevCompareVersions(item.version, latestNonDepStable.version) > 0 {
					latestNonDepStable = &cp
				}
			}
		}
	}
	if len(parsedVers) == 0 {
		return nil, false
	}

	chosen := defaultVer
	if chosen == nil {
		chosen = latestNonDepStable
	}
	if chosen == nil {
		chosen = latestNonDep
	}
	if chosen == nil {
		chosen = latestAny
	}

	// Put chosen version first, then newest versions (reverse order since API lists oldest-first) capped <= 25
	var ordered []depsVer
	ordered = append(ordered, *chosen)
	for i := len(parsedVers) - 1; i >= 0 && len(ordered) < wave2dDevMaxRecords; i-- {
		it := parsedVers[i]
		if it.version == chosen.version {
			continue
		}
		ordered = append(ordered, it)
	}

	var recs []map[string]any
	var rows [][]string
	for _, it := range ordered {
		rec := map[string]any{
			"source":       "deps-dev",
			"system":       system,
			"name":         pkgName,
			"version":      it.version,
			"isDefault":    it.isDefault,
			"isDeprecated": it.isDeprecated,
		}
		if it.publishedAt != "" {
			rec["publishedAt"] = it.publishedAt
		}
		recs = append(recs, rec)
		defLabel := "false"
		if it.isDefault {
			defLabel = "true"
		}
		rows = append(rows, []string{it.version, defLabel, wave2dDevFirstNonEmpty(it.publishedAt, "-")})
	}

	title := pkgName + " " + chosen.version
	if system != "" {
		title = system + ": " + title
	}
	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	var bullets []string
	if system != "" {
		bullets = append(bullets, "- **System**: `"+system+"`")
	}
	bullets = append(bullets, "- **Selected Version**: `"+chosen.version+"`")
	if chosen.isDefault {
		bullets = append(bullets, "- **Default Release**: true")
	}
	if chosen.publishedAt != "" {
		bullets = append(bullets, "- **Published**: "+chosen.publishedAt)
	}
	bullets = append(bullets, "- **Total Versions**: "+strconv.Itoa(len(parsedVers)))
	blocks = append(blocks, strings.Join(bullets, "\n"))
	blocks = append(blocks, "## Versions\n\n"+formatDeclarativeGFMTable([]string{"Version", "Default", "Published"}, rows))

	total := len(parsedVers)
	truncated := total > len(recs)
	doc := &DeclarativeFormattedDoc{
		Title:         title,
		PublishedTime: chosen.publishedAt,
		Markdown:      strings.Join(blocks, "\n\n"),
		Records:       recs,
		Total:         wave2dDevIntPtr(total),
		Returned:      wave2dDevIntPtr(len(recs)),
		Truncated:     wave2dDevBoolPtr(truncated),
	}
	if truncated {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return doc, true
}

func wave2dPlainVersion(v any) string {
	s := wave2dDevPlain(v, 64)
	if !wave2dDevLooksLikeVersion(s) {
		return ""
	}
	return s
}

func wave2dDevRunDepsDevHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave2dDevMaxHTMLBytes)
	bodyText := strings.TrimSpace(doc.Text("body"))
	// deps.dev SPA shell is ~1.6KB with ~67 chars of footer/noscript text — reject unless genuine SSR content exists.
	if len(bodyText) < 180 {
		return nil
	}
	title := SanitizeSchemaPlainField(wave2dDevFirstNonEmpty(doc.Text("h1"), doc.AttrOf(`meta[property="og:title"]`, "content"), doc.Text("title")), 240)
	if title == "" || wave2dDevRxGenericTitle.MatchString(title) {
		return nil
	}
	desc := SanitizeSchemaPlainField(wave2dDevFirstNonEmpty(doc.AttrOf(`meta[name="description"]`, "content"), doc.AttrOf(`meta[property="og:description"]`, "content")), 500)
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + sliceRunesMax(bodyText, 4000),
		Records:     []map[string]any{{"source": extractorID, "title": title, "url": baseURL}},
		Total:       wave2dDevIntPtr(1),
		Returned:    wave2dDevIntPtr(1),
		Truncated:   wave2dDevBoolPtr(false),
	}
}

// ── #170 Libraries.io JSON ──────────────────────────────────────────────────────────────────────

func wave2dDevFormatLibrariesIOJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	if arr, isArr := parsed.([]any); isArr {
		if len(arr) == 0 {
			return nil, false
		}
		var recs []map[string]any
		var rows [][]string
		var links []string
		for _, el := range arr {
			if len(recs) >= wave2dDevMaxRecords {
				break
			}
			m, okM := el.(map[string]any)
			if !okM || wave2dDevIsGenericJSONError(m) {
				continue
			}
			name := wave2dDevPlain(m["name"], 160)
			platform := wave2dDevPlain(m["platform"], 48)
			if name == "" {
				continue
			}
			ver := wave2dDevSelectLibrariesIOVersion(m)
			pubAt := wave2dDevNormalizeDate(wave2dDevFirstNonEmpty(
				wave2dDevPlain(m["latest_stable_release_published_at"], 48),
				wave2dDevPlain(m["latest_release_published_at"], 48),
			))
			pkgURL := wave2dDevValidHTTPS(wave2dDevFirstNonEmpty(wave2dDevPlain(m["package_manager_url"], 400), wave2dDevPlain(m["repository_url"], 400), wave2dDevPlain(m["homepage"], 400)))
			if pkgURL != "" {
				links = append(links, pkgURL)
			}
			rec := map[string]any{
				"source":   "libraries-io",
				"name":     name,
				"platform": platform,
			}
			if ver != "" {
				rec["version"] = ver
			}
			if pubAt != "" {
				rec["publishedAt"] = pubAt
			}
			if pkgURL != "" {
				rec["url"] = pkgURL
			}
			recs = append(recs, rec)
			rows = append(rows, []string{name, wave2dDevFirstNonEmpty(platform, "-"), wave2dDevFirstNonEmpty(ver, "-"), wave2dDevFirstNonEmpty(pubAt, "-")})
		}
		if len(recs) == 0 {
			return nil, false
		}
		total := len(arr)
		truncated := total > len(recs)
		doc := &DeclarativeFormattedDoc{
			Title:     "Libraries.io Search Results",
			Markdown:  "# Libraries.io Search Results\n\n" + formatDeclarativeGFMTable([]string{"Package", "Platform", "Latest Stable", "Published"}, rows),
			Links:     links,
			Records:   recs,
			Total:     wave2dDevIntPtr(total),
			Returned:  wave2dDevIntPtr(len(recs)),
			Truncated: wave2dDevBoolPtr(truncated),
		}
		if truncated {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return doc, true
	}

	obj, ok := parsed.(map[string]any)
	if !ok || wave2dDevIsGenericJSONError(obj) {
		return nil, false
	}
	name := wave2dDevPlain(obj["name"], 160)
	platform := wave2dDevPlain(obj["platform"], 48)
	if name == "" {
		return nil, false
	}
	ver := wave2dDevSelectLibrariesIOVersion(obj)
	desc := wave2dDevPlain(obj["description"], 800)
	licenses := wave2dDevPlain(obj["normalized_licenses"], 160)
	if licenses == "" {
		licenses = strings.Join(wave2dDevStringSlice(obj["normalized_licenses"], 6), ", ")
	}
	if licenses == "" {
		licenses = wave2dDevPlain(obj["licenses"], 160)
	}
	homepage := wave2dDevValidHTTPS(wave2dDevPlain(obj["homepage"], 400))
	repoURL := wave2dDevValidHTTPS(wave2dDevPlain(obj["repository_url"], 400))
	pubAt := wave2dDevNormalizeDate(wave2dDevFirstNonEmpty(
		wave2dDevPlain(obj["latest_stable_release_published_at"], 48),
		wave2dDevPlain(obj["latest_release_published_at"], 48),
	))

	title := name
	if ver != "" {
		title += " " + ver
	}
	if platform != "" {
		title += " (" + platform + ")"
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	var bullets []string
	if platform != "" {
		bullets = append(bullets, "- **Platform**: `"+platform+"`")
	}
	if ver != "" {
		bullets = append(bullets, "- **Latest Stable**: `"+ver+"`")
	}
	if pubAt != "" {
		bullets = append(bullets, "- **Published**: "+pubAt)
	}
	if licenses != "" {
		bullets = append(bullets, "- **License**: "+escapeDeclMarkdownBrackets(licenses))
	}
	if stars, okS := jsonValueToFloat(obj["stars"]); okS && stars >= 0 {
		bullets = append(bullets, "- **Stars**: "+strconv.Itoa(int(stars)))
	}
	if depRepos, okDR := jsonValueToFloat(obj["dependent_repos_count"]); okDR && depRepos >= 0 {
		bullets = append(bullets, "- **Dependent Repos**: "+strconv.Itoa(int(depRepos)))
	}
	if deps, okDP := jsonValueToFloat(obj["dependents_count"]); okDP && deps >= 0 {
		bullets = append(bullets, "- **Dependents**: "+strconv.Itoa(int(deps)))
	}
	if homepage != "" {
		bullets = append(bullets, "- **Homepage**: "+homepage)
	}
	if repoURL != "" {
		bullets = append(bullets, "- **Repository**: "+repoURL)
	}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if desc != "" {
		blocks = append(blocks, desc)
	}

	rec := map[string]any{
		"source":   "libraries-io",
		"name":     name,
		"platform": platform,
	}
	if ver != "" {
		rec["version"] = ver
	}
	if pubAt != "" {
		rec["publishedAt"] = pubAt
	}
	if licenses != "" {
		rec["license"] = licenses
	}
	if homepage != "" {
		rec["homepage"] = homepage
	}
	if repoURL != "" {
		rec["repositoryUrl"] = repoURL
	}
	var links []string
	if homepage != "" {
		links = append(links, homepage)
	}
	if repoURL != "" {
		links = append(links, repoURL)
	}
	return &DeclarativeFormattedDoc{
		Title:         title,
		Description:   sliceRunesMax(desc, 300),
		PublishedTime: pubAt,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       []map[string]any{rec},
		Total:         wave2dDevIntPtr(1),
		Returned:      wave2dDevIntPtr(1),
		Truncated:     wave2dDevBoolPtr(false),
	}, true
}

func wave2dDevSelectLibrariesIOVersion(obj map[string]any) string {
	stable := wave2dPlainVersion(obj["latest_stable_release_number"])
	if stable != "" && !wave2dDevIsPrerelease(stable) {
		return stable
	}
	var cands []string
	if stable != "" {
		cands = append(cands, stable)
	}
	if vers, okV := obj["versions"].([]any); okV {
		for _, el := range vers {
			if vm, okVM := el.(map[string]any); okVM {
				if num := wave2dPlainVersion(vm["number"]); num != "" {
					cands = append(cands, num)
				}
			}
		}
	}
	if latest := wave2dPlainVersion(obj["latest_release_number"]); latest != "" {
		cands = append(cands, latest)
	}
	return wave2dDevPickNewestStableVersion(cands)
}

// ── #171 docs.rs SSR HTML ───────────────────────────────────────────────────────────────────────

func wave2dDevRunDocsRsHTML(rawHTML, baseURL, urlPath, extractorID string) *DeclarativePostFetchResult {
	lowPath := strings.ToLower(urlPath)
	if strings.HasPrefix(lowPath, "/releases") || strings.Contains(lowPath, "/^") || strings.Contains(lowPath, "/%5e") || strings.Contains(lowPath, "/~") {
		return nil
	}
	probe := rawHTML
	if len(probe) > 64*1024 {
		probe = probe[:64*1024]
	}
	isRustdoc := indexFoldASCIIExtract(probe, `name="generator" content="rustdoc"`) >= 0 || indexFoldASCIIExtract(probe, "rustdoc-main") >= 0
	cleaned := stripScriptsStylesNoscriptDeclHTML(rawHTML)
	doc := ParseHTMLDoc(cleaned, wave2dDevMaxHTMLBytes)

	title := SanitizeSchemaPlainField(wave2dDevFirstNonEmpty(
		doc.Text("h1"),
		doc.AttrOf(`meta[property="og:title"]`, "content"),
		doc.Text("title"),
	), 280)
	if title == "" || wave2dDevRxNotFoundTitle.MatchString(title) {
		return nil
	}
	desc := SanitizeSchemaPlainField(wave2dDevFirstNonEmpty(
		doc.Text(".crate-description"),
		doc.AttrOf(`meta[name="description"]`, "content"),
		doc.AttrOf(`meta[property="og:description"]`, "content"),
	), 800)

	var bodyParts []string
	if isRustdoc {
		for _, sel := range []string{".docblock", "section#main-content", "main"} {
			if t := SanitizeSchemaPlainField(doc.Text(sel), 6000); t != "" {
				bodyParts = append(bodyParts, t)
				break
			}
		}
	} else {
		for _, sel := range []string{".package-details", ".crate-details", "main", ".pure-g"} {
			if t := SanitizeSchemaPlainField(doc.Text(sel), 6000); t != "" {
				bodyParts = append(bodyParts, t)
				break
			}
		}
	}
	if desc == "" && len(bodyParts) == 0 {
		return nil
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	var bullets []string
	if isRustdoc {
		bullets = append(bullets, "- **Format**: rustdoc")
	} else {
		bullets = append(bullets, "- **Format**: docs.rs crate overview")
	}
	bullets = append(bullets, "- **URL**: "+baseURL)
	blocks = append(blocks, strings.Join(bullets, "\n"))
	if desc != "" {
		blocks = append(blocks, desc)
	}
	if len(bodyParts) > 0 {
		blocks = append(blocks, strings.Join(bodyParts, "\n\n"))
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: sliceRunesMax(desc, 300),
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       wave2dDevExtractTrustedDomainLinksFromDoc(doc, "docs.rs"),
		Records:     []map[string]any{{"source": extractorID, "title": title, "url": baseURL}},
		Total:       wave2dDevIntPtr(1),
		Returned:    wave2dDevIntPtr(1),
		Truncated:   wave2dDevBoolPtr(false),
	}
}

// ── #172 Read the Docs & Sphinx Universal HTML ──────────────────────────────────────────────────

func wave2dDevRunSphinxHTML(rawHTML, baseURL, host, extractorID string) *DeclarativePostFetchResult {
	probe := rawHTML
	if len(probe) > 128*1024 {
		probe = probe[:128*1024]
	}
	isKnownHost := wave2dDevHostMatchesAny(host, "readthedocs.io", "docs.python.org")
	hasSphinxMarker := indexFoldASCIIExtract(probe, "data-content_root") >= 0 ||
		indexFoldASCIIExtract(probe, "documentation_options.js") >= 0 ||
		indexFoldASCIIExtract(probe, "doctools.js") >= 0 ||
		indexFoldASCIIExtract(probe, "sphinxsidebar") >= 0 ||
		indexFoldASCIIExtract(probe, "wy-nav-content") >= 0 ||
		indexFoldASCIIExtract(probe, "pydata-sphinx-theme") >= 0 ||
		indexFoldASCIIExtract(probe, "readthedocs-flyout") >= 0 ||
		indexFoldASCIIExtract(probe, `name="generator" content="sphinx`) >= 0
	if !isKnownHost && !hasSphinxMarker {
		return nil
	}
	if wave2dDevHasNegativeHTMLShell(rawHTML, baseURL) {
		return nil
	}

	cleaned := stripScriptsStylesNoscriptDeclHTML(rawHTML)
	doc := ParseHTMLDoc(cleaned, wave2dDevMaxHTMLBytes)
	title := SanitizeSchemaPlainField(wave2dDevFirstNonEmpty(
		doc.Text("h1"),
		doc.Text("title"),
		doc.AttrOf(`meta[property="og:title"]`, "content"),
	), 280)
	title = strings.TrimSpace(strings.TrimSuffix(title, "¶"))
	if title == "" || wave2dDevRxNotFoundTitle.MatchString(title) || wave2dDevRxGenericTitle.MatchString(title) {
		return nil
	}

	body := ""
	for _, sel := range []string{`div[role="main"]`, ".document", ".wy-nav-content", "article.bd-article", "main", "article"} {
		if t := SanitizeSchemaPlainField(doc.Text(sel), 10000); len(t) > len(body) {
			body = t
			if len(body) >= 80 {
				break
			}
		}
	}
	body = strings.ReplaceAll(body, "¶", "")
	body = strings.TrimSpace(body)
	if body == "" {
		return nil
	}

	desc := SanitizeSchemaPlainField(wave2dDevFirstNonEmpty(
		doc.AttrOf(`meta[name="description"]`, "content"),
		doc.AttrOf(`meta[property="og:description"]`, "content"),
	), 500)

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	blocks = append(blocks, "- **Engine**: Sphinx / Read the Docs\n- **URL**: "+baseURL)
	blocks = append(blocks, body)

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       wave2dDevExtractTrustedDomainLinksFromDoc(doc, host),
		Records:     []map[string]any{{"source": extractorID, "title": title, "url": baseURL}},
		Total:       wave2dDevIntPtr(1),
		Returned:    wave2dDevIntPtr(1),
		Truncated:   wave2dDevBoolPtr(false),
	}
}

// ── #173 Javadoc & Kotlin Dokka ─────────────────────────────────────────────────────────────────

func wave2dDevFormatJavadocElementListText(rawBody, origURL string) (*DeclarativeFormattedDoc, bool) {
	clean := strings.TrimSpace(strings.TrimPrefix(stripInvisibleAndNUL(rawBody), "\ufeff"))
	if clean == "" {
		return nil, false
	}
	lowProbe := strings.ToLower(clean)
	if len(lowProbe) > 2048 {
		lowProbe = lowProbe[:2048]
	}
	if strings.Contains(lowProbe, "<!doctype html") || strings.Contains(lowProbe, "<html") {
		return nil, false
	}

	lines := strings.Split(clean, "\n")
	formatLabel := "Javadoc element-list"
	currentModule := ""
	var recs []map[string]any
	var rows [][]string
	totalPkgs := 0

	for _, rawLine := range lines {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "$dokka.format:") {
			formatLabel = "Dokka package-list (" + strings.TrimPrefix(line, "$dokka.format:") + ")"
			continue
		}
		if strings.HasPrefix(line, "$dokka.") {
			continue
		}
		if strings.HasPrefix(line, "module:") {
			currentModule = SanitizeSchemaPlainField(strings.TrimPrefix(line, "module:"), 120)
			continue
		}
		if len(line) > 256 || strings.ContainsAny(line, "<>{} \t") {
			continue
		}
		pkg := SanitizeSchemaPlainField(line, 180)
		if pkg == "" || strings.ContainsAny(pkg, "<>{}") {
			continue
		}
		totalPkgs++
		if len(recs) < wave2dDevMaxRecords {
			rec := map[string]any{
				"source":  "javadoc-dokka",
				"package": pkg,
			}
			if currentModule != "" {
				rec["module"] = currentModule
			}
			recs = append(recs, rec)
			rows = append(rows, []string{wave2dDevFirstNonEmpty(currentModule, "-"), pkg})
		}
	}
	if len(recs) == 0 {
		return nil, false
	}

	title := formatLabel
	if u, err := url.Parse(origURL); err == nil && u.Hostname() != "" {
		title += " (" + u.Hostname() + ")"
	}
	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	blocks = append(blocks, "- **Total Packages**: "+strconv.Itoa(totalPkgs))
	blocks = append(blocks, formatDeclarativeGFMTable([]string{"Module", "Package"}, rows))

	truncated := totalPkgs > len(recs)
	doc := &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  strings.Join(blocks, "\n\n"),
		Records:   recs,
		Total:     wave2dDevIntPtr(totalPkgs),
		Returned:  wave2dDevIntPtr(len(recs)),
		Truncated: wave2dDevBoolPtr(truncated),
	}
	if truncated {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return doc, true
}

func wave2dDevRunJavadocDokkaHTML(rawHTML, baseURL, host, extractorID string) *DeclarativePostFetchResult {
	probe := rawHTML
	if len(probe) > 128*1024 {
		probe = probe[:128*1024]
	}
	isJavadoc := indexFoldASCIIExtract(probe, "generated by javadoc") >= 0 ||
		indexFoldASCIIExtract(probe, `content="javadoc/`) >= 0 ||
		indexFoldASCIIExtract(probe, "class-description") >= 0 ||
		indexFoldASCIIExtract(probe, "method-summary") >= 0
	isDokka := indexFoldASCIIExtract(probe, "dokka") >= 0 ||
		indexFoldASCIIExtract(probe, "data-dokka") >= 0 ||
		indexFoldASCIIExtract(probe, "platform-hinted") >= 0 ||
		(wave2dDevHostMatchesAny(host, "kotlinlang.org") && indexFoldASCIIExtract(probe, "symbol monospace") >= 0)
	if !isJavadoc && !isDokka {
		return nil
	}
	if wave2dDevHasNegativeHTMLShell(rawHTML, baseURL) {
		return nil
	}

	const javadocCap = 128 * 1024
	bounded := rawHTML
	if len(bounded) > javadocCap {
		bounded = truncateUTF8SafeFullDocGo(bounded, javadocCap)
	}
	cleaned := stripScriptsStylesNoscriptDeclHTML(bounded)
	doc := ParseHTMLDoc(cleaned, javadocCap)
	title := SanitizeSchemaPlainField(wave2dDevFirstNonEmpty(
		doc.Text("h1"),
		doc.Text("title"),
		doc.AttrOf(`meta[property="og:title"]`, "content"),
	), 280)
	if title == "" || wave2dDevRxNotFoundTitle.MatchString(title) {
		return nil
	}

	sig := ""
	for _, sel := range []string{".type-signature", ".signature", ".symbol.monospace", "div.header .sub-title"} {
		if t := SanitizeSchemaPlainField(doc.Text(sel), 600); t != "" {
			sig = t
			break
		}
	}
	desc := ""
	for _, sel := range []string{".class-description .block", ".content .paragraph", ".block"} {
		if t := SanitizeSchemaPlainField(doc.Text(sel), 8000); len(t) > len(desc) {
			desc = t
		}
	}
	if len(desc) < 20 {
		for _, sel := range []string{"main", "article"} {
			if t := SanitizeSchemaPlainField(doc.Text(sel), 8000); len(t) > len(desc) {
				desc = t
				break
			}
		}
	}
	if sig == "" && desc == "" {
		return nil
	}

	engine := "Javadoc"
	if isDokka {
		engine = "Kotlin Dokka"
	}
	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	blocks = append(blocks, "- **Engine**: "+engine+"\n- **URL**: "+baseURL)
	if sig != "" {
		blocks = append(blocks, "```\n"+sig+"\n```")
	}
	if desc != "" {
		blocks = append(blocks, desc)
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: sliceRunesMax(desc, 300),
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       wave2dDevExtractTrustedDomainLinksFromDoc(doc, host),
		Records:     []map[string]any{{"source": extractorID, "engine": engine, "title": title, "url": baseURL}},
		Total:       wave2dDevIntPtr(1),
		Returned:    wave2dDevIntPtr(1),
		Truncated:   wave2dDevBoolPtr(false),
	}
}

// ── #174 Language Registry Pack (pub.dev, Anaconda, CRAN HTML, CocoaPods HTML) ──────────────────

func wave2dDevFormatPubDevJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2dDevIsGenericJSONError(obj) {
		return nil, false
	}
	name := wave2dDevPlain(obj["name"], 160)
	if name == "" {
		return nil, false
	}

	latestObj, _ := obj["latest"].(map[string]any)
	latestVer := ""
	if latestObj != nil {
		latestVer = wave2dPlainVersion(latestObj["version"])
	}
	if latestVer == "" || wave2dDevIsPrerelease(latestVer) {
		var vers []string
		if arr, okV := obj["versions"].([]any); okV {
			for _, el := range arr {
				if vm, okVM := el.(map[string]any); okVM {
					if v := wave2dPlainVersion(vm["version"]); v != "" {
						vers = append(vers, v)
					}
				}
			}
		}
		if picked := wave2dDevPickNewestStableVersion(vers); picked != "" && (!wave2dDevIsPrerelease(picked) || latestVer == "") {
			latestVer = picked
		}
	}
	if latestVer == "" {
		return nil, false
	}

	pubspec, _ := latestObj["pubspec"].(map[string]any)
	desc := ""
	homepage := ""
	repoURL := ""
	if pubspec != nil {
		desc = wave2dDevPlain(pubspec["description"], 800)
		homepage = wave2dDevValidHTTPS(wave2dDevPlain(pubspec["homepage"], 400))
		repoURL = wave2dDevValidHTTPS(wave2dDevPlain(pubspec["repository"], 400))
	}
	pubAt := ""
	if latestObj != nil {
		pubAt = wave2dDevNormalizeDate(wave2dDevPlain(latestObj["published"], 48))
	}
	pkgURL := "https://pub.dev/packages/" + url.PathEscape(name)

	title := name + " " + latestVer + " (Dart pub.dev)"
	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	var bullets []string
	bullets = append(bullets, "- **Install**: `dart pub add "+name+"`")
	bullets = append(bullets, "- **Latest Stable**: `"+latestVer+"`")
	if pubAt != "" {
		bullets = append(bullets, "- **Published**: "+pubAt)
	}
	if homepage != "" {
		bullets = append(bullets, "- **Homepage**: "+homepage)
	}
	if repoURL != "" {
		bullets = append(bullets, "- **Repository**: "+repoURL)
	}
	blocks = append(blocks, strings.Join(bullets, "\n"))
	if desc != "" {
		blocks = append(blocks, desc)
	}

	var links []string
	links = append(links, pkgURL)
	if homepage != "" {
		links = append(links, homepage)
	}
	if repoURL != "" {
		links = append(links, repoURL)
	}

	rec := map[string]any{
		"source":    "lang-registry-pack",
		"ecosystem": "pub.dev",
		"name":      name,
		"version":   latestVer,
		"url":       pkgURL,
	}
	if pubAt != "" {
		rec["publishedAt"] = pubAt
	}
	return &DeclarativeFormattedDoc{
		Title:         title,
		Description:   sliceRunesMax(desc, 300),
		PublishedTime: pubAt,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       []map[string]any{rec},
		Total:         wave2dDevIntPtr(1),
		Returned:      wave2dDevIntPtr(1),
		Truncated:     wave2dDevBoolPtr(false),
	}, true
}

func wave2dDevFormatAnacondaJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2dDevIsGenericJSONError(obj) {
		return nil, false
	}
	name := wave2dDevPlain(obj["name"], 160)
	if name == "" {
		return nil, false
	}

	var verCands []string
	if lv := wave2dPlainVersion(obj["latest_version"]); lv != "" {
		verCands = append(verCands, lv)
	}
	for _, v := range wave2dDevStringSlice(obj["versions"], 50) {
		if wave2dDevLooksLikeVersion(v) {
			verCands = append(verCands, v)
		}
	}
	ver := wave2dDevPickNewestStableVersion(verCands)
	if ver == "" {
		ver = wave2dDevPlain(obj["latest_version"], 64)
	}

	owner := ""
	if ow, okOw := obj["owner"].(map[string]any); okOw {
		owner = wave2dDevPlain(ow["login"], 100)
	}
	summary := wave2dDevPlain(obj["summary"], 800)
	license := wave2dDevPlain(obj["license"], 160)
	homeURL := wave2dDevValidHTTPS(wave2dDevPlain(obj["home"], 400))
	devURL := wave2dDevValidHTTPS(wave2dDevPlain(obj["dev_url"], 400))
	docURL := wave2dDevValidHTTPS(wave2dDevPlain(obj["doc_url"], 400))
	htmlURL := wave2dDevValidHTTPS(wave2dDevPlain(obj["html_url"], 400))

	title := name
	if ver != "" {
		title += " " + ver
	}
	if owner != "" {
		title += " (" + owner + ")"
	}
	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	var bullets []string
	if owner != "" {
		bullets = append(bullets, "- **Channel**: `"+owner+"`")
	}
	if ver != "" {
		bullets = append(bullets, "- **Latest Stable**: `"+ver+"`")
	}
	if license != "" {
		bullets = append(bullets, "- **License**: "+escapeDeclMarkdownBrackets(license))
	}
	if homeURL != "" {
		bullets = append(bullets, "- **Homepage**: "+homeURL)
	}
	if devURL != "" {
		bullets = append(bullets, "- **Repository**: "+devURL)
	}
	if docURL != "" {
		bullets = append(bullets, "- **Docs**: "+docURL)
	}
	blocks = append(blocks, strings.Join(bullets, "\n"))
	if summary != "" {
		blocks = append(blocks, summary)
	}

	var links []string
	for _, lk := range []string{htmlURL, homeURL, devURL, docURL} {
		if lk != "" {
			links = append(links, lk)
		}
	}
	rec := map[string]any{
		"source":    "lang-registry-pack",
		"ecosystem": "anaconda",
		"name":      name,
		"channel":   owner,
		"version":   ver,
	}
	if license != "" {
		rec["license"] = license
	}
	if htmlURL != "" {
		rec["url"] = htmlURL
	}
	return &DeclarativeFormattedDoc{
		Title:       title,
		Description: sliceRunesMax(summary, 300),
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     []map[string]any{rec},
		Total:       wave2dDevIntPtr(1),
		Returned:    wave2dDevIntPtr(1),
		Truncated:   wave2dDevBoolPtr(false),
	}, true
}

func wave2dDevRunCranHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave2dDevMaxHTMLBytes)
	title := SanitizeSchemaPlainField(wave2dDevFirstNonEmpty(
		doc.AttrOf(`meta[name="citation_title"]`, "content"),
		doc.Text("h2"),
		doc.Text("h1"),
		doc.Text("title"),
	), 280)
	if title == "" || wave2dDevRxNotFoundTitle.MatchString(title) {
		return nil
	}
	kv := make(map[string]string)
	for _, tr := range doc.Select("tr", 30) {
		tds := tr.Select("td", 2)
		if len(tds) != 2 {
			continue
		}
		k := strings.TrimSuffix(strings.TrimSpace(tds[0].Text()), ":")
		v := SanitizeSchemaPlainField(tds[1].Text(), 400)
		if k != "" && v != "" {
			kv[k] = v
		}
	}
	ver := wave2dPlainVersion(kv["Version"])
	pubDate := wave2dDevNormalizeDate(kv["Published"])
	desc := SanitizeSchemaPlainField(wave2dDevFirstNonEmpty(doc.Text("p"), doc.AttrOf(`meta[name="description"]`, "content")), 1000)
	if ver == "" && len(kv) == 0 && desc == "" {
		return nil
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	var bullets []string
	bullets = append(bullets, "- **Ecosystem**: CRAN (R)")
	if ver != "" {
		bullets = append(bullets, "- **Version**: `"+ver+"`")
	}
	if pubDate != "" {
		bullets = append(bullets, "- **Published**: "+pubDate)
	}
	if lic := kv["License"]; lic != "" {
		bullets = append(bullets, "- **License**: "+escapeDeclMarkdownBrackets(lic))
	}
	if deps := kv["Depends"]; deps != "" {
		bullets = append(bullets, "- **Depends**: "+escapeDeclMarkdownBrackets(deps))
	}
	if imps := kv["Imports"]; imps != "" {
		bullets = append(bullets, "- **Imports**: "+escapeDeclMarkdownBrackets(imps))
	}
	blocks = append(blocks, strings.Join(bullets, "\n"))
	if desc != "" {
		blocks = append(blocks, desc)
	}

	rec := map[string]any{
		"source":    extractorID,
		"ecosystem": "cran",
		"title":     title,
		"url":       baseURL,
	}
	if ver != "" {
		rec["version"] = ver
	}
	if pubDate != "" {
		rec["publishedAt"] = pubDate
	}
	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Description:   sliceRunesMax(desc, 300),
		PublishedTime: pubDate,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         wave2dDevExtractTrustedDomainLinksFromDoc(doc, "cran.r-project.org"),
		Records:       []map[string]any{rec},
		Total:         wave2dDevIntPtr(1),
		Returned:      wave2dDevIntPtr(1),
		Truncated:     wave2dDevBoolPtr(false),
	}
}

func wave2dDevRunCocoaPodsHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave2dDevMaxHTMLBytes)
	h1 := SanitizeSchemaPlainField(doc.Text("h1"), 200)
	if h1 == "" || wave2dDevRxNotFoundTitle.MatchString(h1) {
		return nil
	}
	name := h1
	ver := ""
	if m := wave2dDevRxH1Version.FindStringSubmatch(h1); len(m) == 3 {
		name = strings.TrimSpace(m[1])
		ver = strings.TrimSpace(m[2])
	}
	desc := SanitizeSchemaPlainField(wave2dDevFirstNonEmpty(
		doc.AttrOf(`meta[name="description"]`, "content"),
		doc.AttrOf(`meta[property="og:description"]`, "content"),
		doc.Text("p"),
	), 800)
	if desc == "" && ver == "" {
		return nil
	}

	title := name
	if ver != "" {
		title += " " + ver
	}
	title += " (CocoaPods)"
	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	var bullets []string
	bullets = append(bullets, "- **Ecosystem**: CocoaPods")
	if ver != "" {
		bullets = append(bullets, "- **Version**: `"+ver+"`")
	}
	bullets = append(bullets, "- **Podfile**: `pod '"+name+"'`")
	blocks = append(blocks, strings.Join(bullets, "\n"))
	if desc != "" {
		blocks = append(blocks, desc)
	}

	rec := map[string]any{
		"source":    extractorID,
		"ecosystem": "cocoapods",
		"name":      name,
		"url":       baseURL,
	}
	if ver != "" {
		rec["version"] = ver
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: sliceRunesMax(desc, 300),
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       wave2dDevExtractTrustedDomainLinksFromDoc(doc, "cocoapods.org"),
		Records:     []map[string]any{rec},
		Total:       wave2dDevIntPtr(1),
		Returned:    wave2dDevIntPtr(1),
		Truncated:   wave2dDevBoolPtr(false),
	}
}

// ── #175 OS Package Pack (Flathub, Snapcraft, AUR, Winget, Chocolatey) ──────────────────────────

func wave2dDevFormatFlathubJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2dDevIsGenericJSONError(obj) {
		return nil, false
	}
	appID := wave2dDevPlain(obj["id"], 160)
	name := wave2dDevFirstNonEmpty(wave2dDevPlain(obj["name"], 160), appID)
	if name == "" {
		return nil, false
	}
	summary := wave2dDevPlain(obj["summary"], 400)
	desc := wave2dDevHTMLFragmentToPlain(jsonScalarToString(obj["description"]), 2000)
	devName := wave2dDevPlain(obj["developer_name"], 160)
	license := wave2dDevPlain(obj["project_license"], 160)
	cats := wave2dDevStringSlice(obj["categories"], 8)

	ver := ""
	pubDate := ""
	if rels, okR := obj["releases"].([]any); okR && len(rels) > 0 {
		var stableVers, allVers []string
		dateByVer := make(map[string]string)
		for _, el := range rels {
			rm, okRM := el.(map[string]any)
			if !okRM {
				continue
			}
			rv := wave2dPlainVersion(rm["version"])
			if rv == "" {
				continue
			}
			rType := strings.ToLower(wave2dDevPlain(rm["type"], 32))
			rDate := wave2dDevUnixToISO(rm["timestamp"])
			if rDate == "" {
				rDate = wave2dDevNormalizeDate(wave2dDevPlain(rm["date"], 48))
			}
			if rDate != "" {
				dateByVer[rv] = rDate
			}
			allVers = append(allVers, rv)
			if (rType == "" || rType == "stable") && !wave2dDevIsPrerelease(rv) {
				stableVers = append(stableVers, rv)
			}
		}
		if len(stableVers) > 0 {
			ver = wave2dDevPickNewestStableVersion(stableVers)
		} else {
			ver = wave2dDevPickNewestStableVersion(allVers)
		}
		pubDate = dateByVer[ver]
	}

	homeURL := ""
	if urls, okU := obj["urls"].(map[string]any); okU {
		homeURL = wave2dDevValidHTTPS(wave2dDevPlain(urls["homepage"], 400))
	}

	title := name
	if ver != "" {
		title += " " + ver
	}
	title += " (Flathub)"
	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	var bullets []string
	if appID != "" {
		bullets = append(bullets, "- **App ID**: `"+appID+"`")
		bullets = append(bullets, "- **Install**: `flatpak install flathub "+appID+"`")
	}
	if ver != "" {
		bullets = append(bullets, "- **Latest Stable**: `"+ver+"`")
	}
	if pubDate != "" {
		bullets = append(bullets, "- **Released**: "+pubDate)
	}
	if devName != "" {
		bullets = append(bullets, "- **Developer**: "+escapeDeclMarkdownBrackets(devName))
	}
	if license != "" {
		bullets = append(bullets, "- **License**: "+escapeDeclMarkdownBrackets(license))
	}
	if len(cats) > 0 {
		bullets = append(bullets, "- **Categories**: "+strings.Join(cats, ", "))
	}
	if homeURL != "" {
		bullets = append(bullets, "- **Homepage**: "+homeURL)
	}
	blocks = append(blocks, strings.Join(bullets, "\n"))
	if summary != "" {
		blocks = append(blocks, summary)
	}
	if desc != "" && desc != summary {
		blocks = append(blocks, desc)
	}

	rec := map[string]any{
		"source":    "os-package-pack",
		"ecosystem": "flathub",
		"id":        appID,
		"name":      name,
	}
	if ver != "" {
		rec["version"] = ver
	}
	if pubDate != "" {
		rec["publishedAt"] = pubDate
	}
	var links []string
	if homeURL != "" {
		links = append(links, homeURL)
	}
	return &DeclarativeFormattedDoc{
		Title:         title,
		Description:   sliceRunesMax(wave2dDevFirstNonEmpty(summary, desc), 300),
		Author:        devName,
		PublishedTime: pubDate,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       []map[string]any{rec},
		Total:         wave2dDevIntPtr(1),
		Returned:      wave2dDevIntPtr(1),
		Truncated:     wave2dDevBoolPtr(false),
	}, true
}

func wave2dDevFormatSnapcraftJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2dDevIsGenericJSONError(obj) {
		return nil, false
	}
	if errList, okE := obj["error-list"].([]any); okE && len(errList) > 0 {
		return nil, false
	}
	snapObj, _ := obj["snap"].(map[string]any)
	name := wave2dDevFirstNonEmpty(wave2dDevPlain(obj["name"], 120), wave2dDevPlain(snapObj["name"], 120))
	if name == "" {
		return nil, false
	}
	dispTitle := wave2dDevFirstNonEmpty(wave2dDevPlain(snapObj["title"], 160), name)
	summary := wave2dDevPlain(snapObj["summary"], 400)
	desc := wave2dDevPlain(snapObj["description"], 2000)
	license := wave2dDevPlain(snapObj["license"], 160)
	publisher := ""
	if pub, okP := snapObj["publisher"].(map[string]any); okP {
		publisher = wave2dDevFirstNonEmpty(wave2dDevPlain(pub["display-name"], 160), wave2dDevPlain(pub["username"], 100))
	}

	// Rule 4: Prefer channel.risk == "stable" over candidate/beta/edge
	type snapCh struct {
		channel     string
		risk        string
		version     string
		confinement string
		releasedAt  string
		arch        string
		rank        int
	}
	riskRank := func(r string) int {
		switch strings.ToLower(r) {
		case "stable":
			return 4
		case "candidate":
			return 3
		case "beta":
			return 2
		case "edge":
			return 1
		default:
			return 0
		}
	}

	var channels []snapCh
	var chosen *snapCh
	if chMap, okC := obj["channel-map"].([]any); okC {
		for _, el := range chMap {
			cm, okCM := el.(map[string]any)
			if !okCM {
				continue
			}
			chInfo, _ := cm["channel"].(map[string]any)
			risk := wave2dDevPlain(chInfo["risk"], 32)
			chName := wave2dDevPlain(chInfo["name"], 64)
			arch := wave2dDevPlain(chInfo["architecture"], 32)
			ver := wave2dDevPlain(cm["version"], 64)
			conf := wave2dDevPlain(cm["confinement"], 32)
			relAt := wave2dDevNormalizeDate(wave2dDevPlain(chInfo["released-at"], 48))
			if ver == "" {
				continue
			}
			item := snapCh{
				channel:     chName,
				risk:        risk,
				version:     ver,
				confinement: conf,
				releasedAt:  relAt,
				arch:        arch,
				rank:        riskRank(risk),
			}
			channels = append(channels, item)
			cp := item
			if chosen == nil || item.rank > chosen.rank || (item.rank == chosen.rank && wave2dDevCompareVersions(item.version, chosen.version) > 0) {
				chosen = &cp
			}
		}
	}

	title := dispTitle
	ver := ""
	pubDate := ""
	if chosen != nil {
		ver = chosen.version
		pubDate = chosen.releasedAt
		title += " " + ver
	}
	title += " (Snapcraft)"

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	var bullets []string
	bullets = append(bullets, "- **Snap**: `"+name+"` (`sudo snap install "+name+"`)")
	if ver != "" {
		bullets = append(bullets, "- **Version**: `"+ver+"` (channel: `"+wave2dDevFirstNonEmpty(chosen.channel, chosen.risk, "stable")+"`)")
	}
	if publisher != "" {
		bullets = append(bullets, "- **Publisher**: "+escapeDeclMarkdownBrackets(publisher))
	}
	if license != "" {
		bullets = append(bullets, "- **License**: "+escapeDeclMarkdownBrackets(license))
	}
	if pubDate != "" {
		bullets = append(bullets, "- **Released**: "+pubDate)
	}
	blocks = append(blocks, strings.Join(bullets, "\n"))
	if summary != "" {
		blocks = append(blocks, summary)
	}
	if desc != "" && desc != summary {
		blocks = append(blocks, desc)
	}

	sort.SliceStable(channels, func(i, j int) bool {
		if channels[i].rank != channels[j].rank {
			return channels[i].rank > channels[j].rank
		}
		return wave2dDevCompareVersions(channels[i].version, channels[j].version) > 0
	})
	var recs []map[string]any
	var rows [][]string
	for _, ch := range channels {
		if len(recs) >= wave2dDevMaxRecords {
			break
		}
		rec := map[string]any{
			"source":    "os-package-pack",
			"ecosystem": "snapcraft",
			"name":      name,
			"channel":   wave2dDevFirstNonEmpty(ch.channel, ch.risk),
			"risk":      ch.risk,
			"version":   ch.version,
		}
		if ch.arch != "" {
			rec["arch"] = ch.arch
		}
		if ch.releasedAt != "" {
			rec["releasedAt"] = ch.releasedAt
		}
		recs = append(recs, rec)
		rows = append(rows, []string{wave2dDevFirstNonEmpty(ch.channel, ch.risk, "-"), ch.version, wave2dDevFirstNonEmpty(ch.arch, "-"), wave2dDevFirstNonEmpty(ch.confinement, "-")})
	}
	if len(rows) > 0 {
		blocks = append(blocks, "## Channels\n\n"+formatDeclarativeGFMTable([]string{"Channel", "Version", "Arch", "Confinement"}, rows))
	}
	if len(recs) == 0 {
		recs = append(recs, map[string]any{"source": "os-package-pack", "ecosystem": "snapcraft", "name": name})
	}

	total := len(channels)
	if total == 0 {
		total = len(recs)
	}
	truncated := total > len(recs)
	return &DeclarativeFormattedDoc{
		Title:         title,
		Description:   sliceRunesMax(wave2dDevFirstNonEmpty(summary, desc), 300),
		Author:        publisher,
		PublishedTime: pubDate,
		Markdown:      strings.Join(blocks, "\n\n"),
		Records:       recs,
		Total:         wave2dDevIntPtr(total),
		Returned:      wave2dDevIntPtr(len(recs)),
		Truncated:     wave2dDevBoolPtr(truncated),
	}, true
}

func wave2dDevFormatAURJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2dDevIsGenericJSONError(obj) {
		return nil, false
	}
	if strings.EqualFold(wave2dDevPlain(obj["type"], 32), "error") {
		return nil, false
	}
	results, okR := obj["results"].([]any)
	if !okR || len(results) == 0 {
		return nil, false
	}

	var recs []map[string]any
	var rows [][]string
	var links []string
	var primaryTitle, primaryDesc, primaryAuthor, primaryPub string

	for _, el := range results {
		if len(recs) >= wave2dDevMaxRecords {
			break
		}
		m, okM := el.(map[string]any)
		if !okM {
			continue
		}
		name := wave2dDevPlain(m["Name"], 160)
		ver := wave2dDevPlain(m["Version"], 64)
		if name == "" {
			continue
		}
		desc := wave2dDevPlain(m["Description"], 600)
		pkgURL := wave2dDevValidHTTPS(wave2dDevPlain(m["URL"], 400))
		aurURL := "https://aur.archlinux.org/packages/" + url.PathEscape(name)
		maintainer := wave2dDevPlain(m["Maintainer"], 120)
		licenses := wave2dDevStringSlice(m["License"], 6)
		deps := wave2dDevStringSlice(m["Depends"], 12)
		lastMod := wave2dDevUnixToISO(m["LastModified"])

		if primaryTitle == "" {
			primaryTitle = name
			if ver != "" {
				primaryTitle += " " + ver
			}
			primaryTitle += " (AUR)"
			primaryDesc = desc
			primaryAuthor = maintainer
			primaryPub = lastMod
		}
		if pkgURL != "" {
			links = append(links, pkgURL)
		}
		links = append(links, aurURL)

		rec := map[string]any{
			"source":    "os-package-pack",
			"ecosystem": "aur",
			"name":      name,
			"version":   ver,
			"url":       aurURL,
		}
		if maintainer != "" {
			rec["maintainer"] = maintainer
		}
		if len(licenses) > 0 {
			rec["licenses"] = licenses
		}
		if len(deps) > 0 {
			rec["depends"] = deps
		}
		if votes, okV := jsonValueToFloat(m["NumVotes"]); okV && votes >= 0 {
			rec["votes"] = int(votes)
		}
		if lastMod != "" {
			rec["publishedAt"] = lastMod
		}
		recs = append(recs, rec)
		rows = append(rows, []string{name, wave2dDevFirstNonEmpty(ver, "-"), wave2dDevFirstNonEmpty(maintainer, "-"), wave2dDevFirstNonEmpty(strings.Join(licenses, ", "), "-")})
	}
	if len(recs) == 0 {
		return nil, false
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(primaryTitle))
	if len(recs) == 1 {
		r0 := recs[0]
		var bullets []string
		bullets = append(bullets, "- **Ecosystem**: Arch Linux AUR")
		if v := wave2dDevPlain(r0["version"], 64); v != "" {
			bullets = append(bullets, "- **Version**: `"+v+"`")
		}
		if primaryAuthor != "" {
			bullets = append(bullets, "- **Maintainer**: "+escapeDeclMarkdownBrackets(primaryAuthor))
		}
		if primaryPub != "" {
			bullets = append(bullets, "- **Last Modified**: "+primaryPub)
		}
		blocks = append(blocks, strings.Join(bullets, "\n"))
		if primaryDesc != "" {
			blocks = append(blocks, primaryDesc)
		}
	} else {
		blocks = append(blocks, formatDeclarativeGFMTable([]string{"Package", "Version", "Maintainer", "Licenses"}, rows))
	}

	total := len(results)
	truncated := total > len(recs)
	return &DeclarativeFormattedDoc{
		Title:         primaryTitle,
		Description:   sliceRunesMax(primaryDesc, 300),
		Author:        primaryAuthor,
		PublishedTime: primaryPub,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       recs,
		Total:         wave2dDevIntPtr(total),
		Returned:      wave2dDevIntPtr(len(recs)),
		Truncated:     wave2dDevBoolPtr(truncated),
	}, true
}

func wave2dDevFormatWingetJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2dDevIsGenericJSONError(obj) {
		return nil, false
	}
	pkgObj, okP := obj["Package"].(map[string]any)
	if !okP {
		pkgObj = obj
	}
	pkgID := wave2dDevPlain(pkgObj["Id"], 160)
	latestMap, _ := pkgObj["Latest"].(map[string]any)
	name := wave2dDevFirstNonEmpty(wave2dDevPlain(latestMap["Name"], 160), wave2dDevPlain(pkgObj["Name"], 160), pkgID)
	if name == "" {
		return nil, false
	}
	publisher := wave2dDevFirstNonEmpty(wave2dDevPlain(latestMap["Publisher"], 160), wave2dDevPlain(pkgObj["Publisher"], 160))
	desc := wave2dDevFirstNonEmpty(wave2dDevPlain(latestMap["Description"], 800), wave2dDevPlain(pkgObj["Description"], 800))
	license := wave2dDevFirstNonEmpty(wave2dDevPlain(latestMap["License"], 160), wave2dDevPlain(pkgObj["License"], 160))
	homepage := wave2dDevValidHTTPS(wave2dDevFirstNonEmpty(wave2dDevPlain(latestMap["Homepage"], 400), wave2dDevPlain(pkgObj["Homepage"], 400)))
	updatedAt := wave2dDevNormalizeDate(wave2dDevPlain(pkgObj["UpdatedAt"], 48))

	verList := wave2dDevStringSlice(pkgObj["Versions"], 100)
	bestVer := wave2dDevPickNewestStableVersion(verList)
	if bestVer == "" {
		bestVer = wave2dDevPlain(pkgObj["Version"], 64)
	}

	title := name
	if bestVer != "" {
		title += " " + bestVer
	}
	title += " (Winget)"

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	var bullets []string
	if pkgID != "" {
		bullets = append(bullets, "- **Package ID**: `"+pkgID+"` (`winget install --id "+pkgID+"`)")
	}
	if bestVer != "" {
		bullets = append(bullets, "- **Latest Stable**: `"+bestVer+"`")
	}
	if publisher != "" {
		bullets = append(bullets, "- **Publisher**: "+escapeDeclMarkdownBrackets(publisher))
	}
	if license != "" {
		bullets = append(bullets, "- **License**: "+escapeDeclMarkdownBrackets(license))
	}
	if updatedAt != "" {
		bullets = append(bullets, "- **Updated**: "+updatedAt)
	}
	if homepage != "" {
		bullets = append(bullets, "- **Homepage**: "+homepage)
	}
	blocks = append(blocks, strings.Join(bullets, "\n"))
	if desc != "" {
		blocks = append(blocks, desc)
	}

	rec := map[string]any{
		"source":    "os-package-pack",
		"ecosystem": "winget",
		"id":        pkgID,
		"name":      name,
		"version":   bestVer,
	}
	if publisher != "" {
		rec["publisher"] = publisher
	}
	if updatedAt != "" {
		rec["publishedAt"] = updatedAt
	}
	var links []string
	if homepage != "" {
		links = append(links, homepage)
	}
	return &DeclarativeFormattedDoc{
		Title:         title,
		Description:   sliceRunesMax(desc, 300),
		Author:        publisher,
		PublishedTime: updatedAt,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       []map[string]any{rec},
		Total:         wave2dDevIntPtr(1),
		Returned:      wave2dDevIntPtr(1),
		Truncated:     wave2dDevBoolPtr(false),
	}, true
}

func wave2dDevFormatChocolateyODataXML(rawXML, origURL string) (*DeclarativeFormattedDoc, bool) {
	clean := strings.TrimSpace(strings.TrimPrefix(stripInvisibleAndNUL(rawXML), "\ufeff"))
	if clean == "" {
		return nil, false
	}
	probe := clean
	if len(probe) > 4096 {
		probe = probe[:4096]
	}
	low := strings.ToLower(probe)
	if strings.Contains(low, "<!doctype html") || strings.Contains(low, "<html") {
		return nil, false
	}
	if !strings.Contains(low, "<feed") && !strings.Contains(low, "<entry") {
		return nil, false
	}

	type chocoEntry struct {
		id          string
		version     string
		title       string
		description string
		authors     string
		projectURL  string
		published   string
		isLatest    bool
	}

	dec := xml.NewDecoder(strings.NewReader(clean))
	dec.Strict = false
	var stack []string
	var entries []chocoEntry
	var cur *chocoEntry
	tokens := 0

	for {
		tok, err := dec.Token()
		if err == io.EOF || err != nil {
			break
		}
		tokens++
		if tokens > wave2dDevMaxXMLTokens {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			name := strings.ToLower(t.Name.Local)
			stack = append(stack, name)
			if name == "entry" {
				cur = &chocoEntry{}
			}
		case xml.EndElement:
			name := strings.ToLower(t.Name.Local)
			if name == "entry" && cur != nil {
				if cur.id != "" || cur.title != "" {
					entries = append(entries, *cur)
				}
				cur = nil
			}
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		case xml.CharData:
			if cur == nil || len(stack) == 0 {
				continue
			}
			txt := strings.TrimSpace(string(t))
			if txt == "" {
				continue
			}
			switch stack[len(stack)-1] {
			case "id":
				if cur.id == "" && !strings.HasPrefix(txt, "http") {
					cur.id = SanitizeSchemaPlainField(txt, 140)
				}
			case "version":
				cur.version = wave2dPlainVersion(txt)
			case "title":
				if cur.title == "" {
					cur.title = SanitizeSchemaPlainField(txt, 200)
				}
			case "description":
				if cur.description == "" {
					cur.description = SanitizeSchemaPlainField(txt, 800)
				}
			case "authors":
				if cur.authors == "" {
					cur.authors = SanitizeSchemaPlainField(txt, 160)
				}
			case "projecturl":
				if cur.projectURL == "" {
					cur.projectURL = wave2dDevValidHTTPS(txt)
				}
			case "published", "lastupdated":
				if cur.published == "" {
					cur.published = wave2dDevNormalizeDate(txt)
				}
			case "islatestversion":
				cur.isLatest = strings.EqualFold(txt, "true")
			}
		}
	}
	if len(entries) == 0 {
		return nil, false
	}

	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].isLatest != entries[j].isLatest {
			return entries[i].isLatest
		}
		preI := wave2dDevIsPrerelease(entries[i].version)
		preJ := wave2dDevIsPrerelease(entries[j].version)
		if preI != preJ {
			return !preI
		}
		return wave2dDevCompareVersions(entries[i].version, entries[j].version) > 0
	})

	lead := entries[0]
	pkgName := wave2dDevFirstNonEmpty(lead.title, lead.id)
	title := pkgName
	if lead.version != "" {
		title += " " + lead.version
	}
	title += " (Chocolatey)"

	var recs []map[string]any
	var rows [][]string
	var links []string
	for _, e := range entries {
		if len(recs) >= wave2dDevMaxRecords {
			break
		}
		rec := map[string]any{
			"source":    "os-package-pack",
			"ecosystem": "chocolatey",
			"id":        wave2dDevFirstNonEmpty(e.id, e.title),
			"version":   e.version,
		}
		if e.published != "" {
			rec["publishedAt"] = e.published
		}
		if e.projectURL != "" {
			rec["url"] = e.projectURL
			links = append(links, e.projectURL)
		}
		recs = append(recs, rec)
		rows = append(rows, []string{wave2dDevFirstNonEmpty(e.id, e.title), wave2dDevFirstNonEmpty(e.version, "-"), wave2dDevFirstNonEmpty(e.published, "-")})
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	if lead.id != "" {
		blocks = append(blocks, "- **Install**: `choco install "+lead.id+"`")
	}
	if lead.description != "" {
		blocks = append(blocks, lead.description)
	}
	blocks = append(blocks, formatDeclarativeGFMTable([]string{"Package", "Version", "Published"}, rows))

	total := len(entries)
	truncated := total > len(recs)
	return &DeclarativeFormattedDoc{
		Title:         title,
		Description:   sliceRunesMax(lead.description, 300),
		Author:        lead.authors,
		PublishedTime: lead.published,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       recs,
		Total:         wave2dDevIntPtr(total),
		Returned:      wave2dDevIntPtr(len(recs)),
		Truncated:     wave2dDevBoolPtr(truncated),
	}, true
}

func wave2dDevRunChocolateyHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave2dDevMaxHTMLBytes)
	title := SanitizeSchemaPlainField(wave2dDevFirstNonEmpty(
		doc.Text("h1"),
		doc.AttrOf(`meta[property="og:title"]`, "content"),
		doc.Text("title"),
	), 280)
	if title == "" || wave2dDevRxNotFoundTitle.MatchString(title) {
		return nil
	}
	desc := SanitizeSchemaPlainField(wave2dDevFirstNonEmpty(
		doc.AttrOf(`meta[name="description"]`, "content"),
		doc.AttrOf(`meta[property="og:description"]`, "content"),
		doc.Text("#description"),
		doc.Text("main p"),
	), 1000)
	if desc == "" && doc.Text("main") == "" {
		return nil
	}

	ver := ""
	if m := wave2dDevRxH1Version.FindStringSubmatch(title); len(m) == 3 {
		ver = m[2]
	}
	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	var bullets []string
	bullets = append(bullets, "- **Ecosystem**: Chocolatey")
	if ver != "" {
		bullets = append(bullets, "- **Version**: `"+ver+"`")
	}
	bullets = append(bullets, "- **URL**: "+baseURL)
	blocks = append(blocks, strings.Join(bullets, "\n"))
	if desc != "" {
		blocks = append(blocks, desc)
	}
	rec := map[string]any{
		"source":    extractorID,
		"ecosystem": "chocolatey",
		"title":     title,
		"url":       baseURL,
	}
	if ver != "" {
		rec["version"] = ver
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: sliceRunesMax(desc, 300),
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       wave2dDevExtractTrustedDomainLinksFromDoc(doc, "community.chocolatey.org"),
		Records:     []map[string]any{rec},
		Total:       wave2dDevIntPtr(1),
		Returned:    wave2dDevIntPtr(1),
		Truncated:   wave2dDevBoolPtr(false),
	}
}

func wave2dDevRunSnapcraftHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	var title, desc, category, pubDate, osName, publisher, ver string
	scanScriptBlocksLinearSchemaGo(rawHTML, wave2dDevMaxHTMLBytes, func(attrStr, inner string) bool {
		if indexFoldASCIIExtract(attrStr, "ld+json") < 0 {
			return true
		}
		parsed, ok := decodeJSONWithNumbers([]byte(strings.TrimSpace(inner)))
		if !ok {
			return true
		}
		m, okM := parsed.(map[string]any)
		if !okM {
			return true
		}
		tp := strings.ToLower(wave2dDevPlain(m["@type"], 48))
		if tp != "softwareapplication" && tp != "mobileapplication" && tp != "webapplication" {
			return true
		}
		title = wave2dDevPlain(m["name"], 200)
		desc = wave2dDevPlain(m["description"], 1000)
		category = wave2dDevPlain(m["applicationCategory"], 100)
		osName = wave2dDevPlain(m["operatingSystem"], 100)
		pubDate = wave2dDevNormalizeDate(wave2dDevPlain(m["datePublished"], 48))
		if verCand := wave2dDevPlain(m["softwareVersion"], 64); wave2dDevIsStrictSemverVersion(verCand) {
			ver = verCand
		}
		return false
	})

	cleaned := stripScriptsStylesNoscriptDeclHTML(rawHTML)
	doc := ParseHTMLDoc(cleaned, wave2dDevMaxHTMLBytes)
	if title == "" {
		title = SanitizeSchemaPlainField(wave2dDevFirstNonEmpty(
			doc.Text("h1"),
			doc.AttrOf(`meta[property="og:title"]`, "content"),
			doc.Text("title"),
		), 200)
		title = strings.TrimSpace(strings.TrimSuffix(title, "| Snap Store"))
		title = strings.TrimSpace(strings.TrimPrefix(title, "Install "))
		title = strings.TrimSpace(strings.TrimSuffix(title, "on Linux"))
	}
	if title == "" || wave2dDevRxNotFoundTitle.MatchString(title) {
		return nil
	}
	if desc == "" {
		desc = SanitizeSchemaPlainField(wave2dDevFirstNonEmpty(
			doc.AttrOf(`meta[name="description"]`, "content"),
			doc.AttrOf(`meta[property="og:description"]`, "content"),
		), 800)
	}
	if publisher == "" {
		for _, a := range doc.Select(`a[href*="/publisher/"]`, 4) {
			if txt := SanitizeSchemaPlainField(a.Text(), 120); txt != "" {
				publisher = txt
				break
			}
		}
	}
	if desc == "" && publisher == "" {
		return nil
	}

	snapSlug := ""
	if u, err := url.Parse(baseURL); err == nil {
		segs := strings.Split(strings.Trim(u.Path, "/"), "/")
		if len(segs) == 1 && segs[0] != "" {
			snapSlug = segs[0]
		}
	}
	heading := title + " (Snap Store)"
	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(heading))
	var bullets []string
	bullets = append(bullets, "- **Ecosystem**: Snapcraft")
	if snapSlug != "" {
		bullets = append(bullets, "- **Install**: `sudo snap install "+snapSlug+"`")
	}
	if publisher != "" {
		bullets = append(bullets, "- **Publisher**: "+escapeDeclMarkdownBrackets(publisher))
	}
	if category != "" {
		bullets = append(bullets, "- **Category**: "+escapeDeclMarkdownBrackets(category))
	}
	if ver != "" {
		bullets = append(bullets, "- **Version**: `"+ver+"`")
	}
	if pubDate != "" {
		bullets = append(bullets, "- **Updated**: "+pubDate)
	}
	if osName != "" {
		bullets = append(bullets, "- **Platform**: "+escapeDeclMarkdownBrackets(osName))
	}
	blocks = append(blocks, strings.Join(bullets, "\n"))
	if desc != "" {
		blocks = append(blocks, desc)
	}

	rec := map[string]any{
		"source":    extractorID,
		"ecosystem": "snapcraft",
		"name":      title,
		"url":       baseURL,
	}
	if publisher != "" {
		rec["publisher"] = publisher
	}
	if ver != "" {
		rec["version"] = ver
	}
	if pubDate != "" {
		rec["publishedAt"] = pubDate
	}
	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         heading,
		Description:   sliceRunesMax(desc, 300),
		Author:        publisher,
		PublishedTime: pubDate,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         wave2dDevExtractTrustedDomainLinksFromDoc(doc, "snapcraft.io"),
		Records:       []map[string]any{rec},
		Total:         wave2dDevIntPtr(1),
		Returned:      wave2dDevIntPtr(1),
		Truncated:     wave2dDevBoolPtr(false),
	}
}

// ── #176 Repology JSON & HTML ───────────────────────────────────────────────────────────────────

func wave2dDevFormatRepologyJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	if obj, isObj := parsed.(map[string]any); isObj {
		if wave2dDevIsGenericJSONError(obj) {
			return nil, false
		}
		return nil, false
	}
	arr, isArr := parsed.([]any)
	if !isArr || len(arr) == 0 {
		return nil, false
	}

	type repRow struct {
		repo       string
		name       string
		version    string
		status     string
		summary    string
		licenses   []string
		vulnerable bool
		rank       int
	}
	statusRank := func(s string) int {
		switch strings.ToLower(s) {
		case "newest":
			return 5
		case "unique":
			return 4
		case "outdated":
			return 3
		case "legacy":
			return 2
		case "devel":
			return 1
		default:
			return 0
		}
	}

	var items []repRow
	for _, el := range arr {
		m, okM := el.(map[string]any)
		if !okM {
			continue
		}
		repo := wave2dDevPlain(m["repo"], 80)
		ver := wave2dDevPlain(m["version"], 64)
		name := wave2dDevFirstNonEmpty(wave2dDevPlain(m["visiblename"], 140), wave2dDevPlain(m["srcname"], 140))
		if repo == "" || ver == "" {
			continue
		}
		st := strings.ToLower(wave2dDevPlain(m["status"], 32))
		vuln, _ := m["vulnerable"].(bool)
		items = append(items, repRow{
			repo:       repo,
			name:       name,
			version:    ver,
			status:     st,
			summary:    wave2dDevPlain(m["summary"], 400),
			licenses:   wave2dDevStringSlice(m["licenses"], 5),
			vulnerable: vuln,
			rank:       statusRank(st),
		})
	}
	if len(items) == 0 {
		return nil, false
	}

	// Rule 4: Prioritize status == "newest" rows first
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].rank != items[j].rank {
			return items[i].rank > items[j].rank
		}
		return wave2dDevCompareVersions(items[i].version, items[j].version) > 0
	})

	lead := items[0]
	projName := wave2dDevFirstNonEmpty(lead.name, ExtractSlugTitleFromURL(origURL), "Repology Project")
	if u, err := url.Parse(origURL); err == nil {
		parts := strings.Split(strings.Trim(u.Path, "/"), "/")
		if len(parts) >= 2 && parts[0] == "project" && parts[1] != "" {
			projName = SanitizeSchemaPlainField(parts[1], 140)
		} else if len(parts) > 0 && parts[len(parts)-1] != "" && parts[len(parts)-1] != "versions" {
			projName = SanitizeSchemaPlainField(parts[len(parts)-1], 140)
		}
	}

	var recs []map[string]any
	var rows [][]string
	for _, it := range items {
		if len(recs) >= wave2dDevMaxRecords {
			break
		}
		rec := map[string]any{
			"source":     "repology",
			"repo":       it.repo,
			"name":       wave2dDevFirstNonEmpty(it.name, projName),
			"version":    it.version,
			"status":     it.status,
			"vulnerable": it.vulnerable,
		}
		if len(it.licenses) > 0 {
			rec["licenses"] = it.licenses
		}
		recs = append(recs, rec)
		rows = append(rows, []string{it.repo, wave2dDevFirstNonEmpty(it.name, projName), it.version, wave2dDevFirstNonEmpty(it.status, "-")})
	}

	title := projName + " " + lead.version + " (Repology)"
	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	var bullets []string
	bullets = append(bullets, "- **Newest Version**: `"+lead.version+"` (status: `"+wave2dDevFirstNonEmpty(lead.status, "unknown")+"`)")
	bullets = append(bullets, "- **Package Entries**: "+strconv.Itoa(len(items)))
	blocks = append(blocks, strings.Join(bullets, "\n"))
	if lead.summary != "" {
		blocks = append(blocks, lead.summary)
	}
	blocks = append(blocks, formatDeclarativeGFMTable([]string{"Repository", "Package", "Version", "Status"}, rows))

	total := len(items)
	truncated := total > len(recs)
	doc := &DeclarativeFormattedDoc{
		Title:       title,
		Description: sliceRunesMax(lead.summary, 300),
		Markdown:    strings.Join(blocks, "\n\n"),
		Records:     recs,
		Total:       wave2dDevIntPtr(total),
		Returned:    wave2dDevIntPtr(len(recs)),
		Truncated:   wave2dDevBoolPtr(truncated),
	}
	if truncated {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return doc, true
}

func wave2dDevRunRepologyHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave2dDevMaxHTMLBytes)
	title := SanitizeSchemaPlainField(wave2dDevFirstNonEmpty(doc.Text("h1"), doc.Text("title")), 240)
	if title == "" || wave2dDevRxNotFoundTitle.MatchString(title) {
		return nil
	}
	var recs []map[string]any
	var rows [][]string
	for _, tr := range doc.Select("tr", 40) {
		if len(recs) >= wave2dDevMaxRecords {
			break
		}
		tds := tr.Select("td", 5)
		if len(tds) < 3 {
			continue
		}
		repo := SanitizeSchemaPlainField(tds[0].Text(), 80)
		pkg := SanitizeSchemaPlainField(tds[1].Text(), 120)
		ver := SanitizeSchemaPlainField(tds[2].Text(), 64)
		if repo == "" || ver == "" {
			continue
		}
		recs = append(recs, map[string]any{"source": extractorID, "repo": repo, "name": pkg, "version": ver})
		rows = append(rows, []string{repo, pkg, ver})
	}
	bodyText := SanitizeSchemaPlainField(doc.Text("main"), 3000)
	if len(recs) == 0 && len(bodyText) < 40 {
		return nil
	}
	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	if len(rows) > 0 {
		blocks = append(blocks, formatDeclarativeGFMTable([]string{"Repository", "Package", "Version"}, rows))
	} else {
		blocks = append(blocks, bodyText)
	}
	if len(recs) == 0 {
		recs = append(recs, map[string]any{"source": extractorID, "title": title, "url": baseURL})
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    strings.Join(blocks, "\n\n"),
		Records:     recs,
		Total:       wave2dDevIntPtr(len(recs)),
		Returned:    wave2dDevIntPtr(len(recs)),
		Truncated:   wave2dDevBoolPtr(false),
	}
}

// ── #177 Official MCP Registry JSON ─────────────────────────────────────────────────────────────

func wave2dDevFormatMCPRegistryJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2dDevIsGenericJSONError(obj) {
		return nil, false
	}

	var serverWraps []any
	if arr, okS := obj["servers"].([]any); okS {
		if len(arr) == 0 {
			return nil, false
		}
		serverWraps = arr
	} else if _, okOne := obj["server"].(map[string]any); okOne {
		serverWraps = []any{obj}
	} else if name := wave2dDevPlain(obj["name"], 160); name != "" {
		serverWraps = []any{map[string]any{"server": obj}}
	}
	if len(serverWraps) == 0 {
		return nil, false
	}

	var recs []map[string]any
	var rows [][]string
	var links []string

	for _, el := range serverWraps {
		if len(recs) >= wave2dDevMaxRecords {
			break
		}
		wrap, okW := el.(map[string]any)
		if !okW {
			continue
		}
		srv, okSrv := wrap["server"].(map[string]any)
		if !okSrv {
			srv = wrap
		}
		name := wave2dDevPlain(srv["name"], 160)
		title := wave2dDevFirstNonEmpty(wave2dDevPlain(srv["title"], 160), name)
		if name == "" && title == "" {
			continue
		}
		desc := wave2dDevPlain(srv["description"], 500)
		ver := wave2dDevPlain(srv["version"], 64)
		webURL := wave2dDevValidHTTPS(wave2dDevPlain(srv["websiteUrl"], 400))
		repoURL := ""
		if repo, okRepo := srv["repository"].(map[string]any); okRepo {
			repoURL = wave2dDevValidHTTPS(wave2dDevPlain(repo["url"], 400))
		}
		var remoteURLs []string
		if remotes, okRem := srv["remotes"].([]any); okRem {
			for _, rel := range remotes {
				if rm, okRM := rel.(map[string]any); okRM {
					if ru := wave2dDevValidHTTPS(wave2dDevPlain(rm["url"], 400)); ru != "" {
						remoteURLs = append(remoteURLs, ru)
					}
				}
			}
		}
		if webURL != "" {
			links = append(links, webURL)
		}
		if repoURL != "" {
			links = append(links, repoURL)
		}
		links = append(links, remoteURLs...)

		rec := map[string]any{
			"source":    "mcp-registry",
			"name":      wave2dDevFirstNonEmpty(name, title),
			"title":     title,
			"trustTier": "official",
			"untrusted": false,
		}
		if ver != "" {
			rec["version"] = ver
		}
		if desc != "" {
			rec["description"] = desc
		}
		if webURL != "" {
			rec["websiteUrl"] = webURL
		}
		if repoURL != "" {
			rec["repositoryUrl"] = repoURL
		}
		if len(remoteURLs) > 0 {
			rec["remotes"] = remoteURLs
		}
		recs = append(recs, rec)
		rows = append(rows, []string{
			wave2dDevFirstNonEmpty(title, name),
			wave2dDevFirstNonEmpty(ver, "-"),
			"official",
			wave2dDevFirstNonEmpty(webURL, repoURL, "-"),
		})
	}
	if len(recs) == 0 {
		return nil, false
	}

	heading := "Official MCP Registry"
	if len(recs) == 1 {
		heading = wave2dDevFirstNonEmpty(wave2dDevPlain(recs[0]["title"], 160), heading)
	}
	total := len(serverWraps)
	if meta, okM := obj["metadata"].(map[string]any); okM {
		if cnt, okC := jsonValueToFloat(meta["count"]); okC && int(cnt) > total {
			total = int(cnt)
		}
	}
	truncated := total > len(recs)
	doc := &DeclarativeFormattedDoc{
		Title:     heading,
		Markdown:  "# " + escapeDeclMarkdownBrackets(heading) + "\n\n" + formatDeclarativeGFMTable([]string{"Server", "Version", "Trust Tier", "URL"}, rows),
		Links:     links,
		Records:   recs,
		Total:     wave2dDevIntPtr(total),
		Returned:  wave2dDevIntPtr(len(recs)),
		Truncated: wave2dDevBoolPtr(truncated),
	}
	if truncated {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return doc, true
}

// ── #178 Community MCP Directories (Smithery JSON & Smithery/Glama/PulseMCP HTML) ───────────────

func wave2dDevFormatSmitheryRegistryJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2dDevIsGenericJSONError(obj) {
		return nil, false
	}

	var serverObjs []any
	if arr, okS := obj["servers"].([]any); okS {
		if len(arr) == 0 {
			return nil, false
		}
		serverObjs = arr
	} else if qn := wave2dDevPlain(obj["qualifiedName"], 160); qn != "" {
		serverObjs = []any{obj}
	} else if dn := wave2dDevPlain(obj["displayName"], 160); dn != "" {
		serverObjs = []any{obj}
	}
	if len(serverObjs) == 0 {
		return nil, false
	}

	var recs []map[string]any
	var rows [][]string
	var links []string

	for _, el := range serverObjs {
		if len(recs) >= wave2dDevMaxRecords {
			break
		}
		m, okM := el.(map[string]any)
		if !okM {
			continue
		}
		qname := wave2dDevPlain(m["qualifiedName"], 160)
		title := wave2dDevFirstNonEmpty(wave2dDevPlain(m["displayName"], 160), qname)
		if title == "" {
			continue
		}
		desc := wave2dDevPlain(m["description"], 500)
		homepage := wave2dDevValidHTTPS(wave2dDevPlain(m["homepage"], 400))
		if homepage != "" {
			links = append(links, homepage)
		}
		var connURLs []string
		if conns, okC := m["connections"].([]any); okC {
			for _, cel := range conns {
				if cm, okCM := cel.(map[string]any); okCM {
					if du := wave2dDevValidHTTPS(wave2dDevPlain(cm["deploymentUrl"], 400)); du != "" {
						connURLs = append(connURLs, du)
						links = append(links, du)
					}
				}
			}
		}

		// #178 invariant: EVERY community directory record MUST carry trustTier="community", untrusted=true
		rec := map[string]any{
			"source":        "mcp-directories",
			"directory":     "smithery",
			"qualifiedName": qname,
			"title":         title,
			"trustTier":     "community",
			"untrusted":     true,
		}
		if desc != "" {
			rec["description"] = desc
		}
		if homepage != "" {
			rec["homepage"] = homepage
		}
		if len(connURLs) > 0 {
			rec["remotes"] = connURLs
		}
		recs = append(recs, rec)
		rows = append(rows, []string{title, wave2dDevFirstNonEmpty(qname, "-"), "community (untrusted)", wave2dDevFirstNonEmpty(homepage, "-")})
	}
	if len(recs) == 0 {
		return nil, false
	}

	heading := "Community MCP Directory — Smithery"
	if len(recs) == 1 {
		heading = wave2dDevFirstNonEmpty(wave2dDevPlain(recs[0]["title"], 160), heading)
	}
	total := len(serverObjs)
	if pag, okP := obj["pagination"].(map[string]any); okP {
		if tc, okTC := jsonValueToFloat(pag["totalCount"]); okTC && int(tc) > total {
			total = int(tc)
		}
	}
	truncated := total > len(recs)
	return &DeclarativeFormattedDoc{
		Title:     heading,
		Markdown:  "# " + escapeDeclMarkdownBrackets(heading) + "\n\n" + formatDeclarativeGFMTable([]string{"Server", "Slug", "Trust Tier", "URL"}, rows),
		Links:     links,
		Records:   recs,
		Total:     wave2dDevIntPtr(total),
		Returned:  wave2dDevIntPtr(len(recs)),
		Truncated: wave2dDevBoolPtr(truncated),
	}, true
}

func wave2dDevRunMCPDirectoryHTML(rawHTML, baseURL, host, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave2dDevMaxHTMLBytes)
	title := SanitizeSchemaPlainField(wave2dDevFirstNonEmpty(
		doc.Text("h1"),
		doc.AttrOf(`meta[property="og:title"]`, "content"),
		doc.Text("title"),
	), 240)
	if title == "" || wave2dDevRxNotFoundTitle.MatchString(title) {
		return nil
	}
	dirName := "community-directory"
	switch {
	case wave2dDevHostMatchesAny(host, "glama.ai"):
		dirName = "glama"
	case wave2dDevHostMatchesAny(host, "pulsemcp.com"):
		dirName = "pulsemcp"
	case wave2dDevHostMatchesAny(host, "smithery.ai"):
		dirName = "smithery"
	}

	var recs []map[string]any
	var rows [][]string
	var links []string
	seenURLs := make(map[string]bool)

	for _, a := range doc.Select("a[href]", 120) {
		if len(recs) >= wave2dDevMaxRecords {
			break
		}
		rawHref, _ := a.Attr("href")
		href := strings.TrimSpace(rawHref)
		if href == "" {
			continue
		}
		isServerLink := strings.Contains(href, "/mcp/servers/") ||
			strings.Contains(href, "/servers/") ||
			strings.Contains(href, "/server/")
		if !isServerLink {
			continue
		}
		fullURL := href
		if strings.HasPrefix(href, "/") {
			fullURL = "https://" + host + href
		}
		validURL := wave2dDevValidHTTPS(fullURL)
		if validURL == "" || seenURLs[validURL] {
			continue
		}
		seenURLs[validURL] = true
		label := SanitizeSchemaPlainField(a.Text(), 160)
		if label == "" {
			label = ExtractSlugTitleFromURL(validURL)
		}
		if label == "" {
			continue
		}
		links = append(links, validURL)
		recs = append(recs, map[string]any{
			"source":    extractorID,
			"directory": dirName,
			"title":     label,
			"url":       validURL,
			"trustTier": "community",
			"untrusted": true,
		})
		rows = append(rows, []string{label, dirName, "community (untrusted)", validURL})
	}

	desc := SanitizeSchemaPlainField(wave2dDevFirstNonEmpty(
		doc.AttrOf(`meta[property="og:description"]`, "content"),
		doc.AttrOf(`meta[name="description"]`, "content"),
	), 600)
	if len(recs) == 0 {
		bodyText := SanitizeSchemaPlainField(doc.Text("main"), 3000)
		if bodyText == "" && desc == "" {
			return nil
		}
		recs = append(recs, map[string]any{
			"source":    extractorID,
			"directory": dirName,
			"title":     title,
			"url":       baseURL,
			"trustTier": "community",
			"untrusted": true,
		})
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	blocks = append(blocks, "- **Directory**: "+dirName+"\n- **Trust Tier**: `community` (`untrusted: true`)")
	if desc != "" {
		blocks = append(blocks, desc)
	}
	if len(rows) > 0 {
		blocks = append(blocks, formatDeclarativeGFMTable([]string{"Server", "Directory", "Trust Tier", "URL"}, rows))
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: sliceRunesMax(desc, 300),
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     recs,
		Total:       wave2dDevIntPtr(len(recs)),
		Returned:    wave2dDevIntPtr(len(recs)),
		Truncated:   wave2dDevBoolPtr(false),
	}
}

// ── #179 API Docs Portals (OpenAPI/Postman JSON & Redocly/Postman/Stoplight HTML) ───────────────

func wave2dDevFormatOpenAPIPostmanJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2dDevIsGenericJSONError(obj) {
		return nil, false
	}

	// Case 1: Postman Collection v2.x
	if info, okInfo := obj["info"].(map[string]any); okInfo {
		schema := wave2dDevPlain(info["schema"], 200)
		if _, hasPM := info["_postman_id"]; hasPM || strings.Contains(strings.ToLower(schema), "getpostman.com") {
			title := wave2dDevFirstNonEmpty(wave2dDevPlain(info["name"], 200), "Postman Collection")
			desc := wave2dDevPlain(info["description"], 800)
			var recs []map[string]any
			var rows [][]string
			var walkItems func(items []any, depth int)
			walkItems = func(items []any, depth int) {
				if depth > 6 {
					return
				}
				for _, el := range items {
					if len(recs) >= wave2dDevMaxRecords {
						return
					}
					im, okIM := el.(map[string]any)
					if !okIM {
						continue
					}
					if sub, okSub := im["item"].([]any); okSub {
						walkItems(sub, depth+1)
						continue
					}
					reqName := wave2dDevPlain(im["name"], 160)
					reqMap, _ := im["request"].(map[string]any)
					method := strings.ToUpper(wave2dDevPlain(reqMap["method"], 16))
					rawURL := ""
					switch uv := reqMap["url"].(type) {
					case string:
						rawURL = wave2dDevPlain(uv, 300)
					case map[string]any:
						rawURL = wave2dDevPlain(uv["raw"], 300)
					}
					if reqName == "" && rawURL == "" {
						continue
					}
					recs = append(recs, map[string]any{
						"source": "api-docs-portals",
						"format": "postman",
						"method": wave2dDevFirstNonEmpty(method, "GET"),
						"name":   reqName,
						"url":    rawURL,
					})
					rows = append(rows, []string{wave2dDevFirstNonEmpty(method, "GET"), wave2dDevFirstNonEmpty(rawURL, "-"), wave2dDevFirstNonEmpty(reqName, "-")})
				}
			}
			if items, okItems := obj["item"].([]any); okItems {
				walkItems(items, 0)
			}
			var blocks []string
			blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
			if desc != "" {
				blocks = append(blocks, desc)
			}
			if len(rows) > 0 {
				blocks = append(blocks, formatDeclarativeGFMTable([]string{"Method", "URL", "Operation"}, rows))
			}
			if len(recs) == 0 {
				recs = append(recs, map[string]any{"source": "api-docs-portals", "format": "postman", "title": title})
			}
			return &DeclarativeFormattedDoc{
				Title:       title,
				Description: sliceRunesMax(desc, 300),
				Markdown:    strings.Join(blocks, "\n\n"),
				Records:     recs,
				Total:       wave2dDevIntPtr(len(recs)),
				Returned:    wave2dDevIntPtr(len(recs)),
				Truncated:   wave2dDevBoolPtr(false),
			}, true
		}
	}

	// Case 2: OpenAPI 3.x or Swagger 2.0 JSON
	oaVer := wave2dDevPlain(obj["openapi"], 32)
	swVer := wave2dDevPlain(obj["swagger"], 32)
	if oaVer == "" && swVer == "" {
		return nil, false
	}
	info, _ := obj["info"].(map[string]any)
	title := wave2dDevFirstNonEmpty(wave2dDevPlain(info["title"], 200), "OpenAPI Specification")
	apiVer := wave2dDevPlain(info["version"], 48)
	desc := wave2dDevPlain(info["description"], 800)

	var serverURLs []string
	if srvs, okS := obj["servers"].([]any); okS {
		for _, el := range srvs {
			if sm, okSM := el.(map[string]any); okSM {
				if su := wave2dDevValidHTTPS(wave2dDevPlain(sm["url"], 300)); su != "" {
					serverURLs = append(serverURLs, su)
				}
			}
		}
	}

	var pathKeys []string
	pathsMap, _ := obj["paths"].(map[string]any)
	for k := range pathsMap {
		pathKeys = append(pathKeys, k)
	}
	sort.Strings(pathKeys)

	var recs []map[string]any
	var rows [][]string
	totalOps := 0
	httpMethods := []string{"get", "post", "put", "patch", "delete", "head", "options"}
	for _, p := range pathKeys {
		pm, okPM := pathsMap[p].(map[string]any)
		if !okPM {
			continue
		}
		for _, meth := range httpMethods {
			op, okOp := pm[meth].(map[string]any)
			if !okOp {
				continue
			}
			totalOps++
			if len(recs) >= wave2dDevMaxRecords {
				continue
			}
			summary := wave2dDevFirstNonEmpty(wave2dDevPlain(op["summary"], 160), wave2dDevPlain(op["operationId"], 120))
			recs = append(recs, map[string]any{
				"source":  "api-docs-portals",
				"format":  "openapi",
				"method":  strings.ToUpper(meth),
				"path":    p,
				"summary": summary,
			})
			rows = append(rows, []string{strings.ToUpper(meth), "`" + p + "`", wave2dDevFirstNonEmpty(summary, "-")})
		}
	}
	if len(recs) == 0 {
		recs = append(recs, map[string]any{"source": "api-docs-portals", "format": "openapi", "title": title, "version": apiVer})
	}

	fullTitle := title
	if apiVer != "" {
		fullTitle += " " + apiVer
	}
	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(fullTitle))
	var bullets []string
	if oaVer != "" {
		bullets = append(bullets, "- **Spec**: OpenAPI `"+oaVer+"`")
	} else {
		bullets = append(bullets, "- **Spec**: Swagger `"+swVer+"`")
	}
	if len(serverURLs) > 0 {
		bullets = append(bullets, "- **Servers**: "+strings.Join(serverURLs, ", "))
	}
	bullets = append(bullets, "- **Operations**: "+strconv.Itoa(totalOps))
	blocks = append(blocks, strings.Join(bullets, "\n"))
	if desc != "" {
		blocks = append(blocks, desc)
	}
	if len(rows) > 0 {
		blocks = append(blocks, formatDeclarativeGFMTable([]string{"Method", "Path", "Summary"}, rows))
	}

	total := totalOps
	if total == 0 {
		total = len(recs)
	}
	truncated := total > len(recs)
	outTitle := title
	outDesc := sliceRunesMax(desc, 300)
	outMd := strings.Join(blocks, "\n\n")
	if rawJSON, err := json.Marshal(obj); err == nil {
		if oaDoc := FormatOpenAPISpecToMarkdown(string(rawJSON), origURL); oaDoc != nil && oaDoc.Markdown != "" {
			if oaDoc.Title != "" {
				outTitle = oaDoc.Title
			}
			if oaDoc.Description != "" {
				outDesc = oaDoc.Description
			}
			outMd = oaDoc.Markdown
		}
	}
	doc := &DeclarativeFormattedDoc{
		Title:       outTitle,
		Description: outDesc,
		Markdown:    outMd,
		Links:       serverURLs,
		Records:     recs,
		Total:       wave2dDevIntPtr(total),
		Returned:    wave2dDevIntPtr(len(recs)),
		Truncated:   wave2dDevBoolPtr(truncated),
	}
	if truncated {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return doc, true
}

func wave2dDevRunAPIDocsPortalHTML(rawHTML, baseURL, host, extractorID string) *DeclarativePostFetchResult {
	probe := rawHTML
	if len(probe) > 256*1024 {
		probe = probe[:256*1024]
	}
	isKnownHost := wave2dDevHostMatchesAny(host, "redocly.com", "postman.com", "stoplight.io", "swagger.io", "openapis.org")
	hasPortalMarker := containsAnyFoldASCIIExtract(probe,
		"<redoc",
		"spec-url=",
		"__redoc_state__",
		"redocly",
		"elements-api",
		"stoplight",
		"postman-public",
		"data-spec-url",
	)
	if !isKnownHost && !hasPortalMarker {
		return nil
	}
	if wave2dDevHasNegativeHTMLShell(rawHTML, baseURL) {
		return nil
	}

	cleaned := stripScriptsStylesNoscriptDeclHTML(rawHTML)
	doc := ParseHTMLDoc(cleaned, wave2dDevMaxHTMLBytes)
	title := SanitizeSchemaPlainField(wave2dDevFirstNonEmpty(
		doc.Text("h1"),
		doc.AttrOf(`meta[property="og:title"]`, "content"),
		doc.Text("title"),
	), 260)
	if title == "" || wave2dDevRxNotFoundTitle.MatchString(title) {
		return nil
	}
	specURL := wave2dDevValidHTTPS(wave2dDevFirstNonEmpty(
		doc.AttrOf("redoc", "spec-url"),
		doc.AttrOf("elements-api", "apiDescriptionUrl"),
	))
	desc := SanitizeSchemaPlainField(wave2dDevFirstNonEmpty(
		doc.AttrOf(`meta[name="description"]`, "content"),
		doc.AttrOf(`meta[property="og:description"]`, "content"),
	), 600)
	body := ""
	for _, sel := range []string{"main", "article", "body"} {
		if t := SanitizeSchemaPlainField(doc.Text(sel), 8000); t != "" {
			body = t
			break
		}
	}
	if specURL == "" && desc == "" && len(body) < 40 {
		return nil
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	var bullets []string
	bullets = append(bullets, "- **Portal URL**: "+baseURL)
	if specURL != "" {
		bullets = append(bullets, "- **OpenAPI Spec URL**: "+specURL)
	}
	blocks = append(blocks, strings.Join(bullets, "\n"))
	if desc != "" {
		blocks = append(blocks, desc)
	}
	if body != "" && body != desc {
		blocks = append(blocks, body)
	}
	var links []string
	if specURL != "" {
		links = append(links, specURL)
	}
	links = append(links, wave2dDevExtractTrustedDomainLinksFromDoc(doc, host)...)

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: sliceRunesMax(desc, 300),
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     []map[string]any{{"source": extractorID, "title": title, "url": baseURL, "specUrl": specURL}},
		Total:       wave2dDevIntPtr(1),
		Returned:    wave2dDevIntPtr(1),
		Truncated:   wave2dDevBoolPtr(false),
	}
}

// ── #180 Kaggle JSON & HTML ─────────────────────────────────────────────────────────────────────

func wave2dDevFormatKaggleJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	if arr, isArr := parsed.([]any); isArr {
		if len(arr) == 0 {
			return nil, false
		}
		var recs []map[string]any
		var rows [][]string
		var links []string
		for _, el := range arr {
			if len(recs) >= wave2dDevMaxRecords {
				break
			}
			m, okM := el.(map[string]any)
			if !okM || wave2dDevIsGenericJSONError(m) {
				continue
			}
			ref := wave2dDevFirstNonEmpty(wave2dDevPlain(m["ref"], 160), wave2dDevPlain(m["slug"], 160))
			title := wave2dDevFirstNonEmpty(wave2dDevPlain(m["titleNullable"], 200), wave2dDevPlain(m["title"], 200), ref)
			if title == "" {
				continue
			}
			creator := wave2dDevFirstNonEmpty(wave2dDevPlain(m["creatorNameNullable"], 120), wave2dDevPlain(m["creatorName"], 120))
			lic := wave2dDevFirstNonEmpty(wave2dDevPlain(m["licenseNameNullable"], 100), wave2dDevPlain(m["licenseName"], 100))
			itemURL := wave2dDevValidHTTPS(wave2dDevFirstNonEmpty(wave2dDevPlain(m["urlNullable"], 400), wave2dDevPlain(m["url"], 400)))
			if itemURL == "" && ref != "" {
				itemURL = "https://www.kaggle.com/datasets/" + ref
			}
			if itemURL != "" {
				links = append(links, itemURL)
			}
			rec := map[string]any{
				"source": "kaggle",
				"ref":    ref,
				"title":  title,
			}
			if creator != "" {
				rec["creator"] = creator
			}
			if lic != "" {
				rec["license"] = lic
			}
			if itemURL != "" {
				rec["url"] = itemURL
			}
			recs = append(recs, rec)
			rows = append(rows, []string{title, wave2dDevFirstNonEmpty(ref, "-"), wave2dDevFirstNonEmpty(creator, "-"), wave2dDevFirstNonEmpty(lic, "-")})
		}
		if len(recs) == 0 {
			return nil, false
		}
		total := len(arr)
		truncated := total > len(recs)
		doc := &DeclarativeFormattedDoc{
			Title:     "Kaggle Datasets & Resources",
			Markdown:  "# Kaggle Datasets & Resources\n\n" + formatDeclarativeGFMTable([]string{"Title", "Ref", "Creator", "License"}, rows),
			Links:     links,
			Records:   recs,
			Total:     wave2dDevIntPtr(total),
			Returned:  wave2dDevIntPtr(len(recs)),
			Truncated: wave2dDevBoolPtr(truncated),
		}
		if truncated {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return doc, true
	}

	obj, ok := parsed.(map[string]any)
	if !ok || wave2dDevIsGenericJSONError(obj) {
		return nil, false
	}
	ref := wave2dDevFirstNonEmpty(wave2dDevPlain(obj["ref"], 160), wave2dDevPlain(obj["slug"], 160))
	title := wave2dDevFirstNonEmpty(wave2dDevPlain(obj["titleNullable"], 240), wave2dDevPlain(obj["title"], 240), ref)
	if title == "" {
		return nil, false
	}
	subtitle := wave2dDevFirstNonEmpty(wave2dDevPlain(obj["subtitleNullable"], 400), wave2dDevPlain(obj["subtitle"], 400))
	desc := wave2dDevFirstNonEmpty(wave2dDevPlain(obj["descriptionNullable"], 1500), wave2dDevPlain(obj["description"], 1500), subtitle)
	creator := wave2dDevFirstNonEmpty(wave2dDevPlain(obj["creatorNameNullable"], 120), wave2dDevPlain(obj["creatorName"], 120))
	lic := wave2dDevFirstNonEmpty(wave2dDevPlain(obj["licenseNameNullable"], 120), wave2dDevPlain(obj["licenseName"], 120))
	itemURL := wave2dDevValidHTTPS(wave2dDevFirstNonEmpty(wave2dDevPlain(obj["urlNullable"], 400), wave2dDevPlain(obj["url"], 400)))
	if itemURL == "" && ref != "" {
		itemURL = "https://www.kaggle.com/datasets/" + ref
	}
	pubDate := wave2dDevNormalizeDate(wave2dDevFirstNonEmpty(wave2dDevPlain(obj["lastUpdated"], 48), wave2dDevPlain(obj["creationDate"], 48)))

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	var bullets []string
	if ref != "" {
		bullets = append(bullets, "- **Ref**: `"+ref+"`")
	}
	if creator != "" {
		bullets = append(bullets, "- **Creator**: "+escapeDeclMarkdownBrackets(creator))
	}
	if lic != "" {
		bullets = append(bullets, "- **License**: "+escapeDeclMarkdownBrackets(lic))
	}
	if ver, okV := jsonValueToFloat(obj["currentVersionNumber"]); okV && ver > 0 {
		bullets = append(bullets, "- **Version**: `v"+strconv.Itoa(int(ver))+"`")
	}
	if ur, okU := jsonValueToFloat(obj["usabilityRating"]); okU && ur > 0 {
		bullets = append(bullets, fmt.Sprintf("- **Usability Rating**: %.2f", ur))
	}
	if itemURL != "" {
		bullets = append(bullets, "- **URL**: "+itemURL)
	}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if desc != "" {
		blocks = append(blocks, desc)
	}

	rec := map[string]any{
		"source": "kaggle",
		"ref":    ref,
		"title":  title,
	}
	if creator != "" {
		rec["creator"] = creator
	}
	if lic != "" {
		rec["license"] = lic
	}
	if itemURL != "" {
		rec["url"] = itemURL
	}
	var links []string
	if itemURL != "" {
		links = append(links, itemURL)
	}
	return &DeclarativeFormattedDoc{
		Title:         title,
		Description:   sliceRunesMax(wave2dDevFirstNonEmpty(subtitle, desc), 300),
		Author:        creator,
		PublishedTime: pubDate,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       []map[string]any{rec},
		Total:         wave2dDevIntPtr(1),
		Returned:      wave2dDevIntPtr(1),
		Truncated:     wave2dDevBoolPtr(false),
	}, true
}

func wave2dDevRunKaggleHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave2dDevMaxHTMLBytes)
	var title, desc, author, pubDate string
	for _, ld := range ExtractJSONLDObjects(rawHTML, 25) {
		t := strings.ToLower(jsonScalarToString(ld["@type"]))
		if strings.Contains(t, "dataset") || strings.Contains(t, "creativework") {
			title = wave2dDevPlain(ld["name"], 260)
			desc = wave2dDevPlain(ld["description"], 1000)
			pubDate = wave2dDevNormalizeDate(wave2dDevPlain(ld["dateModified"], 48))
			if cr, okC := ld["creator"].(map[string]any); okC {
				author = wave2dDevPlain(cr["name"], 120)
			}
			break
		}
	}
	if title == "" {
		title = SanitizeSchemaPlainField(wave2dDevFirstNonEmpty(
			doc.AttrOf(`meta[property="og:title"]`, "content"),
			doc.Text("h1"),
			doc.Text("title"),
		), 260)
	}
	if title == "" || wave2dDevRxNotFoundTitle.MatchString(title) || wave2dDevRxGenericTitle.MatchString(title) {
		return nil
	}
	if desc == "" {
		desc = SanitizeSchemaPlainField(wave2dDevFirstNonEmpty(
			doc.AttrOf(`meta[property="og:description"]`, "content"),
			doc.AttrOf(`meta[name="description"]`, "content"),
		), 600)
	}
	if desc == "" && len(strings.TrimSpace(doc.Text("main"))) < 40 {
		return nil
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	var bullets []string
	if author != "" {
		bullets = append(bullets, "- **Creator**: "+escapeDeclMarkdownBrackets(author))
	}
	if pubDate != "" {
		bullets = append(bullets, "- **Updated**: "+pubDate)
	}
	bullets = append(bullets, "- **URL**: "+baseURL)
	blocks = append(blocks, strings.Join(bullets, "\n"))
	if desc != "" {
		blocks = append(blocks, desc)
	}

	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Description:   sliceRunesMax(desc, 300),
		Author:        author,
		PublishedTime: pubDate,
		Markdown:      strings.Join(blocks, "\n\n"),
		Records:       []map[string]any{{"source": extractorID, "title": title, "url": baseURL}},
		Total:         wave2dDevIntPtr(1),
		Returned:      wave2dDevIntPtr(1),
		Truncated:     wave2dDevBoolPtr(false),
	}
}

// ── #181 Model Hub Pack (Replicate & Civitai HTML) ──────────────────────────────────────────────

func wave2dDevRunReplicateHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave2dDevMaxHTMLBytes)
	var title, owner, name, desc, hardware, latestVerID, githubURL, licenseURL string
	var runCount int

	scanScriptBlocksLinearSchemaGo(rawHTML, wave2dDevMaxHTMLBytes, func(attrStr, inner string) bool {
		lowAttr := strings.ToLower(attrStr)
		if !strings.Contains(lowAttr, "application/json") {
			return true
		}
		trimmed := strings.TrimSpace(inner)
		if !strings.HasPrefix(trimmed, "{") {
			return true
		}
		parsed, ok := decodeJSONWithNumbers([]byte(trimmed))
		if !ok {
			return true
		}
		m, okM := parsed.(map[string]any)
		if !okM {
			return true
		}
		mod, okMod := m["model"].(map[string]any)
		if !okMod {
			return true
		}
		owner = wave2dDevPlain(mod["owner"], 100)
		name = wave2dDevPlain(mod["name"], 140)
		desc = wave2dDevPlain(mod["description"], 800)
		hardware = wave2dDevPlain(mod["default_example_hardware"], 120)
		if hardware == "" {
			hardware = wave2dDevPlain(mod["hardware"], 120)
		}
		githubURL = wave2dDevValidHTTPS(wave2dDevPlain(mod["github_url"], 300))
		licenseURL = wave2dDevValidHTTPS(wave2dDevPlain(mod["license_url"], 300))
		if rc, okRC := jsonValueToFloat(mod["run_count"]); okRC && rc >= 0 {
			runCount = int(rc)
		}
		if lv, okLV := mod["latest_version"].(map[string]any); okLV {
			latestVerID = wave2dDevPlain(lv["id"], 96)
		}
		return false
	})

	if owner != "" && name != "" {
		title = owner + "/" + name
	}
	if title == "" {
		title = SanitizeSchemaPlainField(wave2dDevFirstNonEmpty(
			doc.AttrOf(`meta[property="og:title"]`, "content"),
			doc.Text("h1"),
			doc.Text("title"),
		), 240)
	}
	if title == "" || wave2dDevRxNotFoundTitle.MatchString(title) {
		return nil
	}
	if desc == "" {
		desc = SanitizeSchemaPlainField(wave2dDevFirstNonEmpty(
			doc.AttrOf(`meta[property="og:description"]`, "content"),
			doc.AttrOf(`meta[name="description"]`, "content"),
		), 600)
	}
	if desc == "" && latestVerID == "" && len(strings.TrimSpace(doc.Text("main"))) < 40 {
		return nil
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	var bullets []string
	bullets = append(bullets, "- **Hub**: Replicate")
	if latestVerID != "" {
		bullets = append(bullets, "- **Latest Version ID**: `"+latestVerID+"`")
	}
	if hardware != "" {
		bullets = append(bullets, "- **Hardware**: `"+hardware+"`")
	}
	if runCount > 0 {
		bullets = append(bullets, "- **Run Count**: "+strconv.Itoa(runCount))
	}
	if githubURL != "" {
		bullets = append(bullets, "- **GitHub**: "+githubURL)
	}
	if licenseURL != "" {
		bullets = append(bullets, "- **License**: "+licenseURL)
	}
	blocks = append(blocks, strings.Join(bullets, "\n"))
	if desc != "" {
		blocks = append(blocks, desc)
	}

	var links []string
	for _, lk := range []string{baseURL, githubURL, licenseURL} {
		if u := wave2dDevValidHTTPS(lk); u != "" {
			links = append(links, u)
		}
	}
	rec := map[string]any{
		"source": extractorID,
		"hub":    "replicate",
		"title":  title,
		"url":    baseURL,
	}
	if latestVerID != "" {
		rec["versionId"] = latestVerID
		if wave2dDevIsStrictSemverVersion(latestVerID) {
			rec["version"] = latestVerID
		}
	}
	if hardware != "" {
		rec["hardware"] = hardware
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: sliceRunesMax(desc, 300),
		Author:      owner,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     []map[string]any{rec},
		Total:       wave2dDevIntPtr(1),
		Returned:    wave2dDevIntPtr(1),
		Truncated:   wave2dDevBoolPtr(false),
	}
}

func wave2dDevRunCivitaiHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave2dDevMaxHTMLBytes)
	var title, modelType, creator, desc, latestVer, baseModel, pubDate string
	var tags []string
	var nextDataPresent bool

	scanScriptBlocksLinearSchemaGo(rawHTML, wave2dDevMaxHTMLBytes, func(attrStr, inner string) bool {
		if !strings.Contains(strings.ToLower(attrStr), "__next_data__") {
			return true
		}
		nextDataPresent = true
		parsed, ok := decodeJSONWithNumbers([]byte(strings.TrimSpace(inner)))
		if !ok {
			return false
		}
		var scan func(v any, depth int)
		scan = func(v any, depth int) {
			if depth > 12 || title != "" {
				return
			}
			switch tv := v.(type) {
			case map[string]any:
				if _, hasMV := tv["modelVersions"]; hasMV && tv["name"] != nil {
					title = wave2dDevPlain(tv["name"], 240)
					modelType = wave2dDevPlain(tv["type"], 64)
					desc = wave2dDevHTMLFragmentToPlain(jsonScalarToString(tv["description"]), 1500)
					if cr, okCR := tv["creator"].(map[string]any); okCR {
						creator = wave2dDevPlain(cr["username"], 120)
					}
					tags = wave2dDevStringSlice(tv["tags"], 10)
					if mvs, okMVs := tv["modelVersions"].([]any); okMVs {
						for _, vel := range mvs {
							if vm, okVM := vel.(map[string]any); okVM {
								st := strings.ToLower(wave2dDevPlain(vm["status"], 32))
								if st == "draft" {
									continue
								}
								latestVer = wave2dDevPlain(vm["name"], 120)
								baseModel = wave2dDevPlain(vm["baseModel"], 80)
								pubDate = wave2dDevNormalizeDate(wave2dDevPlain(vm["publishedAt"], 48))
								break
							}
						}
					}
					return
				}
				for _, child := range tv {
					scan(child, depth+1)
					if title != "" {
						return
					}
				}
			case []any:
				for i, child := range tv {
					if i >= 20 || title != "" {
						break
					}
					scan(child, depth+1)
				}
			}
		}
		scan(parsed, 0)
		return false
	})

	if title == "" {
		title = SanitizeSchemaPlainField(wave2dDevFirstNonEmpty(
			doc.AttrOf(`meta[property="og:title"]`, "content"),
			doc.Text("h1"),
			doc.Text("title"),
		), 240)
	}
	if title == "" || wave2dDevRxNotFoundTitle.MatchString(title) || wave2dDevRxGenericTitle.MatchString(title) {
		return nil
	}
	if desc == "" {
		desc = SanitizeSchemaPlainField(wave2dDevFirstNonEmpty(
			doc.AttrOf(`meta[property="og:description"]`, "content"),
			doc.AttrOf(`meta[name="description"]`, "content"),
		), 600)
	}
	// Reject NSFW/login-gated shells where __NEXT_DATA__ lacks model data and no OG description exists
	if nextDataPresent && modelType == "" && latestVer == "" && desc == "" {
		return nil
	}
	if desc == "" && latestVer == "" && len(strings.TrimSpace(doc.Text("main"))) < 40 {
		return nil
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	var bullets []string
	bullets = append(bullets, "- **Hub**: Civitai")
	if modelType != "" {
		bullets = append(bullets, "- **Type**: `"+modelType+"`")
	}
	if latestVer != "" {
		bullets = append(bullets, "- **Latest Version**: "+escapeDeclMarkdownBrackets(latestVer))
	}
	if baseModel != "" {
		bullets = append(bullets, "- **Base Model**: `"+baseModel+"`")
	}
	if creator != "" {
		bullets = append(bullets, "- **Creator**: "+escapeDeclMarkdownBrackets(creator))
	}
	if pubDate != "" {
		bullets = append(bullets, "- **Published**: "+pubDate)
	}
	if len(tags) > 0 {
		bullets = append(bullets, "- **Tags**: "+strings.Join(tags, ", "))
	}
	blocks = append(blocks, strings.Join(bullets, "\n"))
	if desc != "" {
		blocks = append(blocks, desc)
	}

	rec := map[string]any{
		"source": extractorID,
		"hub":    "civitai",
		"title":  title,
		"url":    baseURL,
	}
	if modelType != "" {
		rec["type"] = modelType
	}
	if latestVer != "" {
		if wave2dDevIsStrictSemverVersion(latestVer) {
			rec["version"] = latestVer
		} else {
			rec["versionName"] = latestVer
		}
	}
	if baseModel != "" {
		rec["baseModel"] = baseModel
	}
	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Description:   sliceRunesMax(desc, 300),
		Author:        creator,
		PublishedTime: pubDate,
		Markdown:      strings.Join(blocks, "\n\n"),
		Records:       []map[string]any{rec},
		Total:         wave2dDevIntPtr(1),
		Returned:      wave2dDevIntPtr(1),
		Truncated:     wave2dDevBoolPtr(false),
	}
}

// ── #182 Edge & Cloud Changelogs (RSS 2.0, Atom 1.0 & HTML) ─────────────────────────────────────

func wave2dDevFormatChangelogFeedXML(rawXML, origURL string) (*DeclarativeFormattedDoc, bool) {
	clean := strings.TrimSpace(strings.TrimPrefix(stripInvisibleAndNUL(rawXML), "\ufeff"))
	if clean == "" {
		return nil, false
	}
	probe := clean
	if len(probe) > 4096 {
		probe = probe[:4096]
	}
	low := strings.ToLower(probe)
	if strings.Contains(low, "<!doctype html") || strings.Contains(low, "<html") {
		return nil, false
	}
	if !strings.Contains(low, "<rss") && !strings.Contains(low, "<feed") && !strings.Contains(low, "<channel") {
		return nil, false
	}

	type feedItem struct {
		title   string
		link    string
		pubDate string
		summary string
	}

	dec := xml.NewDecoder(strings.NewReader(clean))
	dec.Strict = false
	var stack []string
	var channelTitle, channelLink, channelDesc string
	var items []feedItem
	var cur *feedItem
	tokens := 0

	for {
		tok, err := dec.Token()
		if err == io.EOF || err != nil {
			break
		}
		tokens++
		if tokens > wave2dDevMaxXMLTokens {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			name := strings.ToLower(t.Name.Local)
			stack = append(stack, name)
			if name == "item" || name == "entry" {
				cur = &feedItem{}
			} else if cur != nil && name == "link" {
				for _, attr := range t.Attr {
					if strings.EqualFold(attr.Name.Local, "href") && cur.link == "" {
						cur.link = wave2dDevValidHTTPS(attr.Value)
					}
				}
			} else if cur == nil && name == "link" {
				for _, attr := range t.Attr {
					if strings.EqualFold(attr.Name.Local, "href") && channelLink == "" {
						channelLink = wave2dDevValidHTTPS(attr.Value)
					}
				}
			}
		case xml.EndElement:
			name := strings.ToLower(t.Name.Local)
			if (name == "item" || name == "entry") && cur != nil {
				if cur.title != "" || cur.link != "" {
					items = append(items, *cur)
				}
				cur = nil
			}
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		case xml.CharData:
			if len(stack) == 0 {
				continue
			}
			txt := strings.TrimSpace(string(t))
			if txt == "" {
				continue
			}
			curTag := stack[len(stack)-1]
			if cur != nil {
				switch curTag {
				case "title":
					if cur.title == "" {
						cur.title = wave2dDevHTMLFragmentToPlain(txt, 260)
					}
				case "link":
					if cur.link == "" {
						cur.link = wave2dDevValidHTTPS(txt)
					}
				case "pubdate", "published", "updated", "date":
					if cur.pubDate == "" {
						cur.pubDate = wave2dDevNormalizeDate(txt)
					}
				case "description", "summary", "content", "encoded":
					if cur.summary == "" {
						cur.summary = wave2dDevHTMLFragmentToPlain(txt, 320)
					}
				}
			} else {
				switch curTag {
				case "title":
					if channelTitle == "" {
						channelTitle = wave2dDevHTMLFragmentToPlain(txt, 200)
					}
				case "link":
					if channelLink == "" {
						channelLink = wave2dDevValidHTTPS(txt)
					}
				case "description", "subtitle":
					if channelDesc == "" {
						channelDesc = wave2dDevHTMLFragmentToPlain(txt, 400)
					}
				}
			}
		}
	}
	if len(items) == 0 {
		return nil, false
	}
	if channelTitle == "" {
		channelTitle = wave2dDevFirstNonEmpty(ExtractSlugTitleFromURL(origURL), "Edge & Cloud Changelog")
	}

	var recs []map[string]any
	var rows [][]string
	var links []string
	if channelLink != "" {
		links = append(links, channelLink)
	}
	for _, it := range items {
		if len(recs) >= wave2dDevMaxRecords {
			break
		}
		t := wave2dDevFirstNonEmpty(it.title, it.link)
		if t == "" {
			continue
		}
		rec := map[string]any{
			"source": "edge-cloud-changelogs",
			"title":  t,
		}
		if it.pubDate != "" {
			rec["publishedAt"] = it.pubDate
		}
		if it.link != "" {
			rec["url"] = it.link
			links = append(links, it.link)
		}
		if it.summary != "" {
			rec["summary"] = it.summary
		}
		recs = append(recs, rec)
		rows = append(rows, []string{t, wave2dDevFirstNonEmpty(it.pubDate, "-"), wave2dDevFirstNonEmpty(it.link, "-")})
	}
	if len(recs) == 0 {
		return nil, false
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(channelTitle))
	if channelDesc != "" {
		blocks = append(blocks, channelDesc)
	}
	blocks = append(blocks, formatDeclarativeGFMTable([]string{"Entry", "Published", "URL"}, rows))

	total := len(items)
	truncated := total > len(recs)
	doc := &DeclarativeFormattedDoc{
		Title:       channelTitle,
		Description: channelDesc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     recs,
		Total:       wave2dDevIntPtr(total),
		Returned:    wave2dDevIntPtr(len(recs)),
		Truncated:   wave2dDevBoolPtr(truncated),
	}
	if truncated {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return doc, true
}

func wave2dDevRunChangelogHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave2dDevMaxHTMLBytes)
	title := SanitizeSchemaPlainField(wave2dDevFirstNonEmpty(
		doc.Text("h1"),
		doc.AttrOf(`meta[property="og:title"]`, "content"),
		doc.Text("title"),
	), 260)
	if title == "" || wave2dDevRxNotFoundTitle.MatchString(title) {
		return nil
	}
	pubDate := wave2dDevNormalizeDate(wave2dDevFirstNonEmpty(
		doc.AttrOf(`meta[property="article:published_time"]`, "content"),
		doc.AttrOf("time", "datetime"),
	))
	desc := SanitizeSchemaPlainField(wave2dDevFirstNonEmpty(
		doc.AttrOf(`meta[property="og:description"]`, "content"),
		doc.AttrOf(`meta[name="description"]`, "content"),
	), 600)
	body := SanitizeSchemaPlainField(wave2dDevFirstNonEmpty(doc.Text("article"), doc.Text("main")), 8000)
	if body == "" && desc == "" {
		return nil
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	var bullets []string
	if pubDate != "" {
		bullets = append(bullets, "- **Published**: "+pubDate)
	}
	bullets = append(bullets, "- **URL**: "+baseURL)
	blocks = append(blocks, strings.Join(bullets, "\n"))
	if body != "" {
		blocks = append(blocks, body)
	} else {
		blocks = append(blocks, desc)
	}

	rec := map[string]any{
		"source": extractorID,
		"title":  title,
		"url":    baseURL,
	}
	if pubDate != "" {
		rec["publishedAt"] = pubDate
	}
	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Description:   sliceRunesMax(desc, 300),
		PublishedTime: pubDate,
		Markdown:      strings.Join(blocks, "\n\n"),
		Records:       []map[string]any{rec},
		Total:         wave2dDevIntPtr(1),
		Returned:      wave2dDevIntPtr(1),
		Truncated:     wave2dDevBoolPtr(false),
	}
}

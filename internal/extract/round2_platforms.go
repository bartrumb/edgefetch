package extract

import (
	"fmt"
	"net/url"
	"strings"
)

// Round 2 (#201-#262) US public-sector platform, Schema.org type, job-board and commerce adapters.
//
// Every formatter here is a pure data transform (URL + raw body -> Markdown + records). None of them
// receives secrets or a network handle; twins are resolved and fetched by the shared declarative engine.

const (
	round2MaxRecords   = 50
	round2MaxJSONBytes = maxSiteJSONBytes
	round2MaxHTMLBytes = 2 * 1024 * 1024
	round2MaxColumns   = 8
)

// round2BOM is the UTF-8 byte order mark (U+FEFF) some portals prepend to JSON and HTML bodies.
var round2BOM = string(rune(0xFEFF))

// IsRound2JSONMode reports whether mode is handled by the round-2 JSON formatters.
func IsRound2JSONMode(mode string) bool {
	switch mode {
	case "dkan_metastore_json",
		"dkan_datastore_json",
		"opendatasoft_dataset_json",
		// Migrated to the opendatasoft dslV2 records spec (DSL v2 batch 18); still dispatches by name.
		"opendatasoft_records_json",
		"shopify_storefront_graphql_json",
		// Migrated to the laserfiche-weblink dslV2 DocView spec (DSL v2 batch 18); still dispatches by name.
		"laserfiche_doc_json",
		"laserfiche_folder_json":
		return true
	default:
		return false
	}
}

// FormatRound2JSONDoc formats a round-2 JSON twin payload into a DeclarativeFormattedDoc.
func FormatRound2JSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsRound2JSONMode(mode) || len(raw) == 0 || len(raw) > round2MaxJSONBytes {
		return nil, false
	}
	payload := []byte(strings.TrimSpace(strings.TrimPrefix(string(raw), round2BOM)))
	if len(payload) == 0 || (payload[0] != '{' && payload[0] != '[') {
		return nil, false
	}
	if mode == "laserfiche_doc_json" {
		// Migrated to the laserfiche-weblink adapter's dslV2 DocView spec (DSL v2 batch 18); the route's `vdir` and
		// `repo` params feed its links. The mode name stays for packs and manifests that still say
		// `uses: legacy/laserfiche_doc_json`.
		return formatAdapterDSLV2CompanionJSONParams("laserfiche-weblink", payload, origURL, params)
	}
	if mode == "opendatasoft_records_json" {
		// Migrated to the opendatasoft adapter's dslV2 records spec (DSL v2 batch 18; routes[0] inline dslV2); the
		// route's `datasetId` param feeds the title. The mode name stays for `uses: legacy/opendatasoft_records_json`.
		return formatAdapterDSLV2CompanionJSONParams("opendatasoft", payload, origURL, params)
	}
	if mode == "opendatasoft_dataset_json" {
		// DSL v2 batch 32: routes[1..3] inherit the opendatasoft top-level dslV2 dataset/catalog spec (P35).
		return formatAdapterDSLV2PickRouteJSON("opendatasoft", dslV2RouteHasPathEquals("/api/explore/v2.1/catalog/datasets"), payload, origURL, params)
	}
	if mode == "shopify_storefront_graphql_json" {
		// DSL v2 batch 35: commerce-social/shopify-storefront-graphql is 100% pure-data dslV2; the kept legacy mode name dispatches to it.
		return formatAdapterDSLV2CompanionJSONParams("shopify-storefront-graphql", payload, origURL, params)
	}
	switch mode {
	case "dkan_metastore_json":
		// DSL v2 batch 36: routes[0] and routes[2] inherit public-records/dkan's top-level metastore dslV2 spec (P35).
		return formatAdapterDSLV2CompanionJSONParams("dkan", payload, origURL, params)
	case "dkan_datastore_json":
		// DSL v2 batch 36: routes[1] holds public-records/dkan's /api/1/datastore/query/ dslV2 spec.
		return formatAdapterDSLV2PickRouteJSON("dkan", func(r *DeclarativeRouteSpec) bool {
			return len(r.Match.PathSegments) >= 4 && r.Match.PathSegments[2].Literal == "datastore"
		}, payload, origURL, params)
	case "laserfiche_folder_json":
		// DSL v2 batch 36: routes[1] holds public-records/laserfiche-weblink's GetFolderListing2 dslV2 spec.
		return formatAdapterDSLV2PickRouteJSON("laserfiche-weblink", func(r *DeclarativeRouteSpec) bool {
			return strings.Contains(r.Twin.FetchURL, "GetFolderListing2")
		}, payload, origURL, params)
	}
	return nil, false
}

// IsRound2HTMLMode reports whether mode is handled by the round-2 HTML extractors.
func IsRound2HTMLMode(mode string) bool {
	switch mode {
	case "civicplus_agenda_html",
		"courseleaf_courses_html",
		"chambermaster_html",
		"schema_recipe_html",
		"schema_event_html",
		"schema_localbusiness_html",
		"job_boards_jsonld_html",
		"laserfiche_missing_repo_html":
		return true
	default:
		return false
	}
}

// Round2RunHTML executes a round-2 post-fetch HTML extractor. Universal modes return nil unless the
// platform fingerprint (or the Schema.org type) is present, so they never hijack unrelated pages.
func Round2RunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if !IsRound2HTMLMode(mode) || rawHTML == "" || strings.IndexByte(rawHTML, '<') < 0 {
		return nil
	}
	trimmedStart := strings.TrimLeft(rawHTML, " \t\r\n"+round2BOM)
	if trimmedStart == "" || trimmedStart[0] == '{' || trimmedStart[0] == '[' {
		return nil
	}
	if len(rawHTML) > round2MaxHTMLBytes {
		rawHTML = rawHTML[:round2MaxHTMLBytes]
	}
	// Universal modes run on every page, so the cheap allocation-free fingerprint goes first: unrelated pages
	// leave after one case-folded scan instead of paying for URL parsing and the negative-shell probe.
	if !round2Fingerprint(mode, rawHTML) {
		return nil
	}
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		return nil
	}
	// The missing-repo mode reads WebLink's own error page, so it must not be filtered as an error shell.
	if mode != "laserfiche_missing_repo_html" && waveCommonHasNegativeShell("", rawHTML, "", baseURL, &wave2dDevNegShellOpts) {
		return nil
	}
	if extractorID == "" {
		extractorID = round2DefaultExtractorID(mode)
	}
	var out *DeclarativePostFetchResult
	switch mode {
	case "civicplus_agenda_html":
		out = round2RunCivicPlusAgenda(rawHTML, u, extractorID)
	case "courseleaf_courses_html":
		out = round2RunCourseLeaf(rawHTML, u, extractorID)
	case "chambermaster_html":
		out = round2RunChamberMaster(rawHTML, u, extractorID)
	case "schema_recipe_html":
		out = round2RunSchemaRecipe(rawHTML, u, extractorID)
	case "schema_event_html":
		out = round2RunSchemaEvent(rawHTML, u, extractorID)
	case "schema_localbusiness_html":
		out = round2RunSchemaLocalBusiness(rawHTML, u, extractorID)
	case "job_boards_jsonld_html":
		out = round2RunJobBoards(rawHTML, u, extractorID)
	case "laserfiche_missing_repo_html":
		out = round2RunLaserficheMissingRepo(rawHTML, u, extractorID)
	}
	if out == nil || strings.TrimSpace(out.Markdown) == "" {
		return nil
	}
	return sanitizePostFetchResultDeclHTML(out)
}

// round2Fingerprint is the cheap per-mode pre-check: the platform marker or a JSON-LD script token.
func round2Fingerprint(mode, rawHTML string) bool {
	switch mode {
	case "civicplus_agenda_html":
		return round2IsCivicPlus(rawHTML)
	case "courseleaf_courses_html":
		return round2IsCourseLeaf(rawHTML)
	case "chambermaster_html":
		return round2IsChamberMaster(rawHTML)
	case "laserfiche_missing_repo_html":
		return round2IsLaserficheCookieError(rawHTML) || round2HasFold(rawHTML, "crawlerprerender")
	default:
		return hasJSONLDScriptToken(rawHTML)
	}
}

// round2HasFold reports whether s contains any of the lowercase ASCII needles, case-insensitively, without
// allocating a lowercased copy of the page.
func round2HasFold(s string, lowerNeedles ...string) bool {
	return containsAnyFoldASCIIExtract(s, lowerNeedles...)
}

func round2DefaultExtractorID(mode string) string {
	switch mode {
	case "civicplus_agenda_html":
		return "civicplus"
	case "courseleaf_courses_html":
		return "courseleaf"
	case "chambermaster_html":
		return "chambermaster-growthzone"
	case "schema_recipe_html":
		return "schema-recipe"
	case "schema_event_html":
		return "schema-event"
	case "schema_localbusiness_html":
		return "schema-localbusiness"
	case "job_boards_jsonld_html":
		return "job-boards-jsonld-pack"
	case "laserfiche_missing_repo_html":
		return "laserfiche-weblink"
	default:
		return ""
	}
}

// ── Shared helpers ──────────────────────────────────────────────────────────────────────────────

func round2Plain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(jsonScalarToString(v), maxLen)
}

// round2Text sanitizes a free-text value (string, number, or {name|@value|data}) for Markdown output.
func round2Text(v any, maxLen int) string {
	switch t := v.(type) {
	case map[string]any:
		for _, k := range []string{"name", "@value", "value", "data", "text"} {
			if s := round2Text(t[k], maxLen); s != "" {
				return s
			}
		}
		return ""
	case []any:
		if len(t) > 0 {
			return round2Text(t[0], maxLen)
		}
		return ""
	default:
		return SanitizeSchemaPlainField(jsonScalarToString(v), maxLen)
	}
}

// round2Cell makes a value safe inside a Markdown table cell.
func round2Cell(s string) string {
	s = escapeUnescapedMarkdownBracketsGo(strings.TrimSpace(s))
	s = strings.ReplaceAll(s, "|", `\|`)
	if s == "" {
		return "-"
	}
	return s
}

func round2Inline(s string) string {
	return escapeUnescapedMarkdownBracketsGo(strings.TrimSpace(s))
}

func round2Link(label, href string) string {
	safe := wave2dDevValidHTTPS(href)
	label = strings.TrimSpace(label)
	if safe == "" {
		return round2Cell(label)
	}
	if label == "" {
		label = "link"
	}
	return "[" + strings.ReplaceAll(round2Inline(label), "|", `\|`) + "](" + PercentEncodeUnsafeRecordURLChars(safe) + ")"
}

// round2Abs resolves href against base and returns it only when it is a safe public https URL.
func round2Abs(base *url.URL, href string) string {
	href = strings.TrimSpace(decodeBasicEntitiesSchemaGo(href))
	if href == "" || strings.HasPrefix(strings.ToLower(href), "javascript:") || strings.HasPrefix(href, "#") {
		return ""
	}
	ref, err := url.Parse(href)
	if err != nil {
		return ""
	}
	abs := base.ResolveReference(ref)
	if abs.Scheme == "http" && strings.EqualFold(abs.Hostname(), base.Hostname()) {
		abs.Scheme = "https"
	}
	return wave2dDevValidHTTPS(abs.String())
}

func round2Bullet(sb *strings.Builder, label, value string) {
	if strings.TrimSpace(value) == "" {
		return
	}
	sb.WriteString("- **" + label + "**: " + value + "\n")
}

func round2StringList(v any, limit int) []string {
	var out []string
	add := func(s string) {
		if s != "" && len(out) < limit {
			out = append(out, s)
		}
	}
	switch t := v.(type) {
	case []any:
		for _, el := range t {
			add(round2Text(el, 200))
		}
	case string:
		for _, part := range strings.Split(t, ",") {
			add(SanitizeSchemaPlainField(part, 200))
		}
	default:
		add(round2Text(v, 200))
	}
	return out
}

func round2Total(n int) *int { return wave2dDevIntPtr(n) }

func round2TableHeader(sb *strings.Builder, cols []string) {
	sb.WriteString("| " + strings.Join(cols, " | ") + " |\n|")
	for range cols {
		sb.WriteString(" --- |")
	}
	sb.WriteString("\n")
}

func round2TableRow(sb *strings.Builder, cells []string) {
	for i := range cells {
		if cells[i] == "" {
			cells[i] = "-"
		}
	}
	sb.WriteString("| " + strings.Join(cells, " | ") + " |\n")
}

func round2Countf(format string, args ...any) string { return fmt.Sprintf(format, args...) }

func round2IsGenericError(obj map[string]any) bool {
	if obj == nil {
		return true
	}
	if _, ok := obj["errors"]; ok {
		return true
	}
	if code, ok := obj["error_code"]; ok && code != nil {
		return true
	}
	if msg, ok := obj["message"].(string); ok && len(obj) <= 3 && msg != "" {
		return true
	}
	return false
}

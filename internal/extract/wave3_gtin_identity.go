package extract

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

const (
	wave3GTINMaxHTMLBytes = 2 * 1024 * 1024
	wave3GTINMaxJSONBytes = maxSiteJSONBytes
	wave3GTINMaxTextBytes = 2 * 1024 * 1024
	wave3GTINMaxRecords   = 25
	wave3GTINMaxLinks     = 25
)

var (
	wave3GTINTitleOpts = waveNegativeTitleOpts{
		ExtraNotFoundWordTokens: []string{"forbidden", "upc not found", "product not found", "chemical not found"},
		ExtraGenericTitles: []string{
			"search", "login", "log in", "signin", "sign in",
			"gs1us", "gs1 us", "icecat", "upcitemdb",
			"barcodelookup", "barcode lookup", "energystar", "energy star",
			"prop65", "prop 65",
		},
	}
	wave3GTINNegShellOpts = waveNegativeShellOpts{
		GateChallengePlatform: true,
		GateTurnstileBodyMaxB: 1, // challenge-platform in HardBodyMarkers, cf-turnstile not blocked
		SPAShellMaxBytes:      -1,
		URL: waveNegativeURLOpts{
			RejectPageNotFound: true,
			RejectError1:       true,
			RejectErrorAspx:    true,
			RejectLoginPaths:   true,
		},
		Title: wave3GTINTitleOpts,
		HardBodyMarkers: []string{
			"/_incapsula_resource", "incapsula incident id",
			"cf-mitigated", "challenge-platform", "/_fs-ch-", "/__meb_verify",
			"barcode lookup security verification", "security check | fcc id",
			"enable javascript and cookies to continue", "__next_error__",
		},
		CustomCheck: func(_, rawHTML, probeLower, _, _ string, _ bool) bool {
			if strings.Contains(probeLower, `name="robots"`) && strings.Contains(probeLower, "noindex") && strings.Contains(probeLower, "nofollow") {
				if wave3GTINVisibleBodyTextLen(rawHTML) < 40 {
					return true
				}
			}
			if strings.Contains(probeLower, "scheduled maintenance") ||
				strings.Contains(probeLower, "down for maintenance") ||
				strings.Contains(probeLower, "this site is undergoing maintenance") ||
				strings.Contains(probeLower, "temporarily unavailable") {
				if wave3GTINVisibleBodyTextLen(rawHTML) < 500 {
					return true
				}
			}
			hasHydration := strings.Contains(probeLower, "application/ld+json") || strings.Contains(probeLower, "__next_data__")
			if !hasHydration {
				isEmptyRoot := strings.Contains(probeLower, `<div id="root"></div>`) ||
					strings.Contains(probeLower, `<div id="__next"></div>`) ||
					strings.Contains(probeLower, `<div id="app"></div>`) ||
					strings.Contains(probeLower, `<app-root></app-root>`)
				if isEmptyRoot && wave3GTINVisibleBodyTextLen(rawHTML) < 80 {
					return true
				}
			}
			return false
		},
	}
	wave3GTINJSONErrorOpts = waveJSONErrorOpts{
		CheckMessageMaxKeys:    4,
		ExtraMessageSubstrings: []string{"access denied"},
	}
	wave3GTINFinalizeOpts = waveFinalizeOpts{
		PlainFieldsOnly: true,
		MaxRecords:      wave3GTINMaxRecords,
		MaxLinks:        wave3GTINMaxLinks,
	}
	wave3GTINRxCASNumber = newLazyRegexp(`\b(\d{2,7}-\d{2}-\d)\b`)
)

// registerBuiltinHTMLModesWave3GtinIdentity registers this file's HTML modes; called once by ensureBuiltinHTMLModesRegistered.
func registerBuiltinHTMLModesWave3GtinIdentity() {
	registerWave3GTINIdentityHTMLModes()
}

// RegisterWave3GTINIdentityHTMLModes registers all Category Q Product Identity & Data Pools HTML modes lazily.
func RegisterWave3GTINIdentityHTMLModes() {
	registerWave3GTINIdentityHTMLModes()
}

// wave3GTINDSLV2HTMLModes are the HTML modes whose extraction lives in the adapter's dslV2 route (DSL v2 batch 48).
var wave3GTINDSLV2HTMLModes = map[string]string{
	"gs1_us_html":                  "gs1-us-datahub",
	"open_icecat_html":             "open-icecat",
	"upcitemdb_barcodelookup_html": "upcitemdb-barcodelookup",
	"open_product_wikidata_html":   "open-product-wikidata-gtin",
	"energy_star_html":             "energy-star",
	"fcc_test_report_html":         "fcc-test-report",
	"fcc_id_html":                  "fcc-id",
}

func registerWave3GTINIdentityHTMLModes() {
	registerDSLV2DispatchHTMLModes(wave3GTINDSLV2HTMLModes)
	registerExternalHTMLModeLazyBuiltin("prop65_warnings_html", func(rawHTML, baseURL string, _ func() string, extractorID string) *DeclarativePostFetchResult {
		return Wave3GTINIdentityRunHTML("prop65_warnings_html", rawHTML, baseURL, extractorID)
	})
}

// IsWave3GTINIdentityHTMLMode reports whether mode is one of the Category Q HTML modes (#368-#374 + fcc-id).
func IsWave3GTINIdentityHTMLMode(mode string) bool {
	return mode == "prop65_warnings_html" || wave3GTINDSLV2HTMLModes[mode] != ""
}

// IsWave3GTINIdentityJSONMode reports whether mode is one of the Category Q JSON formatters.
func IsWave3GTINIdentityJSONMode(mode string) bool {
	switch mode {
	case "gs1_us_json",
		"open_icecat_json", // runs the open-icecat adapter's dslV2 route (DSL v2 batch 17)
		"upcitemdb_json",
		"barcodelookup_json",
		"wikidata_gtin_sparql_json",
		"fcc_test_report_json":
		return true
	default:
		return false
	}
}

// IsWave3GTINIdentityTextMode reports whether mode is one of the Category Q text formatters.
func IsWave3GTINIdentityTextMode(mode string) bool {
	return mode == "opengtindb_text"
}

func wave3GTINDefaultExtractorID(mode string) string {
	switch mode {
	case "gs1_us_html", "gs1_us_json":
		return "gs1-us-datahub"
	case "open_icecat_html", "open_icecat_json":
		return "open-icecat"
	case "upcitemdb_barcodelookup_html", "upcitemdb_json", "barcodelookup_json":
		return "upcitemdb-barcodelookup"
	case "open_product_wikidata_html", "wikidata_gtin_sparql_json", "opengtindb_text":
		return "open-product-wikidata-gtin"
	case "energy_star_html":
		return "energy-star"
	case "fcc_test_report_html", "fcc_test_report_json":
		return "fcc-test-report"
	case "fcc_id_html":
		return "fcc-id"
	case "prop65_warnings_html":
		return "prop65-warnings"
	default:
		return ""
	}
}

// Wave3GTINIdentityRunHTML executes a Category Q HTML extractor and returns DeclarativePostFetchResult.
func Wave3GTINIdentityRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if id := wave3GTINDSLV2HTMLModes[mode]; id != "" {
		if extractorID == "" {
			extractorID = id
		}
		return dispatchLegacyHTMLModeToDSLV2(id, rawHTML, baseURL, nil, extractorID)
	}
	if !IsWave3GTINIdentityHTMLMode(mode) || len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if len(rawHTML) > wave3GTINMaxHTMLBytes {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, wave3GTINMaxHTMLBytes)
	}
	trimmedStart := strings.TrimLeft(rawHTML, " \t\r\n")
	if trimmedStart == "" || trimmedStart[0] == '{' || trimmedStart[0] == '[' {
		return nil
	}
	probe := rawHTML
	if len(probe) > 65536 {
		probe = probe[:65536]
	}
	probeLower := asciiLowerExtractString(probe)
	urlLower := asciiLowerExtractString(baseURL)

	// Cheap byte prefilter BEFORE negative-shell checks or DOM parsing.
	if !wave3GTINMatchesModePrefilter(mode, probeLower, urlLower) {
		return nil
	}
	if waveCommonHasNegativeShell(mode, rawHTML, probeLower, urlLower, &wave3GTINNegShellOpts) {
		return nil
	}
	if extractorID == "" {
		extractorID = wave3GTINDefaultExtractorID(mode)
	}

	res := wave3GTINExtractProp65WarningsHTML(rawHTML, baseURL, extractorID)
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return nil
	}
	return wave3GTINFinalizePostFetch(res)
}

// RunWave3GTINIdentityHTMLMode executes a Category Q HTML extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunWave3GTINIdentityHTMLMode(mode, rawHTML, baseURL string) (string, bool) {
	res := Wave3GTINIdentityRunHTML(mode, rawHTML, baseURL, wave3GTINDefaultExtractorID(mode))
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return "", false
	}
	res = sanitizePostFetchResultDeclHTML(res)
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return "", false
	}
	encoded, err := json.Marshal(res)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// FormatWave3GTINIdentityJSONDoc formats a Category Q JSON twin payload into DeclarativeFormattedDoc.
func FormatWave3GTINIdentityJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave3GTINIdentityJSONMode(mode) || len(raw) == 0 || len(raw) > wave3GTINMaxJSONBytes {
		return nil, false
	}
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte("\xEF\xBB\xBF")))
	if len(trimmed) == 0 || (trimmed[0] != '{' && trimmed[0] != '[') {
		return nil, false
	}
	if mode == "open_icecat_json" {
		// Migrated to the open-icecat adapter's dslV2 spec (DSL v2 batch 17); the route's `gtin` param feeds its GTIN
		// list. The mode name stays for packs and manifests that still say `uses: legacy/open_icecat_json`.
		return formatAdapterDSLV2CompanionJSONParams("open-icecat", trimmed, origURL, params)
	}
	// DSL v2 batches 33-34: all Category Q JSON twins run pure-data dslV2 specs; keep the legacy
	// mode names compiled in (with caller/route params forwarded) for signed packs and older manifests.
	switch mode {
	case "gs1_us_json":
		return formatAdapterDSLV2CompanionJSONParams("gs1-us-datahub", trimmed, origURL, params)
	case "upcitemdb_json":
		return formatAdapterDSLV2CompanionJSONParams("upcitemdb-barcodelookup", trimmed, origURL, params)
	case "barcodelookup_json":
		return formatAdapterDSLV2PickRouteJSON("upcitemdb-barcodelookup", func(r *DeclarativeRouteSpec) bool {
			for _, h := range r.Match.Hosts {
				if strings.EqualFold(h, "api.barcodelookup.com") {
					return true
				}
			}
			return false
		}, trimmed, origURL, params)
	case "wikidata_gtin_sparql_json":
		return formatAdapterDSLV2HostRouteJSON("open-product-wikidata-gtin", "query.wikidata.org", trimmed, origURL)
	case "fcc_test_report_json":
		return formatAdapterDSLV2CompanionJSON("fcc-test-report", trimmed, origURL)
	}
	return nil, false
}

// FormatWave3GTINIdentityJSONMode formats a Category Q JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave3GTINIdentityJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave3GTINIdentityJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// FormatWave3GTINIdentityTextDoc formats a Category Q text twin payload (`opengtindb_text`) into DeclarativeFormattedDoc.
func FormatWave3GTINIdentityTextDoc(mode, rawBody string, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave3GTINIdentityTextMode(mode) || len(rawBody) == 0 {
		return nil, false
	}
	// Migrated to the open-product-wikidata-gtin adapter's dslV2 spec (PRIMITIVES-RFC P11 line readers). The mode
	// name stays so packs and manifests that still say `uses: legacy/opengtindb_text` validate.
	return formatAdapterDSLV2CompanionText("open-product-wikidata-gtin", "", rawBody, origURL)
}

// FormatWave3GTINIdentityTextMode formats a Category Q text payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave3GTINIdentityTextMode(mode, rawBody string, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave3GTINIdentityTextDoc(mode, rawBody, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// ── Prefilters & Negative Shell Hygiene ──────────────────────────────────────────────────────────

func wave3GTINMatchesModePrefilter(mode, probeLower, urlLower string) bool {
	switch mode {
	case "prop65_warnings_html":
		return strings.Contains(urlLower, "oehha.ca.gov") ||
			strings.Contains(urlLower, "p65warnings.ca.gov") ||
			strings.Contains(probeLower, "proposition 65") ||
			strings.Contains(probeLower, "proposition-65") ||
			strings.Contains(probeLower, "p65warnings") ||
			strings.Contains(probeLower, "oehha")
	default:
		return false
	}
}

func wave3GTINVisibleBodyTextLen(rawHTML string) int {
	lower := asciiLowerExtractString(rawHTML)
	bodySrc := rawHTML
	if bIdx := strings.Index(lower, "<body"); bIdx >= 0 {
		if gt := strings.IndexByte(rawHTML[bIdx:], '>'); gt >= 0 {
			bodySrc = rawHTML[bIdx+gt+1:]
		}
	}
	stripped := stripScriptsStylesNoscriptDeclHTML(bodySrc)
	return len(waveCommonCleanText(stripped))
}

// ── Strict GTIN & Formatting Helpers ─────────────────────────────────────────────────────────────

func wave3GTINFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func wave3GTINFinalizePostFetch(res *DeclarativePostFetchResult) *DeclarativePostFetchResult {
	if res == nil {
		return nil
	}
	res.Title = SanitizeSchemaPlainField(res.Title, 240)
	res.Description = SanitizeSchemaPlainField(res.Description, 600)
	res.Author = SanitizeSchemaPlainField(res.Author, 160)
	res.PublishedTime = SanitizeSchemaPlainField(res.PublishedTime, 64)
	if len(res.Records) > wave3GTINMaxRecords {
		res.Records = res.Records[:wave3GTINMaxRecords]
	}
	if len(res.Links) > wave3GTINMaxLinks {
		res.Links = res.Links[:wave3GTINMaxLinks]
	}
	return sanitizePostFetchResultDeclHTML(res)
}

// ── #368 GS1 US Data Hub (`gs1_us_json` + `gs1_us_html`) ─────────────────────────────────────────

// ── #369 Open Icecat (`open_icecat_json` + `open_icecat_html`) ───────────────────────────────────

// ── #370 UPCitemdb & Barcode Lookup (`upcitemdb_json`, `barcodelookup_json`, HTML) ───────────────

// ── #371 Open Product Data & Wikidata GTIN (`opengtindb_text`, `wikidata_gtin_sparql_json`, HTML) ─

// ── #372 ENERGY STAR (`energy_star_html`) ────────────────────────────────────────────────────────

// ── #373 FCC Test Report & FCC ID (`fcc_test_report_json`, `fcc_test_report_html`, `fcc_id_html`) ─

// ── #374 Prop 65 Warnings (`prop65_warnings_html`) ───────────────────────────────────────────────

func wave3GTINExtractProp65WarningsHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave3GTINMaxHTMLBytes)
	title := waveCommonExtractDocTitle(doc, rawHTML, &wave3GTINTitleOpts, true, false)
	if title == "" {
		return nil
	}
	desc := waveCommonExtractMetaDesc(rawHTML)

	var tableHeaders []string
	var tableRows [][]string
	var dlRows [][]string
	var paras []string

	if doc != nil {
		dl := doc.DLMap("dl")
		dlKeys := make([]string, 0, len(dl))
		for k := range dl {
			dlKeys = append(dlKeys, k)
		}
		sort.Strings(dlKeys)
		for _, k := range dlKeys {
			dlRows = append(dlRows, []string{SanitizeSchemaPlainField(k, 80), SanitizeSchemaPlainField(dl[k], 200)})
			if len(dlRows) >= 15 {
				break
			}
		}
		rawTable := doc.TableRows("table")
		for idx, r := range rawTable {
			if idx == 0 && len(r) >= 2 {
				for _, h := range r {
					tableHeaders = append(tableHeaders, wave3GTINFirstNonEmpty(SanitizeSchemaPlainField(h, 60), "Column"))
				}
				continue
			}
			if len(r) >= 2 {
				var cleanRow []string
				for _, c := range r {
					cleanRow = append(cleanRow, wave3GTINFirstNonEmpty(SanitizeSchemaPlainField(c, 160), "-"))
				}
				tableRows = append(tableRows, cleanRow)
				if len(tableRows) >= wave3GTINMaxRecords {
					break
				}
			}
		}
		for _, pNode := range doc.Select("main p, article p, .field--name-body p", 10) {
			pt := SanitizeSchemaPlainField(strings.TrimSpace(waveCommonCollapseSpace(pNode.Text())), 600)
			if len(pt) >= 24 {
				paras = append(paras, pt)
			}
		}
	}

	if len(tableRows) == 0 && len(dlRows) == 0 && len(paras) == 0 {
		return nil
	}

	fullText := strings.Join(paras, " ")
	cas := ""
	if m := wave3GTINRxCASNumber.FindStringSubmatch(fullText + " " + title); len(m) >= 2 {
		cas = m[1]
	}
	if cas == "" {
		for _, dr := range dlRows {
			if strings.Contains(strings.ToLower(dr[0]), "cas") {
				if m := wave3GTINRxCASNumber.FindStringSubmatch(dr[1]); len(m) >= 2 {
					cas = m[1]
					break
				}
			}
		}
	}

	var records []map[string]any
	if len(tableRows) > 0 && len(tableHeaders) >= 2 {
		for _, row := range tableRows {
			rec := map[string]any{}
			for ci, val := range row {
				if ci >= len(tableHeaders) {
					break
				}
				hk := strings.ToLower(tableHeaders[ci])
				switch {
				case strings.Contains(hk, "chemical"):
					rec["chemical"] = val
				case strings.Contains(hk, "cas"):
					rec["casNumber"] = val
				case strings.Contains(hk, "toxicity") || strings.Contains(hk, "endpoint"):
					rec["toxicity"] = val
				case strings.Contains(hk, "date"):
					rec["dateListed"] = val
				case strings.Contains(hk, "mechanism"):
					rec["listingMechanism"] = val
				}
			}
			if len(rec) > 0 {
				records = append(records, rec)
			}
		}
	} else {
		rec := map[string]any{"title": title}
		if cas != "" {
			rec["casNumber"] = cas
		}
		for _, dr := range dlRows {
			lk := strings.ToLower(dr[0])
			if strings.Contains(lk, "toxicity") {
				rec["toxicity"] = dr[1]
			} else if strings.Contains(lk, "date") {
				rec["dateListed"] = dr[1]
			}
		}
		records = append(records, rec)
	}

	var bullets []string
	if cas != "" {
		bullets = append(bullets, "- **CAS Number**: `"+cas+"`")
	}
	for _, dr := range dlRows {
		bullets = append(bullets, fmt.Sprintf("- **%s**: %s", escapeDeclMarkdownBrackets(dr[0]), escapeDeclMarkdownBrackets(dr[1])))
		if len(bullets) >= 8 {
			break
		}
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if len(tableRows) > 0 && len(tableHeaders) >= 2 {
		escapedHeaders := make([]string, len(tableHeaders))
		for i, h := range tableHeaders {
			escapedHeaders[i] = escapeDeclMarkdownBrackets(h)
		}
		// Pad or trim rows to match header count
		normRows := make([][]string, 0, len(tableRows))
		for _, r := range tableRows {
			nr := make([]string, len(tableHeaders))
			for i := 0; i < len(tableHeaders); i++ {
				if i < len(r) {
					nr[i] = escapeDeclMarkdownBrackets(r[i])
				} else {
					nr[i] = "-"
				}
			}
			normRows = append(normRows, nr)
		}
		blocks = append(blocks, "## Proposition 65 Chemical Data\n\n"+formatDeclarativeGFMTable(escapedHeaders, normRows))
	}
	if len(paras) > 0 {
		blocks = append(blocks, "## Summary\n\n"+escapeDeclPlainTextPreservingNewlines(strings.Join(paras, "\n\n")))
	} else if desc != "" {
		blocks = append(blocks, "## Summary\n\n"+escapeDeclMarkdownBlock(desc))
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: wave3GTINFirstNonEmpty(desc, sliceRunesMax(fullText, 260)),
		Markdown:    strings.Join(blocks, "\n\n"),
		Records:     records,
	}
}

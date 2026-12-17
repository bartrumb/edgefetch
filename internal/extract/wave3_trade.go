package extract

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

const (
	wave3TradeMaxHTMLBytes   = 2 * 1024 * 1024
	wave3TradeMaxJSONBytes   = maxSiteJSONBytes
	wave3TradeMaxTextBytes   = 4 * 1024 * 1024
	wave3TradeMaxRecords     = 25
	wave3TradeMaxOFACRecords = 25
)

var wave3TradeFinalizeOpts = waveFinalizeOpts{MaxRecords: wave3TradeMaxRecords}

// wave3TradeDSLV2HTMLModes maps every Category J Trade, Tariffs & Sanctions HTML mode migrated to its adapter's
// `mode: dsl_v2` htmlRoute (DSL v2 batch 43).
var wave3TradeDSLV2HTMLModes = map[string]string{
	"usitc_hts_html":               "usitc-hts",
	"cbp_cross_html":               "cbp-cross-rulings",
	"census_foreign_trade_html":    "census-foreign-trade",
	"ustr_301_html":                "ustr-301",
	"trade_gov_csl_html":           "trade-gov-csl",
	"ofac_html":                    "ofac-sdn",
	"bis_entity_list_html":         "bis-entity-list",
	"import_alerts_fda_aphis_html": "import-alerts-aphis-fda",
}

func registerBuiltinHTMLModesWave3Trade() {
	registerDSLV2DispatchHTMLModes(wave3TradeDSLV2HTMLModes)
}

// IsWave3TradeHTMLMode reports whether mode is one of the 8 Category J Trade, Tariffs & Sanctions HTML extractors (#271-#278).
func IsWave3TradeHTMLMode(mode string) bool {
	_, ok := wave3TradeDSLV2HTMLModes[mode]
	return ok
}

// IsWave3TradeJSONMode reports whether mode is handled by Category J JSON formatters (#271, #272, #275).
func IsWave3TradeJSONMode(mode string) bool {
	switch mode {
	case "usitc_hts_json",
		"cbp_cross_json",
		"trade_gov_csl_json":
		return true
	default:
		return false
	}
}

// IsWave3TradeTextMode reports whether mode is handled by Category J XML/text formatters (#276).
func IsWave3TradeTextMode(mode string) bool {
	return mode == "ofac_sdn_xml"
}

func wave3TradeDefaultExtractorID(mode string) string {
	switch mode {
	case "usitc_hts_html", "usitc_hts_json":
		return "usitc-hts"
	case "cbp_cross_html", "cbp_cross_json":
		return "cbp-cross-rulings"
	case "census_foreign_trade_html":
		return "census-foreign-trade"
	case "ustr_301_html":
		return "ustr-301"
	case "trade_gov_csl_html", "trade_gov_csl_json":
		return "trade-gov-csl"
	case "ofac_html", "ofac_sdn_xml":
		return "ofac-sdn"
	case "bis_entity_list_html":
		return "bis-entity-list"
	case "import_alerts_fda_aphis_html":
		return "import-alerts-aphis-fda"
	default:
		return ""
	}
}

// Wave3TradeRunHTML executes a Category J HTML extractor via its pure-data dslV2 htmlRoute.
func Wave3TradeRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	adapterID, ok := wave3TradeDSLV2HTMLModes[mode]
	if !ok || len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if len(rawHTML) > wave3TradeMaxHTMLBytes {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, wave3TradeMaxHTMLBytes)
	}
	trimmedStart := strings.TrimLeft(rawHTML, " \t\r\n")
	if trimmedStart == "" || trimmedStart[0] == '{' || trimmedStart[0] == '[' {
		return nil
	}
	trimmedBase := strings.TrimSpace(baseURL)
	u, err := url.Parse(trimmedBase)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		return nil
	}
	if extractorID == "" {
		extractorID = adapterID
	}
	routeIdx := 0
	if mode == "import_alerts_fda_aphis_html" {
		h := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
		if h == "aphis.usda.gov" || strings.HasSuffix(h, ".aphis.usda.gov") {
			routeIdx = 1
		}
	}
	out := dispatchLegacyHTMLModeToDSLV2Route(adapterID, routeIdx, rawHTML, trimmedBase, nil, extractorID)
	if out == nil || strings.TrimSpace(out.Markdown) == "" {
		return nil
	}
	return sanitizePostFetchResultDeclHTML(out)
}

// RunWave3TradeHTMLMode executes a Category J HTML extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunWave3TradeHTMLMode(mode, rawHTML, baseURL string) (string, bool) {
	res := Wave3TradeRunHTML(mode, rawHTML, baseURL, wave3TradeDefaultExtractorID(mode))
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

// FormatWave3TradeJSONDoc formats a Category J JSON twin payload into DeclarativeFormattedDoc.
func FormatWave3TradeJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave3TradeJSONMode(mode) || len(raw) == 0 || len(raw) > wave3TradeMaxJSONBytes {
		return nil, false
	}
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte("\xEF\xBB\xBF")))
	if len(trimmed) == 0 || (trimmed[0] != '{' && trimmed[0] != '[') {
		return nil, false
	}
	switch mode {
	case "usitc_hts_json":
		// Migrated to the usitc-hts adapter's shared dslV2 spec (DSL v2 batch 21). The mode name stays so packs and
		// manifests that still say `uses: legacy/usitc_hts_json` keep validating.
		return formatAdapterDSLV2CompanionJSON("usitc-hts", trimmed, origURL)
	case "cbp_cross_json":
		// DSL v2 batch 32: public-records/cbp-cross-rulings twin route is pure-data dslV2.
		return formatAdapterDSLV2CompanionJSON("cbp-cross-rulings", trimmed, origURL)
	case "trade_gov_csl_json":
		// DSL v2 batch 32: public-records/trade-gov-csl twin route is pure-data dslV2.
		return formatAdapterDSLV2CompanionJSON("trade-gov-csl", trimmed, origURL)
	default:
		return nil, false
	}
}

// FormatWave3TradeJSONMode formats a Category J JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave3TradeJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave3TradeJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// FormatWave3TradeTextDoc formats a Category J XML/text twin payload (`ofac_sdn_xml`).
func FormatWave3TradeTextDoc(mode, rawBody string, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave3TradeTextMode(mode) || len(rawBody) == 0 {
		return nil, false
	}
	if len(rawBody) > wave3TradeMaxTextBytes {
		rawBody = truncateUTF8SafeFullDocGo(rawBody, wave3TradeMaxTextBytes)
	}

	var doc *DeclarativeFormattedDoc
	var handled bool
	switch mode {
	case "ofac_sdn_xml":
		doc, handled = wave3TradeFormatOFACSDNXML(rawBody, origURL)
	}
	if !handled || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return waveCommonFinalizeDoc(doc, wave3TradeFinalizeOpts), true
}

// FormatWave3TradeTextMode formats a Category J XML/text payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave3TradeTextMode(mode, rawBody string, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave3TradeTextDoc(mode, rawBody, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

func wave3TradeIntPtr(n int) *int    { return &n }
func wave3TradeBoolPtr(b bool) *bool { return &b }

func wave3TradeFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func wave3TradeNormalizeDate(raw string) string {
	s := SanitizeSchemaPlainField(raw, 48)
	if s == "" {
		return ""
	}
	if mm, dd, yyyy, _, ok := waveCommonParseUSSlashDate(s, false); ok {
		mo, _ := strconv.Atoi(mm)
		da, _ := strconv.Atoi(dd)
		if mo >= 1 && mo <= 12 && da >= 1 && da <= 31 {
			return fmt.Sprintf("%s-%02d-%02d", yyyy, mo, da)
		}
	}
	if len(s) >= 10 && s[4] == '-' && s[7] == '-' {
		return s[:10]
	}
	return s
}

func indexOFACSDNOpenGo(s string) int {
	const needle = "<sdnentry"
	n := len(s)
	limit := n - len(needle)
	pos := 0
	for pos <= limit {
		rel := strings.IndexByte(s[pos:limit+1], '<')
		if rel < 0 {
			return -1
		}
		cand := pos + rel
		c1 := s[cand+1]
		if c1 == 's' || c1 == 'S' {
			if asciiLowerExtractByte(s[cand+2]) == 'd' &&
				asciiLowerExtractByte(s[cand+3]) == 'n' &&
				asciiLowerExtractByte(s[cand+4]) == 'e' &&
				asciiLowerExtractByte(s[cand+5]) == 'n' &&
				asciiLowerExtractByte(s[cand+6]) == 't' &&
				asciiLowerExtractByte(s[cand+7]) == 'r' &&
				asciiLowerExtractByte(s[cand+8]) == 'y' {
				return cand
			}
		}
		pos = cand + 1
	}
	return -1
}

func indexOFACSDNCloseGo(s string) int {
	const needle = "</sdnentry>"
	n := len(s)
	limit := n - len(needle)
	pos := 0
	for pos <= limit {
		rel := strings.Index(s[pos:], "</")
		if rel < 0 {
			return -1
		}
		cand := pos + rel
		if cand > limit {
			return -1
		}
		c2 := s[cand+2]
		if c2 == 's' || c2 == 'S' {
			if asciiLowerExtractByte(s[cand+3]) == 'd' &&
				asciiLowerExtractByte(s[cand+4]) == 'n' &&
				asciiLowerExtractByte(s[cand+5]) == 'e' &&
				asciiLowerExtractByte(s[cand+6]) == 'n' &&
				asciiLowerExtractByte(s[cand+7]) == 't' &&
				asciiLowerExtractByte(s[cand+8]) == 'r' &&
				asciiLowerExtractByte(s[cand+9]) == 'y' &&
				s[cand+10] == '>' {
				return cand
			}
		}
		pos = cand + 2
	}
	return -1
}

func wave3TradeFormatOFACSDNXML(rawBody, origURL string) (*DeclarativeFormattedDoc, bool) {
	probe := rawBody
	if len(probe) > 8192 {
		probe = probe[:8192]
	}
	probeLower := asciiLowerExtractString(probe)
	if strings.Contains(probeLower, "<html") ||
		strings.Contains(probeLower, "<!doctype html") ||
		strings.Contains(probeLower, "access denied") ||
		strings.Contains(probeLower, "page not found") {
		return nil, false
	}
	if !strings.Contains(probeLower, "<sdnlist") && !strings.Contains(probeLower, "<sdnentry") {
		return nil, false
	}

	pubInfo := ""
	pos := 0
	if inner, endPos, ok := findLinearElementInnerGo(probe, "publshinformation", 0); ok {
		pubInfo = inner
		pos = endPos
	} else if inner, endPos, ok := findLinearElementInnerGo(probe, "publishinformation", 0); ok {
		pubInfo = inner
		pos = endPos
	}
	pubDate := ""
	declaredTotal := 0
	if pubInfo != "" {
		pubDate = wave3TradeNormalizeDate(waveCommonCleanText(extractXMLTagTextGo(pubInfo, "Publish_Date")))
		if rcStr := waveCommonCleanText(extractXMLTagTextGo(pubInfo, "Record_Count")); rcStr != "" {
			if rc, err := strconv.Atoi(rcStr); err == nil && rc > 0 {
				declaredTotal = rc
			}
		}
	}

	// Bounded linear scan of complete <sdnEntry>...</sdnEntry> elements.
	// Stops cleanly before any partial/truncated trailing <sdnEntry> at the Range boundary.
	var recs []map[string]any
	var rows [][]string
	truncatedTail := false
	for len(recs) < wave3TradeMaxOFACRecords && pos < len(rawBody) {
		relOpen := indexOFACSDNOpenGo(rawBody[pos:])
		if relOpen < 0 {
			break
		}
		openStart := pos + relOpen
		afterName := openStart + len("<sdnEntry")
		if afterName >= len(rawBody) {
			truncatedTail = true
			break
		}
		ch := rawBody[afterName]
		if ch != '>' && ch != ' ' && ch != '\t' && ch != '\r' && ch != '\n' {
			pos = afterName
			continue
		}
		gtRel := strings.IndexByte(rawBody[afterName:], '>')
		if gtRel < 0 {
			truncatedTail = true
			break
		}
		bodyStart := afterName + gtRel + 1
		closeRel := indexOFACSDNCloseGo(rawBody[bodyStart:])
		if closeRel < 0 {
			// Truncated trailing entry at 2 MiB byte boundary — stop cleanly.
			truncatedTail = true
			break
		}
		entryXML := rawBody[bodyStart : bodyStart+closeRel]
		pos = bodyStart + closeRel + len("</sdnEntry>")

		uid := SanitizeSchemaPlainField(waveCommonCleanText(extractXMLTagTextGo(entryXML, "uid")), 32)
		firstName := SanitizeSchemaPlainField(waveCommonCleanText(extractXMLTagTextGo(entryXML, "firstName")), 120)
		lastName := SanitizeSchemaPlainField(waveCommonCleanText(extractXMLTagTextGo(entryXML, "lastName")), 160)
		fullName := strings.TrimSpace(strings.TrimSpace(firstName + " " + lastName))
		sdnType := SanitizeSchemaPlainField(waveCommonCleanText(extractXMLTagTextGo(entryXML, "sdnType")), 48)
		if fullName == "" && uid == "" {
			continue
		}

		var programs []string
		seenProg := make(map[string]bool)
		if progList, _, okP := findLinearElementInnerGo(entryXML, "programlist", 0); okP {
			for _, pInner := range findAllLinearElementInnersGo(progList, "program", 8) {
				p := SanitizeSchemaPlainField(waveCommonCleanText(pInner), 48)
				if p != "" && !seenProg[p] {
					seenProg[p] = true
					programs = append(programs, p)
				}
			}
		}

		var akas []string
		if akaList, _, okA := findLinearElementInnerGo(entryXML, "akalist", 0); okA {
			for _, aInner := range findAllLinearElementInnersGo(akaList, "aka", 4) {
				af := SanitizeSchemaPlainField(waveCommonCleanText(extractXMLTagTextGo(aInner, "firstName")), 80)
				al := SanitizeSchemaPlainField(waveCommonCleanText(extractXMLTagTextGo(aInner, "lastName")), 100)
				aName := strings.TrimSpace(strings.TrimSpace(af + " " + al))
				if aName != "" {
					akas = append(akas, aName)
				}
			}
		}

		var countries []string
		seenCountry := make(map[string]bool)
		if addrList, _, okAddr := findLinearElementInnerGo(entryXML, "addresslist", 0); okAddr {
			for _, addrInner := range findAllLinearElementInnersGo(addrList, "address", 4) {
				country := SanitizeSchemaPlainField(waveCommonCleanText(extractXMLTagTextGo(addrInner, "country")), 64)
				if country != "" && !seenCountry[country] {
					seenCountry[country] = true
					countries = append(countries, country)
				}
			}
		}

		rec := map[string]any{
			"source": "ofac-sdn",
			"uid":    uid,
			"name":   fullName,
		}
		if sdnType != "" {
			rec["sdnType"] = sdnType
		}
		if len(programs) > 0 {
			rec["programs"] = programs
		}
		if len(akas) > 0 {
			rec["aliases"] = akas
		}
		if len(countries) > 0 {
			rec["countries"] = countries
		}
		recs = append(recs, rec)
		rows = append(rows, []string{
			wave3TradeFirstNonEmpty(uid, "-"),
			wave3TradeFirstNonEmpty(fullName, "-"),
			wave3TradeFirstNonEmpty(sdnType, "-"),
			wave3TradeFirstNonEmpty(strings.Join(programs, ", "), "-"),
			wave3TradeFirstNonEmpty(strings.Join(countries, ", "), "-"),
		})
	}

	if len(recs) == 0 {
		return nil, false
	}

	totalCount := len(recs)
	if declaredTotal > totalCount {
		totalCount = declaredTotal
	} else if pos < len(rawBody) && indexOFACSDNOpenGo(rawBody[pos:]) >= 0 {
		totalCount = len(recs) + 1
	}

	title := "OFAC Specially Designated Nationals (SDN) List"
	var bullets []string
	if pubDate != "" {
		bullets = append(bullets, "- **Published Date**: "+pubDate)
	}
	if declaredTotal > 0 {
		bullets = append(bullets, fmt.Sprintf("- **Declared Record Count**: %d", declaredTotal))
	}
	bullets = append(bullets, fmt.Sprintf("- **Returned Sample**: %d complete entries", len(recs)))
	if truncatedTail {
		bullets = append(bullets, "- **Bounded Scan**: Stopped cleanly before truncated trailing `<sdnEntry>`")
	}

	blocks := []string{
		"# " + title,
		strings.Join(bullets, "\n"),
		"## SDN Entries\n\n" + formatDeclarativeGFMTable(
			[]string{"UID", "Name", "Type", "Programs", "Countries"},
			rows,
		),
	}
	truncated := totalCount > len(recs) || truncatedTail
	doc := &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  strings.Join(blocks, "\n\n"),
		Links:     []string{origURL},
		Records:   recs,
		Total:     wave3TradeIntPtr(totalCount),
		Returned:  wave3TradeIntPtr(len(recs)),
		Truncated: wave3TradeBoolPtr(truncated),
	}
	if truncated {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return doc, true
}

package extract

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
)

const (
	regulatorsHealthMaxHTMLBytes    = 2 * 1024 * 1024
	regulatorsHealthMaxJSONBytes    = maxSiteJSONBytes
	regulatorsHealthMaxTextBytes    = 4 * 1024 * 1024
	regulatorsHealthMaxRecords      = 25
	regulatorsHealthMaxHPTLocations = 50
)

var regulatorsHealthFinalizeOpts = finalizeDocOpts{MaxRecords: regulatorsHealthMaxRecords}

// registerBuiltinHTMLModesRegulatorsHealth registers this file's HTML modes; called once by ensureBuiltinHTMLModesRegistered.
// Every mode was migrated to its adapter's `mode: dsl_v2` htmlRoute; the names stay registered as dispatchers so
// packs and older manifests that still say `uses: legacy/<mode>` keep loading.
func registerBuiltinHTMLModesRegulatorsHealth() {
	registerDSLV2DispatchHTMLModes(map[string]string{
		"gao_reports_html":            "gao-reports",
		"cbo_html":                    "cbo",
		"everycrs_html":               "everycrsreport",
		"gov_wp_newsroom_html":        "gov-wordpress-newsrooms",
		"gsa_site_scanning_html":      "gsa-site-scanning",
		"va_facilities_html":          "va-lighthouse-facilities",
		"healthcare_gov_html":         "healthcare-gov-marketplace",
		"cms_price_transparency_html": "cms-price-transparency",
		"medicaid_nadac_html":         "medicaid-nadac",
		"usps_docs_html":              "usps-addresses",
		"sba_dsbs_loans_html":         "sba-dsbs-loans",
	})
}

// IsRegulatorsHealthJSONMode reports whether mode is one of the Category K Part 2 JSON formatters (#291-#300).
func IsRegulatorsHealthJSONMode(mode string) bool {
	switch mode {
	case "healthcare_marketplace_json",
		"cms_mrf_json",
		"medicaid_nadac_json",
		"carrier_tracking_json",
		"sba_dkan_json":
		return true
	default:
		return false
	}
}

// IsRegulatorsHealthTextMode reports whether mode is one of the Category K Part 2 text/RSS/CSV formatters (#289-#291, #296).
func IsRegulatorsHealthTextMode(mode string) bool {
	switch mode {
	case "gao_rss_xml",
		"cbo_rss_xml",
		"everycrs_csv",
		"cms_hpt_txt",
		"cms_mrf_csv":
		return true
	default:
		return false
	}
}

// FormatRegulatorsHealthJSONDoc formats a Category K Part 2 JSON twin payload into DeclarativeFormattedDoc.
func FormatRegulatorsHealthJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsRegulatorsHealthJSONMode(mode) || len(raw) == 0 || len(raw) > regulatorsHealthMaxJSONBytes {
		return nil, false
	}

	// #296 cms_mrf_json must detect ZIP (PK\x03\x04) and gzip (\x1f\x8b) magic bytes before JSON parsing.
	if mode == "cms_mrf_json" {
		if archFmt := regulatorsHealthDetectArchiveFormat(raw); archFmt != "" {
			doc := regulatorsHealthFormatCMSArchiveDoc(archFmt, len(raw), origURL)
			return commonFinalizeDoc(doc, regulatorsHealthFinalizeOpts), true
		}
		doc, handled := regulatorsHealthFormatCMSMRFJSON(raw, origURL)
		if !handled || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
			return nil, false
		}
		return commonFinalizeDoc(doc, regulatorsHealthFinalizeOpts), true
	}

	trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte("\xEF\xBB\xBF")))
	if len(trimmed) == 0 || (trimmed[0] != '{' && trimmed[0] != '[') {
		return nil, false
	}
	// Migrated to dslV2 routes (DSL v2 batches 5 & 34). The mode names stay so packs and manifests that still say
	// `uses: legacy/<mode>` (the frozen pack baseline) validate; every route of each adapter runs the same spec.
	switch mode {
	case "healthcare_marketplace_json":
		return formatAdapterDSLV2CompanionJSON("healthcare-gov-marketplace", trimmed, origURL)
	case "carrier_tracking_json":
		return formatAdapterDSLV2CompanionJSON("carrier-tracking-official", trimmed, origURL)
	case "medicaid_nadac_json":
		return formatAdapterDSLV2CompanionJSON("medicaid-nadac", trimmed, origURL)
	case "sba_dkan_json":
		return formatAdapterDSLV2CompanionJSON("sba-dsbs-loans", trimmed, origURL)
	}
	return nil, false
}

// FormatRegulatorsHealthTextDoc formats a Category K Part 2 text/RSS/CSV payload into DeclarativeFormattedDoc.
func FormatRegulatorsHealthTextDoc(mode, rawBody string, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsRegulatorsHealthTextMode(mode) || len(rawBody) == 0 || len(rawBody) > regulatorsHealthMaxTextBytes {
		return nil, false
	}
	switch mode {
	case "everycrs_csv":
		// Migrated to the everycrsreport adapter's dslV2 spec (PRIMITIVES-RFC P11 line readers). The mode name
		// stays so packs and manifests that still say `uses: legacy/<mode>` validate.
		return formatAdapterDSLV2CompanionText("everycrsreport", "/reports.csv", rawBody, origURL)
	case "cms_hpt_txt":
		return formatAdapterDSLV2CompanionText("cms-price-transparency", "/cms-hpt.txt", rawBody, origURL)
	case "gao_rss_xml":
		// DSL v2 batch 5: RSS/Atom feeds run the adapter's `source.kind: xml` dslV2 route.
		return formatAdapterDSLV2XMLRoute("gao-reports", []byte(rawBody), origURL)
	case "cbo_rss_xml":
		return formatAdapterDSLV2XMLRoute("cbo", []byte(rawBody), origURL)
	}

	if mode == "cms_mrf_csv" {
		if archFmt := regulatorsHealthDetectArchiveFormat([]byte(rawBody)); archFmt != "" {
			doc := regulatorsHealthFormatCMSArchiveDoc(archFmt, len(rawBody), origURL)
			return commonFinalizeDoc(doc, regulatorsHealthFinalizeOpts), true
		}
	}

	var doc *DeclarativeFormattedDoc
	var handled bool
	switch mode {
	case "cms_mrf_csv":
		doc, handled = regulatorsHealthFormatCMSMRFCSV(rawBody, origURL)
	}
	if !handled || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return commonFinalizeDoc(doc, regulatorsHealthFinalizeOpts), true
}

// ── Prefilters & Common Negative Shell Guards ───────────────────────────────────────────────────

// ── Shared Formatting & DOM Helpers ─────────────────────────────────────────────────────────────

func regulatorsHealthIntPtr(n int) *int    { return &n }
func regulatorsHealthBoolPtr(b bool) *bool { return &b }

func regulatorsHealthPlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(regulatorsHealthStringVal(v), maxLen)
}

func regulatorsHealthFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func regulatorsHealthStringVal(v any) string {
	switch tv := v.(type) {
	case string:
		return strings.TrimSpace(tv)
	case json.Number:
		return tv.String()
	case float64:
		if math.IsNaN(tv) || math.IsInf(tv, 0) {
			return ""
		}
		if tv == math.Trunc(tv) {
			return strconv.FormatInt(int64(tv), 10)
		}
		return strconv.FormatFloat(tv, 'f', -1, 64)
	case int:
		return strconv.Itoa(tv)
	case int64:
		return strconv.FormatInt(tv, 10)
	case bool:
		if tv {
			return "true"
		}
		return "false"
	default:
		return ""
	}
}

func regulatorsHealthSlice(v any) []any {
	if s, ok := v.([]any); ok {
		return s
	}
	return nil
}

func regulatorsHealthAddLink(links *[]string, seen map[string]bool, raw, base string) {
	u := SanitizeSchemaHTTPSURL(raw, base)
	if u != "" && !seen[u] {
		seen[u] = true
		*links = append(*links, u)
	}
}

func regulatorsHealthJoinBullets(bullets []string) string {
	if len(bullets) == 0 {
		return ""
	}
	return strings.Join(bullets, "\n")
}

// ── #289 GAO Reports & #290 CBO RSS/HTML ────────────────────────────────────────────────────────

// ── #291 EveryCRSReport (CSV, HTML) ─────────────────────────────────────────────────────────────

// ── #292 Federal .gov WordPress Newsrooms ───────────────────────────────────────────────────────

// ── #294 VA Lighthouse Facilities ───────────────────────────────────────────────────────────────

// ── #295 HealthCare.gov Marketplace ─────────────────────────────────────────────────────────────

// ── #296 CMS Price Transparency (HPT, MRF JSON, MRF CSV, Archive Magic, HTML) ───────────────────

func regulatorsHealthDetectArchiveFormat(raw []byte) string {
	if len(raw) >= 4 && raw[0] == 'P' && raw[1] == 'K' && raw[2] == 0x03 && raw[3] == 0x04 {
		return "zip"
	}
	if len(raw) >= 2 && raw[0] == 0x1f && raw[1] == 0x8b {
		return "gzip"
	}
	// Handle UTF-8 encoded 0x1f 0x8b when passed as a JS string across the WASM boundary.
	if len(raw) >= 3 && raw[0] == 0x1f && raw[1] == 0xc2 && raw[2] == 0x8b {
		return "gzip"
	}
	return ""
}

func regulatorsHealthFormatCMSArchiveDoc(formatName string, sampleBytes int, origURL string) *DeclarativeFormattedDoc {
	upper := strings.ToUpper(formatName)
	title := "CMS Machine-Readable Archive (" + upper + ")"
	bullets := []string{
		"- **Format**: `" + upper + "`",
		fmt.Sprintf("- **Sample Bytes Read**: %d", sampleBytes),
		"- **Status**: Compressed archive detected via magic bytes; download and decompress offline for full charge tables.",
	}
	if safeU := SanitizeSchemaHTTPSURL(origURL, origURL); safeU != "" {
		bullets = append(bullets, "- **Source URL**: ["+safeU+"]("+safeU+")")
	}
	return &DeclarativeFormattedDoc{
		Title:    title,
		Markdown: "# " + title + "\n\n" + regulatorsHealthJoinBullets(bullets),
		Records: []map[string]any{{
			"format":      formatName,
			"archive":     true,
			"sampleBytes": sampleBytes,
			"url":         SanitizeSchemaHTTPSURL(origURL, origURL),
		}},
	}
}

func regulatorsHealthFormatCMSMRFJSON(raw []byte, origURL string) (*DeclarativeFormattedDoc, bool) {
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte("\xEF\xBB\xBF")))
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, false
	}

	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()

	tok, err := dec.Token()
	if err != nil {
		return nil, false
	}
	delim, ok := tok.(json.Delim)
	if !ok || delim != '{' {
		return nil, false
	}

	var hospitalName, lastUpdated, version, entityName, entityType string
	var locationNames, addresses, npis []string
	var chargeRows [][]string
	var chargeRecords []map[string]any
	var ticRows [][]string
	var ticRecords []map[string]any
	var blobRows [][]string
	var blobRecords []map[string]any
	var links []string
	seenLinks := make(map[string]bool)
	hasMRFSignal := false

	for dec.More() {
		kt, kErr := dec.Token()
		if kErr != nil {
			break
		}
		key, isKey := kt.(string)
		if !isKey {
			break
		}
		switch key {
		case "hospital_name":
			var v any
			if dec.Decode(&v) != nil {
				goto doneStream
			}
			hospitalName = regulatorsHealthPlain(v, 200)
			if hospitalName != "" {
				hasMRFSignal = true
			}
		case "reporting_entity_name":
			var v any
			if dec.Decode(&v) != nil {
				goto doneStream
			}
			entityName = regulatorsHealthPlain(v, 200)
			if entityName != "" {
				hasMRFSignal = true
			}
		case "reporting_entity_type":
			var v any
			if dec.Decode(&v) != nil {
				goto doneStream
			}
			entityType = regulatorsHealthPlain(v, 120)
		case "last_updated_on":
			var v any
			if dec.Decode(&v) != nil {
				goto doneStream
			}
			lastUpdated = regulatorsHealthPlain(v, 64)
		case "version":
			var v any
			if dec.Decode(&v) != nil {
				goto doneStream
			}
			version = regulatorsHealthPlain(v, 32)
		case "location_name":
			var v any
			if dec.Decode(&v) != nil {
				goto doneStream
			}
			switch tv := v.(type) {
			case string:
				if s := regulatorsHealthPlain(tv, 160); s != "" {
					locationNames = append(locationNames, s)
				}
			case []any:
				for _, el := range tv {
					if len(locationNames) >= 10 {
						break
					}
					if s := regulatorsHealthPlain(el, 160); s != "" {
						locationNames = append(locationNames, s)
					}
				}
			}
		case "hospital_address":
			var v any
			if dec.Decode(&v) != nil {
				goto doneStream
			}
			switch tv := v.(type) {
			case string:
				if s := regulatorsHealthPlain(tv, 200); s != "" {
					addresses = append(addresses, s)
				}
			case []any:
				for _, el := range tv {
					if len(addresses) >= 10 {
						break
					}
					if s := regulatorsHealthPlain(el, 200); s != "" {
						addresses = append(addresses, s)
					}
				}
			}
		case "type_2_npi":
			var v any
			if dec.Decode(&v) != nil {
				goto doneStream
			}
			switch tv := v.(type) {
			case string, json.Number:
				if s := regulatorsHealthPlain(tv, 32); s != "" {
					npis = append(npis, s)
				}
			case []any:
				for _, el := range tv {
					if len(npis) >= 10 {
						break
					}
					if s := regulatorsHealthPlain(el, 32); s != "" {
						npis = append(npis, s)
					}
				}
			}
		case "standard_charge_information":
			hasMRFSignal = true
			arrTok, aErr := dec.Token()
			if aErr != nil {
				goto doneStream
			}
			if arrDelim, isArr := arrTok.(json.Delim); isArr && arrDelim == '[' {
				for dec.More() && len(chargeRecords) < regulatorsHealthMaxRecords {
					var item map[string]any
					if iErr := dec.Decode(&item); iErr != nil {
						goto doneStream
					}
					desc := regulatorsHealthPlain(item["description"], 200)
					codeStr, codeType := "", ""
					for _, ci := range regulatorsHealthSlice(item["code_information"]) {
						cm := commonAsMap(ci)
						if cm == nil {
							continue
						}
						codeStr = regulatorsHealthPlain(cm["code"], 40)
						codeType = regulatorsHealthPlain(cm["type"], 32)
						if codeStr != "" {
							break
						}
					}
					gross, cash, minChg, maxChg := "", "", "", ""
					for _, sc := range regulatorsHealthSlice(item["standard_charges"]) {
						sm := commonAsMap(sc)
						if sm == nil {
							continue
						}
						gross = regulatorsHealthFirstNonEmpty(gross, regulatorsHealthPlain(sm["gross_charge"], 24))
						cash = regulatorsHealthFirstNonEmpty(cash, regulatorsHealthPlain(sm["discounted_cash"], 24))
						minChg = regulatorsHealthFirstNonEmpty(minChg, regulatorsHealthPlain(sm["minimum"], 24))
						maxChg = regulatorsHealthFirstNonEmpty(maxChg, regulatorsHealthPlain(sm["maximum"], 24))
					}
					chargeRecords = append(chargeRecords, map[string]any{
						"description":    desc,
						"code":           codeStr,
						"codeType":       codeType,
						"grossCharge":    gross,
						"discountedCash": cash,
						"minimumCharge":  minChg,
						"maximumCharge":  maxChg,
					})
					chargeRows = append(chargeRows, []string{
						escapeDeclMarkdownBrackets(desc),
						regulatorsHealthFirstNonEmpty(codeType+" "+codeStr, "-"),
						gross,
						cash,
					})
				}
				// Stop scanning once bounded sample is collected to keep bounded 2 MiB parsing fast.
				if len(chargeRecords) >= regulatorsHealthMaxRecords {
					goto doneStream
				}
			}
		case "reporting_structure":
			hasMRFSignal = true
			arrTok, aErr := dec.Token()
			if aErr != nil {
				goto doneStream
			}
			if arrDelim, isArr := arrTok.(json.Delim); isArr && arrDelim == '[' {
				for dec.More() && len(ticRecords) < regulatorsHealthMaxRecords {
					var entry map[string]any
					if iErr := dec.Decode(&entry); iErr != nil {
						goto doneStream
					}
					var planNames []string
					for _, rp := range regulatorsHealthSlice(entry["reporting_plans"]) {
						pm := commonAsMap(rp)
						if pm == nil {
							continue
						}
						if pn := regulatorsHealthPlain(pm["plan_name"], 120); pn != "" && len(planNames) < 3 {
							planNames = append(planNames, pn)
						}
					}
					var fileURLs []string
					for _, inf := range regulatorsHealthSlice(entry["in_network_files"]) {
						fm := commonAsMap(inf)
						if fm == nil {
							continue
						}
						if loc := SanitizeSchemaHTTPSURL(fm["location"], origURL); loc != "" {
							regulatorsHealthAddLink(&links, seenLinks, loc, origURL)
							if len(fileURLs) < 2 {
								fileURLs = append(fileURLs, loc)
							}
						}
					}
					if aa := commonAsMap(entry["allowed_amount_file"]); aa != nil {
						if loc := SanitizeSchemaHTTPSURL(aa["location"], origURL); loc != "" {
							regulatorsHealthAddLink(&links, seenLinks, loc, origURL)
						}
					}
					plansJoined := strings.Join(planNames, "; ")
					fileCell := "-"
					if len(fileURLs) > 0 {
						fileCell = "[MRF](" + fileURLs[0] + ")"
					}
					ticRecords = append(ticRecords, map[string]any{
						"plans":          plansJoined,
						"inNetworkFiles": len(regulatorsHealthSlice(entry["in_network_files"])),
						"sampleFileUrl":  regulatorsHealthFirstNonEmpty(append(fileURLs, "")[0]),
					})
					ticRows = append(ticRows, []string{
						escapeDeclMarkdownBrackets(regulatorsHealthFirstNonEmpty(plansJoined, "Plan Group")),
						strconv.Itoa(len(regulatorsHealthSlice(entry["in_network_files"]))),
						fileCell,
					})
				}
				if len(ticRecords) >= regulatorsHealthMaxRecords {
					goto doneStream
				}
			}
		case "blobs":
			hasMRFSignal = true
			arrTok, aErr := dec.Token()
			if aErr != nil {
				goto doneStream
			}
			if arrDelim, isArr := arrTok.(json.Delim); isArr && arrDelim == '[' {
				for dec.More() && len(blobRecords) < regulatorsHealthMaxRecords {
					var b map[string]any
					if iErr := dec.Decode(&b); iErr != nil {
						goto doneStream
					}
					bName := regulatorsHealthPlain(b["name"], 180)
					dl := SanitizeSchemaHTTPSURL(b["downloadUrl"], origURL)
					sz := regulatorsHealthPlain(b["size"], 32)
					if dl != "" {
						regulatorsHealthAddLink(&links, seenLinks, dl, origURL)
					}
					if bName == "" && dl == "" {
						continue
					}
					blobRecords = append(blobRecords, map[string]any{
						"name":        bName,
						"downloadUrl": dl,
						"size":        sz,
					})
					nameCell := escapeDeclMarkdownBrackets(bName)
					if dl != "" {
						nameCell = "[" + nameCell + "](" + dl + ")"
					}
					blobRows = append(blobRows, []string{nameCell, sz})
				}
				if len(blobRecords) >= regulatorsHealthMaxRecords {
					goto doneStream
				}
			}
		default:
			if skipJSONValue(dec) != nil {
				goto doneStream
			}
		}
	}

doneStream:
	if !hasMRFSignal {
		return nil, false
	}

	if len(blobRecords) > 0 {
		title := "UHC Transparency in Coverage Index"
		return &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  "# " + title + "\n\n" + formatDeclarativeGFMTable([]string{"File", "Size (Bytes)"}, blobRows),
			Links:     links,
			Records:   blobRecords,
			Returned:  regulatorsHealthIntPtr(len(blobRecords)),
			Truncated: regulatorsHealthBoolPtr(len(blobRecords) >= regulatorsHealthMaxRecords),
		}, true
	}

	if entityName != "" || len(ticRecords) > 0 {
		title := regulatorsHealthFirstNonEmpty(entityName, "CMS Transparency in Coverage Table of Contents")
		var bullets []string
		if entityType != "" {
			bullets = append(bullets, "- **Reporting Entity Type**: "+escapeDeclMarkdownBrackets(entityType))
		}
		if lastUpdated != "" {
			bullets = append(bullets, "- **Last Updated**: "+escapeDeclMarkdownBrackets(lastUpdated))
		}
		if version != "" {
			bullets = append(bullets, "- **Schema Version**: `"+sanitizeDeclInlineCodeVal(version)+"`")
		}
		var md []string
		md = append(md, "# "+escapeDeclMarkdownBrackets(title))
		if len(bullets) > 0 {
			md = append(md, regulatorsHealthJoinBullets(bullets))
		}
		if len(ticRows) > 0 {
			md = append(md, formatDeclarativeGFMTable([]string{"Reporting Plans", "In-Network Files", "Sample File"}, ticRows))
		}
		return &DeclarativeFormattedDoc{
			Title:         title,
			PublishedTime: lastUpdated,
			Markdown:      strings.Join(md, "\n\n"),
			Links:         links,
			Records:       ticRecords,
			Returned:      regulatorsHealthIntPtr(len(ticRecords)),
			Truncated:     regulatorsHealthBoolPtr(len(ticRecords) >= regulatorsHealthMaxRecords),
		}, true
	}

	title := regulatorsHealthFirstNonEmpty(hospitalName, "Hospital Standard Charges MRF")
	var bullets []string
	if lastUpdated != "" {
		bullets = append(bullets, "- **Last Updated**: "+escapeDeclMarkdownBrackets(lastUpdated))
	}
	if version != "" {
		bullets = append(bullets, "- **CMS Version**: `"+sanitizeDeclInlineCodeVal(version)+"`")
	}
	if len(locationNames) > 0 {
		bullets = append(bullets, "- **Locations**: "+escapeDeclMarkdownBrackets(strings.Join(locationNames, ", ")))
	}
	if len(addresses) > 0 {
		bullets = append(bullets, "- **Address**: "+escapeDeclMarkdownBrackets(strings.Join(addresses, "; ")))
	}
	if len(npis) > 0 {
		bullets = append(bullets, "- **Type 2 NPI**: `"+sanitizeDeclInlineCodeVal(strings.Join(npis, ", "))+"`")
	}

	var md []string
	md = append(md, "# "+escapeDeclMarkdownBrackets(title))
	if len(bullets) > 0 {
		md = append(md, regulatorsHealthJoinBullets(bullets))
	}
	if len(chargeRows) > 0 {
		md = append(md, "## Sample Standard Charges\n\n"+formatDeclarativeGFMTable([]string{"Description", "Code", "Gross Charge", "Discounted Cash"}, chargeRows))
	}
	return &DeclarativeFormattedDoc{
		Title:         title,
		PublishedTime: lastUpdated,
		Markdown:      strings.Join(md, "\n\n"),
		Records:       chargeRecords,
		Returned:      regulatorsHealthIntPtr(len(chargeRecords)),
		Truncated:     regulatorsHealthBoolPtr(len(chargeRecords) >= regulatorsHealthMaxRecords),
	}, true
}

func regulatorsHealthFormatCMSMRFCSV(rawBody, origURL string) (*DeclarativeFormattedDoc, bool) {
	if isLikelyHTMLSoft404(rawBody) {
		return nil, false
	}
	clean := strings.TrimPrefix(rawBody, "\ufeff")
	r := csv.NewReader(strings.NewReader(clean))
	r.FieldsPerRecord = -1

	row0, err0 := r.Read()
	if err0 != nil || len(row0) < 2 {
		return nil, false
	}

	// CMS MRF v2/v3 CSV puts metadata headers in Row 0, metadata values in Row 1, charge headers in Row 2, and charge rows in Row 3+.
	metaHeaders := make(map[string]int, len(row0))
	for i, h := range row0 {
		metaHeaders[strings.ToLower(strings.TrimSpace(h))] = i
	}
	_, hasHospName := metaHeaders["hospital_name"]
	_, hasVersion := metaHeaders["version"]
	_, hasLastUpd := metaHeaders["last_updated_on"]

	if hasHospName || hasVersion || hasLastUpd {
		row1, err1 := r.Read()
		if err1 != nil {
			return nil, false
		}
		getMeta := func(keys ...string) string {
			for _, k := range keys {
				for hName, idx := range metaHeaders {
					if (hName == k || strings.HasPrefix(hName, k+"|")) && idx < len(row1) {
						if v := strings.TrimSpace(row1[idx]); v != "" {
							return v
						}
					}
				}
			}
			return ""
		}

		hospName := getMeta("hospital_name")
		lastUpd := getMeta("last_updated_on")
		version := getMeta("version")
		locName := getMeta("location_name")
		hospAddr := getMeta("hospital_address")
		npi := getMeta("type_2_npi")
		licenseNum := getMeta("license_number")

		var chargeHeaders []string
		if row2, err2 := r.Read(); err2 == nil {
			chargeHeaders = row2
		}

		var chargeRows [][]string
		var records []map[string]any
		if len(chargeHeaders) > 0 {
			chIdx := make(map[string]int, len(chargeHeaders))
			for i, h := range chargeHeaders {
				chIdx[strings.ToLower(strings.TrimSpace(h))] = i
			}
			getCell := func(row []string, candidates ...string) string {
				for _, c := range candidates {
					if idx, ok := chIdx[c]; ok && idx < len(row) {
						if v := strings.TrimSpace(row[idx]); v != "" {
							return v
						}
					}
				}
				return ""
			}
			for len(records) < regulatorsHealthMaxRecords {
				crow, cErr := r.Read()
				if cErr != nil {
					// Tolerate io.EOF or truncated quote at the 2 MiB boundary.
					break
				}
				desc := getCell(crow, "description")
				code := getCell(crow, "code|1", "code")
				codeType := getCell(crow, "code|1|type", "code_type")
				gross := getCell(crow, "standard_charge|gross", "gross_charge")
				cash := getCell(crow, "standard_charge|discounted_cash", "discounted_cash")
				if desc == "" && code == "" {
					continue
				}
				records = append(records, map[string]any{
					"description":    desc,
					"code":           code,
					"codeType":       codeType,
					"grossCharge":    gross,
					"discountedCash": cash,
				})
				chargeRows = append(chargeRows, []string{
					escapeDeclMarkdownBrackets(desc),
					regulatorsHealthFirstNonEmpty(codeType+" "+code, "-"),
					gross,
					cash,
				})
			}
		}

		title := regulatorsHealthFirstNonEmpty(hospName, "Hospital Standard Charges CSV")
		var bullets []string
		if lastUpd != "" {
			bullets = append(bullets, "- **Last Updated**: "+escapeDeclMarkdownBrackets(lastUpd))
		}
		if version != "" {
			bullets = append(bullets, "- **CMS Version**: `"+sanitizeDeclInlineCodeVal(version)+"`")
		}
		if locName != "" {
			bullets = append(bullets, "- **Location**: "+escapeDeclMarkdownBrackets(locName))
		}
		if hospAddr != "" {
			bullets = append(bullets, "- **Address**: "+escapeDeclMarkdownBrackets(hospAddr))
		}
		if licenseNum != "" {
			bullets = append(bullets, "- **License**: `"+sanitizeDeclInlineCodeVal(licenseNum)+"`")
		}
		if npi != "" {
			bullets = append(bullets, "- **Type 2 NPI**: `"+sanitizeDeclInlineCodeVal(npi)+"`")
		}

		var md []string
		md = append(md, "# "+escapeDeclMarkdownBrackets(title))
		if len(bullets) > 0 {
			md = append(md, regulatorsHealthJoinBullets(bullets))
		}
		if len(chargeRows) > 0 {
			md = append(md, "## Sample Standard Charges\n\n"+formatDeclarativeGFMTable([]string{"Description", "Code", "Gross Charge", "Discounted Cash"}, chargeRows))
		}
		return &DeclarativeFormattedDoc{
			Title:         title,
			PublishedTime: lastUpd,
			Markdown:      strings.Join(md, "\n\n"),
			Records:       records,
			Returned:      regulatorsHealthIntPtr(len(records)),
			Truncated:     regulatorsHealthBoolPtr(len(records) >= regulatorsHealthMaxRecords),
		}, true
	}

	return nil, false
}

// ── #298 USPS Addresses v3 & #299 Official Carrier Tracking ─────────────────────────────────────

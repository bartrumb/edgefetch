package extract

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"
)

const (
	wave3SecMaxHTMLBytes  = 2 * 1024 * 1024
	wave3SecBGPHEMaxBytes = 1 * 1024 * 1024
	wave3SecMaxJSONBytes  = maxSiteJSONBytes
	wave3SecMaxTextBytes  = 4 * 1024 * 1024
	wave3SecMaxRecords    = 25
)

var wave3SecFinalizeOpts = waveFinalizeOpts{MaxRecords: wave3SecMaxRecords}

// wave3SecurityIntelDSLV2HTMLModes maps every Category M Cybersecurity & Threat Intelligence HTML mode migrated
// to its adapter's `mode: dsl_v2` htmlRoute (DSL v2 batch 44).
var wave3SecurityIntelDSLV2HTMLModes = map[string]string{
	"cisa_kev_html":          "cisa-kev",
	"mitre_attack_html":      "mitre-attack",
	"mitre_cwe_capec_html":   "mitre-cwe-capec",
	"cve_org_html":           "cve-org",
	"cisa_advisories_html":   "cisa-advisories-ics",
	"exploit_db_html":        "exploit-db",
	"cert_transparency_html": "certificate-transparency",
	"bgp_he_html":            "bgp-asn",
}

// registerBuiltinHTMLModesWave3SecurityIntel registers this file's HTML modes; called once by ensureBuiltinHTMLModesRegistered.
func registerBuiltinHTMLModesWave3SecurityIntel() {
	registerWave3SecurityIntelHTMLModes()
}

// RegisterWave3SecurityIntelHTMLModes registers all Category M HTML mode dispatchers.
func RegisterWave3SecurityIntelHTMLModes() {
	registerWave3SecurityIntelHTMLModes()
}

func registerWave3SecurityIntelHTMLModes() {
	registerDSLV2DispatchHTMLModes(wave3SecurityIntelDSLV2HTMLModes)
}

// IsWave3SecurityIntelHTMLMode reports whether mode is one of the Category M HTML extractors.
func IsWave3SecurityIntelHTMLMode(mode string) bool {
	_, ok := wave3SecurityIntelDSLV2HTMLModes[mode]
	return ok
}

func isWave3SecurityIntelJSONMode(mode string) bool {
	return IsWave3SecurityIntelJSONMode(mode)
}

// IsWave3SecurityIntelJSONMode reports whether mode is one of the Category M JSON formatters (#315-#326).
func IsWave3SecurityIntelJSONMode(mode string) bool {
	switch mode {
	case "cisa_kev_json",
		"first_epss_json",
		"mitre_cwe_json",
		"cve_org_json",
		"vendor_csaf_json",
		"cert_transparency_json",
		"rdap_bootstrap_json",
		"rdap_json",
		"bgp_asn_ripe_json": // runs the bgp-asn adapter's dslV2 route (PRIMITIVES-RFC P1)
		return true
	default:
		return false
	}
}

func isWave3SecurityIntelTextMode(mode string) bool {
	return IsWave3SecurityIntelTextMode(mode)
}

// IsWave3SecurityIntelTextMode reports whether mode is one of the Category M text/CSV/STIX/RSS formatters.
func IsWave3SecurityIntelTextMode(mode string) bool {
	switch mode {
	case "cisa_kev_csv",
		"mitre_attack_stix_bundle",
		"cisa_advisories_rss",
		"security_txt_text",
		"exploit_db_csv",
		"exploit_db_rss":
		return true
	default:
		return false
	}
}

func wave3SecDefaultExtractorID(mode string) string {
	switch mode {
	case "cisa_kev_html", "cisa_kev_json", "cisa_kev_csv":
		return "cisa-kev"
	case "first_epss_json":
		return "first-epss"
	case "mitre_attack_html", "mitre_attack_stix_bundle":
		return "mitre-attack"
	case "mitre_cwe_capec_html", "mitre_cwe_json":
		return "mitre-cwe-capec"
	case "cve_org_html", "cve_org_json":
		return "cve-org"
	case "cisa_advisories_html", "cisa_advisories_rss":
		return "cisa-advisories-ics"
	case "vendor_csaf_json":
		return "vendor-csaf"
	case "security_txt_text":
		return "security-txt"
	case "exploit_db_html", "exploit_db_csv", "exploit_db_rss":
		return "exploit-db"
	case "cert_transparency_html", "cert_transparency_json":
		return "certificate-transparency"
	case "rdap_bootstrap_json", "rdap_json":
		return "rdap"
	case "bgp_he_html":
		return "bgp-asn"
	default:
		return ""
	}
}

// Wave3SecurityIntelRunHTML executes a Category M HTML extractor via its pure-data dslV2 htmlRoute.
func Wave3SecurityIntelRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	adapterID, ok := wave3SecurityIntelDSLV2HTMLModes[mode]
	if !ok || len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if mode == "bgp_he_html" {
		if len(rawHTML) > wave3SecBGPHEMaxBytes {
			rawHTML = truncateUTF8SafeFullDocGo(rawHTML, wave3SecBGPHEMaxBytes)
		}
	} else if len(rawHTML) > wave3SecMaxHTMLBytes {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, wave3SecMaxHTMLBytes)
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
	out := dispatchLegacyHTMLModeToDSLV2(adapterID, rawHTML, trimmedBase, nil, extractorID)
	if out == nil || strings.TrimSpace(out.Markdown) == "" {
		return nil
	}
	return sanitizePostFetchResultDeclHTML(out)
}

// RunWave3SecurityIntelHTMLMode executes a Category M HTML extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunWave3SecurityIntelHTMLMode(mode, rawHTML, baseURL string) (string, bool) {
	res := Wave3SecurityIntelRunHTML(mode, rawHTML, baseURL, wave3SecDefaultExtractorID(mode))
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

func formatWave3SecurityIntelJSON(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	return FormatWave3SecurityIntelJSONDoc(mode, raw, params, origURL)
}

// FormatWave3SecurityIntelJSONDoc formats a Category M JSON payload into DeclarativeFormattedDoc.
func FormatWave3SecurityIntelJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave3SecurityIntelJSONMode(mode) || len(raw) == 0 || len(raw) > wave3SecMaxJSONBytes {
		return nil, false
	}
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte("\xEF\xBB\xBF")))
	if len(trimmed) == 0 || (trimmed[0] != '{' && trimmed[0] != '[') {
		return nil, false
	}
	if mode == "bgp_asn_ripe_json" {
		// Migrated to the bgp-asn adapter's dslV2 spec (PRIMITIVES-RFC P1). The mode name stays so packs and
		// manifests that still say `uses: legacy/bgp_asn_ripe_json` (the frozen pack baseline) keep validating.
		return formatAdapterDSLV2CompanionJSON("bgp-asn", trimmed, origURL)
	}
	// DSL v2 batch 2: these modes run their adapters' dslV2 twin routes (PRIMITIVES-RFC P10 policy keeps the names
	// compiled in for packs and manifests that still say `uses: legacy/<mode>`).
	switch mode {
	case "cisa_kev_json":
		return formatAdapterDSLV2CompanionJSON("cisa-kev", trimmed, origURL)
	case "first_epss_json":
		return formatAdapterDSLV2CompanionJSON("first-epss", trimmed, origURL)
	case "cert_transparency_json":
		return formatAdapterDSLV2CompanionJSON("certificate-transparency", trimmed, origURL)
	case "mitre_cwe_json":
		// Migrated to the mitre-cwe-capec adapter's dslV2 spec (P10 variants + P7 pagination.returnedVar).
		return formatAdapterDSLV2CompanionJSON("mitre-cwe-capec", trimmed, origURL)
	case "vendor_csaf_json":
		// DSL v2 batch 31: developer/vendor-csaf is 100% pure-data dslV2; the kept legacy mode name dispatches to it.
		return formatAdapterDSLV2CompanionJSON("vendor-csaf", trimmed, origURL)
	case "cve_org_json":
		// DSL v2 batch 34: cve-org's cveawg.mitre.org /api/cve/{cveId} route runs its pure-data dslV2 spec.
		return formatAdapterDSLV2CompanionJSON("cve-org", trimmed, origURL)
	case "rdap_bootstrap_json":
		// DSL v2 batch 36: developer/rdap routes[0] formats data.iana.org /rdap/*.json bootstrap registries via tupleRows.
		return formatAdapterDSLV2HostRouteJSON("rdap", "data.iana.org", trimmed, origURL)
	case "rdap_json":
		// DSL v2 batch 36: developer/rdap routes[1..2] inherit the top-level RFC 9083 RDAP object dslV2 spec (P35).
		return formatAdapterDSLV2PickRouteJSON("rdap", func(r *DeclarativeRouteSpec) bool {
			return len(r.Match.ExcludeHosts) > 0
		}, trimmed, origURL, params)
	}
	return nil, false
}

// FormatWave3SecurityIntelJSONMode formats a Category M JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave3SecurityIntelJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave3SecurityIntelJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

func formatWave3SecurityIntelText(mode, rawBody string, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	return FormatWave3SecurityIntelTextDoc(mode, rawBody, params, origURL)
}

// FormatWave3SecurityIntelTextDoc formats a Category M text/CSV/STIX/RSS payload into DeclarativeFormattedDoc.
func FormatWave3SecurityIntelTextDoc(mode, rawBody string, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave3SecurityIntelTextMode(mode) || len(rawBody) == 0 {
		return nil, false
	}
	switch mode {
	case "cisa_kev_csv":
		// Migrated to the cisa-kev adapter's dslV2 spec (PRIMITIVES-RFC P11 line readers). The mode name
		// stays so packs and manifests that still say `uses: legacy/<mode>` validate.
		// cisa-kev has two dslV2 routes (JSON feed and CSV), so pick the CSV one by path.
		return formatAdapterDSLV2CompanionText("cisa-kev", "/sites/default/files/csv/known_exploited_vulnerabilities.csv", rawBody, origURL)
	case "security_txt_text":
		return formatAdapterDSLV2CompanionText("security-txt", "", rawBody, origURL)
	case "exploit_db_csv":
		return formatAdapterDSLV2CompanionText("exploit-db", "", rawBody, origURL)
	case "cisa_advisories_rss":
		// Migrated to the adapters' RSS dslV2 routes (PRIMITIVES-RFC P14 findAll for the CVE list).
		return formatAdapterDSLV2XMLRoute("cisa-advisories-ics", []byte(rawBody), origURL)
	case "exploit_db_rss":
		return formatAdapterDSLV2XMLRoute("exploit-db", []byte(rawBody), origURL)
	}
	if len(rawBody) > wave3SecMaxTextBytes {
		rawBody = truncateUTF8SafeFullDocGo(rawBody, wave3SecMaxTextBytes)
	}
	rawBody = strings.TrimPrefix(rawBody, "\xEF\xBB\xBF")

	var doc *DeclarativeFormattedDoc
	var handled bool
	switch mode {
	case "mitre_attack_stix_bundle":
		doc, handled = wave3SecFormatMitreAttackSTIXBundle(rawBody, origURL)
	}
	if !handled || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return waveCommonFinalizeDoc(doc, wave3SecFinalizeOpts), true
}

// FormatWave3SecurityIntelTextMode formats a Category M text payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave3SecurityIntelTextMode(mode, rawBody string, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave3SecurityIntelTextDoc(mode, rawBody, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

func wave3SecIntPtr(n int) *int    { return &n }
func wave3SecBoolPtr(b bool) *bool { return &b }

func wave3SecStringVal(v any) string {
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

func wave3SecPlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(wave3SecStringVal(v), maxLen)
}

func wave3SecAddLink(links *[]string, seen map[string]bool, raw, base string) {
	u := SanitizeSchemaHTTPSURL(raw, base)
	if u != "" && !seen[u] {
		seen[u] = true
		*links = append(*links, u)
	}
}

func wave3SecFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func wave3SecNormalizeDate(raw string) string {
	s := SanitizeSchemaPlainField(raw, 48)
	if s == "" {
		return ""
	}
	if len(s) >= 10 && s[4] == '-' && s[7] == '-' {
		return s[:10]
	}
	if iso := waveCommonFindISODateInText(s, true); len(iso) >= 10 {
		return iso[:10]
	}
	return s
}

func wave3SecSkipJSONValue(dec *json.Decoder) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	delim, ok := tok.(json.Delim)
	if !ok {
		return nil
	}
	depth := 1
	for depth > 0 {
		t, errT := dec.Token()
		if errT != nil {
			return errT
		}
		if d, isDelim := t.(json.Delim); isDelim {
			switch d {
			case '{', '[':
				depth++
			case '}', ']':
				depth--
			}
		}
	}
	_ = delim
	return nil
}

func wave3SecStreamTruncatedMitreCollection(rawObjPrefix string) (colName, colVersion, colModified, colDesc string, records []map[string]any, rows [][]string, ok bool) {
	dec := json.NewDecoder(strings.NewReader(rawObjPrefix))
	dec.UseNumber()
	tok, err := dec.Token()
	if err != nil {
		return "", "", "", "", nil, nil, false
	}
	if delim, isDelim := tok.(json.Delim); !isDelim || delim != '{' {
		return "", "", "", "", nil, nil, false
	}
	stixType := ""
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
		case "type":
			var s string
			if dec.Decode(&s) != nil {
				goto done
			}
			stixType = strings.TrimSpace(s)
		case "name":
			var s string
			if dec.Decode(&s) != nil {
				goto done
			}
			colName = wave3SecFirstNonEmpty(colName, wave3SecPlain(s, 160))
		case "x_mitre_version":
			var v any
			if dec.Decode(&v) != nil {
				goto done
			}
			colVersion = wave3SecFirstNonEmpty(colVersion, wave3SecPlain(v, 32))
		case "modified":
			var s string
			if dec.Decode(&s) != nil {
				goto done
			}
			colModified = wave3SecFirstNonEmpty(colModified, wave3SecNormalizeDate(s))
		case "description":
			var s string
			if dec.Decode(&s) != nil {
				goto done
			}
			colDesc = wave3SecFirstNonEmpty(colDesc, wave3SecPlain(s, 500))
		case "x_mitre_contents":
			arrTok, arrErr := dec.Token()
			if arrErr != nil {
				goto done
			}
			if ad, isAD := arrTok.(json.Delim); !isAD || ad != '[' {
				goto done
			}
			for dec.More() && len(records) < wave3SecMaxRecords {
				var entry map[string]any
				if errE := dec.Decode(&entry); errE != nil {
					break
				}
				objRef := wave3SecPlain(entry["object_ref"], 96)
				objMod := wave3SecNormalizeDate(wave3SecStringVal(entry["object_modified"]))
				if objRef == "" {
					continue
				}
				refType := objRef
				if dash := strings.Index(objRef, "--"); dash > 0 {
					refType = objRef[:dash]
				}
				rec := map[string]any{
					"id":       objRef,
					"type":     "x-mitre-content-ref",
					"refType":  refType,
					"modified": objMod,
				}
				records = append(records, rec)
				rows = append(rows, []string{
					wave3SecFirstNonEmpty(refType, "-"),
					"x-mitre-content-ref",
					objRef,
					wave3SecFirstNonEmpty(objMod, "-"),
				})
			}
			goto done
		default:
			if wave3SecSkipJSONValue(dec) != nil {
				goto done
			}
		}
	}
done:
	if stixType != "x-mitre-collection" && len(records) == 0 {
		return "", "", "", "", nil, nil, false
	}
	return colName, colVersion, colModified, colDesc, records, rows, len(records) > 0 || colName != ""
}

func wave3SecFormatMitreAttackSTIXBundle(rawBody, origURL string) (*DeclarativeFormattedDoc, bool) {
	trimmed := strings.TrimSpace(rawBody)
	if len(trimmed) < 20 || trimmed[0] != '{' {
		return nil, false
	}
	if !strings.Contains(trimmed, `"objects"`) {
		return nil, false
	}
	hasSTIXSignal := strings.Contains(trimmed, `"bundle"`) ||
		strings.Contains(trimmed, `"attack-pattern"`) ||
		strings.Contains(trimmed, `"x-mitre-"`) ||
		strings.Contains(trimmed, `"intrusion-set"`) ||
		strings.Contains(trimmed, `"malware"`) ||
		strings.Contains(trimmed, `"tool"`) ||
		strings.Contains(trimmed, `"course-of-action"`)
	if !hasSTIXSignal {
		return nil, false
	}

	objKeyIdx := strings.Index(trimmed, `"objects"`)
	if objKeyIdx < 0 {
		return nil, false
	}
	arrStart := -1
	for i := objKeyIdx + len(`"objects"`); i < len(trimmed); i++ {
		b := trimmed[i]
		if b == '[' {
			arrStart = i
			break
		}
		if b != ':' && b != ' ' && b != '\t' && b != '\r' && b != '\n' {
			return nil, false
		}
	}
	if arrStart < 0 {
		return nil, false
	}

	colName := ""
	colVersion := ""
	colModified := ""
	colDesc := ""
	var records []map[string]any
	var rows [][]string
	var links []string
	seenLinks := make(map[string]bool)
	completeObjects := 0
	sawTruncated := false
	reachedArrayEnd := false

	i := arrStart + 1
	n := len(trimmed)
	firstObjStart := -1
	for i < n {
		// Skip whitespace and commas between STIX objects
		for i < n && (trimmed[i] == ' ' || trimmed[i] == '\t' || trimmed[i] == '\r' || trimmed[i] == '\n' || trimmed[i] == ',') {
			i++
		}
		if i >= n {
			sawTruncated = true
			break
		}
		if trimmed[i] == ']' {
			reachedArrayEnd = true
			break
		}
		if trimmed[i] != '{' {
			sawTruncated = true
			break
		}
		if len(records) >= wave3SecMaxRecords {
			sawTruncated = true
			break
		}

		objStart := i
		if firstObjStart < 0 {
			firstObjStart = objStart
		}
		depth := 0
		inStr := false
		escaped := false
		objEnd := -1
		for i < n {
			c := trimmed[i]
			if inStr {
				if escaped {
					escaped = false
				} else if c == '\\' {
					escaped = true
				} else if c == '"' {
					inStr = false
				}
			} else {
				switch c {
				case '"':
					inStr = true
				case '{':
					depth++
				case '}':
					depth--
					if depth == 0 {
						objEnd = i + 1
					}
				}
			}
			i++
			if objEnd > 0 {
				break
			}
		}
		if objEnd < 0 {
			sawTruncated = true
			break
		}

		var stixObj map[string]any
		if err := json.Unmarshal([]byte(trimmed[objStart:objEnd]), &stixObj); err != nil || stixObj == nil {
			continue
		}
		completeObjects++
		stixType := wave3SecPlain(stixObj["type"], 64)
		if stixType == "x-mitre-collection" {
			colName = wave3SecFirstNonEmpty(colName, wave3SecPlain(stixObj["name"], 160))
			colVersion = wave3SecFirstNonEmpty(colVersion, wave3SecPlain(stixObj["x_mitre_version"], 32))
			colModified = wave3SecFirstNonEmpty(colModified, wave3SecNormalizeDate(wave3SecStringVal(stixObj["modified"])))
			colDesc = wave3SecFirstNonEmpty(colDesc, wave3SecPlain(stixObj["description"], 500))
			continue
		}
		switch stixType {
		case "attack-pattern", "intrusion-set", "malware", "tool", "course-of-action", "x-mitre-tactic", "campaign", "x-mitre-data-source":
		default:
			continue
		}

		attackID := ""
		if refs, okR := stixObj["external_references"].([]any); okR {
			for _, rr := range refs {
				rm, okRM := rr.(map[string]any)
				if !okRM {
					continue
				}
				src := wave3SecPlain(rm["source_name"], 48)
				extID := wave3SecPlain(rm["external_id"], 48)
				extURL := SanitizeSchemaHTTPSURL(wave3SecStringVal(rm["url"]), origURL)
				if extURL != "" && len(links) < 20 {
					wave3SecAddLink(&links, seenLinks, extURL, origURL)
				}
				if attackID == "" && extID != "" && (strings.Contains(strings.ToLower(src), "mitre") || src == "") {
					attackID = extID
				}
			}
		}

		name := wave3SecPlain(stixObj["name"], 160)
		stixID := wave3SecPlain(stixObj["id"], 80)
		desc := wave3SecPlain(stixObj["description"], 260)
		var platforms []string
		if pArr, okP := stixObj["x_mitre_platforms"].([]any); okP {
			for _, p := range pArr {
				if ps := wave3SecPlain(p, 48); ps != "" {
					platforms = append(platforms, ps)
				}
			}
		}
		rec := map[string]any{
			"id":      stixID,
			"type":    stixType,
			"name":    name,
			"mitreId": attackID,
		}
		if len(platforms) > 0 {
			rec["platforms"] = platforms
		}
		if desc != "" {
			rec["description"] = desc
		}
		records = append(records, rec)
		rows = append(rows, []string{
			wave3SecFirstNonEmpty(attackID, "-"),
			stixType,
			wave3SecFirstNonEmpty(name, stixID),
			wave3SecFirstNonEmpty(strings.Join(platforms, ", "), "-"),
		})
	}

	if completeObjects == 0 && firstObjStart >= 0 && firstObjStart < len(trimmed) {
		if sName, sVer, sMod, sDesc, sRecs, sRows, sOK := wave3SecStreamTruncatedMitreCollection(trimmed[firstObjStart:]); sOK {
			colName = wave3SecFirstNonEmpty(colName, sName)
			colVersion = wave3SecFirstNonEmpty(colVersion, sVer)
			colModified = wave3SecFirstNonEmpty(colModified, sMod)
			colDesc = wave3SecFirstNonEmpty(colDesc, sDesc)
			records = append(records, sRecs...)
			rows = append(rows, sRows...)
			completeObjects = 1
			sawTruncated = true
		}
	}

	if completeObjects == 0 {
		return nil, false
	}
	if len(records) == 0 && colName != "" {
		records = append(records, map[string]any{
			"type":    "x-mitre-collection",
			"name":    colName,
			"version": colVersion,
		})
	}
	if len(records) == 0 {
		return nil, false
	}

	title := wave3SecFirstNonEmpty(colName, "MITRE ATT&CK STIX 2.1 Bundle")
	if colVersion != "" {
		title = fmt.Sprintf("%s (v%s)", title, colVersion)
	}
	var md strings.Builder
	md.WriteString("# " + escapeDeclMarkdownBrackets(title) + "\n\n")
	if colDesc != "" {
		md.WriteString("> " + colDesc + "\n\n")
	}
	if colVersion != "" {
		md.WriteString("- **ATT&CK Version**: `" + colVersion + "`\n")
	}
	if colModified != "" {
		md.WriteString("- **Modified**: " + colModified + "\n")
	}
	md.WriteString(fmt.Sprintf("- **Returned Objects**: %d", len(records)))
	if sawTruncated || !reachedArrayEnd {
		md.WriteString(" (bounded STIX prefix scan)")
	}
	md.WriteString("\n\n")
	if len(rows) > 0 {
		md.WriteString(formatDeclarativeGFMTable([]string{"ATT&CK ID", "Type", "Name", "Platforms"}, rows))
	}

	trunc := sawTruncated || !reachedArrayEnd
	return &DeclarativeFormattedDoc{
		Title:         title,
		Description:   colDesc,
		PublishedTime: colModified,
		Markdown:      md.String(),
		Links:         links,
		Records:       records,
		Total:         wave3SecIntPtr(len(records)),
		Returned:      wave3SecIntPtr(len(records)),
		Truncated:     wave3SecBoolPtr(trunc),
	}, true
}

package extract

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
)

const (
	secMaxHTMLBytes  = 2 * 1024 * 1024
	secBGPHEMaxBytes = 1 * 1024 * 1024
	secMaxJSONBytes  = maxSiteJSONBytes
	secMaxTextBytes  = 4 * 1024 * 1024
	secMaxRecords    = 25
)

var secFinalizeOpts = finalizeDocOpts{MaxRecords: secMaxRecords}

// securityIntelDSLV2HTMLModes maps every Category M Cybersecurity & Threat Intelligence HTML mode migrated
// to its adapter's `mode: dsl_v2` htmlRoute (DSL v2 batch 44).
var securityIntelDSLV2HTMLModes = map[string]string{
	"cisa_kev_html":          "cisa-kev",
	"mitre_attack_html":      "mitre-attack",
	"mitre_cwe_capec_html":   "mitre-cwe-capec",
	"cve_org_html":           "cve-org",
	"cisa_advisories_html":   "cisa-advisories-ics",
	"exploit_db_html":        "exploit-db",
	"cert_transparency_html": "certificate-transparency",
	"bgp_he_html":            "bgp-asn",
}

// registerBuiltinHTMLModesSecurityIntel registers this file's HTML modes; called once by ensureBuiltinHTMLModesRegistered.
func registerBuiltinHTMLModesSecurityIntel() {
	registerSecurityIntelHTMLModes()
}

func registerSecurityIntelHTMLModes() {
	registerDSLV2DispatchHTMLModes(securityIntelDSLV2HTMLModes)
}

func isSecurityIntelJSONMode(mode string) bool {
	return IsSecurityIntelJSONMode(mode)
}

// IsSecurityIntelJSONMode reports whether mode is one of the Category M JSON formatters (#315-#326).
func IsSecurityIntelJSONMode(mode string) bool {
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

func isSecurityIntelTextMode(mode string) bool {
	return IsSecurityIntelTextMode(mode)
}

// IsSecurityIntelTextMode reports whether mode is one of the Category M text/CSV/STIX/RSS formatters.
func IsSecurityIntelTextMode(mode string) bool {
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

func formatSecurityIntelJSON(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	return FormatSecurityIntelJSONDoc(mode, raw, params, origURL)
}

// FormatSecurityIntelJSONDoc formats a Category M JSON payload into DeclarativeFormattedDoc.
func FormatSecurityIntelJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsSecurityIntelJSONMode(mode) || len(raw) == 0 || len(raw) > secMaxJSONBytes {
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

func formatSecurityIntelText(mode, rawBody string, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	return FormatSecurityIntelTextDoc(mode, rawBody, params, origURL)
}

// FormatSecurityIntelTextDoc formats a Category M text/CSV/STIX/RSS payload into DeclarativeFormattedDoc.
func FormatSecurityIntelTextDoc(mode, rawBody string, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsSecurityIntelTextMode(mode) || len(rawBody) == 0 {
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
	if len(rawBody) > secMaxTextBytes {
		rawBody = truncateUTF8SafeFullDocGo(rawBody, secMaxTextBytes)
	}
	rawBody = strings.TrimPrefix(rawBody, "\xEF\xBB\xBF")

	var doc *DeclarativeFormattedDoc
	var handled bool
	switch mode {
	case "mitre_attack_stix_bundle":
		doc, handled = secFormatMitreAttackSTIXBundle(rawBody, origURL)
	}
	if !handled || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return commonFinalizeDoc(doc, secFinalizeOpts), true
}

func secIntPtr(n int) *int    { return &n }
func secBoolPtr(b bool) *bool { return &b }

func secStringVal(v any) string {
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

func secPlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(secStringVal(v), maxLen)
}

func secAddLink(links *[]string, seen map[string]bool, raw, base string) {
	u := SanitizeSchemaHTTPSURL(raw, base)
	if u != "" && !seen[u] {
		seen[u] = true
		*links = append(*links, u)
	}
}

func secFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func secNormalizeDate(raw string) string {
	s := SanitizeSchemaPlainField(raw, 48)
	if s == "" {
		return ""
	}
	if len(s) >= 10 && s[4] == '-' && s[7] == '-' {
		return s[:10]
	}
	if iso := commonFindISODateInText(s, true); len(iso) >= 10 {
		return iso[:10]
	}
	return s
}

func secSkipJSONValue(dec *json.Decoder) error {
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

func secStreamTruncatedMitreCollection(rawObjPrefix string) (colName, colVersion, colModified, colDesc string, records []map[string]any, rows [][]string, ok bool) {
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
			colName = secFirstNonEmpty(colName, secPlain(s, 160))
		case "x_mitre_version":
			var v any
			if dec.Decode(&v) != nil {
				goto done
			}
			colVersion = secFirstNonEmpty(colVersion, secPlain(v, 32))
		case "modified":
			var s string
			if dec.Decode(&s) != nil {
				goto done
			}
			colModified = secFirstNonEmpty(colModified, secNormalizeDate(s))
		case "description":
			var s string
			if dec.Decode(&s) != nil {
				goto done
			}
			colDesc = secFirstNonEmpty(colDesc, secPlain(s, 500))
		case "x_mitre_contents":
			arrTok, arrErr := dec.Token()
			if arrErr != nil {
				goto done
			}
			if ad, isAD := arrTok.(json.Delim); !isAD || ad != '[' {
				goto done
			}
			for dec.More() && len(records) < secMaxRecords {
				var entry map[string]any
				if errE := dec.Decode(&entry); errE != nil {
					break
				}
				objRef := secPlain(entry["object_ref"], 96)
				objMod := secNormalizeDate(secStringVal(entry["object_modified"]))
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
					secFirstNonEmpty(refType, "-"),
					"x-mitre-content-ref",
					objRef,
					secFirstNonEmpty(objMod, "-"),
				})
			}
			goto done
		default:
			if secSkipJSONValue(dec) != nil {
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

func secFormatMitreAttackSTIXBundle(rawBody, origURL string) (*DeclarativeFormattedDoc, bool) {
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
		if len(records) >= secMaxRecords {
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
		stixType := secPlain(stixObj["type"], 64)
		if stixType == "x-mitre-collection" {
			colName = secFirstNonEmpty(colName, secPlain(stixObj["name"], 160))
			colVersion = secFirstNonEmpty(colVersion, secPlain(stixObj["x_mitre_version"], 32))
			colModified = secFirstNonEmpty(colModified, secNormalizeDate(secStringVal(stixObj["modified"])))
			colDesc = secFirstNonEmpty(colDesc, secPlain(stixObj["description"], 500))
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
				src := secPlain(rm["source_name"], 48)
				extID := secPlain(rm["external_id"], 48)
				extURL := SanitizeSchemaHTTPSURL(secStringVal(rm["url"]), origURL)
				if extURL != "" && len(links) < 20 {
					secAddLink(&links, seenLinks, extURL, origURL)
				}
				if attackID == "" && extID != "" && (strings.Contains(strings.ToLower(src), "mitre") || src == "") {
					attackID = extID
				}
			}
		}

		name := secPlain(stixObj["name"], 160)
		stixID := secPlain(stixObj["id"], 80)
		desc := secPlain(stixObj["description"], 260)
		var platforms []string
		if pArr, okP := stixObj["x_mitre_platforms"].([]any); okP {
			for _, p := range pArr {
				if ps := secPlain(p, 48); ps != "" {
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
			secFirstNonEmpty(attackID, "-"),
			stixType,
			secFirstNonEmpty(name, stixID),
			secFirstNonEmpty(strings.Join(platforms, ", "), "-"),
		})
	}

	if completeObjects == 0 && firstObjStart >= 0 && firstObjStart < len(trimmed) {
		if sName, sVer, sMod, sDesc, sRecs, sRows, sOK := secStreamTruncatedMitreCollection(trimmed[firstObjStart:]); sOK {
			colName = secFirstNonEmpty(colName, sName)
			colVersion = secFirstNonEmpty(colVersion, sVer)
			colModified = secFirstNonEmpty(colModified, sMod)
			colDesc = secFirstNonEmpty(colDesc, sDesc)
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

	title := secFirstNonEmpty(colName, "MITRE ATT&CK STIX 2.1 Bundle")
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
		Total:         secIntPtr(len(records)),
		Returned:      secIntPtr(len(records)),
		Truncated:     secBoolPtr(trunc),
	}, true
}

package extract

import (
	"encoding/json"
	"encoding/xml"
	"fmt"
	stdhtml "html"
	"io"
	"math"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	wave2cHTMaxRecords   = 25
	wave2cHTMaxJSONBytes = 4 * 1024 * 1024
	wave2cHTMaxHTMLBytes = 512 * 1024
	wave2cHTMaxXMLTokens = 45_000
)

var (
	wave2cHTRxNotFoundTitle = newLazyRegexp(`(?i)(?:^|\b)(?:404|page\s+not\s+found|not\s+found|feed\s+not\s+found|error\s*404|we\s+couldn'?t\s+find\s+that\s+page|access\s+denied|request\s+rejected|missing\s+key|invalid\s+(?:api\s+)?key|attention\s+required|just\s+a\s+moment|no\s+aircraft\s+found|record\s+inactive)(?:\b|$)`)
	wave2cHTRxMaintTitle    = newLazyRegexp(`(?i)(?:scheduled\s+maintenance|temporarily\s+unavailable|service\s+unavailable|site\s+maintenance|under\s+maintenance|503\s+service)`)
	wave2cHTRxErrorTitle    = newLazyRegexp(`(?i)^(?:(?:(?:403|404|500|502|503)\s+)?(?:internal\s+)?server\s+error|application\s+error|system\s+error|unexpected\s+error|error\s+page|(?:403|404|500|502|503|http\s+\d{3})\s+error|error\s+(?:403|404|500|502|503)|error|pqdc)(?:\s*[|\-\x{2013}\x{2014}:]\s*.*)?$|^.*(?:\s*[|\-\x{2013}\x{2014}:]\s*error)$`)
	wave2cHTRxGenericTitle  = newLazyRegexp(`(?i)^\s*(?:home|welcome|search|index|untitled|loading|npi\s+registry|faa\s+registry|transtats|medlineplus|dailymed|findtreatment\.gov)\s*$`)
	wave2cHTRxISODatePrefix = newLazyRegexp(`^\d{4}-(?:0[1-9]|1[0-2])-(?:0[1-9]|[12]\d|3[01])(?:$|T\d{2}:\d{2}(?::\d{2})?(?:\.\d+)?(?:Z|[+-]\d{2}:?\d{2})?$| \d{2}:\d{2}(?::\d{2})?)`)
	wave2cHTRxSlashDate     = newLazyRegexp(`^(\d{1,2})/(\d{1,2})/(\d{4})$`)
	wave2cHTRxCompactDate   = newLazyRegexp(`^(\d{4})(\d{2})(\d{2})$`)
	wave2cHTRxNPI           = newLazyRegexp(`^\d{10}$`)
	wave2cHTRxVIN           = newLazyRegexp(`^[A-HJ-NPR-Z0-9]{17}$`)
	wave2cHTRxUSDOT         = newLazyRegexp(`^\d{1,12}$`)
	wave2cHTRxNNumber       = newLazyRegexp(`(?i)^N?[1-9][A-Z0-9]{0,5}$`)
	wave2cHTRxYearPrefix    = newLazyRegexp(`^(19\d{2}|20\d{2})\b`)
	wave2cHTRxDDCJsonAssign = newLazyRegexp(`window\.DDC\s*=`)
)

// IsWave2cHealthTransportJSONMode reports whether mode is handled by Group A Health & Transport JSON formatters.
func IsWave2cHealthTransportJSONMode(mode string) bool {
	switch mode {
	case "nppes_npi_json",
		"cms_data_json",
		"dailymed_list_json",
		"rxnorm_json",
		"medlineplus_connect_json",
		"cdc_healthdata_json",
		"samhsa_locator_json",
		"fmcsa_safer_json",
		"bts_transtats_json",
		"transitland_json",
		"fueleconomy_json":
		return true
	default:
		return false
	}
}

// IsWave2cHealthTransportTextMode reports whether mode is handled by Group A Health & Transport text/XML formatters.
func IsWave2cHealthTransportTextMode(mode string) bool {
	switch mode {
	case "dailymed_spl_xml",
		"medlineplus_xml",
		"fueleconomy_xml":
		return true
	default:
		return false
	}
}

// IsWave2cHealthTransportHTMLMode reports whether mode is handled by Group A Health & Transport HTML extractors.
func IsWave2cHealthTransportHTMLMode(mode string) bool {
	switch mode {
	case "nppes_npi_html",
		"cms_data_html",
		"dailymed_html",
		"medlineplus_html",
		"cdc_wonder_html",
		"hrsa_samhsa_html",
		"fmcsa_safer_html",
		"faa_registry_html",
		"bts_transtats_html",
		"transitland_html",
		"auto_dealer_html":
		return true
	default:
		return false
	}
}

// FormatWave2cHealthTransportJSONDoc formats a Group A Health & Transport JSON payload into a DeclarativeFormattedDoc.
func FormatWave2cHealthTransportJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave2cHealthTransportJSONMode(mode) || len(raw) == 0 || len(raw) > wave2cHTMaxJSONBytes {
		return nil, false
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || (trimmed[0] != '{' && trimmed[0] != '[') {
		return nil, false
	}
	parsed, ok := decodeJSONWithNumbers([]byte(trimmed))
	if !ok || parsed == nil {
		return nil, false
	}
	var doc *DeclarativeFormattedDoc
	var handled bool
	switch mode {
	case "nppes_npi_json":
		doc, handled = wave2cHTFormatNPPESJSON(parsed, origURL)
	case "cms_data_json":
		doc, handled = wave2cHTFormatCMSDataJSON(parsed, origURL)
	case "dailymed_list_json":
		doc, handled = wave2cHTFormatDailyMedListJSON(parsed, origURL)
	case "rxnorm_json":
		doc, handled = wave2cHTFormatRxNormJSON(parsed, origURL)
	case "medlineplus_connect_json":
		doc, handled = wave2cHTFormatMedlinePlusConnectJSON(parsed, origURL)
	case "cdc_healthdata_json":
		doc, handled = wave2cHTFormatSocrataHealthTransportJSON(parsed, "cdc-wonder-healthdata", "CDC / HealthData.gov", origURL)
	case "samhsa_locator_json":
		doc, handled = wave2cHTFormatSAMHSALocatorJSON(parsed, origURL)
	case "fmcsa_safer_json":
		doc, handled = wave2cHTFormatFMCSASaferJSON(parsed, origURL)
	case "bts_transtats_json":
		doc, handled = wave2cHTFormatSocrataHealthTransportJSON(parsed, "bts-transtats", "BTS Open Data", origURL)
	case "transitland_json":
		doc, handled = wave2cHTFormatTransitlandJSON(parsed, origURL)
	case "fueleconomy_json":
		doc, handled = wave2cHTFormatFuelEconomyJSON(parsed, origURL)
	}
	if !handled || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return wave2cHTFinalizeDoc(doc), true
}

// FormatWave2cHealthTransportJSONMode formats a Group A JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave2cHealthTransportJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave2cHealthTransportJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// FormatWave2cHealthTransportTextDoc formats a Group A Health & Transport XML/text twin payload into a DeclarativeFormattedDoc.
func FormatWave2cHealthTransportTextDoc(mode string, rawBody string, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave2cHealthTransportTextMode(mode) || len(rawBody) == 0 || len(rawBody) > wave2cHTMaxJSONBytes {
		return nil, false
	}
	cleanRaw := strings.TrimSpace(strings.TrimPrefix(stripInvisibleAndNUL(rawBody), "\ufeff"))
	if cleanRaw == "" || cleanRaw[0] != '<' {
		return nil, false
	}
	lower := asciiLowerExtractString(wave2cHTHead(cleanRaw, 2048))
	if strings.Contains(lower, "<!doctype html") || strings.Contains(lower, "<html") {
		return nil, false
	}
	var doc *DeclarativeFormattedDoc
	var handled bool
	switch mode {
	case "dailymed_spl_xml":
		doc, handled = wave2cHTFormatDailyMedSPLXML(cleanRaw, params, origURL)
	case "medlineplus_xml":
		doc, handled = wave2cHTFormatMedlinePlusXML(cleanRaw, origURL)
	case "fueleconomy_xml":
		doc, handled = wave2cHTFormatFuelEconomyXML(cleanRaw, origURL)
	}
	if !handled || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return wave2cHTFinalizeDoc(doc), true
}

// RunWave2cHealthTransportHTMLMode executes a Group A HTML fallback extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunWave2cHealthTransportHTMLMode(mode string, rawHTML string, baseURL string) (string, bool) {
	res := wave2cHealthTransportRunHTMLResult(mode, rawHTML, baseURL, wave2cHTDefaultExtractorIDForHTMLMode(mode))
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

func wave2cHTDefaultExtractorIDForHTMLMode(mode string) string {
	switch mode {
	case "nppes_npi_html":
		return "nppes-npi"
	case "cms_data_html":
		return "cms-data"
	case "dailymed_html":
		return "dailymed"
	case "medlineplus_html":
		return "medlineplus"
	case "cdc_wonder_html":
		return "cdc-wonder-healthdata"
	case "hrsa_samhsa_html":
		return "hrsa-samhsa-locator"
	case "fmcsa_safer_html":
		return "fmcsa-safer"
	case "faa_registry_html":
		return "faa-registry"
	case "bts_transtats_html":
		return "bts-transtats"
	case "transitland_html":
		return "transitland-gtfs"
	case "auto_dealer_html":
		return "auto-dealer-inventory"
	default:
		return ""
	}
}

func wave2cHealthTransportRunHTMLResult(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if !IsWave2cHealthTransportHTMLMode(mode) || rawHTML == "" || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if wave2cHTHasNegativeShell(rawHTML, baseURL) {
		return nil
	}
	if extractorID == "" {
		extractorID = wave2cHTDefaultExtractorIDForHTMLMode(mode)
	}
	switch mode {
	case "nppes_npi_html":
		return wave2cHTExtractSPAGuardedHTML(rawHTML, baseURL, extractorID, "nppes-npi")
	case "cms_data_html":
		return wave2cHTExtractSPAGuardedHTML(rawHTML, baseURL, extractorID, "cms-data")
	case "dailymed_html":
		return wave2cHTExtractDailyMedHTML(rawHTML, baseURL, extractorID)
	case "medlineplus_html":
		return wave2cHTExtractMedlinePlusHTML(rawHTML, baseURL, extractorID)
	case "cdc_wonder_html":
		return wave2cHTExtractCDCWonderHTML(rawHTML, baseURL, extractorID)
	case "hrsa_samhsa_html":
		return wave2cHTExtractGenericPortalHTML(rawHTML, baseURL, extractorID, "hrsa-samhsa-locator")
	case "fmcsa_safer_html":
		return wave2cHTExtractFMCSASaferHTML(rawHTML, baseURL, extractorID)
	case "faa_registry_html":
		return wave2cHTExtractFAARegistryHTML(rawHTML, baseURL, extractorID)
	case "bts_transtats_html":
		return wave2cHTExtractBTSTranstatsHTML(rawHTML, baseURL, extractorID)
	case "transitland_html":
		return wave2cHTExtractTransitlandHTML(rawHTML, baseURL, extractorID)
	case "auto_dealer_html":
		if indexFoldASCIIExtract(rawHTML, "application/ld+json") < 0 &&
			indexFoldASCIIExtract(rawHTML, "vehicle-card") < 0 &&
			indexFoldASCIIExtract(rawHTML, "srp-vehicle-item") < 0 &&
			indexFoldASCIIExtract(rawHTML, "inventory-listing") < 0 &&
			indexFoldASCIIExtract(rawHTML, "data-vin") < 0 {
			return nil
		}
		return wave2cHTExtractAutoDealerHTML(rawHTML, baseURL, extractorID)
	default:
		return nil
	}
}

// ── Shared Utilities & Rule 4/5 Validators ───────────────────────────────────────────────────────

func wave2cHTHead(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max]
}

func wave2cHTIntPtr(n int) *int {
	v := n
	return &v
}

func wave2cHTBoolPtr(b bool) *bool {
	v := b
	return &v
}

func wave2cHTPlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(jsonScalarToString(v), maxLen)
}

func wave2cHTFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func wave2cHTParseFloat(v any) (float64, bool) {
	if f, ok := jsonValueToFloat(v); ok {
		if !math.IsNaN(f) && !math.IsInf(f, 0) {
			return f, true
		}
		return 0, false
	}
	s := strings.TrimSpace(jsonScalarToString(v))
	if s == "" {
		return 0, false
	}
	s = strings.ReplaceAll(s, ",", "")
	s = strings.TrimPrefix(s, "$")
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	return f, true
}

func wave2cHTNormalizeDate(raw string) string {
	s := SanitizeSchemaPlainField(raw, 64)
	if s == "" {
		return ""
	}
	if wave2cHTRxISODatePrefix.MatchString(s) {
		if _, err := time.Parse("2006-01-02", s[:10]); err == nil {
			return s[:10]
		}
		return ""
	}
	if m := wave2cHTRxSlashDate.FindStringSubmatch(s); len(m) == 4 {
		mo, _ := strconv.Atoi(m[1])
		dy, _ := strconv.Atoi(m[2])
		yr, _ := strconv.Atoi(m[3])
		if yr >= 1700 && yr <= 2100 && mo >= 1 && mo <= 12 && dy >= 1 && dy <= 31 {
			cand := fmt.Sprintf("%04d-%02d-%02d", yr, mo, dy)
			if _, err := time.Parse("2006-01-02", cand); err == nil {
				return cand
			}
		}
		return ""
	}
	if m := wave2cHTRxCompactDate.FindStringSubmatch(s); len(m) == 4 {
		cand := m[1] + "-" + m[2] + "-" + m[3]
		if _, err := time.Parse("2006-01-02", cand); err == nil {
			return cand
		}
		return ""
	}
	for _, layout := range []string{"Jan 2, 2006", "Jan 02, 2006", "January 2, 2006", "2006-01-02T15:04:05Z", time.RFC3339} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.Format("2006-01-02")
		}
	}
	return ""
}

func wave2cHTValidateNPI(raw string) string {
	s := strings.TrimSpace(raw)
	if wave2cHTRxNPI.MatchString(s) {
		return s
	}
	return ""
}

func wave2cHTValidateVIN(raw string) string {
	s := strings.ToUpper(strings.TrimSpace(raw))
	if wave2cHTRxVIN.MatchString(s) {
		return s
	}
	return ""
}

func wave2cHTValidateYear(v any) (int, bool) {
	f, ok := wave2cHTParseFloat(v)
	if !ok {
		return 0, false
	}
	yr := int(math.Round(f))
	if yr < 1950 || yr > 2030 {
		return 0, false
	}
	return yr, true
}

func wave2cHTIsGenericJSONError(obj map[string]any) bool {
	if obj == nil {
		return true
	}
	if succ, ok := obj["success"].(bool); ok && !succ {
		return true
	}
	if errB, ok := obj["error"].(bool); ok && errB {
		return true
	}
	for _, k := range []string{"error", "errors", "Errors", "error_message", "errorMessage", "errorCode"} {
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
	if ec, ok := wave2cHTParseFloat(obj["error_code"]); ok && ec >= 400 {
		return true
	}
	if st, ok := obj["status"].(string); ok && strings.EqualFold(strings.TrimSpace(st), "error") {
		return true
	}
	if code, ok := obj["code"].(string); ok && (strings.EqualFold(code, "not_found") || strings.EqualFold(code, "unauthorized")) {
		return true
	}
	return false
}

func wave2cHTFinalizeDoc(doc *DeclarativeFormattedDoc) *DeclarativeFormattedDoc {
	if doc == nil {
		return nil
	}
	doc.Title = SanitizeScrapedMeta(doc.Title)
	doc.Description = SanitizeScrapedMeta(doc.Description)
	doc.Author = SanitizeScrapedMeta(doc.Author)
	doc.PublishedTime = SanitizeSchemaPlainField(doc.PublishedTime, 64)
	doc.Markdown = SanitizeScrapedMarkdown(doc.Markdown)
	if len(doc.Links) > 0 {
		var cleanLinks []string
		seen := make(map[string]bool, len(doc.Links))
		for _, lk := range doc.Links {
			if u := SanitizeSchemaHTTPSURL(lk, ""); u != "" && !seen[u] {
				seen[u] = true
				cleanLinks = append(cleanLinks, u)
			}
		}
		doc.Links = cleanLinks
	}
	return doc
}

func wave2cHTStripInlineTags(raw string, maxLen int) string {
	s := stripInvisibleAndNUL(raw)
	if strings.IndexByte(s, '<') >= 0 {
		s = stripDangerousHTMLSubtreesGo(s)
		s = stripTagsInlineLinear(s)
	}
	return SanitizeSchemaPlainField(stdhtml.UnescapeString(s), maxLen)
}

func wave2cHTExtractQueryParam(rawURL string, keys ...string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	q := u.Query()
	for _, k := range keys {
		if val := SanitizeSchemaPlainField(q.Get(k), 160); val != "" {
			return val
		}
	}
	return ""
}

// ── #95 NPPES NPI Registry JSON ──────────────────────────────────────────────────────────────────

func wave2cHTFormatNPPESJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2cHTIsGenericJSONError(obj) {
		return nil, false
	}
	resArr, okRes := obj["results"].([]any)
	if !okRes || len(resArr) == 0 {
		return nil, false
	}
	totalCount := len(resArr)
	if rc, okRC := wave2cHTParseFloat(obj["result_count"]); okRC && int(rc) > totalCount {
		totalCount = int(rc)
	}

	var recs []map[string]any
	var rows [][]string
	var links []string
	seenLinks := make(map[string]bool)

	for _, item := range resArr {
		if len(recs) >= wave2cHTMaxRecords {
			break
		}
		m, okM := item.(map[string]any)
		if !okM {
			continue
		}
		npi := wave2cHTValidateNPI(jsonScalarToString(m["number"]))
		if npi == "" {
			continue
		}
		enumType := wave2cHTPlain(m["enumeration_type"], 24)
		basic, _ := m["basic"].(map[string]any)
		name := ""
		status := ""
		enumDate := ""
		lastUpdated := ""
		credential := ""
		if basic != nil {
			orgName := wave2cHTPlain(basic["organization_name"], 200)
			if orgName != "" {
				name = orgName
			} else {
				first := wave2cHTPlain(basic["first_name"], 80)
				mid := wave2cHTPlain(basic["middle_name"], 80)
				last := wave2cHTPlain(basic["last_name"], 80)
				credential = wave2cHTPlain(basic["credential"], 40)
				parts := make([]string, 0, 3)
				if first != "" {
					parts = append(parts, first)
				}
				if mid != "" {
					parts = append(parts, mid)
				}
				if last != "" {
					parts = append(parts, last)
				}
				name = strings.Join(parts, " ")
				if name != "" && credential != "" {
					name += ", " + credential
				}
			}
			status = wave2cHTPlain(basic["status"], 16)
			enumDate = wave2cHTNormalizeDate(jsonScalarToString(basic["enumeration_date"]))
			lastUpdated = wave2cHTNormalizeDate(jsonScalarToString(basic["last_updated"]))
		}
		if name == "" {
			name = "NPI " + npi
		}

		// Primary taxonomy
		taxCode := ""
		taxDesc := ""
		taxLicense := ""
		if taxes, okT := m["taxonomies"].([]any); okT {
			for idx, tItem := range taxes {
				tm, okTM := tItem.(map[string]any)
				if !okTM {
					continue
				}
				isPrimary, _ := tm["primary"].(bool)
				if idx == 0 || isPrimary {
					taxCode = wave2cHTPlain(tm["code"], 32)
					taxDesc = wave2cHTPlain(tm["desc"], 160)
					taxLicense = wave2cHTPlain(tm["license"], 64)
					if isPrimary {
						break
					}
				}
			}
		}

		// Primary practice location address
		cityState := ""
		fullAddr := ""
		if addrs, okA := m["addresses"].([]any); okA {
			for idx, aItem := range addrs {
				am, okAM := aItem.(map[string]any)
				if !okAM {
					continue
				}
				purpose := strings.ToUpper(wave2cHTPlain(am["address_purpose"], 32))
				if idx == 0 || purpose == "LOCATION" {
					a1 := wave2cHTPlain(am["address_1"], 120)
					city := wave2cHTPlain(am["city"], 80)
					st := wave2cHTPlain(am["state"], 16)
					zip := wave2cHTPlain(am["postal_code"], 16)
					if city != "" && st != "" {
						cityState = city + ", " + st
					} else {
						cityState = wave2cHTFirstNonEmpty(city, st)
					}
					var addrParts []string
					if a1 != "" {
						addrParts = append(addrParts, a1)
					}
					if cityState != "" {
						addrParts = append(addrParts, cityState)
					}
					if zip != "" {
						addrParts = append(addrParts, zip)
					}
					fullAddr = strings.Join(addrParts, ", ")
					if purpose == "LOCATION" {
						break
					}
				}
			}
		}

		provURL := "https://npiregistry.cms.hhs.gov/provider-view/" + npi
		if !seenLinks[provURL] {
			seenLinks[provURL] = true
			links = append(links, provURL)
		}

		rec := map[string]any{
			"source": "nppes-npi",
			"npi":    npi,
			"name":   name,
			"url":    provURL,
		}
		if enumType != "" {
			rec["enumerationType"] = enumType
		}
		if status != "" {
			rec["status"] = status
		}
		if enumDate != "" {
			rec["enumerationDate"] = enumDate
		}
		if lastUpdated != "" {
			rec["lastUpdated"] = lastUpdated
		}
		if taxCode != "" {
			rec["taxonomyCode"] = taxCode
		}
		if taxDesc != "" {
			rec["specialty"] = taxDesc
		}
		if taxLicense != "" {
			rec["license"] = taxLicense
		}
		if fullAddr != "" {
			rec["address"] = fullAddr
		}
		recs = append(recs, rec)
		rows = append(rows, []string{npi, name, enumType, wave2cHTFirstNonEmpty(taxDesc, taxCode, "-"), wave2cHTFirstNonEmpty(cityState, "-")})
	}

	if len(recs) == 0 {
		return nil, false
	}

	title := fmt.Sprintf("NPPES NPI Registry (%d providers)", totalCount)
	pubTime := ""
	var blocks []string
	if len(recs) == 1 {
		r0 := recs[0]
		n0, _ := r0["name"].(string)
		npi0, _ := r0["npi"].(string)
		title = fmt.Sprintf("%s (NPI %s)", n0, npi0)
		pubTime, _ = r0["lastUpdated"].(string)
		var bullets []string
		bullets = append(bullets, "- **NPI**: `"+npi0+"`")
		if et, _ := r0["enumerationType"].(string); et != "" {
			bullets = append(bullets, "- **Entity Type**: "+et)
		}
		if st, _ := r0["status"].(string); st != "" {
			bullets = append(bullets, "- **Status**: "+st)
		}
		if sp, _ := r0["specialty"].(string); sp != "" {
			tc, _ := r0["taxonomyCode"].(string)
			if tc != "" {
				bullets = append(bullets, fmt.Sprintf("- **Primary Taxonomy**: %s (`%s`)", sp, tc))
			} else {
				bullets = append(bullets, "- **Primary Taxonomy**: "+sp)
			}
		}
		if lic, _ := r0["license"].(string); lic != "" {
			bullets = append(bullets, "- **License**: `"+lic+"`")
		}
		if addr, _ := r0["address"].(string); addr != "" {
			bullets = append(bullets, "- **Practice Address**: "+addr)
		}
		if ed, _ := r0["enumerationDate"].(string); ed != "" {
			bullets = append(bullets, "- **Enumeration Date**: "+ed)
		}
		if pubTime != "" {
			bullets = append(bullets, "- **Last Updated**: "+pubTime)
		}
		blocks = []string{
			"# " + escapeDeclMarkdownBrackets(title),
			strings.Join(bullets, "\n"),
		}
	} else {
		blocks = []string{
			"# " + escapeDeclMarkdownBrackets(title),
			fmt.Sprintf("- **Providers**: %d returned of %d", len(recs), totalCount),
			"## Providers\n\n" + formatDeclarativeGFMTable([]string{"NPI", "Name", "Type", "Specialty", "Location"}, rows),
		}
	}

	truncated := totalCount > len(recs)
	doc := &DeclarativeFormattedDoc{
		Title:         title,
		PublishedTime: pubTime,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       recs,
		Total:         wave2cHTIntPtr(totalCount),
		Returned:      wave2cHTIntPtr(len(recs)),
		Truncated:     wave2cHTBoolPtr(truncated),
	}
	if truncated {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return doc, true
}

// ── #96 CMS Data (Drupal/DKAN + data-api) JSON ───────────────────────────────────────────────────

func wave2cHTFormatCMSDataJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	switch tv := parsed.(type) {
	case map[string]any:
		if wave2cHTIsGenericJSONError(tv) {
			return nil, false
		}
		// 1. DKAN datastore query: {"results": [...], "count": N, "schema": {...}}
		if resArr, okRes := tv["results"].([]any); okRes {
			if len(resArr) == 0 {
				return nil, false
			}
			totalCount := len(resArr)
			if c, okC := wave2cHTParseFloat(tv["count"]); okC && int(c) > totalCount {
				totalCount = int(c)
			}
			return wave2cHTFormatFlatRowArray("cms-data", "CMS Provider Data Query", resArr, totalCount, origURL)
		}
		// 2. DKAN metastore item: {"identifier": "...", "title": "...", "description": "...", "distribution": [...]}
		dsTitle := wave2cHTPlain(tv["title"], 240)
		dsID := wave2cHTPlain(tv["identifier"], 80)
		if dsTitle == "" || dsID == "" {
			return nil, false
		}
		desc := wave2cHTStripInlineTags(jsonScalarToString(tv["description"]), 1500)
		modified := wave2cHTNormalizeDate(jsonScalarToString(tv["modified"]))
		publisher := ""
		if pubMap, okPub := tv["publisher"].(map[string]any); okPub {
			publisher = wave2cHTPlain(pubMap["name"], 120)
		}
		var bullets []string
		bullets = append(bullets, "- **Dataset ID**: `"+dsID+"`")
		if publisher != "" {
			bullets = append(bullets, "- **Publisher**: "+publisher)
		}
		if modified != "" {
			bullets = append(bullets, "- **Modified**: "+modified)
		}
		if acc := wave2cHTPlain(tv["accessLevel"], 40); acc != "" {
			bullets = append(bullets, "- **Access Level**: "+acc)
		}
		var links []string
		var distRows [][]string
		if distArr, okD := tv["distribution"].([]any); okD {
			for i, dItem := range distArr {
				if i >= 10 {
					break
				}
				dm, okDM := dItem.(map[string]any)
				if !okDM {
					continue
				}
				dFmt := wave2cHTFirstNonEmpty(wave2cHTPlain(dm["format"], 32), wave2cHTPlain(dm["mediaType"], 48))
				dURL := SanitizeSchemaHTTPSURL(dm["downloadURL"], origURL)
				if dURL != "" {
					links = append(links, dURL)
				}
				if dFmt != "" || dURL != "" {
					distRows = append(distRows, []string{wave2cHTFirstNonEmpty(dFmt, "file"), wave2cHTFirstNonEmpty(dURL, "-")})
				}
			}
		}
		rec := map[string]any{
			"source":     "cms-data",
			"identifier": dsID,
			"title":      dsTitle,
			"url":        "https://data.cms.gov/provider-data/dataset/" + url.PathEscape(dsID),
		}
		if publisher != "" {
			rec["publisher"] = publisher
		}
		if modified != "" {
			rec["modified"] = modified
		}
		blocks := []string{
			"# " + escapeDeclMarkdownBrackets(dsTitle),
			strings.Join(bullets, "\n"),
		}
		if desc != "" {
			blocks = append(blocks, "## Description\n\n"+escapeDeclMarkdownBrackets(desc))
		}
		if len(distRows) > 0 {
			blocks = append(blocks, "## Distributions\n\n"+formatDeclarativeGFMTable([]string{"Format", "Download URL"}, distRows))
		}
		return &DeclarativeFormattedDoc{
			Title:         dsTitle,
			Description:   sliceRunesMax(desc, 260),
			Author:        publisher,
			PublishedTime: modified,
			Markdown:      strings.Join(blocks, "\n\n"),
			Links:         links,
			Records:       []map[string]any{rec},
			Total:         wave2cHTIntPtr(1),
			Returned:      wave2cHTIntPtr(1),
			Truncated:     wave2cHTBoolPtr(false),
		}, true
	case []any:
		if len(tv) == 0 {
			return nil, false
		}
		return wave2cHTFormatFlatRowArray("cms-data", "CMS Data API Rows", tv, len(tv), origURL)
	default:
		return nil, false
	}
}

func wave2cHTFormatFlatRowArray(source, title string, arr []any, totalCount int, origURL string) (*DeclarativeFormattedDoc, bool) {
	if len(arr) == 0 {
		return nil, false
	}
	var colKeys []string
	seenKey := make(map[string]bool)
	for i := 0; i < len(arr) && i < 5; i++ {
		m, okM := arr[i].(map[string]any)
		if !okM {
			continue
		}
		keys := make([]string, 0, len(m))
		for k := range m {
			if !strings.HasPrefix(k, ":@") {
				keys = append(keys, k)
			}
		}
		sort.Strings(keys)
		for _, k := range keys {
			if !seenKey[k] && len(colKeys) < 6 {
				seenKey[k] = true
				colKeys = append(colKeys, k)
			}
		}
	}
	if len(colKeys) == 0 {
		return nil, false
	}
	var recs []map[string]any
	var tableRows [][]string
	for _, item := range arr {
		if len(recs) >= wave2cHTMaxRecords {
			break
		}
		m, okM := item.(map[string]any)
		if !okM || len(m) == 0 {
			continue
		}
		rec := map[string]any{"source": source}
		row := make([]string, len(colKeys))
		allKeys := make([]string, 0, len(m))
		for k := range m {
			if !strings.HasPrefix(k, ":@") {
				allKeys = append(allKeys, k)
			}
		}
		sort.Strings(allKeys)
		addedFields := 0
		for _, k := range allKeys {
			if addedFields >= 12 {
				break
			}
			if val := wave2cHTPlain(m[k], 160); val != "" {
				rec[k] = val
				addedFields++
			}
		}
		for ci, ck := range colKeys {
			cell := wave2cHTPlain(m[ck], 100)
			if cell == "" {
				cell = "-"
			}
			row[ci] = cell
		}
		recs = append(recs, rec)
		tableRows = append(tableRows, row)
	}
	if len(recs) == 0 {
		return nil, false
	}
	if totalCount < len(recs) {
		totalCount = len(recs)
	}
	truncated := totalCount > len(recs)
	blocks := []string{
		"# " + escapeDeclMarkdownBrackets(title),
		fmt.Sprintf("- **Rows**: %d returned of %d", len(recs), totalCount),
		"## Records\n\n" + formatDeclarativeGFMTable(colKeys, tableRows),
	}
	doc := &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  strings.Join(blocks, "\n\n"),
		Records:   recs,
		Total:     wave2cHTIntPtr(totalCount),
		Returned:  wave2cHTIntPtr(len(recs)),
		Truncated: wave2cHTBoolPtr(truncated),
	}
	if truncated {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return doc, true
}

// ── #97 DailyMed JSON & SPL XML ──────────────────────────────────────────────────────────────────

func wave2cHTFormatDailyMedListJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2cHTIsGenericJSONError(obj) {
		return nil, false
	}
	dataArr, okData := obj["data"].([]any)
	if !okData || len(dataArr) == 0 {
		return nil, false
	}
	totalCount := len(dataArr)
	if meta, okM := obj["metadata"].(map[string]any); okM {
		if te, okTE := wave2cHTParseFloat(meta["total_elements"]); okTE && int(te) > totalCount {
			totalCount = int(te)
		}
	}

	var recs []map[string]any
	var rows [][]string
	var links []string
	seenLinks := make(map[string]bool)

	for _, item := range dataArr {
		if len(recs) >= wave2cHTMaxRecords {
			break
		}
		m, okM := item.(map[string]any)
		if !okM {
			continue
		}
		setid := wave2cHTPlain(m["setid"], 64)
		title := wave2cHTPlain(m["title"], 240)
		drugName := wave2cHTPlain(m["drug_name"], 200)
		nameType := wave2cHTPlain(m["name_type"], 40)
		pubDate := wave2cHTNormalizeDate(jsonScalarToString(m["published_date"]))
		splVer := wave2cHTPlain(m["spl_version"], 24)
		display := wave2cHTFirstNonEmpty(title, drugName)
		if display == "" && setid == "" {
			continue
		}
		rec := map[string]any{
			"source": "dailymed",
		}
		if setid != "" {
			rec["setid"] = setid
			xmlURL := "https://dailymed.nlm.nih.gov/dailymed/services/v2/spls/" + url.PathEscape(setid) + ".xml"
			rec["url"] = xmlURL
			if !seenLinks[xmlURL] {
				seenLinks[xmlURL] = true
				links = append(links, xmlURL)
			}
		}
		if display != "" {
			rec["title"] = display
		}
		if splVer != "" {
			rec["splVersion"] = splVer
		}
		if pubDate != "" {
			rec["publishedDate"] = pubDate
		}
		if nameType != "" {
			rec["nameType"] = nameType
		}
		recs = append(recs, rec)
		rows = append(rows, []string{
			wave2cHTFirstNonEmpty(setid, "-"),
			wave2cHTFirstNonEmpty(display, "-"),
			wave2cHTFirstNonEmpty(pubDate, nameType, "-"),
			wave2cHTFirstNonEmpty(splVer, "-"),
		})
	}
	if len(recs) == 0 {
		return nil, false
	}
	title := fmt.Sprintf("DailyMed Catalog (%d entries)", totalCount)
	truncated := totalCount > len(recs)
	blocks := []string{
		"# " + escapeDeclMarkdownBrackets(title),
		fmt.Sprintf("- **Returned**: %d of %d", len(recs), totalCount),
		"## Results\n\n" + formatDeclarativeGFMTable([]string{"SetID / Key", "Title / Drug Name", "Published / Type", "SPL Ver"}, rows),
	}
	doc := &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  strings.Join(blocks, "\n\n"),
		Links:     links,
		Records:   recs,
		Total:     wave2cHTIntPtr(totalCount),
		Returned:  wave2cHTIntPtr(len(recs)),
		Truncated: wave2cHTBoolPtr(truncated),
	}
	if truncated {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return doc, true
}

func wave2cHTFormatDailyMedSPLXML(rawXML string, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	dec := xml.NewDecoder(strings.NewReader(rawXML))
	dec.Strict = false

	var (
		inDoc         bool
		depth         int
		inTopTitle    bool
		inAuthor      bool
		inAuthorName  bool
		inSection     bool
		sectionDepth  int
		inSecTitle    bool
		inSecText     bool
		titleBuf      strings.Builder
		authorBuf     strings.Builder
		secTitleBuf   strings.Builder
		secTextBuf    strings.Builder
		setID         string
		effectiveDate string
		versionNum    string
		sections      []struct{ heading, body string }
		tokens        int
	)

	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			break
		}
		tokens++
		if tokens > wave2cHTMaxXMLTokens {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			name := strings.ToLower(t.Name.Local)
			depth++
			if !inDoc && name == "document" {
				inDoc = true
				continue
			}
			if !inDoc {
				continue
			}
			switch name {
			case "title":
				if !inSection && depth <= 3 {
					inTopTitle = true
					titleBuf.Reset()
				} else if inSection && depth == sectionDepth+1 {
					inSecTitle = true
					secTitleBuf.Reset()
				}
			case "setid":
				if !inSection && setID == "" {
					for _, a := range t.Attr {
						if strings.EqualFold(a.Name.Local, "root") {
							setID = SanitizeSchemaPlainField(a.Value, 64)
						}
					}
				}
			case "effectivetime":
				if !inSection && effectiveDate == "" && depth <= 3 {
					for _, a := range t.Attr {
						if strings.EqualFold(a.Name.Local, "value") {
							effectiveDate = wave2cHTNormalizeDate(a.Value)
						}
					}
				}
			case "versionnumber":
				if !inSection && versionNum == "" && depth <= 3 {
					for _, a := range t.Attr {
						if strings.EqualFold(a.Name.Local, "value") {
							versionNum = SanitizeSchemaPlainField(a.Value, 32)
						}
					}
				}
			case "author":
				if !inSection && depth <= 3 {
					inAuthor = true
				}
			case "name":
				if inAuthor && authorBuf.Len() == 0 {
					inAuthorName = true
				}
			case "section":
				if !inSection && len(sections) < 12 {
					inSection = true
					sectionDepth = depth
					secTitleBuf.Reset()
					secTextBuf.Reset()
				}
			case "text":
				if inSection && depth == sectionDepth+1 {
					inSecText = true
				}
			}
		case xml.EndElement:
			name := strings.ToLower(t.Name.Local)
			if inDoc {
				switch name {
				case "title":
					inTopTitle = false
					inSecTitle = false
				case "author":
					inAuthor = false
					inAuthorName = false
				case "name":
					inAuthorName = false
				case "text":
					if inSection && depth == sectionDepth+1 {
						inSecText = false
					}
				case "section":
					if inSection && depth == sectionDepth {
						sh := SanitizeSchemaPlainField(secTitleBuf.String(), 160)
						sb := SanitizeSchemaPlainField(secTextBuf.String(), 1200)
						if sh != "" || sb != "" {
							sections = append(sections, struct{ heading, body string }{
								heading: wave2cHTFirstNonEmpty(sh, "Label Section"),
								body:    sb,
							})
						}
						inSection = false
						inSecTitle = false
						inSecText = false
					}
				}
			}
			depth--
		case xml.CharData:
			txt := string(t)
			if inTopTitle && titleBuf.Len() < 512 {
				titleBuf.WriteString(txt)
			} else if inAuthorName && authorBuf.Len() < 200 {
				authorBuf.WriteString(txt)
			} else if inSecTitle && secTitleBuf.Len() < 240 {
				secTitleBuf.WriteString(txt)
			} else if inSecText && secTextBuf.Len() < 2400 {
				secTextBuf.WriteString(txt)
				secTextBuf.WriteByte(' ')
			}
		}
	}

	if !inDoc {
		return nil, false
	}
	title := SanitizeSchemaPlainField(titleBuf.String(), 240)
	if setID == "" {
		setID = SanitizeSchemaPlainField(wave2cHTFirstNonEmpty(params["setid"], wave2cHTExtractQueryParam(origURL, "setid")), 64)
	}
	if title == "" {
		if setID != "" {
			title = "DailyMed SPL " + setID
		} else {
			return nil, false
		}
	}
	author := SanitizeSchemaPlainField(authorBuf.String(), 160)
	var bullets []string
	if setID != "" {
		bullets = append(bullets, "- **Set ID**: `"+setID+"`")
	}
	if author != "" {
		bullets = append(bullets, "- **Labeler**: "+author)
	}
	if effectiveDate != "" {
		bullets = append(bullets, "- **Effective Date**: "+effectiveDate)
	}
	if versionNum != "" {
		bullets = append(bullets, "- **Version**: "+versionNum)
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	for _, sec := range sections {
		if sec.body == "" {
			continue
		}
		blocks = append(blocks, "## "+escapeDeclMarkdownBrackets(sec.heading)+"\n\n"+escapeDeclMarkdownBrackets(sec.body))
	}
	var links []string
	if setID != "" {
		links = append(links, "https://dailymed.nlm.nih.gov/dailymed/drugInfo.cfm?setid="+url.QueryEscape(setID))
	}
	rec := map[string]any{
		"source": "dailymed",
		"title":  title,
	}
	if setID != "" {
		rec["setid"] = setID
	}
	if author != "" {
		rec["labeler"] = author
	}
	if effectiveDate != "" {
		rec["effectiveDate"] = effectiveDate
	}
	if versionNum != "" {
		rec["version"] = versionNum
	}
	return &DeclarativeFormattedDoc{
		Title:         title,
		Author:        author,
		PublishedTime: effectiveDate,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       []map[string]any{rec},
		Total:         wave2cHTIntPtr(1),
		Returned:      wave2cHTIntPtr(1),
		Truncated:     wave2cHTBoolPtr(false),
	}, true
}

// ── #98 RxNorm / RxNav JSON ──────────────────────────────────────────────────────────────────────

func wave2cHTFormatRxNormJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2cHTIsGenericJSONError(obj) {
		return nil, false
	}

	// 1. /REST/rxcui/{id}/properties.json
	if prop, okProp := obj["properties"].(map[string]any); okProp && len(prop) > 0 {
		rxcui := wave2cHTPlain(prop["rxcui"], 32)
		name := wave2cHTPlain(prop["name"], 240)
		if rxcui == "" || name == "" {
			return nil, false
		}
		tty := wave2cHTPlain(prop["tty"], 32)
		syn := wave2cHTPlain(prop["synonym"], 200)
		lang := wave2cHTPlain(prop["language"], 16)
		sup := wave2cHTPlain(prop["suppress"], 16)
		umls := wave2cHTPlain(prop["umlscui"], 32)

		var bullets []string
		bullets = append(bullets, "- **RxCUI**: `"+rxcui+"`")
		if tty != "" {
			bullets = append(bullets, "- **Term Type (TTY)**: `"+tty+"`")
		}
		if syn != "" {
			bullets = append(bullets, "- **Synonym**: "+syn)
		}
		if lang != "" {
			bullets = append(bullets, "- **Language**: "+lang)
		}
		if sup != "" {
			bullets = append(bullets, "- **Suppress**: "+sup)
		}
		if umls != "" {
			bullets = append(bullets, "- **UMLS CUI**: `"+umls+"`")
		}
		rec := map[string]any{
			"source": "rxnorm-rxnav",
			"rxcui":  rxcui,
			"name":   name,
		}
		if tty != "" {
			rec["tty"] = tty
		}
		if umls != "" {
			rec["umlscui"] = umls
		}
		title := fmt.Sprintf("%s (RxCUI %s)", name, rxcui)
		return &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + strings.Join(bullets, "\n"),
			Links:     []string{"https://rxnav.nlm.nih.gov/REST/rxcui/" + url.PathEscape(rxcui) + "/properties.json"},
			Records:   []map[string]any{rec},
			Total:     wave2cHTIntPtr(1),
			Returned:  wave2cHTIntPtr(1),
			Truncated: wave2cHTBoolPtr(false),
		}, true
	}

	// 2. /REST/rxcui.json?name=...
	if idGroup, okIG := obj["idGroup"].(map[string]any); okIG {
		idsRaw, _ := idGroup["rxnormId"].([]any)
		if len(idsRaw) == 0 {
			return nil, false
		}
		qName := wave2cHTFirstNonEmpty(wave2cHTPlain(idGroup["name"], 160), wave2cHTExtractQueryParam(origURL, "name"))
		var recs []map[string]any
		var rows [][]string
		var links []string
		for _, idItem := range idsRaw {
			if len(recs) >= wave2cHTMaxRecords {
				break
			}
			idStr := wave2cHTPlain(idItem, 32)
			if idStr == "" {
				continue
			}
			u := "https://rxnav.nlm.nih.gov/REST/rxcui/" + url.PathEscape(idStr) + "/properties.json"
			links = append(links, u)
			rec := map[string]any{
				"source": "rxnorm-rxnav",
				"rxcui":  idStr,
				"url":    u,
			}
			if qName != "" {
				rec["queryName"] = qName
			}
			recs = append(recs, rec)
			rows = append(rows, []string{idStr, wave2cHTFirstNonEmpty(qName, "-"), u})
		}
		if len(recs) == 0 {
			return nil, false
		}
		title := "RxNorm Concept Lookup"
		if qName != "" {
			title = "RxNorm Lookup: " + qName
		}
		truncated := len(idsRaw) > len(recs)
		return &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + formatDeclarativeGFMTable([]string{"RxCUI", "Name", "Properties URL"}, rows),
			Links:     links,
			Records:   recs,
			Total:     wave2cHTIntPtr(len(idsRaw)),
			Returned:  wave2cHTIntPtr(len(recs)),
			Truncated: wave2cHTBoolPtr(truncated),
		}, true
	}

	// 3. /REST/drugs.json?name=... -> drugGroup.conceptGroup[].conceptProperties[]
	if dg, okDG := obj["drugGroup"].(map[string]any); okDG {
		cGroups, _ := dg["conceptGroup"].([]any)
		var recs []map[string]any
		var rows [][]string
		var links []string
		totalProps := 0
		for _, cgItem := range cGroups {
			cg, okCG := cgItem.(map[string]any)
			if !okCG {
				continue
			}
			tty := wave2cHTPlain(cg["tty"], 32)
			props, _ := cg["conceptProperties"].([]any)
			totalProps += len(props)
			for _, pItem := range props {
				if len(recs) >= wave2cHTMaxRecords {
					continue
				}
				pm, okPM := pItem.(map[string]any)
				if !okPM {
					continue
				}
				rxcui := wave2cHTPlain(pm["rxcui"], 32)
				name := wave2cHTPlain(pm["name"], 240)
				if rxcui == "" && name == "" {
					continue
				}
				pTTY := wave2cHTFirstNonEmpty(wave2cHTPlain(pm["tty"], 32), tty)
				syn := wave2cHTPlain(pm["synonym"], 160)
				rec := map[string]any{
					"source": "rxnorm-rxnav",
					"rxcui":  rxcui,
					"name":   name,
				}
				if pTTY != "" {
					rec["tty"] = pTTY
				}
				if syn != "" {
					rec["synonym"] = syn
				}
				if rxcui != "" && len(links) < wave2cHTMaxRecords {
					u := "https://rxnav.nlm.nih.gov/REST/rxcui/" + url.PathEscape(rxcui) + "/properties.json"
					rec["url"] = u
					links = append(links, u)
				}
				recs = append(recs, rec)
				rows = append(rows, []string{wave2cHTFirstNonEmpty(rxcui, "-"), wave2cHTFirstNonEmpty(pTTY, "-"), wave2cHTFirstNonEmpty(name, "-")})
			}
		}
		if len(recs) == 0 {
			return nil, false
		}
		dgName := wave2cHTFirstNonEmpty(wave2cHTPlain(dg["name"], 160), wave2cHTExtractQueryParam(origURL, "name"))
		title := "RxNorm Drugs"
		if dgName != "" {
			title = "RxNorm Drugs: " + dgName
		}
		truncated := totalProps > len(recs)
		doc := &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + fmt.Sprintf("- **Concepts**: %d returned of %d\n\n", len(recs), totalProps) + formatDeclarativeGFMTable([]string{"RxCUI", "TTY", "Name"}, rows),
			Links:     links,
			Records:   recs,
			Total:     wave2cHTIntPtr(totalProps),
			Returned:  wave2cHTIntPtr(len(recs)),
			Truncated: wave2cHTBoolPtr(truncated),
		}
		if truncated {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return doc, true
	}

	// 4. /REST/approximateTerm.json -> approximateGroup.candidate[]
	if ag, okAG := obj["approximateGroup"].(map[string]any); okAG {
		cands, _ := ag["candidate"].([]any)
		if len(cands) == 0 {
			return nil, false
		}
		var recs []map[string]any
		var rows [][]string
		for _, cItem := range cands {
			if len(recs) >= wave2cHTMaxRecords {
				break
			}
			cm, okCM := cItem.(map[string]any)
			if !okCM {
				continue
			}
			rxcui := wave2cHTPlain(cm["rxcui"], 32)
			name := wave2cHTPlain(cm["name"], 200)
			score := wave2cHTPlain(cm["score"], 24)
			if rxcui == "" {
				continue
			}
			recs = append(recs, map[string]any{
				"source": "rxnorm-rxnav",
				"rxcui":  rxcui,
				"name":   name,
				"score":  score,
			})
			rows = append(rows, []string{rxcui, wave2cHTFirstNonEmpty(name, "-"), wave2cHTFirstNonEmpty(score, "-")})
		}
		if len(recs) == 0 {
			return nil, false
		}
		truncated := len(cands) > len(recs)
		return &DeclarativeFormattedDoc{
			Title:     "RxNorm Approximate Matches",
			Markdown:  "# RxNorm Approximate Matches\n\n" + formatDeclarativeGFMTable([]string{"RxCUI", "Name", "Score"}, rows),
			Records:   recs,
			Total:     wave2cHTIntPtr(len(cands)),
			Returned:  wave2cHTIntPtr(len(recs)),
			Truncated: wave2cHTBoolPtr(truncated),
		}, true
	}

	return nil, false
}

// ── #99 MedlinePlus Connect JSON & wsearch XML ───────────────────────────────────────────────────

func wave2cHTFormatMedlinePlusConnectJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2cHTIsGenericJSONError(obj) {
		return nil, false
	}
	feed, okF := obj["feed"].(map[string]any)
	if !okF || feed == nil {
		return nil, false
	}
	entries, okE := feed["entry"].([]any)
	if !okE || len(entries) == 0 {
		return nil, false
	}
	feedTitle := "MedlinePlus Connect"
	if tMap, okT := feed["title"].(map[string]any); okT {
		if ft := wave2cHTPlain(tMap["_value"], 200); ft != "" {
			feedTitle = ft
		}
	}

	var recs []map[string]any
	var rows [][]string
	var links []string
	var firstSummary string

	for _, eItem := range entries {
		if len(recs) >= wave2cHTMaxRecords {
			break
		}
		em, okEM := eItem.(map[string]any)
		if !okEM {
			continue
		}
		eTitle := ""
		if tm, okTM := em["title"].(map[string]any); okTM {
			eTitle = wave2cHTPlain(tm["_value"], 200)
		}
		eSum := ""
		if sm, okSM := em["summary"].(map[string]any); okSM {
			eSum = wave2cHTStripInlineTags(jsonScalarToString(sm["_value"]), 800)
		}
		eURL := ""
		if lArr, okL := em["link"].([]any); okL && len(lArr) > 0 {
			if lm, okLM := lArr[0].(map[string]any); okLM {
				eURL = SanitizeSchemaHTTPSURL(lm["href"], origURL)
			}
		}
		eUpd := ""
		if um, okUM := em["updated"].(map[string]any); okUM {
			eUpd = wave2cHTNormalizeDate(jsonScalarToString(um["_value"]))
		}
		if eTitle == "" && eSum == "" {
			continue
		}
		if firstSummary == "" {
			firstSummary = eSum
		}
		if eURL != "" {
			links = append(links, eURL)
		}
		rec := map[string]any{
			"source": "medlineplus",
			"title":  eTitle,
		}
		if eURL != "" {
			rec["url"] = eURL
		}
		if eUpd != "" {
			rec["updated"] = eUpd
		}
		if eSum != "" {
			rec["summary"] = sliceRunesMax(eSum, 260)
		}
		recs = append(recs, rec)
		rows = append(rows, []string{wave2cHTFirstNonEmpty(eTitle, "-"), wave2cHTFirstNonEmpty(eUpd, "-"), wave2cHTFirstNonEmpty(sliceRunesMax(eSum, 120), "-")})
	}
	if len(recs) == 0 {
		return nil, false
	}
	truncated := len(entries) > len(recs)
	blocks := []string{
		"# " + escapeDeclMarkdownBrackets(feedTitle),
		"## Topics\n\n" + formatDeclarativeGFMTable([]string{"Title", "Updated", "Summary"}, rows),
	}
	if len(recs) == 1 && firstSummary != "" {
		blocks = append(blocks, "## Summary\n\n"+escapeDeclMarkdownBrackets(firstSummary))
	}
	return &DeclarativeFormattedDoc{
		Title:       feedTitle,
		Description: sliceRunesMax(firstSummary, 260),
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     recs,
		Total:       wave2cHTIntPtr(len(entries)),
		Returned:    wave2cHTIntPtr(len(recs)),
		Truncated:   wave2cHTBoolPtr(truncated),
	}, true
}

func wave2cHTFormatMedlinePlusXML(rawXML string, origURL string) (*DeclarativeFormattedDoc, bool) {
	dec := xml.NewDecoder(strings.NewReader(rawXML))
	dec.Strict = false

	type mlpDoc struct {
		url     string
		title   string
		org     string
		summary string
		snippet string
	}
	var (
		isRoot      bool
		inTerm      bool
		inCount     bool
		inDocument  bool
		inContent   bool
		contentName string
		termBuf     strings.Builder
		countBuf    strings.Builder
		valBuf      strings.Builder
		curDoc      mlpDoc
		docs        []mlpDoc
		tokens      int
	)

	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			break
		}
		tokens++
		if tokens > wave2cHTMaxXMLTokens {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			name := strings.ToLower(t.Name.Local)
			switch name {
			case "nlmsearchresult":
				isRoot = true
			case "term":
				if isRoot && !inDocument {
					inTerm = true
					termBuf.Reset()
				}
			case "count":
				if isRoot && !inDocument {
					inCount = true
					countBuf.Reset()
				}
			case "document":
				if isRoot && len(docs) < wave2cHTMaxRecords {
					inDocument = true
					curDoc = mlpDoc{}
					for _, a := range t.Attr {
						if strings.EqualFold(a.Name.Local, "url") {
							curDoc.url = SanitizeSchemaHTTPSURL(a.Value, origURL)
						}
					}
				}
			case "content":
				if inDocument {
					inContent = true
					contentName = ""
					valBuf.Reset()
					for _, a := range t.Attr {
						if strings.EqualFold(a.Name.Local, "name") {
							contentName = strings.ToLower(strings.TrimSpace(a.Value))
						}
					}
				}
			}
		case xml.EndElement:
			name := strings.ToLower(t.Name.Local)
			switch name {
			case "term":
				inTerm = false
			case "count":
				inCount = false
			case "content":
				if inContent {
					cleanVal := wave2cHTStripInlineTags(valBuf.String(), 800)
					switch contentName {
					case "title":
						if curDoc.title == "" {
							curDoc.title = cleanVal
						}
					case "organizationname":
						if curDoc.org == "" {
							curDoc.org = cleanVal
						}
					case "fullsummary":
						if curDoc.summary == "" {
							curDoc.summary = cleanVal
						}
					case "snippet":
						if curDoc.snippet == "" {
							curDoc.snippet = cleanVal
						}
					}
					inContent = false
				}
			case "document":
				if inDocument {
					if curDoc.title != "" || curDoc.summary != "" {
						docs = append(docs, curDoc)
					}
					inDocument = false
				}
			}
		case xml.CharData:
			txt := string(t)
			if inTerm && termBuf.Len() < 160 {
				termBuf.WriteString(txt)
			} else if inCount && countBuf.Len() < 32 {
				countBuf.WriteString(txt)
			} else if inContent && valBuf.Len() < 3000 {
				valBuf.WriteString(txt)
			}
		}
	}

	if !isRoot || len(docs) == 0 {
		return nil, false
	}
	term := SanitizeSchemaPlainField(termBuf.String(), 120)
	totalCount := len(docs)
	if cnt, errC := strconv.Atoi(strings.TrimSpace(countBuf.String())); errC == nil && cnt > totalCount {
		totalCount = cnt
	}

	var recs []map[string]any
	var rows [][]string
	var links []string
	seenLinks := make(map[string]bool)
	for _, d := range docs {
		sum := wave2cHTFirstNonEmpty(d.summary, d.snippet)
		rec := map[string]any{
			"source": "medlineplus",
			"title":  d.title,
		}
		if d.url != "" {
			rec["url"] = d.url
			if !seenLinks[d.url] {
				seenLinks[d.url] = true
				links = append(links, d.url)
			}
		}
		if d.org != "" {
			rec["organization"] = d.org
		}
		if sum != "" {
			rec["summary"] = sliceRunesMax(sum, 260)
		}
		recs = append(recs, rec)
		rows = append(rows, []string{
			wave2cHTFirstNonEmpty(d.title, "-"),
			wave2cHTFirstNonEmpty(d.org, "-"),
			wave2cHTFirstNonEmpty(sliceRunesMax(sum, 140), "-"),
		})
	}
	title := "MedlinePlus Health Topics"
	if term != "" {
		title = "MedlinePlus Search: " + term
	}
	truncated := totalCount > len(recs)
	blocks := []string{
		"# " + escapeDeclMarkdownBrackets(title),
		fmt.Sprintf("- **Results**: %d returned of %d", len(recs), totalCount),
		"## Topics\n\n" + formatDeclarativeGFMTable([]string{"Topic", "Organization", "Summary"}, rows),
	}
	doc := &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  strings.Join(blocks, "\n\n"),
		Links:     links,
		Records:   recs,
		Total:     wave2cHTIntPtr(totalCount),
		Returned:  wave2cHTIntPtr(len(recs)),
		Truncated: wave2cHTBoolPtr(truncated),
	}
	if truncated {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return doc, true
}

// ── #100 CDC/HealthData & #117 BTS Socrata JSON ──────────────────────────────────────────────────

func wave2cHTFormatSocrataHealthTransportJSON(parsed any, source, label, origURL string) (*DeclarativeFormattedDoc, bool) {
	switch tv := parsed.(type) {
	case []any:
		if len(tv) == 0 {
			return nil, false
		}
		return wave2cHTFormatFlatRowArray(source, label+" Dataset Rows", tv, len(tv), origURL)
	case map[string]any:
		if wave2cHTIsGenericJSONError(tv) {
			return nil, false
		}
		// 1. Socrata Catalog v1: {"results": [{"resource": {"id":..., "name":...}}], "resultSetSize": N}
		if resArr, okRes := tv["results"].([]any); okRes {
			if len(resArr) == 0 {
				return nil, false
			}
			totalCount := len(resArr)
			if rs, okRS := wave2cHTParseFloat(tv["resultSetSize"]); okRS && int(rs) > totalCount {
				totalCount = int(rs)
			}
			var recs []map[string]any
			var rows [][]string
			var links []string
			for _, item := range resArr {
				if len(recs) >= wave2cHTMaxRecords {
					break
				}
				m, okM := item.(map[string]any)
				if !okM {
					continue
				}
				resMap, okR := m["resource"].(map[string]any)
				if !okR || resMap == nil {
					resMap = m
				}
				id := wave2cHTPlain(resMap["id"], 64)
				name := wave2cHTPlain(resMap["name"], 220)
				if id == "" && name == "" {
					continue
				}
				upd := wave2cHTNormalizeDate(jsonScalarToString(resMap["updatedAt"]))
				link := SanitizeSchemaHTTPSURL(m["permalink"], origURL)
				if link != "" {
					links = append(links, link)
				}
				rec := map[string]any{
					"source": source,
					"id":     id,
					"title":  name,
				}
				if upd != "" {
					rec["updatedAt"] = upd
				}
				if link != "" {
					rec["url"] = link
				}
				recs = append(recs, rec)
				rows = append(rows, []string{wave2cHTFirstNonEmpty(id, "-"), wave2cHTFirstNonEmpty(name, "-"), wave2cHTFirstNonEmpty(upd, "-")})
			}
			if len(recs) == 0 {
				return nil, false
			}
			title := label + " Catalog"
			truncated := totalCount > len(recs)
			doc := &DeclarativeFormattedDoc{
				Title:     title,
				Markdown:  "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + formatDeclarativeGFMTable([]string{"ID", "Title", "Updated"}, rows),
				Links:     links,
				Records:   recs,
				Total:     wave2cHTIntPtr(totalCount),
				Returned:  wave2cHTIntPtr(len(recs)),
				Truncated: wave2cHTBoolPtr(truncated),
			}
			if truncated {
				doc.NextCursor = strconv.Itoa(len(recs))
			}
			return doc, true
		}

		// 2. Socrata View metadata: /api/views/<4x4>.json
		viewID := wave2cHTPlain(tv["id"], 32)
		viewName := wave2cHTPlain(tv["name"], 240)
		if viewID == "" || viewName == "" {
			return nil, false
		}
		desc := wave2cHTStripInlineTags(jsonScalarToString(tv["description"]), 1500)
		attr := wave2cHTPlain(tv["attribution"], 160)
		cat := wave2cHTPlain(tv["category"], 120)
		updated := ""
		if ru, okRU := wave2cHTParseFloat(tv["rowsUpdatedAt"]); okRU && ru > 0 {
			updated = time.Unix(int64(ru), 0).UTC().Format("2006-01-02")
		}
		var colRows [][]string
		if cols, okC := tv["columns"].([]any); okC {
			for _, cItem := range cols {
				if len(colRows) >= 40 {
					break
				}
				cm, okCM := cItem.(map[string]any)
				if !okCM {
					continue
				}
				fn := wave2cHTPlain(cm["fieldName"], 80)
				if strings.HasPrefix(fn, ":@") || fn == "" {
					continue
				}
				cn := wave2cHTPlain(cm["name"], 120)
				dt := wave2cHTPlain(cm["dataTypeName"], 40)
				colRows = append(colRows, []string{fn, wave2cHTFirstNonEmpty(cn, "-"), wave2cHTFirstNonEmpty(dt, "-")})
			}
		}

		host := ""
		if u, err := url.Parse(origURL); err == nil {
			host = strings.ToLower(u.Hostname())
		}
		var links []string
		if host != "" && isValidSocrata4x4Go(viewID) {
			links = append(links, fmt.Sprintf("https://%s/resource/%s.json?$limit=25", host, viewID))
		}
		var bullets []string
		bullets = append(bullets, "- **Dataset ID**: `"+viewID+"`")
		if attr != "" {
			bullets = append(bullets, "- **Attribution**: "+attr)
		}
		if cat != "" {
			bullets = append(bullets, "- **Category**: "+cat)
		}
		if updated != "" {
			bullets = append(bullets, "- **Rows Updated**: "+updated)
		}
		blocks := []string{
			"# " + escapeDeclMarkdownBrackets(viewName),
			strings.Join(bullets, "\n"),
		}
		if desc != "" {
			blocks = append(blocks, "## Description\n\n"+escapeDeclMarkdownBrackets(desc))
		}
		if len(colRows) > 0 {
			blocks = append(blocks, "## Schema\n\n"+formatDeclarativeGFMTable([]string{"Field Name", "Label", "Type"}, colRows))
		}
		rec := map[string]any{
			"source": source,
			"id":     viewID,
			"title":  viewName,
		}
		if attr != "" {
			rec["attribution"] = attr
		}
		if cat != "" {
			rec["category"] = cat
		}
		if updated != "" {
			rec["updatedAt"] = updated
		}
		return &DeclarativeFormattedDoc{
			Title:         viewName,
			Description:   sliceRunesMax(desc, 260),
			Author:        attr,
			PublishedTime: updated,
			Markdown:      strings.Join(blocks, "\n\n"),
			Links:         links,
			Records:       []map[string]any{rec},
			Total:         wave2cHTIntPtr(1),
			Returned:      wave2cHTIntPtr(1),
			Truncated:     wave2cHTBoolPtr(false),
		}, true
	default:
		return nil, false
	}
}

// ── #101 HRSA / SAMHSA FindTreatment Locator JSON ────────────────────────────────────────────────

func wave2cHTFormatSAMHSALocatorJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2cHTIsGenericJSONError(obj) {
		return nil, false
	}
	rowsArr, okRows := obj["rows"].([]any)
	if !okRows || len(rowsArr) == 0 {
		return nil, false
	}
	totalCount := len(rowsArr)
	if rc, okRC := wave2cHTParseFloat(obj["recordCount"]); okRC && int(rc) > totalCount {
		totalCount = int(rc)
	}

	var recs []map[string]any
	var tableRows [][]string
	var links []string
	seenLinks := make(map[string]bool)

	for _, item := range rowsArr {
		if len(recs) >= wave2cHTMaxRecords {
			break
		}
		m, okM := item.(map[string]any)
		if !okM {
			continue
		}
		name1 := wave2cHTPlain(m["name1"], 180)
		name2 := wave2cHTPlain(m["name2"], 160)
		name := name1
		if name != "" && name2 != "" {
			name += " - " + name2
		} else {
			name = wave2cHTFirstNonEmpty(name1, name2)
		}
		if name == "" {
			continue
		}
		street := wave2cHTPlain(m["street1"], 120)
		city := wave2cHTPlain(m["city"], 80)
		st := wave2cHTPlain(m["state"], 16)
		zip := wave2cHTPlain(m["zip"], 16)
		phone := wave2cHTPlain(m["phone"], 40)
		facType := wave2cHTPlain(m["typeFacility"], 32)
		web := SanitizeSchemaHTTPSURL(m["website"], origURL)
		if web != "" && !seenLinks[web] {
			seenLinks[web] = true
			links = append(links, web)
		}
		var addrParts []string
		if street != "" {
			addrParts = append(addrParts, street)
		}
		if city != "" && st != "" {
			addrParts = append(addrParts, city+", "+st)
		} else if city != "" || st != "" {
			addrParts = append(addrParts, wave2cHTFirstNonEmpty(city, st))
		}
		if zip != "" {
			addrParts = append(addrParts, zip)
		}
		addr := strings.Join(addrParts, ", ")

		rec := map[string]any{
			"source": "hrsa-samhsa-locator",
			"name":   name,
		}
		if addr != "" {
			rec["address"] = addr
		}
		if phone != "" {
			rec["phone"] = phone
		}
		if facType != "" {
			rec["facilityType"] = facType
		}
		if web != "" {
			rec["website"] = web
		}
		if miles, okMi := wave2cHTParseFloat(m["miles"]); okMi && miles >= 0 && miles < 10000 {
			rec["miles"] = math.Round(miles*100) / 100
		}
		recs = append(recs, rec)
		tableRows = append(tableRows, []string{
			name,
			wave2cHTFirstNonEmpty(facType, "-"),
			wave2cHTFirstNonEmpty(addr, "-"),
			wave2cHTFirstNonEmpty(phone, "-"),
		})
	}
	if len(recs) == 0 {
		return nil, false
	}
	title := fmt.Sprintf("SAMHSA Treatment Locator (%d facilities)", totalCount)
	truncated := totalCount > len(recs)
	blocks := []string{
		"# " + escapeDeclMarkdownBrackets(title),
		fmt.Sprintf("- **Returned**: %d of %d", len(recs), totalCount),
		"## Facilities\n\n" + formatDeclarativeGFMTable([]string{"Facility", "Type", "Address", "Phone"}, tableRows),
	}
	doc := &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  strings.Join(blocks, "\n\n"),
		Links:     links,
		Records:   recs,
		Total:     wave2cHTIntPtr(totalCount),
		Returned:  wave2cHTIntPtr(len(recs)),
		Truncated: wave2cHTBoolPtr(truncated),
	}
	if truncated {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return doc, true
}

// ── #115 FMCSA SAFER QCMobile JSON ───────────────────────────────────────────────────────────────

func wave2cHTFormatFMCSASaferJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2cHTIsGenericJSONError(obj) {
		return nil, false
	}
	contentVal, exists := obj["content"]
	if !exists || contentVal == nil {
		return nil, false
	}
	// QCMobile returns {"content": "Must provide Webkey"} or {"content": "Webkey not found"} on 404/auth errors.
	if sVal, isStr := contentVal.(string); isStr {
		_ = sVal
		return nil, false
	}

	var carriers []map[string]any
	switch cv := contentVal.(type) {
	case map[string]any:
		if car, okC := cv["carrier"].(map[string]any); okC && len(car) > 0 {
			carriers = append(carriers, car)
		} else if len(cv) > 0 && cv["dotNumber"] != nil {
			carriers = append(carriers, cv)
		}
	case []any:
		for _, item := range cv {
			if len(carriers) >= wave2cHTMaxRecords {
				break
			}
			m, okM := item.(map[string]any)
			if !okM {
				continue
			}
			if car, okC := m["carrier"].(map[string]any); okC && len(car) > 0 {
				carriers = append(carriers, car)
			} else if len(m) > 0 {
				carriers = append(carriers, m)
			}
		}
	}
	if len(carriers) == 0 {
		return nil, false
	}

	var recs []map[string]any
	var rows [][]string
	var links []string
	for _, c := range carriers {
		if len(recs) >= wave2cHTMaxRecords {
			break
		}
		dot := strings.TrimSpace(jsonScalarToString(c["dotNumber"]))
		if dot != "" && !wave2cHTRxUSDOT.MatchString(dot) {
			dot = ""
		}
		legal := wave2cHTPlain(c["legalName"], 200)
		dba := wave2cHTPlain(c["dbaName"], 160)
		if legal == "" && dot == "" {
			continue
		}
		allowed := wave2cHTPlain(c["allowedToOperate"], 16)
		statusCode := wave2cHTPlain(c["statusCode"], 16)
		safetyRating := wave2cHTPlain(c["safetyRating"], 48)
		phyCity := wave2cHTPlain(c["phyCity"], 80)
		phyState := wave2cHTPlain(c["phyState"], 16)
		phyStreet := wave2cHTPlain(c["phyStreet"], 120)
		phyZip := wave2cHTPlain(c["phyZipcode"], 16)
		loc := strings.Trim(strings.Join([]string{phyStreet, phyCity, phyState, phyZip}, ", "), ", ")

		rec := map[string]any{
			"source": "fmcsa-safer",
		}
		if dot != "" {
			rec["dotNumber"] = dot
			u := "https://safer.fmcsa.dot.gov/query.asp?searchtype=ANY&query_type=queryCarrierSnapshot&query_param=USDOT&query_string=" + url.QueryEscape(dot)
			rec["url"] = u
			links = append(links, u)
		}
		if legal != "" {
			rec["legalName"] = legal
		}
		if dba != "" {
			rec["dbaName"] = dba
		}
		if allowed != "" {
			rec["allowedToOperate"] = allowed
		}
		if statusCode != "" {
			rec["statusCode"] = statusCode
		}
		if safetyRating != "" {
			rec["safetyRating"] = safetyRating
		}
		if loc != "" {
			rec["physicalAddress"] = loc
		}
		if pu, okPU := wave2cHTParseFloat(c["totalPowerUnits"]); okPU && pu >= 0 {
			rec["powerUnits"] = int(pu)
		}
		if dr, okDR := wave2cHTParseFloat(c["totalDrivers"]); okDR && dr >= 0 {
			rec["drivers"] = int(dr)
		}
		recs = append(recs, rec)
		rows = append(rows, []string{
			wave2cHTFirstNonEmpty(dot, "-"),
			wave2cHTFirstNonEmpty(legal, "-"),
			wave2cHTFirstNonEmpty(allowed, statusCode, "-"),
			wave2cHTFirstNonEmpty(strings.Trim(phyCity+", "+phyState, ", "), "-"),
		})
	}
	if len(recs) == 0 {
		return nil, false
	}

	title := fmt.Sprintf("FMCSA Carrier Search (%d carriers)", len(recs))
	var blocks []string
	if len(recs) == 1 {
		r0 := recs[0]
		ln, _ := r0["legalName"].(string)
		dn, _ := r0["dotNumber"].(string)
		if ln != "" && dn != "" {
			title = fmt.Sprintf("%s (USDOT %s)", ln, dn)
		} else {
			title = wave2cHTFirstNonEmpty(ln, "USDOT "+dn)
		}
		var bullets []string
		if dn != "" {
			bullets = append(bullets, "- **USDOT Number**: `"+dn+"`")
		}
		if dba, _ := r0["dbaName"].(string); dba != "" {
			bullets = append(bullets, "- **DBA Name**: "+dba)
		}
		if al, _ := r0["allowedToOperate"].(string); al != "" {
			bullets = append(bullets, "- **Allowed to Operate**: "+al)
		}
		if sc, _ := r0["statusCode"].(string); sc != "" {
			bullets = append(bullets, "- **Status Code**: "+sc)
		}
		if sr, _ := r0["safetyRating"].(string); sr != "" {
			bullets = append(bullets, "- **Safety Rating**: "+sr)
		}
		if addr, _ := r0["physicalAddress"].(string); addr != "" {
			bullets = append(bullets, "- **Physical Address**: "+addr)
		}
		if pu, okPU := r0["powerUnits"].(int); okPU {
			bullets = append(bullets, fmt.Sprintf("- **Power Units**: %d", pu))
		}
		if dr, okDR := r0["drivers"].(int); okDR {
			bullets = append(bullets, fmt.Sprintf("- **Drivers**: %d", dr))
		}
		blocks = []string{
			"# " + escapeDeclMarkdownBrackets(title),
			strings.Join(bullets, "\n"),
		}
	} else {
		blocks = []string{
			"# " + escapeDeclMarkdownBrackets(title),
			"## Carriers\n\n" + formatDeclarativeGFMTable([]string{"USDOT", "Legal Name", "Operate", "Location"}, rows),
		}
	}

	return &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  strings.Join(blocks, "\n\n"),
		Links:     links,
		Records:   recs,
		Total:     wave2cHTIntPtr(len(recs)),
		Returned:  wave2cHTIntPtr(len(recs)),
		Truncated: wave2cHTBoolPtr(false),
	}, true
}

// ── #118 Transitland v2 REST JSON ────────────────────────────────────────────────────────────────

func wave2cHTFormatTransitlandJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2cHTIsGenericJSONError(obj) {
		return nil, false
	}

	for _, key := range []string{"feeds", "operators", "routes", "stops", "agencies", "feed_versions"} {
		arr, okArr := obj[key].([]any)
		if !okArr {
			continue
		}
		if len(arr) == 0 {
			return nil, false
		}
		var recs []map[string]any
		var rows [][]string
		var links []string
		for _, item := range arr {
			if len(recs) >= wave2cHTMaxRecords {
				break
			}
			m, okM := item.(map[string]any)
			if !okM {
				continue
			}
			onestop := wave2cHTFirstNonEmpty(
				wave2cHTPlain(m["onestop_id"], 96),
				wave2cHTPlain(m["sha1"], 64),
				wave2cHTPlain(m["id"], 64),
			)
			name := wave2cHTFirstNonEmpty(
				wave2cHTPlain(m["name"], 200),
				wave2cHTPlain(m["route_long_name"], 200),
				wave2cHTPlain(m["route_short_name"], 64),
				wave2cHTPlain(m["stop_name"], 200),
				wave2cHTPlain(m["agency_name"], 200),
				onestop,
			)
			if name == "" {
				continue
			}
			spec := wave2cHTPlain(m["spec"], 32)
			rec := map[string]any{
				"source": "transitland-gtfs",
				"kind":   key,
				"name":   name,
			}
			if onestop != "" {
				rec["onestopId"] = onestop
				if key == "feeds" {
					u := "https://www.transit.land/data/feeds/" + url.PathEscape(onestop)
					rec["url"] = u
					links = append(links, u)
				}
			}
			if spec != "" {
				rec["spec"] = spec
			}
			if urlsMap, okU := m["urls"].(map[string]any); okU {
				if stat := SanitizeSchemaHTTPSURL(urlsMap["static_current"], origURL); stat != "" {
					rec["staticCurrentUrl"] = stat
					links = append(links, stat)
				}
			}
			recs = append(recs, rec)
			rows = append(rows, []string{wave2cHTFirstNonEmpty(onestop, "-"), name, wave2cHTFirstNonEmpty(spec, key)})
		}
		if len(recs) == 0 {
			return nil, false
		}
		title := "Transitland " + strings.ToUpper(key[:1]) + key[1:]
		if len(recs) == 1 {
			if n0, _ := recs[0]["name"].(string); n0 != "" {
				title = n0
			}
		}
		truncated := len(arr) > len(recs)
		markdown := "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + formatDeclarativeGFMTable([]string{"ID", "Name", "Spec / Kind"}, rows)
		if len(recs) == 1 {
			if statURL, _ := recs[0]["staticCurrentUrl"].(string); statURL != "" {
				markdown += "\n\n- **Static GTFS**: " + statURL
			}
		}
		doc := &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  markdown,
			Links:     links,
			Records:   recs,
			Total:     wave2cHTIntPtr(len(arr)),
			Returned:  wave2cHTIntPtr(len(recs)),
			Truncated: wave2cHTBoolPtr(truncated),
		}
		if truncated {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return doc, true
	}
	return nil, false
}

// ── #119 EPA FuelEconomy.gov JSON & XML ──────────────────────────────────────────────────────────

func wave2cHTFormatFuelEconomyJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2cHTIsGenericJSONError(obj) {
		return nil, false
	}

	// 1. /ws/rest/vehicle/menu/... -> {"menuItem": [...] or {...}}
	if miRaw, okMI := obj["menuItem"]; okMI && miRaw != nil {
		var items []any
		switch tv := miRaw.(type) {
		case []any:
			items = tv
		case map[string]any:
			items = []any{tv}
		}
		if len(items) == 0 {
			return nil, false
		}
		var recs []map[string]any
		var rows [][]string
		for _, it := range items {
			if len(recs) >= wave2cHTMaxRecords {
				break
			}
			m, okM := it.(map[string]any)
			if !okM {
				continue
			}
			txt := wave2cHTPlain(m["text"], 160)
			val := wave2cHTPlain(m["value"], 160)
			if txt == "" && val == "" {
				continue
			}
			recs = append(recs, map[string]any{
				"source": "epa-fueleconomy",
				"text":   txt,
				"value":  val,
			})
			rows = append(rows, []string{wave2cHTFirstNonEmpty(txt, "-"), wave2cHTFirstNonEmpty(val, "-")})
		}
		if len(recs) == 0 {
			return nil, false
		}
		truncated := len(items) > len(recs)
		return &DeclarativeFormattedDoc{
			Title:     "EPA Fuel Economy Menu Options",
			Markdown:  "# EPA Fuel Economy Menu Options\n\n" + formatDeclarativeGFMTable([]string{"Option", "Value"}, rows),
			Records:   recs,
			Total:     wave2cHTIntPtr(len(items)),
			Returned:  wave2cHTIntPtr(len(recs)),
			Truncated: wave2cHTBoolPtr(truncated),
		}, true
	}

	// 2. /ws/rest/vehicle/{id}
	vehID := wave2cHTPlain(obj["id"], 32)
	makeStr := wave2cHTPlain(obj["make"], 80)
	modelStr := wave2cHTPlain(obj["model"], 160)
	if vehID == "" || makeStr == "" || modelStr == "" {
		return nil, false
	}
	yr, yrOK := wave2cHTValidateYear(obj["year"])
	rec := map[string]any{
		"source": "epa-fueleconomy",
		"id":     vehID,
		"make":   makeStr,
		"model":  modelStr,
	}
	var bullets []string
	bullets = append(bullets, "- **Vehicle ID**: `"+vehID+"`")
	if yrOK {
		rec["year"] = yr
		bullets = append(bullets, fmt.Sprintf("- **Year**: %d", yr))
	}
	bullets = append(bullets, "- **Make / Model**: "+makeStr+" "+modelStr)

	if vclass := wave2cHTPlain(obj["VClass"], 120); vclass != "" {
		rec["vehicleClass"] = vclass
		bullets = append(bullets, "- **Class**: "+vclass)
	}
	if fuel := wave2cHTPlain(obj["fuelType"], 80); fuel != "" {
		rec["fuelType"] = fuel
		bullets = append(bullets, "- **Fuel Type**: "+fuel)
	}
	if drive := wave2cHTPlain(obj["drive"], 80); drive != "" {
		rec["drive"] = drive
		bullets = append(bullets, "- **Drivetrain**: "+drive)
	}
	if trany := wave2cHTPlain(obj["trany"], 80); trany != "" {
		rec["transmission"] = trany
		bullets = append(bullets, "- **Transmission**: "+trany)
	}
	if city, okC := wave2cHTParseFloat(obj["city08"]); okC && city > 0 && city <= 300 {
		rec["cityMpg"] = int(math.Round(city))
		bullets = append(bullets, fmt.Sprintf("- **City MPG/MPGe**: %d", int(math.Round(city))))
	}
	if hwy, okH := wave2cHTParseFloat(obj["highway08"]); okH && hwy > 0 && hwy <= 300 {
		rec["highwayMpg"] = int(math.Round(hwy))
		bullets = append(bullets, fmt.Sprintf("- **Highway MPG/MPGe**: %d", int(math.Round(hwy))))
	}
	if comb, okCB := wave2cHTParseFloat(obj["comb08"]); okCB && comb > 0 && comb <= 300 {
		rec["combinedMpg"] = int(math.Round(comb))
		bullets = append(bullets, fmt.Sprintf("- **Combined MPG/MPGe**: %d", int(math.Round(comb))))
	}
	if rng, okR := wave2cHTParseFloat(obj["range"]); okR && rng > 0 && rng <= 2000 {
		rec["rangeMiles"] = int(math.Round(rng))
		bullets = append(bullets, fmt.Sprintf("- **Range**: %d mi", int(math.Round(rng))))
	}
	if co2, okCO2 := wave2cHTParseFloat(obj["co2"]); okCO2 && co2 >= 0 && co2 <= 2000 {
		rec["co2GramsPerMile"] = int(math.Round(co2))
		bullets = append(bullets, fmt.Sprintf("- **Tailpipe CO2**: %d g/mi", int(math.Round(co2))))
	}

	title := fmt.Sprintf("%s %s (EPA #%s)", makeStr, modelStr, vehID)
	if yrOK {
		title = fmt.Sprintf("%d %s %s (EPA #%s)", yr, makeStr, modelStr, vehID)
	}
	return &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + strings.Join(bullets, "\n"),
		Links:     []string{"https://www.fueleconomy.gov/feg/Find.do?action=sbs&id=" + url.QueryEscape(vehID)},
		Records:   []map[string]any{rec},
		Total:     wave2cHTIntPtr(1),
		Returned:  wave2cHTIntPtr(1),
		Truncated: wave2cHTBoolPtr(false),
	}, true
}

func wave2cHTFormatFuelEconomyXML(rawXML string, origURL string) (*DeclarativeFormattedDoc, bool) {
	dec := xml.NewDecoder(strings.NewReader(rawXML))
	dec.Strict = false

	var (
		rootName   string
		curTag     string
		textBuf    strings.Builder
		vehFields  = make(map[string]any)
		menuItems  []any
		curMenu    map[string]any
		inMenuItem bool
		tokens     int
	)

	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			break
		}
		tokens++
		if tokens > wave2cHTMaxXMLTokens {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			name := t.Name.Local
			if rootName == "" {
				rootName = strings.ToLower(name)
			}
			if strings.EqualFold(name, "menuItem") {
				inMenuItem = true
				curMenu = make(map[string]any)
			} else {
				curTag = name
				textBuf.Reset()
			}
		case xml.EndElement:
			name := t.Name.Local
			if strings.EqualFold(name, "menuItem") && inMenuItem {
				if len(curMenu) > 0 {
					menuItems = append(menuItems, curMenu)
				}
				inMenuItem = false
				curMenu = nil
			} else if curTag == name {
				val := strings.TrimSpace(textBuf.String())
				if val != "" {
					if inMenuItem && curMenu != nil {
						curMenu[name] = val
					} else if rootName == "vehicle" {
						vehFields[name] = val
					}
				}
				curTag = ""
			}
		case xml.CharData:
			if curTag != "" && textBuf.Len() < 512 {
				textBuf.Write(t)
			}
		}
	}

	if rootName == "menuitems" && len(menuItems) > 0 {
		return wave2cHTFormatFuelEconomyJSON(map[string]any{"menuItem": menuItems}, origURL)
	}
	if rootName == "vehicle" && len(vehFields) > 0 {
		return wave2cHTFormatFuelEconomyJSON(vehFields, origURL)
	}
	return nil, false
}

// ── HTML Fallback & Native HTML Extractors ───────────────────────────────────────────────────────

func wave2cHTHasNegativeURL(rawURL string) bool {
	lower := strings.ToLower(strings.TrimSpace(rawURL))
	if lower == "" {
		return false
	}
	pathOnly := lower
	if idx := strings.Index(lower, "://"); idx >= 0 {
		rest := lower[idx+3:]
		if slash := strings.IndexByte(rest, '/'); slash >= 0 {
			pathOnly = rest[slash:]
		} else {
			pathOnly = "/"
		}
	}
	if cut := strings.IndexAny(pathOnly, "?#"); cut >= 0 {
		pathOnly = pathOnly[:cut]
	}
	return strings.HasSuffix(pathOnly, "/error") ||
		strings.Contains(pathOnly, "/error/") ||
		strings.HasSuffix(pathOnly, "/error.html") ||
		strings.HasSuffix(pathOnly, "/error.htm") ||
		strings.HasSuffix(pathOnly, "/404") ||
		strings.HasSuffix(pathOnly, "/404.html") ||
		strings.Contains(pathOnly, "/sorrypages/") ||
		strings.HasSuffix(pathOnly, "/homepage.asp") ||
		strings.Contains(pathOnly, "/controller/datarequest")
}

func wave2cHTIsNegativeTitle(title string) bool {
	if title == "" {
		return false
	}
	return wave2cHTRxNotFoundTitle.MatchString(title) ||
		wave2cHTRxMaintTitle.MatchString(title) ||
		wave2cHTRxErrorTitle.MatchString(title) ||
		wave2cHTRxGenericTitle.MatchString(title)
}

func wave2cHTExtractTitleQuick(probe string) string {
	src := probe
	if strings.Contains(src, "<!--") {
		src = stripHtmlCommentsLinearGo(src, false)
	}
	open, ok := findOpenTagLinearDeclHTML(src, "title", nil, 0)
	if !ok {
		return ""
	}
	cStart, _, cOk := findCloseTagLinearDeclHTML(src, "title", open.openEnd)
	if !cOk || cStart < open.openEnd || cStart-open.openEnd > 512 {
		return ""
	}
	return SanitizeSchemaPlainField(stdhtml.UnescapeString(src[open.openEnd:cStart]), 256)
}

func wave2cHTHasNegativeShell(rawHTML, baseURL string) bool {
	if len(rawHTML) == 0 || wave2cHTHasNegativeURL(baseURL) {
		return true
	}
	probe := rawHTML
	if len(probe) > 65536 {
		probe = probe[:65536]
	}
	if indexFoldASCIIExtract(probe, "cf-browser-verification") >= 0 ||
		indexFoldASCIIExtract(probe, "challenge-platform") >= 0 ||
		indexFoldASCIIExtract(probe, "errors.edgesuite.net") >= 0 ||
		indexFoldASCIIExtract(probe, "<title>access denied</title>") >= 0 ||
		indexFoldASCIIExtract(probe, "you don't have permission to access") >= 0 ||
		indexFoldASCIIExtract(probe, "the requested url was rejected") >= 0 ||
		indexFoldASCIIExtract(probe, "attention required! | cloudflare") >= 0 ||
		indexFoldASCIIExtract(probe, "transtats error page") >= 0 ||
		indexFoldASCIIExtract(probe, "must provide webkey") >= 0 ||
		indexFoldASCIIExtract(probe, "webkey not found") >= 0 ||
		indexFoldASCIIExtract(probe, "no aircraft found") >= 0 {
		return true
	}
	if title := wave2cHTExtractTitleQuick(probe); wave2cHTIsNegativeTitle(title) {
		return true
	}
	if len(rawHTML) < 4096 &&
		(indexFoldASCIIExtract(probe, `<div id="root"></div>`) >= 0 ||
			indexFoldASCIIExtract(probe, `<div id="app"></div>`) >= 0 ||
			indexFoldASCIIExtract(probe, `<div id="__next"></div>`) >= 0 ||
			indexFoldASCIIExtract(probe, `<app-root></app-root>`) >= 0) &&
		indexFoldASCIIExtract(probe, "<article") < 0 &&
		indexFoldASCIIExtract(probe, "<table") < 0 &&
		indexFoldASCIIExtract(probe, "<h1") < 0 &&
		indexFoldASCIIExtract(probe, "application/ld+json") < 0 {
		return true
	}
	return false
}

func wave2cHTExtractTableBlock(doc *HTMLDoc) (string, int) {
	if doc == nil {
		return "", 0
	}
	rows := doc.TableRows("table")
	if len(rows) < 2 {
		return "", 0
	}
	headers := rows[0]
	if len(headers) == 0 {
		return "", 0
	}
	cols := len(headers)
	if cols > 6 {
		cols = 6
	}
	cleanHdr := make([]string, cols)
	for i := 0; i < cols; i++ {
		cleanHdr[i] = SanitizeSchemaPlainField(headers[i], 80)
		if cleanHdr[i] == "" {
			cleanHdr[i] = fmt.Sprintf("Col %d", i+1)
		}
	}
	var dataRows [][]string
	for rIdx := 1; rIdx < len(rows) && len(dataRows) < wave2cHTMaxRecords; rIdx++ {
		r := rows[rIdx]
		if len(r) == 0 {
			continue
		}
		dr := make([]string, cols)
		nonEmpty := false
		for c := 0; c < cols; c++ {
			if c < len(r) {
				dr[c] = SanitizeSchemaPlainField(r[c], 140)
				if dr[c] != "" {
					nonEmpty = true
				}
			}
		}
		if nonEmpty {
			dataRows = append(dataRows, dr)
		}
	}
	if len(dataRows) == 0 {
		return "", 0
	}
	return formatDeclarativeGFMTable(cleanHdr, dataRows), len(dataRows)
}

func wave2cHTExtractGenericPortalHTML(rawHTML, baseURL, extractorID, source string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave2cHTMaxHTMLBytes)
	title := SanitizeSchemaPlainField(doc.Text("h1"), 256)
	if title == "" {
		title = SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "og:title"), 256)
	}
	if title == "" {
		title = SanitizeSchemaPlainField(doc.Text("title"), 256)
	}
	if title == "" || wave2cHTIsNegativeTitle(title) {
		return nil
	}
	desc := SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "og:description"), 1000)
	if desc == "" {
		desc = SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "description"), 1000)
	}
	var paras []string
	seen := make(map[string]bool)
	for _, p := range doc.Select("main p, article p, p", 24) {
		txt := SanitizeSchemaPlainField(p.Text(), 900)
		if len(txt) < 20 || seen[txt] {
			continue
		}
		seen[txt] = true
		paras = append(paras, txt)
		if len(paras) >= 10 {
			break
		}
	}
	tableMD, _ := wave2cHTExtractTableBlock(doc)
	if desc == "" && len(paras) == 0 && tableMD == "" {
		return nil
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if desc != "" {
		blocks = append(blocks, desc)
	}
	if tableMD != "" {
		blocks = append(blocks, tableMD)
	}
	if len(paras) > 0 {
		blocks = append(blocks, strings.Join(paras, "\n\n"))
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       []string{baseURL},
		Records: []map[string]any{{
			"source": source,
			"title":  title,
			"url":    baseURL,
		}},
		Total:     wave2cHTIntPtr(1),
		Returned:  wave2cHTIntPtr(1),
		Truncated: wave2cHTBoolPtr(false),
	}
}

func wave2cHTExtractSPAGuardedHTML(rawHTML, baseURL, extractorID, source string) *DeclarativePostFetchResult {
	lower := asciiLowerExtractString(wave2cHTHead(rawHTML, 32768))
	if (strings.Contains(lower, "<app-root") || strings.Contains(lower, `id="app"`) || strings.Contains(lower, `id="root"`)) &&
		!strings.Contains(lower, "<h1") &&
		!strings.Contains(lower, "<table") &&
		!strings.Contains(lower, "application/ld+json") {
		return nil
	}
	return wave2cHTExtractGenericPortalHTML(rawHTML, baseURL, extractorID, source)
}

func wave2cHTExtractDailyMedHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave2cHTMaxHTMLBytes)
	title := SanitizeSchemaPlainField(doc.Text("h1"), 256)
	if title == "" {
		title = SanitizeSchemaPlainField(doc.Text("title"), 256)
	}
	if title == "" || wave2cHTIsNegativeTitle(title) {
		return nil
	}
	setID := wave2cHTExtractQueryParam(baseURL, "setid")
	var bullets []string
	if setID != "" {
		bullets = append(bullets, "- **Set ID**: `"+setID+"`")
	}
	specs := doc.DLMap("dl")
	keys := make([]string, 0, len(specs))
	for k := range specs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if v := SanitizeSchemaPlainField(specs[k], 200); v != "" {
			bullets = append(bullets, "- **"+escapeDeclMarkdownBrackets(k)+"**: "+v)
		}
	}
	var paras []string
	for _, p := range doc.Select("#drug-label p, main p, .drug-label-sections p, p", 14) {
		if txt := SanitizeSchemaPlainField(p.Text(), 900); len(txt) >= 20 {
			paras = append(paras, txt)
		}
	}
	if len(bullets) == 0 && len(paras) == 0 {
		return nil
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if len(paras) > 0 {
		blocks = append(blocks, strings.Join(paras, "\n\n"))
	}
	rec := map[string]any{
		"source": "dailymed",
		"title":  title,
		"url":    baseURL,
	}
	if setID != "" {
		rec["setid"] = setID
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       []string{baseURL},
		Records:     []map[string]any{rec},
		Total:       wave2cHTIntPtr(1),
		Returned:    wave2cHTIntPtr(1),
		Truncated:   wave2cHTBoolPtr(false),
	}
}

func wave2cHTExtractMedlinePlusHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave2cHTMaxHTMLBytes)
	title := SanitizeSchemaPlainField(doc.Text("h1"), 256)
	if title == "" {
		title = SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "og:title"), 256)
	}
	if title == "" {
		title = SanitizeSchemaPlainField(doc.Text("title"), 256)
	}
	if title == "" || wave2cHTIsNegativeTitle(title) {
		return nil
	}
	desc := SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "description"), 1000)
	var paras []string
	seen := make(map[string]bool)
	for _, sel := range []string{"#topic-summary p", "article p, main p", "p"} {
		for _, p := range doc.Select(sel, 18) {
			txt := SanitizeSchemaPlainField(p.Text(), 900)
			if len(txt) < 20 || seen[txt] {
				continue
			}
			seen[txt] = true
			paras = append(paras, txt)
			if len(paras) >= 10 {
				break
			}
		}
		if len(paras) > 0 {
			break
		}
	}
	if desc == "" && len(paras) == 0 {
		return nil
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if desc != "" {
		blocks = append(blocks, desc)
	}
	if len(paras) > 0 {
		blocks = append(blocks, strings.Join(paras, "\n\n"))
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       []string{baseURL},
		Records: []map[string]any{{
			"source": "medlineplus",
			"title":  title,
			"url":    baseURL,
		}},
		Total:     wave2cHTIntPtr(1),
		Returned:  wave2cHTIntPtr(1),
		Truncated: wave2cHTBoolPtr(false),
	}
}

func wave2cHTExtractCDCWonderHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if strings.Contains(strings.ToLower(baseURL), "/controller/datarequest") {
		return nil
	}
	return wave2cHTExtractSPAGuardedHTML(rawHTML, baseURL, extractorID, "cdc-wonder-healthdata")
}

func wave2cHTExtractFMCSASaferHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	lower := asciiLowerExtractString(wave2cHTHead(rawHTML, 32768))
	if strings.Contains(lower, "no records matching") || strings.Contains(lower, "record not found") {
		return nil
	}
	doc := ParseHTMLDoc(rawHTML, wave2cHTMaxHTMLBytes)
	fields := make(map[string]string)
	targetKeys := []string{
		"Entity Type",
		"USDOT Status",
		"USDOT Number",
		"Operating Authority Status",
		"MC/MX/FF Number(s)",
		"Legal Name",
		"DBA Name",
		"Physical Address",
		"Phone",
		"Power Units",
		"Drivers",
		"Out of Service Date",
		"MCS-150 Form Date",
	}
	for _, tbl := range doc.Select("table", 20) {
		rows := tbl.TableRows()
		for _, row := range rows {
			for i := 0; i+1 < len(row); i++ {
				k := strings.TrimSuffix(strings.TrimSpace(row[i]), ":")
				v := SanitizeSchemaPlainField(row[i+1], 240)
				if k == "" || v == "" {
					continue
				}
				for _, tk := range targetKeys {
					if strings.EqualFold(k, tk) {
						if _, exists := fields[tk]; !exists {
							fields[tk] = v
						}
					}
				}
			}
		}
	}

	legal := fields["Legal Name"]
	dot := fields["USDOT Number"]
	if dot != "" && !wave2cHTRxUSDOT.MatchString(dot) {
		dot = wave2cHTExtractQueryParam(baseURL, "query_string")
		if !wave2cHTRxUSDOT.MatchString(dot) {
			dot = ""
		}
	}
	if legal == "" && dot == "" {
		return nil
	}
	title := wave2cHTFirstNonEmpty(legal, "USDOT "+dot)
	if legal != "" && dot != "" {
		title = fmt.Sprintf("%s (USDOT %s)", legal, dot)
	}

	var bullets []string
	rec := map[string]any{
		"source": "fmcsa-safer",
		"url":    baseURL,
	}
	if dot != "" {
		rec["dotNumber"] = dot
		bullets = append(bullets, "- **USDOT Number**: `"+dot+"`")
	}
	if legal != "" {
		rec["legalName"] = legal
	}
	for _, tk := range targetKeys {
		if tk == "USDOT Number" || tk == "Legal Name" {
			continue
		}
		if v := fields[tk]; v != "" {
			bullets = append(bullets, "- **"+tk+"**: "+v)
			switch tk {
			case "DBA Name":
				rec["dbaName"] = v
			case "Entity Type":
				rec["entityType"] = v
			case "USDOT Status":
				rec["usdotStatus"] = v
			case "Operating Authority Status":
				rec["operatingAuthorityStatus"] = v
			case "Physical Address":
				rec["physicalAddress"] = v
			case "Phone":
				rec["phone"] = v
			case "Power Units":
				rec["powerUnits"] = v
			case "Drivers":
				rec["drivers"] = v
			case "Out of Service Date":
				if norm := wave2cHTNormalizeDate(v); norm != "" {
					rec["outOfServiceDate"] = norm
				}
			}
		}
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + strings.Join(bullets, "\n"),
		Links:       []string{baseURL},
		Records:     []map[string]any{rec},
		Total:       wave2cHTIntPtr(1),
		Returned:    wave2cHTIntPtr(1),
		Truncated:   wave2cHTBoolPtr(false),
	}
}

func wave2cHTExtractFAARegistryHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave2cHTMaxHTMLBytes)
	fields := make(map[string]string)
	for _, td := range doc.Select("td[data-label], th[data-label]", 80) {
		lbl := strings.TrimSpace(td.AttrOrEmpty("data-label"))
		val := SanitizeSchemaPlainField(td.Text(), 240)
		if lbl != "" && val != "" {
			if _, exists := fields[lbl]; !exists {
				fields[lbl] = val
			}
		}
	}
	if len(fields) == 0 {
		return nil
	}

	nNumber := wave2cHTExtractQueryParam(baseURL, "NNumberTxt")
	if nNumber != "" {
		nNumber = strings.ToUpper(nNumber)
		if !strings.HasPrefix(nNumber, "N") {
			nNumber = "N" + nNumber
		}
		if !wave2cHTRxNNumber.MatchString(nNumber) {
			nNumber = ""
		}
	}
	serial := fields["Serial Number"]
	mfr := fields["Manufacturer Name"]
	model := fields["Model"]
	if serial == "" && mfr == "" && model == "" {
		return nil
	}
	title := strings.TrimSpace(strings.Join([]string{mfr, model}, " "))
	if title == "" {
		title = "FAA Aircraft Registration"
	}
	if nNumber != "" {
		title = nNumber + " — " + title
	}

	rec := map[string]any{
		"source": "faa-registry",
		"url":    baseURL,
	}
	var bullets []string
	if nNumber != "" {
		rec["nNumber"] = nNumber
		bullets = append(bullets, "- **N-Number**: `"+nNumber+"`")
	}
	orderedLabels := []string{
		"Serial Number",
		"Status",
		"Manufacturer Name",
		"Model",
		"Mfr Year",
		"Aircraft Type",
		"Engine Type",
		"Type Registration",
		"Name",
		"City",
		"State",
		"Mode S Code (Base 16 / Hex)",
		"Certificate Issue Date",
		"Expiration Date",
	}
	for _, lbl := range orderedLabels {
		v := fields[lbl]
		if v == "" || strings.EqualFold(v, "None") {
			continue
		}
		bullets = append(bullets, "- **"+escapeDeclMarkdownBrackets(lbl)+"**: "+v)
		switch lbl {
		case "Serial Number":
			rec["serialNumber"] = v
		case "Status":
			rec["status"] = v
		case "Manufacturer Name":
			rec["manufacturer"] = v
		case "Model":
			rec["model"] = v
		case "Mfr Year":
			if yr, okY := wave2cHTValidateYear(v); okY {
				rec["mfrYear"] = yr
			}
		case "Aircraft Type":
			rec["aircraftType"] = v
		case "Engine Type":
			rec["engineType"] = v
		case "Name":
			rec["registrantName"] = v
		case "Mode S Code (Base 16 / Hex)":
			rec["modeSHex"] = v
		case "Certificate Issue Date":
			if d := wave2cHTNormalizeDate(v); d != "" {
				rec["issueDate"] = d
			}
		case "Expiration Date":
			if d := wave2cHTNormalizeDate(v); d != "" {
				rec["expirationDate"] = d
			}
		}
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + strings.Join(bullets, "\n"),
		Links:       []string{baseURL},
		Records:     []map[string]any{rec},
		Total:       wave2cHTIntPtr(1),
		Returned:    wave2cHTIntPtr(1),
		Truncated:   wave2cHTBoolPtr(false),
	}
}

func wave2cHTExtractBTSTranstatsHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	metaDesc := strings.ToLower(extractMetaContentDeclHTML(rawHTML, "description"))
	if strings.Contains(metaDesc, "transtats error page") {
		return nil
	}
	return wave2cHTExtractGenericPortalHTML(rawHTML, baseURL, extractorID, "bts-transtats")
}

func wave2cHTExtractTransitlandHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	lower := asciiLowerExtractString(wave2cHTHead(rawHTML, 32768))
	if strings.Contains(lower, "feed not found") {
		return nil
	}
	return wave2cHTExtractSPAGuardedHTML(rawHTML, baseURL, extractorID, "transitland-gtfs")
}

// ── #120 Auto Dealer Inventory (Dealer.com / Dealer Inspire / DealerOn JSON-LD + DOM) ────────────

type wave2cHTDealerVehicle struct {
	Title    string
	VIN      string
	Stock    string
	Year     int
	Make     string
	Model    string
	Price    float64
	Currency string
	Mileage  int
	Color    string
	Avail    string
	URL      string
	Dealer   string
}

func wave2cHTExtractAutoDealerHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	var vehicles []wave2cHTDealerVehicle
	seenKey := make(map[string]bool)
	dealerName := ""

	addVehicle := func(v wave2cHTDealerVehicle) {
		if len(vehicles) >= wave2cHTMaxRecords {
			return
		}
		v.Title = SanitizeSchemaPlainField(v.Title, 200)
		v.VIN = wave2cHTValidateVIN(v.VIN)
		v.Stock = SanitizeSchemaPlainField(v.Stock, 64)
		v.Make = SanitizeSchemaPlainField(v.Make, 80)
		v.Model = SanitizeSchemaPlainField(v.Model, 100)
		v.Color = SanitizeSchemaPlainField(v.Color, 64)
		v.URL = SanitizeSchemaHTTPSURL(v.URL, baseURL)
		if v.Title == "" && (v.Make == "" || v.Model == "") {
			return
		}
		if v.Title == "" {
			if v.Year > 0 {
				v.Title = fmt.Sprintf("%d %s %s", v.Year, v.Make, v.Model)
			} else {
				v.Title = v.Make + " " + v.Model
			}
		}
		if v.Year == 0 {
			if m := wave2cHTRxYearPrefix.FindStringSubmatch(v.Title); len(m) == 2 {
				if yr, ok := wave2cHTValidateYear(m[1]); ok {
					v.Year = yr
				}
			}
		}
		dedupe := wave2cHTFirstNonEmpty(v.VIN, v.URL, v.Title+"|"+v.Stock)
		if seenKey[dedupe] {
			return
		}
		seenKey[dedupe] = true
		vehicles = append(vehicles, v)
	}

	parseVehicleMap := func(m map[string]any) {
		if m == nil {
			return
		}
		var v wave2cHTDealerVehicle
		v.Title = wave2cHTFirstNonEmpty(wave2cHTPlain(m["name"], 200), wave2cHTPlain(m["headline"], 200))
		v.VIN = jsonScalarToString(m["vehicleIdentificationNumber"])
		if v.VIN == "" {
			v.VIN = jsonScalarToString(m["vin"])
		}
		v.Stock = wave2cHTFirstNonEmpty(wave2cHTPlain(m["sku"], 64), wave2cHTPlain(m["stockNumber"], 64))
		if yr, okY := wave2cHTValidateYear(wave2cHTFirstNonEmpty(jsonScalarToString(m["vehicleModelDate"]), jsonScalarToString(m["modelDate"]), jsonScalarToString(m["year"]))); okY {
			v.Year = yr
		}
		switch br := m["brand"].(type) {
		case map[string]any:
			v.Make = wave2cHTPlain(br["name"], 80)
		case string:
			v.Make = wave2cHTPlain(br, 80)
		}
		if v.Make == "" {
			v.Make = wave2cHTPlain(m["make"], 80)
		}
		switch md := m["model"].(type) {
		case map[string]any:
			v.Model = wave2cHTPlain(md["name"], 100)
		case string:
			v.Model = wave2cHTPlain(md, 100)
		}
		v.Color = wave2cHTFirstNonEmpty(wave2cHTPlain(m["color"], 64), wave2cHTPlain(m["exteriorColor"], 64))
		v.URL = jsonScalarToString(m["url"])
		if odo, okO := m["mileageFromOdometer"].(map[string]any); okO {
			if f, okF := wave2cHTParseFloat(odo["value"]); okF && f >= 0 && f < 2_000_000 {
				v.Mileage = int(math.Round(f))
			}
		} else if f, okF := wave2cHTParseFloat(m["mileage"]); okF && f >= 0 && f < 2_000_000 {
			v.Mileage = int(math.Round(f))
		}
		if off, okOff := m["offers"].(map[string]any); okOff {
			if p, okP := wave2cHTParseFloat(off["price"]); okP && p > 0 && p < 10_000_000 {
				v.Price = p
				v.Currency = wave2cHTFirstNonEmpty(wave2cHTPlain(off["priceCurrency"], 8), "USD")
			}
			v.Avail = wave2cHTPlain(off["availability"], 64)
			if seller, okS := off["seller"].(map[string]any); okS && dealerName == "" {
				dealerName = wave2cHTPlain(seller["name"], 160)
			}
		} else if p, okP := wave2cHTParseFloat(m["price"]); okP && p > 0 && p < 10_000_000 {
			v.Price = p
			v.Currency = "USD"
		}
		if v.VIN != "" || v.Price > 0 || (v.Make != "" && v.Model != "") {
			addVehicle(v)
		}
	}

	hasCarOrVehicleType := func(m map[string]any) bool {
		tVal := m["@type"]
		checkStr := func(s string) bool {
			ls := strings.ToLower(strings.TrimSpace(s))
			return ls == "car" || ls == "vehicle" || ls == "motorizedbicycle" || ls == "product"
		}
		switch tv := tVal.(type) {
		case string:
			return checkStr(tv)
		case []any:
			for _, el := range tv {
				if s, okS := el.(string); okS && checkStr(s) {
					return true
				}
			}
		}
		return false
	}

	// 1. JSON-LD extraction (CollectionPage -> about.offers.itemOffered[], ItemList -> itemListElement[], or direct Car/Vehicle)
	for _, ld := range extractJSONLDObjectsDeclHTML(rawHTML, 32) {
		if hasCarOrVehicleType(ld) {
			parseVehicleMap(ld)
			continue
		}
		if dt, _ := ld["@type"].(string); strings.EqualFold(dt, "AutoDealer") && dealerName == "" {
			dealerName = wave2cHTPlain(ld["name"], 160)
		}
		if about, okA := ld["about"].(map[string]any); okA {
			if dealerName == "" {
				dealerName = wave2cHTPlain(about["name"], 160)
			}
			if off, okO := about["offers"].(map[string]any); okO {
				if items, okI := off["itemOffered"].([]any); okI {
					for _, it := range items {
						if im, okIM := it.(map[string]any); okIM {
							parseVehicleMap(im)
						}
					}
				}
			}
		}
		if ile, okIL := ld["itemListElement"].([]any); okIL {
			for _, el := range ile {
				if em, okEM := el.(map[string]any); okEM {
					if itemMap, okIt := em["item"].(map[string]any); okIt {
						parseVehicleMap(itemMap)
					} else {
						parseVehicleMap(em)
					}
				}
			}
		}
	}

	// 2. Dealer.com / Dealer Inspire / DealerOn DOM card fallback when JSON-LD yielded < 1 item
	var doc *HTMLDoc
	if len(vehicles) == 0 {
		doc = ParseHTMLDoc(rawHTML, wave2cHTMaxHTMLBytes)
		for _, card := range doc.Select(".vehicle-card, .srp-vehicle-item, .inventory-listing, [data-vin]", 40) {
			if len(vehicles) >= wave2cHTMaxRecords {
				break
			}
			vin := wave2cHTFirstNonEmpty(card.AttrOrEmpty("data-vin"), card.AttrOrEmpty("data-vehicle-vin"))
			vTitle := SanitizeSchemaPlainField(card.Text(".vehicle-card-title, .vehicle-title, h2, h3"), 200)
			vMake := card.AttrOrEmpty("data-make")
			vModel := card.AttrOrEmpty("data-model")
			yr, _ := wave2cHTValidateYear(card.AttrOrEmpty("data-year"))
			price, _ := wave2cHTParseFloat(wave2cHTFirstNonEmpty(card.AttrOrEmpty("data-price"), card.Text(".vehicle-price, .price-value, .primary-price")))
			vURL := card.AttrOf("a", "href")
			if vin != "" || price > 0 || (vMake != "" && vModel != "") {
				addVehicle(wave2cHTDealerVehicle{
					Title:    vTitle,
					VIN:      vin,
					Year:     yr,
					Make:     vMake,
					Model:    vModel,
					Price:    price,
					Currency: "USD",
					URL:      vURL,
				})
			}
		}
	}

	if len(vehicles) == 0 {
		return nil
	}

	pageTitle := wave2cHTExtractTitleQuick(rawHTML)
	if pageTitle == "" || wave2cHTIsNegativeTitle(pageTitle) {
		if doc == nil {
			doc = ParseHTMLDoc(rawHTML, wave2cHTMaxHTMLBytes)
		}
		pageTitle = SanitizeSchemaPlainField(doc.Text("title"), 200)
		if pageTitle == "" || wave2cHTIsNegativeTitle(pageTitle) {
			pageTitle = SanitizeSchemaPlainField(doc.Text("h1"), 200)
		}
	}
	if pageTitle == "" || wave2cHTIsNegativeTitle(pageTitle) {
		pageTitle = wave2cHTFirstNonEmpty(dealerName, vehicles[0].Title)
	}

	var recs []map[string]any
	var rows [][]string
	var links []string
	seenLinks := make(map[string]bool)
	for _, v := range vehicles {
		rec := map[string]any{
			"source": "auto-dealer-inventory",
			"title":  v.Title,
		}
		if v.VIN != "" {
			rec["vin"] = v.VIN
		}
		if v.Stock != "" {
			rec["stockNumber"] = v.Stock
		}
		if v.Year > 0 {
			rec["year"] = v.Year
		}
		if v.Make != "" {
			rec["make"] = v.Make
		}
		if v.Model != "" {
			rec["model"] = v.Model
		}
		if v.Price > 0 {
			rec["price"] = math.Round(v.Price*100) / 100
			rec["currency"] = wave2cHTFirstNonEmpty(v.Currency, "USD")
		}
		if v.Mileage > 0 {
			rec["mileage"] = v.Mileage
		}
		if v.Color != "" {
			rec["color"] = v.Color
		}
		if v.URL != "" {
			rec["url"] = v.URL
			if !seenLinks[v.URL] {
				seenLinks[v.URL] = true
				links = append(links, v.URL)
			}
		}
		recs = append(recs, rec)
		priceStr := "-"
		if v.Price > 0 {
			priceStr = fmt.Sprintf("$%.0f", v.Price)
		}
		rows = append(rows, []string{
			v.Title,
			wave2cHTFirstNonEmpty(v.VIN, v.Stock, "-"),
			priceStr,
			wave2cHTFirstNonEmpty(v.Color, "-"),
		})
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(pageTitle))
	if dealerName != "" {
		blocks = append(blocks, "- **Dealer**: "+dealerName)
	} else if wave2cHTRxDDCJsonAssign.MatchString(wave2cHTHead(rawHTML, 32768)) {
		blocks = append(blocks, "- **Platform**: Dealer.com Inventory")
	}
	if len(recs) == 1 {
		v0 := vehicles[0]
		var bullets []string
		if v0.Title != "" && !strings.EqualFold(v0.Title, pageTitle) {
			bullets = append(bullets, "- **Vehicle**: "+v0.Title)
		}
		if v0.VIN != "" {
			bullets = append(bullets, "- **VIN**: `"+v0.VIN+"`")
		}
		if v0.Stock != "" {
			bullets = append(bullets, "- **Stock #**: `"+v0.Stock+"`")
		}
		if v0.Price > 0 {
			bullets = append(bullets, fmt.Sprintf("- **Price**: $%.0f", v0.Price))
		}
		if v0.Mileage > 0 {
			bullets = append(bullets, fmt.Sprintf("- **Mileage**: %d mi", v0.Mileage))
		}
		if v0.Color != "" {
			bullets = append(bullets, "- **Color**: "+v0.Color)
		}
		if len(bullets) > 0 {
			blocks = append(blocks, strings.Join(bullets, "\n"))
		}
	} else {
		blocks = append(blocks, "## Inventory\n\n"+formatDeclarativeGFMTable([]string{"Vehicle", "VIN / Stock", "Price", "Color"}, rows))
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       pageTitle,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     recs,
		Total:       wave2cHTIntPtr(len(recs)),
		Returned:    wave2cHTIntPtr(len(recs)),
		Truncated:   wave2cHTBoolPtr(false),
	}
}

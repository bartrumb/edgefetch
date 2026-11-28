package extract

import (
	"bytes"
	"encoding/json"
	"fmt"
	stdhtml "html"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	wave2cIpArchivesMaxRecords   = 25
	wave2cIpArchivesMaxJSONBytes = 4 * 1024 * 1024
	wave2cIpArchivesMaxHTMLBytes = 512 * 1024
)

var (
	wave2cIpRxNotFoundTitle = newLazyRegexp(`(?i)(?:^|\b)(?:404|page\s+not\s+found|not\s+found|error\s*404|we\s+couldn'?t\s+find\s+that\s+page|access\s+denied|request\s+rejected|missing\s+key|invalid\s+(?:api\s+)?key|attention\s+required|just\s+a\s+moment|smithsonian\s+request\s+verification|human\s+verification)(?:\b|$)`)
	wave2cIpRxMaintTitle    = newLazyRegexp(`(?i)(?:scheduled\s+maintenance|temporarily\s+unavailable|service\s+unavailable|site\s+maintenance|under\s+maintenance|503\s+service)`)
	wave2cIpRxErrorTitle    = newLazyRegexp(`(?i)^(?:(?:(?:403|404|500|502|503)\s+)?(?:internal\s+)?server\s+error|application\s+error|system\s+error|unexpected\s+error|error\s+page|(?:403|404|500|502|503|http\s+\d{3})\s+error|error\s+(?:403|404|500|502|503)|error)(?:\s*[|\-\x{2013}\x{2014}:]\s*.*)?$|^.*(?:\s*[|\-\x{2013}\x{2014}:]\s*error)$`)
	wave2cIpRxGenericTitle  = newLazyRegexp(`(?i)^(?:loading\.{0,3}|home|welcome|search|copyright\s+public\s+records\s+system|national\s+archives\s+nextgen\s+catalog|uspto|patent\s+public\s+search|dpla)$`)
	wave2cIpRxISODate       = newLazyRegexp(`^\d{4}-(?:0[1-9]|1[0-2])-(?:0[1-9]|[12]\d|3[01])(?:$|T\d{2}:\d{2}(?::\d{2})?(?:\.\d+)?(?:Z|[+-]\d{2}:?\d{2})?$| \d{2}:\d{2}(?::\d{2})?)`)
	wave2cIpRxYearMonth     = newLazyRegexp(`^(\d{4})-(0[1-9]|1[0-2])$`)
	wave2cIpRxYearOnly      = newLazyRegexp(`^(1[6-9]\d{2}|20\d{2}|2100)$`)
	wave2cIpRxSlashDate     = newLazyRegexp(`^(\d{1,2})/(\d{1,2})/(\d{4})$`)
	wave2cIpRxCompactYMD    = newLazyRegexp(`^(\d{4})(\d{2})(\d{2})$`)
	wave2cIpRxMonthTextDate = newLazyRegexp(`(?i)^([A-Za-z]{3,9})\.?\s+(\d{1,2}),\s*(\d{4})$`)
	wave2cIpRxDigits        = newLazyRegexp(`^\d{1,16}$`)
	wave2cIpRxISBN10        = newLazyRegexp(`^\d{9}[\dX]$`)
	wave2cIpRxISBN13        = newLazyRegexp(`^(?:978|979)\d{10}$`)
	wave2cIpRxISSN          = newLazyRegexp(`^\d{4}-?\d{3}[\dX]$`)
	wave2cIpRxLCCN          = newLazyRegexp(`^[a-z]{0,3}\d{6,12}(?:-\d+)?$`)
	wave2cIpRxPatentNum     = newLazyRegexp(`^(?:[A-Z]{2})?\d{4,12}[A-Z0-9]{0,4}$`)
	wave2cIpRxTSDRSerial    = newLazyRegexp(`^\d{6,10}$`)
	wave2cIpRxTSDRReg       = newLazyRegexp(`^\d{5,9}$`)
	wave2cIpRxCopyrightNum  = newLazyRegexp(`^(?:[A-Z]{1,4}\d{4,12}|V\d+D\d+(?:P\d+)?)$`)
)

// IsWave2cIpArchivesJSONMode reports whether mode is handled by Group C IP, Archives & Culture JSON formatters.
func IsWave2cIpArchivesJSONMode(mode string) bool {
	switch mode {
	case "uspto_patentsview_json",
		"uspto_tsdr_json",
		"copyright_office_json",
		"loc_gov_json",
		"chronicling_america_json",
		"national_archives_json",
		"dpla_json",
		"smithsonian_open_access_json",
		"hathitrust_json":
		return true
	default:
		return false
	}
}

// FormatWave2cIpArchivesJSONDoc formats a Group C JSON twin payload into a DeclarativeFormattedDoc.
func FormatWave2cIpArchivesJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave2cIpArchivesJSONMode(mode) {
		return nil, false
	}
	if len(raw) == 0 || len(raw) > wave2cIpArchivesMaxJSONBytes {
		return nil, false
	}
	trimmedBytes := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf")))
	if len(trimmedBytes) == 0 || (trimmedBytes[0] != '{' && trimmedBytes[0] != '[') {
		return nil, false
	}
	if mode == "loc_gov_json" || mode == "chronicling_america_json" {
		doc, handled := wave2cIpFormatLocOrChroniclingSlim(mode, trimmedBytes, origURL)
		if !handled || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
			return nil, false
		}
		return wave2cIpFinalizeDoc(doc), true
	}
	parsed, ok := decodeJSONWithNumbers(trimmedBytes)
	if !ok || parsed == nil {
		return nil, false
	}
	var doc *DeclarativeFormattedDoc
	var handled bool
	switch mode {
	case "uspto_patentsview_json":
		doc, handled = wave2cIpFormatPatentsViewJSON(parsed, params, origURL)
	case "uspto_tsdr_json":
		doc, handled = wave2cIpFormatTsdrJSON(parsed, params, origURL)
	case "copyright_office_json":
		doc, handled = wave2cIpFormatCopyrightOfficeJSON(parsed, origURL)
	case "national_archives_json":
		doc, handled = wave2cIpFormatNationalArchivesJSON(parsed, origURL)
	case "dpla_json":
		doc, handled = wave2cIpFormatDplaJSON(parsed, origURL)
	case "smithsonian_open_access_json":
		doc, handled = wave2cIpFormatSmithsonianJSON(parsed, origURL)
	case "hathitrust_json":
		doc, handled = wave2cIpFormatHathiTrustJSON(parsed, origURL)
	}
	if !handled || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return wave2cIpFinalizeDoc(doc), true
}

// FormatWave2cIpArchivesJSONMode formats a Group C JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave2cIpArchivesJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave2cIpArchivesJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// IsWave2cIpArchivesHTMLMode reports whether mode is handled by Group C IP, Archives & Culture HTML extractors.
func IsWave2cIpArchivesHTMLMode(mode string) bool {
	switch mode {
	case "uspto_patentsview_html",
		"uspto_tsdr_html",
		"uspto_ppubs_html",
		"copyright_office_html",
		"loc_gov_html",
		"chronicling_america_html",
		"national_archives_html",
		"dpla_html",
		"smithsonian_open_access_html":
		return true
	default:
		return false
	}
}

// RunWave2cIpArchivesHTMLMode executes a Group C HTML fallback extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunWave2cIpArchivesHTMLMode(mode string, rawHTML string, baseURL string) (string, bool) {
	if !IsWave2cIpArchivesHTMLMode(mode) || strings.TrimSpace(rawHTML) == "" {
		return "", false
	}
	trimmedBase := strings.TrimSpace(baseURL)
	u, err := url.Parse(trimmedBase)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		return "", false
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	rawParts := splitNonEmptyEscapedSegments(u.EscapedPath())
	decodedParts := make([]string, len(rawParts))
	for i, rp := range rawParts {
		if dec, dErr := url.PathUnescape(rp); dErr == nil {
			decodedParts[i] = dec
		} else {
			decodedParts[i] = rp
		}
	}
	ctx := &htmlExtractContextDeclHTML{
		u:       u,
		baseURL: trimmedBase,
		host:    host,
		path:    u.Path,
		parts:   decodedParts,
		rawHTML: rawHTML,
	}
	res := wave2cIpArchivesRunHTML(mode, ctx, wave2cIpDefaultExtractorIDForHTMLMode(mode))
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

func wave2cIpArchivesRunHTML(mode string, ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	if !IsWave2cIpArchivesHTMLMode(mode) || ctx == nil || ctx.rawHTML == "" || strings.IndexByte(ctx.rawHTML, '>') < 0 {
		return nil
	}
	if wave2cIpHasNegativeShell(ctx.rawHTML, ctx.baseURL) {
		return nil
	}
	if extractorID == "" {
		extractorID = wave2cIpDefaultExtractorIDForHTMLMode(mode)
	}
	switch mode {
	case "uspto_tsdr_html":
		return wave2cIpExtractTsdrHTML(ctx.rawHTML, ctx.baseURL, extractorID)
	case "uspto_ppubs_html":
		return wave2cIpExtractPpubsHTML(ctx.rawHTML, ctx.baseURL, extractorID)
	case "uspto_patentsview_html":
		return wave2cIpExtractSpaGuardedGovHTML(ctx.rawHTML, ctx.baseURL, extractorID, "uspto-patentsview")
	case "copyright_office_html":
		return wave2cIpExtractSpaGuardedGovHTML(ctx.rawHTML, ctx.baseURL, extractorID, "copyright-office")
	case "loc_gov_html":
		return wave2cIpExtractSpaGuardedGovHTML(ctx.rawHTML, ctx.baseURL, extractorID, "loc-gov")
	case "chronicling_america_html":
		return wave2cIpExtractSpaGuardedGovHTML(ctx.rawHTML, ctx.baseURL, extractorID, "chronicling-america")
	case "national_archives_html":
		return wave2cIpExtractSpaGuardedGovHTML(ctx.rawHTML, ctx.baseURL, extractorID, "national-archives")
	case "dpla_html":
		return wave2cIpExtractSpaGuardedGovHTML(ctx.rawHTML, ctx.baseURL, extractorID, "dpla")
	case "smithsonian_open_access_html":
		return wave2cIpExtractSpaGuardedGovHTML(ctx.rawHTML, ctx.baseURL, extractorID, "smithsonian-open-access")
	default:
		return nil
	}
}

func wave2cIpDefaultExtractorIDForHTMLMode(mode string) string {
	switch mode {
	case "uspto_patentsview_html":
		return "uspto-patentsview"
	case "uspto_tsdr_html":
		return "uspto-tsdr"
	case "uspto_ppubs_html":
		return "uspto-ppubs"
	case "copyright_office_html":
		return "copyright-office"
	case "loc_gov_html":
		return "loc-gov"
	case "chronicling_america_html":
		return "chronicling-america"
	case "national_archives_html":
		return "national-archives"
	case "dpla_html":
		return "dpla"
	case "smithsonian_open_access_html":
		return "smithsonian-open-access"
	default:
		return ""
	}
}

// ── Common Sanitizers & Rule 4 Validators ─────────────────────────────────────────────────────────

func wave2cIpIntPtr(n int) *int {
	v := n
	return &v
}

func wave2cIpBoolPtr(b bool) *bool {
	v := b
	return &v
}

func wave2cIpPlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(jsonScalarToString(v), maxLen)
}

func wave2cIpFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func wave2cIpParseInt(v any) (int, bool) {
	if f, ok := jsonValueToFloat(v); ok {
		return int(f), true
	}
	s := strings.TrimSpace(jsonScalarToString(v))
	if s == "" {
		return 0, false
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, false
	}
	return n, true
}

func wave2cIpNormalizeDate(raw string) string {
	s := SanitizeSchemaPlainField(raw, 64)
	if s == "" {
		return ""
	}
	if wave2cIpRxISODate.MatchString(s) {
		day := s[:10]
		if day == "0001-01-01" || day == "9999-12-31" {
			return ""
		}
		if _, err := time.Parse("2006-01-02", day); err == nil {
			return day
		}
		return ""
	}
	if m := wave2cIpRxSlashDate.FindStringSubmatch(s); len(m) == 4 {
		mo, _ := strconv.Atoi(m[1])
		dy, _ := strconv.Atoi(m[2])
		yr, _ := strconv.Atoi(m[3])
		if yr >= 1600 && yr <= 2100 && mo >= 1 && mo <= 12 && dy >= 1 && dy <= 31 {
			cand := fmt.Sprintf("%04d-%02d-%02d", yr, mo, dy)
			if _, err := time.Parse("2006-01-02", cand); err == nil {
				return cand
			}
		}
		return ""
	}
	if m := wave2cIpRxCompactYMD.FindStringSubmatch(s); len(m) == 4 {
		yr, _ := strconv.Atoi(m[1])
		mo, _ := strconv.Atoi(m[2])
		dy, _ := strconv.Atoi(m[3])
		if yr >= 1600 && yr <= 2100 && mo >= 1 && mo <= 12 && dy >= 1 && dy <= 31 {
			cand := fmt.Sprintf("%04d-%02d-%02d", yr, mo, dy)
			if _, err := time.Parse("2006-01-02", cand); err == nil {
				return cand
			}
		}
		return ""
	}
	if m := wave2cIpRxMonthTextDate.FindStringSubmatch(s); len(m) == 4 {
		mo := wave2cIpMonthNameToInt(m[1])
		dy, _ := strconv.Atoi(m[2])
		yr, _ := strconv.Atoi(m[3])
		if mo > 0 && yr >= 1600 && yr <= 2100 && dy >= 1 && dy <= 31 {
			cand := fmt.Sprintf("%04d-%02d-%02d", yr, mo, dy)
			if _, err := time.Parse("2006-01-02", cand); err == nil {
				return cand
			}
		}
		return ""
	}
	if wave2cIpRxYearMonth.MatchString(s) {
		return s
	}
	if wave2cIpRxYearOnly.MatchString(s) {
		return s
	}
	return ""
}

func wave2cIpMonthNameToInt(name string) int {
	switch strings.ToLower(strings.TrimSuffix(strings.TrimSpace(name), ".")) {
	case "jan", "january":
		return 1
	case "feb", "february":
		return 2
	case "mar", "march":
		return 3
	case "apr", "april":
		return 4
	case "may":
		return 5
	case "jun", "june":
		return 6
	case "jul", "july":
		return 7
	case "aug", "august":
		return 8
	case "sep", "sept", "september":
		return 9
	case "oct", "october":
		return 10
	case "nov", "november":
		return 11
	case "dec", "december":
		return 12
	default:
		return 0
	}
}

func wave2cIpValidateISBN(raw string) string {
	s := strings.ToUpper(strings.NewReplacer("-", "", " ", "").Replace(SanitizeSchemaPlainField(raw, 32)))
	if wave2cIpRxISBN13.MatchString(s) || wave2cIpRxISBN10.MatchString(s) {
		return s
	}
	return ""
}

func wave2cIpValidateISSN(raw string) string {
	s := strings.ToUpper(strings.TrimSpace(SanitizeSchemaPlainField(raw, 24)))
	if !wave2cIpRxISSN.MatchString(s) {
		return ""
	}
	digits := strings.ReplaceAll(s, "-", "")
	if len(digits) == 8 {
		return digits[:4] + "-" + digits[4:]
	}
	return ""
}

func wave2cIpValidateLCCN(raw string) string {
	s := strings.ToLower(strings.ReplaceAll(SanitizeSchemaPlainField(raw, 32), " ", ""))
	if wave2cIpRxLCCN.MatchString(s) {
		return s
	}
	return ""
}

func wave2cIpValidateOCLC(raw string) string {
	s := strings.TrimSpace(SanitizeSchemaPlainField(raw, 24))
	if wave2cIpRxDigits.MatchString(s) && len(s) <= 12 {
		return s
	}
	return ""
}

func wave2cIpValidatePatentNum(raw string) string {
	s := strings.ToUpper(strings.NewReplacer(",", "", " ", "", "-", "").Replace(SanitizeSchemaPlainField(raw, 32)))
	if wave2cIpRxPatentNum.MatchString(s) {
		return s
	}
	return ""
}

func wave2cIpValidateTSDRSerial(raw string) string {
	s := strings.TrimSpace(SanitizeSchemaPlainField(raw, 24))
	if wave2cIpRxTSDRSerial.MatchString(s) {
		return s
	}
	return ""
}

func wave2cIpValidateTSDRReg(raw string) string {
	s := strings.TrimSpace(SanitizeSchemaPlainField(raw, 24))
	if wave2cIpRxTSDRReg.MatchString(s) {
		return s
	}
	return ""
}

func wave2cIpValidateCopyrightNum(raw string) string {
	s := strings.ToUpper(strings.ReplaceAll(SanitizeSchemaPlainField(raw, 32), " ", ""))
	if wave2cIpRxCopyrightNum.MatchString(s) {
		return s
	}
	return ""
}

func wave2cIpIsGenericJSONError(obj map[string]any) bool {
	if obj == nil {
		return true
	}
	if succ, ok := obj["success"].(bool); ok && !succ {
		return true
	}
	for _, k := range []string{"error", "errors", "error_message", "errorMessage", "errorCode"} {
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
	if msg := strings.ToLower(strings.TrimSpace(jsonScalarToString(obj["message"]))); msg == "unauthorized" ||
		strings.Contains(msg, "invalid api key") ||
		strings.Contains(msg, "missing authentication") ||
		strings.Contains(msg, "forbidden") ||
		strings.Contains(msg, "not found") {
		return true
	}
	if detail := strings.TrimSpace(jsonScalarToString(obj["detail"])); detail != "" {
		return true
	}
	if st, okSt := wave2cIpParseInt(obj["status"]); okSt && st >= 400 {
		return true
	}
	if code, okCode := wave2cIpParseInt(obj["code"]); okCode && code >= 400 {
		return true
	}
	return false
}

func wave2cIpJoinStringList(v any, maxItems int, maxItemLen int) string {
	switch tv := v.(type) {
	case string:
		return SanitizeSchemaPlainField(tv, maxItemLen*2)
	case []any:
		var out []string
		seen := make(map[string]bool)
		for _, el := range tv {
			if len(out) >= maxItems {
				break
			}
			var s string
			switch em := el.(type) {
			case string:
				s = SanitizeSchemaPlainField(em, maxItemLen)
			case map[string]any:
				s = wave2cIpFirstNonEmpty(
					wave2cIpPlain(em["name"], maxItemLen),
					wave2cIpPlain(em["title"], maxItemLen),
					wave2cIpPlain(em["content"], maxItemLen),
					wave2cIpPlain(em["value"], maxItemLen),
				)
			default:
				s = SanitizeSchemaPlainField(jsonScalarToString(el), maxItemLen)
			}
			if s != "" && !seen[s] {
				seen[s] = true
				out = append(out, s)
			}
		}
		return strings.Join(out, ", ")
	case map[string]any:
		return wave2cIpFirstNonEmpty(
			wave2cIpPlain(tv["name"], maxItemLen),
			wave2cIpPlain(tv["displayDate"], maxItemLen),
			wave2cIpPlain(tv["content"], maxItemLen),
			wave2cIpPlain(tv["title"], maxItemLen),
		)
	default:
		return ""
	}
}

func wave2cIpFinalizeDoc(doc *DeclarativeFormattedDoc) *DeclarativeFormattedDoc {
	if doc == nil {
		return nil
	}
	doc.Title = SanitizeScrapedMeta(doc.Title)
	doc.Description = SanitizeScrapedMeta(doc.Description)
	doc.Author = SanitizeScrapedMeta(doc.Author)
	doc.PublishedTime = SanitizeSchemaPlainField(doc.PublishedTime, 64)
	doc.Markdown = SanitizeScrapedMarkdown(doc.Markdown)
	if len(doc.Links) > 0 {
		cleanLinks := make([]string, 0, len(doc.Links))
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

// ── #121 USPTO PatentsView & ODP JSON Formatter ───────────────────────────────────────────────────

func wave2cIpFormatPatentsViewJSON(parsed any, _ map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2cIpIsGenericJSONError(obj) {
		return nil, false
	}

	// 1. USPTO Open Data Portal (api.uspto.gov/api/v1/patent/applications/...)
	if bag, hasBag := obj["patentFileWrapperDataBag"].([]any); hasBag {
		if len(bag) == 0 {
			return nil, false
		}
		totalCount := len(bag)
		if c, okC := wave2cIpParseInt(obj["count"]); okC && c > totalCount {
			totalCount = c
		}
		var recs []map[string]any
		var rows [][]string
		var links []string
		seenLinks := make(map[string]bool)

		for _, item := range bag {
			if len(recs) >= wave2cIpArchivesMaxRecords {
				break
			}
			m, okM := item.(map[string]any)
			if !okM {
				continue
			}
			meta, _ := m["applicationMetaData"].(map[string]any)
			appNum := wave2cIpValidatePatentNum(wave2cIpFirstNonEmpty(
				jsonScalarToString(m["applicationNumberText"]),
				jsonScalarToString(m["applicationNumber"]),
			))
			var title, patNum, appType, statusDesc, filingDate, grantDate, inventor, applicant string
			if meta != nil {
				title = wave2cIpPlain(meta["inventionTitle"], 240)
				patNum = wave2cIpValidatePatentNum(jsonScalarToString(meta["patentNumber"]))
				appType = wave2cIpPlain(meta["applicationTypeLabelName"], 64)
				statusDesc = wave2cIpPlain(meta["applicationStatusDescriptionText"], 120)
				filingDate = wave2cIpNormalizeDate(jsonScalarToString(meta["filingDate"]))
				grantDate = wave2cIpNormalizeDate(jsonScalarToString(meta["grantDate"]))
				inventor = wave2cIpPlain(meta["firstInventorName"], 120)
				applicant = wave2cIpPlain(meta["firstApplicantName"], 140)
				if inventor == "" {
					if invBag, okInv := meta["inventorBag"].([]any); okInv && len(invBag) > 0 {
						if im, okIM := invBag[0].(map[string]any); okIM {
							inventor = wave2cIpPlain(im["inventorNameText"], 120)
						}
					}
				}
			}
			if filingDate == "" {
				filingDate = wave2cIpNormalizeDate(jsonScalarToString(m["filingDate"]))
			}
			if title == "" && appNum == "" && patNum == "" {
				continue
			}
			rec := map[string]any{
				"source": "uspto-patentsview",
			}
			if appNum != "" {
				rec["applicationNumber"] = appNum
				u := "https://api.uspto.gov/api/v1/patent/applications/" + url.PathEscape(appNum)
				rec["url"] = u
				if !seenLinks[u] {
					seenLinks[u] = true
					links = append(links, u)
				}
			}
			if patNum != "" {
				rec["patentNumber"] = patNum
			}
			if title != "" {
				rec["title"] = title
			}
			if appType != "" {
				rec["applicationType"] = appType
			}
			if statusDesc != "" {
				rec["status"] = statusDesc
			}
			if filingDate != "" {
				rec["filingDate"] = filingDate
			}
			if grantDate != "" {
				rec["grantDate"] = grantDate
			}
			if inventor != "" {
				rec["firstInventor"] = inventor
			}
			if applicant != "" {
				rec["firstApplicant"] = applicant
			}
			recs = append(recs, rec)
			rows = append(rows, []string{
				wave2cIpFirstNonEmpty(patNum, appNum),
				title,
				wave2cIpFirstNonEmpty(grantDate, filingDate),
				wave2cIpFirstNonEmpty(applicant, inventor),
				statusDesc,
			})
		}
		if len(recs) == 0 {
			return nil, false
		}
		docTitle := "USPTO Patent Applications"
		var pubDate, author string
		if len(recs) == 1 {
			if t, _ := recs[0]["title"].(string); t != "" {
				docTitle = t
			} else if id, _ := recs[0]["applicationNumber"].(string); id != "" {
				docTitle = "USPTO Application " + id
			}
			pubDate, _ = recs[0]["grantDate"].(string)
			if pubDate == "" {
				pubDate, _ = recs[0]["filingDate"].(string)
			}
			author, _ = recs[0]["firstInventor"].(string)
		}
		blocks := []string{
			"# " + escapeDeclMarkdownBrackets(docTitle),
			fmt.Sprintf("- **Returned**: %d of %d records", len(recs), totalCount),
			"## Patent Records\n\n" + formatDeclarativeGFMTable(
				[]string{"Patent / App", "Title", "Date", "Applicant / Inventor", "Status"},
				rows,
			),
		}
		truncated := totalCount > len(recs)
		doc := &DeclarativeFormattedDoc{
			Title:         docTitle,
			Author:        author,
			PublishedTime: pubDate,
			Markdown:      strings.Join(blocks, "\n\n"),
			Links:         links,
			Records:       recs,
			Total:         wave2cIpIntPtr(totalCount),
			Returned:      wave2cIpIntPtr(len(recs)),
			Truncated:     wave2cIpBoolPtr(truncated),
		}
		if truncated {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return doc, true
	}

	// 2. Legacy PatentsView API shape ({"patents": [...]})
	if patArr, hasPat := obj["patents"].([]any); hasPat && len(patArr) > 0 {
		totalCount := len(patArr)
		if c, okC := wave2cIpParseInt(obj["total_patent_count"]); okC && c > totalCount {
			totalCount = c
		}
		var recs []map[string]any
		var rows [][]string
		var links []string
		for _, item := range patArr {
			if len(recs) >= wave2cIpArchivesMaxRecords {
				break
			}
			m, okM := item.(map[string]any)
			if !okM {
				continue
			}
			patID := wave2cIpValidatePatentNum(wave2cIpFirstNonEmpty(
				jsonScalarToString(m["patent_id"]),
				jsonScalarToString(m["patent_number"]),
			))
			title := wave2cIpPlain(m["patent_title"], 240)
			date := wave2cIpNormalizeDate(jsonScalarToString(m["patent_date"]))
			abstract := wave2cIpPlain(m["patent_abstract"], 500)
			if patID == "" && title == "" {
				continue
			}
			var inventor, assignee string
			if invs, okI := m["inventors"].([]any); okI && len(invs) > 0 {
				if im, okIM := invs[0].(map[string]any); okIM {
					inventor = strings.TrimSpace(wave2cIpPlain(im["inventor_name_first"], 60) + " " + wave2cIpPlain(im["inventor_name_last"], 60))
					if inventor == "" {
						inventor = strings.TrimSpace(wave2cIpPlain(im["inventor_first_name"], 60) + " " + wave2cIpPlain(im["inventor_last_name"], 60))
					}
				}
			}
			if assg, okA := m["assignees"].([]any); okA && len(assg) > 0 {
				if am, okAM := assg[0].(map[string]any); okAM {
					assignee = wave2cIpPlain(am["assignee_organization"], 140)
				}
			}
			rec := map[string]any{
				"source": "uspto-patentsview",
			}
			if patID != "" {
				rec["patentNumber"] = patID
			}
			if title != "" {
				rec["title"] = title
			}
			if date != "" {
				rec["grantDate"] = date
			}
			if inventor != "" {
				rec["firstInventor"] = inventor
			}
			if assignee != "" {
				rec["assignee"] = assignee
			}
			if abstract != "" && len(patArr) == 1 {
				rec["abstract"] = abstract
			}
			if u := SanitizeSchemaHTTPSURL(origURL, ""); u != "" && len(links) == 0 {
				links = append(links, u)
			}
			recs = append(recs, rec)
			rows = append(rows, []string{patID, title, date, wave2cIpFirstNonEmpty(assignee, inventor)})
		}
		if len(recs) == 0 {
			return nil, false
		}
		docTitle := "USPTO PatentsView Results"
		var pubDate, desc string
		if len(recs) == 1 {
			if t, _ := recs[0]["title"].(string); t != "" {
				docTitle = t
			}
			pubDate, _ = recs[0]["grantDate"].(string)
			desc, _ = recs[0]["abstract"].(string)
		}
		blocks := []string{
			"# " + escapeDeclMarkdownBrackets(docTitle),
			fmt.Sprintf("- **Returned**: %d of %d patents", len(recs), totalCount),
			"## Patents\n\n" + formatDeclarativeGFMTable([]string{"Patent ID", "Title", "Date", "Assignee / Inventor"}, rows),
		}
		if desc != "" {
			blocks = append(blocks, "## Abstract\n\n"+escapeDeclMarkdownBlock(desc))
		}
		truncated := totalCount > len(recs)
		doc := &DeclarativeFormattedDoc{
			Title:         docTitle,
			Description:   desc,
			PublishedTime: pubDate,
			Markdown:      strings.Join(blocks, "\n\n"),
			Links:         links,
			Records:       recs,
			Total:         wave2cIpIntPtr(totalCount),
			Returned:      wave2cIpIntPtr(len(recs)),
			Truncated:     wave2cIpBoolPtr(truncated),
		}
		if truncated {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return doc, true
	}

	return nil, false
}

// ── #122 USPTO TSDR JSON Formatter ────────────────────────────────────────────────────────────────

func wave2cIpFormatTsdrJSON(parsed any, _ map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2cIpIsGenericJSONError(obj) {
		return nil, false
	}

	var candidates []map[string]any
	if tms, hasTms := obj["trademarks"].([]any); hasTms {
		for _, el := range tms {
			if m, okM := el.(map[string]any); okM {
				if st, okSt := m["status"].(map[string]any); okSt && len(st) > 0 {
					candidates = append(candidates, st)
				} else {
					candidates = append(candidates, m)
				}
			}
		}
	} else if tc, hasTc := obj["trademarkCase"].(map[string]any); hasTc && len(tc) > 0 {
		candidates = append(candidates, tc)
	} else if obj["serialNumber"] != nil || obj["markIdentification"] != nil {
		candidates = append(candidates, obj)
	}

	if len(candidates) == 0 {
		return nil, false
	}

	var recs []map[string]any
	var rows [][]string
	var links []string
	seenLinks := make(map[string]bool)

	for _, c := range candidates {
		if len(recs) >= wave2cIpArchivesMaxRecords {
			break
		}
		serial := wave2cIpValidateTSDRSerial(wave2cIpFirstNonEmpty(
			jsonScalarToString(c["serialNumber"]),
			jsonScalarToString(c["usSerialNumber"]),
		))
		regNum := wave2cIpValidateTSDRReg(wave2cIpFirstNonEmpty(
			jsonScalarToString(c["registrationNumber"]),
			jsonScalarToString(c["usRegistrationNumber"]),
		))
		mark := wave2cIpPlain(wave2cIpFirstNonEmpty(
			jsonScalarToString(c["markIdentification"]),
			jsonScalarToString(c["markElement"]),
		), 200)
		statusDesc := wave2cIpPlain(wave2cIpFirstNonEmpty(
			jsonScalarToString(c["tm5StatusDesc"]),
			jsonScalarToString(c["statusDescription"]),
			jsonScalarToString(c["markCurrentStatusExternalDescriptionText"]),
			jsonScalarToString(c["status"]),
		), 180)
		statusCode := wave2cIpPlain(c["statusCode"], 32)
		filingDate := wave2cIpNormalizeDate(jsonScalarToString(c["filingDate"]))
		regDate := wave2cIpNormalizeDate(jsonScalarToString(c["registrationDate"]))
		statusDate := wave2cIpNormalizeDate(jsonScalarToString(c["statusDate"]))
		if serial == "" && regNum == "" && mark == "" {
			continue
		}
		rec := map[string]any{
			"source": "uspto-tsdr",
		}
		if serial != "" {
			rec["serialNumber"] = serial
			u := "https://tsdr.uspto.gov/statusview/sn" + url.PathEscape(serial)
			rec["url"] = u
			if !seenLinks[u] {
				seenLinks[u] = true
				links = append(links, u)
			}
		}
		if regNum != "" {
			rec["registrationNumber"] = regNum
		}
		if mark != "" {
			rec["mark"] = mark
		}
		if statusDesc != "" {
			rec["status"] = statusDesc
		}
		if statusCode != "" {
			rec["statusCode"] = statusCode
		}
		if filingDate != "" {
			rec["filingDate"] = filingDate
		}
		if regDate != "" {
			rec["registrationDate"] = regDate
		}
		if statusDate != "" {
			rec["statusDate"] = statusDate
		}
		recs = append(recs, rec)
		rows = append(rows, []string{serial, regNum, mark, statusDesc, wave2cIpFirstNonEmpty(regDate, filingDate)})
	}
	if len(recs) == 0 {
		return nil, false
	}

	title := "USPTO TSDR Trademark Status"
	var pubDate string
	if len(recs) == 1 {
		m, _ := recs[0]["mark"].(string)
		sn, _ := recs[0]["serialNumber"].(string)
		if m != "" && sn != "" {
			title = fmt.Sprintf("%s (SN %s)", m, sn)
		} else if m != "" {
			title = m
		} else if sn != "" {
			title = "USPTO Trademark SN " + sn
		}
		pubDate, _ = recs[0]["statusDate"].(string)
		if pubDate == "" {
			pubDate, _ = recs[0]["filingDate"].(string)
		}
	}
	if len(links) == 0 {
		if u := SanitizeSchemaHTTPSURL(origURL, ""); u != "" {
			links = append(links, u)
		}
	}
	blocks := []string{
		"# " + escapeDeclMarkdownBrackets(title),
		"## Trademark Status\n\n" + formatDeclarativeGFMTable(
			[]string{"Serial", "Registration", "Mark", "Status", "Filing/Reg Date"},
			rows,
		),
	}
	return &DeclarativeFormattedDoc{
		Title:         title,
		PublishedTime: pubDate,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       recs,
		Total:         wave2cIpIntPtr(len(candidates)),
		Returned:      wave2cIpIntPtr(len(recs)),
		Truncated:     wave2cIpBoolPtr(len(candidates) > len(recs)),
	}, true
}

// ── #124 U.S. Copyright Office Public Records JSON Formatter ───────────────────────────────────────

func wave2cIpFormatCopyrightOfficeJSON(parsed any, _ string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2cIpIsGenericJSONError(obj) {
		return nil, false
	}
	dataArr, okData := obj["data"].([]any)
	if !okData || len(dataArr) == 0 {
		return nil, false
	}
	totalCount := len(dataArr)
	if meta, okMeta := obj["metadata"].(map[string]any); okMeta {
		if hc, okHC := wave2cIpParseInt(meta["hit_count"]); okHC {
			if hc == 0 {
				return nil, false
			}
			if hc > totalCount {
				totalCount = hc
			}
		}
	}

	var recs []map[string]any
	var rows [][]string
	var links []string
	seenLinks := make(map[string]bool)

	for _, el := range dataArr {
		if len(recs) >= wave2cIpArchivesMaxRecords {
			break
		}
		m, okM := el.(map[string]any)
		if !okM {
			continue
		}
		hit, okHit := m["hit"].(map[string]any)
		if !okHit || hit == nil {
			hit = m
		}
		pubRecID := wave2cIpPlain(hit["public_records_id"], 80)
		regNum := wave2cIpValidateCopyrightNum(wave2cIpFirstNonEmpty(
			jsonScalarToString(hit["copyright_number_for_display"]),
			jsonScalarToString(hit["registration_number"]),
			jsonScalarToString(hit["recordation_number"]),
		))
		title := wave2cIpPlain(hit["title_concatenated"], 240)
		if title == "" {
			if ptl, okPT := hit["primary_titles_list"].([]any); okPT && len(ptl) > 0 {
				if pt0, ok0 := ptl[0].(map[string]any); ok0 {
					title = wave2cIpPlain(pt0["title_primary_title_title_proper"], 240)
				}
			}
		}
		recType := wave2cIpPlain(wave2cIpFirstNonEmpty(
			jsonScalarToString(hit["type_of_work_to_english"]),
			jsonScalarToString(hit["type_of_record"]),
			jsonScalarToString(hit["record_schema_type"]),
		), 80)
		regClass := wave2cIpPlain(hit["registration_class"], 24)
		regDate := wave2cIpNormalizeDate(wave2cIpFirstNonEmpty(
			jsonScalarToString(hit["registration_date"]),
			jsonScalarToString(hit["representative_date"]),
		))
		pubDate := wave2cIpNormalizeDate(jsonScalarToString(hit["first_published_date"]))

		var claimant string
		if cl, okCL := hit["claimants_list"].([]any); okCL && len(cl) > 0 {
			if c0, ok0 := cl[0].(map[string]any); ok0 {
				claimant = wave2cIpPlain(c0["claimant_full_name"], 140)
			}
		}
		var author string
		if al, okAL := hit["author_statement_list"].([]any); okAL && len(al) > 0 {
			if a0, ok0 := al[0].(map[string]any); ok0 {
				author = wave2cIpPlain(a0["author_full_name"], 140)
			}
		}
		var isbn string
		if il, okIL := hit["isbn_list"].([]any); okIL && len(il) > 0 {
			if i0, ok0 := il[0].(map[string]any); ok0 {
				isbn = wave2cIpValidateISBN(jsonScalarToString(i0["isbn"]))
			}
		}

		if pubRecID == "" && regNum == "" && title == "" {
			continue
		}
		rec := map[string]any{
			"source": "copyright-office",
		}
		if pubRecID != "" {
			rec["publicRecordsId"] = pubRecID
			u := "https://publicrecords.copyright.gov/detailed-record/" + url.PathEscape(pubRecID)
			rec["url"] = u
			if !seenLinks[u] {
				seenLinks[u] = true
				links = append(links, u)
			}
		}
		if regNum != "" {
			rec["registrationNumber"] = regNum
		}
		if title != "" {
			rec["title"] = title
		}
		if recType != "" {
			rec["workType"] = recType
		}
		if regClass != "" {
			rec["registrationClass"] = regClass
		}
		if regDate != "" {
			rec["registrationDate"] = regDate
		}
		if pubDate != "" {
			rec["firstPublishedDate"] = pubDate
		}
		if claimant != "" {
			rec["claimant"] = claimant
		}
		if author != "" {
			rec["author"] = author
		}
		if isbn != "" {
			rec["isbn"] = isbn
		}
		recs = append(recs, rec)
		rows = append(rows, []string{
			wave2cIpFirstNonEmpty(regNum, pubRecID),
			title,
			recType,
			regDate,
			wave2cIpFirstNonEmpty(claimant, author),
		})
	}
	if len(recs) == 0 {
		return nil, false
	}

	docTitle := "U.S. Copyright Office Public Records"
	var pubTime, docAuthor string
	if len(recs) == 1 {
		if t, _ := recs[0]["title"].(string); t != "" {
			docTitle = t
		}
		pubTime, _ = recs[0]["registrationDate"].(string)
		docAuthor, _ = recs[0]["author"].(string)
		if docAuthor == "" {
			docAuthor, _ = recs[0]["claimant"].(string)
		}
	}
	blocks := []string{
		"# " + escapeDeclMarkdownBrackets(docTitle),
		fmt.Sprintf("- **Returned**: %d of %d records", len(recs), totalCount),
		"## Copyright Records\n\n" + formatDeclarativeGFMTable(
			[]string{"Number", "Title", "Type", "Reg Date", "Claimant / Author"},
			rows,
		),
	}
	truncated := totalCount > len(recs)
	doc := &DeclarativeFormattedDoc{
		Title:         docTitle,
		Author:        docAuthor,
		PublishedTime: pubTime,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       recs,
		Total:         wave2cIpIntPtr(totalCount),
		Returned:      wave2cIpIntPtr(len(recs)),
		Truncated:     wave2cIpBoolPtr(truncated),
	}
	if truncated {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return doc, true
}

// ── #125 Library of Congress & #126 Chronicling America JSON Formatters ───────────────────────────

type wave2cIpLocEnvelopeSlim struct {
	Success           *bool             `json:"success"`
	Error             any               `json:"error"`
	Errors            any               `json:"errors"`
	ErrorMessage      any               `json:"error_message"`
	ErrorMessageCamel any               `json:"errorMessage"`
	ErrorCode         any               `json:"errorCode"`
	Message           any               `json:"message"`
	Detail            any               `json:"detail"`
	Status            any               `json:"status"`
	Code              any               `json:"code"`
	Title             any               `json:"title"`
	Total             any               `json:"total"`
	Item              json.RawMessage   `json:"item"`
	Results           []json.RawMessage `json:"results"`
	Content           *struct {
		Results []json.RawMessage `json:"results"`
	} `json:"content"`
	Pagination *struct {
		Total any `json:"total"`
	} `json:"pagination"`
	LCCN               any               `json:"lccn"`
	Name               any               `json:"name"`
	PlaceOfPublication any               `json:"place_of_publication"`
	Publisher          any               `json:"publisher"`
	StartYear          any               `json:"start_year"`
	EndYear            any               `json:"end_year"`
	Issues             []json.RawMessage `json:"issues"`
	Items              []json.RawMessage `json:"items"`
	Newspapers         []json.RawMessage `json:"newspapers"`
	TotalItems         any               `json:"totalItems"`
}

type wave2cIpLocResultItemSlim struct {
	Title       any `json:"title"`
	URL         any `json:"url"`
	ID          any `json:"id"`
	Date        any `json:"date"`
	Contributor any `json:"contributor"`
}

type wave2cIpLegacyIssueSlim struct {
	DateIssued any `json:"date_issued"`
	URL        any `json:"url"`
}

type wave2cIpLegacySearchItemSlim struct {
	Title any `json:"title"`
	LCCN  any `json:"lccn"`
	Date  any `json:"date"`
	URL   any `json:"url"`
}

func wave2cIpLocEnvHasError(env *wave2cIpLocEnvelopeSlim) bool {
	if env == nil {
		return true
	}
	errObj := make(map[string]any, 10)
	if env.Success != nil {
		errObj["success"] = *env.Success
	}
	if env.Error != nil {
		errObj["error"] = env.Error
	}
	if env.Errors != nil {
		errObj["errors"] = env.Errors
	}
	if env.ErrorMessage != nil {
		errObj["error_message"] = env.ErrorMessage
	}
	if env.ErrorMessageCamel != nil {
		errObj["errorMessage"] = env.ErrorMessageCamel
	}
	if env.ErrorCode != nil {
		errObj["errorCode"] = env.ErrorCode
	}
	if env.Message != nil {
		errObj["message"] = env.Message
	}
	if env.Detail != nil {
		errObj["detail"] = env.Detail
	}
	if env.Status != nil {
		errObj["status"] = env.Status
	}
	if env.Code != nil {
		errObj["code"] = env.Code
	}
	return wave2cIpIsGenericJSONError(errObj)
}

func wave2cIpFormatLocOrChroniclingSlim(mode string, raw []byte, origURL string) (*DeclarativeFormattedDoc, bool) {
	if len(raw) == 0 || raw[0] != '{' {
		return nil, false
	}
	var env *wave2cIpLocEnvelopeSlim
	if len(raw) > 16*1024 {
		if fastEnv, okFast := parseLocEnvelopeFast(raw, wave2cIpArchivesMaxRecords); okFast {
			env = fastEnv
		}
	}
	if env == nil {
		var decEnv wave2cIpLocEnvelopeSlim
		if err := json.Unmarshal(raw, &decEnv); err != nil {
			return nil, false
		}
		env = &decEnv
	}
	if wave2cIpLocEnvHasError(env) {
		return nil, false
	}

	source := "loc-gov"
	defaultHeading := "Library of Congress"
	if mode == "chronicling_america_json" {
		source = "chronicling-america"
		defaultHeading = "Chronicling America Historic Newspapers"
	}

	// 1. Single item (?fo=json)
	itemTrim := bytes.TrimSpace(env.Item)
	if len(itemTrim) > 0 && itemTrim[0] == '{' {
		if parsedItem, okItem := decodeJSONWithNumbers(itemTrim); okItem {
			if itemObj, okMap := parsedItem.(map[string]any); okMap && len(itemObj) > 0 {
				top := map[string]any{
					"title": env.Title,
					"item":  itemObj,
				}
				return wave2cIpFormatLocGovJSON(top, origURL, source, defaultHeading)
			}
		}
	}

	// 2. Collection / Search results ([]results or content.results) skipping facets/datasets/pages
	rawResults := env.Results
	if len(rawResults) == 0 && env.Content != nil {
		rawResults = env.Content.Results
	}
	if len(rawResults) > 0 {
		totalCount := len(rawResults)
		if env.Pagination != nil {
			if tot, okT := wave2cIpParseInt(env.Pagination.Total); okT && tot > totalCount {
				totalCount = tot
			}
		} else if tot, okT := wave2cIpParseInt(env.Total); okT && tot > totalCount {
			totalCount = tot
		}
		var recs []map[string]any
		var rows [][]string
		var links []string
		seenLinks := make(map[string]bool)
		for _, r := range rawResults {
			if len(recs) >= wave2cIpArchivesMaxRecords {
				break
			}
			rt := bytes.TrimSpace(r)
			if len(rt) == 0 || rt[0] != '{' {
				continue
			}
			var m wave2cIpLocResultItemSlim
			if err := json.Unmarshal(rt, &m); err != nil {
				continue
			}
			title := wave2cIpPlain(m.Title, 240)
			itemURL := SanitizeSchemaHTTPSURL(wave2cIpFirstNonEmpty(
				jsonScalarToString(m.URL),
				jsonScalarToString(m.ID),
			), origURL)
			date := wave2cIpNormalizeDate(jsonScalarToString(m.Date))
			if date == "" {
				date = wave2cIpPlain(m.Date, 48)
			}
			contrib := wave2cIpJoinStringList(m.Contributor, 3, 100)
			if title == "" && itemURL == "" {
				continue
			}
			rec := map[string]any{
				"source": source,
			}
			if title != "" {
				rec["title"] = title
			}
			if date != "" {
				rec["date"] = date
			}
			if contrib != "" {
				rec["contributors"] = contrib
			}
			if itemURL != "" {
				rec["url"] = itemURL
				if !seenLinks[itemURL] {
					seenLinks[itemURL] = true
					links = append(links, itemURL)
				}
			}
			recs = append(recs, rec)
			rows = append(rows, []string{title, date, contrib, itemURL})
		}
		if len(recs) == 0 {
			return nil, false
		}
		colTitle := wave2cIpFirstNonEmpty(wave2cIpPlain(env.Title, 200), defaultHeading)
		blocks := []string{
			"# " + escapeDeclMarkdownBrackets(colTitle),
			fmt.Sprintf("- **Returned**: %d of %d items", len(recs), totalCount),
			"## Items\n\n" + formatDeclarativeGFMTable([]string{"Title", "Date", "Contributors", "URL"}, rows),
		}
		truncated := totalCount > len(recs)
		doc := &DeclarativeFormattedDoc{
			Title:     colTitle,
			Markdown:  strings.Join(blocks, "\n\n"),
			Links:     links,
			Records:   recs,
			Total:     wave2cIpIntPtr(totalCount),
			Returned:  wave2cIpIntPtr(len(recs)),
			Truncated: wave2cIpBoolPtr(truncated),
		}
		if truncated {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return doc, true
	}

	if mode != "chronicling_america_json" {
		return nil, false
	}

	// 3. Legacy chroniclingamerica.loc.gov title JSON (lccn, name, issues[])
	if env.LCCN != nil || env.Name != nil || env.Issues != nil {
		lccn := wave2cIpValidateLCCN(jsonScalarToString(env.LCCN))
		name := wave2cIpPlain(wave2cIpFirstNonEmpty(jsonScalarToString(env.Name), jsonScalarToString(env.Title)), 240)
		place := wave2cIpPlain(env.PlaceOfPublication, 140)
		publisher := wave2cIpPlain(env.Publisher, 140)
		startYr := wave2cIpNormalizeDate(jsonScalarToString(env.StartYear))
		endYr := wave2cIpNormalizeDate(jsonScalarToString(env.EndYear))
		if name == "" && lccn == "" {
			return nil, false
		}
		var recs []map[string]any
		var rows [][]string
		var links []string
		for _, is := range env.Issues {
			if len(recs) >= wave2cIpArchivesMaxRecords {
				break
			}
			it := bytes.TrimSpace(is)
			if len(it) == 0 || it[0] != '{' {
				continue
			}
			var im wave2cIpLegacyIssueSlim
			if err := json.Unmarshal(it, &im); err != nil {
				continue
			}
			dt := wave2cIpNormalizeDate(jsonScalarToString(im.DateIssued))
			iURL := SanitizeSchemaHTTPSURL(jsonScalarToString(im.URL), origURL)
			if dt == "" && iURL == "" {
				continue
			}
			rec := map[string]any{
				"source": "chronicling-america",
			}
			if lccn != "" {
				rec["lccn"] = lccn
			}
			if dt != "" {
				rec["dateIssued"] = dt
			}
			if iURL != "" {
				rec["url"] = iURL
				links = append(links, iURL)
			}
			recs = append(recs, rec)
			rows = append(rows, []string{dt, iURL})
		}
		if len(recs) == 0 {
			rec := map[string]any{
				"source": "chronicling-america",
			}
			if lccn != "" {
				rec["lccn"] = lccn
			}
			if name != "" {
				rec["title"] = name
			}
			if place != "" {
				rec["placeOfPublication"] = place
			}
			if publisher != "" {
				rec["publisher"] = publisher
			}
			if startYr != "" {
				rec["startYear"] = startYr
			}
			if endYr != "" {
				rec["endYear"] = endYr
			}
			recs = append(recs, rec)
		}
		title := wave2cIpFirstNonEmpty(name, "Chronicling America LCCN "+lccn)
		var bullets []string
		if lccn != "" {
			bullets = append(bullets, "- **LCCN**: `"+lccn+"`")
		}
		if place != "" {
			bullets = append(bullets, "- **Place of Publication**: "+escapeDeclMarkdownBrackets(place))
		}
		if publisher != "" {
			bullets = append(bullets, "- **Publisher**: "+escapeDeclMarkdownBrackets(publisher))
		}
		if startYr != "" || endYr != "" {
			bullets = append(bullets, fmt.Sprintf("- **Years**: %s–%s", wave2cIpFirstNonEmpty(startYr, "?"), wave2cIpFirstNonEmpty(endYr, "?")))
		}
		blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
		if len(bullets) > 0 {
			blocks = append(blocks, strings.Join(bullets, "\n"))
		}
		if len(rows) > 0 {
			blocks = append(blocks, "## Issues\n\n"+formatDeclarativeGFMTable([]string{"Date Issued", "URL"}, rows))
		}
		totalCount := len(env.Issues)
		if totalCount == 0 {
			totalCount = len(recs)
		}
		truncated := totalCount > len(recs)
		doc := &DeclarativeFormattedDoc{
			Title:         title,
			Author:        publisher,
			PublishedTime: startYr,
			Markdown:      strings.Join(blocks, "\n\n"),
			Links:         links,
			Records:       recs,
			Total:         wave2cIpIntPtr(totalCount),
			Returned:      wave2cIpIntPtr(len(recs)),
			Truncated:     wave2cIpBoolPtr(truncated),
		}
		if truncated {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return doc, true
	}

	// 4. Legacy newspapers[] or items[] search results
	for _, rawArr := range [][]json.RawMessage{env.Items, env.Newspapers} {
		if len(rawArr) == 0 {
			continue
		}
		totalCount := len(rawArr)
		if ti, okTI := wave2cIpParseInt(env.TotalItems); okTI && ti > totalCount {
			totalCount = ti
		}
		var recs []map[string]any
		var rows [][]string
		var links []string
		for _, el := range rawArr {
			if len(recs) >= wave2cIpArchivesMaxRecords {
				break
			}
			et := bytes.TrimSpace(el)
			if len(et) == 0 || et[0] != '{' {
				continue
			}
			var m wave2cIpLegacySearchItemSlim
			if err := json.Unmarshal(et, &m); err != nil {
				continue
			}
			title := wave2cIpPlain(m.Title, 240)
			lccn := wave2cIpValidateLCCN(jsonScalarToString(m.LCCN))
			dt := wave2cIpNormalizeDate(jsonScalarToString(m.Date))
			u := SanitizeSchemaHTTPSURL(jsonScalarToString(m.URL), origURL)
			if title == "" && lccn == "" {
				continue
			}
			rec := map[string]any{
				"source": "chronicling-america",
			}
			if title != "" {
				rec["title"] = title
			}
			if lccn != "" {
				rec["lccn"] = lccn
			}
			if dt != "" {
				rec["date"] = dt
			}
			if u != "" {
				rec["url"] = u
				links = append(links, u)
			}
			recs = append(recs, rec)
			rows = append(rows, []string{title, lccn, dt, u})
		}
		if len(recs) == 0 {
			return nil, false
		}
		truncated := totalCount > len(recs)
		doc := &DeclarativeFormattedDoc{
			Title:     "Chronicling America Newspapers",
			Markdown:  "# Chronicling America Newspapers\n\n" + formatDeclarativeGFMTable([]string{"Title", "LCCN", "Date", "URL"}, rows),
			Links:     links,
			Records:   recs,
			Total:     wave2cIpIntPtr(totalCount),
			Returned:  wave2cIpIntPtr(len(recs)),
			Truncated: wave2cIpBoolPtr(truncated),
		}
		if truncated {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return doc, true
	}

	return nil, false
}

func wave2cIpFormatLocGovJSON(parsed any, origURL string, source string, defaultHeading string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2cIpIsGenericJSONError(obj) {
		return nil, false
	}

	// 1. Single item / resource (?fo=json)
	if itemObj, hasItem := obj["item"].(map[string]any); hasItem && len(itemObj) > 0 {
		title := wave2cIpPlain(itemObj["title"], 260)
		if title == "" {
			title = wave2cIpPlain(obj["title"], 260)
		}
		if title == "" {
			return nil, false
		}
		date := wave2cIpNormalizeDate(wave2cIpFirstNonEmpty(
			jsonScalarToString(itemObj["date"]),
			jsonScalarToString(itemObj["created_published"]),
		))
		if date == "" {
			date = wave2cIpPlain(wave2cIpFirstNonEmpty(
				jsonScalarToString(itemObj["date"]),
				jsonScalarToString(itemObj["created_published"]),
			), 64)
		}
		desc := wave2cIpJoinStringList(itemObj["description"], 4, 400)
		callNum := wave2cIpPlain(itemObj["call_number"], 120)
		formats := wave2cIpJoinStringList(wave2cIpFirstNonEmptyVal(itemObj["format_headings"], itemObj["genre"]), 5, 64)
		subjects := wave2cIpJoinStringList(itemObj["subject"], 8, 80)
		locations := wave2cIpJoinStringList(itemObj["location"], 5, 80)
		contribs := wave2cIpJoinStringList(itemObj["contributor_names"], 5, 100)
		itemURL := SanitizeSchemaHTTPSURL(wave2cIpFirstNonEmpty(
			jsonScalarToString(itemObj["id"]),
			origURL,
		), origURL)

		rec := map[string]any{
			"source": source,
			"title":  title,
		}
		if itemURL != "" {
			rec["url"] = itemURL
		}
		if date != "" {
			rec["date"] = date
		}
		if callNum != "" {
			rec["callNumber"] = callNum
		}
		if contribs != "" {
			rec["contributors"] = contribs
		}
		if formats != "" {
			rec["formats"] = formats
		}
		if subjects != "" {
			rec["subjects"] = subjects
		}
		if locations != "" {
			rec["locations"] = locations
		}

		var bullets []string
		if itemURL != "" {
			bullets = append(bullets, "- **URL**: "+itemURL)
		}
		if date != "" {
			bullets = append(bullets, "- **Date**: "+date)
		}
		if contribs != "" {
			bullets = append(bullets, "- **Contributors**: "+escapeDeclMarkdownBrackets(contribs))
		}
		if callNum != "" {
			bullets = append(bullets, "- **Call Number**: `"+callNum+"`")
		}
		if formats != "" {
			bullets = append(bullets, "- **Format**: "+escapeDeclMarkdownBrackets(formats))
		}
		if subjects != "" {
			bullets = append(bullets, "- **Subjects**: "+escapeDeclMarkdownBrackets(subjects))
		}
		if locations != "" {
			bullets = append(bullets, "- **Locations**: "+escapeDeclMarkdownBrackets(locations))
		}
		blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
		if len(bullets) > 0 {
			blocks = append(blocks, strings.Join(bullets, "\n"))
		}
		if desc != "" {
			blocks = append(blocks, "## Description\n\n"+escapeDeclMarkdownBlock(desc))
		}
		var links []string
		if itemURL != "" {
			links = append(links, itemURL)
		}
		return &DeclarativeFormattedDoc{
			Title:         title,
			Description:   desc,
			Author:        contribs,
			PublishedTime: wave2cIpNormalizeDate(date),
			Markdown:      strings.Join(blocks, "\n\n"),
			Links:         links,
			Records:       []map[string]any{rec},
			Total:         wave2cIpIntPtr(1),
			Returned:      wave2cIpIntPtr(1),
			Truncated:     wave2cIpBoolPtr(false),
		}, true
	}

	// 2. Collection / Search results ([]results or content.results)
	var resultsArr []any
	if arr, okR := obj["results"].([]any); okR {
		resultsArr = arr
	} else if contentObj, okC := obj["content"].(map[string]any); okC {
		if arr, okCR := contentObj["results"].([]any); okCR {
			resultsArr = arr
		}
	}
	if len(resultsArr) == 0 {
		return nil, false
	}

	totalCount := len(resultsArr)
	if pg, okPG := obj["pagination"].(map[string]any); okPG {
		if tot, okT := wave2cIpParseInt(pg["total"]); okT && tot > totalCount {
			totalCount = tot
		}
	} else if tot, okT := wave2cIpParseInt(obj["total"]); okT && tot > totalCount {
		totalCount = tot
	}

	var recs []map[string]any
	var rows [][]string
	var links []string
	seenLinks := make(map[string]bool)

	for _, el := range resultsArr {
		if len(recs) >= wave2cIpArchivesMaxRecords {
			break
		}
		m, okM := el.(map[string]any)
		if !okM {
			continue
		}
		title := wave2cIpPlain(m["title"], 240)
		itemURL := SanitizeSchemaHTTPSURL(wave2cIpFirstNonEmpty(
			jsonScalarToString(m["url"]),
			jsonScalarToString(m["id"]),
		), origURL)
		date := wave2cIpNormalizeDate(jsonScalarToString(m["date"]))
		if date == "" {
			date = wave2cIpPlain(m["date"], 48)
		}
		contrib := wave2cIpJoinStringList(m["contributor"], 3, 100)
		if title == "" && itemURL == "" {
			continue
		}
		rec := map[string]any{
			"source": source,
		}
		if title != "" {
			rec["title"] = title
		}
		if date != "" {
			rec["date"] = date
		}
		if contrib != "" {
			rec["contributors"] = contrib
		}
		if itemURL != "" {
			rec["url"] = itemURL
			if !seenLinks[itemURL] {
				seenLinks[itemURL] = true
				links = append(links, itemURL)
			}
		}
		recs = append(recs, rec)
		rows = append(rows, []string{title, date, contrib, itemURL})
	}
	if len(recs) == 0 {
		return nil, false
	}
	colTitle := wave2cIpFirstNonEmpty(wave2cIpPlain(obj["title"], 200), defaultHeading)
	blocks := []string{
		"# " + escapeDeclMarkdownBrackets(colTitle),
		fmt.Sprintf("- **Returned**: %d of %d items", len(recs), totalCount),
		"## Items\n\n" + formatDeclarativeGFMTable([]string{"Title", "Date", "Contributors", "URL"}, rows),
	}
	truncated := totalCount > len(recs)
	doc := &DeclarativeFormattedDoc{
		Title:     colTitle,
		Markdown:  strings.Join(blocks, "\n\n"),
		Links:     links,
		Records:   recs,
		Total:     wave2cIpIntPtr(totalCount),
		Returned:  wave2cIpIntPtr(len(recs)),
		Truncated: wave2cIpBoolPtr(truncated),
	}
	if truncated {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return doc, true
}

func wave2cIpFirstNonEmptyVal(a, b any) any {
	if a != nil {
		return a
	}
	return b
}

// ── #127 National Archives (NARA) JSON Formatter ──────────────────────────────────────────────────

func wave2cIpFormatNationalArchivesJSON(parsed any, _ string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2cIpIsGenericJSONError(obj) {
		return nil, false
	}

	var hitsObj map[string]any
	if bodyObj, okB := obj["body"].(map[string]any); okB {
		if ho, okH := bodyObj["hits"].(map[string]any); okH {
			hitsObj = ho
		}
	}
	if hitsObj == nil {
		if ho, okH := obj["hits"].(map[string]any); okH {
			hitsObj = ho
		}
	}

	var sources []map[string]any
	totalCount := 0
	if hitsObj != nil {
		if totObj, okT := hitsObj["total"].(map[string]any); okT {
			if v, okV := wave2cIpParseInt(totObj["value"]); okV {
				totalCount = v
			}
		} else if v, okV := wave2cIpParseInt(hitsObj["total"]); okV {
			totalCount = v
		}
		if hitsArr, okArr := hitsObj["hits"].([]any); okArr {
			for _, h := range hitsArr {
				if hm, okHM := h.(map[string]any); okHM {
					if src, okSrc := hm["_source"].(map[string]any); okSrc && len(src) > 0 {
						sources = append(sources, src)
					} else {
						sources = append(sources, hm)
					}
				}
			}
		}
	} else if obj["naId"] != nil || obj["title"] != nil {
		sources = append(sources, obj)
		totalCount = 1
	}

	if len(sources) == 0 {
		return nil, false
	}
	if totalCount < len(sources) {
		totalCount = len(sources)
	}

	var recs []map[string]any
	var rows [][]string
	var links []string
	seenLinks := make(map[string]bool)

	for _, src := range sources {
		if len(recs) >= wave2cIpArchivesMaxRecords {
			break
		}
		recInner, _ := src["record"].(map[string]any)
		if recInner == nil {
			recInner = src
		}
		naID := wave2cIpPlain(wave2cIpFirstNonEmpty(jsonScalarToString(src["naId"]), jsonScalarToString(recInner["naId"])), 32)
		if naID != "" && !wave2cIpRxDigits.MatchString(naID) {
			naID = ""
		}
		title := wave2cIpPlain(wave2cIpFirstNonEmpty(jsonScalarToString(src["title"]), jsonScalarToString(recInner["title"])), 240)
		level := wave2cIpPlain(wave2cIpFirstNonEmpty(jsonScalarToString(src["levelOfDescription"]), jsonScalarToString(recInner["levelOfDescription"])), 64)
		scope := wave2cIpPlain(wave2cIpFirstNonEmpty(jsonScalarToString(src["scopeAndContentNote"]), jsonScalarToString(recInner["scopeAndContentNote"])), 500)
		rg := wave2cIpPlain(wave2cIpFirstNonEmpty(jsonScalarToString(src["recordGroup"]), jsonScalarToString(recInner["recordGroupNumber"])), 64)
		if naID == "" && title == "" {
			continue
		}
		rec := map[string]any{
			"source": "national-archives",
		}
		if naID != "" {
			rec["naId"] = naID
			u := "https://catalog.archives.gov/id/" + url.PathEscape(naID)
			rec["url"] = u
			if !seenLinks[u] {
				seenLinks[u] = true
				links = append(links, u)
			}
		}
		if title != "" {
			rec["title"] = title
		}
		if level != "" {
			rec["levelOfDescription"] = level
		}
		if rg != "" {
			rec["recordGroup"] = rg
		}
		if scope != "" && len(sources) == 1 {
			rec["scopeAndContentNote"] = scope
		}
		recs = append(recs, rec)
		rows = append(rows, []string{naID, title, level, rg})
	}
	if len(recs) == 0 {
		return nil, false
	}

	docTitle := "U.S. National Archives Catalog"
	var desc string
	if len(recs) == 1 {
		if t, _ := recs[0]["title"].(string); t != "" {
			docTitle = t
		} else if id, _ := recs[0]["naId"].(string); id != "" {
			docTitle = "NARA Record " + id
		}
		desc, _ = recs[0]["scopeAndContentNote"].(string)
	}
	blocks := []string{
		"# " + escapeDeclMarkdownBrackets(docTitle),
		fmt.Sprintf("- **Returned**: %d of %d archival records", len(recs), totalCount),
		"## Archival Records\n\n" + formatDeclarativeGFMTable([]string{"NAID", "Title", "Level", "Record Group"}, rows),
	}
	if desc != "" {
		blocks = append(blocks, "## Scope & Content\n\n"+escapeDeclMarkdownBlock(desc))
	}
	truncated := totalCount > len(recs)
	doc := &DeclarativeFormattedDoc{
		Title:       docTitle,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     recs,
		Total:       wave2cIpIntPtr(totalCount),
		Returned:    wave2cIpIntPtr(len(recs)),
		Truncated:   wave2cIpBoolPtr(truncated),
	}
	if truncated {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return doc, true
}

// ── #128 DPLA JSON Formatter ──────────────────────────────────────────────────────────────────────

func wave2cIpFormatDplaJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2cIpIsGenericJSONError(obj) {
		return nil, false
	}

	var docsArr []any
	if arr, hasDocs := obj["docs"].([]any); hasDocs {
		docsArr = arr
	} else if obj["sourceResource"] != nil && obj["id"] != nil {
		docsArr = []any{obj}
	}
	if len(docsArr) == 0 {
		return nil, false
	}

	totalCount := len(docsArr)
	if c, okC := wave2cIpParseInt(obj["count"]); okC && c > totalCount {
		totalCount = c
	}

	var recs []map[string]any
	var rows [][]string
	var links []string
	seenLinks := make(map[string]bool)

	for _, el := range docsArr {
		if len(recs) >= wave2cIpArchivesMaxRecords {
			break
		}
		m, okM := el.(map[string]any)
		if !okM {
			continue
		}
		id := wave2cIpPlain(m["id"], 80)
		sr, _ := m["sourceResource"].(map[string]any)
		var title, creator, dateStr, itemType, desc string
		if sr != nil {
			title = wave2cIpJoinStringList(sr["title"], 2, 200)
			creator = wave2cIpJoinStringList(sr["creator"], 3, 100)
			dateStr = wave2cIpNormalizeDate(wave2cIpJoinStringList(sr["date"], 1, 48))
			if dateStr == "" {
				dateStr = wave2cIpJoinStringList(sr["date"], 1, 48)
			}
			itemType = wave2cIpJoinStringList(sr["type"], 3, 48)
			desc = wave2cIpJoinStringList(sr["description"], 2, 400)
		}
		var provider string
		if provObj, okP := m["provider"].(map[string]any); okP {
			provider = wave2cIpPlain(provObj["name"], 120)
		}
		dataProvider := wave2cIpPlain(m["dataProvider"], 120)
		shownAt := SanitizeSchemaHTTPSURL(jsonScalarToString(m["isShownAt"]), origURL)
		dplaURL := ""
		if id != "" {
			dplaURL = "https://dp.la/item/" + url.PathEscape(id)
		}
		if id == "" && title == "" {
			continue
		}
		rec := map[string]any{
			"source": "dpla",
		}
		if id != "" {
			rec["id"] = id
		}
		if title != "" {
			rec["title"] = title
		}
		if creator != "" {
			rec["creator"] = creator
		}
		if dateStr != "" {
			rec["date"] = dateStr
		}
		if itemType != "" {
			rec["type"] = itemType
		}
		if dataProvider != "" {
			rec["dataProvider"] = dataProvider
		}
		if provider != "" {
			rec["provider"] = provider
		}
		if desc != "" && len(docsArr) == 1 {
			rec["description"] = desc
		}
		if link := wave2cIpFirstNonEmpty(shownAt, dplaURL); link != "" {
			rec["url"] = link
			if !seenLinks[link] {
				seenLinks[link] = true
				links = append(links, link)
			}
		}
		recs = append(recs, rec)
		rows = append(rows, []string{
			title,
			creator,
			dateStr,
			wave2cIpFirstNonEmpty(dataProvider, provider),
			itemType,
		})
	}
	if len(recs) == 0 {
		return nil, false
	}

	docTitle := "Digital Public Library of America (DPLA)"
	var docAuthor, docDate, docDesc string
	if len(recs) == 1 {
		if t, _ := recs[0]["title"].(string); t != "" {
			docTitle = t
		}
		docAuthor, _ = recs[0]["creator"].(string)
		if dt, _ := recs[0]["date"].(string); dt != "" {
			docDate = wave2cIpNormalizeDate(dt)
		}
		docDesc, _ = recs[0]["description"].(string)
	}
	blocks := []string{
		"# " + escapeDeclMarkdownBrackets(docTitle),
		fmt.Sprintf("- **Returned**: %d of %d items", len(recs), totalCount),
		"## DPLA Items\n\n" + formatDeclarativeGFMTable([]string{"Title", "Creator", "Date", "Provider", "Type"}, rows),
	}
	if docDesc != "" {
		blocks = append(blocks, "## Description\n\n"+escapeDeclMarkdownBlock(docDesc))
	}
	truncated := totalCount > len(recs)
	doc := &DeclarativeFormattedDoc{
		Title:         docTitle,
		Description:   docDesc,
		Author:        docAuthor,
		PublishedTime: docDate,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       recs,
		Total:         wave2cIpIntPtr(totalCount),
		Returned:      wave2cIpIntPtr(len(recs)),
		Truncated:     wave2cIpBoolPtr(truncated),
	}
	if truncated {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return doc, true
}

// ── #129 Smithsonian Open Access JSON Formatter ───────────────────────────────────────────────────

func wave2cIpFormatSmithsonianJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2cIpIsGenericJSONError(obj) {
		return nil, false
	}
	if rc, okRC := wave2cIpParseInt(obj["responseCode"]); okRC && rc != 1 {
		return nil, false
	}
	resp, okResp := obj["response"].(map[string]any)
	if !okResp || resp == nil {
		return nil, false
	}

	var items []any
	totalCount := 0
	if rowsArr, hasRows := resp["rows"].([]any); hasRows {
		if len(rowsArr) == 0 {
			return nil, false
		}
		items = rowsArr
		if rc, okRC := wave2cIpParseInt(resp["rowCount"]); okRC && rc > len(rowsArr) {
			totalCount = rc
		} else {
			totalCount = len(rowsArr)
		}
	} else if resp["id"] != nil || resp["title"] != nil {
		items = []any{resp}
		totalCount = 1
	} else {
		return nil, false
	}

	var recs []map[string]any
	var rows [][]string
	var links []string
	seenLinks := make(map[string]bool)

	for _, el := range items {
		if len(recs) >= wave2cIpArchivesMaxRecords {
			break
		}
		m, okM := el.(map[string]any)
		if !okM {
			continue
		}
		id := wave2cIpPlain(m["id"], 120)
		title := wave2cIpPlain(m["title"], 240)
		unitCode := wave2cIpPlain(m["unitCode"], 32)
		itemType := wave2cIpPlain(m["type"], 48)
		slugURL := wave2cIpPlain(m["url"], 160)

		var dataSource, recLink, dateVal, topicVal string
		if content, okC := m["content"].(map[string]any); okC {
			if dnr, okDNR := content["descriptiveNonRepeating"].(map[string]any); okDNR {
				if title == "" {
					if tObj, okTO := dnr["title"].(map[string]any); okTO {
						title = wave2cIpPlain(tObj["content"], 240)
					}
				}
				dataSource = wave2cIpPlain(dnr["data_source"], 140)
				recLink = SanitizeSchemaHTTPSURL(jsonScalarToString(dnr["record_link"]), origURL)
			}
			if ft, okFT := content["freetext"].(map[string]any); okFT {
				dateVal = wave2cIpSmithsonianFreetextFirst(ft["date"])
				topicVal = wave2cIpSmithsonianFreetextFirst(ft["topic"])
			}
		}
		if recLink == "" && slugURL != "" {
			recLink = "https://www.si.edu/object/" + url.PathEscape(slugURL)
		}
		if id == "" && title == "" {
			continue
		}
		rec := map[string]any{
			"source": "smithsonian-open-access",
		}
		if id != "" {
			rec["id"] = id
		}
		if title != "" {
			rec["title"] = title
		}
		if unitCode != "" {
			rec["unitCode"] = unitCode
		}
		if itemType != "" {
			rec["type"] = itemType
		}
		if dataSource != "" {
			rec["dataSource"] = dataSource
		}
		if dateVal != "" {
			rec["date"] = dateVal
		}
		if topicVal != "" {
			rec["topic"] = topicVal
		}
		if recLink != "" {
			rec["url"] = recLink
			if !seenLinks[recLink] {
				seenLinks[recLink] = true
				links = append(links, recLink)
			}
		}
		recs = append(recs, rec)
		rows = append(rows, []string{
			title,
			wave2cIpFirstNonEmpty(dataSource, unitCode),
			dateVal,
			topicVal,
			id,
		})
	}
	if len(recs) == 0 {
		return nil, false
	}

	docTitle := "Smithsonian Open Access"
	if len(recs) == 1 {
		if t, _ := recs[0]["title"].(string); t != "" {
			docTitle = t
		}
	}
	blocks := []string{
		"# " + escapeDeclMarkdownBrackets(docTitle),
		fmt.Sprintf("- **Returned**: %d of %d objects", len(recs), totalCount),
		"## Objects\n\n" + formatDeclarativeGFMTable([]string{"Title", "Museum / Unit", "Date", "Topic", "ID"}, rows),
	}
	truncated := totalCount > len(recs)
	doc := &DeclarativeFormattedDoc{
		Title:     docTitle,
		Markdown:  strings.Join(blocks, "\n\n"),
		Links:     links,
		Records:   recs,
		Total:     wave2cIpIntPtr(totalCount),
		Returned:  wave2cIpIntPtr(len(recs)),
		Truncated: wave2cIpBoolPtr(truncated),
	}
	if truncated {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return doc, true
}

func wave2cIpSmithsonianFreetextFirst(v any) string {
	arr, ok := v.([]any)
	if !ok || len(arr) == 0 {
		return ""
	}
	if m, okM := arr[0].(map[string]any); okM {
		return wave2cIpPlain(m["content"], 120)
	}
	return ""
}

// ── #130 HathiTrust Bibliographic API JSON Formatter ──────────────────────────────────────────────

func wave2cIpFormatHathiTrustJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2cIpIsGenericJSONError(obj) {
		return nil, false
	}

	recordsMap, _ := obj["records"].(map[string]any)
	itemsArr, _ := obj["items"].([]any)

	// Critical Rule 8 negative guard: HathiTrust returns {"records": {}, "items": []} for unknown IDs!
	if len(recordsMap) == 0 && len(itemsArr) == 0 {
		return nil, false
	}

	// Deterministic key ordering for records map
	recKeys := make([]string, 0, len(recordsMap))
	for k := range recordsMap {
		recKeys = append(recKeys, k)
	}
	sort.Strings(recKeys)

	var recs []map[string]any
	var bullets []string
	var links []string
	seenLinks := make(map[string]bool)
	var firstTitle, firstYear string

	for _, rk := range recKeys {
		if len(recs) >= wave2cIpArchivesMaxRecords {
			break
		}
		rm, okRM := recordsMap[rk].(map[string]any)
		if !okRM {
			continue
		}
		recURL := SanitizeSchemaHTTPSURL(jsonScalarToString(rm["recordURL"]), origURL)
		title := ""
		if titles, okT := rm["titles"].([]any); okT && len(titles) > 0 {
			title = wave2cIpPlain(titles[0], 240)
		}
		if firstTitle == "" && title != "" {
			firstTitle = title
		}
		var isbns []string
		if rawISBNs, okI := rm["isbns"].([]any); okI {
			for _, iv := range rawISBNs {
				if v := wave2cIpValidateISBN(jsonScalarToString(iv)); v != "" {
					isbns = append(isbns, v)
					if len(isbns) >= 4 {
						break
					}
				}
			}
		}
		var issns []string
		if rawISSNs, okI := rm["issns"].([]any); okI {
			for _, iv := range rawISSNs {
				if v := wave2cIpValidateISSN(jsonScalarToString(iv)); v != "" {
					issns = append(issns, v)
					if len(issns) >= 4 {
						break
					}
				}
			}
		}
		var oclcs []string
		if rawOCLCs, okO := rm["oclcs"].([]any); okO {
			for _, ov := range rawOCLCs {
				if v := wave2cIpValidateOCLC(jsonScalarToString(ov)); v != "" {
					oclcs = append(oclcs, v)
					if len(oclcs) >= 4 {
						break
					}
				}
			}
		}
		var lccns []string
		if rawLCCNs, okL := rm["lccns"].([]any); okL {
			for _, lv := range rawLCCNs {
				if v := wave2cIpValidateLCCN(jsonScalarToString(lv)); v != "" {
					lccns = append(lccns, v)
					if len(lccns) >= 4 {
						break
					}
				}
			}
		}
		pubYear := ""
		if pd, okPD := rm["publishDates"].([]any); okPD && len(pd) > 0 {
			pubYear = wave2cIpNormalizeDate(jsonScalarToString(pd[0]))
		}
		if firstYear == "" && pubYear != "" {
			firstYear = pubYear
		}

		rec := map[string]any{
			"source":   "hathitrust",
			"recordId": rk,
		}
		if title != "" {
			rec["title"] = title
		}
		if recURL != "" {
			rec["url"] = recURL
			if !seenLinks[recURL] {
				seenLinks[recURL] = true
				links = append(links, recURL)
			}
		}
		if len(isbns) > 0 {
			rec["isbns"] = isbns
		}
		if len(issns) > 0 {
			rec["issns"] = issns
		}
		if len(oclcs) > 0 {
			rec["oclcs"] = oclcs
		}
		if len(lccns) > 0 {
			rec["lccns"] = lccns
		}
		if pubYear != "" {
			rec["publishDate"] = pubYear
		}
		recs = append(recs, rec)

		if len(bullets) < 8 {
			bullets = append(bullets, "- **Record ID**: `"+wave2cIpPlain(rk, 32)+"`")
			if pubYear != "" {
				bullets = append(bullets, "- **Published**: "+pubYear)
			}
			if len(isbns) > 0 {
				bullets = append(bullets, "- **ISBN**: `"+strings.Join(isbns, "`, `")+"`")
			}
			if len(oclcs) > 0 {
				bullets = append(bullets, "- **OCLC**: `"+strings.Join(oclcs, "`, `")+"`")
			}
			if len(lccns) > 0 {
				bullets = append(bullets, "- **LCCN**: `"+strings.Join(lccns, "`, `")+"`")
			}
		}
	}

	var rows [][]string
	for _, it := range itemsArr {
		if len(rows) >= wave2cIpArchivesMaxRecords {
			break
		}
		im, okIM := it.(map[string]any)
		if !okIM {
			continue
		}
		htid := wave2cIpPlain(im["htid"], 80)
		orig := wave2cIpPlain(im["orig"], 120)
		rights := wave2cIpPlain(wave2cIpFirstNonEmpty(jsonScalarToString(im["usRightsString"]), jsonScalarToString(im["rightsCode"])), 80)
		lastUpd := wave2cIpNormalizeDate(jsonScalarToString(im["lastUpdate"]))
		itemURL := SanitizeSchemaHTTPSURL(jsonScalarToString(im["itemURL"]), origURL)
		if htid == "" && itemURL == "" {
			continue
		}
		if itemURL != "" && !seenLinks[itemURL] {
			seenLinks[itemURL] = true
			links = append(links, itemURL)
		}
		rows = append(rows, []string{htid, orig, rights, lastUpd, itemURL})
		if len(recs) < wave2cIpArchivesMaxRecords {
			itemRec := map[string]any{
				"source": "hathitrust",
				"htid":   htid,
			}
			if orig != "" {
				itemRec["institution"] = orig
			}
			if rights != "" {
				itemRec["rights"] = rights
			}
			if lastUpd != "" {
				itemRec["lastUpdate"] = lastUpd
			}
			if itemURL != "" {
				itemRec["url"] = itemURL
			}
			recs = append(recs, itemRec)
		}
	}

	if len(recs) == 0 {
		return nil, false
	}

	docTitle := wave2cIpFirstNonEmpty(firstTitle, "HathiTrust Digital Library Record")
	blocks := []string{"# " + escapeDeclMarkdownBrackets(docTitle)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if len(rows) > 0 {
		blocks = append(blocks, "## Volumes\n\n"+formatDeclarativeGFMTable([]string{"HTID", "Institution", "Rights", "Updated", "URL"}, rows))
	}
	totalCount := len(recordsMap) + len(itemsArr)
	truncated := len(itemsArr) > len(rows)
	doc := &DeclarativeFormattedDoc{
		Title:         docTitle,
		PublishedTime: firstYear,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       recs,
		Total:         wave2cIpIntPtr(totalCount),
		Returned:      wave2cIpIntPtr(len(recs)),
		Truncated:     wave2cIpBoolPtr(truncated),
	}
	if truncated {
		doc.NextCursor = strconv.Itoa(len(rows))
	}
	return doc, true
}

// ── Group C HTML Fallback Extractors & Negative Guards ────────────────────────────────────────────

func wave2cIpHasNegativeURL(baseURL string) bool {
	uLower := strings.ToLower(strings.TrimSpace(baseURL))
	if uLower == "" {
		return false
	}
	if strings.Contains(uLower, "/404") ||
		strings.Contains(uLower, "/not-found") ||
		strings.Contains(uLower, "/maintenance") ||
		strings.Contains(uLower, "error=true") {
		return true
	}
	pathOnly := uLower
	if schemeIdx := strings.Index(pathOnly, "://"); schemeIdx >= 0 {
		rest := pathOnly[schemeIdx+3:]
		if slashIdx := strings.IndexByte(rest, '/'); slashIdx >= 0 {
			pathOnly = rest[slashIdx:]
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
		strings.HasSuffix(pathOnly, "/error.htm")
}

func wave2cIpIsNegativeTitle(title string) bool {
	if title == "" {
		return false
	}
	return wave2cIpRxNotFoundTitle.MatchString(title) ||
		wave2cIpRxMaintTitle.MatchString(title) ||
		wave2cIpRxErrorTitle.MatchString(title)
}

func wave2cIpExtractTitleQuick(probe string) string {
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

func wave2cIpHasNegativeShell(rawHTML, baseURL string) bool {
	if len(rawHTML) == 0 || wave2cIpHasNegativeURL(baseURL) {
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
		indexFoldASCIIExtract(probe, "<title>error 403 forbidden</title>") >= 0 ||
		indexFoldASCIIExtract(probe, "you don't have permission to access") >= 0 ||
		indexFoldASCIIExtract(probe, "the requested url was rejected") >= 0 ||
		indexFoldASCIIExtract(probe, "attention required! | cloudflare") >= 0 ||
		indexFoldASCIIExtract(probe, "smithsonian request verification") >= 0 ||
		indexFoldASCIIExtract(probe, "x-amzn-waf-action") >= 0 ||
		indexFoldASCIIExtract(probe, "challenge.js") >= 0 ||
		indexFoldASCIIExtract(probe, "invalid api key") >= 0 {
		return true
	}
	if title := wave2cIpExtractTitleQuick(probe); wave2cIpIsNegativeTitle(title) {
		return true
	}
	// Empty SPA shell guard (React/Next/Vue/Angular/USPTO PPUBS `<div class="layout">`)
	hasStructuralContent := indexFoldASCIIExtract(probe, "<article") >= 0 ||
		indexFoldASCIIExtract(probe, "<table") >= 0 ||
		indexFoldASCIIExtract(probe, "<h1") >= 0 ||
		indexFoldASCIIExtract(probe, "application/ld+json") >= 0
	if !hasStructuralContent &&
		(indexFoldASCIIExtract(probe, `<div id="root"></div>`) >= 0 ||
			indexFoldASCIIExtract(probe, `<div id="app"></div>`) >= 0 ||
			indexFoldASCIIExtract(probe, `<div id="__next"></div>`) >= 0 ||
			indexFoldASCIIExtract(probe, `<app-root></app-root>`) >= 0 ||
			indexFoldASCIIExtract(probe, `<app-root>`) >= 0 ||
			indexFoldASCIIExtract(probe, `<div class="layout"></div>`) >= 0 ||
			indexFoldASCIIExtract(probe, `<div class="layout">`) >= 0) {
		if len(rawHTML) < 32768 {
			return true
		}
	}
	return false
}

func wave2cIpExtractTsdrHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave2cIpArchivesMaxHTMLBytes)
	if doc == nil {
		return nil
	}
	kv := make(map[string]string)
	var orderedKeys []string
	rows := doc.Select(".row", 120)
	for _, r := range rows {
		kNode := r.First(".key")
		vNode := r.First(".value")
		if kNode == nil || vNode == nil {
			continue
		}
		k := strings.TrimSuffix(SanitizeSchemaPlainField(kNode.Text(), 100), ":")
		v := SanitizeSchemaPlainField(vNode.Text(), 600)
		if k == "" || v == "" {
			continue
		}
		if _, exists := kv[k]; !exists {
			orderedKeys = append(orderedKeys, k)
		}
		kv[k] = v
	}

	mark := kv["Mark"]
	serial := wave2cIpValidateTSDRSerial(kv["US Serial Number"])
	regNum := wave2cIpValidateTSDRReg(kv["US Registration Number"])
	filingDate := wave2cIpNormalizeDate(kv["Application Filing Date"])
	regDate := wave2cIpNormalizeDate(kv["Registration Date"])
	status := wave2cIpFirstNonEmpty(kv["Status"], kv["TM5 Common Status Descriptor"])

	if mark == "" && serial == "" && regNum == "" {
		return wave2cIpExtractSpaGuardedGovHTML(rawHTML, baseURL, extractorID, "uspto-tsdr")
	}

	title := mark
	if title != "" && serial != "" {
		title = fmt.Sprintf("%s (SN %s)", mark, serial)
	} else if title == "" && serial != "" {
		title = "USPTO Trademark SN " + serial
	} else if title == "" && regNum != "" {
		title = "USPTO Trademark RN " + regNum
	}
	if title == "" || wave2cIpIsNegativeTitle(title) {
		return nil
	}

	var bullets []string
	for _, k := range orderedKeys {
		if len(bullets) >= 16 {
			break
		}
		v := kv[k]
		if v == "" {
			continue
		}
		bullets = append(bullets, "- **"+escapeDeclMarkdownBrackets(k)+"**: "+escapeDeclMarkdownBrackets(v))
	}
	if len(bullets) == 0 {
		return nil
	}

	rec := map[string]any{
		"source": "uspto-tsdr",
		"url":    baseURL,
	}
	if mark != "" {
		rec["mark"] = mark
	}
	if serial != "" {
		rec["serialNumber"] = serial
	}
	if regNum != "" {
		rec["registrationNumber"] = regNum
	}
	if filingDate != "" {
		rec["filingDate"] = filingDate
	}
	if regDate != "" {
		rec["registrationDate"] = regDate
	}
	if status != "" {
		rec["status"] = status
	}

	blocks := []string{
		"# " + escapeDeclMarkdownBrackets(title),
		strings.Join(bullets, "\n"),
	}
	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		PublishedTime: wave2cIpFirstNonEmpty(regDate, filingDate),
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         []string{baseURL},
		Records:       []map[string]any{rec},
		Total:         wave2cIpIntPtr(1),
		Returned:      wave2cIpIntPtr(1),
		Truncated:     wave2cIpBoolPtr(false),
	}
}

func wave2cIpExtractPpubsHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	lower := asciiLowerExtractString(rawHTML)
	if strings.Contains(lower, `<div class="layout">`) &&
		!strings.Contains(lower, "<h1") &&
		!strings.Contains(lower, "<form") &&
		!strings.Contains(lower, "<table") {
		return nil
	}
	return wave2cIpExtractSpaGuardedGovHTML(rawHTML, baseURL, extractorID, "uspto-ppubs")
}

func wave2cIpExtractTableBlock(doc *HTMLDoc) (string, int) {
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
	for rIdx := 1; rIdx < len(rows) && len(dataRows) < wave2cIpArchivesMaxRecords; rIdx++ {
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

func wave2cIpExtractSpaGuardedGovHTML(rawHTML, baseURL, extractorID, source string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave2cIpArchivesMaxHTMLBytes)
	if doc == nil {
		return nil
	}
	h1 := SanitizeSchemaPlainField(doc.Text("h1"), 256)
	ogTitle := SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "og:title"), 256)
	pageTitle := SanitizeSchemaPlainField(doc.Text("title"), 256)

	var ldTitle, ldDesc, ldAuthor, ldDate string
	for _, ld := range extractJSONLDObjectsDeclHTML(rawHTML, 12) {
		if ldTitle == "" {
			ldTitle = wave2cIpFirstNonEmpty(wave2cIpPlain(ld["name"], 240), wave2cIpPlain(ld["headline"], 240))
		}
		if ldDesc == "" {
			ldDesc = wave2cIpPlain(ld["description"], 1000)
		}
		if ldAuthor == "" {
			ldAuthor = wave2cIpJoinStringList(ld["author"], 3, 100)
		}
		if ldDate == "" {
			ldDate = wave2cIpNormalizeDate(wave2cIpFirstNonEmpty(
				jsonScalarToString(ld["datePublished"]),
				jsonScalarToString(ld["dateCreated"]),
			))
		}
	}

	title := wave2cIpFirstNonEmpty(ldTitle, h1, ogTitle, pageTitle)
	if title == "" || wave2cIpIsNegativeTitle(title) || wave2cIpRxGenericTitle.MatchString(title) {
		return nil
	}

	desc := wave2cIpFirstNonEmpty(
		ldDesc,
		SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "og:description"), 1000),
		SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "description"), 1000),
	)
	specs := doc.DLMap("dl")
	var bullets []string
	specKeys := make([]string, 0, len(specs))
	for k := range specs {
		specKeys = append(specKeys, k)
	}
	sort.Strings(specKeys)
	for _, k := range specKeys {
		if len(bullets) >= 12 {
			break
		}
		if v := SanitizeSchemaPlainField(specs[k], 200); v != "" {
			bullets = append(bullets, "- **"+escapeDeclMarkdownBrackets(k)+"**: "+escapeDeclMarkdownBrackets(v))
		}
	}

	var paras []string
	seen := make(map[string]bool)
	for _, p := range doc.Select("main p, article p, p", 20) {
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
	tableMD, _ := wave2cIpExtractTableBlock(doc)

	// Require genuine extracted content (never return empty shell with only a <title>)
	if desc == "" && len(bullets) == 0 && len(paras) == 0 && tableMD == "" {
		return nil
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if desc != "" {
		blocks = append(blocks, desc)
	}
	if tableMD != "" {
		blocks = append(blocks, tableMD)
	}
	if len(paras) > 0 {
		blocks = append(blocks, strings.Join(paras, "\n\n"))
	}

	rec := map[string]any{
		"source": source,
		"title":  title,
		"url":    baseURL,
	}
	if ldDate != "" {
		rec["publishedTime"] = ldDate
	}
	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Description:   desc,
		Author:        ldAuthor,
		PublishedTime: ldDate,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         []string{baseURL},
		Records:       []map[string]any{rec},
		Total:         wave2cIpIntPtr(1),
		Returned:      wave2cIpIntPtr(1),
		Truncated:     wave2cIpBoolPtr(false),
	}
}

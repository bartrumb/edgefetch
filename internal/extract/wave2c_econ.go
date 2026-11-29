package extract

import (
	"encoding/json"
	"fmt"
	stdhtml "html"
	"math"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	wave2cEconMaxRecords   = 25
	wave2cEconMaxJSONBytes = 4 * 1024 * 1024
	wave2cEconMaxHTMLBytes = 512 * 1024
)

var (
	wave2cEconRxNotFoundTitle = newLazyRegexp(`(?i)(?:^|\b)(?:404|page\s+not\s+found|not\s+found|error\s*404|we\s+couldn'?t\s+find\s+that\s+page|access\s+denied|request\s+rejected|missing\s+key|invalid\s+(?:api\s+)?key|attention\s+required|just\s+a\s+moment)(?:\b|$)`)
	wave2cEconRxMaintTitle    = newLazyRegexp(`(?i)(?:scheduled\s+maintenance|temporarily\s+unavailable|service\s+unavailable|site\s+maintenance|under\s+maintenance|503\s+service)`)
	wave2cEconRxErrorTitle    = newLazyRegexp(`(?i)^(?:(?:(?:403|404|500|502|503)\s+)?(?:internal\s+)?server\s+error|application\s+error|system\s+error|unexpected\s+error|error\s+page|(?:403|404|500|502|503|http\s+\d{3})\s+error|error\s+(?:403|404|500|502|503)|error)(?:\s*[|\-\x{2013}\x{2014}:]\s*.*)?$|^.*(?:\s*[|\-\x{2013}\x{2014}:]\s*error(?:\s*-\s*st\.\s*louis\s*fed)?)$`)
	wave2cEconRxISODatePrefix = newLazyRegexp(`^\d{4}-(?:0[1-9]|1[0-2])-(?:0[1-9]|[12]\d|3[01])(?:$|T\d{2}:\d{2}(?::\d{2})?(?:\.\d+)?(?:Z|[+-]\d{2}:?\d{2})?$| \d{2}:\d{2}(?::\d{2})?)`)
	wave2cEconRxSlashDate     = newLazyRegexp(`^(\d{1,2})/(\d{1,2})/(\d{4})$`)
	wave2cEconRxGenericTitle  = newLazyRegexp(`(?i)^\s*(?:home|index|untitled|loading(?:\.\.\.)?|welcome|careers?|job\s+details?)\s*[:.!]?\s*$`)
	wave2cEconRxTitleSplit    = newLazyRegexp(`\s*:\s+|\s+:\s*|\s*\|\s*|\s+[-\x{2013}\x{2014}]\s+`)
)

// IsWave2cEconJSONMode reports whether mode is handled by the Category K Economy & Statistics JSON formatter.
func IsWave2cEconJSONMode(mode string) bool {
	switch mode {
	case "fred_json",
		"bls_json",
		"bea_json",
		"census_json",
		"eia_json",
		"usda_fdc_json",
		"usda_nass_json",
		"college_scorecard_json",
		"nces_ipeds_json":
		return true
	default:
		return false
	}
}

// FormatWave2cEconJSONMode formats a Category K Economy & Statistics JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave2cEconJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := wave2cEconFormatJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// IsWave2cEconHTMLMode reports whether mode is handled by the Category K Economy & Statistics HTML extractor.
func IsWave2cEconHTMLMode(mode string) bool {
	switch mode {
	case "fred_html",
		"bls_html",
		"bea_html",
		"census_html",
		"eia_html",
		"usda_fdc_html",
		"college_scorecard_html",
		"nces_ipeds_html":
		return true
	default:
		return false
	}
}

// RunWave2cEconHTMLMode executes a Category K HTML fallback extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunWave2cEconHTMLMode(mode string, rawHTML string, baseURL string) (string, bool) {
	res := wave2cEconRunHTMLResult(mode, rawHTML, baseURL, wave2cEconDefaultExtractorIDForHTMLMode(mode))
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

func wave2cEconDefaultExtractorIDForHTMLMode(mode string) string {
	switch mode {
	case "fred_html":
		return "fred"
	case "bls_html":
		return "bls"
	case "bea_html":
		return "bea"
	case "census_html":
		return "census"
	case "eia_html":
		return "eia"
	case "usda_fdc_html":
		return "usda-nass-fdc"
	case "college_scorecard_html":
		return "college-scorecard"
	case "nces_ipeds_html":
		return "nces-ipeds"
	default:
		return ""
	}
}

func wave2cEconFormatJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave2cEconJSONMode(mode) {
		return nil, false
	}
	if len(raw) == 0 || len(raw) > wave2cEconMaxJSONBytes {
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
	case "fred_json":
		doc, handled = wave2cEconFormatFredJSON(parsed, params, origURL)
	case "bls_json":
		doc, handled = wave2cEconFormatBlsJSON(parsed, origURL)
	case "bea_json":
		doc, handled = wave2cEconFormatBeaJSON(parsed, origURL)
	case "census_json":
		doc, handled = wave2cEconFormatCensusJSON(parsed, origURL)
	case "eia_json":
		doc, handled = wave2cEconFormatEiaJSON(parsed, origURL)
	case "usda_fdc_json":
		doc, handled = wave2cEconFormatUsdaFdcJSON(parsed, origURL)
	case "usda_nass_json":
		doc, handled = wave2cEconFormatUsdaNassJSON(parsed, origURL)
	case "college_scorecard_json":
		doc, handled = wave2cEconFormatCollegeScorecardJSON(parsed, origURL)
	case "nces_ipeds_json":
		doc, handled = wave2cEconFormatNcesIpedsJSON(parsed, origURL)
	}
	if !handled || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return wave2cEconFinalizeDoc(doc), true
}

func wave2cEconRunHTMLResult(mode string, rawHTML string, baseURL string, extractorID string) *DeclarativePostFetchResult {
	if !IsWave2cEconHTMLMode(mode) || rawHTML == "" || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if wave2cEconHasNegativeShell(rawHTML, baseURL) {
		return nil
	}
	if extractorID == "" {
		extractorID = wave2cEconDefaultExtractorIDForHTMLMode(mode)
	}
	switch mode {
	case "fred_html":
		return wave2cEconExtractFredHTML(rawHTML, baseURL, extractorID)
	case "bls_html":
		return wave2cEconExtractGenericGovHTML(rawHTML, baseURL, extractorID, "bls")
	case "bea_html":
		return wave2cEconExtractGenericGovHTML(rawHTML, baseURL, extractorID, "bea")
	case "census_html":
		return wave2cEconExtractCensusHTML(rawHTML, baseURL, extractorID)
	case "eia_html":
		return wave2cEconExtractGenericGovHTML(rawHTML, baseURL, extractorID, "eia")
	case "usda_fdc_html":
		return wave2cEconExtractSpaGuardedHTML(rawHTML, baseURL, extractorID, "usda-fdc")
	case "college_scorecard_html":
		return wave2cEconExtractSpaGuardedHTML(rawHTML, baseURL, extractorID, "college-scorecard")
	case "nces_ipeds_html":
		return wave2cEconExtractNcesIpedsHTML(rawHTML, baseURL, extractorID)
	default:
		return nil
	}
}

func wave2cEconIntPtr(n int) *int {
	v := n
	return &v
}

func wave2cEconBoolPtr(b bool) *bool {
	v := b
	return &v
}

func wave2cEconPlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(jsonScalarToString(v), maxLen)
}

func wave2cEconFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func wave2cEconParseFloat(v any) (float64, bool) {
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
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	return f, true
}

func wave2cEconFormatInt(v any) string {
	f, ok := wave2cEconParseFloat(v)
	if !ok {
		return ""
	}
	return strconv.FormatInt(int64(math.Round(f)), 10)
}

func wave2cEconFormatPct(v any) string {
	f, ok := wave2cEconParseFloat(v)
	if !ok || f < 0 || f > 1 {
		return ""
	}
	return fmt.Sprintf("%.1f%%", f*100)
}

func wave2cEconFormatUSD(v any) string {
	f, ok := wave2cEconParseFloat(v)
	if !ok || f < 0 {
		return ""
	}
	return "$" + wave2cEconCommaInt(int64(math.Round(f)))
}

func wave2cEconCommaInt(n int64) string {
	sign := ""
	if n < 0 {
		sign = "-"
		n = -n
	}
	s := strconv.FormatInt(n, 10)
	if len(s) <= 3 {
		return sign + s
	}
	var b strings.Builder
	rem := len(s) % 3
	if rem > 0 {
		b.WriteString(s[:rem])
	}
	for i := rem; i < len(s); i += 3 {
		if b.Len() > 0 {
			b.WriteByte(',')
		}
		b.WriteString(s[i : i+3])
	}
	return sign + b.String()
}

func wave2cEconNormalizeDate(raw string) string {
	s := SanitizeSchemaPlainField(raw, 64)
	if s == "" {
		return ""
	}
	if wave2cEconRxISODatePrefix.MatchString(s) {
		if _, err := time.Parse("2006-01-02", s[:10]); err == nil {
			return s
		}
		return ""
	}
	if m := wave2cEconRxSlashDate.FindStringSubmatch(s); len(m) == 4 {
		mo, _ := strconv.Atoi(m[1])
		dy, _ := strconv.Atoi(m[2])
		yr, _ := strconv.Atoi(m[3])
		if yr >= 1700 && yr <= 2100 && mo >= 1 && mo <= 12 && dy >= 1 && dy <= 31 {
			cand := fmt.Sprintf("%04d-%02d-%02d", yr, mo, dy)
			if _, err := time.Parse("2006-01-02", cand); err == nil {
				return cand
			}
		}
	}
	return ""
}

func wave2cEconExtractQueryParam(rawURL string, keys ...string) string {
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

func wave2cEconIsGenericJSONError(obj map[string]any) bool {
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
	if ec, ok := wave2cEconParseFloat(obj["error_code"]); ok && ec >= 400 {
		return true
	}
	return false
}

func wave2cEconFinalizeDoc(doc *DeclarativeFormattedDoc) *DeclarativeFormattedDoc {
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

func wave2cEconLookupFlatOrNested(obj map[string]any, dottedKey string, nestedPath ...string) any {
	if obj == nil {
		return nil
	}
	if dottedKey != "" {
		if v, exists := obj[dottedKey]; exists && v != nil {
			return v
		}
	}
	cur := any(obj)
	for _, seg := range nestedPath {
		m, ok := cur.(map[string]any)
		if !ok || m == nil {
			return nil
		}
		v, exists := m[seg]
		if !exists || v == nil {
			return nil
		}
		cur = v
	}
	return cur
}

// ── #87 FRED JSON Formatter ───────────────────────────────────────────────────────────────────────

func wave2cEconFormatFredJSON(parsed any, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2cEconIsGenericJSONError(obj) {
		return nil, false
	}

	seriesID := wave2cEconFirstNonEmpty(
		params["seriesId"],
		wave2cEconExtractQueryParam(origURL, "series_id"),
	)

	// 1. /fred/series/observations
	if obsRaw, hasObs := obj["observations"].([]any); hasObs {
		if len(obsRaw) == 0 {
			return nil, false
		}
		totalCount := len(obsRaw)
		if c, okC := wave2cEconParseFloat(obj["count"]); okC && int(c) > totalCount {
			totalCount = int(c)
		}
		units := wave2cEconPlain(obj["units"], 64)
		obsStart := wave2cEconNormalizeDate(jsonScalarToString(obj["observation_start"]))
		obsEnd := wave2cEconNormalizeDate(jsonScalarToString(obj["observation_end"]))

		var recs []map[string]any
		var rows [][]string
		for _, item := range obsRaw {
			if len(recs) >= wave2cEconMaxRecords {
				break
			}
			m, okM := item.(map[string]any)
			if !okM {
				continue
			}
			dateVal := wave2cEconNormalizeDate(jsonScalarToString(m["date"]))
			if dateVal == "" {
				dateVal = wave2cEconPlain(m["date"], 32)
			}
			val := wave2cEconPlain(m["value"], 64)
			if dateVal == "" && val == "" {
				continue
			}
			rec := map[string]any{
				"source": "fred",
				"date":   dateVal,
				"value":  val,
			}
			if seriesID != "" {
				rec["seriesId"] = seriesID
			}
			if rs := wave2cEconNormalizeDate(jsonScalarToString(m["realtime_start"])); rs != "" {
				rec["realtimeStart"] = rs
			}
			if re := wave2cEconNormalizeDate(jsonScalarToString(m["realtime_end"])); re != "" {
				rec["realtimeEnd"] = re
			}
			recs = append(recs, rec)
			rows = append(rows, []string{dateVal, val})
		}
		if len(recs) == 0 {
			return nil, false
		}

		title := "FRED Economic Observations"
		if seriesID != "" {
			title = fmt.Sprintf("FRED Series %s Observations", seriesID)
		}
		var bullets []string
		if seriesID != "" {
			bullets = append(bullets, "- **Series ID**: `"+seriesID+"`")
		}
		if units != "" {
			bullets = append(bullets, "- **Units**: "+units)
		}
		if obsStart != "" || obsEnd != "" {
			bullets = append(bullets, fmt.Sprintf("- **Window**: %s to %s", wave2cEconFirstNonEmpty(obsStart, "?"), wave2cEconFirstNonEmpty(obsEnd, "?")))
		}
		bullets = append(bullets, fmt.Sprintf("- **Observations**: %d returned of %d", len(recs), totalCount))

		blocks := []string{
			"# " + escapeDeclMarkdownBrackets(title),
			strings.Join(bullets, "\n"),
			"## Observations\n\n" + formatDeclarativeGFMTable([]string{"Date", "Value"}, rows),
		}
		var links []string
		if seriesID != "" {
			links = append(links, "https://fred.stlouisfed.org/series/"+url.PathEscape(seriesID))
		}
		truncated := totalCount > len(recs)
		doc := &DeclarativeFormattedDoc{
			Title:         title,
			PublishedTime: obsEnd,
			Markdown:      strings.Join(blocks, "\n\n"),
			Links:         links,
			Records:       recs,
			Total:         wave2cEconIntPtr(totalCount),
			Returned:      wave2cEconIntPtr(len(recs)),
			Truncated:     wave2cEconBoolPtr(truncated),
		}
		if truncated {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return doc, true
	}

	// 2. /fred/series or /fred/series/search -> {"seriess": [...]}
	if serRaw, hasSer := obj["seriess"].([]any); hasSer && len(serRaw) > 0 {
		totalCount := len(serRaw)
		if c, okC := wave2cEconParseFloat(obj["count"]); okC && int(c) > totalCount {
			totalCount = int(c)
		}
		var recs []map[string]any
		var rows [][]string
		var links []string
		seenLinks := make(map[string]bool)
		for _, item := range serRaw {
			if len(recs) >= wave2cEconMaxRecords {
				break
			}
			m, okM := item.(map[string]any)
			if !okM {
				continue
			}
			sid := wave2cEconPlain(m["id"], 64)
			stitle := wave2cEconPlain(m["title"], 240)
			if sid == "" && stitle == "" {
				continue
			}
			freq := wave2cEconPlain(m["frequency_short"], 32)
			if freq == "" {
				freq = wave2cEconPlain(m["frequency"], 48)
			}
			units := wave2cEconPlain(m["units_short"], 48)
			if units == "" {
				units = wave2cEconPlain(m["units"], 80)
			}
			obsStart := wave2cEconNormalizeDate(jsonScalarToString(m["observation_start"]))
			obsEnd := wave2cEconNormalizeDate(jsonScalarToString(m["observation_end"]))
			rec := map[string]any{
				"source": "fred",
			}
			if sid != "" {
				rec["seriesId"] = sid
				u := "https://fred.stlouisfed.org/series/" + url.PathEscape(sid)
				rec["url"] = u
				if !seenLinks[u] {
					seenLinks[u] = true
					links = append(links, u)
				}
			}
			if stitle != "" {
				rec["title"] = stitle
			}
			if freq != "" {
				rec["frequency"] = freq
			}
			if units != "" {
				rec["units"] = units
			}
			if obsStart != "" {
				rec["observationStart"] = obsStart
			}
			if obsEnd != "" {
				rec["observationEnd"] = obsEnd
			}
			if sa := wave2cEconPlain(m["seasonal_adjustment_short"], 32); sa != "" {
				rec["seasonalAdjustment"] = sa
			}
			if notes := wave2cEconPlain(m["notes"], 400); notes != "" && len(serRaw) == 1 {
				rec["notes"] = notes
			}
			recs = append(recs, rec)
			rows = append(rows, []string{sid, stitle, freq, units, obsEnd})
		}
		if len(recs) == 0 {
			return nil, false
		}
		title := "FRED Economic Series"
		if len(recs) == 1 {
			if t0, _ := recs[0]["title"].(string); t0 != "" {
				title = t0
				if sid0, _ := recs[0]["seriesId"].(string); sid0 != "" {
					title = fmt.Sprintf("%s (%s)", t0, sid0)
				}
			}
		}
		blocks := []string{
			"# " + escapeDeclMarkdownBrackets(title),
			fmt.Sprintf("- **Returned**: %d of %d series", len(recs), totalCount),
			"## Series\n\n" + formatDeclarativeGFMTable([]string{"Series ID", "Title", "Frequency", "Units", "Latest"}, rows),
		}
		if len(serRaw) == 1 {
			if m0, okM0 := serRaw[0].(map[string]any); okM0 {
				if notes := wave2cEconPlain(m0["notes"], 1500); notes != "" {
					blocks = append(blocks, "## Notes\n\n"+escapeDeclMarkdownBrackets(notes))
				}
			}
		}
		truncated := totalCount > len(recs)
		doc := &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  strings.Join(blocks, "\n\n"),
			Links:     links,
			Records:   recs,
			Total:     wave2cEconIntPtr(totalCount),
			Returned:  wave2cEconIntPtr(len(recs)),
			Truncated: wave2cEconBoolPtr(truncated),
		}
		if truncated {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return doc, true
	}

	// 3. /fred/categories, /fred/releases, /fred/tags
	for _, listKey := range []string{"categories", "releases", "tags"} {
		if arr, okArr := obj[listKey].([]any); okArr && len(arr) > 0 {
			var recs []map[string]any
			var rows [][]string
			for _, item := range arr {
				if len(recs) >= wave2cEconMaxRecords {
					break
				}
				m, okM := item.(map[string]any)
				if !okM {
					continue
				}
				id := wave2cEconPlain(m["id"], 64)
				name := wave2cEconPlain(m["name"], 200)
				if id == "" && name == "" {
					continue
				}
				recs = append(recs, map[string]any{
					"source": "fred",
					"kind":   listKey,
					"id":     id,
					"name":   name,
				})
				rows = append(rows, []string{id, name})
			}
			if len(recs) == 0 {
				return nil, false
			}
			title := "FRED " + strings.ToUpper(listKey[:1]) + listKey[1:]
			truncated := len(arr) > len(recs)
			doc := &DeclarativeFormattedDoc{
				Title:     title,
				Markdown:  "# " + title + "\n\n" + formatDeclarativeGFMTable([]string{"ID", "Name"}, rows),
				Records:   recs,
				Total:     wave2cEconIntPtr(len(arr)),
				Returned:  wave2cEconIntPtr(len(recs)),
				Truncated: wave2cEconBoolPtr(truncated),
			}
			if truncated {
				doc.NextCursor = strconv.Itoa(len(recs))
			}
			return doc, true
		}
	}

	return nil, false
}

// ── #88 BLS JSON Formatter ────────────────────────────────────────────────────────────────────────

func wave2cEconFormatBlsJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2cEconIsGenericJSONError(obj) {
		return nil, false
	}
	status := strings.TrimSpace(jsonScalarToString(obj["status"]))
	if !strings.EqualFold(status, "REQUEST_SUCCEEDED") {
		return nil, false
	}
	resultsObj, okRes := obj["Results"].(map[string]any)
	if !okRes || resultsObj == nil {
		return nil, false
	}
	seriesArr, okSer := resultsObj["series"].([]any)
	if !okSer || len(seriesArr) == 0 {
		return nil, false
	}

	var recs []map[string]any
	var rows [][]string
	var seriesIDs []string
	var catalogBullets []string
	totalObs := 0

	for _, sItem := range seriesArr {
		sm, okSM := sItem.(map[string]any)
		if !okSM {
			continue
		}
		sid := wave2cEconPlain(sm["seriesID"], 64)
		if sid != "" {
			seriesIDs = append(seriesIDs, sid)
		}
		if cat, okCat := sm["catalog"].(map[string]any); okCat && len(cat) > 0 {
			sTitle := wave2cEconPlain(cat["series_title"], 200)
			survey := wave2cEconPlain(cat["survey_name"], 120)
			area := wave2cEconPlain(cat["area"], 120)
			if sTitle != "" {
				catalogBullets = append(catalogBullets, fmt.Sprintf("- **%s**: %s (%s)", sid, sTitle, wave2cEconFirstNonEmpty(area, survey, "BLS")))
			}
		}
		dataArr, _ := sm["data"].([]any)
		totalObs += len(dataArr)
		for _, dItem := range dataArr {
			if len(recs) >= wave2cEconMaxRecords {
				continue
			}
			dm, okDM := dItem.(map[string]any)
			if !okDM {
				continue
			}
			yr := wave2cEconPlain(dm["year"], 16)
			per := wave2cEconPlain(dm["period"], 16)
			perName := wave2cEconPlain(dm["periodName"], 48)
			val := wave2cEconPlain(dm["value"], 64)
			latest := wave2cEconPlain(dm["latest"], 16)
			if yr == "" && val == "" {
				continue
			}
			rec := map[string]any{
				"source":   "bls",
				"seriesId": sid,
				"year":     yr,
				"period":   per,
				"value":    val,
			}
			if perName != "" {
				rec["periodName"] = perName
			}
			if latest == "true" {
				rec["latest"] = true
			}
			recs = append(recs, rec)
			rows = append(rows, []string{sid, yr, wave2cEconFirstNonEmpty(perName, per), val, latest})
		}
	}

	if len(recs) == 0 {
		return nil, false
	}
	title := "BLS Time Series Data"
	if len(seriesIDs) == 1 {
		title = fmt.Sprintf("BLS Series %s", seriesIDs[0])
	} else if len(seriesIDs) > 1 {
		title = fmt.Sprintf("BLS Series (%d series)", len(seriesIDs))
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	var bullets []string
	bullets = append(bullets, "- **Status**: `"+status+"`")
	if len(seriesIDs) > 0 {
		bullets = append(bullets, "- **Series**: `"+strings.Join(seriesIDs, "`, `")+"`")
	}
	bullets = append(bullets, fmt.Sprintf("- **Observations**: %d returned of %d", len(recs), totalObs))
	bullets = append(bullets, catalogBullets...)
	blocks = append(blocks, strings.Join(bullets, "\n"))
	blocks = append(blocks, "## Observations\n\n"+formatDeclarativeGFMTable([]string{"Series ID", "Year", "Period", "Value", "Latest"}, rows))

	truncated := totalObs > len(recs)
	doc := &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  strings.Join(blocks, "\n\n"),
		Records:   recs,
		Total:     wave2cEconIntPtr(totalObs),
		Returned:  wave2cEconIntPtr(len(recs)),
		Truncated: wave2cEconBoolPtr(truncated),
	}
	if truncated {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return doc, true
}

// ── #89 BEA JSON Formatter ────────────────────────────────────────────────────────────────────────

func wave2cEconFormatBeaJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2cEconIsGenericJSONError(obj) {
		return nil, false
	}
	beaObj, okBea := obj["BEAAPI"].(map[string]any)
	if !okBea || beaObj == nil {
		return nil, false
	}
	if errObj, hasErr := beaObj["Error"]; hasErr && errObj != nil {
		return nil, false
	}
	resObj, okRes := beaObj["Results"].(map[string]any)
	if !okRes || resObj == nil {
		return nil, false
	}
	if errObj, hasErr := resObj["Error"]; hasErr && errObj != nil {
		return nil, false
	}

	method := wave2cEconExtractQueryParam(origURL, "method", "Method")

	// 1. GetData -> Results.Data[]
	if dataArr, okData := resObj["Data"].([]any); okData && len(dataArr) > 0 {
		stat := wave2cEconPlain(resObj["Statistic"], 160)
		utcTime := wave2cEconPlain(resObj["UTCProductionTime"], 64)
		var recs []map[string]any
		var rows [][]string
		for _, item := range dataArr {
			if len(recs) >= wave2cEconMaxRecords {
				break
			}
			m, okM := item.(map[string]any)
			if !okM {
				continue
			}
			series := wave2cEconFirstNonEmpty(
				wave2cEconPlain(m["SeriesCode"], 64),
				wave2cEconPlain(m["TableName"], 64),
				wave2cEconPlain(m["GeoName"], 80),
			)
			lineDesc := wave2cEconFirstNonEmpty(
				wave2cEconPlain(m["LineDescription"], 160),
				wave2cEconPlain(m["Description"], 160),
				wave2cEconPlain(m["GeoName"], 120),
			)
			period := wave2cEconPlain(m["TimePeriod"], 32)
			val := wave2cEconPlain(m["DataValue"], 64)
			unit := wave2cEconFirstNonEmpty(
				wave2cEconPlain(m["CL_UNIT"], 48),
				wave2cEconPlain(m["UNIT_MULT"], 32),
				wave2cEconPlain(m["METRIC_NAME"], 48),
			)
			if lineDesc == "" && val == "" && period == "" {
				continue
			}
			rec := map[string]any{
				"source": "bea",
			}
			if series != "" {
				rec["series"] = series
			}
			if lineDesc != "" {
				rec["description"] = lineDesc
			}
			if period != "" {
				rec["timePeriod"] = period
			}
			if val != "" {
				rec["dataValue"] = val
			}
			if unit != "" {
				rec["unit"] = unit
			}
			recs = append(recs, rec)
			rows = append(rows, []string{series, lineDesc, period, val, unit})
		}
		if len(recs) == 0 {
			return nil, false
		}
		title := "BEA Economic Data"
		if stat != "" {
			title = "BEA: " + stat
		}
		var bullets []string
		if method != "" {
			bullets = append(bullets, "- **Method**: `"+method+"`")
		}
		if utcTime != "" {
			bullets = append(bullets, "- **Produced**: "+utcTime)
		}
		bullets = append(bullets, fmt.Sprintf("- **Rows**: %d returned of %d", len(recs), len(dataArr)))
		blocks := []string{
			"# " + escapeDeclMarkdownBrackets(title),
			strings.Join(bullets, "\n"),
			"## Data\n\n" + formatDeclarativeGFMTable([]string{"Series", "Line Description", "Period", "Value", "Unit"}, rows),
		}
		truncated := len(dataArr) > len(recs)
		doc := &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  strings.Join(blocks, "\n\n"),
			Records:   recs,
			Total:     wave2cEconIntPtr(len(dataArr)),
			Returned:  wave2cEconIntPtr(len(recs)),
			Truncated: wave2cEconBoolPtr(truncated),
		}
		if truncated {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return doc, true
	}

	// 2. GetDataSetList -> Results.Dataset[]
	if dsArr, okDS := resObj["Dataset"].([]any); okDS && len(dsArr) > 0 {
		var recs []map[string]any
		var rows [][]string
		for _, item := range dsArr {
			if len(recs) >= wave2cEconMaxRecords {
				break
			}
			m, okM := item.(map[string]any)
			if !okM {
				continue
			}
			name := wave2cEconPlain(m["DatasetName"], 80)
			desc := wave2cEconPlain(m["DatasetDescription"], 240)
			if name == "" && desc == "" {
				continue
			}
			recs = append(recs, map[string]any{
				"source":      "bea",
				"datasetName": name,
				"description": desc,
			})
			rows = append(rows, []string{name, desc})
		}
		if len(recs) == 0 {
			return nil, false
		}
		title := "BEA Datasets"
		truncated := len(dsArr) > len(recs)
		doc := &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  "# " + title + "\n\n" + formatDeclarativeGFMTable([]string{"Dataset", "Description"}, rows),
			Records:   recs,
			Total:     wave2cEconIntPtr(len(dsArr)),
			Returned:  wave2cEconIntPtr(len(recs)),
			Truncated: wave2cEconBoolPtr(truncated),
		}
		if truncated {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return doc, true
	}

	// 3. GetParameterList / GetParameterValues
	for _, spec := range []struct {
		key     string
		idCol   string
		descCol string
		title   string
		headers []string
	}{
		{"Parameter", "ParameterName", "ParameterDescription", "BEA Parameters", []string{"Parameter", "Description"}},
		{"ParamValue", "Key", "Desc", "BEA Parameter Values", []string{"Key", "Description"}},
	} {
		if arr, okA := resObj[spec.key].([]any); okA && len(arr) > 0 {
			var recs []map[string]any
			var rows [][]string
			for _, item := range arr {
				if len(recs) >= wave2cEconMaxRecords {
					break
				}
				m, okM := item.(map[string]any)
				if !okM {
					continue
				}
				k := wave2cEconPlain(m[spec.idCol], 80)
				d := wave2cEconPlain(m[spec.descCol], 240)
				if k == "" && d == "" {
					continue
				}
				recs = append(recs, map[string]any{
					"source":      "bea",
					"key":         k,
					"description": d,
				})
				rows = append(rows, []string{k, d})
			}
			if len(recs) > 0 {
				truncated := len(arr) > len(recs)
				doc := &DeclarativeFormattedDoc{
					Title:     spec.title,
					Markdown:  "# " + spec.title + "\n\n" + formatDeclarativeGFMTable(spec.headers, rows),
					Records:   recs,
					Total:     wave2cEconIntPtr(len(arr)),
					Returned:  wave2cEconIntPtr(len(recs)),
					Truncated: wave2cEconBoolPtr(truncated),
				}
				if truncated {
					doc.NextCursor = strconv.Itoa(len(recs))
				}
				return doc, true
			}
		}
	}

	return nil, false
}

// ── #90 Census JSON Formatter ─────────────────────────────────────────────────────────────────────

func wave2cEconFormatCensusJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	// 1. Standard Census Data API 2D Matrix: [["NAME","B01001_001E","state"], ["California","38965193","06"]]
	if matrix, isArr := parsed.([]any); isArr {
		if len(matrix) < 2 {
			return nil, false
		}
		headerRow, okHdr := matrix[0].([]any)
		if !okHdr || len(headerRow) == 0 {
			return nil, false
		}
		var headers []string
		isIntlTrade := strings.Contains(strings.ToLower(origURL), "/intltrade/")
		for _, h := range headerRow {
			col := wave2cEconPlain(h, 64)
			if col == "" {
				col = fmt.Sprintf("col_%d", len(headers))
			}
			switch strings.ToUpper(col) {
			case "I_COMMODITY", "E_COMMODITY", "GEN_VAL_MO", "CON_VAL_MO", "ALL_VAL_MO", "CTY_CODE", "CTY_NAME":
				isIntlTrade = true
			}
			headers = append(headers, col)
			if len(headers) >= 12 {
				break
			}
		}
		tableCols := len(headers)
		maxTableCols := 6
		if isIntlTrade {
			maxTableCols = 8
		}
		if tableCols > maxTableCols {
			tableCols = maxTableCols
		}
		totalRows := len(matrix) - 1
		var recs []map[string]any
		var rows [][]string
		for i := 1; i < len(matrix); i++ {
			if len(recs) >= wave2cEconMaxRecords {
				break
			}
			rowArr, okRow := matrix[i].([]any)
			if !okRow || len(rowArr) == 0 {
				continue
			}
			rec := map[string]any{"source": "census"}
			if isIntlTrade {
				rec["dataset"] = "intltrade"
			}
			tRow := make([]string, tableCols)
			for c := 0; c < len(headers) && c < len(rowArr); c++ {
				val := wave2cEconPlain(rowArr[c], 160)
				rec[headers[c]] = val
				if c < tableCols {
					tRow[c] = val
				}
			}
			recs = append(recs, rec)
			rows = append(rows, tRow)
		}
		if len(recs) == 0 {
			return nil, false
		}
		title := "U.S. Census Data Query"
		if isIntlTrade {
			title = "U.S. Census International Trade"
		}
		if u, err := url.Parse(origURL); err == nil {
			p := strings.Trim(u.Path, "/")
			if p != "" {
				if isIntlTrade {
					title = "U.S. Census International Trade: " + p
				} else {
					title = "U.S. Census: " + p
				}
			}
		}
		blocks := []string{
			"# " + escapeDeclMarkdownBrackets(title),
			fmt.Sprintf("- **Returned**: %d of %d rows", len(recs), totalRows),
			"## Results\n\n" + formatDeclarativeGFMTable(headers[:tableCols], rows),
		}
		truncated := totalRows > len(recs)
		doc := &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  strings.Join(blocks, "\n\n"),
			Records:   recs,
			Total:     wave2cEconIntPtr(totalRows),
			Returned:  wave2cEconIntPtr(len(recs)),
			Truncated: wave2cEconBoolPtr(truncated),
		}
		if truncated {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return doc, true
	}

	obj, ok := parsed.(map[string]any)
	if !ok || wave2cEconIsGenericJSONError(obj) {
		return nil, false
	}

	// 2. /data.json DCAT Catalog: {"dataset": [...]}
	if dsArr, okDS := obj["dataset"].([]any); okDS && len(dsArr) > 0 {
		var recs []map[string]any
		var rows [][]string
		var links []string
		seen := make(map[string]bool)
		for _, item := range dsArr {
			if len(recs) >= wave2cEconMaxRecords {
				break
			}
			m, okM := item.(map[string]any)
			if !okM {
				continue
			}
			dTitle := wave2cEconPlain(m["title"], 200)
			ident := wave2cEconPlain(m["identifier"], 120)
			vintage := wave2cEconPlain(m["c_vintage"], 16)
			mod := wave2cEconNormalizeDate(jsonScalarToString(m["modified"]))
			lp := SanitizeSchemaHTTPSURL(m["landingPage"], origURL)
			if dTitle == "" && ident == "" {
				continue
			}
			rec := map[string]any{
				"source": "census-catalog",
			}
			if dTitle != "" {
				rec["title"] = dTitle
			}
			if ident != "" {
				rec["identifier"] = ident
			}
			if vintage != "" {
				rec["vintage"] = vintage
			}
			if mod != "" {
				rec["modified"] = mod
			}
			if lp != "" {
				rec["url"] = lp
				if !seen[lp] {
					seen[lp] = true
					links = append(links, lp)
				}
			}
			if cDS, okCDS := m["c_dataset"].([]any); okCDS && len(cDS) > 0 {
				var parts []string
				for _, p := range cDS {
					if ps := wave2cEconPlain(p, 40); ps != "" {
						parts = append(parts, ps)
					}
				}
				if len(parts) > 0 {
					rec["datasetPath"] = strings.Join(parts, "/")
				}
			}
			for _, linkKey := range []string{"c_variablesLink", "c_examplesLink"} {
				if extraLink := SanitizeSchemaHTTPSURL(m[linkKey], origURL); extraLink != "" && !seen[extraLink] {
					seen[extraLink] = true
					links = append(links, extraLink)
				}
			}
			recs = append(recs, rec)
			rows = append(rows, []string{dTitle, vintage, mod, ident})
		}
		if len(recs) == 0 {
			return nil, false
		}
		title := "U.S. Census Bureau Data Catalog"
		blocks := []string{
			"# " + title,
			fmt.Sprintf("- **Datasets**: %d returned of %d", len(recs), len(dsArr)),
			"## Datasets\n\n" + formatDeclarativeGFMTable([]string{"Title", "Vintage", "Modified", "Identifier"}, rows),
		}
		truncated := len(dsArr) > len(recs)
		doc := &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  strings.Join(blocks, "\n\n"),
			Links:     links,
			Records:   recs,
			Total:     wave2cEconIntPtr(len(dsArr)),
			Returned:  wave2cEconIntPtr(len(recs)),
			Truncated: wave2cEconBoolPtr(truncated),
		}
		if truncated {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return doc, true
	}

	// 3. variables.json: {"variables": {...}}
	if varsMap, okVars := obj["variables"].(map[string]any); okVars && len(varsMap) > 0 {
		keys := make([]string, 0, len(varsMap))
		for k := range varsMap {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var recs []map[string]any
		var rows [][]string
		for _, k := range keys {
			if len(recs) >= wave2cEconMaxRecords {
				break
			}
			vm, okVM := varsMap[k].(map[string]any)
			if !okVM {
				continue
			}
			label := wave2cEconPlain(vm["label"], 180)
			concept := wave2cEconPlain(vm["concept"], 160)
			recs = append(recs, map[string]any{
				"source":   "census-variables",
				"variable": k,
				"label":    label,
				"concept":  concept,
			})
			rows = append(rows, []string{k, label, concept})
		}
		if len(recs) == 0 {
			return nil, false
		}
		truncated := len(keys) > len(recs)
		doc := &DeclarativeFormattedDoc{
			Title:     "U.S. Census API Variables",
			Markdown:  "# U.S. Census API Variables\n\n" + formatDeclarativeGFMTable([]string{"Variable", "Label", "Concept"}, rows),
			Records:   recs,
			Total:     wave2cEconIntPtr(len(keys)),
			Returned:  wave2cEconIntPtr(len(recs)),
			Truncated: wave2cEconBoolPtr(truncated),
		}
		if truncated {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return doc, true
	}

	return nil, false
}

// ── #91 EIA JSON Formatter ────────────────────────────────────────────────────────────────────────

func wave2cEconFormatEiaJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2cEconIsGenericJSONError(obj) {
		return nil, false
	}
	resp, okResp := obj["response"].(map[string]any)
	if !okResp || resp == nil {
		return nil, false
	}

	// 1. /v2/.../data -> response.data[]
	if dataArr, okData := resp["data"].([]any); okData && len(dataArr) > 0 {
		totalCount := len(dataArr)
		if t, okT := wave2cEconParseFloat(resp["total"]); okT && int(t) > totalCount {
			totalCount = int(t)
		}
		freq := wave2cEconPlain(resp["frequency"], 48)
		dateFmt := wave2cEconPlain(resp["dateFormat"], 48)

		preferredCols := []string{"period", "series-description", "product-name", "area-name", "process-name", "duoarea", "value", "units"}
		var headers []string
		seenCol := make(map[string]bool)
		if firstRow, okFirst := dataArr[0].(map[string]any); okFirst {
			for _, pk := range preferredCols {
				if _, exists := firstRow[pk]; exists {
					headers = append(headers, pk)
					seenCol[pk] = true
					if len(headers) >= 6 {
						break
					}
				}
			}
			if len(headers) < 6 {
				var extraKeys []string
				for k, v := range firstRow {
					if !seenCol[k] && v != nil {
						switch v.(type) {
						case map[string]any, []any:
							continue
						}
						extraKeys = append(extraKeys, k)
					}
				}
				sort.Strings(extraKeys)
				for _, k := range extraKeys {
					headers = append(headers, k)
					if len(headers) >= 6 {
						break
					}
				}
			}
		}
		if len(headers) == 0 {
			return nil, false
		}

		var recs []map[string]any
		var rows [][]string
		for _, item := range dataArr {
			if len(recs) >= wave2cEconMaxRecords {
				break
			}
			m, okM := item.(map[string]any)
			if !okM {
				continue
			}
			rec := map[string]any{"source": "eia"}
			tRow := make([]string, len(headers))
			nonEmpty := false
			for idx, h := range headers {
				val := wave2cEconPlain(m[h], 160)
				if val != "" {
					nonEmpty = true
					rec[h] = val
				}
				tRow[idx] = val
			}
			if !nonEmpty {
				continue
			}
			recs = append(recs, rec)
			rows = append(rows, tRow)
		}
		if len(recs) == 0 {
			return nil, false
		}

		title := "EIA Energy Data"
		if slug := ExtractSlugTitleFromURL(origURL); slug != "" && slug != "data" {
			title = "EIA: " + slug
		}
		var bullets []string
		if freq != "" {
			bullets = append(bullets, "- **Frequency**: "+freq)
		}
		if dateFmt != "" {
			bullets = append(bullets, "- **Date Format**: "+dateFmt)
		}
		bullets = append(bullets, fmt.Sprintf("- **Records**: %d returned of %d", len(recs), totalCount))
		blocks := []string{
			"# " + escapeDeclMarkdownBrackets(title),
			strings.Join(bullets, "\n"),
			"## Observations\n\n" + formatDeclarativeGFMTable(headers, rows),
		}
		truncated := totalCount > len(recs)
		doc := &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  strings.Join(blocks, "\n\n"),
			Records:   recs,
			Total:     wave2cEconIntPtr(totalCount),
			Returned:  wave2cEconIntPtr(len(recs)),
			Truncated: wave2cEconBoolPtr(truncated),
		}
		if truncated {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return doc, true
	}

	// 2. Metadata route listing -> response.routes[]
	if routesArr, okRoutes := resp["routes"].([]any); okRoutes && len(routesArr) > 0 {
		rTitle := wave2cEconFirstNonEmpty(wave2cEconPlain(resp["name"], 200), "EIA API v2 Routes")
		rDesc := wave2cEconPlain(resp["description"], 600)
		var recs []map[string]any
		var rows [][]string
		for _, item := range routesArr {
			if len(recs) >= wave2cEconMaxRecords {
				break
			}
			m, okM := item.(map[string]any)
			if !okM {
				continue
			}
			id := wave2cEconPlain(m["id"], 64)
			name := wave2cEconPlain(m["name"], 160)
			desc := wave2cEconPlain(m["description"], 200)
			if id == "" && name == "" {
				continue
			}
			recs = append(recs, map[string]any{
				"source":      "eia",
				"id":          id,
				"name":        name,
				"description": desc,
			})
			rows = append(rows, []string{id, name, desc})
		}
		if len(recs) == 0 {
			return nil, false
		}
		blocks := []string{"# " + escapeDeclMarkdownBrackets(rTitle)}
		if rDesc != "" {
			blocks = append(blocks, rDesc)
		}
		blocks = append(blocks, "## Routes\n\n"+formatDeclarativeGFMTable([]string{"ID", "Name", "Description"}, rows))
		truncated := len(routesArr) > len(recs)
		doc := &DeclarativeFormattedDoc{
			Title:       rTitle,
			Description: rDesc,
			Markdown:    strings.Join(blocks, "\n\n"),
			Records:     recs,
			Total:       wave2cEconIntPtr(len(routesArr)),
			Returned:    wave2cEconIntPtr(len(recs)),
			Truncated:   wave2cEconBoolPtr(truncated),
		}
		if truncated {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return doc, true
	}

	return nil, false
}

// ── #92 USDA FoodData Central & NASS QuickStats JSON Formatters ──────────────────────────────────

func wave2cEconFormatUsdaFdcJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	// Root array response (/fdc/v1/foods/list)
	if arr, isArr := parsed.([]any); isArr {
		return wave2cEconFormatUsdaFdcList(arr, len(arr), origURL)
	}
	obj, ok := parsed.(map[string]any)
	if !ok || wave2cEconIsGenericJSONError(obj) {
		return nil, false
	}

	// 1. Search results (/fdc/v1/foods/search)
	if foodsArr, hasFoods := obj["foods"].([]any); hasFoods {
		totalHits := len(foodsArr)
		if th, okTH := wave2cEconParseFloat(obj["totalHits"]); okTH && int(th) > totalHits {
			totalHits = int(th)
		}
		return wave2cEconFormatUsdaFdcList(foodsArr, totalHits, origURL)
	}

	// 2. Single food (/fdc/v1/food/{fdcId})
	fdcID := wave2cEconFormatInt(obj["fdcId"])
	desc := wave2cEconPlain(obj["description"], 240)
	if fdcID == "" && desc == "" {
		return nil, false
	}
	dataType := wave2cEconPlain(obj["dataType"], 64)
	brandOwner := wave2cEconFirstNonEmpty(wave2cEconPlain(obj["brandOwner"], 120), wave2cEconPlain(obj["brandName"], 120))
	pubDate := wave2cEconNormalizeDate(jsonScalarToString(obj["publicationDate"]))
	serving := ""
	if ss, okSS := wave2cEconParseFloat(obj["servingSize"]); okSS && ss > 0 {
		serving = strings.TrimRight(strings.TrimRight(strconv.FormatFloat(ss, 'f', 2, 64), "0"), ".")
		if su := wave2cEconPlain(obj["servingSizeUnit"], 32); su != "" {
			serving += " " + su
		}
	}

	var recs []map[string]any
	var rows [][]string
	nutrientsArr, _ := obj["foodNutrients"].([]any)
	for _, nItem := range nutrientsArr {
		if len(recs) >= wave2cEconMaxRecords {
			break
		}
		nm, okNM := nItem.(map[string]any)
		if !okNM {
			continue
		}
		var nName, nUnit string
		if nested, okNested := nm["nutrient"].(map[string]any); okNested && nested != nil {
			nName = wave2cEconPlain(nested["name"], 120)
			nUnit = wave2cEconPlain(nested["unitName"], 32)
		} else {
			nName = wave2cEconPlain(nm["nutrientName"], 120)
			nUnit = wave2cEconPlain(nm["unitName"], 32)
		}
		amt := wave2cEconPlain(wave2cEconFirstNonEmpty(jsonScalarToString(nm["amount"]), jsonScalarToString(nm["value"])), 32)
		if nName == "" {
			continue
		}
		recs = append(recs, map[string]any{
			"source":   "usda-fdc",
			"fdcId":    fdcID,
			"nutrient": nName,
			"amount":   amt,
			"unit":     nUnit,
		})
		rows = append(rows, []string{nName, amt, nUnit})
	}
	if len(recs) == 0 {
		recs = append(recs, map[string]any{
			"source":          "usda-fdc",
			"fdcId":           fdcID,
			"description":     desc,
			"dataType":        dataType,
			"publicationDate": pubDate,
		})
	}

	title := wave2cEconFirstNonEmpty(desc, "USDA FoodData Central #"+fdcID)
	var bullets []string
	if fdcID != "" {
		bullets = append(bullets, "- **FDC ID**: `"+fdcID+"`")
	}
	if dataType != "" {
		bullets = append(bullets, "- **Data Type**: "+dataType)
	}
	if brandOwner != "" {
		bullets = append(bullets, "- **Brand**: "+brandOwner)
	}
	if pubDate != "" {
		bullets = append(bullets, "- **Published**: "+pubDate)
	}
	if serving != "" {
		bullets = append(bullets, "- **Serving Size**: "+serving)
	}
	blocks := []string{
		"# " + escapeDeclMarkdownBrackets(title),
		strings.Join(bullets, "\n"),
	}
	if len(rows) > 0 {
		blocks = append(blocks, "## Nutrients\n\n"+formatDeclarativeGFMTable([]string{"Nutrient", "Amount", "Unit"}, rows))
	}
	var links []string
	if fdcID != "" {
		links = append(links, "https://fdc.nal.usda.gov/food-details/"+fdcID+"/nutrients")
	}
	totalCount := len(nutrientsArr)
	if totalCount < len(recs) {
		totalCount = len(recs)
	}
	truncated := totalCount > len(recs)
	doc := &DeclarativeFormattedDoc{
		Title:         title,
		PublishedTime: pubDate,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       recs,
		Total:         wave2cEconIntPtr(totalCount),
		Returned:      wave2cEconIntPtr(len(recs)),
		Truncated:     wave2cEconBoolPtr(truncated),
	}
	if truncated {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return doc, true
}

func wave2cEconFormatUsdaFdcList(foodsArr []any, totalHits int, origURL string) (*DeclarativeFormattedDoc, bool) {
	if len(foodsArr) == 0 {
		return nil, false
	}
	var recs []map[string]any
	var rows [][]string
	var links []string
	seen := make(map[string]bool)
	for _, item := range foodsArr {
		if len(recs) >= wave2cEconMaxRecords {
			break
		}
		m, okM := item.(map[string]any)
		if !okM {
			continue
		}
		fid := wave2cEconFormatInt(m["fdcId"])
		desc := wave2cEconPlain(m["description"], 200)
		dt := wave2cEconPlain(m["dataType"], 64)
		brand := wave2cEconFirstNonEmpty(wave2cEconPlain(m["brandOwner"], 100), wave2cEconPlain(m["brandName"], 100))
		pub := wave2cEconNormalizeDate(jsonScalarToString(m["publicationDate"]))
		if fid == "" && desc == "" {
			continue
		}
		rec := map[string]any{
			"source":      "usda-fdc",
			"fdcId":       fid,
			"description": desc,
			"dataType":    dt,
		}
		if brand != "" {
			rec["brand"] = brand
		}
		if pub != "" {
			rec["publicationDate"] = pub
		}
		if fid != "" {
			u := "https://fdc.nal.usda.gov/food-details/" + fid + "/nutrients"
			rec["url"] = u
			if !seen[u] {
				seen[u] = true
				links = append(links, u)
			}
		}
		recs = append(recs, rec)
		rows = append(rows, []string{fid, desc, dt, brand, pub})
	}
	if len(recs) == 0 {
		return nil, false
	}
	title := "USDA FoodData Central Search"
	if q := wave2cEconExtractQueryParam(origURL, "query", "q"); q != "" {
		title = "USDA FoodData Central: " + q
	}
	blocks := []string{
		"# " + escapeDeclMarkdownBrackets(title),
		fmt.Sprintf("- **Returned**: %d of %d foods", len(recs), totalHits),
		"## Foods\n\n" + formatDeclarativeGFMTable([]string{"FDC ID", "Description", "Data Type", "Brand", "Published"}, rows),
	}
	truncated := totalHits > len(recs)
	doc := &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  strings.Join(blocks, "\n\n"),
		Links:     links,
		Records:   recs,
		Total:     wave2cEconIntPtr(totalHits),
		Returned:  wave2cEconIntPtr(len(recs)),
		Truncated: wave2cEconBoolPtr(truncated),
	}
	if truncated {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return doc, true
}

func wave2cEconFormatUsdaNassJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2cEconIsGenericJSONError(obj) {
		return nil, false
	}
	dataArr, okData := obj["data"].([]any)
	if !okData || len(dataArr) == 0 {
		return nil, false
	}
	var recs []map[string]any
	var rows [][]string
	for _, item := range dataArr {
		if len(recs) >= wave2cEconMaxRecords {
			break
		}
		m, okM := item.(map[string]any)
		if !okM {
			continue
		}
		commodity := wave2cEconPlain(m["commodity_desc"], 80)
		stat := wave2cEconPlain(m["statisticcat_desc"], 80)
		state := wave2cEconFirstNonEmpty(wave2cEconPlain(m["state_alpha"], 16), wave2cEconPlain(m["state_name"], 64))
		year := wave2cEconPlain(m["year"], 16)
		val := wave2cEconPlain(m["Value"], 64)
		unit := wave2cEconPlain(m["unit_desc"], 48)
		shortDesc := wave2cEconPlain(m["short_desc"], 160)
		if commodity == "" && shortDesc == "" && val == "" {
			continue
		}
		rec := map[string]any{
			"source":    "usda-nass",
			"commodity": commodity,
			"stat":      stat,
			"state":     state,
			"year":      year,
			"value":     val,
			"unit":      unit,
		}
		if shortDesc != "" {
			rec["shortDesc"] = shortDesc
		}
		recs = append(recs, rec)
		rows = append(rows, []string{commodity, stat, state, year, val, unit})
	}
	if len(recs) == 0 {
		return nil, false
	}
	title := "USDA NASS QuickStats"
	if c := wave2cEconExtractQueryParam(origURL, "commodity_desc"); c != "" {
		title = "USDA NASS QuickStats: " + c
	}
	blocks := []string{
		"# " + escapeDeclMarkdownBrackets(title),
		fmt.Sprintf("- **Returned**: %d of %d records", len(recs), len(dataArr)),
		"## Statistics\n\n" + formatDeclarativeGFMTable([]string{"Commodity", "Statistic", "State", "Year", "Value", "Unit"}, rows),
	}
	truncated := len(dataArr) > len(recs)
	doc := &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  strings.Join(blocks, "\n\n"),
		Records:   recs,
		Total:     wave2cEconIntPtr(len(dataArr)),
		Returned:  wave2cEconIntPtr(len(recs)),
		Truncated: wave2cEconBoolPtr(truncated),
	}
	if truncated {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return doc, true
}

// ── #93 College Scorecard JSON Formatter ──────────────────────────────────────────────────────────

func wave2cEconFormatCollegeScorecardJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2cEconIsGenericJSONError(obj) {
		return nil, false
	}
	resultsArr, okRes := obj["results"].([]any)
	if !okRes || len(resultsArr) == 0 {
		return nil, false
	}
	totalCount := len(resultsArr)
	if meta, okM := obj["metadata"].(map[string]any); okM {
		if t, okT := wave2cEconParseFloat(meta["total"]); okT && int(t) > totalCount {
			totalCount = int(t)
		}
	}

	var recs []map[string]any
	var rows [][]string
	var links []string
	seen := make(map[string]bool)

	for _, item := range resultsArr {
		if len(recs) >= wave2cEconMaxRecords {
			break
		}
		m, okM := item.(map[string]any)
		if !okM {
			continue
		}
		id := wave2cEconFormatInt(m["id"])
		name := wave2cEconPlain(wave2cEconFirstNonEmpty(
			jsonScalarToString(wave2cEconLookupFlatOrNested(m, "school.name", "school", "name")),
			jsonScalarToString(wave2cEconLookupFlatOrNested(m, "latest.school.name", "latest", "school", "name")),
		), 180)
		city := wave2cEconPlain(wave2cEconFirstNonEmpty(
			jsonScalarToString(wave2cEconLookupFlatOrNested(m, "school.city", "school", "city")),
			jsonScalarToString(wave2cEconLookupFlatOrNested(m, "latest.school.city", "latest", "school", "city")),
		), 80)
		state := wave2cEconPlain(wave2cEconFirstNonEmpty(
			jsonScalarToString(wave2cEconLookupFlatOrNested(m, "school.state", "school", "state")),
			jsonScalarToString(wave2cEconLookupFlatOrNested(m, "latest.school.state", "latest", "school", "state")),
		), 16)
		rawSite := wave2cEconFirstNonEmpty(
			jsonScalarToString(wave2cEconLookupFlatOrNested(m, "school.school_url", "school", "school_url")),
			jsonScalarToString(wave2cEconLookupFlatOrNested(m, "latest.school.school_url", "latest", "school", "school_url")),
		)
		if rawSite != "" && !strings.HasPrefix(strings.ToLower(rawSite), "http") {
			rawSite = "https://" + strings.TrimLeft(rawSite, "/")
		}
		schoolURL := SanitizeSchemaHTTPSURL(rawSite, origURL)

		sizeRaw := wave2cEconLookupFlatOrNested(m, "latest.student.size", "latest", "student", "size")
		sizeStr := ""
		if sf, okSF := wave2cEconParseFloat(sizeRaw); okSF && sf >= 0 {
			sizeStr = wave2cEconCommaInt(int64(math.Round(sf)))
		}
		admRate := wave2cEconFormatPct(wave2cEconLookupFlatOrNested(m, "latest.admissions.admission_rate.overall", "latest", "admissions", "admission_rate", "overall"))
		inState := wave2cEconFormatUSD(wave2cEconLookupFlatOrNested(m, "latest.cost.tuition.in_state", "latest", "cost", "tuition", "in_state"))
		outState := wave2cEconFormatUSD(wave2cEconLookupFlatOrNested(m, "latest.cost.tuition.out_of_state", "latest", "cost", "tuition", "out_of_state"))
		earnings := wave2cEconFormatUSD(wave2cEconLookupFlatOrNested(m, "latest.earnings.10_yrs_after_entry.median", "latest", "earnings", "10_yrs_after_entry", "median"))

		if name == "" && id == "" {
			continue
		}
		loc := strings.Trim(strings.Join([]string{city, state}, ", "), ", ")
		rec := map[string]any{
			"source": "college-scorecard",
		}
		if id != "" {
			rec["id"] = id
		}
		if name != "" {
			rec["name"] = name
		}
		if city != "" {
			rec["city"] = city
		}
		if state != "" {
			rec["state"] = state
		}
		if sizeStr != "" {
			rec["studentSize"] = sizeStr
		}
		if admRate != "" {
			rec["admissionRate"] = admRate
		}
		if inState != "" {
			rec["tuitionInState"] = inState
		}
		if outState != "" {
			rec["tuitionOutOfState"] = outState
		}
		if earnings != "" {
			rec["medianEarnings10Yr"] = earnings
		}
		if schoolURL != "" {
			rec["url"] = schoolURL
			if !seen[schoolURL] {
				seen[schoolURL] = true
				links = append(links, schoolURL)
			}
		}
		recs = append(recs, rec)
		rows = append(rows, []string{name, loc, sizeStr, admRate, inState, outState, earnings})
	}
	if len(recs) == 0 {
		return nil, false
	}
	title := "College Scorecard Institutions"
	if len(recs) == 1 {
		if n, _ := recs[0]["name"].(string); n != "" {
			title = n + " — College Scorecard"
		}
	}
	blocks := []string{
		"# " + escapeDeclMarkdownBrackets(title),
		fmt.Sprintf("- **Returned**: %d of %d institutions", len(recs), totalCount),
		"## Institutions\n\n" + formatDeclarativeGFMTable(
			[]string{"Institution", "Location", "Size", "Admission", "In-State", "Out-of-State", "10yr Earnings"},
			rows,
		),
	}
	truncated := totalCount > len(recs)
	doc := &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  strings.Join(blocks, "\n\n"),
		Links:     links,
		Records:   recs,
		Total:     wave2cEconIntPtr(totalCount),
		Returned:  wave2cEconIntPtr(len(recs)),
		Truncated: wave2cEconBoolPtr(truncated),
	}
	if truncated {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return doc, true
}

// ── #94 NCES IPEDS / Urban Institute Education Data JSON Formatter ────────────────────────────────

func wave2cEconFormatNcesIpedsJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || wave2cEconIsGenericJSONError(obj) {
		return nil, false
	}
	if detail := wave2cEconPlain(obj["detail"], 120); detail != "" {
		return nil, false
	}
	resultsArr, okRes := obj["results"].([]any)
	if !okRes || len(resultsArr) == 0 {
		return nil, false
	}
	totalCount := len(resultsArr)
	if c, okC := wave2cEconParseFloat(obj["count"]); okC && int(c) > totalCount {
		totalCount = int(c)
	}

	var recs []map[string]any
	var rows [][]string
	var links []string
	seen := make(map[string]bool)

	for _, item := range resultsArr {
		if len(recs) >= wave2cEconMaxRecords {
			break
		}
		m, okM := item.(map[string]any)
		if !okM {
			continue
		}
		unitid := wave2cEconFormatInt(m["unitid"])
		instName := wave2cEconPlain(m["inst_name"], 200)
		city := wave2cEconPlain(m["city"], 80)
		state := wave2cEconPlain(m["state_abbr"], 16)
		year := wave2cEconFormatInt(m["year"])
		opeid := wave2cEconPlain(m["opeid"], 32)
		rawSite := jsonScalarToString(m["url_school"])
		if rawSite != "" && !strings.HasPrefix(strings.ToLower(rawSite), "http") {
			rawSite = "https://" + strings.TrimLeft(rawSite, "/")
		}
		schoolURL := SanitizeSchemaHTTPSURL(rawSite, origURL)
		if unitid == "" && instName == "" {
			continue
		}
		rec := map[string]any{
			"source": "nces-ipeds",
		}
		if unitid != "" {
			rec["unitid"] = unitid
		}
		if instName != "" {
			rec["instName"] = instName
		}
		if city != "" {
			rec["city"] = city
		}
		if state != "" {
			rec["state"] = state
		}
		if year != "" {
			rec["year"] = year
		}
		if opeid != "" {
			rec["opeid"] = opeid
		}
		if schoolURL != "" {
			rec["url"] = schoolURL
			if !seen[schoolURL] {
				seen[schoolURL] = true
				links = append(links, schoolURL)
			}
		}
		recs = append(recs, rec)
		rows = append(rows, []string{unitid, instName, city, state, year})
	}
	if len(recs) == 0 {
		return nil, false
	}
	title := "NCES IPEDS Institution Directory"
	if len(recs) == 1 {
		if n, _ := recs[0]["instName"].(string); n != "" {
			title = n + " — NCES IPEDS"
		}
	}
	blocks := []string{
		"# " + escapeDeclMarkdownBrackets(title),
		fmt.Sprintf("- **Returned**: %d of %d records", len(recs), totalCount),
		"## Institutions\n\n" + formatDeclarativeGFMTable([]string{"UNITID", "Institution", "City", "State", "Year"}, rows),
	}
	truncated := totalCount > len(recs)
	doc := &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  strings.Join(blocks, "\n\n"),
		Links:     links,
		Records:   recs,
		Total:     wave2cEconIntPtr(totalCount),
		Returned:  wave2cEconIntPtr(len(recs)),
		Truncated: wave2cEconBoolPtr(truncated),
	}
	if truncated {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return doc, true
}

// ── Category K HTML Fallback Extractors & Negative Guards ─────────────────────────────────────────

func wave2cEconHasNegativeURL(baseURL string) bool {
	uLower := strings.ToLower(strings.TrimSpace(baseURL))
	if uLower == "" {
		return false
	}
	if strings.Contains(uLower, "/404") ||
		strings.Contains(uLower, "/not-found") ||
		strings.Contains(uLower, "/maintenance") ||
		strings.Contains(uLower, "missing_key.html") ||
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

func wave2cEconIsNegativeTitle(title string) bool {
	if title == "" {
		return false
	}
	return wave2cEconRxNotFoundTitle.MatchString(title) ||
		wave2cEconRxMaintTitle.MatchString(title) ||
		wave2cEconRxErrorTitle.MatchString(title)
}

func wave2cEconExtractTitleQuick(probe string) string {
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

func wave2cEconHasNegativeShell(rawHTML, baseURL string) bool {
	if len(rawHTML) == 0 || wave2cEconHasNegativeURL(baseURL) {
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
		indexFoldASCIIExtract(probe, "missing_key.html") >= 0 ||
		indexFoldASCIIExtract(probe, "invalid api key") >= 0 {
		return true
	}
	if title := wave2cEconExtractTitleQuick(probe); wave2cEconIsNegativeTitle(title) {
		return true
	}
	// Empty SPA shell guard (React/Next/Vue/Angular)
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

func wave2cEconExtractTableBlock(doc *HTMLDoc) (string, int) {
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
	for rIdx := 1; rIdx < len(rows) && len(dataRows) < wave2cEconMaxRecords; rIdx++ {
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

func wave2cEconIsGenericTitle(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	return trimmed == "" || wave2cEconRxGenericTitle.MatchString(trimmed)
}

func wave2cEconCleanCompositeTitle(raw string) string {
	clean := SanitizeSchemaPlainField(raw, 256)
	if clean == "" {
		return ""
	}
	if !wave2cEconIsGenericTitle(clean) {
		parts := wave2cEconRxTitleSplit.Split(clean, 8)
		if len(parts) <= 1 {
			return clean
		}
		var kept []string
		dropped := false
		for _, p := range parts {
			seg := strings.TrimSpace(strings.Trim(p, ":|-"))
			if seg == "" || wave2cEconIsGenericTitle(seg) {
				dropped = true
				continue
			}
			kept = append(kept, seg)
		}
		if !dropped {
			return clean
		}
		if len(kept) > 0 {
			return SanitizeSchemaPlainField(strings.Join(kept, " — "), 256)
		}
	}
	return ""
}

func wave2cEconPickNonGenericTitle(doc *HTMLDoc, rawHTML, baseURL string) string {
	if doc != nil {
		if h1 := wave2cEconCleanCompositeTitle(doc.Text("h1")); h1 != "" {
			return h1
		}
	}
	if ogTitle := wave2cEconCleanCompositeTitle(extractMetaContentDeclHTML(rawHTML, "og:title")); ogTitle != "" {
		return ogTitle
	}
	if quickTitle := wave2cEconCleanCompositeTitle(wave2cEconExtractTitleQuick(rawHTML)); quickTitle != "" {
		return quickTitle
	}
	if doc != nil {
		if docTitle := wave2cEconCleanCompositeTitle(doc.Text("title")); docTitle != "" {
			return docTitle
		}
		for _, h2 := range doc.Select("main h2, article h2, h2", 6) {
			if cand := wave2cEconCleanCompositeTitle(h2.Text()); cand != "" {
				return cand
			}
		}
	}
	siteName := wave2cEconCleanCompositeTitle(extractMetaContentDeclHTML(rawHTML, "og:site_name"))
	slugTitle := wave2cEconCleanCompositeTitle(ExtractSlugTitleFromURL(baseURL))
	if siteName != "" && slugTitle != "" && !strings.EqualFold(siteName, slugTitle) {
		return SanitizeSchemaPlainField(siteName+" — "+slugTitle, 256)
	}
	if slugTitle != "" {
		return slugTitle
	}
	if siteName != "" {
		return siteName
	}
	if u, err := url.Parse(strings.TrimSpace(baseURL)); err == nil && u.Hostname() != "" {
		return SanitizeSchemaPlainField(strings.ToLower(u.Hostname()), 256)
	}
	return ""
}

func wave2cEconExtractFredHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave2cEconMaxHTMLBytes)
	title := wave2cEconPickNonGenericTitle(doc, rawHTML, baseURL)
	if title == "" || wave2cEconIsNegativeTitle(title) {
		return nil
	}
	desc := SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "og:description"), 1000)
	if desc == "" {
		desc = SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "description"), 1000)
	}
	seriesID := ""
	if u, err := url.Parse(baseURL); err == nil {
		parts := strings.Split(strings.Trim(u.Path, "/"), "/")
		if len(parts) >= 2 && strings.EqualFold(parts[0], "series") {
			seriesID = SanitizeSchemaPlainField(parts[1], 64)
		}
	}
	specs := doc.DLMap("dl")
	var bullets []string
	if seriesID != "" {
		bullets = append(bullets, "- **Series ID**: `"+seriesID+"`")
	}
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
	for _, p := range doc.Select("main p, article p, p", 12) {
		if txt := SanitizeSchemaPlainField(p.Text(), 800); len(txt) >= 20 {
			paras = append(paras, txt)
		}
	}
	tableMD, _ := wave2cEconExtractTableBlock(doc)
	if len(bullets) == 0 && desc == "" && len(paras) == 0 && tableMD == "" {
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
		"source": "fred",
		"title":  title,
		"url":    baseURL,
	}
	if seriesID != "" {
		rec["seriesId"] = seriesID
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       []string{baseURL},
		Records:     []map[string]any{rec},
		Total:       wave2cEconIntPtr(1),
		Returned:    wave2cEconIntPtr(1),
		Truncated:   wave2cEconBoolPtr(false),
	}
}

func wave2cEconExtractGenericGovHTML(rawHTML, baseURL, extractorID, source string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, wave2cEconMaxHTMLBytes)
	title := wave2cEconPickNonGenericTitle(doc, rawHTML, baseURL)
	if title == "" || wave2cEconIsNegativeTitle(title) {
		return nil
	}
	desc := SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "og:description"), 1000)
	if desc == "" {
		desc = SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "description"), 1000)
	}
	var paras []string
	seen := make(map[string]bool)
	for _, sel := range []string{"main p, article p", "p"} {
		for _, p := range doc.Select(sel, 24) {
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
	var tableMD string
	if indexFoldASCIIExtract(rawHTML, "<table") >= 0 {
		tableMD, _ = wave2cEconExtractTableBlock(doc)
	}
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
	rec := map[string]any{
		"source": source,
		"title":  title,
		"url":    baseURL,
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       []string{baseURL},
		Records:     []map[string]any{rec},
		Total:       wave2cEconIntPtr(1),
		Returned:    wave2cEconIntPtr(1),
		Truncated:   wave2cEconBoolPtr(false),
	}
}

func wave2cEconExtractCensusHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if res := wave2cEconExtractGenericGovHTML(rawHTML, baseURL, extractorID, "census"); res != nil {
		return res
	}
	// Fallback to Schema.org JSON-LD metadata on data.census.gov profile pages
	var ldName, ldDesc, ldURL string
	for _, ld := range extractJSONLDObjectsDeclHTML(rawHTML, 16) {
		if ldName == "" {
			ldName = wave2cEconFirstNonEmpty(wave2cEconPlain(ld["name"], 240), wave2cEconPlain(ld["headline"], 240))
		}
		if ldDesc == "" {
			ldDesc = wave2cEconPlain(ld["description"], 1000)
		}
		if ldURL == "" {
			ldURL = SanitizeSchemaHTTPSURL(ld["url"], baseURL)
		}
	}
	if ldName == "" || wave2cEconIsNegativeTitle(ldName) {
		return nil
	}
	if ldDesc == "" {
		ldDesc = SanitizeSchemaPlainField(extractMetaContentDeclHTML(rawHTML, "description"), 1000)
	}
	if ldDesc == "" && ldURL == "" {
		return nil
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(ldName)}
	if ldDesc != "" {
		blocks = append(blocks, ldDesc)
	}
	if ldURL != "" {
		blocks = append(blocks, "- **URL**: "+ldURL)
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       ldName,
		Description: ldDesc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       []string{baseURL},
		Records: []map[string]any{{
			"source": "census",
			"title":  ldName,
			"url":    baseURL,
		}},
		Total:     wave2cEconIntPtr(1),
		Returned:  wave2cEconIntPtr(1),
		Truncated: wave2cEconBoolPtr(false),
	}
}

func wave2cEconExtractSpaGuardedHTML(rawHTML, baseURL, extractorID, source string) *DeclarativePostFetchResult {
	lower := asciiLowerExtractString(rawHTML)
	if (strings.Contains(lower, "<app-root") || strings.Contains(lower, `id="app"`)) &&
		!strings.Contains(lower, "<h1") &&
		!strings.Contains(lower, "<table") &&
		!strings.Contains(lower, "application/ld+json") {
		return nil
	}
	return wave2cEconExtractGenericGovHTML(rawHTML, baseURL, extractorID, source)
}

func wave2cEconExtractNcesIpedsHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	uLower := strings.ToLower(baseURL)
	if strings.Contains(uLower, "/collegenavigator/") || strings.Contains(uLower, "/globallocator/") {
		return nil
	}
	return wave2cEconExtractGenericGovHTML(rawHTML, baseURL, extractorID, "nces-ipeds")
}

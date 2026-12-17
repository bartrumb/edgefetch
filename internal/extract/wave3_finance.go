package extract

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"sort"
	"strconv"
	"strings"
)

const (
	wave3FinanceMaxHTMLBytes = 2 * 1024 * 1024
	wave3FinanceMaxJSONBytes = maxSiteJSONBytes
	wave3FinanceMaxTextBytes = 2 * 1024 * 1024
	wave3FinanceMaxRecords   = 25
)

var (
	wave3FinJSONErrorOpts = waveJSONErrorOpts{
		ExtraPresenceErrorKeys: []string{"quandl_error", "Error Message"},
		CheckStatusFailWords:   true,
		CheckMessageMaxKeys:    4,
		ExtraMessageSubstrings: []string{"supply a token", "not provided", "subscription"},
	}
	wave3FinFinalizeOpts = waveFinalizeOpts{MaxRecords: wave3FinanceMaxRecords}
)

// wave3FinanceDSLV2HTMLModes maps every Category S Finance & Market Data HTML mode migrated to its adapter's
// `mode: dsl_v2` htmlRoute (DSL v2 batch 44).
var wave3FinanceDSLV2HTMLModes = map[string]string{
	"fed_h15_html":   "fed-h15-datadownload",
	"msrb_emma_html": "msrb-emma",
	"ffiec_cdr_html": "ffiec-cdr",
}

// registerBuiltinHTMLModesWave3Finance registers this file's HTML modes; called once by ensureBuiltinHTMLModesRegistered.
func registerBuiltinHTMLModesWave3Finance() {
	registerWave3FinanceHTMLModes()
}

// RegisterWave3FinanceHTMLModes registers all Category S Finance & Market Data HTML mode dispatchers.
func RegisterWave3FinanceHTMLModes() {
	registerWave3FinanceHTMLModes()
}

func registerWave3FinanceHTMLModes() {
	registerDSLV2DispatchHTMLModes(wave3FinanceDSLV2HTMLModes)
}

// IsWave3FinanceHTMLMode reports whether mode is one of the Category S HTML modes (#387, #391, #392).
func IsWave3FinanceHTMLMode(mode string) bool {
	_, ok := wave3FinanceDSLV2HTMLModes[mode]
	return ok
}

// IsWave3FinanceJSONMode reports whether mode is one of the Category S JSON formatters (#388, #390, #392).
func IsWave3FinanceJSONMode(mode string) bool {
	switch mode {
	case "nasdaq_data_link_json",
		"sec_xbrl_frames_json",
		"ffiec_cdr_json":
		return true
	default:
		return false
	}
}

// IsWave3FinanceTextMode reports whether mode is one of the Category S text/CSV formatters (#387).
func IsWave3FinanceTextMode(mode string) bool {
	return mode == "fed_h15_csv"
}

func wave3FinDefaultExtractorID(mode string) string {
	switch mode {
	case "fed_h15_csv", "fed_h15_html":
		return "fed-h15-datadownload"
	case "nasdaq_data_link_json":
		return "nasdaq-data-link"
	case "sec_xbrl_frames_json":
		return "sec-xbrl-frames"
	case "msrb_emma_html":
		return "msrb-emma"
	case "ffiec_cdr_html", "ffiec_cdr_json":
		return "ffiec-cdr"
	default:
		return ""
	}
}

// Wave3FinanceRunHTML executes a Category S HTML extractor via its pure-data dslV2 htmlRoute.
func Wave3FinanceRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	adapterID, ok := wave3FinanceDSLV2HTMLModes[mode]
	if !ok || len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if len(rawHTML) > wave3FinanceMaxHTMLBytes {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, wave3FinanceMaxHTMLBytes)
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

// RunWave3FinanceHTMLMode executes a Category S HTML extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunWave3FinanceHTMLMode(mode, rawHTML, baseURL string) (string, bool) {
	res := Wave3FinanceRunHTML(mode, rawHTML, baseURL, wave3FinDefaultExtractorID(mode))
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

// FormatWave3FinanceJSONDoc formats a Category S JSON twin payload into DeclarativeFormattedDoc.
func FormatWave3FinanceJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave3FinanceJSONMode(mode) || len(raw) == 0 || len(raw) > wave3FinanceMaxJSONBytes {
		return nil, false
	}
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte("\xEF\xBB\xBF")))
	if len(trimmed) == 0 || (trimmed[0] != '{' && trimmed[0] != '[') {
		return nil, false
	}
	if mode == "nasdaq_data_link_json" {
		// DSL v2 batch 36: finance/nasdaq-data-link is 100% pure-data dslV2 (`tupleRows` dataset & datatable variants).
		return formatAdapterDSLV2CompanionJSONParams("nasdaq-data-link", trimmed, origURL, params)
	}
	if mode == "ffiec_cdr_json" {
		// DSL v2 batch 37: finance/ffiec-cdr twin routes share one P35 pure-data dslV2 spec.
		return formatAdapterDSLV2CompanionJSONParams("ffiec-cdr", trimmed, origURL, params)
	}
	if mode == "sec_xbrl_frames_json" && trimmed[0] == '{' && len(trimmed) > 65_536 {
		headProbe := trimmed
		if len(headProbe) > 16_384 {
			headProbe = headProbe[:16_384]
		}
		if bytes.Contains(headProbe, []byte(`"facts"`)) && !bytes.Contains(headProbe, []byte(`"data"`)) {
			if doc, handled := wave3FinFormatSECCompanyFactsStream(trimmed, origURL); handled && doc != nil && strings.TrimSpace(doc.Markdown) != "" {
				return waveCommonFinalizeDoc(doc, wave3FinFinalizeOpts), true
			}
		}
	}
	parsed, ok := decodeJSONWithNumbers(trimmed)
	if !ok || parsed == nil {
		return nil, false
	}
	if obj, isObj := parsed.(map[string]any); isObj {
		if waveCommonIsJSONError(obj, &wave3FinJSONErrorOpts) {
			return nil, false
		}
	}

	var doc *DeclarativeFormattedDoc
	var handled bool
	switch mode {
	case "sec_xbrl_frames_json":
		doc, handled = wave3FinFormatSECXBRLFramesJSON(parsed, origURL)
	}
	if !handled || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return waveCommonFinalizeDoc(doc, wave3FinFinalizeOpts), true
}

// FormatWave3FinanceJSONMode formats a Category S JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave3FinanceJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave3FinanceJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// FormatWave3FinanceTextDoc formats a Category S text/CSV twin payload (`fed_h15_csv`).
func FormatWave3FinanceTextDoc(mode, rawBody string, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave3FinanceTextMode(mode) || len(rawBody) == 0 {
		return nil, false
	}
	if len(rawBody) > wave3FinanceMaxTextBytes {
		rawBody = truncateUTF8SafeFullDocGo(rawBody, wave3FinanceMaxTextBytes)
	}
	// DSL v2 batch 37: finance/fed-h15-datadownload CSV twin route uses pure-data dslV2 (`source.delimited` preamble headers).
	return formatAdapterDSLV2DelimitedRouteParams("fed-h15-datadownload", rawBody, origURL, params)
}

// FormatWave3FinanceTextMode formats a Category S text/CSV payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave3FinanceTextMode(mode, rawBody string, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave3FinanceTextDoc(mode, rawBody, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

func wave3FinIntPtr(n int) *int    { return &n }
func wave3FinBoolPtr(b bool) *bool { return &b }

func wave3FinPlain(v any, maxLen int) string {
	switch tv := v.(type) {
	case string:
		return SanitizeSchemaPlainField(waveCommonCleanText(tv), maxLen)
	case json.Number:
		return SanitizeSchemaPlainField(tv.String(), maxLen)
	case float64:
		if math.IsNaN(tv) || math.IsInf(tv, 0) {
			return ""
		}
		return SanitizeSchemaPlainField(strconv.FormatFloat(tv, 'f', -1, 64), maxLen)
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

func wave3FinFloatVal(v any) (float64, bool) {
	switch tv := v.(type) {
	case float64:
		if math.IsNaN(tv) || math.IsInf(tv, 0) {
			return 0, false
		}
		return tv, true
	case int:
		return float64(tv), true
	case int64:
		return float64(tv), true
	case json.Number:
		f, err := tv.Float64()
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	case string:
		s := strings.TrimSpace(strings.ReplaceAll(tv, ",", ""))
		if s == "" {
			return 0, false
		}
		f, err := strconv.ParseFloat(s, 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	default:
		return 0, false
	}
}

func wave3FinFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func wave3FinSortedStringKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func wave3FinIsValidDateToken(s string) bool {
	t := strings.TrimSpace(s)
	isDigits := func(p string) bool {
		for i := 0; i < len(p); i++ {
			if p[i] < '0' || p[i] > '9' {
				return false
			}
		}
		return len(p) > 0
	}
	switch len(t) {
	case 4:
		if isDigits(t) {
			return true
		}
	case 7:
		if t[4] == '-' && isDigits(t[:4]) && isDigits(t[5:]) {
			return true
		}
	case 10:
		if t[4] == '-' && t[7] == '-' && isDigits(t[:4]) && isDigits(t[5:7]) && isDigits(t[8:]) {
			return true
		}
	}
	_, _, _, _, ok := waveCommonParseUSSlashDate(t, false)
	return ok
}

func wave3FinFormatSECXBRLFramesJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok {
		return nil, false
	}

	// 1. /api/xbrl/frames/{taxonomy}/{tag}/{unit}/{period}.json
	if dataArr, hasData := obj["data"].([]any); hasData {
		taxonomy := wave3FinPlain(obj["taxonomy"], 40)
		tag := wave3FinPlain(obj["tag"], 120)
		label := wave3FinPlain(obj["label"], 200)
		desc := wave3FinPlain(obj["description"], 400)
		ccp := wave3FinPlain(obj["ccp"], 40)
		uom := wave3FinPlain(obj["uom"], 40)
		if tag == "" && len(dataArr) == 0 {
			return nil, false
		}
		totalPts := len(dataArr)
		if pts, ok := wave3FinFloatVal(obj["pts"]); ok && int(pts) > totalPts {
			totalPts = int(pts)
		}
		title := fmt.Sprintf("%s (%s) — SEC XBRL Frame %s", wave3FinFirstNonEmpty(label, tag, "XBRL Frame"), tag, ccp)
		title = strings.TrimSpace(title)

		var tblRows [][]string
		var records []map[string]any
		for i, item := range dataArr {
			if i >= wave3FinanceMaxRecords {
				break
			}
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			entity := wave3FinPlain(m["entityName"], 160)
			cik := wave3FinPlain(m["cik"], 20)
			loc := wave3FinPlain(m["loc"], 20)
			end := wave3FinPlain(m["end"], 24)
			val := wave3FinPlain(m["val"], 40)
			accn := wave3FinPlain(m["accn"], 40)
			tblRows = append(tblRows, []string{entity, cik, loc, end, val, accn})
			records = append(records, map[string]any{
				"entityName": entity,
				"cik":        cik,
				"loc":        loc,
				"end":        end,
				"val":        val,
				"accn":       accn,
				"uom":        uom,
				"tag":        tag,
			})
		}
		if len(records) == 0 {
			return nil, false
		}
		var md strings.Builder
		md.WriteString("# ")
		md.WriteString(escapeDeclMarkdownBrackets(title))
		md.WriteString("\n\n")
		for _, pair := range [][2]string{
			{"Taxonomy", taxonomy},
			{"Tag", tag},
			{"Period", ccp},
			{"Unit", uom},
			{"Data Points", strconv.Itoa(totalPts)},
		} {
			if pair[1] != "" {
				md.WriteString("- **")
				md.WriteString(pair[0])
				md.WriteString(":** ")
				md.WriteString(escapeDeclMarkdownBrackets(pair[1]))
				md.WriteByte('\n')
			}
		}
		if desc != "" {
			md.WriteString("- **Description:** ")
			md.WriteString(escapeDeclMarkdownBrackets(desc))
			md.WriteByte('\n')
		}
		md.WriteString("\n## Filers (Bounded Sample)\n\n")
		md.WriteString(waveCommonBuildGFMTable([]string{"Entity", "CIK", "Location", "Period End", "Value", "Accession"}, tblRows))

		doc := &DeclarativeFormattedDoc{
			Title:       title,
			Description: desc,
			Markdown:    md.String(),
			Records:     records,
			Total:       wave3FinIntPtr(totalPts),
			Returned:    wave3FinIntPtr(len(records)),
		}
		if totalPts > len(records) {
			doc.Truncated = wave3FinBoolPtr(true)
			doc.NextCursor = strconv.Itoa(len(records))
		}
		return doc, true
	}

	// 2. /api/xbrl/companyconcept/CIK{cik}/{taxonomy}/{tag}.json
	if unitsMap, hasUnits := obj["units"].(map[string]any); hasUnits && len(unitsMap) > 0 {
		entity := wave3FinPlain(obj["entityName"], 160)
		cik := wave3FinPlain(obj["cik"], 20)
		taxonomy := wave3FinPlain(obj["taxonomy"], 40)
		tag := wave3FinPlain(obj["tag"], 120)
		label := wave3FinPlain(obj["label"], 200)
		desc := wave3FinPlain(obj["description"], 400)

		unitKeys := wave3FinOrderSECUnits(unitsMap)
		var totalObs int
		var tblRows [][]string
		var records []map[string]any
		for _, uk := range unitKeys {
			obsArr, ok := unitsMap[uk].([]any)
			if !ok {
				continue
			}
			totalObs += len(obsArr)
			for i := len(obsArr) - 1; i >= 0 && len(records) < wave3FinanceMaxRecords; i-- {
				m, ok := obsArr[i].(map[string]any)
				if !ok {
					continue
				}
				end := wave3FinPlain(m["end"], 24)
				val := wave3FinPlain(m["val"], 40)
				fy := wave3FinPlain(m["fy"], 12)
				fp := wave3FinPlain(m["fp"], 12)
				form := wave3FinPlain(m["form"], 20)
				filed := wave3FinPlain(m["filed"], 24)
				accn := wave3FinPlain(m["accn"], 40)
				tblRows = append(tblRows, []string{uk, end, val, form, fy + " " + fp, filed})
				records = append(records, map[string]any{
					"unit":  uk,
					"end":   end,
					"val":   val,
					"form":  form,
					"fy":    fy,
					"fp":    fp,
					"filed": filed,
					"accn":  accn,
					"tag":   tag,
				})
			}
		}
		if len(records) == 0 {
			return nil, false
		}
		title := fmt.Sprintf("%s — %s (%s)", wave3FinFirstNonEmpty(entity, "CIK "+cik), wave3FinFirstNonEmpty(label, tag), tag)
		var md strings.Builder
		md.WriteString("# ")
		md.WriteString(escapeDeclMarkdownBrackets(title))
		md.WriteString("\n\n")
		for _, pair := range [][2]string{
			{"Entity", entity},
			{"CIK", cik},
			{"Taxonomy", taxonomy},
			{"Tag", tag},
			{"Total Observations", strconv.Itoa(totalObs)},
		} {
			if pair[1] != "" {
				md.WriteString("- **")
				md.WriteString(pair[0])
				md.WriteString(":** ")
				md.WriteString(escapeDeclMarkdownBrackets(pair[1]))
				md.WriteByte('\n')
			}
		}
		if desc != "" {
			md.WriteString("- **Description:** ")
			md.WriteString(escapeDeclMarkdownBrackets(desc))
			md.WriteByte('\n')
		}
		md.WriteString("\n## Concept Observations\n\n")
		md.WriteString(waveCommonBuildGFMTable([]string{"Unit", "Period End", "Value", "Form", "Fiscal", "Filed"}, tblRows))

		doc := &DeclarativeFormattedDoc{
			Title:       title,
			Description: desc,
			Markdown:    md.String(),
			Records:     records,
			Total:       wave3FinIntPtr(totalObs),
			Returned:    wave3FinIntPtr(len(records)),
		}
		if totalObs > len(records) {
			doc.Truncated = wave3FinBoolPtr(true)
			doc.NextCursor = strconv.Itoa(len(records))
		}
		return doc, true
	}

	// 3. /api/xbrl/companyfacts/CIK{cik}.json
	if factsMap, hasFacts := obj["facts"].(map[string]any); hasFacts && len(factsMap) > 0 {
		entity := wave3FinPlain(obj["entityName"], 160)
		cik := wave3FinPlain(obj["cik"], 20)
		taxKeys := wave3FinSortedStringKeys(factsMap)
		totalConcepts := 0
		var tblRows [][]string
		var records []map[string]any
		for _, tax := range taxKeys {
			conceptsMap, ok := factsMap[tax].(map[string]any)
			if !ok {
				continue
			}
			conceptKeys := wave3FinSortedStringKeys(conceptsMap)
			totalConcepts += len(conceptKeys)
			for _, tag := range conceptKeys {
				if len(records) >= wave3FinanceMaxRecords {
					continue
				}
				cObj, ok := conceptsMap[tag].(map[string]any)
				if !ok {
					continue
				}
				label := wave3FinPlain(cObj["label"], 160)
				unitsMap, _ := cObj["units"].(map[string]any)
				unitKeys := wave3FinOrderSECUnits(unitsMap)
				unitName, end, val, form := "", "", "", ""
				for _, uk := range unitKeys {
					obsArr, ok := unitsMap[uk].([]any)
					if ok && len(obsArr) > 0 {
						if last, ok := obsArr[len(obsArr)-1].(map[string]any); ok {
							unitName = uk
							end = wave3FinPlain(last["end"], 24)
							val = wave3FinPlain(last["val"], 40)
							form = wave3FinPlain(last["form"], 20)
							break
						}
					}
				}
				if unitName == "" {
					continue
				}
				tblRows = append(tblRows, []string{tax, tag, unitName, end, val, form})
				records = append(records, map[string]any{
					"taxonomy": tax,
					"tag":      tag,
					"label":    label,
					"unit":     unitName,
					"end":      end,
					"val":      val,
					"form":     form,
				})
			}
		}
		if len(records) == 0 {
			return nil, false
		}
		title := fmt.Sprintf("%s (CIK %s) — SEC XBRL Company Facts", wave3FinFirstNonEmpty(entity, "Company Facts"), cik)
		var md strings.Builder
		md.WriteString("# ")
		md.WriteString(escapeDeclMarkdownBrackets(title))
		md.WriteString("\n\n")
		md.WriteString(fmt.Sprintf("- **Entity:** %s\n", escapeDeclMarkdownBrackets(wave3FinFirstNonEmpty(entity, cik))))
		if cik != "" {
			md.WriteString(fmt.Sprintf("- **CIK:** `%s`\n", sanitizeDeclInlineCodeVal(cik)))
		}
		md.WriteString(fmt.Sprintf("- **Total Concepts:** %d (showing %d)\n\n", totalConcepts, len(records)))
		md.WriteString("## Company Facts (Bounded Sample)\n\n")
		md.WriteString(waveCommonBuildGFMTable([]string{"Taxonomy", "Tag", "Unit", "Period End", "Latest Value", "Form"}, tblRows))

		doc := &DeclarativeFormattedDoc{
			Title:    title,
			Markdown: md.String(),
			Records:  records,
			Total:    wave3FinIntPtr(totalConcepts),
			Returned: wave3FinIntPtr(len(records)),
		}
		if totalConcepts > len(records) {
			doc.Truncated = wave3FinBoolPtr(true)
			doc.NextCursor = strconv.Itoa(len(records))
		}
		return doc, true
	}

	return nil, false
}

func wave3FinSkipJSONValue(dec *json.Decoder) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	if delim, ok := tok.(json.Delim); !ok || (delim != '{' && delim != '[') {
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
	return nil
}

func wave3FinFormatSECCompanyFactsStream(trimmed []byte, origURL string) (*DeclarativeFormattedDoc, bool) {
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()

	tok, err := dec.Token()
	if err != nil {
		return nil, false
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return nil, false
	}

	var entity, cik string
	var tblRows [][]string
	var records []map[string]any
	totalConcepts := 0
	sawMoreConcepts := false

	for dec.More() {
		kt, kErr := dec.Token()
		if kErr != nil {
			break
		}
		key, okK := kt.(string)
		if !okK {
			break
		}
		switch key {
		case "error", "errors", "errorMessage":
			var v any
			if dec.Decode(&v) != nil {
				return nil, false
			}
			if wave3FinPlain(v, 128) != "" {
				return nil, false
			}
		case "data", "units":
			return nil, false
		case "cik":
			var v any
			if dec.Decode(&v) != nil {
				goto doneStream
			}
			cik = wave3FinPlain(v, 20)
		case "entityName":
			var v any
			if dec.Decode(&v) != nil {
				goto doneStream
			}
			entity = wave3FinPlain(v, 160)
		case "facts":
			fTok, fErr := dec.Token()
			if fErr != nil {
				goto doneStream
			}
			if fd, okFD := fTok.(json.Delim); !okFD || fd != '{' {
				goto doneStream
			}
			for dec.More() {
				tt, tErr := dec.Token()
				if tErr != nil {
					goto doneStream
				}
				tax, okT := tt.(string)
				if !okT {
					goto doneStream
				}
				cTok, cErr := dec.Token()
				if cErr != nil {
					goto doneStream
				}
				if cd, okCD := cTok.(json.Delim); !okCD || cd != '{' {
					if wave3FinSkipJSONValue(dec) != nil {
						goto doneStream
					}
					continue
				}
				for dec.More() {
					if len(records) >= wave3FinanceMaxRecords {
						sawMoreConcepts = true
						goto doneStream
					}
					ct, cTErr := dec.Token()
					if cTErr != nil {
						goto doneStream
					}
					tag, okTag := ct.(string)
					if !okTag {
						goto doneStream
					}
					totalConcepts++
					var cObj map[string]any
					if dec.Decode(&cObj) != nil {
						goto doneStream
					}
					if cObj == nil {
						continue
					}
					label := wave3FinPlain(cObj["label"], 160)
					unitsMap, _ := cObj["units"].(map[string]any)
					unitKeys := wave3FinOrderSECUnits(unitsMap)
					unitName, end, val, form := "", "", "", ""
					for _, uk := range unitKeys {
						obsArr, okObs := unitsMap[uk].([]any)
						if okObs && len(obsArr) > 0 {
							if last, okL := obsArr[len(obsArr)-1].(map[string]any); okL {
								unitName = uk
								end = wave3FinPlain(last["end"], 24)
								val = wave3FinPlain(last["val"], 40)
								form = wave3FinPlain(last["form"], 20)
								break
							}
						}
					}
					if unitName == "" {
						continue
					}
					tblRows = append(tblRows, []string{tax, tag, unitName, end, val, form})
					records = append(records, map[string]any{
						"taxonomy": tax,
						"tag":      tag,
						"label":    label,
						"unit":     unitName,
						"end":      end,
						"val":      val,
						"form":     form,
					})
				}
				// Closing '}' of this taxonomy's concept map
				if _, errEnd := dec.Token(); errEnd != nil {
					goto doneStream
				}
			}
			goto doneStream
		default:
			if wave3FinSkipJSONValue(dec) != nil {
				goto doneStream
			}
		}
	}

doneStream:
	if len(records) == 0 {
		return nil, false
	}
	title := fmt.Sprintf("%s (CIK %s) — SEC XBRL Company Facts", wave3FinFirstNonEmpty(entity, "Company Facts"), cik)
	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(escapeDeclMarkdownBrackets(title))
	md.WriteString("\n\n")
	md.WriteString(fmt.Sprintf("- **Entity:** %s\n", escapeDeclMarkdownBrackets(wave3FinFirstNonEmpty(entity, cik))))
	if cik != "" {
		md.WriteString(fmt.Sprintf("- **CIK:** `%s`\n", sanitizeDeclInlineCodeVal(cik)))
	}
	if sawMoreConcepts {
		md.WriteString(fmt.Sprintf("- **Returned Concepts:** %d (bounded streaming prefix)\n\n", len(records)))
	} else {
		md.WriteString(fmt.Sprintf("- **Total Concepts:** %d (showing %d)\n\n", totalConcepts, len(records)))
	}
	md.WriteString("## Company Facts (Bounded Sample)\n\n")
	md.WriteString(waveCommonBuildGFMTable([]string{"Taxonomy", "Tag", "Unit", "Period End", "Latest Value", "Form"}, tblRows))

	doc := &DeclarativeFormattedDoc{
		Title:    title,
		Markdown: md.String(),
		Records:  records,
		Returned: wave3FinIntPtr(len(records)),
	}
	if sawMoreConcepts {
		doc.Truncated = wave3FinBoolPtr(true)
		doc.NextCursor = strconv.Itoa(len(records))
	} else {
		doc.Total = wave3FinIntPtr(totalConcepts)
		if totalConcepts > len(records) {
			doc.Truncated = wave3FinBoolPtr(true)
			doc.NextCursor = strconv.Itoa(len(records))
		}
	}
	return doc, true
}

func wave3FinOrderSECUnits(unitsMap map[string]any) []string {
	keys := wave3FinSortedStringKeys(unitsMap)
	if len(keys) <= 1 {
		return keys
	}
	ordered := make([]string, 0, len(keys))
	for _, pref := range []string{"USD", "shares", "pure"} {
		for _, k := range keys {
			if k == pref {
				ordered = append(ordered, k)
			}
		}
	}
	for _, k := range keys {
		if k != "USD" && k != "shares" && k != "pure" {
			ordered = append(ordered, k)
		}
	}
	return ordered
}

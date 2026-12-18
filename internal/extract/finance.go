package extract

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

const (
	financeMaxHTMLBytes = 2 * 1024 * 1024
	financeMaxJSONBytes = maxSiteJSONBytes
	financeMaxTextBytes = 2 * 1024 * 1024
	financeMaxRecords   = 25
)

var (
	financeJSONErrorOpts = jsonErrorOpts{
		ExtraPresenceErrorKeys: []string{"quandl_error", "Error Message"},
		CheckStatusFailWords:   true,
		CheckMessageMaxKeys:    4,
		ExtraMessageSubstrings: []string{"supply a token", "not provided", "subscription"},
	}
	financeFinalizeOpts = finalizeDocOpts{MaxRecords: financeMaxRecords}
)

// financeDSLV2HTMLModes maps every Category S Finance & Market Data HTML mode migrated to its adapter's
// `mode: dsl_v2` htmlRoute (DSL v2 batch 44).
var financeDSLV2HTMLModes = map[string]string{
	"fed_h15_html":   "fed-h15-datadownload",
	"msrb_emma_html": "msrb-emma",
	"ffiec_cdr_html": "ffiec-cdr",
}

// registerBuiltinHTMLModesFinance registers this file's HTML modes; called once by ensureBuiltinHTMLModesRegistered.
func registerBuiltinHTMLModesFinance() {
	registerFinanceHTMLModes()
}

func registerFinanceHTMLModes() {
	registerDSLV2DispatchHTMLModes(financeDSLV2HTMLModes)
}

// IsFinanceJSONMode reports whether mode is one of the Category S JSON formatters (#388, #390, #392).
func IsFinanceJSONMode(mode string) bool {
	switch mode {
	case "nasdaq_data_link_json",
		"sec_xbrl_frames_json",
		"ffiec_cdr_json":
		return true
	default:
		return false
	}
}

// IsFinanceTextMode reports whether mode is one of the Category S text/CSV formatters (#387).
func IsFinanceTextMode(mode string) bool {
	return mode == "fed_h15_csv"
}

// FormatFinanceJSONDoc formats a Category S JSON twin payload into DeclarativeFormattedDoc.
func FormatFinanceJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsFinanceJSONMode(mode) || len(raw) == 0 || len(raw) > financeMaxJSONBytes {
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
			if doc, handled := financeFormatSECCompanyFactsStream(trimmed, origURL); handled && doc != nil && strings.TrimSpace(doc.Markdown) != "" {
				return commonFinalizeDoc(doc, financeFinalizeOpts), true
			}
		}
	}
	parsed, ok := decodeJSONWithNumbers(trimmed)
	if !ok || parsed == nil {
		return nil, false
	}
	if obj, isObj := parsed.(map[string]any); isObj {
		if commonIsJSONError(obj, &financeJSONErrorOpts) {
			return nil, false
		}
	}

	var doc *DeclarativeFormattedDoc
	var handled bool
	switch mode {
	case "sec_xbrl_frames_json":
		doc, handled = financeFormatSECXBRLFramesJSON(parsed, origURL)
	}
	if !handled || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return commonFinalizeDoc(doc, financeFinalizeOpts), true
}

// FormatFinanceTextDoc formats a Category S text/CSV twin payload (`fed_h15_csv`).
func FormatFinanceTextDoc(mode, rawBody string, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsFinanceTextMode(mode) || len(rawBody) == 0 {
		return nil, false
	}
	if len(rawBody) > financeMaxTextBytes {
		rawBody = truncateUTF8SafeFullDocGo(rawBody, financeMaxTextBytes)
	}
	// DSL v2 batch 37: finance/fed-h15-datadownload CSV twin route uses pure-data dslV2 (`source.delimited` preamble headers).
	return formatAdapterDSLV2DelimitedRouteParams("fed-h15-datadownload", rawBody, origURL, params)
}

func financeIntPtr(n int) *int    { return &n }
func financeBoolPtr(b bool) *bool { return &b }

func financePlain(v any, maxLen int) string {
	switch tv := v.(type) {
	case string:
		return SanitizeSchemaPlainField(commonCleanText(tv), maxLen)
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

func financeFloatVal(v any) (float64, bool) {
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

func financeFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func financeSortedStringKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func financeFormatSECXBRLFramesJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok {
		return nil, false
	}

	// 1. /api/xbrl/frames/{taxonomy}/{tag}/{unit}/{period}.json
	if dataArr, hasData := obj["data"].([]any); hasData {
		taxonomy := financePlain(obj["taxonomy"], 40)
		tag := financePlain(obj["tag"], 120)
		label := financePlain(obj["label"], 200)
		desc := financePlain(obj["description"], 400)
		ccp := financePlain(obj["ccp"], 40)
		uom := financePlain(obj["uom"], 40)
		if tag == "" && len(dataArr) == 0 {
			return nil, false
		}
		totalPts := len(dataArr)
		if pts, ok := financeFloatVal(obj["pts"]); ok && int(pts) > totalPts {
			totalPts = int(pts)
		}
		title := fmt.Sprintf("%s (%s) — SEC XBRL Frame %s", financeFirstNonEmpty(label, tag, "XBRL Frame"), tag, ccp)
		title = strings.TrimSpace(title)

		var tblRows [][]string
		var records []map[string]any
		for i, item := range dataArr {
			if i >= financeMaxRecords {
				break
			}
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			entity := financePlain(m["entityName"], 160)
			cik := financePlain(m["cik"], 20)
			loc := financePlain(m["loc"], 20)
			end := financePlain(m["end"], 24)
			val := financePlain(m["val"], 40)
			accn := financePlain(m["accn"], 40)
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
		md.WriteString(commonBuildGFMTable([]string{"Entity", "CIK", "Location", "Period End", "Value", "Accession"}, tblRows))

		doc := &DeclarativeFormattedDoc{
			Title:       title,
			Description: desc,
			Markdown:    md.String(),
			Records:     records,
			Total:       financeIntPtr(totalPts),
			Returned:    financeIntPtr(len(records)),
		}
		if totalPts > len(records) {
			doc.Truncated = financeBoolPtr(true)
			doc.NextCursor = strconv.Itoa(len(records))
		}
		return doc, true
	}

	// 2. /api/xbrl/companyconcept/CIK{cik}/{taxonomy}/{tag}.json
	if unitsMap, hasUnits := obj["units"].(map[string]any); hasUnits && len(unitsMap) > 0 {
		entity := financePlain(obj["entityName"], 160)
		cik := financePlain(obj["cik"], 20)
		taxonomy := financePlain(obj["taxonomy"], 40)
		tag := financePlain(obj["tag"], 120)
		label := financePlain(obj["label"], 200)
		desc := financePlain(obj["description"], 400)

		unitKeys := financeOrderSECUnits(unitsMap)
		var totalObs int
		var tblRows [][]string
		var records []map[string]any
		for _, uk := range unitKeys {
			obsArr, ok := unitsMap[uk].([]any)
			if !ok {
				continue
			}
			totalObs += len(obsArr)
			for i := len(obsArr) - 1; i >= 0 && len(records) < financeMaxRecords; i-- {
				m, ok := obsArr[i].(map[string]any)
				if !ok {
					continue
				}
				end := financePlain(m["end"], 24)
				val := financePlain(m["val"], 40)
				fy := financePlain(m["fy"], 12)
				fp := financePlain(m["fp"], 12)
				form := financePlain(m["form"], 20)
				filed := financePlain(m["filed"], 24)
				accn := financePlain(m["accn"], 40)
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
		title := fmt.Sprintf("%s — %s (%s)", financeFirstNonEmpty(entity, "CIK "+cik), financeFirstNonEmpty(label, tag), tag)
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
		md.WriteString(commonBuildGFMTable([]string{"Unit", "Period End", "Value", "Form", "Fiscal", "Filed"}, tblRows))

		doc := &DeclarativeFormattedDoc{
			Title:       title,
			Description: desc,
			Markdown:    md.String(),
			Records:     records,
			Total:       financeIntPtr(totalObs),
			Returned:    financeIntPtr(len(records)),
		}
		if totalObs > len(records) {
			doc.Truncated = financeBoolPtr(true)
			doc.NextCursor = strconv.Itoa(len(records))
		}
		return doc, true
	}

	// 3. /api/xbrl/companyfacts/CIK{cik}.json
	if factsMap, hasFacts := obj["facts"].(map[string]any); hasFacts && len(factsMap) > 0 {
		entity := financePlain(obj["entityName"], 160)
		cik := financePlain(obj["cik"], 20)
		taxKeys := financeSortedStringKeys(factsMap)
		totalConcepts := 0
		var tblRows [][]string
		var records []map[string]any
		for _, tax := range taxKeys {
			conceptsMap, ok := factsMap[tax].(map[string]any)
			if !ok {
				continue
			}
			conceptKeys := financeSortedStringKeys(conceptsMap)
			totalConcepts += len(conceptKeys)
			for _, tag := range conceptKeys {
				if len(records) >= financeMaxRecords {
					continue
				}
				cObj, ok := conceptsMap[tag].(map[string]any)
				if !ok {
					continue
				}
				label := financePlain(cObj["label"], 160)
				unitsMap, _ := cObj["units"].(map[string]any)
				unitKeys := financeOrderSECUnits(unitsMap)
				unitName, end, val, form := "", "", "", ""
				for _, uk := range unitKeys {
					obsArr, ok := unitsMap[uk].([]any)
					if ok && len(obsArr) > 0 {
						if last, ok := obsArr[len(obsArr)-1].(map[string]any); ok {
							unitName = uk
							end = financePlain(last["end"], 24)
							val = financePlain(last["val"], 40)
							form = financePlain(last["form"], 20)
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
		title := fmt.Sprintf("%s (CIK %s) — SEC XBRL Company Facts", financeFirstNonEmpty(entity, "Company Facts"), cik)
		var md strings.Builder
		md.WriteString("# ")
		md.WriteString(escapeDeclMarkdownBrackets(title))
		md.WriteString("\n\n")
		md.WriteString(fmt.Sprintf("- **Entity:** %s\n", escapeDeclMarkdownBrackets(financeFirstNonEmpty(entity, cik))))
		if cik != "" {
			md.WriteString(fmt.Sprintf("- **CIK:** `%s`\n", sanitizeDeclInlineCodeVal(cik)))
		}
		md.WriteString(fmt.Sprintf("- **Total Concepts:** %d (showing %d)\n\n", totalConcepts, len(records)))
		md.WriteString("## Company Facts (Bounded Sample)\n\n")
		md.WriteString(commonBuildGFMTable([]string{"Taxonomy", "Tag", "Unit", "Period End", "Latest Value", "Form"}, tblRows))

		doc := &DeclarativeFormattedDoc{
			Title:    title,
			Markdown: md.String(),
			Records:  records,
			Total:    financeIntPtr(totalConcepts),
			Returned: financeIntPtr(len(records)),
		}
		if totalConcepts > len(records) {
			doc.Truncated = financeBoolPtr(true)
			doc.NextCursor = strconv.Itoa(len(records))
		}
		return doc, true
	}

	return nil, false
}

func financeSkipJSONValue(dec *json.Decoder) error {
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

func financeFormatSECCompanyFactsStream(trimmed []byte, origURL string) (*DeclarativeFormattedDoc, bool) {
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
			if financePlain(v, 128) != "" {
				return nil, false
			}
		case "data", "units":
			return nil, false
		case "cik":
			var v any
			if dec.Decode(&v) != nil {
				goto doneStream
			}
			cik = financePlain(v, 20)
		case "entityName":
			var v any
			if dec.Decode(&v) != nil {
				goto doneStream
			}
			entity = financePlain(v, 160)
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
					if financeSkipJSONValue(dec) != nil {
						goto doneStream
					}
					continue
				}
				for dec.More() {
					if len(records) >= financeMaxRecords {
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
					label := financePlain(cObj["label"], 160)
					unitsMap, _ := cObj["units"].(map[string]any)
					unitKeys := financeOrderSECUnits(unitsMap)
					unitName, end, val, form := "", "", "", ""
					for _, uk := range unitKeys {
						obsArr, okObs := unitsMap[uk].([]any)
						if okObs && len(obsArr) > 0 {
							if last, okL := obsArr[len(obsArr)-1].(map[string]any); okL {
								unitName = uk
								end = financePlain(last["end"], 24)
								val = financePlain(last["val"], 40)
								form = financePlain(last["form"], 20)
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
			if financeSkipJSONValue(dec) != nil {
				goto doneStream
			}
		}
	}

doneStream:
	if len(records) == 0 {
		return nil, false
	}
	title := fmt.Sprintf("%s (CIK %s) — SEC XBRL Company Facts", financeFirstNonEmpty(entity, "Company Facts"), cik)
	var md strings.Builder
	md.WriteString("# ")
	md.WriteString(escapeDeclMarkdownBrackets(title))
	md.WriteString("\n\n")
	md.WriteString(fmt.Sprintf("- **Entity:** %s\n", escapeDeclMarkdownBrackets(financeFirstNonEmpty(entity, cik))))
	if cik != "" {
		md.WriteString(fmt.Sprintf("- **CIK:** `%s`\n", sanitizeDeclInlineCodeVal(cik)))
	}
	if sawMoreConcepts {
		md.WriteString(fmt.Sprintf("- **Returned Concepts:** %d (bounded streaming prefix)\n\n", len(records)))
	} else {
		md.WriteString(fmt.Sprintf("- **Total Concepts:** %d (showing %d)\n\n", totalConcepts, len(records)))
	}
	md.WriteString("## Company Facts (Bounded Sample)\n\n")
	md.WriteString(commonBuildGFMTable([]string{"Taxonomy", "Tag", "Unit", "Period End", "Latest Value", "Form"}, tblRows))

	doc := &DeclarativeFormattedDoc{
		Title:    title,
		Markdown: md.String(),
		Records:  records,
		Returned: financeIntPtr(len(records)),
	}
	if sawMoreConcepts {
		doc.Truncated = financeBoolPtr(true)
		doc.NextCursor = strconv.Itoa(len(records))
	} else {
		doc.Total = financeIntPtr(totalConcepts)
		if totalConcepts > len(records) {
			doc.Truncated = financeBoolPtr(true)
			doc.NextCursor = strconv.Itoa(len(records))
		}
	}
	return doc, true
}

func financeOrderSECUnits(unitsMap map[string]any) []string {
	keys := financeSortedStringKeys(unitsMap)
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

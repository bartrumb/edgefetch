package extract

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
)

const (
	secMaxTextBytes = 4 * 1024 * 1024
	secMaxRecords   = 25
)

var secFinalizeOpts = finalizeDocOpts{MaxRecords: secMaxRecords}

// formatMitreAttackBundle formats a MITRE ATT&CK STIX bundle, or the part of it that fits in secMaxTextBytes.
func formatMitreAttackBundle(body string, _ map[string]string, pageURL string) (*DeclarativeFormattedDoc, bool) {
	if len(body) > secMaxTextBytes {
		body = truncateUTF8Safe(body, secMaxTextBytes)
	}
	doc, ok := secFormatMitreAttackSTIXBundle(strings.TrimPrefix(body, "\ufeff"), pageURL)
	return finishFormattedDoc(doc, ok, secFinalizeOpts)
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
			if n, ok := safeFloatToInt64(tv); ok {
				return strconv.FormatInt(n, 10)
			}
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
		stixID := strings.TrimSpace(StripInvisibleSmugglingChars(secStringVal(stixObj["id"])))
		if len(stixID) > 160 || strings.ContainsAny(stixID, "\r\n\t <>") {
			stixID = ""
		}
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
	doc := &DeclarativeFormattedDoc{
		Title:         title,
		Description:   colDesc,
		PublishedTime: colModified,
		Markdown:      md.String(),
		Links:         links,
		Records:       records,
		Returned:      secIntPtr(len(records)),
		Truncated:     secBoolPtr(trunc),
	}
	if !trunc {
		doc.Total = secIntPtr(len(records))
	}
	return doc, true
}

package jobs

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
)

const (
	// MaxChunkJSONBytes matches docformat's JSON parse ceiling; larger payloads use the bounded fallback formatter.
	MaxChunkJSONBytes = 2 << 20
	// MaxChunkJSONRecords caps how many records ChunkJSONRecords materializes into Markdown chunks.
	MaxChunkJSONRecords = 2000
)

type JSONRecordChunk struct {
	Ordinal  int    `json:"ordinal"`
	Heading  string `json:"heading"`
	Text     string `json:"text"`
	RecordID string `json:"recordId,omitempty"`
}

// ChunkedJSONRecordsResult holds the per-record chunks and combined Markdown for a JSON array response.
type ChunkedJSONRecordsResult struct {
	Title          string            `json:"title"`
	TotalRecords   int               `json:"totalRecords"`
	MatchedRecords int               `json:"matchedRecords"`
	Chunks         []JSONRecordChunk `json:"chunks"`
	Markdown       string            `json:"markdown"`
}

// ChunkJSONRecordsParams configures ChunkJSONRecords.
type ChunkJSONRecordsParams struct {
	RawBody     string       `json:"rawBody"`
	ContentType string       `json:"contentType"`
	URL         string       `json:"url"`
	JSONFilter  string       `json:"jsonFilter"`
	HTMLToMD    HTMLToMDFunc `json:"-"`
}

type jsonFilterClause struct {
	field string
	op    string // "=", "!=", "~"
	value string
	re    *regexp.Regexp // compiled "~" value; nil when value is not a safe regex
}

func parseJSONFilterClauses(filterStr string) []jsonFilterClause {
	var clauses []jsonFilterClause
	for _, rawPart := range reJSONFilterSplit.Split(filterStr, -1) {
		m := reJSONFilterClause.FindStringSubmatch(strings.TrimSpace(rawPart))
		if len(m) < 4 {
			continue
		}
		op := m[2]
		if op == "~=" {
			op = "~"
		}
		val := strings.TrimSpace(m[3])
		if len(val) >= 2 && ((val[0] == '\'' && val[len(val)-1] == '\'') || (val[0] == '"' && val[len(val)-1] == '"')) {
			val = val[1 : len(val)-1]
		}
		clause := jsonFilterClause{field: m[1], op: op, value: val}
		if op == "~" {
			clause.re, _ = isSafeUserFilterRegex(val)
		}
		clauses = append(clauses, clause)
	}
	return clauses
}

func isSafeUserFilterRegex(pattern string) (*regexp.Regexp, bool) {
	if pattern == "" || len(pattern) > 256 {
		return nil, false
	}
	if strings.Contains(pattern, `\k<`) || strings.Contains(pattern, `(?<=`) || strings.Contains(pattern, `(?<!`) || strings.Contains(pattern, `(?=`) || strings.Contains(pattern, `(?!`) {
		return nil, false
	}
	// Reject backreferences (\1..\9) and nested quantifiers / quantified groups containing internal quantifiers (e.g. `(a+)+`, `(a*aaa*)?$`).
	type groupState struct {
		hasQuant bool
	}
	var stack []groupState
	inClass := false
	prevQuantifiable := false
	prevGroupHadQuant := false

	for i := 0; i < len(pattern); i++ {
		c := pattern[i]
		if c == '\\' {
			if i+1 >= len(pattern) {
				return nil, false
			}
			next := pattern[i+1]
			if !inClass && next >= '1' && next <= '9' {
				return nil, false
			}
			i++
			if !inClass {
				prevQuantifiable = next != 'b' && next != 'B'
				prevGroupHadQuant = false
			}
			continue
		}
		if inClass {
			if c == ']' {
				inClass = false
				prevQuantifiable = true
				prevGroupHadQuant = false
			}
			continue
		}
		switch c {
		case '[':
			inClass = true
		case '(':
			stack = append(stack, groupState{})
			prevQuantifiable = false
			prevGroupHadQuant = false
		case ')':
			if len(stack) == 0 {
				return nil, false
			}
			top := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if top.hasQuant && len(stack) > 0 {
				stack[len(stack)-1].hasQuant = true
			}
			prevQuantifiable = true
			prevGroupHadQuant = top.hasQuant
		case '*', '+', '?':
			if !prevQuantifiable || prevGroupHadQuant {
				return nil, false
			}
			if len(stack) > 0 {
				stack[len(stack)-1].hasQuant = true
			}
			if i+1 < len(pattern) && pattern[i+1] == '?' {
				i++
			}
			prevQuantifiable = false
			prevGroupHadQuant = false
		case '{':
			closeBrace := strings.IndexByte(pattern[i+1:], '}')
			if closeBrace > 0 {
				inner := pattern[i+1 : i+1+closeBrace]
				if isQuantifierBraceSpec(inner) {
					if !prevQuantifiable || prevGroupHadQuant {
						return nil, false
					}
					if len(stack) > 0 {
						stack[len(stack)-1].hasQuant = true
					}
					i += closeBrace + 1
					if i+1 < len(pattern) && pattern[i+1] == '?' {
						i++
					}
					prevQuantifiable = false
					prevGroupHadQuant = false
					continue
				}
			}
			prevQuantifiable = true
			prevGroupHadQuant = false
		case '^', '$', '|':
			prevQuantifiable = false
			prevGroupHadQuant = false
		default:
			prevQuantifiable = true
			prevGroupHadQuant = false
		}
	}
	if inClass || len(stack) > 0 {
		return nil, false
	}
	re, err := regexp.Compile("(?i)" + pattern)
	if err != nil {
		return nil, false
	}
	return re, true
}

func isQuantifierBraceSpec(inner string) bool {
	parts := strings.Split(inner, ",")
	if len(parts) > 2 {
		return false
	}
	n1, err1 := strconv.Atoi(parts[0])
	if err1 != nil || n1 < 0 || n1 > 1000 {
		return false
	}
	if len(parts) == 2 && parts[1] != "" {
		n2, err2 := strconv.Atoi(parts[1])
		if err2 != nil || n2 < n1 || n2 > 1000 {
			return false
		}
	}
	return true
}

func readNestedField(obj map[string]any, path string) string {
	var cur any = obj
	for _, seg := range strings.Split(path, ".") {
		m, ok := cur.(map[string]any)
		if !ok || m == nil {
			return ""
		}
		cur = m[seg]
	}
	if cur == nil {
		return ""
	}
	switch v := cur.(type) {
	case string:
		return v
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(v)
	default:
		return MarshalNoEscape(v)
	}
}

func extractOrderedKeysFromRaw(raw string) []string {
	dec := json.NewDecoder(strings.NewReader(raw))
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('{') {
		return nil
	}
	var keys []string
	for dec.More() {
		kt, err := dec.Token()
		if err != nil {
			break
		}
		if ks, ok := kt.(string); ok {
			keys = append(keys, ks)
		}
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			break
		}
	}
	return keys
}

// ChunkJSONRecords detects JSON record arrays, applies optional jsonFilter, converts HTML fields to Markdown,
// and emits one self-contained chunk per record.
func ChunkJSONRecords(params ChunkJSONRecordsParams) *ChunkedJSONRecordsResult {
	ct := strings.ToLower(params.ContentType)
	trimmed := strings.TrimSpace(strings.TrimPrefix(params.RawBody, "\ufeff"))
	if len(trimmed) == 0 || len(trimmed) > MaxChunkJSONBytes {
		return nil
	}
	if !strings.HasPrefix(trimmed, "{") && !strings.HasPrefix(trimmed, "[") {
		return nil
	}
	if !strings.Contains(ct, "json") && !reJSONURLHint.MatchString(params.URL) {
		if !strings.HasPrefix(trimmed, "[") {
			return nil
		}
	}

	rawRecords, containerTitle, ok := extractBoundedChunkRecords(trimmed, MaxChunkJSONRecords)
	if !ok || len(rawRecords) == 0 {
		return nil
	}

	type parsedRecord struct {
		rec map[string]any
		raw json.RawMessage
	}
	records := make([]parsedRecord, 0, len(rawRecords))
	for _, raw := range rawRecords {
		m, isMap := SafeJSONParse(string(raw)).(map[string]any)
		if !isMap || m == nil {
			return nil
		}
		records = append(records, parsedRecord{rec: m, raw: raw})
	}

	htmlToMD := params.HTMLToMD
	if htmlToMD == nil {
		htmlToMD = DefaultHTMLToMD
	}

	var clauses []jsonFilterClause
	if params.JSONFilter != "" {
		clauses = parseJSONFilterClauses(params.JSONFilter)
	}

	filtered := records
	if len(clauses) > 0 {
		filtered = make([]parsedRecord, 0, len(records))
		for _, entry := range records {
			if recordMatchesJSONFilter(entry.rec, clauses) {
				filtered = append(filtered, entry)
			}
		}
	}

	scalarFields := []string{
		"id", "location", "locationsText", "workplaceType", "department", "team",
		"employmentType", "publishedAt", "postedOn", "jobUrl", "applyUrl", "hostedUrl", "absolute_url",
		// Workable
		"city", "state", "country", "employment_type", "published_on", "url", "application_url",
	}
	htmlFields := []string{"descriptionHtml", "content", "description", "body_html", "jobDescription"}

	chunks := make([]JSONRecordChunk, 0, len(filtered))
	mdParts := make([]string, 0, len(filtered))
	for i, entry := range filtered {
		rec := entry.rec
		recID := firstNonEmpty(anyString(rec["id"]), anyString(rec["reqId"]), anyString(rec["jobId"]), anyString(rec["shortcode"]), anyString(rec["slug"]))
		if recID == "" {
			recID = strconv.Itoa(i + 1)
		}
		recTitle := strings.TrimSpace(firstNonEmpty(anyString(rec["title"]), anyString(rec["text"]), anyString(rec["name"])))
		if recTitle == "" {
			recTitle = fmt.Sprintf("Record %d", i+1)
		}
		heading := recTitle
		if recID != "" && recID != recTitle {
			heading = fmt.Sprintf("%s [%s]", recTitle, recID)
		}

		lines := []string{"## " + heading}

		var pay *NormalizedPay
		if rec["compensation"] != nil {
			descPlain, _ := rec["descriptionPlain"].(string)
			pay = parseAshbyPay(rec, descPlain)
		} else if rec["salaryRange"] != nil || rec["salaryDescriptionPlain"] != nil || isJSONArray(rec["lists"]) || rec["additionalPlain"] != nil {
			pay = parseLeverPay(rec, "")
		} else if isJSONArray(rec["pay_input_ranges"]) || isJSONArray(rec["metadata"]) {
			pay = parseGreenhousePay(rec, "")
		}
		if pay != nil {
			lines = append(lines, "- **Compensation**: "+FormatNormalizedPay(pay))
		}

		for _, fk := range scalarFields {
			if fv, ok := rec[fk].(string); ok && strings.TrimSpace(fv) != "" {
				lines = append(lines, fmt.Sprintf("- **%s**: %s", fk, strings.TrimSpace(fv)))
			} else if loc, ok := rec[fk].(map[string]any); ok && fk == "location" {
				// Greenhouse: {"location": {"name": "Berlin"}}
				if name := strings.TrimSpace(anyString(loc["name"])); name != "" {
					lines = append(lines, "- **location**: "+name)
				}
			}
		}
		if cats, ok := rec["categories"].(map[string]any); ok {
			for _, ck := range orderedMapKeys(cats) {
				if cv, ok := cats[ck].(string); ok && strings.TrimSpace(cv) != "" {
					lines = append(lines, fmt.Sprintf("- **%s**: %s", ck, strings.TrimSpace(cv)))
				}
			}
		}

		addedRichBody := false
		for _, hk := range htmlFields {
			hv, ok := rec[hk].(string)
			if !ok || strings.TrimSpace(hv) == "" {
				continue
			}
			decoded := hv
			if reHTMLTagProbeChunk.MatchString(hv) || reHTMLEntityProbe.MatchString(hv) {
				decoded = DecodeEntitiesBasic(hv)
			}
			var md string
			if reHTMLTagProbeChunk.MatchString(decoded) {
				rawMD, _ := htmlToMD(decoded, params.URL)
				md = strings.TrimSpace(rawMD)
			} else {
				md = strings.TrimSpace(decoded)
			}
			if md != "" {
				lines = append(lines, "", md)
				addedRichBody = true
				break
			}
		}
		if !addedRichBody {
			if dp, ok := rec["descriptionPlain"].(string); ok && strings.TrimSpace(dp) != "" {
				lines = append(lines, "", strings.TrimSpace(dp))
				addedRichBody = true
			}
		}
		if lists, ok := rec["lists"].([]any); ok {
			for _, item := range lists {
				lst, ok := item.(map[string]any)
				if !ok {
					continue
				}
				lt, _ := lst["text"].(string)
				lt = strings.TrimSpace(lt)
				lc := ""
				if contentStr, ok := lst["content"].(string); ok {
					rawMD, _ := htmlToMD("<ul>"+contentStr+"</ul>", params.URL)
					lc = strings.TrimSpace(rawMD)
				}
				if lt != "" || lc != "" {
					var sub []string
					if lt != "" {
						sub = append(sub, "### "+lt)
					}
					if lc != "" {
						sub = append(sub, lc)
					}
					lines = append(lines, "", strings.Join(sub, "\n"))
				}
			}
		}
		if !addedRichBody && len(lines) <= 2 {
			for _, k := range extractOrderedKeysFromRaw(string(entry.raw)) {
				if k == "title" || k == "name" || k == "id" {
					continue
				}
				v := rec[k]
				if v == nil {
					continue
				}
				switch vt := v.(type) {
				case string:
					cleanV := strings.TrimSpace(vt)
					if reHTMLTagProbeChunk.MatchString(vt) {
						rawMD, _ := htmlToMD(vt, params.URL)
						cleanV = strings.TrimSpace(rawMD)
					}
					if cleanV != "" {
						lines = append(lines, fmt.Sprintf("- **%s**: %s", k, sliceUTF16Max(cleanV, 1200)))
					}
				case float64:
					lines = append(lines, fmt.Sprintf("- **%s**: %s", k, strconv.FormatFloat(vt, 'f', -1, 64)))
				case bool:
					lines = append(lines, fmt.Sprintf("- **%s**: %t", k, vt))
				}
			}
		}

		text := strings.TrimSpace(strings.Join(lines, "\n"))
		chunks = append(chunks, JSONRecordChunk{
			Ordinal:  i,
			Heading:  heading,
			Text:     text,
			RecordID: recID,
		})
		mdParts = append(mdParts, text)
	}

	return &ChunkedJSONRecordsResult{
		Title:          fmt.Sprintf("%s (%d of %d records)", containerTitle, len(filtered), len(records)),
		TotalRecords:   len(records),
		MatchedRecords: len(filtered),
		Chunks:         chunks,
		Markdown:       strings.Join(mdParts, "\n\n---\n\n"),
	}
}

func isJSONArray(v any) bool {
	_, ok := v.([]any)
	return ok
}

func isRecordContainerKey(key string) bool {
	for _, k := range recordArrayContainerKeys {
		if key == k {
			return true
		}
	}
	return false
}

func skipJSONDepth(dec *json.Decoder, depth int) error {
	for depth > 0 {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		if d, ok := tok.(json.Delim); ok {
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

func skipJSONValue(dec *json.Decoder) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	if d, ok := tok.(json.Delim); ok && (d == '{' || d == '[') {
		return skipJSONDepth(dec, 1)
	}
	return nil
}

// readBoundedObjectArray streams an already-opened JSON array (`[` consumed) and returns its raw object elements when
// every element is a JSON object and the count is within [1, maxRecords]. When drainRest is true, any disqualified
// array is consumed through its closing `]` so an outer object scan can continue.
func readBoundedObjectArray(dec *json.Decoder, maxRecords int, drainRest bool) ([]json.RawMessage, bool, error) {
	var items []json.RawMessage
	valid := true
	for dec.More() {
		if !valid || len(items) >= maxRecords {
			valid = false
			if !drainRest {
				return nil, false, nil
			}
			if err := skipJSONValue(dec); err != nil {
				return nil, false, err
			}
			continue
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return nil, false, err
		}
		t := bytes.TrimSpace(raw)
		if len(t) == 0 || t[0] != '{' {
			valid = false
			if !drainRest {
				return nil, false, nil
			}
			continue
		}
		items = append(items, raw)
	}
	endTok, err := dec.Token()
	if err != nil {
		return nil, false, err
	}
	if d, ok := endTok.(json.Delim); !ok || d != ']' {
		return nil, false, fmt.Errorf("expected closing bracket")
	}
	if !valid || len(items) == 0 {
		return nil, false, nil
	}
	return items, true, nil
}

// extractBoundedChunkRecordsWithKey streams top-level JSON arrays or known record-array container keys without
// materializing giant objects or oversized record arrays into map[string]any / []any.
// For a top-level array containerKey is "".
func extractBoundedChunkRecordsWithKey(trimmed string, maxRecords int) ([]json.RawMessage, string, string, bool) {
	if len(trimmed) == 0 || len(trimmed) > MaxChunkJSONBytes {
		return nil, "", "", false
	}
	dec := json.NewDecoder(strings.NewReader(trimmed))
	first, err := dec.Token()
	if err != nil {
		return nil, "", "", false
	}
	delim, ok := first.(json.Delim)
	if !ok {
		return nil, "", "", false
	}
	switch delim {
	case '[':
		items, valid, err := readBoundedObjectArray(dec, maxRecords, false)
		if err != nil || !valid {
			return nil, "", "", false
		}
		if _, err := dec.Token(); err != io.EOF {
			return nil, "", "", false
		}
		return items, "", "JSON Records", true
	case '{':
		containerTitle := "JSON Records"
		candidates := make(map[string][]json.RawMessage, len(recordArrayContainerKeys))
		for dec.More() {
			kTok, err := dec.Token()
			if err != nil {
				return nil, "", "", false
			}
			key, ok := kTok.(string)
			if !ok {
				return nil, "", "", false
			}
			if key == "organizationName" {
				var raw json.RawMessage
				if err := dec.Decode(&raw); err != nil {
					return nil, "", "", false
				}
				var name string
				if json.Unmarshal(raw, &name) == nil && name != "" {
					containerTitle = name
				}
				continue
			}
			if isRecordContainerKey(key) {
				vTok, err := dec.Token()
				if err != nil {
					return nil, "", "", false
				}
				if d, ok := vTok.(json.Delim); ok {
					switch d {
					case '[':
						items, valid, err := readBoundedObjectArray(dec, maxRecords, true)
						if err != nil {
							return nil, "", "", false
						}
						if valid {
							candidates[key] = items
						}
					case '{':
						if err := skipJSONDepth(dec, 1); err != nil {
							return nil, "", "", false
						}
					default:
						return nil, "", "", false
					}
				}
				continue
			}
			if err := skipJSONValue(dec); err != nil {
				return nil, "", "", false
			}
		}
		endTok, err := dec.Token()
		if err != nil {
			return nil, "", "", false
		}
		if d, ok := endTok.(json.Delim); !ok || d != '}' {
			return nil, "", "", false
		}
		if _, err := dec.Token(); err != io.EOF {
			return nil, "", "", false
		}
		for _, key := range recordArrayContainerKeys {
			if items, found := candidates[key]; found && len(items) > 0 {
				return items, key, containerTitle, true
			}
		}
	}
	return nil, "", "", false
}

// extractBoundedChunkRecords streams top-level JSON arrays or known record-array container keys without materializing
// giant objects or oversized record arrays into map[string]any / []any.
func extractBoundedChunkRecords(trimmed string, maxRecords int) ([]json.RawMessage, string, bool) {
	items, _, title, ok := extractBoundedChunkRecordsWithKey(trimmed, maxRecords)
	return items, title, ok
}

func orderedMapKeys(m map[string]any) []string {
	if len(m) == 0 {
		return nil
	}
	raw := MarshalNoEscape(m)
	return extractOrderedKeysFromRaw(raw)
}

// recordMatchesJSONFilter reports whether rec satisfies every jsonFilter clause (shared by ChunkJSONRecords and
// FilterJSONRecordsRaw so Markdown and JSON output select exactly the same records).
func recordMatchesJSONFilter(rec map[string]any, clauses []jsonFilterClause) bool {
	matchAll := true
	for _, c := range clauses {
		val := readNestedField(rec, c.field)
		switch c.op {
		case "=":
			if !strings.EqualFold(val, c.value) {
				matchAll = false
			}
		case "!=":
			if strings.EqualFold(val, c.value) {
				matchAll = false
			}
		default:
			if c.re == nil {
				if reRegexMetachar.MatchString(c.value) || len(c.value) > 256 {
					matchAll = false
				} else if !strings.Contains(strings.ToLower(val), strings.ToLower(c.value)) {
					matchAll = false
				}
			} else {
				subj := sliceUTF16Max(val, 2048)
				if !c.re.MatchString(subj) {
					matchAll = false
				}
			}
		}
		if !matchAll {
			break
		}
	}
	return matchAll
}

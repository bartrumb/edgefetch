package extract

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

const (
	devInfraMaxJSONBytes = maxSiteJSONBytes
	devInfraMaxTextBytes = 4 * 1024 * 1024
	devInfraMaxRecords   = 25
)

var (
	devInfraFinalizeOpts = finalizeDocOpts{MaxRecords: devInfraMaxRecords}
)

// formatAPIsGuruList formats the APIs.guru directory, or the part of it that fits in devInfraMaxTextBytes.
func formatAPIsGuruList(body string, _ map[string]string, pageURL string) (*DeclarativeFormattedDoc, bool) {
	if len(body) > devInfraMaxTextBytes {
		body = truncateUTF8Safe(body, devInfraMaxTextBytes)
	}
	doc, ok := devInfraFormatAPIsGuruListBounded(body, pageURL)
	return finishFormattedDoc(doc, ok, devInfraFinalizeOpts)
}

// formatWebCompatData formats browser support data, or the part of it that fits in devInfraMaxTextBytes.
func formatWebCompatData(body string, _ map[string]string, pageURL string) (*DeclarativeFormattedDoc, bool) {
	if len(body) > devInfraMaxTextBytes {
		body = truncateUTF8Safe(body, devInfraMaxTextBytes)
	}
	doc, ok := devInfraFormatWebCompatText(body, pageURL)
	return finishFormattedDoc(doc, ok, devInfraFinalizeOpts)
}

// ── Prefilters & Shared Hygiene Helpers ──────────────────────────────────────────────────────────

func devInfraIntPtr(n int) *int    { return &n }
func devInfraBoolPtr(b bool) *bool { return &b }

func devInfraStringVal(v any) string {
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

func devInfraPlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(devInfraStringVal(v), maxLen)
}

func devInfraFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func devInfraAddLink(links *[]string, seen map[string]bool, raw, base string) {
	u := SanitizeSchemaHTTPSURL(raw, base)
	if u != "" && !seen[u] {
		seen[u] = true
		*links = append(*links, u)
	}
}

func devInfraNestedMap(obj map[string]any, keys ...string) map[string]any {
	cur := obj
	for _, k := range keys {
		if cur == nil {
			return nil
		}
		next, ok := cur[k].(map[string]any)
		if !ok {
			return nil
		}
		cur = next
	}
	return cur
}

// ── Ansible Galaxy & Puppet Forge ───────────────────────────────────────────────────────────

func devInfraSkipJSONValue(dec *json.Decoder) error {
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

// ── APIs.guru (metrics.json, <provider>.json & bounded Range list.json) ─────────────────────

// devInfraFormatAPIsGuruListBounded scans Range-truncated list.json linearly up to 25 complete top-level provider entries.
func devInfraFormatAPIsGuruListBounded(rawBody, origURL string) (*DeclarativeFormattedDoc, bool) {
	s := strings.TrimSpace(strings.TrimPrefix(rawBody, "\xEF\xBB\xBF"))
	if len(s) < 2 || s[0] != '{' {
		return nil, false
	}

	var recs []map[string]any
	var rows [][]string
	var links []string
	seen := make(map[string]bool)

	i := 1
	n := len(s)
	skipWS := func() {
		for i < n && (s[i] == ' ' || s[i] == '\t' || s[i] == '\r' || s[i] == '\n' || s[i] == ',') {
			i++
		}
	}
	parseJSONStringEnd := func(start int) (string, int, bool) {
		if start >= n || s[start] != '"' {
			return "", start, false
		}
		j := start + 1
		for j < n {
			c := s[j]
			if c == '\\' {
				j += 2
				continue
			}
			if c == '"' {
				var out string
				if err := json.Unmarshal([]byte(s[start:j+1]), &out); err != nil {
					return "", j + 1, false
				}
				return out, j + 1, true
			}
			j++
		}
		return "", n, false
	}

	for i < n && len(recs) < devInfraMaxRecords {
		skipWS()
		if i >= n || s[i] == '}' {
			break
		}
		if s[i] != '"' {
			break
		}
		apiKey, afterKey, okKey := parseJSONStringEnd(i)
		i = afterKey
		if !okKey {
			break
		}
		skipWS()
		if i >= n || s[i] != ':' {
			break
		}
		i++
		for i < n && (s[i] == ' ' || s[i] == '\t' || s[i] == '\r' || s[i] == '\n') {
			i++
		}
		if i >= n || s[i] != '{' {
			break
		}
		valStart := i
		depth := 0
		inStr := false
		complete := false
		for i < n {
			c := s[i]
			if inStr {
				if c == '\\' {
					i += 2
					continue
				}
				if c == '"' {
					inStr = false
				}
				i++
				continue
			}
			switch c {
			case '"':
				inStr = true
			case '{':
				depth++
			case '}':
				depth--
				if depth == 0 {
					i++
					complete = true
				}
			}
			if complete {
				break
			}
			i++
		}
		if !complete {
			// Truncated trailing entry at Range boundary — stop cleanly without failing.
			break
		}
		parsedEntry, okDec := decodeJSONWithNumbers([]byte(s[valStart:i]))
		if !okDec {
			continue
		}
		entry, okMap := parsedEntry.(map[string]any)
		if !okMap {
			continue
		}
		preferred := devInfraPlain(entry["preferred"], 48)
		var apiTitle, swURL string
		if versMap := devInfraNestedMap(entry, "versions"); versMap != nil {
			var vObj map[string]any
			if preferred != "" {
				vObj = devInfraNestedMap(versMap, preferred)
			}
			if vObj == nil {
				vKeys := make([]string, 0, len(versMap))
				for vk := range versMap {
					vKeys = append(vKeys, vk)
				}
				sort.Strings(vKeys)
				for _, vk := range vKeys {
					if vm, okVM := versMap[vk].(map[string]any); okVM {
						vObj = vm
						break
					}
				}
			}
			if vObj != nil {
				if info := devInfraNestedMap(vObj, "info"); info != nil {
					apiTitle = devInfraPlain(info["title"], 140)
				}
				swURL = SanitizeSchemaHTTPSURL(devInfraStringVal(vObj["swaggerUrl"]), origURL)
				devInfraAddLink(&links, seen, swURL, origURL)
			}
		}
		apiTitle = devInfraFirstNonEmpty(apiTitle, apiKey)
		rows = append(rows, []string{
			escapeDeclMarkdownBrackets(apiKey),
			escapeDeclMarkdownBrackets(apiTitle),
			devInfraFirstNonEmpty(preferred, "-"),
		})
		rec := map[string]any{"apiKey": apiKey, "title": apiTitle, "preferred": preferred}
		if swURL != "" {
			rec["swaggerUrl"] = swURL
		}
		recs = append(recs, rec)
	}

	skipWS()
	reachedClose := i < n && s[i] == '}'
	if len(recs) == 0 {
		if i >= n {
			title := "APIs.guru Directory Index (Bounded Sample)"
			md := "# " + title + "\n\n- **Returned**: 0\n- **Truncated**: true\n\nNo complete API entries fit within the bounded prefix."
			return &DeclarativeFormattedDoc{
				Title:     title,
				Markdown:  md,
				Returned:  devInfraIntPtr(0),
				Truncated: devInfraBoolPtr(true),
			}, true
		}
		return nil, false
	}
	isTruncated := !reachedClose
	nextCur := ""
	if isTruncated {
		nextCur = strconv.Itoa(len(recs))
	}
	title := "APIs.guru Directory Index (Bounded Sample)"
	md := "# " + title + "\n\n" + formatDeclarativeGFMTable([]string{"API Key", "Title", "Preferred"}, rows)
	return &DeclarativeFormattedDoc{
		Title:      title,
		Markdown:   md,
		Links:      links,
		Records:    recs,
		Returned:   devInfraIntPtr(len(recs)),
		Truncated:  devInfraBoolPtr(isTruncated),
		NextCursor: nextCur,
	}, true
}

// ── Web Compatibility Data (webstatus.dev, MDN BCD, CanIUse JSON, web-features, caniuse HTML) ─

func devInfraFormatWebCompatText(rawBody, origURL string) (*DeclarativeFormattedDoc, bool) {
	trimmed := strings.TrimSpace(strings.TrimPrefix(rawBody, "\xEF\xBB\xBF"))
	if len(trimmed) < 2 || trimmed[0] != '{' {
		return nil, false
	}

	dec := json.NewDecoder(strings.NewReader(trimmed))
	dec.UseNumber()
	tok, err := dec.Token()
	if err != nil {
		return nil, false
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '{' {
		return nil, false
	}

	var browserNames []string
	var groupCount int
	var snapshotCount int
	var rows [][]string
	var recs []map[string]any
	sawFeatures := false
	sawMoreFeatures := false
	sawTopError := false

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
				goto doneStream
			}
			if hasTruthyJSONErrorValue(v) {
				sawTopError = true
			}
		case "browsers":
			var bm map[string]any
			if dec.Decode(&bm) != nil {
				goto doneStream
			}
			for bk := range bm {
				browserNames = append(browserNames, bk)
			}
			sort.Strings(browserNames)
		case "groups":
			var gm map[string]any
			if dec.Decode(&gm) != nil {
				goto doneStream
			}
			groupCount = len(gm)
		case "snapshots":
			var sm map[string]any
			if dec.Decode(&sm) != nil {
				goto doneStream
			}
			snapshotCount = len(sm)
		case "features":
			sawFeatures = true
			fTok, fErr := dec.Token()
			if fErr != nil {
				sawMoreFeatures = true
				goto doneStream
			}
			if fd, okFD := fTok.(json.Delim); !okFD || fd != '{' {
				goto doneStream
			}
			for dec.More() {
				if len(recs) >= devInfraMaxRecords {
					sawMoreFeatures = true
					goto doneStream
				}
				fkt, fkErr := dec.Token()
				if fkErr != nil {
					sawMoreFeatures = true
					goto doneStream
				}
				fk, okFK := fkt.(string)
				if !okFK {
					break
				}
				var fm map[string]any
				if dec.Decode(&fm) != nil {
					sawMoreFeatures = true
					goto doneStream
				}
				if fm == nil {
					continue
				}
				fname := devInfraFirstNonEmpty(devInfraPlain(fm["name"], 120), fk)
				var baseStr string
				if st := devInfraNestedMap(fm, "status"); st != nil {
					baseStr = devInfraPlain(st["baseline"], 32)
				}
				desc := devInfraFirstNonEmpty(devInfraPlain(fm["description"], 160), "-")
				rows = append(rows, []string{fk, escapeDeclMarkdownBrackets(fname), devInfraFirstNonEmpty(baseStr, "-"), escapeDeclMarkdownBrackets(desc)})
				recs = append(recs, map[string]any{"featureId": fk, "name": fname, "baseline": baseStr})
			}
			// Consumed all features in the object; try reading closing '}'.
			if endTok, endErr := dec.Token(); endErr != nil {
				sawMoreFeatures = true
			} else if ed, okED := endTok.(json.Delim); !okED || ed != '}' {
				sawMoreFeatures = true
			}
			goto doneStream
		default:
			if devInfraSkipJSONValue(dec) != nil {
				goto doneStream
			}
		}
	}

doneStream:
	if sawTopError && len(recs) == 0 {
		return nil, false
	}
	if sawFeatures {
		if len(recs) == 0 {
			return nil, false
		}
		title := "web-features Baseline Dataset"
		var md strings.Builder
		md.WriteString("# ")
		md.WriteString(title)
		md.WriteString("\n\n")
		if len(browserNames) > 0 {
			md.WriteString("- **Browsers**: ")
			md.WriteString(strings.Join(browserNames, ", "))
			md.WriteByte('\n')
		}
		if groupCount > 0 {
			md.WriteString(fmt.Sprintf("- **Groups**: %d\n", groupCount))
		}
		if snapshotCount > 0 {
			md.WriteString(fmt.Sprintf("- **Snapshots**: %d\n", snapshotCount))
		}
		md.WriteString(fmt.Sprintf("- **Returned**: %d", len(recs)))
		if sawMoreFeatures {
			md.WriteString(" (bounded prefix stream)")
		}
		md.WriteString("\n\n")
		md.WriteString(formatDeclarativeGFMTable([]string{"ID", "Feature", "Baseline", "Description"}, rows))
		doc := &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  md.String(),
			Records:   recs,
			Returned:  devInfraIntPtr(len(recs)),
			Truncated: devInfraBoolPtr(sawMoreFeatures),
		}
		if sawMoreFeatures {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return doc, true
	}

	// Non-`features` web-compat payloads (`api.webstatus.dev`, `caniuse`, `@mdn/browser-compat-data`) when complete JSON.
	if len(trimmed) <= devInfraMaxJSONBytes {
		return FormatAdapterDSLV2Twin("web-compat-data", trimmed, origURL)
	}
	return nil, false
}

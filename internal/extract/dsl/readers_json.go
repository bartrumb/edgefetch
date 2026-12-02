package dsl

import (
	"bytes"
	"encoding/json"
	"html"
	"io"
	"strconv"
	"strings"
)

type stage1Result struct {
	rootObj      map[string]any
	rawJSONBytes []byte
	unwrappedArr bool
	usedFindIn   bool
	htmlCtx      *htmlReadContext
	directDoc    *Document // populated by specialized XML/text/preset readers that emit directly
}

// checkJSONDepthAndKeysLinear verifies max nesting depth and (when maxKeys > 0) max object key count
// in a single zero-allocation O(n) pass before `json.NewDecoder.Decode` allocates Go maps/slices.
func checkJSONDepthAndKeysLinear(trimmed []byte, maxDepth, maxKeys int) bool {
	depth := 0
	keys := 0
	inStr := false
	esc := false
	var isObjStack [64]bool
	for i := 0; i < len(trimmed); i++ {
		ch := trimmed[i]
		if inStr {
			if esc {
				esc = false
			} else if ch == '\\' {
				esc = true
			} else if ch == '"' {
				inStr = false
			}
			continue
		}
		switch ch {
		case '"':
			inStr = true
		case '{':
			depth++
			if depth > maxDepth {
				return false
			}
			if depth < len(isObjStack) {
				isObjStack[depth] = true
			}
		case '[':
			depth++
			if depth > maxDepth {
				return false
			}
			if depth < len(isObjStack) {
				isObjStack[depth] = false
			}
		case '}', ']':
			if depth <= 0 {
				return false
			}
			depth--
		case ':':
			if maxKeys > 0 && depth > 0 && depth < len(isObjStack) && isObjStack[depth] {
				keys++
				if keys > maxKeys {
					return false
				}
			}
		}
	}
	return !inStr && depth == 0
}

// decodeBoundedJSON decodes raw JSON bytes using `UseNumber()` while strictly enforcing `maxBytes`,
// `maxDepth`, and (when `maxKeys > 0`) total object key count in a single zero-alloc pre-pass BEFORE
// building heap structures.
func decodeBoundedJSON(raw []byte, maxBytes, maxDepth, maxKeys int) (any, bool) {
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte("\ufeff")))
	if len(trimmed) == 0 || (maxBytes > 0 && len(trimmed) > maxBytes) {
		return nil, false
	}
	if maxDepth <= 0 {
		maxDepth = MaxJSONDepth
	}
	if !checkJSONDepthAndKeysLinear(trimmed, maxDepth, maxKeys) {
		return nil, false
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var val any
	if err := dec.Decode(&val); err != nil {
		return nil, false
	}
	// Reject trailing non-whitespace garbage tokens so malformed concatenated payloads fail closed.
	if extraTok, extraErr := dec.Token(); extraErr != io.EOF || extraTok != nil {
		return nil, false
	}
	return val, true
}

func stripXSSIPrefix(s string) string {
	trimmed := strings.TrimSpace(strings.TrimPrefix(s, "\ufeff"))
	switch {
	case strings.HasPrefix(trimmed, "])}while(1);</x>"):
		return strings.TrimSpace(trimmed[len("])}while(1);</x>"):])
	case strings.HasPrefix(trimmed, "])}while(1);"):
		return strings.TrimSpace(trimmed[len("])}while(1);"):])
	case strings.HasPrefix(trimmed, ")]}'"):
		rest := trimmed[4:]
		if nl := strings.IndexByte(rest, '\n'); nl >= 0 && nl < 8 {
			return strings.TrimSpace(rest[nl+1:])
		}
		return strings.TrimSpace(rest)
	default:
		return trimmed
	}
}

func extractInertiaDataPageBytes(rawHTML string) ([]byte, bool) {
	idx := strings.Index(rawHTML, "data-page=")
	if idx < 0 {
		return nil, false
	}
	rest := rawHTML[idx+len("data-page="):]
	if len(rest) < 2 || (rest[0] != '"' && rest[0] != '\'') {
		return nil, false
	}
	q := rest[0]
	end := strings.IndexByte(rest[1:], q)
	if end < 0 {
		return nil, false
	}
	unesc := html.UnescapeString(rest[1 : 1+end])
	return []byte(unesc), true
}

func readJSONSource(input Input, spec *JSONSourceSpec) (*stage1Result, bool, bool) {
	var js JSONSourceSpec
	if spec != nil {
		js = *spec
	}
	var rawBytes []byte
	switch js.EmbeddedFrom {
	case "inertia_data_page":
		jb, ok := extractInertiaDataPageBytes(input.Body)
		if !ok {
			return nil, false, false
		}
		rawBytes = jb
	case "script_id":
		if js.ScriptID == "" {
			return nil, false, false
		}
		inner, ok := findElementInnerLinear(input.Body, "script", func(a string) bool {
			id, _ := getAttrValueLinear(a, "id")
			return id == js.ScriptID
		}, 0)
		if !ok || strings.TrimSpace(inner) == "" {
			return nil, false, false
		}
		rawBytes = []byte(strings.TrimPrefix(strings.TrimSpace(inner), "\ufeff"))
	case "data_attr":
		if js.DataAttr == "" || indexFoldASCII(input.Body, strings.ToLower(js.DataAttr)) < 0 {
			return nil, false, false
		}
		doc := parseHTMLDoc(input.Body, MaxHTMLBytes)
		el := doc.first("[" + js.DataAttr + "]")
		if el == nil {
			return nil, false, false
		}
		rawAttr := el.attrOrEmpty(js.DataAttr)
		if rawAttr == "" {
			return nil, false, false
		}
		rawBytes = []byte(strings.TrimPrefix(strings.TrimSpace(html.UnescapeString(rawAttr)), "\ufeff"))
	case "xssi":
		rawBytes = []byte(stripXSSIPrefix(input.Body))
	default:
		rawBytes = []byte(strings.TrimPrefix(input.Body, "\ufeff"))
	}

	parsed, ok := decodeBoundedJSON(rawBytes, MaxJSONBytes, MaxJSONDepth, 0)
	if !ok || parsed == nil {
		return nil, false, false
	}

	rootVal := parsed
	unwrappedArray := false
	if js.WrapRootArrayAs != "" {
		if arr, isArr := rootVal.([]any); isArr {
			rootVal = map[string]any{js.WrapRootArrayAs: arr}
		}
	}
	if js.UnwrapFirstArrayElement {
		if arr, isArr := rootVal.([]any); isArr {
			if len(arr) == 0 {
				return nil, false, false
			}
			rootVal = arr[0]
			unwrappedArray = true
		}
	}
	rootObj, isObj := rootVal.(map[string]any)
	if !isObj {
		return nil, false, false
	}
	if js.RootPath != "" {
		sub, subOK := GetByDotPath(rootObj, js.RootPath).(map[string]any)
		if !subOK || sub == nil {
			return nil, false, false
		}
		rootObj = sub
	}

	usedFindIn := false
	if js.FindInArray != nil {
		matched, tryFallback, fOK := evalFindInArray(rootObj, js.FindInArray, input.Params)
		if !fOK {
			return nil, tryFallback, false
		}
		rootObj = matched
		usedFindIn = true
	}

	if js.ParallelArrays != nil {
		rows := zipParallelArrays(rootObj, js.ParallelArrays, 0)
		into := js.IntoField
		if into == "" {
			into = "items"
		}
		cloned := make(map[string]any, len(rootObj)+1)
		for k, v := range rootObj {
			cloned[k] = v
		}
		anyRows := make([]any, len(rows))
		for i, r := range rows {
			anyRows[i] = r
		}
		cloned[into] = anyRows
		rootObj = cloned
	}

	return &stage1Result{
		rootObj:      rootObj,
		rawJSONBytes: rawBytes,
		unwrappedArr: unwrappedArray,
		usedFindIn:   usedFindIn,
	}, false, true
}

func evalFindInArray(rootObj map[string]any, fia *FindInArraySpec, params map[string]string) (matched map[string]any, tryFallback bool, ok bool) {
	arr, isArr := GetByDotPath(rootObj, fia.ArrayPath).([]any)
	if !isArr {
		return nil, false, false
	}
	want := expandPlainTemplate(fia.MatchTemplate, func(k string) string { return params[k] })
	if want == "" {
		return nil, true, false
	}
	wantEnds := ""
	if fia.EndsWithTemplate != "" {
		wantEnds = expandPlainTemplate(fia.EndsWithTemplate, func(k string) string { return params[k] })
	}
	mFields := fia.MatchFields
	if len(mFields) == 0 && fia.MatchField != "" {
		mFields = []string{fia.MatchField}
	}
	scanLim := len(arr)
	if scanLim > MaxCollectionItems {
		scanLim = MaxCollectionItems
	}
	for _, item := range arr[:scanLim] {
		obj, okObj := item.(map[string]any)
		if !okObj {
			continue
		}
		hit := false
		for _, mf := range mFields {
			got := ScalarToString(GetByDotPath(obj, mf))
			if got != "" && ((fia.IgnoreCase && strings.EqualFold(got, want)) || (!fia.IgnoreCase && got == want)) {
				hit = true
				break
			}
		}
		if !hit && fia.EndsWithField != "" && wantEnds != "" {
			gotEnd := ScalarToString(GetByDotPath(obj, fia.EndsWithField))
			if strings.HasSuffix(gotEnd, wantEnds) {
				hit = true
			}
		}
		if hit {
			return obj, false, true
		}
	}
	return nil, true, false
}

// zipParallelArrays zips parallel column arrays under BasePath into `[]map[string]any` (`maxItems <= 2000`).
func zipParallelArrays(rootObj map[string]any, pa *ParallelArraysSpec, sectionLimit int) []map[string]any {
	if pa == nil || len(pa.Fields) == 0 {
		return nil
	}
	base := any(rootObj)
	if pa.BasePath != "" {
		base = GetByDotPath(rootObj, pa.BasePath)
	}
	baseMap, okB := base.(map[string]any)
	if !okB {
		return nil
	}
	colMap := make(map[string][]any, len(pa.Fields))
	maxLen := 0
	for alias, srcKey := range pa.Fields {
		if a, isA := GetByDotPath(baseMap, srcKey).([]any); isA {
			colMap[alias] = a
			if len(a) > maxLen {
				maxLen = len(a)
			}
		}
	}
	capItems := pa.MaxItems
	if capItems <= 0 {
		capItems = 500
	}
	if capItems > MaxCollectionItems {
		capItems = MaxCollectionItems
	}
	if maxLen > capItems {
		maxLen = capItems
	}
	allowSet := make(map[string]bool)
	if pa.PriorityFilterAfter != nil {
		for _, av := range pa.PriorityFilterAfter.AllowValues {
			allowSet[av] = true
		}
	}
	out := make([]map[string]any, 0, minInt(maxLen, 64))
	for i := 0; i < maxLen; i++ {
		rowObj := make(map[string]any, len(pa.Fields))
		for alias := range pa.Fields {
			if i < len(colMap[alias]) {
				rowObj[alias] = colMap[alias][i]
			}
		}
		if pa.PriorityFilterAfter != nil && len(out) >= pa.PriorityFilterAfter.Index {
			if !allowSet[ScalarToString(rowObj[pa.PriorityFilterAfter.Field])] {
				continue
			}
		}
		out = append(out, rowObj)
		if sectionLimit > 0 && len(out) >= sectionLimit {
			break
		}
	}
	return out
}

func extractOrderedObjectKeysFromRaw(raw []byte, pathSegs []string) []string {
	if len(raw) == 0 {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	keys, _ := walkOrderedJSONKeys(dec, pathSegs)
	if len(keys) > 500 {
		keys = keys[:500]
	}
	return keys
}

func walkOrderedJSONKeys(dec *json.Decoder, segs []string) ([]string, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	delim, isDelim := tok.(json.Delim)
	if !isDelim {
		return nil, nil
	}
	if len(segs) == 0 {
		if delim != '{' {
			return nil, skipJSONCompositeRest(dec)
		}
		var keys []string
		for dec.More() {
			kt, kErr := dec.Token()
			if kErr != nil {
				return keys, kErr
			}
			if ks, ok := kt.(string); ok {
				keys = append(keys, ks)
			}
			if err := skipJSONValue(dec); err != nil {
				return keys, err
			}
		}
		_, _ = dec.Token()
		return keys, nil
	}

	head := segs[0]
	switch delim {
	case '{':
		var found []string
		for dec.More() {
			kt, kErr := dec.Token()
			if kErr != nil {
				return nil, kErr
			}
			ks, _ := kt.(string)
			if ks == head && found == nil {
				res, rErr := walkOrderedJSONKeys(dec, segs[1:])
				if rErr != nil {
					return res, rErr
				}
				found = res
			} else if err := skipJSONValue(dec); err != nil {
				return nil, err
			}
		}
		_, _ = dec.Token()
		return found, nil
	case '[':
		wantIdx, convErr := strconv.Atoi(head)
		if convErr != nil || wantIdx < 0 {
			return nil, skipJSONCompositeRest(dec)
		}
		idx := 0
		var found []string
		for dec.More() {
			if idx == wantIdx {
				res, rErr := walkOrderedJSONKeys(dec, segs[1:])
				if rErr != nil {
					return res, rErr
				}
				found = res
			} else if err := skipJSONValue(dec); err != nil {
				return nil, err
			}
			idx++
		}
		_, _ = dec.Token()
		return found, nil
	}
	return nil, nil
}

func skipJSONValue(dec *json.Decoder) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	if _, isDelim := tok.(json.Delim); isDelim {
		return skipJSONCompositeRest(dec)
	}
	return nil
}

func skipJSONCompositeRest(dec *json.Decoder) error {
	depth := 1
	for depth > 0 {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		if d, isDelim := tok.(json.Delim); isDelim {
			if d == '{' || d == '[' {
				depth++
			} else if d == '}' || d == ']' {
				depth--
			}
		}
	}
	return nil
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

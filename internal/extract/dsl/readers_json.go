package dsl

import (
	"bytes"
	"encoding/json"
	"fmt"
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
	varLinks     []string  // links from top-level `collectLinks` vars' HTML-to-Markdown conversion, in order
	// fragOrderedKeys holds the source order of `kv` table and `dlKv` outputs of `source.json.htmlFragments`.
	fragOrderedKeys map[string][]string
	// delimitedInto and delimitedColOrder preserve CSV/TSV column order for `autoColumns.order: document` and `kvTable`.
	delimitedInto     string
	delimitedColOrder []string
}

// capJSONArraysAndCheckLimitsLinear verifies max nesting depth and (when maxKeys > 0) max object key count
// in a single O(n) pass BEFORE `json.NewDecoder.Decode` allocates Go maps/slices. When `maxArrayElems > 0`,
// any JSON array with more than `maxArrayElems` elements has trailing elements past `maxArrayElems` spliced
// out at the byte level (while still verifying balanced brackets/strings and `maxDepth` across the rest of
// the payload and preserving sibling keys after the array), avoiding thousands of discarded heap allocations.
func capJSONArraysAndCheckLimitsLinear(trimmed []byte, maxDepth, maxKeys, maxArrayElems int) ([]byte, bool) {
	depth := 0
	keys := 0
	inStr := false
	esc := false
	var isObjStack [64]bool
	var commaCount [64]int

	skipAboveDepth := 0
	cropped := false
	lastCopy := 0
	var outBuf []byte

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
				return nil, false
			}
			if depth < len(isObjStack) {
				isObjStack[depth] = true
				commaCount[depth] = 0
			}
		case '[':
			depth++
			if depth > maxDepth {
				return nil, false
			}
			if depth < len(isObjStack) {
				isObjStack[depth] = false
				commaCount[depth] = 0
			}
		case '}':
			if depth <= 0 || (depth < len(isObjStack) && !isObjStack[depth]) {
				return nil, false
			}
			depth--
		case ']':
			if depth <= 0 || (depth < len(isObjStack) && isObjStack[depth]) {
				return nil, false
			}
			if skipAboveDepth > 0 && depth == skipAboveDepth {
				skipAboveDepth = 0
				lastCopy = i
			}
			depth--
		case ',':
			if skipAboveDepth == 0 && maxArrayElems > 0 && depth > 0 && depth < len(isObjStack) && !isObjStack[depth] {
				commaCount[depth]++
				if commaCount[depth] == maxArrayElems {
					if !cropped {
						cropped = true
						outBuf = make([]byte, 0, minInt(len(trimmed), 512*1024))
					}
					outBuf = append(outBuf, trimmed[lastCopy:i]...)
					skipAboveDepth = depth
				}
			}
		case ':':
			if maxKeys > 0 && depth > 0 && depth < len(isObjStack) && isObjStack[depth] {
				keys++
				if keys > maxKeys {
					return nil, false
				}
			}
		}
	}
	if inStr || depth != 0 {
		return nil, false
	}
	if !cropped {
		return trimmed, true
	}
	outBuf = append(outBuf, trimmed[lastCopy:]...)
	return outBuf, true
}

// decodeBoundedJSON decodes raw JSON bytes using `UseNumber()` while strictly enforcing `maxBytes`,
// `maxDepth`, and (when `maxKeys > 0`) total object key count in a single linear pre-pass BEFORE
// building heap structures.
func decodeBoundedJSON(raw []byte, maxBytes, maxDepth, maxKeys int) (any, bool) {
	return decodeBoundedJSONWithArrayCap(raw, maxBytes, maxDepth, maxKeys, MaxCollectionItems)
}

func decodeBoundedJSONWithArrayCap(raw []byte, maxBytes, maxDepth, maxKeys, maxArrayElems int) (any, bool) {
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte("\ufeff")))
	if len(trimmed) == 0 || (maxBytes > 0 && len(trimmed) > maxBytes) {
		return nil, false
	}
	if maxDepth <= 0 {
		maxDepth = MaxJSONDepth
	}
	boundedBytes, ok := capJSONArraysAndCheckLimitsLinear(trimmed, maxDepth, maxKeys, maxArrayElems)
	if !ok {
		return nil, false
	}
	dec := json.NewDecoder(bytes.NewReader(boundedBytes))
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

func readJSONSource(input Input, spec *JSONSourceSpec, opts ExecuteOptions, vc *variantEvalCache) (*stage1Result, bool, bool) {
	var js JSONSourceSpec
	if spec != nil {
		js = *spec
	}
	var rawBytes []byte
	var parsed any
	var ok bool
	switch js.EmbeddedFrom {
	case "inertia_data_page":
		jb, okE := extractInertiaDataPageBytes(input.Body)
		if !okE {
			return nil, false, false
		}
		rawBytes = jb
		parsed, ok = decodeBoundedJSON(rawBytes, MaxJSONSourceBytes, MaxJSONDepth, 0)
	case "script_id":
		if js.ScriptID == "" {
			return nil, false, false
		}
		inner, okS := findElementInnerLinear(input.Body, "script", func(a string) bool {
			id, _ := getAttrValueLinear(a, "id")
			return id == js.ScriptID
		}, 0)
		if !okS || strings.TrimSpace(inner) == "" {
			return nil, false, false
		}
		rawBytes = []byte(strings.TrimPrefix(strings.TrimSpace(inner), "\ufeff"))
		parsed, ok = decodeBoundedJSON(rawBytes, MaxJSONSourceBytes, MaxJSONDepth, 0)
	case "data_attr":
		if js.DataAttr == "" || indexFoldASCII(input.Body, strings.ToLower(js.DataAttr)) < 0 {
			return nil, false, false
		}
		var doc *htmlDoc
		if vc != nil {
			doc = vc.getDoc()
		} else {
			doc = parseHTMLDoc(input.Body, MaxHTMLBytes)
		}
		el := doc.first("[" + js.DataAttr + "]")
		if el == nil {
			return nil, false, false
		}
		rawAttr := el.attrOrEmpty(js.DataAttr)
		if rawAttr == "" {
			return nil, false, false
		}
		rawBytes = []byte(strings.TrimPrefix(strings.TrimSpace(html.UnescapeString(rawAttr)), "\ufeff"))
		parsed, ok = decodeBoundedJSON(rawBytes, MaxJSONSourceBytes, MaxJSONDepth, 0)
	case "xssi":
		if vc != nil && (strings.HasPrefix(strings.TrimSpace(strings.TrimPrefix(input.Body, "\ufeff")), "])}while(1);") || strings.HasPrefix(strings.TrimSpace(strings.TrimPrefix(input.Body, "\ufeff")), ")]}'")) {
			parsed, rawBytes = vc.getJSONWithRaw()
			ok = parsed != nil
		} else {
			rawBytes = []byte(stripXSSIPrefix(input.Body))
			parsed, ok = decodeBoundedJSON(rawBytes, MaxJSONSourceBytes, MaxJSONDepth, 0)
		}
	default:
		if vc != nil {
			parsed, rawBytes = vc.getJSONWithRaw()
			ok = parsed != nil
		} else {
			rawBytes = []byte(strings.TrimPrefix(input.Body, "\ufeff"))
			parsed, ok = decodeBoundedJSON(rawBytes, MaxJSONSourceBytes, MaxJSONDepth, 0)
		}
	}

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
		rows := zipParallelArrays(rootObj, js.ParallelArrays, input.Params, 0)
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

	if len(js.ResolveRefs) > 0 {
		rootObj = applyResolveRefs(rootObj, js.ResolveRefs)
	}

	if len(js.ParseJSONFields) > 0 {
		rootObj = applyParseJSONFields(rootObj, js.ParseJSONFields)
	}

	var fragOrderedKeys map[string][]string
	if len(js.HTMLFragments) > 0 {
		fragOrderedKeys = make(map[string][]string)
		rootObj = applyHTMLFragments(rootObj, js.HTMLFragments, input, opts, fragOrderedKeys)
	}

	return &stage1Result{
		rootObj:         rootObj,
		rawJSONBytes:    rawBytes,
		unwrappedArr:    unwrappedArray,
		usedFindIn:      usedFindIn,
		fragOrderedKeys: fragOrderedKeys,
	}, false, true
}

// ValidateParseJSONFields checks `source.json.parseJsonFields` and returns "" or the first validation error
// relative to the spec (`source.json.parseJsonFields[0].path is required`). Mirrored by validateJsonParseJsonFieldsV2
// in hub/scripts/adapter-schema-and-docs.mjs.
func ValidateParseJSONFields(fields []ParseJSONFieldSpec) string {
	const base = "source.json.parseJsonFields"
	if len(fields) > MaxParseJSONFields {
		return fmt.Sprintf("%s: at most %d fields", base, MaxParseJSONFields)
	}
	seen := make(map[string]bool, len(fields))
	for i, pf := range fields {
		ctx := fmt.Sprintf("%s[%d]", base, i)
		if strings.TrimSpace(pf.Path) == "" {
			return ctx + ".path is required"
		}
		if len(pf.Path) > MaxHTMLFragmentPathLen {
			return fmt.Sprintf("%s.path must be <= %d chars", ctx, MaxHTMLFragmentPathLen)
		}
		if PathHasFanOut(pf.Path) {
			return ctx + ".path must not fan out ([*])"
		}
		if !validHTMLFragmentName(pf.IntoField) {
			return fmt.Sprintf("%s.intoField: must be an identifier of at most %d chars", ctx, MaxHTMLFragmentNameLen)
		}
		if seen[pf.IntoField] {
			return ctx + ".intoField: duplicate target field"
		}
		seen[pf.IntoField] = true
	}
	return ""
}

func applyParseJSONFields(rootObj map[string]any, fields []ParseJSONFieldSpec) map[string]any {
	cloned := false
	capFields := minInt(len(fields), MaxParseJSONFields)
	for i := 0; i < capFields; i++ {
		pf := fields[i]
		if pf.Path == "" || pf.IntoField == "" {
			continue
		}
		rawStr, ok := GetByDotPath(rootObj, pf.Path).(string)
		if !ok || strings.TrimSpace(rawStr) == "" {
			continue
		}
		decoded := ParseEmbeddedJSON(rawStr, MaxParseJSONBytes, MaxParseJSONDepth)
		if decoded == nil {
			continue
		}
		if !cloned {
			cp := make(map[string]any, len(rootObj)+capFields)
			for k, v := range rootObj {
				cp[k] = v
			}
			rootObj = cp
			cloned = true
		}
		rootObj[pf.IntoField] = decoded
	}
	return rootObj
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
func zipParallelArrays(rootObj map[string]any, pa *ParallelArraysSpec, params map[string]string, sectionLimit int) []map[string]any {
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
	wantPrefix := ""
	if pa.PrefixFilter != nil {
		wantPrefix = strings.ToLower(strings.TrimSpace(params[pa.PrefixFilter.Param]))
	}
	capItems := pa.MaxItems
	if capItems <= 0 {
		capItems = 500
		if wantPrefix != "" {
			capItems = MaxCollectionItems
		}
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
		if wantPrefix != "" {
			if !strings.HasPrefix(strings.ToLower(ScalarToString(rowObj[pa.PrefixFilter.Field])), wantPrefix) {
				continue
			}
		} else if pa.PriorityFilterAfter != nil && len(out) >= pa.PriorityFilterAfter.Index {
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

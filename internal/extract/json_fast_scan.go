package extract

import (
	"bytes"
	"encoding/json"
	"strings"
)

const maxFastJSONDepth = 256

func skipWSJSONFast(b []byte, i int) int {
	for i < len(b) {
		switch b[i] {
		case ' ', '\t', '\r', '\n':
			i++
		default:
			return i
		}
	}
	return i
}

// scanJSONStringEndFast scans a JSON string starting at b[startQuote] == '"'.
// Returns the byte index immediately after the closing quote, whether escapes were seen, and ok.
func scanJSONStringEndFast(b []byte, startQuote int) (int, bool, bool) {
	n := len(b)
	if startQuote >= n || b[startQuote] != '"' {
		return 0, false, false
	}
	hasEscape := false
	pos := startQuote + 1
	for pos < n {
		rel := bytes.IndexByte(b[pos:], '"')
		if rel < 0 {
			return 0, false, false
		}
		q := pos + rel
		bs := 0
		for k := q - 1; k > startQuote && b[k] == '\\'; k-- {
			bs++
		}
		if bs > 0 {
			hasEscape = true
		}
		if bs%2 == 0 {
			// Check for unescaped control chars only if needed; check fast ASCII range
			// Note: caller can fall back to stdlib json on parse error if invalid.
			return q + 1, hasEscape, true
		}
		hasEscape = true
		pos = q + 1
	}
	return 0, false, false
}

func decodeJSONStringTokenFast(b []byte, startQuote, endAfterQuote int, hasEscape bool) (string, bool) {
	if !hasEscape {
		raw := b[startQuote+1 : endAfterQuote-1]
		for i := 0; i < len(raw); i++ {
			if raw[i] < 0x20 {
				return "", false
			}
		}
		return string(raw), true
	}
	var s string
	if err := json.Unmarshal(b[startQuote:endAfterQuote], &s); err != nil {
		return "", false
	}
	return s, true
}

func skipJSONNumberFast(b []byte, i int) (int, bool) {
	n := len(b)
	start := i
	if i < n && b[i] == '-' {
		i++
	}
	if i >= n {
		return 0, false
	}
	if b[i] == '0' {
		i++
	} else if b[i] >= '1' && b[i] <= '9' {
		i++
		for i < n && b[i] >= '0' && b[i] <= '9' {
			i++
		}
	} else {
		return 0, false
	}
	if i < n && b[i] == '.' {
		i++
		if i >= n || b[i] < '0' || b[i] > '9' {
			return 0, false
		}
		for i < n && b[i] >= '0' && b[i] <= '9' {
			i++
		}
	}
	if i < n && (b[i] == 'e' || b[i] == 'E') {
		i++
		if i < n && (b[i] == '+' || b[i] == '-') {
			i++
		}
		if i >= n || b[i] < '0' || b[i] > '9' {
			return 0, false
		}
		for i < n && b[i] >= '0' && b[i] <= '9' {
			i++
		}
	}
	if i == start {
		return 0, false
	}
	return i, true
}

func skipJSONValueFast(b []byte, i int, depth int) (int, bool) {
	if depth > maxFastJSONDepth {
		return 0, false
	}
	i = skipWSJSONFast(b, i)
	n := len(b)
	if i >= n {
		return 0, false
	}
	switch b[i] {
	case '"':
		end, hasEsc, ok := scanJSONStringEndFast(b, i)
		if !ok {
			return 0, false
		}
		if !hasEsc {
			for k := i + 1; k < end-1; k++ {
				if b[k] < 0x20 {
					return 0, false
				}
			}
		}
		return end, true
	case '{':
		i = skipWSJSONFast(b, i+1)
		if i < n && b[i] == '}' {
			return i + 1, true
		}
		for {
			if i >= n || b[i] != '"' {
				return 0, false
			}
			kEnd, hasEsc, ok := scanJSONStringEndFast(b, i)
			if !ok {
				return 0, false
			}
			if !hasEsc {
				for k := i + 1; k < kEnd-1; k++ {
					if b[k] < 0x20 {
						return 0, false
					}
				}
			}
			i = skipWSJSONFast(b, kEnd)
			if i >= n || b[i] != ':' {
				return 0, false
			}
			var okVal bool
			i, okVal = skipJSONValueFast(b, i+1, depth+1)
			if !okVal {
				return 0, false
			}
			i = skipWSJSONFast(b, i)
			if i >= n {
				return 0, false
			}
			if b[i] == ',' {
				i = skipWSJSONFast(b, i+1)
				continue
			}
			if b[i] == '}' {
				return i + 1, true
			}
			return 0, false
		}
	case '[':
		i = skipWSJSONFast(b, i+1)
		if i < n && b[i] == ']' {
			return i + 1, true
		}
		for {
			var okVal bool
			i, okVal = skipJSONValueFast(b, i, depth+1)
			if !okVal {
				return 0, false
			}
			i = skipWSJSONFast(b, i)
			if i >= n {
				return 0, false
			}
			if b[i] == ',' {
				i = skipWSJSONFast(b, i+1)
				continue
			}
			if b[i] == ']' {
				return i + 1, true
			}
			return 0, false
		}
	case 't':
		if i+4 <= n && string(b[i:i+4]) == "true" {
			return i + 4, true
		}
		return 0, false
	case 'f':
		if i+5 <= n && string(b[i:i+5]) == "false" {
			return i + 5, true
		}
		return 0, false
	case 'n':
		if i+4 <= n && string(b[i:i+4]) == "null" {
			return i + 4, true
		}
		return 0, false
	default:
		return skipJSONNumberFast(b, i)
	}
}

type selectiveJSONCache struct {
	orderedKeys map[string][]string
	dynRaw      map[string]map[string][]byte
	dynDecoded  map[string]map[string]any
}

func (c *selectiveJSONCache) lookupDynEntry(basePath, keyVal string) (any, bool) {
	if c == nil {
		return nil, false
	}
	if dm := c.dynDecoded[basePath]; dm != nil {
		if v, exists := dm[keyVal]; exists {
			return v, true
		}
	}
	rm := c.dynRaw[basePath]
	if rm == nil {
		return nil, false
	}
	rawVal, exists := rm[keyVal]
	if !exists {
		return nil, true
	}
	v, ok := decodeJSONWithNumbers(rawVal)
	if !ok {
		return nil, false
	}
	if c.dynDecoded == nil {
		c.dynDecoded = make(map[string]map[string]any)
	}
	if c.dynDecoded[basePath] == nil {
		c.dynDecoded[basePath] = make(map[string]any)
	}
	c.dynDecoded[basePath][keyVal] = v
	return v, true
}

func decodeJSONSelectiveForSpec(raw []byte, ext DeclarativeExtractSpec) (map[string]any, *selectiveJSONCache, bool) {
	if len(raw) <= 16*1024 ||
		ext.WrapRootArrayAs != "" ||
		ext.UnwrapFirstArrayElement ||
		ext.FindInArray != nil ||
		ext.FallbackExtract != nil {
		return nil, nil, false
	}

	// Collect all needed top-level keys (relative to rootObj) and dynamic-key bases.
	// Note: if any path contains '.', its first segment is the rootObj key we need.
	// If any path is empty (""), bail out to full decode.
	wantFull := make(map[string]bool)
	dynBases := make(map[string]bool)
	var allPaths []string
	addPath := func(p string) bool {
		p = strings.TrimSpace(p)
		if p == "" {
			return false
		}
		allPaths = append(allPaths, p)
		return true
	}

	if ext.RejectIfFieldTruthy != "" && !addPath(ext.RejectIfFieldTruthy) {
		return nil, nil, false
	}
	if ext.RequireFieldEquals != nil && !addPath(ext.RequireFieldEquals.Path) {
		return nil, nil, false
	}
	if ext.RequireArrayItemField != nil && !addPath(ext.RequireArrayItemField.ArrayPath) {
		return nil, nil, false
	}
	for _, rf := range ext.RequireFields {
		if !addPath(rf) {
			return nil, nil, false
		}
	}
	for _, rf := range ext.RequireAnyFields {
		if !addPath(rf) {
			return nil, nil, false
		}
	}
	if ext.ObjectLinksPath != "" && !addPath(ext.ObjectLinksPath) {
		return nil, nil, false
	}
	for _, v := range ext.Vars {
		if v.Format == "pubchem_toc" {
			return nil, nil, false
		}
		if v.NestedSubValues != nil && !addPath(v.NestedSubValues.ArrayPath) {
			return nil, nil, false
		}
		if v.FindInArrayLang != nil && !addPath(v.FindInArrayLang.ArrayPath) {
			return nil, nil, false
		}
		if v.DynamicKeyPath != nil {
			base := strings.TrimSpace(v.DynamicKeyPath.Base)
			// Only optimize single-segment dynamic bases (e.g. "versions") without nested dots,
			// which covers packagist (under rootPath: package) and npm.
			if base == "" || strings.IndexByte(base, '.') >= 0 {
				if base == "" || !addPath(base) {
					return nil, nil, false
				}
			} else {
				dynBases[base] = true
			}
		}
		for _, p := range v.Paths {
			if v.FirstNonMatchingKey != "" && strings.IndexByte(p, '.') < 0 {
				dynBases[p] = true
			} else if !addPath(p) {
				return nil, nil, false
			}
		}
	}
	for _, sec := range ext.Sections {
		if sec.TreeComments != nil && !addPath(sec.TreeComments.ChildrenPath) {
			return nil, nil, false
		}
		if sec.ParallelArrays != nil {
			if sec.ParallelArrays.BasePath != "" {
				if !addPath(sec.ParallelArrays.BasePath) {
					return nil, nil, false
				}
			} else {
				for _, srcKey := range sec.ParallelArrays.Fields {
					if !addPath(srcKey) {
						return nil, nil, false
					}
				}
			}
		}
		if sec.ArrayPath != "" && !addPath(sec.ArrayPath) {
			return nil, nil, false
		}
		if sec.ListArrayPath != "" && !addPath(sec.ListArrayPath) {
			return nil, nil, false
		}
		if sec.SubsectionsArrayPath != "" && !addPath(sec.SubsectionsArrayPath) {
			return nil, nil, false
		}
	}

	for _, p := range allPaths {
		top := p
		if dot := strings.IndexByte(p, '.'); dot >= 0 {
			top = p[:dot]
		}
		wantFull[top] = true
		// If a key is requested directly as a whole value (not just DynamicKeyPath / FirstNonMatchingKey),
		// decode it normally instead of keeping it lazy.
		delete(dynBases, top)
	}
	if len(dynBases) == 0 && len(wantFull) == 0 {
		return nil, nil, false
	}

	// Only descend single-segment RootPath (or empty RootPath) cleanly; multi-segment RootPath falls back.
	rootPathSeg := strings.TrimSpace(ext.RootPath)
	if strings.IndexByte(rootPathSeg, '.') >= 0 {
		return nil, nil, false
	}

	n := len(raw)
	i := skipWSJSONFast(raw, 0)
	if i >= n || raw[i] != '{' {
		return nil, nil, false
	}

	scanObjectTarget := func(objStart int) (map[string]any, *selectiveJSONCache, int, bool) {
		pos := skipWSJSONFast(raw, objStart+1)
		res := make(map[string]any, len(wantFull)+len(dynBases))
		cache := &selectiveJSONCache{
			orderedKeys: make(map[string][]string, len(dynBases)),
			dynRaw:      make(map[string]map[string][]byte, len(dynBases)),
		}
		if pos < n && raw[pos] == '}' {
			return res, cache, pos + 1, true
		}
		for {
			if pos >= n || raw[pos] != '"' {
				return nil, nil, 0, false
			}
			kEnd, hasEsc, okK := scanJSONStringEndFast(raw, pos)
			if !okK {
				return nil, nil, 0, false
			}
			keyStr, okDecK := decodeJSONStringTokenFast(raw, pos, kEnd, hasEsc)
			if !okDecK {
				return nil, nil, 0, false
			}
			pos = skipWSJSONFast(raw, kEnd)
			if pos >= n || raw[pos] != ':' {
				return nil, nil, 0, false
			}
			valStart := skipWSJSONFast(raw, pos+1)
			if valStart >= n {
				return nil, nil, 0, false
			}
			if dynBases[keyStr] && raw[valStart] == '{' {
				// Scan dynamic object keys + raw value spans in order without decoding subtrees!
				subPos := skipWSJSONFast(raw, valStart+1)
				subMap := make(map[string][]byte)
				var keys []string
				if subPos < n && raw[subPos] == '}' {
					pos = subPos + 1
				} else {
					for {
						if subPos >= n || raw[subPos] != '"' {
							return nil, nil, 0, false
						}
						skEnd, skEsc, okSK := scanJSONStringEndFast(raw, subPos)
						if !okSK {
							return nil, nil, 0, false
						}
						sk, okDecSK := decodeJSONStringTokenFast(raw, subPos, skEnd, skEsc)
						if !okDecSK {
							return nil, nil, 0, false
						}
						subPos = skipWSJSONFast(raw, skEnd)
						if subPos >= n || raw[subPos] != ':' {
							return nil, nil, 0, false
						}
						svStart := skipWSJSONFast(raw, subPos+1)
						svEnd, okSV := skipJSONValueFast(raw, svStart, 1)
						if !okSV {
							return nil, nil, 0, false
						}
						if len(keys) < 500 {
							keys = append(keys, sk)
						}
						subMap[sk] = raw[svStart:svEnd]
						subPos = skipWSJSONFast(raw, svEnd)
						if subPos >= n {
							return nil, nil, 0, false
						}
						if raw[subPos] == ',' {
							subPos = skipWSJSONFast(raw, subPos+1)
							continue
						}
						if raw[subPos] == '}' {
							pos = subPos + 1
							break
						}
						return nil, nil, 0, false
					}
				}
				cache.orderedKeys[keyStr] = keys
				cache.dynRaw[keyStr] = subMap
				res[keyStr] = map[string]any{}
			} else if wantFull[keyStr] || dynBases[keyStr] {
				valEnd, okV := skipJSONValueFast(raw, valStart, 1)
				if !okV {
					return nil, nil, 0, false
				}
				val, okDecV := decodeJSONWithNumbers(raw[valStart:valEnd])
				if !okDecV {
					return nil, nil, 0, false
				}
				res[keyStr] = val
				pos = valEnd
			} else {
				valEnd, okV := skipJSONValueFast(raw, valStart, 1)
				if !okV {
					return nil, nil, 0, false
				}
				pos = valEnd
			}

			pos = skipWSJSONFast(raw, pos)
			if pos >= n {
				return nil, nil, 0, false
			}
			if raw[pos] == ',' {
				pos = skipWSJSONFast(raw, pos+1)
				continue
			}
			if raw[pos] == '}' {
				pos++
				break
			}
			return nil, nil, 0, false
		}
		return res, cache, pos, true
	}

	if rootPathSeg == "" {
		res, cache, endPos, okSub := scanObjectTarget(i)
		if !okSub || skipWSJSONFast(raw, endPos) != n {
			return nil, nil, false
		}
		return res, cache, true
	}

	// Descend one level to rootPathSeg while skipping sibling top-level keys.
	pos := skipWSJSONFast(raw, i+1)
	if pos < n && raw[pos] == '}' {
		return nil, nil, false
	}
	var targetObj map[string]any
	var targetCache *selectiveJSONCache
	foundTarget := false
	for {
		if pos >= n || raw[pos] != '"' {
			return nil, nil, false
		}
		kEnd, hasEsc, okK := scanJSONStringEndFast(raw, pos)
		if !okK {
			return nil, nil, false
		}
		keyStr, okDecK := decodeJSONStringTokenFast(raw, pos, kEnd, hasEsc)
		if !okDecK {
			return nil, nil, false
		}
		pos = skipWSJSONFast(raw, kEnd)
		if pos >= n || raw[pos] != ':' {
			return nil, nil, false
		}
		valStart := skipWSJSONFast(raw, pos+1)
		if valStart >= n {
			return nil, nil, false
		}
		if keyStr == rootPathSeg && !foundTarget {
			if raw[valStart] != '{' {
				return nil, nil, false
			}
			var okSub bool
			var objEnd int
			targetObj, targetCache, objEnd, okSub = scanObjectTarget(valStart)
			if !okSub {
				return nil, nil, false
			}
			pos = objEnd
			foundTarget = true
		} else {
			valEnd, okV := skipJSONValueFast(raw, valStart, 1)
			if !okV {
				return nil, nil, false
			}
			pos = valEnd
		}
		pos = skipWSJSONFast(raw, pos)
		if pos >= n {
			return nil, nil, false
		}
		if raw[pos] == ',' {
			pos = skipWSJSONFast(raw, pos+1)
			continue
		}
		if raw[pos] == '}' {
			pos++
			break
		}
		return nil, nil, false
	}
	if !foundTarget || skipWSJSONFast(raw, pos) != n {
		return nil, nil, false
	}
	return targetObj, targetCache, true
}

func scanJSONRawArrayCapFast(raw []byte, arrStart, maxItems int) ([]json.RawMessage, int, bool) {
	n := len(raw)
	if arrStart >= n || raw[arrStart] != '[' {
		return nil, 0, false
	}
	pos := skipWSJSONFast(raw, arrStart+1)
	if pos < n && raw[pos] == ']' {
		return nil, pos + 1, true
	}
	var items []json.RawMessage
	for {
		valStart := skipWSJSONFast(raw, pos)
		valEnd, ok := skipJSONValueFast(raw, valStart, 1)
		if !ok {
			return nil, 0, false
		}
		if len(items) < maxItems {
			items = append(items, json.RawMessage(raw[valStart:valEnd]))
		}
		pos = skipWSJSONFast(raw, valEnd)
		if pos >= n {
			return nil, 0, false
		}
		if raw[pos] == ',' {
			pos = skipWSJSONFast(raw, pos+1)
			continue
		}
		if raw[pos] == ']' {
			return items, pos + 1, true
		}
		return nil, 0, false
	}
}

func parseLocEnvelopeFast(raw []byte, maxRecords int) (*wave2cIpLocEnvelopeSlim, bool) {
	n := len(raw)
	i := skipWSJSONFast(raw, 0)
	if i >= n || raw[i] != '{' {
		return nil, false
	}
	env := &wave2cIpLocEnvelopeSlim{}
	pos := skipWSJSONFast(raw, i+1)
	if pos < n && raw[pos] == '}' {
		if skipWSJSONFast(raw, pos+1) != n {
			return nil, false
		}
		return env, true
	}
	for {
		if pos >= n || raw[pos] != '"' {
			return nil, false
		}
		kEnd, hasEsc, okK := scanJSONStringEndFast(raw, pos)
		if !okK {
			return nil, false
		}
		keyStr, okDecK := decodeJSONStringTokenFast(raw, pos, kEnd, hasEsc)
		if !okDecK {
			return nil, false
		}
		pos = skipWSJSONFast(raw, kEnd)
		if pos >= n || raw[pos] != ':' {
			return nil, false
		}
		valStart := skipWSJSONFast(raw, pos+1)
		if valStart >= n {
			return nil, false
		}
		switch keyStr {
		case "results", "issues", "items", "newspapers":
			if raw[valStart] == '[' {
				arr, arrEnd, okArr := scanJSONRawArrayCapFast(raw, valStart, maxRecords)
				if !okArr {
					return nil, false
				}
				switch keyStr {
				case "results":
					env.Results = arr
				case "issues":
					env.Issues = arr
				case "items":
					env.Items = arr
				case "newspapers":
					env.Newspapers = arr
				}
				pos = arrEnd
			} else {
				valEnd, okV := skipJSONValueFast(raw, valStart, 1)
				if !okV {
					return nil, false
				}
				pos = valEnd
			}
		case "content":
			if raw[valStart] == '{' {
				subPos := skipWSJSONFast(raw, valStart+1)
				if subPos < n && raw[subPos] == '}' {
					pos = subPos + 1
				} else {
					for {
						if subPos >= n || raw[subPos] != '"' {
							return nil, false
						}
						skEnd, skEsc, okSK := scanJSONStringEndFast(raw, subPos)
						if !okSK {
							return nil, false
						}
						sk, okDecSK := decodeJSONStringTokenFast(raw, subPos, skEnd, skEsc)
						if !okDecSK {
							return nil, false
						}
						subPos = skipWSJSONFast(raw, skEnd)
						if subPos >= n || raw[subPos] != ':' {
							return nil, false
						}
						svStart := skipWSJSONFast(raw, subPos+1)
						if sk == "results" && svStart < n && raw[svStart] == '[' {
							arr, arrEnd, okArr := scanJSONRawArrayCapFast(raw, svStart, maxRecords)
							if !okArr {
								return nil, false
							}
							env.Content = &struct {
								Results []json.RawMessage `json:"results"`
							}{Results: arr}
							subPos = arrEnd
						} else {
							svEnd, okSV := skipJSONValueFast(raw, svStart, 1)
							if !okSV {
								return nil, false
							}
							subPos = svEnd
						}
						subPos = skipWSJSONFast(raw, subPos)
						if subPos >= n {
							return nil, false
						}
						if raw[subPos] == ',' {
							subPos = skipWSJSONFast(raw, subPos+1)
							continue
						}
						if raw[subPos] == '}' {
							pos = subPos + 1
							break
						}
						return nil, false
					}
				}
			} else {
				valEnd, okV := skipJSONValueFast(raw, valStart, 1)
				if !okV {
					return nil, false
				}
				pos = valEnd
			}
		case "success", "error", "errors", "error_message", "errorMessage", "errorCode",
			"message", "detail", "status", "code", "title", "total", "totalItems",
			"item", "pagination", "lccn", "name", "place_of_publication", "publisher",
			"start_year", "end_year":
			valEnd, okV := skipJSONValueFast(raw, valStart, 1)
			if !okV {
				return nil, false
			}
			slice := raw[valStart:valEnd]
			switch keyStr {
			case "item":
				env.Item = json.RawMessage(slice)
			case "pagination":
				var pg struct {
					Total any `json:"total"`
				}
				if err := json.Unmarshal(slice, &pg); err == nil {
					env.Pagination = &pg
				}
			case "success":
				var b bool
				if err := json.Unmarshal(slice, &b); err == nil {
					env.Success = &b
				}
			default:
				var v any
				if err := json.Unmarshal(slice, &v); err == nil {
					switch keyStr {
					case "error":
						env.Error = v
					case "errors":
						env.Errors = v
					case "error_message":
						env.ErrorMessage = v
					case "errorMessage":
						env.ErrorMessageCamel = v
					case "errorCode":
						env.ErrorCode = v
					case "message":
						env.Message = v
					case "detail":
						env.Detail = v
					case "status":
						env.Status = v
					case "code":
						env.Code = v
					case "title":
						env.Title = v
					case "total":
						env.Total = v
					case "totalItems":
						env.TotalItems = v
					case "lccn":
						env.LCCN = v
					case "name":
						env.Name = v
					case "place_of_publication":
						env.PlaceOfPublication = v
					case "publisher":
						env.Publisher = v
					case "start_year":
						env.StartYear = v
					case "end_year":
						env.EndYear = v
					}
				}
			}
			pos = valEnd
		default:
			valEnd, okV := skipJSONValueFast(raw, valStart, 1)
			if !okV {
				return nil, false
			}
			pos = valEnd
		}

		pos = skipWSJSONFast(raw, pos)
		if pos >= n {
			return nil, false
		}
		if raw[pos] == ',' {
			pos = skipWSJSONFast(raw, pos+1)
			continue
		}
		if raw[pos] == '}' {
			pos++
			break
		}
		return nil, false
	}
	if skipWSJSONFast(raw, pos) != n {
		return nil, false
	}
	return env, true
}

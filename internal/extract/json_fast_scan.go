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

// decodeJSONSelectiveForSpec decodes only the top-level keys of a large payload that ext reads. ok is false when the
// payload is small, the spec may need the whole document, or the JSON is malformed; the caller then decodes it in full.
func decodeJSONSelectiveForSpec(raw []byte, ext DeclarativeExtractSpec) (map[string]any, *selectiveJSONCache, bool) {
	if len(raw) <= 16*1024 {
		return nil, nil, false
	}
	// A nested root path would need a deeper scan than the one below.
	rootKey := strings.TrimSpace(ext.RootPath)
	if strings.IndexByte(rootKey, '.') >= 0 {
		return nil, nil, false
	}
	keys, ok := selectiveKeysForSpec(ext)
	if !ok {
		return nil, nil, false
	}
	start := skipWSJSONFast(raw, 0)
	if start >= len(raw) || raw[start] != '{' {
		return nil, nil, false
	}

	var root map[string]any
	var cache *selectiveJSONCache
	var end int
	if rootKey == "" {
		root, cache, end, ok = keys.decodeObject(raw, start)
	} else {
		end, ok = scanJSONObjectMembers(raw, start, func(key string, valStart int) (int, bool) {
			if key != rootKey || root != nil {
				return skipJSONValueFast(raw, valStart, 1)
			}
			if raw[valStart] != '{' {
				return 0, false
			}
			var valEnd int
			var decoded bool
			root, cache, valEnd, decoded = keys.decodeObject(raw, valStart)
			return valEnd, decoded
		})
	}
	if !ok || root == nil || skipWSJSONFast(raw, end) != len(raw) {
		return nil, nil, false
	}
	return root, cache, true
}

// selectiveKeys are the top-level keys a spec reads. whole keys are decoded with everything below them. lazy keys hold
// large maps of which the spec wants one entry (such as "versions" on npm): their entries stay raw until looked up.
type selectiveKeys struct {
	whole map[string]bool
	lazy  map[string]bool
}

// selectiveKeysForSpec returns the keys ext reads, or ok=false when it may read any key.
func selectiveKeysForSpec(ext DeclarativeExtractSpec) (keys selectiveKeys, ok bool) {
	if ext.WrapRootArrayAs != "" || ext.UnwrapFirstArrayElement || ext.FindInArray != nil || ext.FallbackExtract != nil {
		return selectiveKeys{}, false
	}
	keys = selectiveKeys{whole: make(map[string]bool), lazy: make(map[string]bool)}
	var paths []string
	if ext.RejectIfFieldTruthy != "" {
		paths = append(paths, ext.RejectIfFieldTruthy)
	}
	if ext.RequireFieldEquals != nil {
		paths = append(paths, ext.RequireFieldEquals.Path)
	}
	if ext.RequireArrayItemField != nil {
		paths = append(paths, ext.RequireArrayItemField.ArrayPath)
	}
	paths = append(paths, ext.RequireFields...)
	paths = append(paths, ext.RequireAnyFields...)
	if ext.ObjectLinksPath != "" {
		paths = append(paths, ext.ObjectLinksPath)
	}
	for _, v := range ext.Vars {
		if v.Format == "pubchem_toc" {
			return selectiveKeys{}, false
		}
		paths = append(paths, keys.addVar(v)...)
	}
	for _, sec := range ext.Sections {
		paths = append(paths, sectionJSONPaths(sec)...)
	}

	for _, p := range paths {
		p = strings.TrimSpace(p)
		if p == "" {
			return selectiveKeys{}, false // the empty path is the whole document
		}
		top, _, _ := strings.Cut(p, ".")
		keys.whole[top] = true
		delete(keys.lazy, top)
	}
	return keys, len(keys.whole)+len(keys.lazy) > 0
}

// addVar records the maps v looks one entry up in as lazy, and returns the paths it reads in full.
func (k selectiveKeys) addVar(v DeclarativeVarSpec) (paths []string) {
	if v.NestedSubValues != nil {
		paths = append(paths, v.NestedSubValues.ArrayPath)
	}
	if v.FindInArrayLang != nil {
		paths = append(paths, v.FindInArrayLang.ArrayPath)
	}
	if v.DynamicKeyPath != nil {
		// Only a top-level map can stay raw; a nested one is decoded with its parent.
		base := strings.TrimSpace(v.DynamicKeyPath.Base)
		if base == "" || strings.IndexByte(base, '.') >= 0 {
			paths = append(paths, base)
		} else {
			k.lazy[base] = true
		}
	}
	for _, p := range v.Paths {
		if v.FirstNonMatchingKey != "" && strings.IndexByte(p, '.') < 0 {
			k.lazy[p] = true
		} else {
			paths = append(paths, p)
		}
	}
	return paths
}

func sectionJSONPaths(sec DeclarativeSectionSpec) (paths []string) {
	if sec.TreeComments != nil {
		paths = append(paths, sec.TreeComments.ChildrenPath)
	}
	if arrays := sec.ParallelArrays; arrays != nil {
		if arrays.BasePath != "" {
			paths = append(paths, arrays.BasePath)
		} else {
			for _, p := range arrays.Fields {
				paths = append(paths, p)
			}
		}
	}
	for _, p := range []string{sec.ArrayPath, sec.ListArrayPath, sec.SubsectionsArrayPath} {
		if p != "" {
			paths = append(paths, p)
		}
	}
	return paths
}

// decodeObject decodes the wanted keys of the object at raw[start] and returns the position after it.
func (k selectiveKeys) decodeObject(raw []byte, start int) (map[string]any, *selectiveJSONCache, int, bool) {
	obj := make(map[string]any, len(k.whole)+len(k.lazy))
	cache := &selectiveJSONCache{
		orderedKeys: make(map[string][]string, len(k.lazy)),
		dynRaw:      make(map[string]map[string][]byte, len(k.lazy)),
	}
	end, ok := scanJSONObjectMembers(raw, start, func(key string, valStart int) (int, bool) {
		if k.lazy[key] && raw[valStart] == '{' {
			names, values, valEnd, ok := rawJSONObjectMembers(raw, valStart)
			if !ok {
				return 0, false
			}
			cache.orderedKeys[key] = names
			cache.dynRaw[key] = values
			obj[key] = map[string]any{}
			return valEnd, true
		}
		valEnd, ok := skipJSONValueFast(raw, valStart, 1)
		if !ok || !(k.whole[key] || k.lazy[key]) {
			return valEnd, ok
		}
		val, ok := decodeJSONWithNumbers(raw[valStart:valEnd])
		obj[key] = val
		return valEnd, ok
	})
	if !ok {
		return nil, nil, 0, false
	}
	return obj, cache, end, true
}

// rawJSONObjectMembers returns the keys of the object at raw[start] in order, the raw bytes of each value, and the
// position after the object.
func rawJSONObjectMembers(raw []byte, start int) (names []string, values map[string][]byte, end int, ok bool) {
	values = make(map[string][]byte)
	end, ok = scanJSONObjectMembers(raw, start, func(key string, valStart int) (int, bool) {
		valEnd, ok := skipJSONValueFast(raw, valStart, 1)
		if ok {
			names = append(names, key)
			values[key] = raw[valStart:valEnd]
		}
		return valEnd, ok
	})
	return names, values, end, ok
}

// scanJSONObjectMembers walks the object at raw[start] and returns the position after its closing brace. For each
// member it calls member with the key and the position of the value; member returns the position after the value.
func scanJSONObjectMembers(raw []byte, start int, member func(key string, valStart int) (int, bool)) (int, bool) {
	n := len(raw)
	pos := skipWSJSONFast(raw, start+1)
	if pos < n && raw[pos] == '}' {
		return pos + 1, true
	}
	for {
		if pos >= n || raw[pos] != '"' {
			return 0, false
		}
		keyEnd, hasEscape, ok := scanJSONStringEndFast(raw, pos)
		if !ok {
			return 0, false
		}
		key, ok := decodeJSONStringTokenFast(raw, pos, keyEnd, hasEscape)
		if !ok {
			return 0, false
		}
		pos = skipWSJSONFast(raw, keyEnd)
		if pos >= n || raw[pos] != ':' {
			return 0, false
		}
		valStart := skipWSJSONFast(raw, pos+1)
		if valStart >= n {
			return 0, false
		}
		valEnd, ok := member(key, valStart)
		if !ok {
			return 0, false
		}
		pos = skipWSJSONFast(raw, valEnd)
		if pos >= n {
			return 0, false
		}
		switch raw[pos] {
		case ',':
			pos = skipWSJSONFast(raw, pos+1)
		case '}':
			return pos + 1, true
		default:
			return 0, false
		}
	}
}

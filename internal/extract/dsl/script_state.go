package dsl

import (
	"encoding/json"
	"fmt"
	stdhtml "html"
	"math"
	"strconv"
	"strings"
)

// Bounds of `source.html.jsonLd` and `source.html.jsObjects`.
const (
	// MaxJSONLdSpecs caps the named jsonLd entries of one HTML source.
	MaxJSONLdSpecs = 4
	// MaxJSONLdTypes caps the `types` of one jsonLd entry.
	MaxJSONLdTypes = 8
	// DefaultJSONLdNodes / MaxJSONLdNodes bound the JSON-LD nodes visited per entry.
	DefaultJSONLdNodes = 60
	MaxJSONLdNodes     = 100
	// MaxJSONLdTokenChars caps `types` entries and `scriptContains`.
	MaxJSONLdTokenChars = 64

	// MaxJSObjectSpecs caps the named jsObjects entries of one HTML source; MaxJSObjectLocators the locators of one.
	MaxJSObjectSpecs    = 4
	MaxJSObjectLocators = 4
	// MaxJSObjectAnchorChars caps a locator anchor (a literal, never a regex).
	MaxJSObjectAnchorChars = 128
	// MaxJSObjectOccurrences caps how many occurrences of an anchor one locator may inspect when maxOccurrences > 1.
	MaxJSObjectOccurrences = 32
	// DefaultJSObjectBytes / MaxJSObjectBytes bound the bytes one locator scans for the closing brace.
	DefaultJSObjectBytes = 250_000
	MaxJSObjectBytes     = 1_500_000
	// DefaultJSObjectDepth / MaxJSObjectDepth bound the decoded nesting.
	DefaultJSObjectDepth = 32
	MaxJSObjectDepth     = 64
	// MaxJSObjectRequirePaths caps the `requirePaths` of one jsObjects entry.
	MaxJSObjectRequirePaths = 4

	// MaxNuxtDataSpecs / DefaultNuxtDataObjects / MaxNuxtDataObjects / MaxNuxtDataDerefDepth / MaxNuxtDataFlatArrayItems bound `source.html.nuxtData`.
	MaxNuxtDataSpecs          = 4
	DefaultNuxtDataObjects    = 60
	MaxNuxtDataObjects        = 200
	MaxNuxtDataDerefDepth     = 4
	MaxNuxtDataFlatArrayItems = 16384
	// MaxNuxtDataMapKeys caps the keys hydrated from one object, as the 32-element cut does for a list.
	MaxNuxtDataMapKeys = 256
	// MaxNuxtDataHydratedNodes is the budget of values one payload may hydrate into, over all of its objects. Entries
	// refer to each other by index, so without it a payload of a few hundred bytes can expand to gigabytes.
	MaxNuxtDataHydratedNodes = 200_000
)

// readJSONLdNamed evaluates one entry: every visited node whose `@type` contains a wanted type, in visit order.
// It returns an empty (non-nil) slice when nothing matches, so `lenOf` / `count` read 0.
func readJSONLdNamed(body string, spec HTMLJSONLdSpec) []any {
	capNodes := spec.MaxNodes
	if capNodes <= 0 {
		capNodes = DefaultJSONLdNodes
	}
	if capNodes > MaxJSONLdNodes {
		capNodes = MaxJSONLdNodes
	}
	nodes := extractJSONLDObjectsOpts(body, capNodes, spec.ExpandItemLists, strings.ToLower(spec.ScriptContains))
	out := make([]any, 0, 2)
	if len(nodes) == 0 {
		return out
	}
	want := make([]string, 0, len(spec.Types))
	for _, t := range spec.Types {
		if t = strings.ToLower(strings.TrimSpace(t)); t != "" {
			want = append(want, t)
		}
	}
	for _, n := range nodes {
		tVal := strings.ToLower(jsonLDTypeString(n))
		for _, w := range want {
			if w == "*" || strings.Contains(tVal, w) {
				out = append(out, n)
				break
			}
		}
	}
	return out
}

// readJSValueIn is readJSValueWith for a caller that already joined the page's `nextFlight` stream.
func readJSValueIn(body string, spec HTMLJSObjectSpec, jsLiteral func(string) (string, bool)) any {
	if body == "" {
		return nil
	}
	depth := spec.MaxDepth
	if depth <= 0 {
		depth = DefaultJSObjectDepth
	}
	if depth > MaxJSObjectDepth {
		depth = MaxJSObjectDepth
	}
	src := body
	if len(src) > MaxHTMLBytes {
		src = src[:MaxHTMLBytes]
	}
	for i, loc := range spec.Locate {
		if i >= MaxJSObjectLocators {
			break
		}
		var val any
		if loc.ScriptTag {
			val = locateScriptTagObject(src, loc, depth, spec.RequirePaths)
		} else if loc.Attribute {
			val = locateAttributeObject(src, loc, depth, spec.RequirePaths)
		} else {
			val = locateJSValue(src, loc, depth, spec.AllowArray, spec.RequirePaths, jsLiteral)
		}
		if val != nil {
			if spec.NextFlight {
				return (&nextFlightRefs{stream: src}).resolve(val)
			}
			return val
		}
	}
	return nil
}

// jsObjectHasAnyPath reports whether obj satisfies a jsObjects entry's `requirePaths`.
func jsObjectHasAnyPath(obj map[string]any, paths []string) bool {
	if len(paths) == 0 {
		return true
	}
	for _, p := range paths {
		switch v := GetByDotPath(obj, p).(type) {
		case nil:
		case map[string]any:
			if len(v) > 0 {
				return true
			}
		case []any:
			if len(v) > 0 {
				return true
			}
		default:
			if strings.TrimSpace(ScalarToString(v)) != "" {
				return true
			}
		}
	}
	return false
}

// locateScriptTagObject reads the JSON object in the first `<script>` whose opening tag holds loc.Anchor (`scriptTag`).
// Every tag and body is passed over once, so the search is linear in the page.
func locateScriptTagObject(src string, loc JSObjectLocator, maxDepth int, requirePaths []string) any {
	if loc.Anchor == "" || len(loc.Anchor) > MaxJSObjectAnchorChars {
		return nil
	}
	anchor := asciiLowerString(loc.Anchor)
	maxBytes, maxOcc := jsObjectLimits(loc)
	for pos, seen := 0, 0; seen < maxOcc && pos < len(src); {
		open, ok := findOpenTagLinear(src, "script", nil, pos)
		if !ok {
			return nil
		}
		closeStart, closeEnd, okClose := findCloseTagLinear(src, "script", open.openEnd)
		if !okClose {
			return nil
		}
		pos = closeEnd
		if indexFoldASCII(open.attrStr, anchor) < 0 {
			continue
		}
		typ, _ := getAttrValueLinear(open.attrStr, "type")
		switch asciiLowerString(strings.TrimSpace(typ)) {
		case "", "application/json", "text/json":
		default:
			continue
		}
		seen++
		parsed, okJSON := decodeBoundedJSON([]byte(src[open.openEnd:closeStart]), maxBytes, maxDepth, 0)
		if obj, _ := parsed.(map[string]any); okJSON && len(obj) > 0 && jsObjectHasAnyPath(obj, requirePaths) {
			return obj
		}
	}
	return nil
}

// locateAttributeObject reads the JSON object in the first quoted value of the attribute named loc.Anchor (`attribute`).
// The search moves on past every value it read, and at most maxOccurrences values without an end are scanned.
func locateAttributeObject(src string, loc JSObjectLocator, maxDepth int, requirePaths []string) any {
	if loc.Anchor == "" || len(loc.Anchor) > MaxJSObjectAnchorChars {
		return nil
	}
	anchor := asciiLowerString(loc.Anchor)
	maxBytes, maxOcc := jsObjectLimits(loc)
	if indexFoldASCII(src, anchor) < 0 {
		return nil
	}
	// Folded once: indexFoldASCII looks for both cases up to the end on every call, which is quadratic over many hits.
	folded := asciiLowerString(src)
	for pos, seen := 0, 0; seen < maxOcc && pos < len(src); {
		rel := strings.Index(folded[pos:], anchor)
		if rel < 0 {
			return nil
		}
		start := pos + rel
		pos = start + len(anchor)
		if start == 0 || (!isHTMLWsByte(src[start-1]) && src[start-1] != '"' && src[start-1] != '\'') {
			continue
		}
		at := skipJSObjectSpace(src, pos)
		if at >= len(src) || src[at] != '=' {
			continue
		}
		at = skipJSObjectSpace(src, at+1)
		if at >= len(src) || (src[at] != '"' && src[at] != '\'') {
			continue
		}
		seen++
		pos = at + 1
		end := strings.IndexByte(src[pos:min(pos+maxBytes, len(src))], src[at])
		if end < 0 {
			continue
		}
		parsed, ok := decodeBoundedJSON([]byte(stdhtml.UnescapeString(src[pos:pos+end])), maxBytes, maxDepth, 0)
		pos += end + 1
		if obj, _ := parsed.(map[string]any); ok && len(obj) > 0 && jsObjectHasAnyPath(obj, requirePaths) {
			return obj
		}
	}
	return nil
}

// jsObjectLimits returns a locator's byte and occurrence limits with the defaults and caps applied.
func jsObjectLimits(loc JSObjectLocator) (maxBytes, maxOcc int) {
	if maxBytes = loc.MaxBytes; maxBytes <= 0 {
		maxBytes = DefaultJSObjectBytes
	}
	if maxOcc = loc.MaxOccurrences; maxOcc <= 0 {
		maxOcc = 1
	}
	return min(maxBytes, MaxJSObjectBytes), min(maxOcc, MaxJSObjectOccurrences)
}

// locateJSValue finds the anchor's first occurrence (or up to loc.MaxOccurrences occurrences when > 1) and decodes the
// brace-balanced object (or bracket-balanced array when allowArray is true) after it. The delimiter count is one forward
// pass that tracks double-quoted strings and backslash escapes, so closing delimiters or `</script>` inside a string never
// close early; it stops at maxBytes. Depth is enforced by decodeBoundedJSON.
func locateJSValue(src string, loc JSObjectLocator, maxDepth int, allowArray bool, requirePaths []string, jsLiteral func(string) (string, bool)) any {
	if loc.Anchor == "" || len(loc.Anchor) > MaxJSObjectAnchorChars {
		return nil
	}
	maxBytes, maxOcc := jsObjectLimits(loc)
	var emptyFallback any
	searchFrom := 0
	for attempt := 0; attempt < maxOcc && searchFrom < len(src); attempt++ {
		rel := strings.Index(src[searchFrom:], loc.Anchor)
		if rel < 0 {
			break
		}
		idx := searchFrom + rel
		afterAnchor := idx + len(loc.Anchor)
		searchFrom = afterAnchor
		pos := afterAnchor
		value := src // the text that holds the value: the page, or the string inside JSON.parse('...')
		var openCh, closeCh byte = '{', '}'
		if loc.Assign {
			pos = skipJSObjectSpace(src, pos)
			if pos >= len(src) || (src[pos] != '=' && src[pos] != ':') {
				continue
			}
			pos = skipJSObjectSpace(src, pos+1)
			if pos >= len(src) {
				break
			}
			if src[pos] == '{' {
				openCh, closeCh = '{', '}'
			} else if allowArray && src[pos] == '[' {
				openCh, closeCh = '[', ']'
			} else if inner, ok := jsonParseArgument(src, pos, maxBytes); ok && (inner[0] == '{' || (allowArray && inner[0] == '[')) {
				value, pos = inner, 0
				if inner[0] == '[' {
					openCh, closeCh = '[', ']'
				}
			} else {
				continue
			}
		} else {
			relObj := strings.IndexByte(src[pos:], '{')
			relArr := -1
			if allowArray {
				relArr = strings.IndexByte(src[pos:], '[')
			}
			if relArr >= 0 && (relObj < 0 || relArr < relObj) {
				pos += relArr
				openCh, closeCh = '[', ']'
			} else if relObj >= 0 {
				pos += relObj
				openCh, closeCh = '{', '}'
			} else {
				break
			}
		}
		var parsed any
		ok := false
		if loc.JSLiteral && jsLiteral != nil {
			if strict, valid := jsLiteral(value[pos:min(pos+maxBytes, len(value))]); valid {
				// Quoting keys can lengthen the text, so the rewritten JSON may be up to twice as long.
				parsed, ok = decodeBoundedJSON([]byte(strict), 2*maxBytes, maxDepth, 0)
			}
		} else if end := balancedDelimEnd(value, pos, openCh, closeCh, maxBytes); end >= 0 {
			parsed, ok = decodeBoundedJSON([]byte(value[pos:end]), maxBytes, maxDepth, 0)
		}
		if !ok {
			continue
		}
		if openCh == '[' {
			if arr, _ := parsed.([]any); arr != nil {
				if len(arr) > 0 {
					return arr
				}
				if emptyFallback == nil {
					emptyFallback = arr
				}
			}
			continue
		}
		if obj, _ := parsed.(map[string]any); obj != nil && jsObjectHasAnyPath(obj, requirePaths) {
			if len(obj) > 0 {
				return obj
			}
			if emptyFallback == nil {
				emptyFallback = obj
			}
		}
	}
	return emptyFallback
}

// jsonParseArgument returns the decoded string of a `JSON.parse('...')` or `JSON.parse("...")` call that starts at pos.
func jsonParseArgument(src string, pos, maxBytes int) (string, bool) {
	const call = "JSON.parse("
	if !strings.HasPrefix(src[pos:], call) {
		return "", false
	}
	pos = skipJSObjectSpace(src, pos+len(call))
	if pos >= len(src) || (src[pos] != '"' && src[pos] != '\'') {
		return "", false
	}
	text, ok := unquoteJSStringLiteralBounded(src, pos, maxBytes)
	text = strings.TrimSpace(text)
	return text, ok && text != ""
}

func skipJSObjectSpace(src string, pos int) int {
	for pos < len(src) && (src[pos] == ' ' || src[pos] == '\t' || src[pos] == '\r' || src[pos] == '\n') {
		pos++
	}
	return pos
}

func balancedDelimEnd(src string, open int, openCh, closeCh byte, maxBytes int) int {
	endCap := open + maxBytes
	if endCap > len(src) {
		endCap = len(src)
	}
	depth := 0
	inStr, esc := false, false
	for i := open; i < endCap; i++ {
		ch := src[i]
		if inStr {
			switch {
			case esc:
				esc = false
			case ch == '\\':
				esc = true
			case ch == '"':
				inStr = false
			}
			continue
		}
		switch ch {
		case '"':
			inStr = true
		case openCh:
			depth++
		case closeCh:
			depth--
			if depth == 0 {
				return i + 1
			}
		}
	}
	return -1
}

// ValidateHTMLScriptState holds the compile-time rules for `jsonLd` and `jsObjects`. scope names the spec for error messages.
func ValidateHTMLScriptState(hs *HTMLSourceSpec, scope string) string {
	if hs == nil {
		return ""
	}
	if hs.ReactSuspense && hs.CleanPreset != "" {
		return scope + ".reactSuspense rewrites the page for the readers of this source, so not with cleanPreset"
	}
	if len(hs.JSONLd) > MaxJSONLdSpecs {
		return fmt.Sprintf("%s.jsonLd allows at most %d entries", scope, MaxJSONLdSpecs)
	}
	for _, name := range sortedMapKeys(hs.JSONLd) {
		js := hs.JSONLd[name]
		at := scope + ".jsonLd." + name
		if msg := validateScriptStateName(name, at); msg != "" {
			return msg
		}
		if len(js.Types) == 0 || len(js.Types) > MaxJSONLdTypes {
			return fmt.Sprintf("%s.types needs 1..%d entries", at, MaxJSONLdTypes)
		}
		for _, t := range js.Types {
			if msg := validateScriptStateToken(t, at+".types"); msg != "" {
				return msg
			}
		}
		if js.ScriptContains != "" {
			if msg := validateScriptStateToken(js.ScriptContains, at+".scriptContains"); msg != "" {
				return msg
			}
		}
		if js.MaxNodes < 0 || js.MaxNodes > MaxJSONLdNodes {
			return fmt.Sprintf("%s.maxNodes must be 0..%d", at, MaxJSONLdNodes)
		}
		if msg := validateJSONLdGraphOptions(js, at); msg != "" {
			return msg
		}
	}
	if len(hs.JSObjects) > MaxJSObjectSpecs {
		return fmt.Sprintf("%s.jsObjects allows at most %d entries", scope, MaxJSObjectSpecs)
	}
	for _, name := range sortedMapKeys(hs.JSObjects) {
		jo := hs.JSObjects[name]
		at := scope + ".jsObjects." + name
		if msg := validateScriptStateName(name, at); msg != "" {
			return msg
		}
		if _, clash := hs.JSONLd[name]; clash {
			return fmt.Sprintf("%s: name is also a jsonLd entry", at)
		}
		if len(jo.Locate) == 0 || len(jo.Locate) > MaxJSObjectLocators {
			return fmt.Sprintf("%s.locate needs 1..%d locators", at, MaxJSObjectLocators)
		}
		for i, loc := range jo.Locate {
			la := fmt.Sprintf("%s.locate[%d]", at, i)
			if loc.Anchor == "" || len(loc.Anchor) > MaxJSObjectAnchorChars {
				return fmt.Sprintf("%s.anchor must be 1..%d bytes", la, MaxJSObjectAnchorChars)
			}
			if strings.TrimSpace(loc.Anchor) != loc.Anchor {
				return fmt.Sprintf("%s.anchor must not start or end with whitespace", la)
			}
			if strings.ContainsAny(loc.Anchor, "{}\r\n\x00") {
				return fmt.Sprintf("%s.anchor must not contain braces, newlines or NUL", la)
			}
			if loc.MaxBytes < 0 || loc.MaxBytes > MaxJSObjectBytes {
				return fmt.Sprintf("%s.maxBytes must be 0..%d", la, MaxJSObjectBytes)
			}
			if loc.JSLiteral && (!loc.Assign || jo.AllowArray) {
				return fmt.Sprintf("%s.jsLiteral needs assign and an object, not allowArray", la)
			}
			if loc.ScriptTag && (loc.Assign || jo.AllowArray) {
				return fmt.Sprintf("%s.scriptTag reads one JSON object, so not with assign or allowArray", la)
			}
			if loc.Attribute && (loc.Assign || loc.ScriptTag || jo.AllowArray) {
				return fmt.Sprintf("%s.attribute reads one JSON object, so not with assign, scriptTag or allowArray", la)
			}
			if jo.NextFlight && (loc.ScriptTag || loc.Attribute) {
				return fmt.Sprintf("%s: nextFlight reads the page's data stream, so not with scriptTag or attribute", la)
			}
			if loc.MaxOccurrences < 0 || loc.MaxOccurrences > MaxJSObjectOccurrences {
				return fmt.Sprintf("%s.maxOccurrences must be 0..%d", la, MaxJSObjectOccurrences)
			}
		}
		if jo.MaxDepth < 0 || jo.MaxDepth > MaxJSObjectDepth {
			return fmt.Sprintf("%s.maxDepth must be 0..%d", at, MaxJSObjectDepth)
		}
		if len(jo.RequirePaths) > MaxJSObjectRequirePaths || (len(jo.RequirePaths) > 0 && jo.AllowArray) {
			return fmt.Sprintf("%s.requirePaths allows at most %d paths and no allowArray", at, MaxJSObjectRequirePaths)
		}
		for _, p := range jo.RequirePaths {
			if strings.TrimSpace(p) == "" || len(p) > 256 {
				return fmt.Sprintf("%s.requirePaths entries must be 1..256 chars", at)
			}
		}
	}
	if len(hs.NuxtData) > MaxNuxtDataSpecs {
		return fmt.Sprintf("%s.nuxtData allows at most %d entries", scope, MaxNuxtDataSpecs)
	}
	for _, name := range sortedMapKeys(hs.NuxtData) {
		nd := hs.NuxtData[name]
		at := scope + ".nuxtData." + name
		if msg := validateScriptStateName(name, at); msg != "" {
			return msg
		}
		if _, clash := hs.JSONLd[name]; clash {
			return fmt.Sprintf("%s: name is also a jsonLd entry", at)
		}
		if _, clash := hs.JSObjects[name]; clash {
			return fmt.Sprintf("%s: name is also a jsObjects entry", at)
		}
		if nd.ScriptID != "" {
			if msg := validateScriptStateToken(nd.ScriptID, at+".scriptId"); msg != "" {
				return msg
			}
		}
		if nd.Path != "" {
			if len(nd.Path) > 128 {
				return fmt.Sprintf("%s.path exceeds 128 characters", at)
			}
			segs := strings.Split(nd.Path, ".")
			if len(segs) > 8 {
				return fmt.Sprintf("%s.path allows at most 8 segments", at)
			}
			for _, seg := range segs {
				if seg == "" {
					return fmt.Sprintf("%s.path contains an empty segment", at)
				}
				for i := 0; i < len(seg); i++ {
					c := seg[i]
					if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-') {
						return fmt.Sprintf("%s.path contains invalid character %q", at, c)
					}
				}
			}
		}
		if nd.MaxBytes < 0 || nd.MaxBytes > MaxJSObjectBytes {
			return fmt.Sprintf("%s.maxBytes must be 0..%d", at, MaxJSObjectBytes)
		}
		if nd.MaxObjects < 0 || nd.MaxObjects > MaxNuxtDataObjects {
			return fmt.Sprintf("%s.maxObjects must be 0..%d", at, MaxNuxtDataObjects)
		}
	}
	for _, name := range sortedMapKeys(hs.SelectAll) {
		if _, clash := hs.JSONLd[name]; clash {
			return fmt.Sprintf("%s.jsonLd.%s: name is also a selectAll entry", scope, name)
		}
		if _, clash := hs.JSObjects[name]; clash {
			return fmt.Sprintf("%s.jsObjects.%s: name is also a selectAll entry", scope, name)
		}
		if _, clash := hs.NuxtData[name]; clash {
			return fmt.Sprintf("%s.nuxtData.%s: name is also a selectAll entry", scope, name)
		}
	}
	return ""
}

// readNuxtDataObjects decodes a Nuxt 3 / devalue flat-indexed JSON array inside `<script id="...">` into a slice of
// dereferenced object maps (`<= MaxNuxtDataObjects`). An entry that refers back to one of its own ancestors reads as
// nil, and a payload that needs more than MaxNuxtDataHydratedNodes values yields nothing, like one that does not parse.
func readNuxtDataObjects(body string, spec HTMLNuxtDataSpec) []any {
	out := make([]any, 0)
	scriptID := strings.TrimSpace(spec.ScriptID)
	if scriptID == "" {
		scriptID = "__NUXT_DATA__"
	}
	targetID := asciiLowerString(scriptID)
	maxBytes := spec.MaxBytes
	if maxBytes <= 0 {
		maxBytes = DefaultJSObjectBytes
	}
	if maxBytes > MaxJSObjectBytes {
		maxBytes = MaxJSObjectBytes
	}
	maxObjs := spec.MaxObjects
	if maxObjs <= 0 {
		maxObjs = DefaultNuxtDataObjects
	}
	if maxObjs > MaxNuxtDataObjects {
		maxObjs = MaxNuxtDataObjects
	}
	src := body
	if len(src) > MaxHTMLBytes {
		src = src[:MaxHTMLBytes]
	}
	if indexFoldASCII(src, targetID) < 0 {
		return out
	}
	var rawJSON string
	pos := 0
	for pos < len(src) {
		open, ok := findOpenTagLinear(src, "script", func(attrStr string) bool {
			attrs := parseHTMLTagAttrs(attrStr)
			return asciiLowerString(attrs["id"]) == targetID
		}, pos)
		if !ok {
			break
		}
		if open.selfClosing {
			pos = open.openEnd
			continue
		}
		closeStart, closeEnd, okClose := findCloseTagLinear(src, "script", open.openEnd)
		if !okClose {
			break
		}
		rawJSON = strings.TrimSpace(src[open.openEnd:closeStart])
		pos = closeEnd
		if rawJSON != "" {
			break
		}
	}
	if rawJSON == "" || len(rawJSON) > maxBytes {
		return out
	}
	parsed, okP := decodeBoundedJSONWithArrayCap([]byte(rawJSON), maxBytes, DefaultJSObjectDepth, 0, MaxNuxtDataFlatArrayItems)
	if !okP && strings.IndexByte(rawJSON, '&') >= 0 {
		parsed, okP = decodeBoundedJSONWithArrayCap([]byte(stdhtml.UnescapeString(rawJSON)), maxBytes, DefaultJSObjectDepth, 0, MaxNuxtDataFlatArrayItems)
	}
	if !okP {
		return out
	}
	arr, isArr := parsed.([]any)
	if !isArr || len(arr) == 0 {
		return out
	}
	idxOf := func(v any) (int, bool) {
		switch tv := v.(type) {
		case json.Number:
			s := tv.String()
			if strings.ContainsAny(s, ".eE") {
				return 0, false
			}
			n, err := strconv.Atoi(s)
			if err != nil || n < 0 || n >= len(arr) {
				return 0, false
			}
			return n, true
		case int:
			return tv, tv >= 0 && tv < len(arr)
		case int64:
			if tv < 0 || tv >= int64(len(arr)) {
				return 0, false
			}
			return int(tv), true
		case float64:
			if math.IsNaN(tv) || tv < 0 || tv >= float64(len(arr)) {
				return 0, false
			}
			n := int(tv)
			return n, float64(n) == tv
		default:
			return 0, false
		}
	}
	isWrapperTag := func(s string) bool {
		switch s {
		case "Reactive", "ShallowReactive", "Ref", "ShallowRef", "EmptyRef":
			return true
		default:
			return false
		}
	}
	budget := MaxNuxtDataHydratedNodes
	overBudget := false
	spend := func(n int) bool {
		if overBudget || n > budget {
			overBudget = true
			return false
		}
		budget -= n
		return true
	}
	onPath := make(map[int]bool, MaxNuxtDataDerefDepth+1)
	var resolveAt func(idx int, depth int) any
	var hydrateValue func(val any, depth int) any
	resolveAt = func(idx int, depth int) any {
		if idx < 0 || idx >= len(arr) || depth > MaxNuxtDataDerefDepth || onPath[idx] {
			return nil
		}
		onPath[idx] = true
		res := hydrateValue(arr[idx], depth)
		delete(onPath, idx)
		return res
	}
	hydrateValue = func(val any, depth int) any {
		if val == nil || depth > MaxNuxtDataDerefDepth || !spend(1) {
			return nil
		}
		switch tv := val.(type) {
		case string, bool, json.Number, float64, int, int64:
			return tv
		case []any:
			if len(tv) == 2 {
				if tag, okTag := tv[0].(string); okTag && isWrapperTag(tag) {
					if innerIdx, okIdx := idxOf(tv[1]); okIdx {
						return resolveAt(innerIdx, depth+1)
					}
				}
			}
			if depth == MaxNuxtDataDerefDepth {
				return nil
			}
			capElems := minInt(len(tv), 32)
			res := make([]any, 0, capElems)
			for i := 0; i < capElems; i++ {
				if elemIdx, okIdx := idxOf(tv[i]); okIdx {
					res = append(res, resolveAt(elemIdx, depth+1))
				} else {
					res = append(res, hydrateValue(tv[i], depth+1))
				}
			}
			return res
		case map[string]any:
			if depth == MaxNuxtDataDerefDepth {
				return nil
			}
			// The whole key set is charged, not only the keys kept, because sorting it is work done per visit.
			if !spend(len(tv)) {
				return nil
			}
			keys := sortedMapKeys(tv)
			if len(keys) > MaxNuxtDataMapKeys {
				keys = keys[:MaxNuxtDataMapKeys]
			}
			res := make(map[string]any, len(keys))
			for _, k := range keys {
				fv := tv[k]
				if elemIdx, okIdx := idxOf(fv); okIdx {
					res[k] = resolveAt(elemIdx, depth+1)
				} else {
					res[k] = hydrateValue(fv, depth+1)
				}
			}
			return res
		default:
			return nil
		}
	}
	// unwrapAt also reports the index of the entry it ended on (-1 when val was given inline).
	unwrapAt := func(val any) (any, int) {
		at := -1
		for steps := 0; steps < 8; steps++ {
			if idx, okIdx := idxOf(val); okIdx {
				val = arr[idx]
				at = idx
				continue
			}
			if tv, okArr := val.([]any); okArr && len(tv) == 2 {
				if tag, okTag := tv[0].(string); okTag && isWrapperTag(tag) {
					val = tv[1]
					continue
				}
			}
			break
		}
		return val, at
	}
	// hydrateObject hydrates the entry at idx (or an inline object when idx is -1) as one result object.
	hydrateObject := func(m map[string]any, idx int) {
		if idx >= 0 {
			onPath[idx] = true
			defer delete(onPath, idx)
		}
		if hydrated, okM := hydrateValue(m, 0).(map[string]any); okM && len(hydrated) > 0 {
			out = append(out, hydrated)
		}
	}
	if rootPath := strings.TrimSpace(spec.Path); rootPath != "" {
		cur, curAt := unwrapAt(arr[0])
		if curAt < 0 {
			curAt = 0
		}
		for _, seg := range strings.Split(rootPath, ".") {
			seg = strings.TrimSpace(seg)
			if seg == "" {
				return out
			}
			m, okM := cur.(map[string]any)
			if !okM {
				return out
			}
			next, exists := m[seg]
			if !exists {
				return out
			}
			cur, curAt = unwrapAt(next)
		}
		switch tv := cur.(type) {
		case []any:
			for _, elem := range tv {
				if len(out) >= maxObjs {
					break
				}
				val, at := unwrapAt(elem)
				m, isMap := val.(map[string]any)
				if !isMap || len(m) == 0 {
					continue
				}
				hydrateObject(m, at)
			}
		case map[string]any:
			hydrateObject(tv, curAt)
		}
		if overBudget {
			return make([]any, 0)
		}
		return out
	}
	for i, entry := range arr {
		if len(out) >= maxObjs {
			break
		}
		m, isMap := entry.(map[string]any)
		if !isMap || len(m) == 0 {
			continue
		}
		hydrateObject(m, i)
	}
	if overBudget {
		return make([]any, 0)
	}
	return out
}

func validateScriptStateName(name, at string) string {
	if name == "" || len(name) > 64 || strings.HasPrefix(name, "$") || strings.ContainsAny(name, ".[]* \t") {
		return fmt.Sprintf("%s: name must be 1..64 chars without '$' prefix, dots, brackets, '*' or spaces", at)
	}
	return ""
}

func validateScriptStateToken(tok, at string) string {
	if tok == "" || len(tok) > MaxJSONLdTokenChars || strings.TrimSpace(tok) != tok {
		return fmt.Sprintf("%s entries must be 1..%d chars without surrounding whitespace", at, MaxJSONLdTokenChars)
	}
	for i := 0; i < len(tok); i++ {
		if tok[i] < 0x20 || tok[i] > 0x7e {
			return fmt.Sprintf("%s entries must be printable ASCII", at)
		}
	}
	return ""
}

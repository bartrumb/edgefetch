package dsl

import (
	"fmt"
	"strings"
)

// PRIMITIVES-RFC P25 (`source.html.jsonLd`) and P26 (`source.html.jsObjects`) bounds.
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
	MaxJSObjectOccurrences = 8
	// DefaultJSObjectBytes / MaxJSObjectBytes bound the bytes one locator scans for the closing brace.
	DefaultJSObjectBytes = 250_000
	MaxJSObjectBytes     = 512 << 10
	// DefaultJSObjectDepth / MaxJSObjectDepth bound the decoded nesting.
	DefaultJSObjectDepth = 32
	MaxJSObjectDepth     = 64
)

// readJSONLdNamed evaluates one P25 entry: every visited node whose `@type` contains a wanted type, in visit order.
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

// readJSObject evaluates one P26 entry: the object from the first locator that yields one, else nil.
func readJSObject(body string, spec HTMLJSObjectSpec) map[string]any {
	obj, _ := readJSValue(body, HTMLJSObjectSpec{Locate: spec.Locate, MaxDepth: spec.MaxDepth}).(map[string]any)
	return obj
}

// readJSValue evaluates one P26 entry: a map[string]any (or []any when spec.AllowArray is true) from the first
// locator that yields one, else nil.
func readJSValue(body string, spec HTMLJSObjectSpec) any {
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
		if val := locateJSValue(src, loc, depth, spec.AllowArray); val != nil {
			return val
		}
	}
	return nil
}

// locateJSValue finds the anchor's first occurrence (or up to loc.MaxOccurrences occurrences when > 1) and decodes the
// brace-balanced object (or bracket-balanced array when allowArray is true) after it. The delimiter count is one forward
// pass that tracks double-quoted strings and backslash escapes, so closing delimiters or `</script>` inside a string never
// close early; it stops at maxBytes. Depth is enforced by decodeBoundedJSON.
func locateJSValue(src string, loc JSObjectLocator, maxDepth int, allowArray bool) any {
	if loc.Anchor == "" || len(loc.Anchor) > MaxJSObjectAnchorChars {
		return nil
	}
	maxBytes := loc.MaxBytes
	if maxBytes <= 0 {
		maxBytes = DefaultJSObjectBytes
	}
	if maxBytes > MaxJSObjectBytes {
		maxBytes = MaxJSObjectBytes
	}
	maxOcc := loc.MaxOccurrences
	if maxOcc <= 0 {
		maxOcc = 1
	}
	if maxOcc > MaxJSObjectOccurrences {
		maxOcc = MaxJSObjectOccurrences
	}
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
		end := balancedDelimEnd(src, pos, openCh, closeCh, maxBytes)
		if end < 0 {
			continue
		}
		parsed, ok := decodeBoundedJSON([]byte(src[pos:end]), maxBytes, maxDepth, 0)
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
		if obj, _ := parsed.(map[string]any); obj != nil {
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

// ValidateHTMLScriptState holds the compile-time rules for P25 `jsonLd` and P26 `jsObjects` (mirrored in
// hub/scripts/adapter-schema-and-docs.mjs). scope names the spec for error messages.
func ValidateHTMLScriptState(hs *HTMLSourceSpec, scope string) string {
	if hs == nil {
		return ""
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
			if loc.MaxOccurrences < 0 || loc.MaxOccurrences > MaxJSObjectOccurrences {
				return fmt.Sprintf("%s.maxOccurrences must be 0..%d", la, MaxJSObjectOccurrences)
			}
		}
		if jo.MaxDepth < 0 || jo.MaxDepth > MaxJSObjectDepth {
			return fmt.Sprintf("%s.maxDepth must be 0..%d", at, MaxJSObjectDepth)
		}
	}
	for _, name := range sortedMapKeys(hs.SelectAll) {
		if _, clash := hs.JSONLd[name]; clash {
			return fmt.Sprintf("%s.jsonLd.%s: name is also a selectAll entry", scope, name)
		}
		if _, clash := hs.JSObjects[name]; clash {
			return fmt.Sprintf("%s.jsObjects.%s: name is also a selectAll entry", scope, name)
		}
	}
	return ""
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

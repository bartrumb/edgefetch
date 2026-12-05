package dsl

import (
	"encoding/csv"
	"fmt"
	stdhtml "html"
	"io"
	"net/url"
	"strconv"
	"strings"
)

// ── Multi-Shape Dispatch (`variants`, max 8 branches) ───────────────────────────────────────────

type variantEvalCache struct {
	input         Input
	hasParsedJSON bool
	parsedJSON    any
	rawJSONBytes  []byte
	hasDoc        bool
	doc           *htmlDoc
	hasLD         bool
	ldList        []map[string]any
	hasProbe64K   bool
	probe64K      string
	hasParsedURL  bool
	parsedURL     *url.URL
}

func (vc *variantEvalCache) getJSON() any {
	val, _ := vc.getJSONWithRaw()
	return val
}

func (vc *variantEvalCache) getJSONWithRaw() (any, []byte) {
	if !vc.hasParsedJSON {
		vc.hasParsedJSON = true
		raw := strings.TrimSpace(strings.TrimPrefix(vc.input.Body, "\ufeff"))
		if len(raw) > 0 && (raw[0] == '{' || raw[0] == '[') {
			vc.rawJSONBytes = []byte(raw)
			vc.parsedJSON, _ = decodeBoundedJSON(vc.rawJSONBytes, MaxJSONBytes, MaxJSONDepth, 0)
		} else if strings.HasPrefix(raw, "])}while(1);") || strings.HasPrefix(raw, ")]}'") {
			vc.rawJSONBytes = []byte(stripXSSIPrefix(raw))
			vc.parsedJSON, _ = decodeBoundedJSON(vc.rawJSONBytes, MaxJSONBytes, MaxJSONDepth, 0)
		}
	}
	return vc.parsedJSON, vc.rawJSONBytes
}

func (vc *variantEvalCache) getDoc() *htmlDoc {
	if !vc.hasDoc {
		vc.hasDoc = true
		vc.doc = parseHTMLDoc(vc.input.Body, MaxHTMLBytes)
	}
	return vc.doc
}

func (vc *variantEvalCache) getJSONLD() []map[string]any {
	if !vc.hasLD {
		vc.hasLD = true
		vc.ldList = extractJSONLDObjects(vc.input.Body, 100)
	}
	return vc.ldList
}

func (vc *variantEvalCache) getLowerProbe64K() string {
	if !vc.hasProbe64K {
		vc.hasProbe64K = true
		probe := vc.input.Body
		if len(probe) > 65536 {
			probe = probe[:65536]
		}
		vc.probe64K = asciiLowerString(probe)
	}
	return vc.probe64K
}

func (vc *variantEvalCache) getURL() *url.URL {
	if !vc.hasParsedURL {
		vc.hasParsedURL = true
		vc.parsedURL, _ = url.Parse(vc.input.URL)
	}
	return vc.parsedURL
}

func matchesShapePredicate(pred ShapePredicate, vc *variantEvalCache) bool {
	checkedAny := false

	if pred.URLPathPrefix != "" {
		checkedAny = true
		u := vc.getURL()
		if u == nil || !strings.HasPrefix(u.Path, pred.URLPathPrefix) {
			return false
		}
	}
	if pred.URLContains != "" {
		checkedAny = true
		if !strings.Contains(asciiLowerString(vc.input.URL), asciiLowerString(pred.URLContains)) {
			return false
		}
	}
	if pred.ParamEquals != nil {
		checkedAny = true
		if vc.input.Params[pred.ParamEquals.Path] != pred.ParamEquals.Value {
			return false
		}
	}
	if len(pred.ProbeContains) > 0 {
		checkedAny = true
		probe := vc.getLowerProbe64K()
		hit := false
		for _, needle := range pred.ProbeContains {
			if needle != "" && strings.Contains(probe, asciiLowerString(needle)) {
				hit = true
				break
			}
		}
		if !hit {
			return false
		}
	}
	if pred.CheckRootArray {
		checkedAny = true
		if _, ok := vc.getJSON().([]any); !ok {
			return false
		}
	}
	if pred.IsArray != "" {
		checkedAny = true
		if _, ok := GetByDotPath(vc.getJSON(), pred.IsArray).([]any); !ok {
			return false
		}
	}
	if pred.NonEmptyArray != "" {
		checkedAny = true
		arr, ok := GetByDotPath(vc.getJSON(), pred.NonEmptyArray).([]any)
		if !ok || len(arr) == 0 {
			return false
		}
	}
	if pred.HasPath != "" {
		checkedAny = true
		v := GetByDotPath(vc.getJSON(), pred.HasPath)
		if !IsTruthy(v) {
			if arr, isA := v.([]any); !isA || len(arr) == 0 {
				return false
			}
		}
	}
	if len(pred.HasAnyPath) > 0 {
		checkedAny = true
		j := vc.getJSON()
		anyHit := false
		for _, p := range pred.HasAnyPath {
			v := GetByDotPath(j, p)
			if IsTruthy(v) {
				anyHit = true
				break
			}
			if arr, isA := v.([]any); isA && len(arr) > 0 {
				anyHit = true
				break
			}
		}
		if !anyHit {
			return false
		}
	}
	if len(pred.NonEmptyObjectPaths) > 0 {
		checkedAny = true
		j := vc.getJSON()
		anyObj := false
		for _, p := range pred.NonEmptyObjectPaths {
			if m, ok := GetByDotPath(j, p).(map[string]any); ok && len(m) > 0 {
				anyObj = true
				break
			}
		}
		if !anyObj {
			return false
		}
	}
	if pred.PathEquals != nil {
		checkedAny = true
		got := ScalarToString(GetByDotPath(vc.getJSON(), pred.PathEquals.Path))
		if got != pred.PathEquals.Value {
			return false
		}
	}
	if pred.JSONLdType != "" {
		checkedAny = true
		want := asciiLowerString(pred.JSONLdType)
		matched := false
		for _, obj := range vc.getJSONLD() {
			if strings.Contains(asciiLowerString(jsonLDTypeString(obj)), want) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	if pred.CSSExists != "" {
		checkedAny = true
		if vc.getDoc().first(pred.CSSExists) == nil {
			return false
		}
	}
	if pred.Condition != nil {
		checkedAny = true
		root := vc.getJSON()
		if !evalConditionAny(*pred.Condition, root, root, nil, 0) {
			return false
		}
	}
	return checkedAny
}

// ── Balanced SSR Hydration JSON Reader (`hydrationJson`, max 512 KiB, depth <= 24) ──────────────

// sliceBalancedJSONLinear extracts a balanced `{...}` or `[...]` JSON slice starting at `openIdx`
// in strictly O(n) time, respecting JSON string literals and `\"` escapes while enforcing `maxBytes`
// and `maxDepth`.
func sliceBalancedJSONLinear(src string, openIdx, maxBytes, maxDepth int) (string, bool) {
	if openIdx < 0 || openIdx >= len(src) {
		return "", false
	}
	first := src[openIdx]
	if first != '{' && first != '[' {
		return "", false
	}
	if maxBytes <= 0 || maxBytes > MaxHydrationBytes {
		maxBytes = MaxHydrationBytes
	}
	if maxDepth <= 0 || maxDepth > MaxHydrationDepth {
		maxDepth = MaxHydrationDepth
	}
	endCap := openIdx + maxBytes
	if endCap > len(src) {
		endCap = len(src)
	}
	var stack [MaxHydrationDepth + 2]byte
	depth := 0
	inStr := false
	esc := false

	for i := openIdx; i < endCap; i++ {
		ch := src[i]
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
		case '{', '[':
			if depth >= maxDepth {
				return "", false
			}
			stack[depth] = ch
			depth++
		case '}', ']':
			if depth <= 0 {
				return "", false
			}
			openCh := stack[depth-1]
			if (ch == '}' && openCh != '{') || (ch == ']' && openCh != '[') {
				return "", false
			}
			depth--
			if depth == 0 {
				return src[openIdx : i+1], true
			}
		}
	}
	return "", false
}

func extractJSONAfterAssignPrefixLinear(src, assignPrefix string, maxBytes, maxDepth int) (string, bool) {
	if assignPrefix == "" {
		return "", false
	}
	scanSrc := src
	if len(scanSrc) > MaxHTMLBytes {
		scanSrc = scanSrc[:MaxHTMLBytes]
	}
	searchFrom := 0
	for searchFrom < len(scanSrc) {
		rel := strings.Index(scanSrc[searchFrom:], assignPrefix)
		if rel < 0 {
			return "", false
		}
		p := searchFrom + rel + len(assignPrefix)
		searchFrom = p
		for p < len(scanSrc) && isHTMLWsByte(scanSrc[p]) {
			p++
		}
		if p < len(scanSrc) && (scanSrc[p] == '=' || scanSrc[p] == ':') {
			p++
			for p < len(scanSrc) && isHTMLWsByte(scanSrc[p]) {
				p++
			}
		}
		if p >= len(scanSrc) {
			return "", false
		}
		// Unwrap `JSON.parse("...")` or `JSON.parse('...')` assignments cleanly in O(n).
		if strings.HasPrefix(scanSrc[p:], "JSON.parse(") {
			jp := p + len("JSON.parse(")
			for jp < len(scanSrc) && isHTMLWsByte(scanSrc[jp]) {
				jp++
			}
			if jp < len(scanSrc) && (scanSrc[jp] == '"' || scanSrc[jp] == '\'') {
				if unquoted, okU := unquoteJSStringLiteralBounded(scanSrc, jp, maxBytes); okU {
					trimmed := strings.TrimSpace(unquoted)
					if len(trimmed) > 0 && (trimmed[0] == '{' || trimmed[0] == '[') {
						return sliceBalancedJSONLinear(trimmed, 0, maxBytes, maxDepth)
					}
				}
			}
			continue
		}
		if scanSrc[p] == '{' || scanSrc[p] == '[' {
			if sliced, ok := sliceBalancedJSONLinear(scanSrc, p, maxBytes, maxDepth); ok {
				return sliced, true
			}
		}
	}
	return "", false
}

func unquoteJSStringLiteralBounded(src string, quoteIdx int, maxBytes int) (string, bool) {
	q := src[quoteIdx]
	endCap := quoteIdx + 1 + maxBytes*2
	if endCap > len(src) {
		endCap = len(src)
	}
	if q == '"' {
		// Find closing unescaped `"` and use `json.Unmarshal` if valid JSON string, else manual unescape.
		esc := false
		for i := quoteIdx + 1; i < endCap; i++ {
			ch := src[i]
			if esc {
				esc = false
				continue
			}
			if ch == '\\' {
				esc = true
				continue
			}
			if ch == '"' {
				var out string
				if err := unmarshalJSONString(src[quoteIdx:i+1], &out); err == nil && len(out) <= maxBytes {
					return out, true
				}
				break
			}
		}
	}
	var sb strings.Builder
	for i := quoteIdx + 1; i < endCap; i++ {
		if sb.Len() > maxBytes {
			return "", false
		}
		ch := src[i]
		if ch == q {
			return sb.String(), true
		}
		if ch == '\\' && i+1 < endCap {
			i++
			switch src[i] {
			case 'n':
				sb.WriteByte('\n')
			case 'r':
				sb.WriteByte('\r')
			case 't':
				sb.WriteByte('\t')
			case '\\', '\'', '"', '/':
				sb.WriteByte(src[i])
			case 'x':
				if i+2 < endCap {
					if v, err := strconv.ParseUint(src[i+1:i+3], 16, 8); err == nil {
						sb.WriteByte(byte(v))
						i += 2
						continue
					}
				}
				sb.WriteByte('x')
			case 'u':
				if i+4 < endCap {
					if v, err := strconv.ParseUint(src[i+1:i+5], 16, 16); err == nil {
						sb.WriteRune(rune(v))
						i += 4
						continue
					}
				}
				sb.WriteByte('u')
			default:
				sb.WriteByte(src[i])
			}
			continue
		}
		sb.WriteByte(ch)
	}
	return "", false
}

func unmarshalJSONString(rawQuoted string, out *string) error {
	val, ok := decodeBoundedJSON([]byte(rawQuoted), len(rawQuoted), 2, 0)
	if !ok {
		return io.ErrUnexpectedEOF
	}
	s, isS := val.(string)
	if !isS {
		return io.ErrUnexpectedEOF
	}
	*out = s
	return nil
}

func readHydrationSource(input Input, spec *HydrationSourceSpec) (*stage1Result, bool) {
	if spec == nil {
		return nil, false
	}
	maxBytes := spec.MaxBytes
	if maxBytes <= 0 || maxBytes > MaxHydrationBytes {
		maxBytes = MaxHydrationBytes
	}
	maxDepth := spec.MaxDepth
	if maxDepth <= 0 || maxDepth > MaxHydrationDepth {
		maxDepth = MaxHydrationDepth
	}

	var rawJSON string
	if spec.ScriptID != "" {
		inner, ok := findElementInnerLinear(input.Body, "script", func(a string) bool {
			id, _ := getAttrValueLinear(a, "id")
			return id == spec.ScriptID
		}, 0)
		if ok {
			trimmed := strings.TrimSpace(inner)
			if len(trimmed) > 0 && len(trimmed) <= maxBytes {
				rawJSON = trimmed
			}
		}
	}
	if rawJSON == "" && len(spec.AssignPrefixes) > 0 {
		for _, pfx := range spec.AssignPrefixes {
			if sliced, ok := extractJSONAfterAssignPrefixLinear(input.Body, pfx, maxBytes, maxDepth); ok {
				rawJSON = sliced
				break
			}
		}
	}
	if rawJSON == "" && spec.BalancedKey != "" {
		needle := `"` + spec.BalancedKey + `"`
		if idx := strings.Index(input.Body, needle); idx >= 0 {
			after := idx + len(needle)
			if openRel := strings.IndexAny(input.Body[after:], "{["); openRel >= 0 {
				if sliced, ok := sliceBalancedJSONLinear(input.Body, after+openRel, maxBytes, maxDepth); ok {
					rawJSON = sliced
				}
			}
		}
	}
	if rawJSON == "" {
		return nil, false
	}

	rawBytes := []byte(strings.TrimPrefix(rawJSON, "\ufeff"))
	parsed, ok := decodeBoundedJSON(rawBytes, maxBytes, maxDepth, 0)
	if !ok || parsed == nil {
		return nil, false
	}
	rootVal := parsed
	if spec.WrapRootArrayAs != "" {
		if arr, isArr := rootVal.([]any); isArr {
			rootVal = map[string]any{spec.WrapRootArrayAs: arr}
		}
	}
	rootObj, isObj := rootVal.(map[string]any)
	if !isObj {
		return nil, false
	}
	if spec.RootPath != "" {
		sub, subOK := GetByDotPath(rootObj, spec.RootPath).(map[string]any)
		if !subOK || sub == nil {
			return nil, false
		}
		rootObj = sub
	}
	return &stage1Result{
		rootObj:      rootObj,
		rawJSONBytes: rawBytes,
	}, true
}

// ── Namespaced XML / RSS / Atom / JATS Reader (`xmlFeed`, max 1,000 items) ──────────────────────

type parsedXMLSelector struct {
	parentTag  string
	tag        string
	attr       string
	filterAttr string
	filterVal  string
}

func parseXMLSelectorSpec(raw string, nsURIByAlias, docPrefixByURI map[string]string) []parsedXMLSelector {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil
	}
	var parentTag, attr, filterAttr, filterVal string
	if gtIdx := strings.IndexByte(s, '>'); gtIdx > 0 {
		parentTag = strings.TrimSpace(s[:gtIdx])
		s = strings.TrimSpace(s[gtIdx+1:])
	}
	if atIdx := strings.LastIndexByte(s, '@'); atIdx > 0 {
		attr = strings.TrimSpace(s[atIdx+1:])
		s = strings.TrimSpace(s[:atIdx])
	}
	if brIdx := strings.IndexByte(s, '['); brIdx > 0 && strings.HasSuffix(s, "]") {
		inside := strings.TrimSpace(s[brIdx+1 : len(s)-1])
		s = strings.TrimSpace(s[:brIdx])
		if eqIdx := strings.IndexByte(inside, '='); eqIdx > 0 {
			filterAttr = asciiLowerString(strings.TrimSpace(inside[:eqIdx]))
			filterVal = strings.Trim(strings.TrimSpace(inside[eqIdx+1:]), `"'`)
		}
	}

	tagCandidates := resolveXMLTagCandidates(s, nsURIByAlias, docPrefixByURI)
	out := make([]parsedXMLSelector, 0, len(tagCandidates))
	for _, tc := range tagCandidates {
		out = append(out, parsedXMLSelector{
			parentTag:  asciiLowerString(parentTag),
			tag:        tc,
			attr:       attr,
			filterAttr: filterAttr,
			filterVal:  filterVal,
		})
	}
	return out
}

func resolveXMLTagCandidates(tag string, nsURIByAlias, docPrefixByURI map[string]string) []string {
	low := asciiLowerString(tag)
	candidates := []string{low}
	if colon := strings.IndexByte(low, ':'); colon > 0 {
		alias := low[:colon]
		local := low[colon+1:]
		if uri, ok := nsURIByAlias[alias]; ok {
			if docPfx, okP := docPrefixByURI[uri]; okP {
				mapped := docPfx + ":" + local
				if docPfx == "" {
					mapped = local
				}
				if mapped != low {
					candidates = append([]string{mapped}, candidates...)
				}
			}
		}
	}
	return candidates
}

func extractRootXMLNamespaces(xmlSrc string) map[string]string {
	head := xmlSrc
	if len(head) > 8192 {
		head = head[:8192]
	}
	uriToPrefix := make(map[string]string)
	pos := 0
	var noDbl, noSgl bool
	for pos < len(head) {
		tag, ok := scanNextHTMLTagQuoteAware(head, pos, &noDbl, &noSgl)
		if !ok {
			break
		}
		pos = tag.end
		if tag.isClosing {
			continue
		}
		attrs := parseHTMLTagAttrs(tag.attrs)
		for _, k := range sortedMapKeys(attrs) {
			trimmedURI := strings.TrimSpace(attrs[k])
			if trimmedURI == "" {
				continue
			}
			if k == "xmlns" {
				uriToPrefix[trimmedURI] = ""
			} else if strings.HasPrefix(k, "xmlns:") {
				// Preserve default namespace `""` if both `xmlns` and `xmlns:prefix` bind the same URI,
				// so `resolveXMLTagCandidates("atom:link")` deterministically matches both `<link>` and `<atom:link>`.
				if existing, has := uriToPrefix[trimmedURI]; !has || existing != "" {
					uriToPrefix[trimmedURI] = k[len("xmlns:"):]
				}
			}
		}
		if len(uriToPrefix) > 0 {
			break
		}
	}
	return uriToPrefix
}

func findLinearXMLElement(src, tagLower string, start int) (attrStr, inner string, selfClosing bool, nextPos int, ok bool) {
	if tagLower == "" || strings.IndexByte(tagLower, '/') >= 0 {
		return "", "", false, -1, false
	}
	n := len(src)
	tLen := len(tagLower)
	pos := start
	for pos < n {
		rel := strings.IndexByte(src[pos:], '<')
		if rel < 0 {
			return "", "", false, -1, false
		}
		lt := pos + rel
		if lt+1+tLen >= n {
			return "", "", false, -1, false
		}
		match := true
		for k := 0; k < tLen; k++ {
			c := src[lt+1+k]
			if c >= 'A' && c <= 'Z' {
				c += 32
			}
			if c != tagLower[k] {
				match = false
				break
			}
		}
		after := lt + 1 + tLen
		if !match || !isHTMLTagBoundaryByte(src[after]) {
			pos = lt + 1
			continue
		}
		gtRel := strings.IndexByte(src[after:], '>')
		if gtRel < 0 {
			return "", "", false, -1, false
		}
		openEnd := after + gtRel + 1
		if openEnd-1 > after && src[openEnd-2] == '/' {
			return src[after : openEnd-2], "", true, openEnd, true
		}
		aStr := src[after : openEnd-1]
		cPos := openEnd
		for cPos < n {
			cRel := strings.Index(src[cPos:], "</")
			if cRel < 0 {
				return "", "", false, -1, false
			}
			cLt := cPos + cRel
			if cLt+2+tLen >= n {
				return "", "", false, -1, false
			}
			cMatch := true
			for k := 0; k < tLen; k++ {
				c := src[cLt+2+k]
				if c >= 'A' && c <= 'Z' {
					c += 32
				}
				if c != tagLower[k] {
					cMatch = false
					break
				}
			}
			endName := cLt + 2 + tLen
			for endName < n && isHTMLWsByte(src[endName]) {
				endName++
			}
			if cMatch && endName < n && src[endName] == '>' {
				return aStr, src[openEnd:cLt], false, endName + 1, true
			}
			cPos = cLt + 2
		}
		return "", "", false, -1, false
	}
	return "", "", false, -1, false
}

func findAllLinearXMLElementInners(src, tagName string, maxItems int) []string {
	tagLower := asciiLowerString(tagName)
	var out []string
	pos := 0
	for pos < len(src) && len(out) < maxItems {
		_, inner, _, nextPos, ok := findLinearXMLElement(src, tagLower, pos)
		if !ok {
			break
		}
		out = append(out, inner)
		pos = nextPos
	}
	return out
}

func unwrapCDATAAndCleanXMLText(rawInner string, stripTags bool) string {
	trimmed := strings.TrimSpace(rawInner)
	if strings.HasPrefix(trimmed, "<![CDATA[") && strings.HasSuffix(trimmed, "]]>") {
		trimmed = strings.TrimSpace(trimmed[9 : len(trimmed)-3])
	}
	if stripTags {
		return stripTagsInlineLinear(trimmed)
	}
	return strings.TrimSpace(stripInvisibleSmugglingChars(stdhtml.UnescapeString(trimmed)))
}

func extractXMLTagText(xmlSrc, tagName string) string {
	_, inner, _, _, ok := findLinearXMLElement(xmlSrc, asciiLowerString(tagName), 0)
	if !ok {
		return ""
	}
	return unwrapCDATAAndCleanXMLText(inner, true)
}

func evalXMLFieldValues(block string, fs XMLFieldSpec, nsURIByAlias, docPrefixByURI map[string]string) string {
	stripTags := fs.StripTags == nil || *fs.StripTags
	var collected []string

	for _, rawSel := range fs.Tags {
		sels := parseXMLSelectorSpec(rawSel, nsURIByAlias, docPrefixByURI)
		for _, sel := range sels {
			scope := block
			if sel.parentTag != "" {
				_, pInner, _, _, okP := findLinearXMLElement(block, sel.parentTag, 0)
				if !okP {
					continue
				}
				scope = pInner
			}
			pos := 0
			for pos < len(scope) && len(collected) < 50 {
				aStr, inner, _, nextPos, ok := findLinearXMLElement(scope, sel.tag, pos)
				if !ok {
					break
				}
				pos = nextPos
				if sel.filterAttr != "" {
					fGot, okF := getAttrValueLinear(aStr, sel.filterAttr)
					if !okF || !strings.EqualFold(strings.TrimSpace(fGot), sel.filterVal) {
						continue
					}
				}
				var candidate string
				if sel.attr != "" {
					rawAttr, okA := getAttrValueLinear(aStr, sel.attr)
					if okA {
						candidate = strings.TrimSpace(stripInvisibleSmugglingChars(stdhtml.UnescapeString(rawAttr)))
					}
				} else {
					candidate = unwrapCDATAAndCleanXMLText(inner, stripTags)
				}
				if candidate != "" {
					collected = append(collected, candidate)
					if !fs.All {
						break
					}
				}
			}
			if len(collected) > 0 && !fs.All {
				break
			}
		}
		if len(collected) > 0 && !fs.All {
			break
		}
	}

	val := ""
	if len(collected) > 0 {
		if fs.All {
			sep := fs.Join
			if sep == "" {
				sep = ", "
			}
			val = strings.Join(collected, sep)
		} else {
			val = collected[0]
		}
	}

	if val != "" && fs.SplitColonPart != nil {
		if cIdx := strings.IndexByte(val, ':'); cIdx > 0 {
			if *fs.SplitColonPart == 0 {
				val = strings.TrimSpace(val[:cIdx])
			} else {
				val = strings.TrimSpace(val[cIdx+1:])
			}
		} else if *fs.SplitColonPart == 0 {
			val = fs.Default
		}
	}
	if fs.SliceMax > 0 && val != "" {
		val = sliceUTF16UnitsMax(val, fs.SliceMax)
	}
	if val == "" {
		val = fs.Default
	}
	return val
}

func readXMLSource(input Input, spec *XMLFeedSpec, opts ExecuteOptions) (*stage1Result, bool) {
	if spec == nil || len(input.Body) > MaxJSONBytes {
		return nil, false
	}
	clean := stripInvisibleSmugglingChars(strings.TrimPrefix(input.Body, "\ufeff"))
	if strings.TrimSpace(clean) == "" {
		return nil, false
	}
	if len(spec.RequireAnyTags) > 0 {
		head := clean
		if len(head) > 65536 {
			head = head[:65536]
		}
		headLow := asciiLowerString(head)
		anyHit := false
		for _, t := range spec.RequireAnyTags {
			if strings.Contains(headLow, "<"+asciiLowerString(t)) {
				anyHit = true
				break
			}
		}
		if !anyHit {
			return nil, false
		}
	}

	if spec.Mode == "tree" {
		rootObj, okTree := readXMLTree(clean, spec.Tree)
		if !okTree {
			return nil, false
		}
		return &stage1Result{rootObj: rootObj}, true
	}

	if spec.Mode == "jats_article" {
		title := sanitizeMetaField(extractXMLTagText(clean, "article-title"), opts.Sanitizer)
		if title == "" {
			return nil, false
		}
		abs := sanitizeMetaField(extractXMLTagText(clean, "abstract"), opts.Sanitizer)
		_, bodyInner, _, _, _ := findLinearXMLElement(clean, "body", 0)
		var bodyBlocks []string
		for _, sec := range findAllLinearXMLElementInners(bodyInner, "sec", 60) {
			secTitle := sanitizeMetaField(extractXMLTagText(sec, "title"), opts.Sanitizer)
			var paras []string
			for _, p := range findAllLinearXMLElementInners(sec, "p", 100) {
				pt := escapeMarkdownBlock(sanitizeMetaField(stripTagsInlineLinear(p), opts.Sanitizer))
				if pt != "" {
					paras = append(paras, pt)
				}
			}
			if len(paras) > 0 && len(bodyBlocks) < 30 {
				if secTitle != "" {
					bodyBlocks = append(bodyBlocks, "## "+escapeMarkdownBrackets(secTitle)+"\n\n"+strings.Join(paras, "\n\n"))
				} else {
					bodyBlocks = append(bodyBlocks, strings.Join(paras, "\n\n"))
				}
			}
		}
		sections := []string{"# " + escapeMarkdownBrackets(title)}
		if pmcid := sanitizeInlineCodeVal(input.Params["pmcid"]); pmcid != "" {
			sections = append(sections, "- **PMCID**: `"+pmcid+"`")
		}
		if abs != "" {
			sections = append(sections, "## Abstract\n\n"+escapeMarkdownBlock(abs))
		}
		sections = append(sections, bodyBlocks...)
		return &stage1Result{
			rootObj: map[string]any{},
			directDoc: &Document{
				Title:    truncateRunesMax(title, 512),
				Markdown: strings.Join(sections, "\n\n"),
			},
		}, true
	}

	maxItems := spec.MaxItems
	if maxItems <= 0 || maxItems > MaxXMLItems {
		maxItems = 500
	}
	itemTags := spec.ItemTags
	if len(itemTags) == 0 {
		itemTags = []string{"item"}
	}

	var blocks []string
	matchedItemTag := itemTags[0]
	for _, it := range itemTags {
		found := findAllLinearXMLElementInners(clean, it, maxItems)
		if len(found) > 0 {
			blocks = found
			matchedItemTag = it
			break
		}
	}

	nsURIByAlias := make(map[string]string, len(spec.Namespaces)+4)
	nsURIByAlias["dc"] = "http://purl.org/dc/elements/1.1/"
	nsURIByAlias["content"] = "http://purl.org/rss/1.0/modules/content/"
	nsURIByAlias["atom"] = "http://www.w3.org/2005/Atom"
	nsURIByAlias["media"] = "http://search.yahoo.com/mrss/"
	for k, v := range spec.Namespaces {
		nsURIByAlias[asciiLowerString(k)] = strings.TrimSpace(v)
	}
	docPrefixByURI := extractRootXMLNamespaces(clean)

	rootObj := make(map[string]any, 8)
	rootObj["itemCount"] = strconv.Itoa(len(blocks))

	head := clean
	if len(head) > 32768 {
		head = head[:32768]
	}
	if idx := indexFoldASCII(head, "<"+asciiLowerString(matchedItemTag)); idx >= 0 {
		head = head[:idx]
	} else if len(head) > 4000 {
		head = head[:4000]
	}
	ct := extractXMLTagText(head, "title")
	if ct == "" && spec.ChannelTitleFallbackParam != "" {
		ct = input.Params[spec.ChannelTitleFallbackParam]
	}
	if ct != "" || spec.ChannelTitleFallbackParam != "" {
		rootObj["channelTitle"] = ct
	}
	cd := extractXMLTagText(head, "description")
	if cd == "" {
		cd = extractXMLTagText(head, "subtitle")
	}
	if cd != "" {
		rootObj["channelDescription"] = cd
	}

	if len(spec.FirstItemVars) > 0 && len(blocks) > 0 {
		for _, vn := range sortedMapKeys(spec.FirstItemVars) {
			tList := spec.FirstItemVars[vn]
			got := ""
			for _, tg := range tList {
				got = evalXMLFieldValues(blocks[0], XMLFieldSpec{Tags: []string{tg}}, nsURIByAlias, docPrefixByURI)
				if got != "" {
					break
				}
			}
			if got == "" {
				got = input.Params["host"]
			}
			rootObj[vn] = got
		}
	}

	fieldKeys := sortedMapKeys(spec.Fields)
	items := make([]any, 0, len(blocks))
	for _, b := range blocks {
		row := make(map[string]any, len(fieldKeys))
		for _, fk := range fieldKeys {
			row[fk] = evalXMLFieldValues(b, spec.Fields[fk], nsURIByAlias, docPrefixByURI)
		}
		items = append(items, row)
	}
	into := spec.IntoField
	if into == "" {
		into = "items"
	}
	rootObj[into] = items

	return &stage1Result{rootObj: rootObj}, true
}

// ── Bounded RFC 4180 CSV / TSV Reader (`delimited`, max 2 MiB, max 1,000 rows) ──────────────────

func readDelimitedSource(input Input, spec *DelimitedSpec) (*stage1Result, bool) {
	var ds DelimitedSpec
	if spec != nil {
		ds = *spec
	}
	maxBytes := ds.MaxBytes
	if maxBytes <= 0 || maxBytes > MaxDelimitedBytes {
		maxBytes = MaxDelimitedBytes
	}
	maxRows := ds.MaxRows
	if maxRows <= 0 || maxRows > MaxDelimitedRows {
		maxRows = MaxDelimitedRows
	}

	raw := strings.TrimPrefix(input.Body, "\ufeff")
	if len(raw) > maxBytes {
		cut := maxBytes
		for cut > 0 && (raw[cut]&0xC0) == 0x80 {
			cut--
		}
		raw = raw[:cut]
	}
	if strings.TrimSpace(raw) == "" {
		return nil, false
	}
	if isLikelyHTMLSoft404(raw) {
		return nil, false
	}

	sepRune := ','
	if ds.Sep != "" {
		for _, r := range ds.Sep {
			sepRune = r
			break
		}
	}

	cr := csv.NewReader(io.LimitReader(strings.NewReader(raw), int64(maxBytes)))
	cr.Comma = sepRune
	cr.FieldsPerRecord = -1
	cr.LazyQuotes = true

	hasHeader := ds.Header == nil || *ds.Header
	var headers []string
	if len(ds.Columns) > 0 {
		headers = append([]string(nil), ds.Columns...)
		if len(headers) > MaxDelimitedCols {
			headers = headers[:MaxDelimitedCols]
		}
		if hasHeader {
			_, _ = cr.Read()
		}
	} else if hasHeader {
		hdrRec, err := cr.Read()
		if err != nil {
			return nil, false
		}
		colCap := minInt(len(hdrRec), MaxDelimitedCols)
		headers = make([]string, colCap)
		for i := 0; i < colCap; i++ {
			h := strings.TrimSpace(hdrRec[i])
			if h == "" {
				h = "col" + strconv.Itoa(i)
			}
			headers[i] = h
		}
	}

	rows := make([]any, 0, 32)
	for len(rows) < maxRows {
		rec, err := cr.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			// Stop cleanly on truncated final line if we already read valid rows; fail closed on completely broken CSV.
			if len(rows) > 0 {
				break
			}
			return nil, false
		}
		colCap := minInt(len(rec), MaxDelimitedCols)
		hasNonEmpty := false
		rowMap := make(map[string]any, colCap)
		for i := 0; i < colCap; i++ {
			v := strings.TrimSpace(rec[i])
			if v != "" {
				hasNonEmpty = true
			}
			key := ""
			if i < len(headers) && headers[i] != "" {
				key = headers[i]
			} else {
				key = "col" + strconv.Itoa(i)
			}
			rowMap[key] = v
		}
		if hasNonEmpty {
			rows = append(rows, rowMap)
		}
	}
	if len(rows) == 0 && len(headers) == 0 {
		return nil, false
	}

	into := ds.IntoField
	if into == "" {
		into = "rows"
	}
	hdrAny := make([]any, len(headers))
	for i, h := range headers {
		hdrAny[i] = h
	}
	rootObj := map[string]any{
		into:       rows,
		"headers":  hdrAny,
		"rowCount": len(rows),
	}
	return &stage1Result{rootObj: rootObj}, true
}

// ── Plain Text / YAML Frontmatter / Code-by-Path Source Reader ──────────────────────────────────

func isLikelyHTMLSoft404(s string) bool {
	trimmed := strings.TrimLeft(s, " \t\r\n")
	if trimmed == "" {
		return true
	}
	prefix := trimmed
	if len(prefix) > 64 {
		prefix = prefix[:64]
	}
	lower := asciiLowerString(prefix)
	return strings.HasPrefix(lower, "<!doctype html") || strings.HasPrefix(lower, "<html")
}

func readTextSource(input Input, spec *TextSourceSpec, emit EmitSpec, hooks *SanitizerHooks) (*stage1Result, bool) {
	var ts TextSourceSpec
	if spec != nil {
		ts = *spec
	}
	rawBody := strings.TrimPrefix(input.Body, "\ufeff")
	if len(rawBody) > MaxHTMLBytes {
		rawBody = truncateUTF8BytesSafe(rawBody, MaxHTMLBytes)
	}
	if (ts.RejectHTMLSoft404 == nil || *ts.RejectHTMLSoft404) && isLikelyHTMLSoft404(rawBody) {
		return nil, false
	}
	fallbackTitle := strings.TrimSpace(expandPlainTemplate(emit.TitleTemplate, func(k string) string { return input.Params[k] }))
	safeHeadingTitle := escapeMarkdownBrackets(sanitizeMetaField(fallbackTitle, hooks))
	cleanRaw := stripInvisibleSmugglingChars(rawBody)
	// Markdown bodies may opt in to a blank line before paragraph-interrupting fences; code bodies never change.
	mdRaw := cleanRaw
	if ts.BlankLineBeforeFences {
		mdRaw = normalizeBlankLineBeforeFences(cleanRaw)
	}

	switch ts.Mode {
	case "yaml_frontmatter_card":
		card := formatYAMLFrontmatterCard(mdRaw, fallbackTitle, hooks)
		if card == nil || strings.TrimSpace(card.Markdown) == "" {
			return nil, false
		}
		return &stage1Result{rootObj: map[string]any{}, directDoc: card}, true

	case "code_or_markdown_by_path":
		filePath := input.Params[ts.PathParam]
		lang, isMd := detectFenceLang(filePath)
		if isMd {
			card := formatYAMLFrontmatterCard(mdRaw, fallbackTitle, hooks)
			if card == nil || strings.TrimSpace(card.Markdown) == "" {
				return nil, false
			}
			return &stage1Result{rootObj: map[string]any{}, directDoc: card}, true
		}
		return &stage1Result{
			rootObj: map[string]any{},
			directDoc: &Document{
				Title:    fallbackTitle,
				Markdown: fmt.Sprintf("# %s\n\n%s", safeHeadingTitle, safeCodeFence(cleanRaw, lang)),
			},
		}, true

	default:
		sanitized := sanitizeMarkdownBody(mdRaw, hooks)
		trimmed := strings.TrimSpace(sanitized)
		if trimmed == "" {
			return nil, false
		}
		md := trimmed
		if safeHeadingTitle != "" && !strings.HasPrefix(trimmed, "# ") {
			md = "# " + safeHeadingTitle + "\n\n" + trimmed
		}
		return &stage1Result{
			rootObj: map[string]any{},
			directDoc: &Document{
				Title:    fallbackTitle,
				Markdown: md,
			},
		}, true
	}
}

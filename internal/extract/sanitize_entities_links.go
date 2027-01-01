package extract

// This file decodes HTML5 and URI character entities, resolves relative Markdown links, images,
// and autolinks against a page's base URL, and neutralizes unsafe link schemes (`javascript:`,
// `vbscript:`, `data:`, `file:`, `blob:`). It works alongside `sanitize.go`, `sanitize_fences.go`,
// `sanitize_inline_html.go`, and `sanitize_slice.go` in the Markdown output sanitizer. Nested
// percent-encoding, character entities, and zero-width characters are peeled in bounded linear
// passes so obfuscated script URLs cannot slip into rendered Markdown.

import (
	"html"
	"net/url"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

var uriNamedEntities = map[string]string{
	"amp":                   "&",
	"lt":                    "<",
	"gt":                    ">",
	"quot":                  "\"",
	"apos":                  "'",
	"nbsp":                  " ",
	"nonbreakingspace":      " ",
	"ensp":                  " ",
	"emsp":                  " ",
	"thinsp":                " ",
	"hairsp":                " ",
	"colon":                 ":",
	"tab":                   "\t",
	"newline":               "\n",
	"lpar":                  "(",
	"rpar":                  ")",
	"sol":                   "/",
	"bsol":                  "\\",
	"semi":                  ";",
	"equals":                "=",
	"num":                   "#",
	"quest":                 "?",
	"excl":                  "!",
	"commat":                "@",
	"lsqb":                  "[",
	"rsqb":                  "]",
	"grave":                 "`",
	"shy":                   "",
	"zwj":                   "",
	"zwnj":                  "",
	"lrm":                   "",
	"rlm":                   "",
	"alm":                   "",
	"wj":                    "",
	"wordjoiner":            "",
	"nobreak":               "",
	"af":                    "",
	"applyfunction":         "",
	"it":                    "",
	"invisibletimes":        "",
	"ic":                    "",
	"invisiblecomma":        "",
	"zerowidthspace":        "",
	"negativethinspace":     "",
	"negativeverythinspace": "",
	"negativemediumspace":   "",
	"negativethickspace":    "",
}

var markdownNamedEntities = map[string]string{
	"amp":                   "&",
	"lt":                    "<",
	"gt":                    ">",
	"quot":                  "\"",
	"apos":                  "'",
	"nbsp":                  " ",
	"rsquo":                 "\u2019",
	"lsquo":                 "\u2018",
	"rdquo":                 "\u201d",
	"ldquo":                 "\u201c",
	"ndash":                 "\u2013",
	"mdash":                 "\u2014",
	"hellip":                "\u2026",
	"bull":                  "\u2022",
	"middot":                "\u00b7",
	"copy":                  "\u00a9",
	"reg":                   "\u00ae",
	"trade":                 "\u2122",
	"deg":                   "\u00b0",
	"plusmn":                "\u00b1",
	"times":                 "\u00d7",
	"divide":                "\u00f7",
	"frac12":                "\u00bd",
	"frac14":                "\u00bc",
	"frac34":                "\u00be",
	"rarr":                  "\u2192",
	"larr":                  "\u2190",
	"uarr":                  "\u2191",
	"darr":                  "\u2193",
	"harr":                  "\u2194",
	"laquo":                 "\u00ab",
	"raquo":                 "\u00bb",
	"lsaquo":                "\u2039",
	"rsaquo":                "\u203a",
	"ensp":                  " ",
	"emsp":                  " ",
	"thinsp":                " ",
	"euro":                  "\u20ac",
	"pound":                 "\u00a3",
	"yen":                   "\u00a5",
	"cent":                  "\u00a2",
	"sect":                  "\u00a7",
	"para":                  "\u00b6",
	"dagger":                "\u2020",
	"Dagger":                "\u2021",
	"permil":                "\u2030",
	"prime":                 "\u2032",
	"Prime":                 "\u2033",
	"shy":                   "",
	"zwj":                   "",
	"zwnj":                  "",
	"lrm":                   "",
	"rlm":                   "",
	"alm":                   "",
	"wj":                    "",
	"wordjoiner":            "",
	"nobreak":               "",
	"af":                    "",
	"applyfunction":         "",
	"it":                    "",
	"invisibletimes":        "",
	"ic":                    "",
	"invisiblecomma":        "",
	"zerowidthspace":        "",
	"negativethinspace":     "",
	"negativeverythinspace": "",
	"negativemediumspace":   "",
	"negativethickspace":    "",
	"colon":                 ":",
	"tab":                   "\t",
	"newline":               "\n",
	"lpar":                  "(",
	"rpar":                  ")",
	"sol":                   "/",
	"bsol":                  "\\",
	"semi":                  ";",
	"equals":                "=",
	"num":                   "#",
	"quest":                 "?",
	"excl":                  "!",
	"commat":                "@",
	"lsqb":                  "[",
	"rsqb":                  "]",
	"grave":                 "`",
}

// lookupHTML5NamedEntityNonASCIIGo resolves a named reference `&name;` against the full HTML5
// named-character-reference set (via `html.UnescapeString`) when the curated `markdownNamedEntities`
// table misses, e.g. `&Eacute;` -> `É` or `&ccedil;` -> `ç`. Only results made entirely of non-ASCII,
// non-control, non-format runes are accepted: anything that would decode to ASCII (markup or Markdown
// syntax such as `&nvlt;`, `&lowbar;`, `&lbrack;`, or a legacy prefix match like `&notit;`) or to an
// invisible format character stays literal, so downstream `<` / bracket escaping guarantees are unchanged.
func lookupHTML5NamedEntityNonASCII(name string) (string, bool) {
	if name == "" || len(name) > 32 {
		return "", false
	}
	ref := "&" + name + ";"
	dec := html.UnescapeString(ref)
	if dec == "" || dec == ref {
		return "", false
	}
	for _, r := range dec {
		if r < 0x80 || r == utf8.RuneError || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return "", false
		}
	}
	return dec, true
}

func isIgnorableURIRune(r rune) bool {
	if r <= 0x20 || (r >= 0x7F && r <= 0x9F) {
		return true
	}
	switch {
	case r == 0x00A0, r == 0x00AD, r == 0x061C, r == 0x1680, r == 0x180E, r == 0x205F, r == 0x3000, r == 0xFEFF:
		return true
	case r >= 0x2000 && r <= 0x200F:
		return true
	case r >= 0x2028 && r <= 0x202F:
		return true
	case r >= 0x2060 && r <= 0x206F:
		return true
	case r >= 0xE0000 && r <= 0xE01EF:
		return true
	default:
		return false
	}
}

func collapseAmpEntityChains(s string) string {
	if strings.IndexByte(s, '&') < 0 {
		return s
	}
	var sb strings.Builder
	hasChanges := false
	lastCopy := 0
	i := 0
	n := len(s)
	for i < n {
		rel := strings.IndexByte(s[i:], '&')
		if rel < 0 {
			break
		}
		ampIdx := i + rel
		p := ampIdx
		bestP := -1
		if amt := matchAmpEntityPrefixLen(s[p:]); amt > 0 {
			p += amt
			if p < n && looksLikeEntityBodyAfterAmp(s[p:]) {
				bestP = p
			}
			for p < n {
				cont := matchAmpEntityContinuationLen(s[p:])
				if cont <= 0 {
					break
				}
				p += cont
				if p < n && looksLikeEntityBodyAfterAmp(s[p:]) {
					bestP = p
				}
			}
		}
		if bestP > 0 {
			if !hasChanges {
				sb.Grow(n)
				hasChanges = true
			}
			sb.WriteString(s[lastCopy:ampIdx])
			sb.WriteByte('&')
			lastCopy = bestP
			i = bestP
			continue
		}
		i = ampIdx + 1
	}
	if !hasChanges {
		return s
	}
	sb.WriteString(s[lastCopy:])
	return sb.String()
}

func matchAmpEntityContinuationLen(s string) int {
	if len(s) >= 4 && asciiLowerExtractString(s[:4]) == "amp;" {
		return 4
	}
	if len(s) >= 4 && s[0] == '#' {
		q := 1
		isHex := false
		if q < len(s) && (s[q] == 'x' || s[q] == 'X') {
			isHex = true
			q++
		}
		for q < len(s) && s[q] == '0' {
			q++
		}
		if isHex {
			if q+2 <= len(s) && s[q] == '2' && s[q+1] == '6' {
				q += 2
				if q < len(s) && s[q] == ';' {
					return q + 1
				}
				if q < len(s) && s[q] == '#' {
					return q
				}
			}
		} else {
			if q+2 <= len(s) && s[q] == '3' && s[q+1] == '8' {
				q += 2
				if q < len(s) && s[q] == ';' {
					return q + 1
				}
				if q < len(s) && s[q] == '#' {
					return q
				}
			}
		}
	}
	return 0
}

func matchAmpEntityPrefixLen(s string) int {
	if len(s) >= 5 && asciiLowerExtractString(s[:5]) == "&amp;" {
		return 5
	}
	if len(s) >= 3 && s[0] == '&' && s[1] == '#' {
		q := 2
		isHex := false
		if q < len(s) && (s[q] == 'x' || s[q] == 'X') {
			isHex = true
			q++
		}
		for q < len(s) && s[q] == '0' {
			q++
		}
		if isHex {
			if q+2 <= len(s) && s[q] == '2' && s[q+1] == '6' {
				q += 2
				if q < len(s) && s[q] == ';' {
					q++
				}
				return q
			}
		} else {
			if q+2 <= len(s) && s[q] == '3' && s[q+1] == '8' {
				q += 2
				if q < len(s) && s[q] == ';' {
					q++
				}
				return q
			}
		}
	}
	return 0
}

func looksLikeEntityBodyAfterAmp(s string) bool {
	if len(s) < 2 {
		return false
	}
	if s[0] == '#' {
		if s[1] >= '0' && s[1] <= '9' {
			return true
		}
		if (s[1] == 'x' || s[1] == 'X') && len(s) >= 3 {
			c := s[2]
			return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
		}
		return false
	}
	if (s[0] >= 'a' && s[0] <= 'z') || (s[0] >= 'A' && s[0] <= 'Z') {
		p := 1
		for p < len(s) && p <= 20 && isASCIIAlnumExtract(s[p]) {
			p++
		}
		return p >= 2 && p < len(s) && s[p] == ';'
	}
	return false
}

func decodeURIEntitiesLinear(raw string) string {
	if strings.IndexByte(raw, '&') < 0 {
		return raw
	}
	cur := collapseAmpEntityChains(raw)
	for pass := 0; pass < 2 && strings.IndexByte(cur, '&') >= 0; pass++ {
		next := decodeURIEntitiesSinglePass(cur)
		if next == cur {
			break
		}
		cur = next
	}
	return cur
}

func decodeURIEntitiesSinglePass(s string) string {
	var sb strings.Builder
	sb.Grow(len(s))
	i := 0
	n := len(s)
	for i < n {
		if s[i] != '&' || i+2 >= n {
			sb.WriteByte(s[i])
			i++
			continue
		}
		if s[i+1] == '#' {
			p := i + 2
			isHex := false
			if p < n && (s[p] == 'x' || s[p] == 'X') {
				isHex = true
				p++
			}
			for p < n && s[p] == '0' {
				p++
			}
			dStart := p
			maxDigits := 10
			if isHex {
				maxDigits = 8
			}
			for p < n && p-dStart < maxDigits {
				c := s[p]
				if isHex {
					if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
						break
					}
				} else if c < '0' || c > '9' {
					break
				}
				p++
			}
			if p > i+2 && (p > dStart || (p > 0 && s[p-1] == '0')) {
				digits := s[dStart:p]
				if digits == "" {
					digits = "0"
				}
				if p < n && s[p] == ';' {
					p++
				}
				base := 10
				if isHex {
					base = 16
				}
				if cp, err := strconv.ParseUint(digits, base, 32); err == nil && cp <= 0x10FFFF {
					if cp > 0 {
						sb.WriteRune(rune(cp))
					}
					i = p
					continue
				}
			}
		} else if (s[i+1] >= 'a' && s[i+1] <= 'z') || (s[i+1] >= 'A' && s[i+1] <= 'Z') {
			p := i + 2
			for p < n && p-(i+1) <= 20 && isASCIIAlnumExtract(s[p]) {
				p++
			}
			if p < n && s[p] == ';' {
				name := asciiLowerExtractString(s[i+1 : p])
				if mapped, ok := uriNamedEntities[name]; ok {
					sb.WriteString(mapped)
					i = p + 1
					continue
				}
			}
		}
		sb.WriteByte(s[i])
		i++
	}
	return sb.String()
}

// isDisallowedMarkdownLinkDestinationGo enforces the strict URI scheme allowlist:
// ONLY `https://...`, `http://...`, `mailto:...`, single-slash `/...` (never `//` or `/\`), `./...`, `../...`,
// `#...`, `?...`, or clean relative paths with zero `:` and zero unparsed `&entity` before `/`, `?`, `#`.
func isDisallowedMarkdownLinkDestination(rawHref string) bool {
	if rawHref == "" {
		return false
	}
	if len(rawHref) > 8192 {
		return true
	}
	// Zero-allocation fast path for clean printable ASCII schemes (`javascript:`, `data:`, `vbscript:`, `https://`, `http://`).
	if strings.IndexByte(rawHref, '&') < 0 && strings.IndexByte(rawHref, '\\') < 0 {
		cleanASCII := true
		for i := 0; i < len(rawHref) && i < 32; i++ {
			if rawHref[i] <= 0x20 || rawHref[i] >= 0x7f || rawHref[i] == '(' || rawHref[i] == '<' {
				cleanASCII = false
				break
			}
		}
		if cleanASCII {
			if len(rawHref) >= 11 && strings.EqualFold(rawHref[:11], "javascript:") {
				return true
			}
			if len(rawHref) >= 5 && strings.EqualFold(rawHref[:5], "data:") {
				return true
			}
			if len(rawHref) >= 9 && strings.EqualFold(rawHref[:9], "vbscript:") {
				return true
			}
			if len(rawHref) >= 5 && (strings.EqualFold(rawHref[:5], "file:") || strings.EqualFold(rawHref[:5], "blob:")) {
				return true
			}
		}
	}
	unescaped := rawHref
	if strings.IndexByte(unescaped, '\\') >= 0 {
		var sb strings.Builder
		sb.Grow(len(unescaped))
		for i := 0; i < len(unescaped); i++ {
			if unescaped[i] == '\\' && i+1 < len(unescaped) && isASCIIPunctByte(unescaped[i+1]) {
				sb.WriteByte(unescaped[i+1])
				i++
			} else {
				sb.WriteByte(unescaped[i])
			}
		}
		unescaped = sb.String()
	}
	decoded := decodeURIEntitiesLinear(unescaped)
	var cleanBuf strings.Builder
	cleanBuf.Grow(minInt(len(decoded), 264))
	sawDelimOrColon := false
	for _, r := range decoded {
		if isIgnorableURIRune(r) {
			continue
		}
		if r == '/' || r == '?' || r == '#' || r == ':' {
			sawDelimOrColon = true
		}
		cleanBuf.WriteRune(r)
		if cleanBuf.Len() >= 256 && sawDelimOrColon {
			break
		}
		if cleanBuf.Len() > 4096 {
			return true
		}
	}
	clean := cleanBuf.String()
	start := 0
	for start < len(clean) && (clean[start] == '(' || clean[start] == '<') {
		start++
	}
	if start > 0 {
		clean = clean[start:]
	}
	if clean == "" {
		return false
	}

	if clean[0] == '/' {
		return len(clean) > 1 && (clean[1] == '/' || clean[1] == '\\')
	}
	if clean[0] == '#' || clean[0] == '?' {
		return false
	}
	if strings.HasPrefix(clean, "./") || strings.HasPrefix(clean, "../") {
		return false
	}

	firstDelim := len(clean)
	colonIdx := -1
	for i := 0; i < len(clean); i++ {
		c := clean[i]
		if c == '/' || c == '?' || c == '#' {
			firstDelim = i
			break
		}
		if c == ':' && colonIdx < 0 {
			colonIdx = i
		}
	}
	beforeDelim := clean[:firstDelim]
	if colonIdx >= 0 && colonIdx < firstDelim {
		scheme := asciiLowerExtractString(clean[:colonIdx])
		switch scheme {
		case "https", "http":
			return !(strings.HasPrefix(clean[colonIdx:], "://") && len(clean) > colonIdx+3)
		case "mailto":
			return len(clean) <= colonIdx+1
		default:
			return true
		}
	}

	if ampIdx := strings.IndexByte(beforeDelim, '&'); ampIdx >= 0 && ampIdx+1 < len(beforeDelim) {
		after := beforeDelim[ampIdx+1]
		if after == '#' || (after >= 'A' && after <= 'Z') || (after >= 'a' && after <= 'z') {
			return true
		}
	}
	return false
}

func skipOptionalMdContinuationPrefix(s string, nlPos int) int {
	p := nlPos + 1
	steps := 0
	for p < len(s) && steps < 64 {
		c := s[p]
		if c == ' ' || c == '\t' || c == '>' {
			p++
			steps++
			continue
		}
		break
	}
	if p < len(s) {
		c := s[p]
		if (c == '-' || c == '*' || c == '+') && p+1 < len(s) && (s[p+1] == ' ' || s[p+1] == '\t') {
			p++
			sp := 0
			for p < len(s) && sp < 8 && (s[p] == ' ' || s[p] == '\t') {
				p++
				sp++
			}
		} else if c >= '0' && c <= '9' {
			d := p
			for d < len(s) && d-p < 9 && s[d] >= '0' && s[d] <= '9' {
				d++
			}
			if d > p && d+1 < len(s) && (s[d] == '.' || s[d] == ')') && (s[d+1] == ' ' || s[d+1] == '\t') {
				p = d + 1
				sp := 0
				for p < len(s) && sp < 8 && (s[p] == ' ' || s[p] == '\t') {
					p++
					sp++
				}
			}
		}
	}
	return p
}

func consumeOptionalMdTitle(s string, pos int) int {
	ws := pos
	for ws < len(s) && isASCIIWhitespaceByte(s[ws]) {
		ws++
	}
	if ws > pos && ws < len(s) && (s[ws] == '"' || s[ws] == '\'') {
		q := s[ws]
		lim := minInt(len(s), ws+512)
		for p := ws + 1; p < lim; p++ {
			if s[p] == '\\' {
				p++
				continue
			}
			if s[p] == q {
				after := p + 1
				for after < len(s) && isASCIIWhitespaceByte(s[after]) {
					after++
				}
				return after
			}
		}
	}
	return ws
}

func scanDestinationTokenEndAndCheckUnsafe(s string, destStart int, isInlineParen bool) (unsafe bool, tokenEnd int, closeParenPos int) {
	n := len(s)
	if destStart >= n {
		return false, destStart, -1
	}
	if s[destStart] == '<' {
		p := destStart + 1
		for p < n {
			c := s[p]
			if c == '\\' && p+1 < n {
				p += 2
				continue
			}
			if c == '>' {
				inner := s[destStart+1 : p]
				if !isDisallowedMarkdownLinkDestination(inner) {
					return false, p + 1, -1
				}
				afterTitle := consumeOptionalMdTitle(s, p+1)
				cp := -1
				if isInlineParen && afterTitle < n && s[afterTitle] == ')' {
					cp = afterTitle
				}
				tEnd := p + 1
				if cp >= 0 {
					tEnd = cp
				}
				return true, tEnd, cp
			}
			if c == '<' || c == '\n' || c == '\r' {
				break
			}
			p++
		}
		fallbackEnd := destStart + 1
		for fallbackEnd < n {
			fc := s[fallbackEnd]
			if isASCIIWhitespaceByte(fc) || fc == ')' {
				break
			}
			if fc == ']' && fallbackEnd+1 < n && s[fallbackEnd+1] == '(' {
				break
			}
			if fc == '[' && fallbackEnd > destStart+1 {
				win := s[fallbackEnd+1 : minInt(n, fallbackEnd+258)]
				if strings.Contains(win, "](") {
					break
				}
			}
			fallbackEnd++
		}
		if isDisallowedMarkdownLinkDestination(s[destStart+1 : fallbackEnd]) {
			cp := -1
			if isInlineParen && fallbackEnd < n && s[fallbackEnd] == ')' {
				cp = fallbackEnd
			}
			return true, fallbackEnd, cp
		}
		return false, fallbackEnd, -1
	}

	// Fast O(1) first-byte rejection on `](](](...` so `strings.Repeat("](", 3_500_000) + ":"` runs in <15ms
	firstByte := s[destStart]
	if firstByte == ']' || firstByte == '[' || firstByte == ')' || firstByte == '`' {
		return false, destStart, -1
	}

	p := destStart
	depth := 0
	for p < n {
		c := s[p]
		if c > 0x20 && c != '\\' && c != ']' && c != '[' && c != '(' && c != ')' {
			rel := strings.IndexAny(s[p+1:], " \t\r\n\\][()")
			if rel < 0 {
				p = n
				break
			}
			p += 1 + rel
			continue
		}
		if c == '\\' && p+1 < n {
			p += 2
			continue
		}
		if isASCIIWhitespaceByte(c) {
			break
		}
		if c == ']' && p+1 < n && (s[p+1] == '(' || s[p+1] == ':') {
			break
		}
		if c == '[' && p > destStart {
			win := s[p:minInt(n, p+258)]
			if bp := strings.Index(win[1:], "]("); bp >= 0 && strings.IndexByte(win[:1+bp], '\n') < 0 {
				break
			}
		}
		if c == '(' {
			depth++
			if depth > 8 {
				break
			}
		} else if c == ')' {
			if !isInlineParen && depth == 0 {
				p++
				continue
			}
			if depth == 0 {
				break
			}
			depth--
		}
		p++
	}
	if p <= destStart {
		return false, destStart, -1
	}
	if !isDisallowedMarkdownLinkDestination(s[destStart:p]) {
		return false, p, -1
	}
	afterTitle := p
	if isInlineParen {
		afterTitle = consumeOptionalMdTitle(s, p)
	}
	cp := -1
	if isInlineParen && afterTitle < n && s[afterTitle] == ')' {
		cp = afterTitle
	}
	tEnd := p
	if cp >= 0 {
		tEnd = cp
	}
	return true, tEnd, cp
}

func isASCIIAlphaExtract(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}

func isHostLabelByteExtract(b byte) bool {
	return isASCIIAlnumExtract(b) || b == '-' || b >= 0x80
}

func escapeBareProtocolRelativeUrlsLinear(prose string) string {
	rel := strings.Index(prose, "//")
	if rel < 0 {
		return prose
	}
	n := len(prose)
	var sb strings.Builder
	last := 0
	changed := false
	idx := rel

	for idx >= 0 && idx < n {
		if idx >= 2 && prose[idx-1] == ':' && isASCIIAlphaExtract(prose[idx-2]) {
			nx := strings.Index(prose[idx+2:], "//")
			if nx < 0 {
				break
			}
			idx = idx + 2 + nx
			continue
		}
		if idx >= 1 {
			prev := prose[idx-1]
			if prev == '/' || prev == '\\' || prev == '_' || prev >= 0x80 || isASCIIAlnumExtract(prev) {
				nx := strings.Index(prose[idx+2:], "//")
				if nx < 0 {
					break
				}
				idx = idx + 2 + nx
				continue
			}
		}
		hostStart := idx + 2
		if hostStart < n {
			firstByte := prose[hostStart]
			matchedEnd := -1

			if firstByte == '[' {
				ipv6Limit := minInt(n, hostStart+64)
				for q := hostStart + 1; q < ipv6Limit; q++ {
					qc := prose[q]
					if qc == ']' && q > hostStart+1 {
						matchedEnd = q + 1
						break
					}
					if !((qc >= '0' && qc <= '9') || (qc >= 'A' && qc <= 'F') || (qc >= 'a' && qc <= 'f') || qc == ':' || qc == '.') {
						break
					}
				}
			} else if firstByte != '-' && isHostLabelByteExtract(firstByte) {
				if hostStart+9 <= n &&
					asciiLowerExtractString(prose[hostStart:hostStart+9]) == "localhost" &&
					(hostStart+9 == n || !isHostLabelByteExtract(prose[hostStart+9])) {
					matchedEnd = hostStart + 9
				} else {
					p := hostStart
					limit := minInt(n, hostStart+253)
					sawValidDot := false
					validLabels := true
					lastValidMultiEnd := -1
					for p < limit {
						hc := prose[p]
						if isHostLabelByteExtract(hc) {
							if sawValidDot && hc != '-' {
								lastValidMultiEnd = p + 1
							}
							p++
							continue
						}
						if hc == '.' {
							if p == hostStart || prose[p-1] == '.' || prose[p-1] == '-' {
								validLabels = false
								break
							}
							if p+1 >= limit || prose[p+1] == '-' || !isHostLabelByteExtract(prose[p+1]) {
								break
							}
							sawValidDot = true
							p++
							continue
						}
						break
					}
					if validLabels && sawValidDot {
						if prose[p-1] != '-' {
							matchedEnd = p
						} else if lastValidMultiEnd > hostStart {
							matchedEnd = lastValidMultiEnd
						}
					}
				}
			}

			if matchedEnd > hostStart {
				if !changed && sb.Cap() == 0 {
					sb.Grow(n + 8)
				}
				sb.WriteString(prose[last:idx])
				sb.WriteByte('\\')
				last = idx
				changed = true
				nx := strings.Index(prose[matchedEnd:], "//")
				if nx < 0 {
					break
				}
				idx = matchedEnd + nx
				continue
			}
		}
		nx := strings.Index(prose[idx+2:], "//")
		if nx < 0 {
			break
		}
		idx = idx + 2 + nx
	}

	if !changed {
		return prose
	}
	sb.WriteString(prose[last:])
	return sb.String()
}

func neutralizeAllUnsafeMarkdownLinksLinear(prose string) string {
	if prose == "" {
		return prose
	}
	hasInline := strings.Contains(prose, "](")
	hasRef := strings.Contains(prose, "]:")
	hasDoubleSlash := strings.Contains(prose, "//")
	if !hasInline && !hasRef {
		if hasDoubleSlash {
			return escapeBareProtocolRelativeUrlsLinear(prose)
		}
		return prose
	}
	if strings.IndexByte(prose, ':') < 0 && strings.IndexByte(prose, '&') < 0 &&
		strings.IndexByte(prose, '\\') < 0 && !hasDoubleSlash {
		return prose
	}

	var out strings.Builder
	last := 0
	i := 0
	n := len(prose)
	for i < n-1 {
		rel := strings.IndexByte(prose[i:], ']')
		if rel < 0 {
			break
		}
		i += rel
		if i >= n-1 {
			break
		}
		for i+128 <= n && prose[i:i+128] == "](](](](](](](](](](](](](](](](](](](](](](](](](](](](](](](](" {
			i += 126
		}
		for i+32 <= n && prose[i:i+32] == "](](](](](](](](](](](](](](](](" {
			i += 30
		}
		if i >= n-1 {
			break
		}
		if !isBackslashEscapedAt(prose, i) {
			nx := prose[i+1]
			if nx == '(' {
				if i+2 < n {
					fb := prose[i+2]
					if fb == ']' || fb == '[' || fb == ')' || fb == '`' {
						i += 2
						continue
					}
				}
				k := i + 2
				for k < n && isASCIIWhitespaceByte(prose[k]) {
					if prose[k] == '\n' {
						k = skipOptionalMdContinuationPrefix(prose, k)
						continue
					}
					k++
				}
				unsafe, tokEnd, closeParen := scanDestinationTokenEndAndCheckUnsafe(prose, k, true)
				if unsafe {
					if last == 0 {
						out.Grow(len(prose) + 8)
					}
					bangPos := -1
					searchFloor := last
					if i-1005 > searchFloor {
						searchFloor = i - 1005
					}
					for b := i - 1; b >= searchFloor; b-- {
						if prose[b] == '[' && !isBackslashEscapedAt(prose, b) {
							if b > last && prose[b-1] == '!' && !isBackslashEscapedAt(prose, b-1) {
								bangPos = b - 1
							}
							break
						}
					}
					if bangPos >= last {
						out.WriteString(prose[last:bangPos])
						out.WriteString(prose[bangPos+1 : i+2])
						out.WriteString("#)")
					} else {
						out.WriteString(prose[last : i+2])
						out.WriteString("#)")
					}
					if closeParen >= 0 {
						i = closeParen + 1
					} else {
						i = tokEnd
					}
					last = i
					continue
				}
			} else if nx == ':' {
				k := i + 2
				for k < n && (prose[k] == ' ' || prose[k] == '\t' || prose[k] == '\r') {
					k++
				}
				if k < n && prose[k] == '\n' {
					k = skipOptionalMdContinuationPrefix(prose, k)
				}
				unsafe, tokEnd, _ := scanDestinationTokenEndAndCheckUnsafe(prose, k, false)
				if unsafe {
					if last == 0 {
						out.Grow(len(prose) + 8)
					}
					out.WriteString(prose[last : i+1])
					out.WriteString(": #")
					i = tokEnd
					last = i
					continue
				}
			}
		}
		i++
	}
	res := prose
	if last > 0 {
		out.WriteString(prose[last:])
		res = out.String()
	}
	if strings.Contains(res, "//") {
		return escapeBareProtocolRelativeUrlsLinear(res)
	}
	return res
}

func isVerifiedPdfPageMarkerLine(trimmed string) bool {
	if !strings.HasPrefix(trimmed, "<!-- ") || !strings.HasSuffix(trimmed, " -->") {
		return false
	}
	inner := trimmed[5 : len(trimmed)-4]
	var digits string
	if strings.HasPrefix(inner, "page ") {
		digits = inner[5:]
	} else if strings.HasPrefix(inner, "pdf-page: ") {
		digits = inner[10:]
	} else {
		return false
	}
	if len(digits) < 1 || len(digits) > 6 {
		return false
	}
	for i := 0; i < len(digits); i++ {
		if digits[i] < '0' || digits[i] > '9' {
			return false
		}
	}
	return true
}

func replaceAllLtFast(s string) string {
	ltCount := strings.Count(s, "<")
	if ltCount == 0 {
		return s
	}
	const lt16 = "&lt;&lt;&lt;&lt;&lt;&lt;&lt;&lt;&lt;&lt;&lt;&lt;&lt;&lt;&lt;&lt;" // 16 * "&lt;" = 64 bytes
	buf := make([]byte, len(s)+ltCount*3)
	w := 0
	i := 0
	n := len(s)
	for i < n {
		rel := strings.IndexByte(s[i:], '<')
		if rel < 0 {
			w += copy(buf[w:], s[i:])
			break
		}
		if rel > 0 {
			w += copy(buf[w:], s[i:i+rel])
			i += rel
		}
		// Coalesce consecutive '<' runs in 16x chunks to minimize race-detector write barriers on dense '<' inputs.
		runEnd := i + 1
		for runEnd < n && s[runEnd] == '<' {
			runEnd++
		}
		rem := runEnd - i
		for rem >= 16 {
			w += copy(buf[w:], lt16)
			rem -= 16
		}
		for rem > 0 {
			w += copy(buf[w:], "&lt;")
			rem--
		}
		i = runEnd
	}
	return string(buf[:w])
}

func escapeAllResidualLtInProseLinear(prose string, allowPdfPageMarkers bool) string {
	if prose == "" || strings.IndexByte(prose, '<') < 0 {
		return prose
	}
	if !allowPdfPageMarkers {
		return replaceAllLtFast(prose)
	}
	lines := strings.Split(prose, "\n")
	changed := false
	for i, line := range lines {
		if strings.IndexByte(line, '<') < 0 {
			continue
		}
		if isVerifiedPdfPageMarkerLine(trimASCIIWhitespaceLinear(line)) {
			continue
		}
		lines[i] = replaceAllLtFast(line)
		changed = true
	}
	if !changed {
		return prose
	}
	return strings.Join(lines, "\n")
}

// escapeResidualLtPreservingCodeSpansLinear escapes every `<` outside balanced single-line CommonMark
// backtick code spans, pairing backtick runs across the entire paragraph (CommonMark §6.1) in O(N) time
// and failing closed (escaping `<` to `&lt;`) on any cross-line span, blockquote, comment, fence marker,
// table-pipe split, or unbalanced run.
func escapeResidualLtPreservingCodeSpansLinear(prose string, allowPdfPageMarkers bool) string {
	if prose == "" || strings.IndexByte(prose, '<') < 0 {
		return prose
	}
	if strings.IndexByte(prose, '`') < 0 {
		return escapeAllResidualLtInProseLinear(prose, allowPdfPageMarkers)
	}
	var out strings.Builder
	out.Grow(len(prose) + 16)
	pos := 0
	n := len(prose)
	for pos < n {
		paraEnd := n
		sepEnd := n
		for i := pos; i < n; i++ {
			if prose[i] != '\n' {
				continue
			}
			j := i + 1
			for j < n && (prose[j] == ' ' || prose[j] == '\t') {
				j++
			}
			if j < n && prose[j] == '\n' {
				paraEnd = i
				sepEnd = j + 1
				break
			}
		}
		out.WriteString(escapeParagraphLtPreservingCodeSpans(prose[pos:paraEnd], allowPdfPageMarkers))
		if sepEnd > paraEnd {
			out.WriteString(prose[paraEnd:sepEnd])
		}
		pos = sepEnd
	}
	return out.String()
}

func isParagraphAmbiguousForCodeSpans(para string) bool {
	if strings.Contains(para, "<!--") || strings.Contains(para, "```") || strings.Contains(para, "~~~") {
		return true
	}
	lineStart := 0
	for lineStart <= len(para) {
		rel := strings.IndexByte(para[lineStart:], '\n')
		lineEnd := len(para)
		if rel >= 0 {
			lineEnd = lineStart + rel
		}
		trimmed := strings.TrimLeft(para[lineStart:lineEnd], " \t")
		if strings.HasPrefix(trimmed, ">") {
			return true
		}
		if rel < 0 {
			break
		}
		lineStart = lineEnd + 1
	}
	return false
}

func lineIsPipeTableAt(para string, start, end int) bool {
	ls := strings.LastIndexByte(para[:start], '\n') + 1
	le := len(para)
	if rel := strings.IndexByte(para[end:], '\n'); rel >= 0 {
		le = end + rel
	}
	trimmed := strings.TrimSpace(para[ls:le])
	return strings.HasPrefix(trimmed, "|") || strings.HasSuffix(trimmed, "|")
}

func escapeParagraphLtPreservingCodeSpans(para string, allowPdfPageMarkers bool) string {
	if strings.IndexByte(para, '<') < 0 {
		return para
	}
	if strings.IndexByte(para, '`') < 0 || isParagraphAmbiguousForCodeSpans(para) {
		return escapeAllResidualLtInProseLinear(para, allowPdfPageMarkers)
	}
	type btRun struct {
		start   int
		end     int
		length  int
		escaped bool
	}
	var runs []btRun
	byLen := make(map[int][]int)
	for i := 0; i < len(para); {
		if para[i] != '`' {
			i++
			continue
		}
		end := i
		for end < len(para) && para[end] == '`' {
			end++
		}
		bs := 0
		for k := i - 1; k >= 0 && para[k] == '\\'; k-- {
			bs++
		}
		length := end - i
		idx := len(runs)
		runs = append(runs, btRun{start: i, end: end, length: length, escaped: bs%2 == 1})
		byLen[length] = append(byLen[length], idx)
		i = end
	}
	if len(runs) < 2 {
		return escapeAllResidualLtInProseLinear(para, allowPdfPageMarkers)
	}
	cursors := make(map[int]int, len(byLen))
	type spanRange struct{ openEnd, closeStart int }
	var safeSpans []spanRange
	for r := 0; r < len(runs); {
		if runs[r].escaped {
			r++
			continue
		}
		idxs := byLen[runs[r].length]
		cur := cursors[runs[r].length]
		for cur < len(idxs) && idxs[cur] <= r {
			cur++
		}
		cursors[runs[r].length] = cur
		if cur >= len(idxs) {
			r++
			continue
		}
		closeIdx := idxs[cur]
		cursors[runs[r].length] = cur + 1
		spanStart := runs[r].end
		spanEnd := runs[closeIdx].start
		spanText := para[spanStart:spanEnd]
		hasNL := strings.IndexByte(spanText, '\n') >= 0 || strings.IndexByte(spanText, '\r') >= 0
		tableSplit := strings.IndexByte(spanText, '|') >= 0 && lineIsPipeTableAt(para, runs[r].start, runs[closeIdx].end)
		if !hasNL && !tableSplit {
			safeSpans = append(safeSpans, spanRange{openEnd: spanStart, closeStart: spanEnd})
		}
		r = closeIdx + 1
	}
	if len(safeSpans) == 0 {
		return escapeAllResidualLtInProseLinear(para, allowPdfPageMarkers)
	}
	var sb strings.Builder
	sb.Grow(len(para) + 16)
	cursor := 0
	for _, sp := range safeSpans {
		if sp.openEnd > cursor {
			sb.WriteString(escapeAllResidualLtInProseLinear(para[cursor:sp.openEnd], allowPdfPageMarkers))
		}
		sb.WriteString(para[sp.openEnd:sp.closeStart])
		cursor = sp.closeStart
	}
	if cursor < len(para) {
		sb.WriteString(escapeAllResidualLtInProseLinear(para[cursor:], allowPdfPageMarkers))
	}
	return sb.String()
}

func decodeMarkdownEntities(input string) string {
	return stripInvisibleSmugglingChars(decodeMarkdownEntitiesRaw(input))
}

func decodeMarkdownEntitiesRaw(input string) string {
	return decodeMarkdownEntitiesRawImpl(input, false)
}

func writeDecodedEntityValue(sb *strings.Builder, val string, escapeBrackets bool, trailingBackslashes *int) {
	if !escapeBrackets {
		sb.WriteString(val)
		return
	}
	for k := 0; k < len(val); k++ {
		b := val[k]
		if b == '[' || b == ']' || b == '\\' {
			if *trailingBackslashes%2 == 1 {
				sb.WriteByte('\\')
			}
			sb.WriteByte('\\')
			sb.WriteByte(b)
			*trailingBackslashes = 0
		} else {
			sb.WriteByte(b)
			*trailingBackslashes = 0
		}
	}
}

func decodeMarkdownEntitiesRawImpl(input string, escapeDecodedBrackets bool) string {
	if input == "" || strings.IndexByte(input, '&') < 0 {
		return input
	}
	var sb strings.Builder
	hasChanges := false
	lastCopy := 0
	i := 0
	n := len(input)
	trailingBackslashes := 0
	updateTrailingBS := func(from, to int) {
		if !escapeDecodedBrackets || to <= from {
			return
		}
		if input[to-1] != '\\' {
			trailingBackslashes = 0
			return
		}
		cnt := 0
		k := to - 1
		for k >= from && input[k] == '\\' {
			cnt++
			k--
		}
		if k < from {
			trailingBackslashes += cnt
		} else {
			trailingBackslashes = cnt
		}
	}
	for i < n {
		rel := strings.IndexByte(input[i:], '&')
		if rel < 0 {
			break
		}
		ampIdx := i + rel
		if ampIdx+2 >= n {
			break
		}
		if input[ampIdx+1] == '#' {
			p := ampIdx + 2
			isHex := false
			if p < n && (input[p] == 'x' || input[p] == 'X') {
				isHex = true
				p++
			}
			dStart := p
			for p < n && p-dStart < 10 {
				c := input[p]
				if isHex {
					if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
						break
					}
				} else if c < '0' || c > '9' {
					break
				}
				p++
			}
			if p > dStart && p < n && input[p] == ';' {
				base := 10
				if isHex {
					base = 16
				}
				if cp, err := strconv.ParseUint(input[dStart:p], base, 32); err == nil {
					if !hasChanges {
						sb.Grow(n)
						hasChanges = true
					}
					sb.WriteString(input[lastCopy:ampIdx])
					updateTrailingBS(lastCopy, ampIdx)
					if cp > 0 && cp <= 0x10FFFF {
						if escapeDecodedBrackets && (cp == '[' || cp == ']' || cp == '\\') {
							if trailingBackslashes%2 == 1 {
								sb.WriteByte('\\')
							}
							sb.WriteByte('\\')
							sb.WriteByte(byte(cp))
							trailingBackslashes = 0
						} else {
							sb.WriteRune(rune(cp))
							trailingBackslashes = 0
						}
					}
					lastCopy = p + 1
					i = p + 1
					continue
				}
			}
		} else if (input[ampIdx+1] >= 'a' && input[ampIdx+1] <= 'z') || (input[ampIdx+1] >= 'A' && input[ampIdx+1] <= 'Z') {
			p := ampIdx + 2
			for p < n && p-(ampIdx+1) <= 16 && isASCIIAlnumExtract(input[p]) {
				p++
			}
			if p < n && input[p] == ';' {
				rawName := input[ampIdx+1 : p]
				if mapped, ok := markdownNamedEntities[rawName]; ok {
					if !hasChanges {
						sb.Grow(n)
						hasChanges = true
					}
					sb.WriteString(input[lastCopy:ampIdx])
					updateTrailingBS(lastCopy, ampIdx)
					writeDecodedEntityValue(&sb, mapped, escapeDecodedBrackets, &trailingBackslashes)
					lastCopy = p + 1
					i = p + 1
					continue
				}
				if mapped, ok := markdownNamedEntities[asciiLowerExtractString(rawName)]; ok {
					if !hasChanges {
						sb.Grow(n)
						hasChanges = true
					}
					sb.WriteString(input[lastCopy:ampIdx])
					updateTrailingBS(lastCopy, ampIdx)
					writeDecodedEntityValue(&sb, mapped, escapeDecodedBrackets, &trailingBackslashes)
					lastCopy = p + 1
					i = p + 1
					continue
				}
				if mapped, ok := lookupHTML5NamedEntityNonASCII(rawName); ok {
					if !hasChanges {
						sb.Grow(n)
						hasChanges = true
					}
					sb.WriteString(input[lastCopy:ampIdx])
					updateTrailingBS(lastCopy, ampIdx)
					sb.WriteString(mapped)
					trailingBackslashes = 0
					lastCopy = p + 1
					i = p + 1
					continue
				}
			}
		}
		i = ampIdx + 1
	}
	if !hasChanges {
		return input
	}
	sb.WriteString(input[lastCopy:])
	return sb.String()
}

func decodeMarkdownEntitiesPreservingLt(prose string) string {
	return decodeMarkdownEntitiesPreservingLtImpl(prose, false)
}

func decodeMarkdownEntitiesEscapingLinkBracketsPreservingLt(prose string) string {
	return decodeMarkdownEntitiesPreservingLtImpl(prose, true)
}

func decodeMarkdownEntitiesPreservingLtImpl(prose string, escapeDecodedBrackets bool) string {
	if prose == "" || strings.IndexByte(prose, '&') < 0 {
		return prose
	}
	// Fast skip when every `&` is `&lt;`, `&LT;`, or not followed by a plausible entity starter (`#` or ASCII alpha).
	hasCandidateAmp := false
	for p := 0; p < len(prose); {
		rel := strings.IndexByte(prose[p:], '&')
		if rel < 0 {
			break
		}
		ampIdx := p + rel
		if ampIdx+1 >= len(prose) {
			break
		}
		if ampIdx+4 <= len(prose) && (prose[ampIdx:ampIdx+4] == "&lt;" || prose[ampIdx:ampIdx+4] == "&LT;") {
			p = ampIdx + 4
			continue
		}
		nc := prose[ampIdx+1]
		if nc == '#' || (nc >= 'a' && nc <= 'z') || (nc >= 'A' && nc <= 'Z') {
			hasCandidateAmp = true
			break
		}
		p = ampIdx + 1
	}
	if !hasCandidateAmp {
		return prose
	}
	collapsed := collapseAmpEntityChains(prose)
	// Guard `&lt;`, `&LT;`, `&#60;`, `&#0*60`, `&#x3c;` before decoding, lazily allocating only when needed.
	var guarded strings.Builder
	hasGuarded := false
	lastCopy := 0
	i := 0
	n := len(collapsed)
	for i < n {
		rel := strings.IndexByte(collapsed[i:], '&')
		if rel < 0 {
			break
		}
		ampIdx := i + rel
		if ampIdx+4 <= n && (collapsed[ampIdx:ampIdx+4] == "&lt;" || collapsed[ampIdx:ampIdx+4] == "&LT;") {
			if !hasGuarded {
				guarded.Grow(n)
				hasGuarded = true
			}
			guarded.WriteString(collapsed[lastCopy:ampIdx])
			guarded.WriteString("\x00EFLT\x00")
			lastCopy = ampIdx + 4
			i = lastCopy
			continue
		}
		if ampIdx+3 <= n && collapsed[ampIdx+1] == '#' {
			p := ampIdx + 2
			isHex := false
			if p < n && (collapsed[p] == 'x' || collapsed[p] == 'X') {
				isHex = true
				p++
			}
			for p < n && collapsed[p] == '0' {
				p++
			}
			if isHex {
				if p+2 <= n && collapsed[p] == '3' && (collapsed[p+1] == 'c' || collapsed[p+1] == 'C') {
					p += 2
					if p < n && collapsed[p] == ';' {
						p++
					}
					if !hasGuarded {
						guarded.Grow(n)
						hasGuarded = true
					}
					guarded.WriteString(collapsed[lastCopy:ampIdx])
					guarded.WriteString("\x00EFLT\x00")
					lastCopy = p
					i = p
					continue
				}
			} else {
				if p+2 <= n && collapsed[p] == '6' && collapsed[p+1] == '0' {
					p += 2
					if p < n && collapsed[p] == ';' {
						p++
					}
					if !hasGuarded {
						guarded.Grow(n)
						hasGuarded = true
					}
					guarded.WriteString(collapsed[lastCopy:ampIdx])
					guarded.WriteString("\x00EFLT\x00")
					lastCopy = p
					i = p
					continue
				}
			}
		}
		i = ampIdx + 1
	}
	rawInput := collapsed
	if hasGuarded {
		guarded.WriteString(collapsed[lastCopy:])
		rawInput = guarded.String()
	}
	rawOut := decodeMarkdownEntitiesRawImpl(rawInput, escapeDecodedBrackets)
	decoded := rawOut
	if hasGuarded {
		decoded = strings.ReplaceAll(rawOut, "\x00EFLT\x00", "&lt;")
	}
	if decoded == prose {
		return prose
	}
	if strings.Contains(decoded, "\x00EF") {
		return decoded
	}
	return stripInvisibleSmugglingChars(decoded)
}

func decodeLinkLabelEntitiesPreservingNestedImages(lbl string, isImage bool) string {
	if lbl == "" || strings.IndexByte(lbl, '&') < 0 {
		return lbl
	}
	if isImage || !strings.Contains(lbl, "![") {
		return decodeMarkdownEntitiesEscapingLinkBracketsPreservingLt(lbl)
	}
	subCursors := newMdLineCursors()
	var sb strings.Builder
	subLast := 0
	j := 0
	for j < len(lbl) {
		if lbl[j] == '!' && j+1 < len(lbl) && lbl[j+1] == '[' && !isBackslashEscapedAt(lbl, j) {
			if nested := tryParseMarkdownLinkOrImageAt(lbl, j, subCursors, false); nested != nil && nested.isImage {
				if subLast == 0 && sb.Cap() == 0 {
					sb.Grow(len(lbl) + 8)
				}
				sb.WriteString(decodeMarkdownEntitiesEscapingLinkBracketsPreservingLt(lbl[subLast:j]))
				nAlt := decodeMarkdownEntitiesEscapingLinkBracketsPreservingLt(nested.rawLabel)
				nSrc := nested.rawURL
				if strings.IndexByte(nSrc, '&') >= 0 {
					nSrc = decodeURIEntitiesLinear(nSrc)
					if isDisallowedMarkdownLinkDestination(nSrc) {
						nSrc = "#"
					} else {
						nSrc = encodeUnsafeHrefChars(nSrc)
					}
				}
				sb.WriteString("![")
				sb.WriteString(nAlt)
				sb.WriteString("](")
				sb.WriteString(nSrc)
				sb.WriteString(nested.titleSuffix)
				sb.WriteByte(')')
				j = nested.end
				subLast = j
				continue
			}
		}
		j++
	}
	if subLast == 0 {
		return decodeMarkdownEntitiesEscapingLinkBracketsPreservingLt(lbl)
	}
	sb.WriteString(decodeMarkdownEntitiesEscapingLinkBracketsPreservingLt(lbl[subLast:]))
	return sb.String()
}

func decodeProseSegmentSanitizingDanglingLinkDestEntities(seg string) string {
	if seg == "" || strings.IndexByte(seg, '&') < 0 {
		return seg
	}
	if !strings.Contains(seg, "](") {
		return decodeMarkdownEntitiesEscapingLinkBracketsPreservingLt(seg)
	}
	var sb strings.Builder
	last := 0
	i := 0
	n := len(seg)
	for i < n-1 {
		rel := strings.Index(seg[i:], "](")
		if rel < 0 {
			break
		}
		p := i + rel
		if isBackslashEscapedAt(seg, p) {
			i = p + 2
			continue
		}
		k := p + 2
		for k < n && (seg[k] == ' ' || seg[k] == '\t') {
			k++
		}
		if k >= n {
			break
		}
		destStart := k
		destEnd := k
		if seg[k] == '<' {
			gtRel := strings.IndexByte(seg[k+1:minInt(n, k+2049)], '>')
			if gtRel < 0 {
				i = p + 2
				continue
			}
			destStart = k + 1
			destEnd = k + 1 + gtRel
		} else {
			lim := minInt(n, k+2048)
			parenDepth := 0
			for destEnd < lim {
				c := seg[destEnd]
				if c <= 0x20 {
					break
				}
				if c == '(' {
					parenDepth++
					if parenDepth > 4 {
						break
					}
				} else if c == ')' {
					if parenDepth == 0 {
						break
					}
					parenDepth--
				}
				destEnd++
			}
		}
		if destEnd > destStart && strings.IndexByte(seg[destStart:destEnd], '&') >= 0 {
			if last == 0 && sb.Cap() == 0 {
				sb.Grow(len(seg) + 16)
			}
			sb.WriteString(decodeMarkdownEntitiesEscapingLinkBracketsPreservingLt(seg[last:destStart]))
			d := decodeURIEntitiesLinear(seg[destStart:destEnd])
			if isDisallowedMarkdownLinkDestination(d) {
				sb.WriteByte('#')
			} else {
				sb.WriteString(encodeUnsafeHrefChars(d))
			}
			last = destEnd
			i = destEnd
			continue
		}
		i = p + 2
	}
	if last == 0 {
		return decodeMarkdownEntitiesEscapingLinkBracketsPreservingLt(seg)
	}
	sb.WriteString(decodeMarkdownEntitiesEscapingLinkBracketsPreservingLt(seg[last:]))
	return sb.String()
}

func decodeMarkdownProseEntitiesPreservingLinksAndLt(prose string) string {
	if prose == "" || strings.IndexByte(prose, '&') < 0 {
		return prose
	}
	if !strings.Contains(prose, "](") {
		return decodeMarkdownEntitiesEscapingLinkBracketsPreservingLt(prose)
	}
	lines := strings.Split(prose, "\n")
	changed := false
	for li, line := range lines {
		if strings.IndexByte(line, '&') < 0 {
			continue
		}
		if strings.IndexByte(line, '[') < 0 || !strings.Contains(line, "](") {
			dec := decodeProseSegmentSanitizingDanglingLinkDestEntities(line)
			if dec != line {
				lines[li] = dec
				changed = true
			}
			continue
		}
		cursors := newMdLineCursors()
		var out strings.Builder
		lastCopyIdx := 0
		i := 0
		for i < len(line) {
			ch := line[i]
			if ch != '`' && ch != '!' && ch != '[' {
				rel := strings.IndexAny(line[i+1:], "`![")
				if rel < 0 {
					break
				}
				i += 1 + rel
				continue
			}
			if ch == '`' {
				if isBackslashEscapedAt(line, i) {
					i++
					continue
				}
				tEnd, sEnd := scanCodeSpanEndLinear(line, i, cursors)
				if sEnd > 0 {
					i = sEnd
				} else {
					i = tEnd
				}
				continue
			}
			if (ch == '!' || ch == '[') && !isBackslashEscapedAt(line, i) {
				if cursors.noCloseBracket || cursors.noCloseParen {
					break
				}
				if tok := tryParseMarkdownLinkOrImageAt(line, i, cursors, true); tok != nil {
					if lastCopyIdx == 0 && out.Cap() == 0 {
						out.Grow(len(line) + 16)
					}
					out.WriteString(decodeProseSegmentSanitizingDanglingLinkDestEntities(line[lastCopyIdx:i]))
					if isDisallowedMarkdownLinkDestination(tok.rawURL) {
						lbl := decodeLinkLabelEntitiesPreservingNestedImages(tok.rawLabel, tok.isImage)
						out.WriteByte('[')
						out.WriteString(lbl)
						out.WriteString("](#)")
					} else if strings.IndexByte(tok.rawLabel, '&') < 0 && strings.IndexByte(tok.rawURL, '&') < 0 {
						out.WriteString(line[i:tok.end])
					} else {
						dest := tok.rawURL
						if strings.IndexByte(dest, '&') >= 0 {
							dest = decodeURIEntitiesLinear(dest)
							if isDisallowedMarkdownLinkDestination(dest) {
								dest = "#"
							} else {
								dest = encodeUnsafeHrefChars(dest)
							}
						}
						lbl := decodeLinkLabelEntitiesPreservingNestedImages(tok.rawLabel, tok.isImage)
						if tok.isImage {
							out.WriteString("![")
						} else {
							out.WriteByte('[')
						}
						out.WriteString(lbl)
						out.WriteString("](")
						out.WriteString(dest)
						out.WriteString(tok.titleSuffix)
						out.WriteByte(')')
					}
					i = tok.end
					lastCopyIdx = i
					continue
				}
			}
			i++
		}
		if lastCopyIdx > 0 {
			out.WriteString(decodeProseSegmentSanitizingDanglingLinkDestEntities(line[lastCopyIdx:]))
			nextLine := out.String()
			if nextLine != line {
				lines[li] = nextLine
				changed = true
			}
		} else {
			dec := decodeProseSegmentSanitizingDanglingLinkDestEntities(line)
			if dec != line {
				lines[li] = dec
				changed = true
			}
		}
	}
	if !changed {
		return prose
	}
	return strings.Join(lines, "\n")
}

func resolveMarkdownRelativeHref(href, baseURL string) string {
	if baseURL == "" {
		return href
	}
	isRel := (strings.HasPrefix(href, "/") && !strings.HasPrefix(href, "//")) ||
		strings.HasPrefix(href, "./") || strings.HasPrefix(href, "../")
	if !isRel {
		return href
	}
	baseParsed, err := url.Parse(baseURL)
	if err != nil || (baseParsed.Scheme != "https" && baseParsed.Scheme != "http") || baseParsed.Host == "" {
		return href
	}
	refParsed, err := url.Parse(href)
	if err != nil {
		return href
	}
	res := baseParsed.ResolveReference(refParsed)
	if res.Scheme == "https" || res.Scheme == "http" {
		return res.String()
	}
	return href
}

func resolveInlineHTMLHref(rawHref, baseURL string, preserveHash bool) string {
	trimmedRaw := strings.TrimSpace(rawHref)
	if trimmedRaw == "" {
		return ""
	}
	trimmed := strings.TrimSpace(decodeMarkdownEntities(collapseAmpEntityChains(trimmedRaw)))
	if trimmed == "" ||
		strings.HasPrefix(trimmed, "#") ||
		strings.HasPrefix(trimmed, "//") ||
		strings.HasPrefix(trimmed, `/\`) ||
		isDisallowedMarkdownLinkDestination(trimmedRaw) ||
		isDisallowedMarkdownLinkDestination(trimmed) {
		return ""
	}
	low := asciiLowerExtractString(trimmed[:minInt(len(trimmed), 12)])
	if strings.HasPrefix(low, "javascript:") || strings.HasPrefix(low, "mailto:") ||
		strings.HasPrefix(low, "tel:") || strings.HasPrefix(low, "data:") {
		return ""
	}
	var resolved *url.URL
	if strings.HasPrefix(low, "https://") || strings.HasPrefix(low, "http://") {
		u, err := url.Parse(trimmed)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return ""
		}
		resolved = u
	} else if baseURL != "" {
		baseParsed, err := url.Parse(baseURL)
		if err != nil || (baseParsed.Scheme != "https" && baseParsed.Scheme != "http") || baseParsed.Host == "" {
			return ""
		}
		ref, err2 := url.Parse(trimmed)
		if err2 != nil {
			return ""
		}
		res := baseParsed.ResolveReference(ref)
		if res.Scheme != "https" && res.Scheme != "http" {
			return ""
		}
		resolved = res
	}
	if resolved == nil {
		return ""
	}
	if !preserveHash || strings.ContainsAny(resolved.Fragment, " \t\r\n<>()") {
		resolved.Fragment = ""
		resolved.RawFragment = ""
	}
	return encodeUnsafeHrefChars(resolved.String())
}

func encodeUnsafeHrefChars(href string) string {
	hasUnsafe := false
	hasParen := false
	for i := 0; i < len(href); i++ {
		switch href[i] {
		case ' ', '\t', '\r', '\n', '<', '>', '`', '[', ']', '\\':
			hasUnsafe = true
		case '(', ')':
			hasUnsafe = true
			hasParen = true
		}
		if hasUnsafe && hasParen {
			break
		}
	}
	if !hasUnsafe {
		return href
	}
	var encodeParen []bool
	if hasParen {
		encodeParen = make([]bool, len(href))
		var openStack [4]int
		depth := 0
		for i := 0; i < len(href); i++ {
			if href[i] == '(' {
				if depth < 4 {
					openStack[depth] = i
					depth++
				} else {
					encodeParen[i] = true
				}
			} else if href[i] == ')' {
				if depth > 0 {
					depth--
				} else {
					encodeParen[i] = true
				}
			}
		}
		for d := 0; d < depth; d++ {
			encodeParen[openStack[d]] = true
		}
	}
	var sb strings.Builder
	sb.Grow(len(href) + 12)
	last := 0
	for i := 0; i < len(href); i++ {
		var enc string
		switch href[i] {
		case ' ':
			enc = "%20"
		case '\t':
			enc = "%09"
		case '\r':
			enc = "%0D"
		case '\n':
			enc = "%0A"
		case '<':
			enc = "%3C"
		case '>':
			enc = "%3E"
		case '`':
			enc = "%60"
		case '[':
			enc = "%5B"
		case ']':
			enc = "%5D"
		case '\\':
			enc = "%5C"
		case '(':
			if encodeParen != nil && encodeParen[i] {
				enc = "%28"
			}
		case ')':
			if encodeParen != nil && encodeParen[i] {
				enc = "%29"
			}
		}
		if enc != "" {
			sb.WriteString(href[last:i])
			sb.WriteString(enc)
			last = i + 1
		}
	}
	if last == 0 {
		return href
	}
	sb.WriteString(href[last:])
	return sb.String()
}

func escapeMarkdownLinkLabel(label string) string {
	if !strings.ContainsAny(label, "[]\\&") {
		return label
	}
	if strings.IndexByte(label, '&') >= 0 {
		label = decodeMarkdownEntitiesPreservingLt(label)
	}
	if strings.IndexByte(label, '[') < 0 && strings.IndexByte(label, ']') < 0 && strings.IndexByte(label, '\\') < 0 {
		return label
	}
	var sb strings.Builder
	sb.Grow(len(label) + 8)
	for i := 0; i < len(label); i++ {
		switch label[i] {
		case '\\', '[', ']':
			sb.WriteByte('\\')
		}
		sb.WriteByte(label[i])
	}
	return sb.String()
}

func sanitizeMarkdownImageAlt(rawAlt string) string {
	if !strings.ContainsAny(rawAlt, "[]\\&") {
		return rawAlt
	}
	if strings.IndexByte(rawAlt, '&') >= 0 {
		rawAlt = decodeMarkdownEntitiesPreservingLt(rawAlt)
	}
	if !strings.ContainsAny(rawAlt, "[]\\") {
		return rawAlt
	}
	return strings.NewReplacer("[", "", "]", "", "\\", "").Replace(rawAlt)
}

func isValidHttpAutolink(s string) bool {
	low := asciiLowerExtractString(s[:minInt(len(s), 9)])
	if !strings.HasPrefix(low, "https://") && !strings.HasPrefix(low, "http://") {
		return false
	}
	schemeLen := 7
	if strings.HasPrefix(low, "https://") {
		schemeLen = 8
	}
	if len(s) <= schemeLen {
		return false
	}
	for i := schemeLen; i < len(s); i++ {
		c := s[i]
		if c <= 32 || c == '<' || c == '>' || c == '(' || c == ')' {
			return false
		}
	}
	return true
}

func isValidMailtoAutolink(s string) bool {
	if len(s) < 10 || asciiLowerExtractString(s[:7]) != "mailto:" {
		return false
	}
	addr := s[7:]
	at := strings.IndexByte(addr, '@')
	if at <= 0 || strings.IndexByte(addr[at+1:], '@') >= 0 {
		return false
	}
	dot := strings.IndexByte(addr[at+1:], '.')
	if dot <= 0 || at+1+dot == len(addr)-1 {
		return false
	}
	for i := 0; i < len(addr); i++ {
		c := addr[i]
		if c <= 32 || c == '<' || c == '>' || c == '(' || c == ')' {
			return false
		}
	}
	return true
}

func sanitizeAndResolveMarkdownProseLinksLinear(prose, baseURL string) string {
	if prose == "" {
		return prose
	}
	if !strings.Contains(prose, "](") && strings.IndexByte(prose, '<') < 0 && !strings.Contains(prose, "]:") {
		if strings.Contains(prose, "//") {
			return neutralizeAllUnsafeMarkdownLinksLinear(prose)
		}
		return prose
	}
	var rebuilt strings.Builder
	lastFlush := 0
	changedLines := false
	pos := 0
	nProse := len(prose)
	for pos <= nProse {
		nlRel := strings.IndexByte(prose[pos:], '\n')
		lineEnd := nProse
		if nlRel >= 0 {
			lineEnd = pos + nlRel
		}
		line := prose[pos:lineEnd]
		if (strings.IndexByte(line, '[') < 0 || !strings.Contains(line, "](")) && strings.IndexByte(line, '<') < 0 {
			if nlRel < 0 {
				break
			}
			pos = lineEnd + 1
			continue
		}
		cursors := newMdLineCursors()
		checkedNoLt := false
		nextGtOnLine := -1
		noGtOnLine := false
		var out strings.Builder
		lastCopyIdx := 0
		i := 0
		for i < len(line) {
			ch := line[i]
			if ch != '`' && ch != '<' && ch != '!' && ch != '[' {
				rel := strings.IndexAny(line[i+1:], "`<![")
				if rel < 0 {
					break
				}
				i += 1 + rel
				continue
			}
			if ch == '`' {
				if isBackslashEscapedAt(line, i) {
					i++
					continue
				}
				tEnd, sEnd := scanCodeSpanEndLinear(line, i, cursors)
				if sEnd > 0 {
					i = sEnd
				} else {
					i = tEnd
				}
				continue
			}

			if ch == '<' && !noGtOnLine && i+3 < len(line) && !isBackslashEscapedAt(line, i) && !(i >= 2 && line[i-2] == ']' && line[i-1] == '(') {
				if nextGtOnLine <= i {
					rel := strings.IndexByte(line[i+1:], '>')
					if rel < 0 {
						noGtOnLine = true
						if !strings.Contains(line, "](") {
							break
						}
					} else {
						nextGtOnLine = i + 1 + rel
					}
				}
				if !noGtOnLine && nextGtOnLine-i <= 2048 {
					gt := -1
					hasUnsafeAutoChar := false
					for p := i + 1; p <= nextGtOnLine; p++ {
						pc := line[p]
						if pc == '>' {
							gt = p
							break
						}
						if pc <= 32 || pc == '<' || pc == '"' || pc == '\'' {
							hasUnsafeAutoChar = true
							break
						}
					}
					if !hasUnsafeAutoChar && gt > i+2 {
						innerAutoRaw := line[i+1 : gt]
						innerAuto := innerAutoRaw
						if strings.IndexByte(innerAuto, '`') >= 0 {
							innerAuto = strings.ReplaceAll(innerAuto, "`", "%60")
						}
						if isDisallowedMarkdownLinkDestination(innerAuto) {
							out.WriteString(line[lastCopyIdx:i])
							i = gt + 1
							lastCopyIdx = i
							continue
						}
						if isValidHttpAutolink(innerAuto) {
							out.WriteString(line[lastCopyIdx:i])
							out.WriteByte('[')
							out.WriteString(innerAuto)
							out.WriteString("](")
							out.WriteString(innerAuto)
							out.WriteByte(')')
							i = gt + 1
							lastCopyIdx = i
							continue
						}
						if isValidMailtoAutolink(innerAuto) {
							addr := innerAuto[7:]
							out.WriteString(line[lastCopyIdx:i])
							out.WriteByte('[')
							out.WriteString(addr)
							out.WriteString("](")
							out.WriteString(innerAuto)
							out.WriteByte(')')
							i = gt + 1
							lastCopyIdx = i
							continue
						}
					}
				}
			}

			if (ch == '!' || ch == '[') && !isBackslashEscapedAt(line, i) {
				if cursors.noCloseBracket || cursors.noCloseParen {
					if !checkedNoLt {
						checkedNoLt = true
						if strings.IndexByte(line[i+1:], '<') < 0 {
							break
						}
					}
					i++
					continue
				}
				if tok := tryParseMarkdownLinkOrImageAt(line, i, cursors, true); tok != nil {
					href := strings.TrimSpace(tok.rawURL)
					nextIdx := tok.end
					if href == "" {
						out.WriteString(line[lastCopyIdx:i])
						if !tok.isImage {
							lbl := tok.rawLabel
							if strings.Contains(lbl, "](") {
								lbl = sanitizeAndResolveMarkdownProseLinksLinear(lbl, baseURL)
							}
							out.WriteString(lbl)
						}
						i = nextIdx
						lastCopyIdx = i
						continue
					}
					if isDisallowedMarkdownLinkDestination(href) {
						out.WriteString(line[lastCopyIdx:i])
						lbl := tok.rawLabel
						if strings.Contains(lbl, "](") {
							lbl = sanitizeAndResolveMarkdownProseLinksLinear(lbl, baseURL)
						}
						out.WriteByte('[')
						out.WriteString(lbl)
						out.WriteString("](#)")
						i = nextIdx
						lastCopyIdx = i
						continue
					}
					if !tok.isImage && strings.HasPrefix(href, "#") {
						trimmedSkip := strings.TrimSpace(tok.rawLabel)
						if strings.EqualFold(trimmedSkip, "skip to content") || strings.EqualFold(trimmedSkip, "skip to main content") {
							out.WriteString(line[lastCopyIdx:i])
							for nextIdx < len(line) && (line[nextIdx] == ' ' || line[nextIdx] == '\t') {
								nextIdx++
							}
							i = nextIdx
							lastCopyIdx = i
							continue
						}
					}
					href = encodeUnsafeHrefChars(resolveMarkdownRelativeHref(href, baseURL))
					if tok.isImage {
						out.WriteString(line[lastCopyIdx:i])
						out.WriteString("![")
						out.WriteString(tok.rawLabel)
						out.WriteString("](")
						out.WriteString(href)
						out.WriteString(tok.titleSuffix)
						out.WriteByte(')')
						i = nextIdx
						lastCopyIdx = i
						continue
					}
					labelOut := tok.rawLabel
					if strings.Contains(labelOut, "](") || strings.IndexByte(labelOut, '<') >= 0 {
						labelOut = sanitizeAndResolveMarkdownProseLinksLinear(labelOut, baseURL)
					}
					out.WriteString(line[lastCopyIdx:i])
					out.WriteByte('[')
					out.WriteString(labelOut)
					out.WriteString("](")
					out.WriteString(href)
					out.WriteString(tok.titleSuffix)
					out.WriteByte(')')
					i = nextIdx
					lastCopyIdx = i
					continue
				}
			}
			i++
		}
		if lastCopyIdx > 0 {
			out.WriteString(line[lastCopyIdx:])
			if !changedLines {
				rebuilt.Grow(nProse + 64)
				changedLines = true
			}
			rebuilt.WriteString(prose[lastFlush:pos])
			rebuilt.WriteString(out.String())
			lastFlush = lineEnd
		}
		if nlRel < 0 {
			break
		}
		pos = lineEnd + 1
	}
	joined := prose
	if changedLines {
		rebuilt.WriteString(prose[lastFlush:])
		joined = rebuilt.String()
	}
	return neutralizeAllUnsafeMarkdownLinksLinear(joined)
}

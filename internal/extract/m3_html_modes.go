package extract

import (
	"net/url"
	"strings"
)

func stripDataImageURIsDeclHTML(rawHTML string) string {
	if rawHTML == "" || indexFoldASCIIExtract(rawHTML, "data:image/") < 0 {
		return rawHTML
	}
	var sb strings.Builder
	sb.Grow(len(rawHTML) / 2)
	pos := 0
	n := len(rawHTML)
	for pos < n {
		rel := indexFoldASCIIExtract(rawHTML[pos:], "data:image/")
		if rel < 0 {
			sb.WriteString(rawHTML[pos:])
			break
		}
		start := pos + rel
		sb.WriteString(rawHTML[pos:start])
		end := start + len("data:image/")
		for end < n {
			c := rawHTML[end]
			if c == '"' || c == '\'' || c == ')' || c == '>' || c == '<' ||
				c == ' ' || c == '\t' || c == '\r' || c == '\n' {
				break
			}
			end++
		}
		pos = end
	}
	return sb.String()
}

// RawElementSelector describes a simple tag/id/class/attribute selector for
// slicing raw HTML without decoding entities via x/net/html.
type RawElementSelector struct {
	Tag        string
	ID         string
	Class      string
	Attr       string
	Val        string
	AttrSubstr string
}

type rawElementSpanDeclHTML struct {
	html  string
	start int
	end   int
}

func matchesRawElemSelectorStructDeclHTML(tag scannedTagFullDocGo, sel RawElementSelector) bool {
	if tag.isClosing || tag.isSelfClosing || tag.isDeclaration || voidHTMLTagsFullDocGo[tag.tagNameLower] {
		return false
	}
	if sel.Tag != "" && tag.tagNameLower != sel.Tag {
		return false
	}
	if sel.Class != "" && !hasClassTokenFullDocGo(tag.attrs, strings.ToLower(sel.Class)) {
		return false
	}
	if sel.ID != "" {
		if indexFoldASCIIExtract(tag.attrs, "id") < 0 {
			return false
		}
		attrs := parseTagAttrsFullDocGo(tag.attrs)
		if strings.TrimSpace(attrs["id"]) != sel.ID {
			return false
		}
	}
	if sel.Attr != "" {
		if indexFoldASCIIExtract(tag.attrs, sel.Attr) < 0 {
			return false
		}
		attrs := parseTagAttrsFullDocGo(tag.attrs)
		if sel.Val != "" {
			if !strings.EqualFold(strings.TrimSpace(attrs[sel.Attr]), sel.Val) {
				return false
			}
		} else if sel.AttrSubstr != "" {
			if indexFoldASCIIExtract(attrs[sel.Attr], sel.AttrSubstr) < 0 {
				return false
			}
		} else if _, ok := attrs[sel.Attr]; !ok {
			return false
		}
	}
	return true
}

// ExtractFirstRawElementHTML returns the raw outer HTML slice of the first balanced
// element matching any selector in selectors in document order (comment-aware,
// quote-aware, void-tag-safe, skipping <script>/<style>/<noscript>/<template>/<svg>).
// Returns ("", false) when no selector matches or tags are unbalanced.
func ExtractFirstRawElementHTML(rawHTML string, selectors ...RawElementSelector) (string, bool) {
	sp, ok := extractFirstRawElementHTMLInternal(rawHTML, false, selectors...)
	return sp.html, ok
}

// ExtractFirstRawElementOrBoundedHTML behaves like ExtractFirstRawElementHTML when
// the matched element is balanced, and on unbalanced inner tags slices raw HTML from
// the matched opening tag up to the next enclosing ancestor closing tag (e.g., </main>,
// </section>, </article>, </body>), structural sibling boundary (<footer, <aside), or
// bounded EOF, without x/net/html round-tripping.
func ExtractFirstRawElementOrBoundedHTML(rawHTML string, selectors ...RawElementSelector) (string, bool) {
	sp, ok := extractFirstRawElementHTMLInternal(rawHTML, true, selectors...)
	return sp.html, ok
}

func canAnyRawElemSelectorMatchDeclHTML(src string, selectors ...RawElementSelector) bool {
	for _, sel := range selectors {
		if sel.Tag != "" && indexFoldASCIIExtract(src, "<"+sel.Tag) < 0 {
			continue
		}
		if sel.Class != "" && (indexFoldASCIIExtract(src, "class") < 0 || indexFoldASCIIExtract(src, sel.Class) < 0) {
			continue
		}
		if sel.ID != "" && (indexFoldASCIIExtract(src, "id") < 0 || !strings.Contains(src, sel.ID)) {
			continue
		}
		if sel.Attr != "" && indexFoldASCIIExtract(src, sel.Attr) < 0 {
			continue
		}
		return true
	}
	return false
}

func extractFirstRawElementHTMLInternal(rawHTML string, allowBoundedFallback bool, selectors ...RawElementSelector) (rawElementSpanDeclHTML, bool) {
	if rawHTML == "" || len(selectors) == 0 {
		return rawElementSpanDeclHTML{}, false
	}
	src := truncateUTF8SafeFullDocGo(rawHTML, HardMaxHTMLDocChars)
	if !canAnyRawElemSelectorMatchDeclHTML(src, selectors...) {
		return rawElementSpanDeclHTML{}, false
	}
	matchTag := ""
	depth := 0
	startIdx := -1
	endIdx := -1
	enclosingEndIdx := -1
	siblingBoundaryIdx := -1
	skipTag := ""
	skipDepth := 0
	var innerContainerDepth map[string]int
	if allowBoundedFallback {
		innerContainerDepth = make(map[string]int, 8)
	}

	scanHTMLTagsLinearFullDocGo(src, func(tag scannedTagFullDocGo) bool {
		if tag.isDeclaration {
			return true
		}
		tLower := tag.tagNameLower
		isSelf := !tag.isClosing && (voidHTMLTagsFullDocGo[tLower] || tag.isSelfClosing)
		if skipDepth > 0 {
			if tLower == skipTag {
				if tag.isClosing {
					skipDepth--
					if skipDepth == 0 {
						skipTag = ""
					}
				} else if !isSelf {
					skipDepth++
				}
			}
			return true
		}
		if tLower == "script" || tLower == "style" || tLower == "noscript" || tLower == "template" || tLower == "svg" {
			if !tag.isClosing && !isSelf {
				skipTag = tLower
				skipDepth = 1
			}
			return true
		}
		if depth == 0 {
			for _, sel := range selectors {
				if matchesRawElemSelectorStructDeclHTML(tag, sel) {
					matchTag = tLower
					startIdx = tag.index
					depth = 1
					return true
				}
			}
			return true
		}
		if tLower == matchTag {
			if tag.isClosing {
				depth--
				if depth == 0 {
					endIdx = tag.end
					return false
				}
			} else if !isSelf {
				depth++
			}
			return true
		}
		if allowBoundedFallback {
			if tag.isClosing {
				switch tLower {
				case "main", "section", "article", "body", "html", "form", "aside", "footer", "header", "nav":
					if innerContainerDepth[tLower] > 0 {
						innerContainerDepth[tLower]--
					} else {
						enclosingEndIdx = tag.index
						return false
					}
				case "blockquote":
					if innerContainerDepth[tLower] > 0 {
						innerContainerDepth[tLower]--
					}
				}
			} else if !isSelf {
				switch tLower {
				case "footer", "aside":
					if siblingBoundaryIdx < 0 && innerContainerDepth["article"] == 0 && innerContainerDepth["section"] == 0 && innerContainerDepth["blockquote"] == 0 {
						siblingBoundaryIdx = tag.index
					}
					innerContainerDepth[tLower]++
				case "main", "section", "article", "body", "html", "form", "header", "nav", "blockquote":
					innerContainerDepth[tLower]++
				}
			}
		}
		return true
	}, HardMaxHTMLDocChars, true)

	if startIdx >= 0 && endIdx > startIdx {
		return rawElementSpanDeclHTML{html: src[startIdx:endIdx], start: startIdx, end: endIdx}, true
	}
	if allowBoundedFallback && startIdx >= 0 {
		boundedEnd := -1
		if enclosingEndIdx > startIdx {
			boundedEnd = enclosingEndIdx
		}
		if siblingBoundaryIdx > startIdx && (boundedEnd < 0 || siblingBoundaryIdx < boundedEnd) {
			boundedEnd = siblingBoundaryIdx
		}
		if boundedEnd > startIdx {
			return rawElementSpanDeclHTML{html: src[startIdx:boundedEnd], start: startIdx, end: boundedEnd}, true
		}
		if len(src) > startIdx {
			return rawElementSpanDeclHTML{html: src[startIdx:], start: startIdx, end: len(src)}, true
		}
	}
	return rawElementSpanDeclHTML{}, false
}

func resolveRelativeHTTPSURLDeclHTML(raw string, base *url.URL) string {
	tr := strings.TrimSpace(raw)
	if tr == "" || base == nil {
		return ""
	}
	low := strings.ToLower(tr)
	if strings.HasPrefix(low, "javascript:") || strings.HasPrefix(low, "data:") ||
		strings.HasPrefix(low, "vbscript:") || strings.HasPrefix(low, "mailto:") || strings.HasPrefix(low, "tel:") {
		return ""
	}
	ref, err := url.Parse(tr)
	if err != nil {
		return ""
	}
	resolved := base.ResolveReference(ref)
	if resolved == nil || !strings.EqualFold(resolved.Scheme, "https") {
		return ""
	}
	resolved.Fragment = ""
	out := resolved.String()
	if !isSafePublicHTTPSFeedURL(out) {
		return ""
	}
	return out
}

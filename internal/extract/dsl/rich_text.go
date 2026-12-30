package dsl

import (
	"strconv"
	"strings"
	"unicode/utf8"
)

// Bounds of the `cssRichText` field reader and `selectAll.keepEmpty`.
const (
	// MaxRichTextChars caps a cssRichText field's maxChars (UTF-16 code units), like the plainField step.
	MaxRichTextChars = MaxPlainFieldChars
	// MaxRichTextItems caps `selectAll.maxItems` when a field uses cssRichText: each matched element costs one
	// HTML-to-Markdown conversion, so a selector group cannot fan out into hundreds of them.
	MaxRichTextItems = 8
	// MaxRichTextInputBytes caps the inner HTML one cssRichText field converts (longer HTML is cut at a UTF-8
	// boundary before the conversion).
	MaxRichTextInputBytes = 512 << 10
)

// readRichTextField reads the rich text of nd (or of its first descendant matching spec.Selector):
//
//  1. the inner HTML, cut to MaxRichTextInputBytes and trimmed; blank reads "";
//  2. when it holds a tag (`<` followed by an ASCII letter, `!` or `/`), the no-images HTML-to-Markdown
//     converter's output, cut to maxChars UTF-16 code units, unless that output is blank;
//  3. otherwise the plain-field text (tags stripped, entities decoded, whitespace collapsed, maxChars runes, as
//     the plainField step and the legacy plain-field helper count).
//
// maxChars counts UTF-16 code units (JavaScript string length), as the legacy Go rich-text helpers' cut does, and
// the result is not trimmed again after the cut, so a migrated route matches them byte for byte.
func readRichTextField(nd *htmlNode, spec CSSRichTextSpec, hctx *htmlReadContext) string {
	if nd == nil || hctx == nil {
		return ""
	}
	maxChars := spec.MaxChars
	if maxChars <= 0 || maxChars > MaxRichTextChars {
		maxChars = MaxRichTextChars
	}
	var inner string
	if spec.Selector == "" || spec.Selector == ":scope" {
		inner = nd.innerHTML()
	} else {
		inner = nd.innerHTML(spec.Selector)
	}
	if len(inner) > MaxRichTextInputBytes {
		cut := MaxRichTextInputBytes
		for cut > 0 && !utf8.RuneStart(inner[cut]) {
			cut--
		}
		inner = inner[:cut]
	}
	trimmed := strings.TrimSpace(inner)
	if trimmed == "" {
		return ""
	}
	if hasHTMLTagProbe(trimmed) && hctx.htmlToMDNoImages != nil {
		md, _ := hctx.htmlToMDNoImages(trimmed, hctx.baseURL)
		if md = strings.TrimSpace(md); md != "" {
			if maxChars >= 24 {
				return TruncateProseUTF16WordEllipsis(md, maxChars)
			}
			return sliceUTF16UnitsMax(md, maxChars)
		}
	}
	return evalPlainFieldStep(stripTagsInlineLinear(trimmed), maxChars, hctx.sanitizer)
}

// hasHTMLTagProbe reports whether s contains `<` followed by an ASCII letter, `!` or `/` (one linear pass; the
// exact equivalent of the RE2 probe `<[a-zA-Z!/]`).
func hasHTMLTagProbe(s string) bool {
	for i := 0; i+1 < len(s); i++ {
		if s[i] == '<' {
			c := s[i+1]
			if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '!' || c == '/' {
				return true
			}
		}
	}
	return false
}

// ValidateSelectAllRichText checks the rules of one selectAll entry and returns "" or a short reason:
// a cssRichText field needs maxChars 1..MaxRichTextChars and no other reader on the same field, its selector must
// be non-blank when set, and the entry's maxItems must be 1..MaxRichTextItems.
func ValidateSelectAllRichText(sa HTMLSelectAllSpec) string {
	hasRich := false
	for _, name := range sortedMapKeys(sa.Fields) {
		fs := sa.Fields[name]
		if fs.CSSRichText == nil {
			continue
		}
		hasRich = true
		at := "fields." + name + ".cssRichText"
		if fs.CSSRichText.MaxChars < 1 || fs.CSSRichText.MaxChars > MaxRichTextChars {
			return at + ".maxChars must be 1.." + strconv.Itoa(MaxRichTextChars)
		}
		if fs.CSSRichText.Selector != "" && strings.TrimSpace(fs.CSSRichText.Selector) != fs.CSSRichText.Selector {
			return at + ".selector must not start or end with whitespace"
		}
		if len(fs.CSSRichText.Selector) > 256 {
			return at + ".selector must be <= 256 chars"
		}
		if len(fs.CSSText) > 0 || fs.CSSAttr != nil || fs.CSSAllText != nil || fs.CSSAllAttr != nil || fs.DLKv != nil || len(fs.CSSHTMLToMd) > 0 || fs.StripTags {
			return at + " cannot be combined with another reader on the same field"
		}
	}
	if hasRich && (sa.MaxItems < 1 || sa.MaxItems > MaxRichTextItems) {
		return "maxItems must be 1.." + strconv.Itoa(MaxRichTextItems) + " when a field uses cssRichText"
	}
	return ""
}

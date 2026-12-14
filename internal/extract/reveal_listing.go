package extract

import "strings"

// Scroll-reveal scripts start a block at `opacity:0` and fade it in when the reader scrolls to it. A page rendered
// without scrolling therefore holds its product cards in a block that looks hidden. Only such a block that names a
// reveal script and lists at least minRevealListingLinks linked headings is kept; any other transparent block is still
// dropped, and the hidden-instruction check in prompt_injection.go reads the raw page and is not affected.
const minRevealListingLinks = 3

var revealMarkerAttrsGo = [...]string{"data-aos", "data-w-id", "data-sr-id", "data-scroll-reveal", "data-scrolling-animation"}

// isRevealStartElementGo reports whether an element is hidden only by the `opacity:0` of a scroll-reveal script.
func isRevealStartElementGo(tagLower, attrStr string) bool {
	low := asciiLowerExtractString(attrStr)
	if !strings.Contains(low, "opacity") || !strings.Contains(low, "data-") {
		return false
	}
	attrs := parseTagAttrsFullDocGo(attrStr)
	marked := false
	for _, name := range revealMarkerAttrsGo {
		if _, ok := attrs[name]; ok {
			marked = true
			break
		}
	}
	if !marked || strings.EqualFold(strings.TrimSpace(attrs["aria-hidden"]), "true") {
		return false
	}
	var rest []string
	for _, decl := range strings.Split(attrs["style"], ";") {
		prop, _, _ := strings.Cut(decl, ":")
		if strings.TrimSpace(asciiLowerExtractString(prop)) != "opacity" {
			rest = append(rest, decl)
		}
	}
	// Without the opacity nothing else may hide the element or make it page chrome.
	return !shouldStripSubtreeOpenTagFullDocGo(tagLower, strings.Replace(attrStr, attrs["style"], strings.Join(rest, ";"), 1))
}

// revealListingEndGo returns the end of the element opened by tag when it holds a list of linked headings, or 0.
func revealListingEndGo(src string, tag scannedTagFullDocGo) int {
	depth, heading, links, end := 1, "", 0, 0
	counted := false
	scanHTMLTagsLinearFullDocGo(src[tag.end:], func(t scannedTagFullDocGo) bool {
		name := t.tagNameLower
		switch {
		case name == tag.tagNameLower && t.isClosing:
			if depth--; depth == 0 {
				end = tag.end + t.end
				return false
			}
		case name == tag.tagNameLower && !t.isSelfClosing:
			depth++
		case name == "h2" || name == "h3" || name == "h4":
			heading, counted = "", false
			if !t.isClosing {
				heading = name
			}
		case name == "a" && !t.isClosing && heading != "" && !counted:
			if href := strings.TrimSpace(parseTagAttrsFullDocGo(t.attrs)["href"]); href != "" && href[0] != '#' {
				links, counted = links+1, true
			}
		}
		return true
	}, maxHTMLScanCharsFullDocGo, false)
	if links < minRevealListingLinks {
		return 0
	}
	return end
}

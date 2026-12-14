package extract

import "strings"

// Many themes repeat the site menu in a slide-in block outside <nav>. These class tokens name that block; `_` and `-`
// are equal.
var mobileMenuClassesGo = map[string]bool{
	"mobile-menu": true, "mobile-nav": true, "mobile-navigation": true, "mobile-menu-wrapper": true,
	"sidebar-mobile-menu": true, "offcanvas-menu": true, "off-canvas-menu": true,
}

const (
	minMobileMenuLinks  = 5
	maxMobileMenuChecks = 8 // blocks read per page, so nested or unclosed blocks cannot make the scan quadratic
)

// isMobileMenuElementGo reports whether the element opened by tag is a slide-in copy of the site menu: the class names
// it, it holds at least minMobileMenuLinks links, and it holds nothing that marks page content.
func isMobileMenuElementGo(src string, tag scannedTagFullDocGo, checks *int) bool {
	if tag.tagNameLower != "div" && tag.tagNameLower != "ul" && tag.tagNameLower != "section" {
		return false
	}
	low := asciiLowerExtractString(tag.attrs)
	if !strings.Contains(low, "mobile") && !strings.Contains(low, "canvas") {
		return false
	}
	named := false
	for _, tok := range strings.Fields(parseTagAttrsFullDocGo(low)["class"]) {
		if mobileMenuClassesGo[strings.ReplaceAll(tok, "_", "-")] {
			named = true
			break
		}
	}
	if !named || *checks >= maxMobileMenuChecks {
		return false
	}
	*checks++
	depth, links := 1, 0
	closed, content := false, false
	scanHTMLTagsLinearFullDocGo(src[tag.end:], func(t scannedTagFullDocGo) bool {
		switch name := t.tagNameLower; {
		case name == "main" || name == "article" || name == "h1" || name == "table":
			content = true
			return false
		case name == tag.tagNameLower && t.isClosing:
			if depth--; depth == 0 {
				closed = true
				return false
			}
		case name == tag.tagNameLower && !t.isSelfClosing:
			depth++
		case name == "a" && !t.isClosing:
			links++
		}
		return true
	}, maxHTMLScanCharsFullDocGo, false)
	return closed && !content && links >= minMobileMenuLinks
}

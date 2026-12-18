package extract

import (
	"strings"
)

var searchReviewJSONErrorOpts = jsonErrorOpts{
	CheckMetaResponseCode: true,
}

func extractNextDataJSONDeclHTML(rawHTML string) string {
	pos := 0
	limit := len(rawHTML)
	if limit > 2*1024*1024 {
		limit = 2 * 1024 * 1024
	}
	scan := rawHTML[:limit]
	for pos < len(scan) {
		open, ok := findOpenTagLinearDeclHTML(scan, "script", func(attrStr string) bool {
			idVal, hasID := getAttrValueLinearDeclHTML(attrStr, "id")
			return hasID && strings.TrimSpace(idVal) == "__NEXT_DATA__"
		}, pos)
		if !ok {
			return ""
		}
		if open.selfClosing {
			pos = open.openEnd
			continue
		}
		closeStart, closeEnd, okClose := findCloseTagLinearDeclHTML(scan, "script", open.openEnd)
		if !okClose {
			return ""
		}
		if closeStart > open.openEnd && closeStart-open.openEnd <= 2*1024*1024 {
			return strings.TrimSpace(scan[open.openEnd:closeStart])
		}
		pos = closeEnd
	}
	return ""
}

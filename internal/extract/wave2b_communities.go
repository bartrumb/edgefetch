package extract

import (
	"net/url"
	"sort"
	"strings"
	"time"
)

var (
	reWave2bCommOrdinalDate = newLazyRegexp(`(?i)\b(\d{1,2})(?:st|nd|rd|th)\s+`)
)

func isCommunityErrorTitle(title string) bool {
	low := strings.ToLower(strings.TrimSpace(title))
	if low == "" {
		return false
	}
	if low == "forum | information" || low == "information" || low == "vbulletin message" ||
		strings.Contains(low, "sorry, we could not find that") ||
		strings.Contains(low, "error - ") || strings.HasSuffix(low, " | information") {
		return true
	}
	return false
}

func normalizeCommunityDate(raw string) string {
	s := SanitizeSchemaPlainField(raw, 96)
	if s == "" {
		return ""
	}
	if iso := normalizeISODateWave2a(s); iso != "" {
		return iso
	}
	if hc := normalizeHelpCenterDate(s); hc != "" {
		return hc
	}
	// Strip vBulletin ordinal suffixes ("21st November 2026, 22:02" -> "21 November 2026, 22:02")
	noOrd := reWave2bCommOrdinalDate.ReplaceAllString(s, "$1 ")
	noOrd = reWave2bHCTZAbbrev.ReplaceAllString(noOrd, "")
	noOrd = strings.TrimSpace(noOrd)
	for _, layout := range []string{
		"2 January 2006, 15:04",
		"2 January 2006, 3:04 PM",
		"2 Jan 2006, 15:04",
		"01-02-2006, 03:04 PM",
		"1-2-2006, 3:04 PM",
		"Mon Jan 2, 2006 3:04 pm",
		"Mon Jan 02, 2006 3:04 pm",
		"Mon Jan 2, 2006 3:04 PM",
		"Jan 2, 2006 3:04 pm",
		"Jan 2, 2006 3:04 PM",
		"2006-01-02 15:04:05",
		"2006-01-02 15:04",
	} {
		if t, err := time.Parse(layout, noOrd); err == nil {
			return t.UTC().Format(time.RFC3339)
		}
	}
	return ""
}

func appendCommunityLink(links *[]string, seen map[string]bool, raw string, baseURL string) {
	if len(*links) >= 100 {
		return
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return
	}
	var baseU *url.URL
	if baseURL != "" {
		baseU, _ = url.Parse(baseURL)
	}
	resolved := resolveRelativeHTTPSURLDeclHTML(trimmed, baseU)
	if resolved != "" && !seen[resolved] {
		seen[resolved] = true
		*links = append(*links, resolved)
	}
}

func formatMarkdownTable(headers []string, rows [][]string) string {
	if len(headers) == 0 || len(rows) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("| ")
	for i, h := range headers {
		if i > 0 {
			sb.WriteString(" | ")
		}
		sb.WriteString(strings.ReplaceAll(h, "|", "\\|"))
	}
	sb.WriteString(" |\n|")
	for range headers {
		sb.WriteString(" --- |")
	}
	for _, r := range rows {
		sb.WriteString("\n| ")
		for i := range headers {
			if i > 0 {
				sb.WriteString(" | ")
			}
			cell := "-"
			if i < len(r) && strings.TrimSpace(r[i]) != "" {
				cell = strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(r[i]), "\n", " "), "|", "\\|")
			}
			sb.WriteString(cell)
		}
		sb.WriteString(" |")
	}
	return sb.String()
}

// Keep unused-warning clean if sort is needed in helpers.
var _ = sort.Slice

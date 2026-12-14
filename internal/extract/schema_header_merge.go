package extract

import "strings"

// schemaHeaderScanMax bounds how much of a page MissingSchemaHeaderMarkdown searches for facts it already shows.
const schemaHeaderScanMax = 4000

// MissingSchemaHeaderMarkdown returns the facts of a Schema.org header that the top of `markdown` does not show yet. An
// extractor card often prints the same author, date or phone number from the same data.
func MissingSchemaHeaderMarkdown(header, markdown string) string {
	if len(markdown) > schemaHeaderScanMax {
		markdown = markdown[:schemaHeaderScanMax]
	}
	shown := map[string]bool{}
	for _, line := range strings.Split(markdown, "\n") {
		if fact := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "- ")); strings.HasPrefix(fact, "**") {
			shown[fact] = true
		}
	}
	if len(shown) == 0 {
		return header
	}
	var lines []string
	for _, line := range strings.Split(header, "\n") {
		var kept []string
		for _, fact := range strings.Split(line, " · ") {
			if !shown[strings.TrimSpace(strings.TrimPrefix(fact, "- "))] {
				kept = append(kept, fact)
			}
		}
		if len(kept) > 0 {
			lines = append(lines, strings.Join(kept, " · "))
		}
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

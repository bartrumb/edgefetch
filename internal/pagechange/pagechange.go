// Package pagechange compares a page with the version of it that was read before, for the scrape formats "changes" and
// "changeTracking".
package pagechange

import (
	"strings"
	"unicode/utf16"
)

const (
	maxPreviewLines = 15 // of each kind
	maxPreviewChars = 4_000
)

// Tracking is how a caller asked for the comparison.
type Tracking struct {
	Tag string `json:"tag,omitempty"`
	// AsFormat is set when the caller used the format "changeTracking", or an object. The answer then has that field too.
	AsFormat bool `json:"asFormat"`
	// KeepsText is set when the caller asked for the page's text as well.
	KeepsText bool `json:"keepsText"`
}

// Asked takes the comparison out of the formats of a scrape. Some format must be left, or the page would be answered as
// Markdown, so without another one the rest is "text". The tracking is nil when nobody asked for it.
func Asked(formats []any) (tracking *Tracking, rest []any) {
	name := func(f any) any {
		if spec, ok := f.(map[string]any); ok {
			return spec["type"]
		}
		return f
	}
	t := Tracking{}
	found, hasOptions := false, false
	for _, f := range formats {
		if n := name(f); n != "changes" && n != "changeTracking" {
			rest = append(rest, f)
			t.KeepsText = t.KeepsText || f == "text"
			continue
		}
		found = true
		t.AsFormat = t.AsFormat || f != any("changes")
		if spec, ok := f.(map[string]any); ok && !hasOptions {
			hasOptions = true
			t.Tag, _ = spec["tag"].(string)
		}
	}
	if !found {
		return nil, formats
	}
	if len(rest) == 0 {
		rest = []any{"text"}
	}
	return &t, rest
}

// Changes is what is different in a page.
type Changes struct {
	Status       string `json:"status"` // new, same or changed
	AddedCount   int    `json:"addedCount"`
	RemovedCount int    `json:"removedCount"`
	DiffPreview  string `json:"diffPreview"`
}

// Compare compares the lines of two versions of a page. Without an earlier version the page is new.
func Compare(previous *string, next string) Changes {
	after := clean(next)
	if previous == nil {
		if after == "" {
			return Changes{Status: "new", AddedCount: 0}
		}
		return Changes{Status: "new", AddedCount: strings.Count(after, "\n") + 1}
	}
	before := clean(*previous)
	if before == after {
		return Changes{Status: "same"}
	}
	removed, added := linesMissingFrom(after, before), linesMissingFrom(before, after)
	var preview []string
	for _, l := range removed[:min(len(removed), maxPreviewLines)] {
		preview = append(preview, "- "+l)
	}
	for _, l := range added[:min(len(added), maxPreviewLines)] {
		preview = append(preview, "+ "+l)
	}
	return Changes{Status: "changed", AddedCount: len(added), RemovedCount: len(removed), DiffPreview: cut(strings.Join(preview, "\n"), maxPreviewChars)}
}

// AddTo puts the comparison in the answer of a scrape.
func (t Tracking) AddTo(answer map[string]any, c Changes) {
	for name, v := range t.Fields(c) {
		answer[name] = v
	}
	if !t.KeepsText {
		delete(answer, "text")
	}
}

// Fields are the fields that the comparison adds to an answer.
func (t Tracking) Fields(c Changes) map[string]any {
	fields := map[string]any{"changes": c}
	if t.AsFormat {
		tracked := map[string]any{"changeStatus": c.Status}
		if t.Tag != "" {
			tracked["tag"] = t.Tag
		}
		if c.DiffPreview != "" {
			tracked["diff"] = map[string]any{"text": c.DiffPreview}
		}
		fields["changeTracking"] = tracked
	}
	return fields
}

func clean(text string) string { return strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n")) }

// linesMissingFrom returns the lines of text that other lacks, each one once.
func linesMissingFrom(other, text string) []string {
	seen := map[string]bool{"": true}
	for l := range strings.Lines(other) {
		seen[strings.TrimSpace(l)] = true
	}
	var missing []string
	for l := range strings.Lines(text) {
		if l = strings.TrimSpace(l); !seen[l] {
			seen[l] = true
			missing = append(missing, l)
		}
	}
	return missing
}

func cut(s string, most int) string {
	units := 0
	for i, r := range s {
		if units += utf16.RuneLen(r); units > most {
			return s[:i]
		}
	}
	return s
}

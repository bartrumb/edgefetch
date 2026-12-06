package dsl

import (
	"regexp"
	"sync"
	"time"
)

// DateOutputISOPassThrough is the `formatDate` `output: isoPassThrough` mode (DSL v2 batch 19, PRIMITIVES-RFC
// "Batch 19: formatDate isoPassThrough"). It validates rather than reformats ISO values:
//
//   - A value with an ISO calendar-date prefix (`YYYY-MM-DD`, optionally followed by a `T` time with seconds,
//     fraction and zone, or a space and `HH:MM[:SS]`) is kept byte for byte when the date is a real calendar day
//     and the whole value parses with one of isoPassThroughLayouts; otherwise it is invalid. It never falls back to
//     the RFC layouts.
//   - Any other value is parsed as RFC 3339 / 1123 / 822 and rendered as UTC `2006-01-02T15:04:05Z07:00`.
//
// It takes no `layouts`, `inputLayouts`, `epochUnit`, `min` or `max`; `onInvalid: keep` keeps the trimmed raw value.
const DateOutputISOPassThrough = "isoPassThrough"

var (
	reISODatePrefix = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`^(\d{4}-(?:0[1-9]|1[0-2])-(?:0[1-9]|[12]\d|3[01]))(?:$|T\d{2}:\d{2}(?::\d{2})?(?:\.\d+)?(?:Z|[+-]\d{2}:?\d{2})?$| \d{2}:\d{2}(?::\d{2})?)`)
	})
	isoPassThroughLayouts = []string{
		time.RFC3339,
		time.RFC3339Nano,
		"2006-01-02T15:04:05-0700",
		"2006-01-02T15:04:05.999999999-0700",
		"2006-01-02T15:04:05",
		"2006-01-02T15:04",
		"2006-01-02 15:04:05",
		"2006-01-02 15:04",
	}
	isoPassThroughRFCLayouts = []string{time.RFC3339, time.RFC3339Nano, time.RFC1123, time.RFC1123Z, time.RFC822, time.RFC822Z}
)

// isoPassThroughDate applies DateOutputISOPassThrough to an already trimmed value.
func isoPassThroughDate(s string) (string, bool) {
	if s == "" || len(s) > MaxDateInputBytes {
		return "", false
	}
	if reISODatePrefix().MatchString(s) {
		if _, err := time.Parse("2006-01-02", s[:10]); err != nil {
			return "", false
		}
		if len(s) == 10 {
			return s, true
		}
		for _, layout := range isoPassThroughLayouts {
			if _, err := time.Parse(layout, s); err == nil {
				return s, true
			}
		}
		return "", false
	}
	for _, layout := range isoPassThroughRFCLayouts {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC().Format(time.RFC3339), true
		}
	}
	return "", false
}

// validateISOPassThrough rejects the options `output: isoPassThrough` would silently ignore.
func validateISOPassThrough(ds *DateFormatSpec) string {
	if ds.Output != DateOutputISOPassThrough {
		return ""
	}
	if len(ds.Layouts) > 0 || len(ds.InputLayouts) > 0 || ds.EpochUnit != "" || ds.Min != "" || ds.Max != "" {
		return "date.output isoPassThrough cannot be combined with layouts, inputLayouts, epochUnit, min or max"
	}
	return ""
}

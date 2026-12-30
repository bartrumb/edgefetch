package dsl

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// DateOutputISOPassThrough is the `formatDate` `output: isoPassThrough` mode.
// It validates rather than reformats ISO values:
//
//   - A value with an ISO calendar-date prefix (`YYYY-MM-DD`, optionally followed by a `T` time with seconds,
//     fraction and zone, or a space and `HH:MM[:SS]`) is kept byte for byte when the date is a real calendar day
//     and the whole value parses with one of isoPassThroughLayouts; otherwise it is invalid. It never falls back to
//     the RFC layouts.
//   - Any other value is parsed as RFC 3339 / 1123 / 822 and rendered as UTC `2006-01-02T15:04:05Z07:00`.
//
// DateOutputCommunityPassThrough is the `formatDate` `output: communityPassThrough` mode:
//
//   - ASP.NET `/Date(ms[±HHMM])/` (`HH <= 14`, `MM <= 59`, local year 1970..2035): renders `YYYY-MM-DD` when
//     midnight in that zone, else `RFC3339` preserving the offset.
//   - An ISO calendar-date prefix (`YYYY-MM-DD`, optionally followed by `T...` or ` HH:MM[:SS]...`): keeps the
//     10-byte `YYYY-MM-DD` date prefix.
//   - US slash date `M/D/YYYY` with optional `H:MM` / `HH:MM` (`1 <= M <= 12`, `1 <= D <= 31`): renders
//     `YYYY-MM-DD` (plus ` H:MM` when present).
//
// Both modes take no `layouts`, `inputLayouts`, `epochUnit`, `min` or `max`; `onInvalid: keep` keeps the trimmed raw value.
const (
	DateOutputISOPassThrough       = "isoPassThrough"
	DateOutputCommunityPassThrough = "communityPassThrough"
)

var (
	reISODatePrefix = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`^(\d{4}-(?:0[1-9]|1[0-2])-(?:0[1-9]|[12]\d|3[01]))(?:$|T\d{2}:\d{2}(?::\d{2})?(?:\.\d+)?(?:Z|[+-]\d{2}:?\d{2})?$| \d{2}:\d{2}(?::\d{2})?)`)
	})
	reASPNetDate = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`^/Date\((-?\d+)([+-]\d{4})?\)/$`)
	})
	reUSSlashDate = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`^(\d{1,2})/(\d{1,2})/(\d{4})(?:\s+(\d{1,2}:\d{2}))?$`)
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

// parseASPNetDateValue parses `/Date(ms[±HHMM])/` into a time.Time in the parsed fixed offset (or UTC).
func parseASPNetDateValue(s string) (time.Time, bool) {
	if len(s) < 9 || len(s) > MaxDateInputBytes || !strings.HasPrefix(s, "/Date(") {
		return time.Time{}, false
	}
	m := reASPNetDate().FindStringSubmatch(s)
	if len(m) < 2 {
		return time.Time{}, false
	}
	ms, err := strconv.ParseInt(m[1], 10, 64)
	if err != nil {
		return time.Time{}, false
	}
	loc := time.UTC
	if len(m) >= 3 && m[2] != "" {
		if len(m[2]) != 5 {
			return time.Time{}, false
		}
		sign := 1
		if m[2][0] == '-' {
			sign = -1
		}
		hh, errH := strconv.Atoi(m[2][1:3])
		mm, errM := strconv.Atoi(m[2][3:5])
		if errH != nil || errM != nil || hh > 14 || mm > 59 {
			return time.Time{}, false
		}
		loc = time.FixedZone("TZ", sign*(hh*3600+mm*60))
	}
	t := time.UnixMilli(ms).In(loc)
	utcYear := t.UTC().Year()
	if utcYear < 1 || utcYear > 9999 {
		return time.Time{}, false
	}
	return t, true
}

// communityPassThroughDate applies DateOutputCommunityPassThrough to an already trimmed value.
func communityPassThroughDate(s string) (string, bool) {
	if s == "" || len(s) > MaxDateInputBytes {
		return "", false
	}
	if strings.HasPrefix(s, "/Date(") {
		t, ok := parseASPNetDateValue(s)
		if !ok || t.Year() < 1970 || t.Year() > 2035 {
			return "", false
		}
		if t.Hour() == 0 && t.Minute() == 0 && t.Second() == 0 {
			return t.Format("2006-01-02"), true
		}
		return t.Format(time.RFC3339), true
	}
	if m := reISODatePrefix().FindStringSubmatch(s); len(m) >= 2 {
		return m[1], true
	}
	if m := reUSSlashDate().FindStringSubmatch(s); len(m) >= 4 {
		mo, errMo := strconv.Atoi(m[1])
		dy, errDy := strconv.Atoi(m[2])
		yr, errYr := strconv.Atoi(m[3])
		if errMo == nil && errDy == nil && errYr == nil && mo >= 1 && mo <= 12 && dy >= 1 && dy <= 31 {
			iso := fmt.Sprintf("%04d-%02d-%02d", yr, mo, dy)
			if len(m) >= 5 && m[4] != "" {
				return iso + " " + m[4], true
			}
			return iso, true
		}
	}
	return "", false
}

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

// validateDatePassThrough rejects the options `output: isoPassThrough` and `output: communityPassThrough` would silently ignore.
func validateDatePassThrough(ds *DateFormatSpec) string {
	if ds.Output != DateOutputISOPassThrough && ds.Output != DateOutputCommunityPassThrough {
		return ""
	}
	if len(ds.Layouts) > 0 || len(ds.InputLayouts) > 0 || ds.EpochUnit != "" || ds.Min != "" || ds.Max != "" {
		return "date.output " + ds.Output + " cannot be combined with layouts, inputLayouts, epochUnit, min or max"
	}
	return ""
}

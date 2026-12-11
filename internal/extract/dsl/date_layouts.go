package dsl

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

// `formatDate` layout table and range bounds (DSL v2 batch 16; PRIMITIVES-RFC "Batch 16: the date family").
//
// `date.layouts` is an ordered list of names from DateLayoutTable. FormatDateValue tries them in order and uses the
// first that parses; with `layouts` set, nothing else is tried (no built-in fallback list, no `inputLayouts`).
// `date.min` / `date.max` are inclusive UTC bounds (YYYY-MM-DD or YYYY-MM-DDTHH:MM:SSZ) compared in whole seconds;
// a parsed date outside them is invalid (empty, or the raw value under `onInvalid: keep`). Bounds work with or without `layouts`.
//
// A layout is data: one DateLayoutTable row (an epoch unit, or Go reference layouts tried in order). Adding a layout
// means adding a row here and its name to DSL_V2_DATE_LAYOUTS in hub/scripts/adapter-schema-and-docs.mjs (a hub test
// pins that both name lists match); parseDateLayouts has no per-layout code.

// Date family bounds.
const (
	// MaxDateLayouts caps `date.layouts` entries (and therefore parse attempts per value, times the row's GoLayouts).
	MaxDateLayouts = 8
	// MaxDateInputBytes caps the trimmed string a layout row parses; a longer value is invalid for every row.
	MaxDateInputBytes = 256
)

// DateLayout is one row of the `formatDate` layout table.
type DateLayout struct {
	// Name is the `date.layouts` entry.
	Name string
	// EpochUnit, when set, reads a JSON number or string as a Unix time: "s", "ms", "auto" (milliseconds when >= 1e11,
	// else seconds), or "aspNet" (`/Date(ms[±HHMM])/`). Zero, negative (except aspNet), NaN and Inf are invalid.
	EpochUnit string
	// GoLayouts are Go reference layouts tried in order with time.Parse on the trimmed string form of a JSON string
	// or number (so 20240131 as a number parses as yyyymmdd).
	GoLayouts []string
}

// DateLayoutTable lists the `date.layouts` names in documentation order. Keep each row data-only.
var DateLayoutTable = []DateLayout{
	{Name: "epoch", EpochUnit: "auto"},
	{Name: "epochSeconds", EpochUnit: "s"},
	{Name: "epochMillis", EpochUnit: "ms"},
	{Name: "aspNetDate", EpochUnit: "aspNet"},
	{Name: "rfc3339", GoLayouts: []string{time.RFC3339}},
	{Name: "rfc1123", GoLayouts: []string{time.RFC1123Z, time.RFC1123, "Mon, 2 Jan 2006 15:04:05 -0700", "Mon, 2 Jan 2006 15:04:05 MST"}},
	{Name: "rfc822", GoLayouts: []string{time.RFC822Z, time.RFC822}},
	{Name: "isoDate", GoLayouts: []string{"2006-01-02"}},
	{Name: "isoDateTimeLocal", GoLayouts: []string{"2006-01-02T15:04:05", "2006-01-02 15:04:05"}},
	{Name: "mdy", GoLayouts: []string{"1/2/2006"}},
	{Name: "mdyTime", GoLayouts: []string{"1/2/2006 15:04", "1/2/2006 15:04:05"}},
	{Name: "yyyymmdd", GoLayouts: []string{"20060102"}},
	{Name: "humanDate", GoLayouts: []string{"Jan 2, 2006", "Jan. 2, 2006", "January 2, 2006"}},
	{Name: "dayMonthYear", GoLayouts: []string{"2 Jan 2006", "2 January 2006"}},
}

var dateLayoutByName = func() map[string]*DateLayout {
	m := make(map[string]*DateLayout, len(DateLayoutTable))
	for i := range DateLayoutTable {
		m[DateLayoutTable[i].Name] = &DateLayoutTable[i]
	}
	return m
}()

// DateLayoutNames returns the table's names in order.
func DateLayoutNames() []string {
	out := make([]string, len(DateLayoutTable))
	for i, row := range DateLayoutTable {
		out[i] = row.Name
	}
	return out
}

// ValidateDateFormatSpec checks a `formatDate` step's `date` options and returns "" or a reason prefixed with
// `date.`. Mirrored by validateDateFormatV2 in hub/scripts/adapter-schema-and-docs.mjs; the shared case table
// testdata/date_layouts_validation_cases.json pins that both accept and reject the same specs.
func ValidateDateFormatSpec(ds *DateFormatSpec) string {
	if ds == nil {
		return ""
	}
	if msg := validateDatePassThrough(ds); msg != "" {
		return msg
	}
	if len(ds.Layouts) > 0 {
		if len(ds.Layouts) > MaxDateLayouts {
			return fmt.Sprintf("date.layouts must have at most %d entries", MaxDateLayouts)
		}
		if len(ds.InputLayouts) > 0 || ds.EpochUnit != "" {
			return "date.layouts cannot be combined with inputLayouts or epochUnit"
		}
		seen := make(map[string]bool, len(ds.Layouts))
		for i, name := range ds.Layouts {
			if dateLayoutByName[name] == nil {
				return fmt.Sprintf("date.layouts[%d] %q is not a known layout (%s)", i, name, strings.Join(DateLayoutNames(), ", "))
			}
			if seen[name] {
				return fmt.Sprintf("date.layouts[%d] %q is repeated", i, name)
			}
			seen[name] = true
		}
	}
	var lo, hi int64
	var hasLo, hasHi bool
	if ds.Min != "" {
		t, ok := parseDateBound(ds.Min)
		if !ok {
			return fmt.Sprintf("date.min %q must be YYYY-MM-DD or YYYY-MM-DDTHH:MM:SSZ", ds.Min)
		}
		lo, hasLo = t, true
	}
	if ds.Max != "" {
		t, ok := parseDateBound(ds.Max)
		if !ok {
			return fmt.Sprintf("date.max %q must be YYYY-MM-DD or YYYY-MM-DDTHH:MM:SSZ", ds.Max)
		}
		hi, hasHi = t, true
	}
	if hasLo && hasHi && lo > hi {
		return "date.min must not be after date.max"
	}
	return ""
}

// parseDateBound parses a `date.min` / `date.max` bound into Unix seconds. A bound is exactly `YYYY-MM-DD` or
// `YYYY-MM-DDTHH:MM:SSZ` (UTC), a calendar-valid date and time; the hub validator checks the same shape.
func parseDateBound(s string) (int64, bool) {
	layout := ""
	switch len(s) {
	case len("2006-01-02"):
		layout = "2006-01-02"
	case len("2006-01-02T15:04:05Z"):
		layout = "2006-01-02T15:04:05Z"
	default:
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case layout[i] >= '0' && layout[i] <= '9':
			if c < '0' || c > '9' {
				return 0, false
			}
		case c != layout[i]:
			return 0, false
		}
	}
	t, err := time.Parse(layout, s)
	if err != nil {
		return 0, false
	}
	return t.Unix(), true
}

// dateWithinBounds reports whether t lies inside the spec's inclusive whole-second bounds. An unparseable bound
// (the validators reject one) fails closed.
func dateWithinBounds(t time.Time, ds *DateFormatSpec) bool {
	sec := t.Unix()
	if ds.Min != "" {
		lo, ok := parseDateBound(ds.Min)
		if !ok || sec < lo {
			return false
		}
	}
	if ds.Max != "" {
		hi, ok := parseDateBound(ds.Max)
		if !ok || sec > hi {
			return false
		}
	}
	return true
}

// parseDateLayouts tries each named layout row in order and returns the first parse.
func parseDateLayouts(raw any, names []string) (time.Time, bool) {
	for _, name := range names {
		row := dateLayoutByName[name]
		if row == nil {
			continue
		}
		if row.EpochUnit == "aspNet" {
			s, ok := dateLayoutString(raw)
			if !ok {
				continue
			}
			if t, ok := parseASPNetDateValue(s); ok {
				return t.UTC(), true
			}
			continue
		}
		if row.EpochUnit != "" {
			f, ok := dateEpochFloat(raw)
			if !ok {
				continue
			}
			unit := row.EpochUnit
			if unit == "auto" {
				unit = ""
			}
			if t, ok := epochFloatToUTC(f, unit); ok {
				return t, true
			}
			continue
		}
		s, ok := dateLayoutString(raw)
		if !ok {
			continue
		}
		for _, layout := range row.GoLayouts {
			if t, err := time.Parse(layout, s); err == nil {
				return t.UTC(), true
			}
		}
	}
	return time.Time{}, false
}

// dateEpochFloat reads a JSON number, or a trimmed string strconv.ParseFloat accepts, as a finite float.
func dateEpochFloat(raw any) (float64, bool) {
	var f float64
	switch v := raw.(type) {
	case json.Number:
		g, err := v.Float64()
		if err != nil {
			return 0, false
		}
		f = g
	case float64:
		f = v
	case int:
		f = float64(v)
	case int64:
		f = float64(v)
	case string:
		s := strings.TrimSpace(v)
		if s == "" || len(s) > MaxDateInputBytes {
			return 0, false
		}
		g, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return 0, false
		}
		f = g
	default:
		return 0, false
	}
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	return f, true
}

// dateLayoutString returns the trimmed string form of a JSON string or number for a Go-layout row.
func dateLayoutString(raw any) (string, bool) {
	var s string
	switch v := raw.(type) {
	case string:
		s = v
	case json.Number:
		s = v.String()
	case float64, int, int64:
		s = ScalarToString(v)
	default:
		return "", false
	}
	s = strings.TrimSpace(s)
	if s == "" || len(s) > MaxDateInputBytes {
		return "", false
	}
	return s, true
}

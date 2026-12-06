package dsl

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// FuzzDSLDateLayouts drives the DSL v2 batch 16 `formatDate` layout table and bounds over arbitrary values, layout
// lists and bounds. Invariants: no panic; deterministic; the validator never accepts more than MaxDateLayouts
// layouts, an unknown or repeated name, or min > max; with a validated spec and `output: isoDateTime`, a non-empty
// result parses as RFC 3339 and lies inside [min, max] (whole seconds); a value over MaxDateInputBytes never parses
// through a layout row; one call finishes inside a hard time bound.
func FuzzDSLDateLayouts(f *testing.F) {
	seeds := []struct {
		raw, layouts, lo, hi string
		asNumber             bool
	}{
		{"1700000000", "epoch", "2000-01-01", "2100-01-01", true},
		{"1600000000000", "epoch", "", "", true},
		{"2024-03-01T10:00:00+02:00", "rfc3339,isoDate", "", "2030-01-01T00:00:00Z", false},
		{"Fri, 01 Mar 2024 10:00:00 GMT", "rfc1123", "", "", false},
		{"3/1/2024", "mdy,yyyymmdd,epoch", "2024-03-01", "2024-03-01", false},
		{"20240301", "epoch,yyyymmdd", "", "", true},
		{"1e300", "epoch,epochSeconds,epochMillis", "", "", false},
		{"", "isoDate,isoDate", "2100-01-01", "2000-01-01", false},
		{strings.Repeat("9", 300), "epoch", "", "", false},
		{"March 1, 2024", "humanDate,dayMonthYear,rfc822,isoDateTimeLocal,nope", "x", "", false},
	}
	for _, s := range seeds {
		f.Add(s.raw, s.layouts, s.lo, s.hi, s.asNumber)
	}
	f.Fuzz(func(t *testing.T, raw, layouts, lo, hi string, asNumber bool) {
		if len(raw) > 1<<12 || len(layouts) > 512 {
			return
		}
		var names []string
		if layouts != "" {
			names = strings.Split(layouts, ",")
		}
		spec := DateFormatSpec{Layouts: names, Min: lo, Max: hi, Output: "isoDateTime"}
		reason := ValidateDateFormatSpec(&spec)
		if reason == "" {
			if len(names) > MaxDateLayouts {
				t.Fatalf("validator accepted %d layouts", len(names))
			}
			seen := map[string]bool{}
			for _, n := range names {
				if dateLayoutByName[n] == nil || seen[n] {
					t.Fatalf("validator accepted unknown or repeated layout %q", n)
				}
				seen[n] = true
			}
		}
		var v any = raw
		if asNumber {
			v = json.Number(raw)
		}
		start := time.Now()
		got := FormatDateValue(v, &spec)
		if again := FormatDateValue(v, &spec); again != got {
			t.Fatalf("non-deterministic: %q then %q", got, again)
		}
		if d := time.Since(start); d > 2*time.Second {
			t.Fatalf("formatDate took %v", d)
		}
		if len(names) > 0 && len(strings.TrimSpace(raw)) > MaxDateInputBytes && got != "" {
			t.Fatalf("over-long value %d bytes parsed to %q", len(raw), got)
		}
		if reason != "" || got == "" {
			return
		}
		ts, err := time.Parse(time.RFC3339, got)
		if err != nil {
			t.Fatalf("isoDateTime output %q does not parse: %v", got, err)
		}
		if lo != "" {
			if b, _ := parseDateBound(lo); ts.Unix() < b {
				t.Fatalf("%q below min %q", got, lo)
			}
		}
		if hi != "" {
			if b, _ := parseDateBound(hi); ts.Unix() > b {
				t.Fatalf("%q above max %q", got, hi)
			}
		}
	})
}

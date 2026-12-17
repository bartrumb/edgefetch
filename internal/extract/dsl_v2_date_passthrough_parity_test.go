package extract

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/bartrumb/edgefetch/v2/internal/extract/dsl"
)

// isoPassThroughSeeds covers each branch of normalizeISODateWave2a: date-only, every pass-through layout, an
// invalid calendar day, an ISO prefix that fails every layout, the RFC fallbacks and junk.
var isoPassThroughSeeds = []string{
	"2024-02-29", "2023-02-29", "2024-13-01", "2024-01-15T10:20:30Z", "2024-01-15T10:20:30.123456789+05:30",
	"2024-01-15T10:20:30+0530", "2024-01-15T10:20:30.5-0700", "2024-01-15T10:20:30", "2024-01-15T10:20",
	"2024-01-15 10:20:30", "2024-01-15 10:20", "2024-01-15 10:20:30 extra", "2024-01-15T25:00:00Z",
	"2024-01-15Tjunk", "Mon, 02 Jan 2006 15:04:05 MST", "Mon, 02 Jan 2006 15:04:05 -0700",
	"02 Jan 06 15:04 MST", "02 Jan 06 15:04 -0700", "2006-01-02T15:04:05.999+07:00", "yesterday", "", "   ",
	"0000-01-01", "2024-1-5", "2024-01-15t10:20:30z", "<b>2024-01-15</b>",
}

// TestFormatDateISOPassThroughMatchesWave2a pins `formatDate` `output: isoPassThrough` (after `plainField 64`,
// as migrated routes chain it) to the legacy normalizeISODateWave2a.
func TestFormatDateISOPassThroughMatchesWave2a(t *testing.T) {
	for _, s := range isoPassThroughSeeds {
		if got, want := dslISOPassThrough(s), normalizeISODateWave2a(s); got != want {
			t.Errorf("isoPassThrough(%q) = %q, legacy %q", s, got, want)
		}
	}
}

func dslISOPassThrough(s string) string {
	return dsl.FormatDateValue(SanitizeSchemaPlainField(s, 64), &dsl.DateFormatSpec{Output: dsl.DateOutputISOPassThrough})
}

// FuzzFormatDateISOPassThroughParity: for any input up to 512 bytes, isoPassThrough after plainField equals the
// legacy normalizer, and the output is valid UTF-8 no longer than the sanitized input or an RFC 3339 rendering.
func FuzzFormatDateISOPassThroughParity(f *testing.F) {
	for _, s := range isoPassThroughSeeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if len(s) > 512 {
			return
		}
		got := dslISOPassThrough(s)
		if want := normalizeISODateWave2a(s); got != want {
			t.Fatalf("isoPassThrough(%q) = %q, legacy %q", s, got, want)
		}
		if !utf8.ValidString(got) || len(got) > 64 || strings.ContainsAny(got, "\r\n") {
			t.Fatalf("bad output %q", got)
		}
	})
}

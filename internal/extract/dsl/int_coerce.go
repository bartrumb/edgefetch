package dsl

import (
	"math"
	"strconv"
	"strings"
)

// `toInt` step bounds.
const (
	// MaxToIntInputBytes caps the value one toInt step reads; a longer value coerces to "".
	MaxToIntInputBytes = 4096
)

// evalToIntStep coerces in to a base-10 int64 string, or "" when it is not one:
//
//   - mode "strict" (the default): Unicode-trimmed, then strconv.ParseInt(s, 10, 64), so an optional sign and
//     ASCII digits only ("12", "+12", "-3"); "1.5", "1e3", "0x10" and "1_000" read "";
//   - mode "truncate": as strict, else strconv.ParseFloat(s, 64) truncated toward zero, when finite and inside
//     the int64 range ("30.9" reads "30", "1e3" reads "1000", "1e400" and "NaN" read ""). ParseFloat also reads
//     Go numeric-literal forms ("1_000", "0x1p4"), which a JSON number never holds.
//
// Inputs over MaxToIntInputBytes read "". One pass over a bounded input, so the step is O(len(in)).
func evalToIntStep(in string, st StepSpec) string {
	if len(in) > MaxToIntInputBytes {
		return ""
	}
	s := strings.TrimSpace(in)
	if s == "" {
		return ""
	}
	if i, err := strconv.ParseInt(s, 10, 64); err == nil {
		return strconv.FormatInt(i, 10)
	}
	if st.Mode != "truncate" {
		return ""
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return ""
	}
	t := math.Trunc(f)
	// float64(math.MaxInt64) rounds up to 2^63, which is already out of range.
	if t < math.MinInt64 || t >= math.MaxInt64 {
		return ""
	}
	return strconv.FormatInt(int64(t), 10)
}

// safeFloatToInt64 converts f to int64 only when f is finite and in [-2^63, 2^63).
// float64(math.MaxInt64) rounds up to 0x1p63 and overflows int64, so the upper bound is strict.
func safeFloatToInt64(f float64) (int64, bool) {
	if math.IsNaN(f) || math.IsInf(f, 0) || f < -0x1p63 || f >= 0x1p63 {
		return 0, false
	}
	return int64(f), true
}

// ValidateToIntStep checks a `toInt` step: mode must be "", "strict" or "truncate".
func ValidateToIntStep(st StepSpec) string {
	switch st.Mode {
	case "", "strict", "truncate":
		return ""
	}
	return `toInt.mode must be "strict" or "truncate"`
}

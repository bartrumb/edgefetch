package extract

import "math"

const (
	maxSafeEpochSecsExtract   = 253402300799     // 9999-12-31T23:59:59Z
	maxSafeEpochMillisExtract = 253402300799999  // 9999-12-31T23:59:59.999Z
	maxSafeFormattedInt64     = 9007199254740991 // 2^53 - 1, exact IEEE-754 integer bound
)

// safeFloatToInt64 converts f to int64 only when f is finite and in [-2^63, 2^63).
// float64(math.MaxInt64) rounds up to 0x1p63 and overflows int64, so the upper bound is strict.
func safeFloatToInt64(f float64) (int64, bool) {
	if math.IsNaN(f) || math.IsInf(f, 0) || f < -0x1p63 || f >= 0x1p63 {
		return 0, false
	}
	return int64(f), true
}

// safeFloatToInt converts f to int only when f is finite and fits inside both
// int64 ([-2^63, 2^63)) and the platform [math.MinInt, math.MaxInt] range.
func safeFloatToInt(f float64) (int, bool) {
	n, ok := safeFloatToInt64(f)
	if !ok || n < int64(math.MinInt) || n > int64(math.MaxInt) {
		return 0, false
	}
	return int(n), true
}

// safeRoundInt64 rounds f to the nearest int64 when finite and within the exact IEEE-754 integer range.
func safeRoundInt64(f float64) (int64, bool) {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	r := math.Round(f)
	if r < -maxSafeFormattedInt64 || r > maxSafeFormattedInt64 {
		return 0, false
	}
	return int64(r), true
}

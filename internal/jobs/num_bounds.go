package jobs

import "math"

const (
	// Years 0001-01-01T00:00:00Z .. 9999-12-31T23:59:59.999Z in Unix milliseconds.
	minSafeUnixMilli = -62135596800000.0
	maxSafeUnixMilli = 253402300799999.0
	msPerDay         = int64(86_400_000)
)

// finiteInt64 converts f to int64 only when f is finite and strictly within int64 range.
// float64(math.MaxInt64) rounds up to 2^63, so the upper bound check must be strictly < 0x1p63.
func finiteInt64(f float64) (int64, bool) {
	if math.IsNaN(f) || math.IsInf(f, 0) || f < -0x1p63 || f >= 0x1p63 {
		return 0, false
	}
	return int64(f), true
}

// finiteInt converts f to int only when f is finite and fits in the platform int width.
func finiteInt(f float64) (int, bool) {
	n, ok := finiteInt64(f)
	if !ok || int64(int(n)) != n {
		return 0, false
	}
	return int(n), true
}

// finiteUnixMilli converts a millisecond timestamp float to int64 only within RFC3339 calendar years 0001..9999.
func finiteUnixMilli(f float64) (int64, bool) {
	if math.IsNaN(f) || math.IsInf(f, 0) || f < minSafeUnixMilli || f > maxSafeUnixMilli {
		return 0, false
	}
	return int64(f), true
}

// safeDaysCutoffMs returns nowMs - days*86_400_000 without int64 overflow or underflow.
func safeDaysCutoffMs(nowMs int64, days int) int64 {
	if days <= 0 {
		return nowMs
	}
	d := int64(days)
	if d > math.MaxInt64/msPerDay {
		return math.MinInt64
	}
	span := d * msPerDay
	if nowMs < math.MinInt64+span {
		return math.MinInt64
	}
	return nowMs - span
}

// safeDaysCutoffMsFloat returns nowMs - days*86_400_000 for float64 days without overflow, underflow, or NaN/Inf issues.
func safeDaysCutoffMsFloat(nowMs int64, days float64) int64 {
	if math.IsNaN(days) || days <= 0 {
		return nowMs
	}
	if math.IsInf(days, 1) {
		return math.MinInt64
	}
	spanF := days * float64(msPerDay)
	span, ok := finiteInt64(spanF)
	if !ok || span <= 0 {
		return math.MinInt64
	}
	if nowMs < math.MinInt64+span {
		return math.MinInt64
	}
	return nowMs - span
}

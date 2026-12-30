package company

import "math"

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
	if !ok {
		return 0, false
	}
	if int64(int(n)) != n {
		return 0, false
	}
	return int(n), true
}

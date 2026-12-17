package dsl

import (
	"regexp"
	"strconv"
	"strings"
)

// ── PRIMITIVES-RFC P9 extension: `max` / `min` list aggregation (DSL v2 batch 23) ──
//
// `{op: max, type: T}` and `{op: min, type: T}` reduce a list to its greatest or least element. They are list
// aggregations like `count` and `sum`, and read their list the same way:
//
//   - as the first step of a var with `paths`, the raw selected value: an array, or a P5 `[*]` fan-out kept as the
//     whole list (varKeepsFanOutList). A lone scalar is a one-element list.
//   - as the first step of a var with P4 `each`, the kept element results before any join. `limit` still counts
//     kept results; without it the list is bounded by MaxAggregateItems instead of MaxEachItems, because the output
//     is one value. A var whose first step is `max` / `min` cannot set `join` or `itemWrap`.
//   - at any later step, the current value: the list from `split` or `regex` `mode: findAll`, or a scalar as a
//     one-element list.
//
// Elements are scalars (strings, numbers, booleans), trimmed; blank elements, objects and arrays are skipped, and
// at most MaxAggregateItems elements are read. The result is the chosen element's trimmed text, or "" when no
// element qualifies. Ties keep the first element in list order. `type` picks the order:
//
//   - `str` (the default): bytewise.
//   - `num`: the element as a finite number (as `sort` `type: num`); other elements are skipped.
//   - `date`: ParseNormalizedDate to the millisecond (as `sort` `type: date`); other elements are skipped.
//   - `version`: P9 version precedence (CompareParsedVersions); elements that do not parse are skipped.
//   - `semverCore`: the core-then-stability order below. It orders every string, so nothing is skipped.
//
// Each element is parsed once and the reduction is one pass, so a step is O(total element bytes).
//
// semverCore is the order the wave2d developer-registry formatters used (wave2dDevCompareVersions):
//
//   - core: the trimmed text after one optional leading "v" or "V", up to the first "-" or "+", split on ".".
//     It parses when it has 1..MaxSemverCoreSegments segments, each one or more ASCII digits whose value fits in
//     an int64 ("1.2.3", "v2", "2024.11.15.1"). "1.2.3.rc1", "1_beta" and "1.2.3.4.5.6.7" do not parse.
//   - pre-release: the trimmed text matches semverCorePrereleasePattern: one of alpha, beta, rc, dev, pre,
//     preview, nightly, canary, snapshot (any case), at the start or after "-", "." or "_", and followed by
//     "-", ".", "_", a digit or the end ("1.0.0-rc.1", "2.0.0.beta2", "3.1-dev"; not "1.0.0a1" or "1.0-rcx").
//   - order: a value whose core parses ranks above one whose core does not. Two parsed cores compare numerically
//     segment by segment (a missing segment is 0, so "1.0" and "1.0.0" tie here), then a stable value ranks
//     above a pre-release, then the texts compare bytewise. Two unparsed cores compare bytewise.
//
// semverCore is a total order, so `max` over a set does not depend on element order. Unlike P9 `version` it
// compares pre-release tags bytewise ("rc.10" < "rc.2"), keeps post-release qualifiers in the bytewise tie-break,
// and caps the core at six segments. Use it to reproduce output that was defined by that order; prefer
// `version` for new specs.

// P9 list aggregation bounds.
const (
	// MaxAggregateItems caps the elements one `max` / `min` step reads.
	MaxAggregateItems = MaxCollectionItems
	// MaxSemverCoreSegments caps the numeric core segments of a semverCore value.
	MaxSemverCoreSegments = 6
)

// semverCorePrereleasePattern is the semverCore pre-release test. It equals the wave2d formatters' pattern, so a
// spec can filter "stable" values with `{op: matches, value: <this>, not: true}` and agree with the order.
const semverCorePrereleasePattern = `(?i)(?:^|[-._])(?:alpha|beta|rc|dev|pre|preview|nightly|canary|snapshot)(?:[-._0-9]|$)`

var semverCorePrereleaseRx = regexp.MustCompile(semverCorePrereleasePattern)

// SemverCorePrereleasePattern returns the semverCore pre-release RE2 pattern (for specs and tests).
func SemverCorePrereleasePattern() string { return semverCorePrereleasePattern }

// AggregateTypes lists the accepted `max` / `min` `type` values ("" means str).
var aggregateTypes = []string{"str", "num", "date", "version", "semverCore"}

// AggregateTypes exposes the accepted `type` values for the compiler-agreement test.
func AggregateTypes() []string { return append([]string(nil), aggregateTypes...) }

// Validation messages shared with validateAggregateStepV2 in hub/scripts/adapter-schema-and-docs.mjs.
const (
	AggregateErrType     = `type must be one of str, num, date, version, semverCore`
	AggregateErrTypeOnly = `type is only valid on max and min`
	AggregateErrJoin     = `a var whose first step is max or min cannot set join or itemWrap`
)

// IsAggregateOp reports whether op is a P9 list aggregation step (`max` / `min`).
func IsAggregateOp(op string) bool { return op == "max" || op == "min" }

// ValidateAggregateStep checks the `type` option ("" when valid). It runs for every step: `type` is rejected
// on any op other than max and min.
func ValidateAggregateStep(st StepSpec) string {
	if !IsAggregateOp(st.Op) {
		if st.Type != "" {
			return AggregateErrTypeOnly
		}
		return ""
	}
	if st.Type == "" || containsString(aggregateTypes, st.Type) {
		return ""
	}
	return AggregateErrType
}

// ValidateAggregateVar rejects `join` / `itemWrap` on a var whose first step aggregates its list: the list
// never reaches the join, so the option would be silently ignored.
func ValidateAggregateVar(v VarSpec) string {
	if len(v.Steps) > 0 && IsAggregateOp(v.Steps[0].Op) && (v.Join != "" || v.ItemWrap != "") {
		return AggregateErrJoin
	}
	return ""
}

// eachAggregateStep returns the aggregation that consumes an `each` var's element results, or nil.
func eachAggregateStep(spec VarSpec) *StepSpec {
	if spec.Each != nil && len(spec.Steps) > 0 && IsAggregateOp(spec.Steps[0].Op) {
		return &spec.Steps[0]
	}
	return nil
}

// semverCoreKey is one parsed semverCore value.
type semverCoreKey struct {
	ok   bool
	core []int64
	pre  bool
	text string
}

// parseSemverCore parses s by the semverCore grammar in linear time.
func parseSemverCore(s string) semverCoreKey {
	t := strings.TrimSpace(s)
	k := semverCoreKey{text: s, pre: t != "" && semverCorePrereleaseRx.MatchString(t)}
	if t != "" && (t[0] == 'v' || t[0] == 'V') {
		t = t[1:]
	}
	if i := strings.IndexAny(t, "-+"); i >= 0 {
		t = t[:i]
	}
	if t == "" {
		return k
	}
	if strings.Count(t, ".") >= MaxSemverCoreSegments {
		return k
	}
	parts := strings.Split(t, ".")
	core := make([]int64, 0, len(parts))
	for _, seg := range parts {
		if !isAllDigits(seg) {
			return k
		}
		n, err := strconv.ParseInt(seg, 10, 64)
		if err != nil {
			return k
		}
		core = append(core, n)
	}
	k.ok = true
	k.core = core
	return k
}

// compareSemverCoreKeys orders two parsed semverCore values (see the package comment above).
func compareSemverCoreKeys(a, b semverCoreKey) int {
	if a.ok != b.ok {
		if a.ok {
			return 1
		}
		return -1
	}
	if a.ok {
		n := len(a.core)
		if len(b.core) > n {
			n = len(b.core)
		}
		for i := 0; i < n; i++ {
			var va, vb int64
			if i < len(a.core) {
				va = a.core[i]
			}
			if i < len(b.core) {
				vb = b.core[i]
			}
			if va != vb {
				if va > vb {
					return 1
				}
				return -1
			}
		}
		if a.pre != b.pre {
			if !a.pre {
				return 1
			}
			return -1
		}
	}
	return strings.Compare(a.text, b.text)
}

// CompareSemverCore orders two strings by semverCore. It is a total order on all strings.
func CompareSemverCore(a, b string) int {
	return compareSemverCoreKeys(parseSemverCore(a), parseSemverCore(b))
}

// IsSemverCorePrerelease reports whether s is a semverCore pre-release.
func IsSemverCorePrerelease(s string) bool {
	t := strings.TrimSpace(s)
	return t != "" && semverCorePrereleaseRx.MatchString(t)
}

// aggregateElements normalizes the aggregated value into its element list: an array is used as-is, nil yields
// nothing and any other value is a one-element list.
func aggregateElements(raw any) []any {
	switch t := raw.(type) {
	case nil:
		return nil
	case []any:
		return t
	case []string:
		out := make([]any, len(t))
		for i, s := range t {
			out[i] = s
		}
		return out
	default:
		return []any{raw}
	}
}

// aggregateCandidate is one element with its parsed order key.
type aggregateCandidate struct {
	text string
	num  float64
	ver  ParsedVersion
	core semverCoreKey
}

// EvalAggregate returns the greatest (`max`) or least (`min`) element of raw by st.Type, or "".
func EvalAggregate(raw any, st StepSpec) string {
	wantMax := st.Op != "min"
	var best aggregateCandidate
	have := false
	for i, el := range aggregateElements(raw) {
		if i >= MaxAggregateItems {
			break
		}
		switch el.(type) {
		case map[string]any, []any, nil:
			continue
		}
		text := strings.TrimSpace(ScalarToString(el))
		if text == "" {
			continue
		}
		c := aggregateCandidate{text: text}
		switch st.Type {
		case "num":
			f, ok := ValueToFloat(el)
			if !ok {
				continue
			}
			c.num = f
		case "date":
			tm, ok := ParseNormalizedDate(el, nil, "")
			if !ok {
				continue
			}
			c.num = float64(tm.UnixMilli())
		case "version":
			c.ver = ParseVersion(text)
			if !c.ver.OK {
				continue
			}
		case "semverCore":
			c.core = parseSemverCore(text)
		}
		if !have {
			best, have = c, true
			continue
		}
		cmp := compareAggregateCandidates(c, best, st.Type)
		if (wantMax && cmp > 0) || (!wantMax && cmp < 0) {
			best = c
		}
	}
	if !have {
		return ""
	}
	return best.text
}

func compareAggregateCandidates(a, b aggregateCandidate, typ string) int {
	switch typ {
	case "num", "date":
		switch {
		case a.num > b.num:
			return 1
		case a.num < b.num:
			return -1
		}
		return 0
	case "version":
		return CompareParsedVersions(a.ver, b.ver)
	case "semverCore":
		return compareSemverCoreKeys(a.core, b.core)
	}
	return strings.Compare(a.text, b.text)
}

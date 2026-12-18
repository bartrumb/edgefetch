package dsl

import "strings"

// SemverCorePrereleasePattern returns the semverCore pre-release RE2 pattern (for specs and tests).
func SemverCorePrereleasePattern() string { return semverCorePrereleasePattern }

// CompareSemverCore orders two strings by semverCore. It is a total order on all strings.
func CompareSemverCore(a, b string) int {
	return compareSemverCoreKeys(parseSemverCore(a), parseSemverCore(b))
}

// IsSemverCorePrerelease reports whether s is a semverCore pre-release.
func IsSemverCorePrerelease(s string) bool {
	t := strings.TrimSpace(s)
	return t != "" && semverCorePrereleaseRx.MatchString(t)
}

// resolveAutoColumnKeys returns the ordered candidate keys of one key source, before `maxCols`:
//   - firstRowKeys: the first row's keys, sorted (`order: document`: in source order when docKeys traces the row);
//   - unionKeysFirstN: the keys of the first `firstN` rows in first-seen order, each row's keys visited sorted;
//   - labels: the keys of the labels map that the first row has, sorted.
//
// `pinFirst` keys that are candidates then move to the front, in pinFirst order. docKeys may be nil.
func resolveAutoColumnKeys(src AutoColumnsKeySource, rows []map[string]any, labels map[string]any, docKeys func(map[string]any) []string) []string {
	return resolveAutoColumnKeysWithTuple(src, rows, labels, docKeys, nil)
}

// CheckWAFProbe evaluates `guard.rejectWafProbe` against an already-lowercased 64 KiB body prefix.
// Embedded `cf-turnstile` form widgets on >= 32 KiB content pages (e.g. report/feedback modals) are exempted
// unless another challenge marker is present, matching the page guards' `GateTurnstileBodyMaxB = 32768`.
func CheckWAFProbe(lowProbe64K string) bool {
	return CheckWAFProbeOpts(lowProbe64K, false)
}

// collectionSourceRows resolves the `arrayPath` / `arrayPaths` (+ `asArray`, `scalarRows`, `tupleRows`) source: the first
// candidate that yields at least one row wins. With a single legacy `arrayPath` and neither option this is
// exactly the pre-P6 behaviour.
func collectionSourceRows(rootObj map[string]any, cp CollectionPipelineSpec) []map[string]any {
	rows, _ := collectionSourceRowsWithTuple(rootObj, cp, nil)
	return rows
}

func ApplySort(items []map[string]any, keys []SortKeySpec) []map[string]any {
	return ApplySortWithOptions(items, keys, nil, nil)
}

func runCollectionPipeline(rootObj map[string]any, cp CollectionPipelineSpec, params map[string]string, varLookup func(string) string) []map[string]any {
	return runCollectionPipelineWithHooks(rootObj, cp, params, varLookup, nil)
}

func runCollectionPipelineWithHooks(rootObj map[string]any, cp CollectionPipelineSpec, params map[string]string, varLookup func(string) string, hooks *SanitizerHooks) []map[string]any {
	rows, _ := runCollectionPipelineWithTuple(rootObj, cp, params, varLookup, hooks)
	return rows
}

// CheckNegativeHTMLShell inspects URL soft-404/auth paths, `<title>` / `<h1>` error/WAF/maintenance/generic
// shell markers, adapter-scoped `genericTitles`, and empty CSR mount shells (`<div id="root"></div>`) in O(n)
// bounded time with zero regular expressions.
func CheckNegativeHTMLShell(rawHTML, rawURL string, genericTitles, extraNotFound, pathExemptions []string) bool {
	return checkNegativeHTMLShell(rawHTML, rawURL, genericTitles, extraNotFound, pathExemptions, false)
}

func readHTMLSource(input Input, spec *HTMLSourceSpec, opts ExecuteOptions, vc *variantEvalCache) (*stage1Result, bool) {
	return readHTMLSourceWithEmit(input, spec, EmitSpec{}, opts, vc)
}

// buildRecord expands one record from string templates (`fields`) and typed overrides (`types`).
// Keys are the union of both maps. `obj` is the row (sections) or active root (emit) used by `path`.
func buildRecord(fields map[string]string, types map[string]RecordTypeSpec, keepEmpty bool, lookup func(string) string, obj any) map[string]any {
	return buildRecordWithOpts(fields, types, keepEmpty, lookup, obj, "", ExecuteOptions{})
}

// readJSObject evaluates one P26 entry: the object from the first locator that yields one, else nil.
func readJSObject(body string, spec HTMLJSObjectSpec) map[string]any {
	spec.AllowArray = false
	obj, _ := readJSValue(body, spec).(map[string]any)
	return obj
}

// readJSValue evaluates one P26 entry: a map[string]any (or []any when spec.AllowArray is true) from the first
// locator that yields one, else nil.
func readJSValue(body string, spec HTMLJSObjectSpec) any { return readJSValueWith(body, spec, nil) }

func readJSValueWith(body string, spec HTMLJSObjectSpec, jsLiteral func(string) (string, bool)) any {
	if spec.NextFlight {
		body = nextFlightText(body)
	}
	return readJSValueIn(body, spec, jsLiteral)
}

// CompareVersions orders two strings by P9 precedence. Values that parse sort above values that do not;
// two values that do not parse compare equal.
func CompareVersions(a, b string) int {
	pa, pb := ParseVersion(a), ParseVersion(b)
	switch {
	case pa.OK && pb.OK:
		return CompareParsedVersions(pa, pb)
	case pa.OK:
		return 1
	case pb.OK:
		return -1
	}
	return 0
}

// NewLazySpec wraps an already decoded spec. The spec stays resident (it has no bytes to re-decode from).
func NewLazySpec(s Spec) *LazySpec {
	return &LazySpec{pinned: &s}
}

// LazySpecCacheStats reports the number of decoded specs held and the total decodes so far.
func LazySpecCacheStats() (resident int, decodes uint64) {
	lazySpecCache.mu.Lock()
	defer lazySpecCache.mu.Unlock()
	return lazySpecCache.order.Len(), lazySpecCache.decodes
}

// SetLazySpecCacheCapacity changes the LRU bound (minimum 1), evicting as needed, and returns the old bound.
func SetLazySpecCacheCapacity(n int) int {
	if n < 1 {
		n = 1
	}
	c := lazySpecCache
	c.mu.Lock()
	defer c.mu.Unlock()
	old := c.capacity
	c.capacity = n
	for c.order.Len() > c.capacity {
		back := c.order.Back()
		ev := back.Value.(*LazySpec)
		c.order.Remove(back)
		ev.decoded, ev.elem = nil, nil
	}
	return old
}

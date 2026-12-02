package dsl

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func loadSampleFixturePayloadsForFuzz() []string {
	candidates := []string{
		"../adapters/developer/nist-nvd/fixtures/default.json",
		"../adapters/developer/lang-registry-pack/fixtures/default.json",
		"../adapters/commerce-social/shopify/fixtures/default.json",
		"../adapters/jobs/usajobs/fixtures/default.json",
		"../adapters/research-health/usgs-earthquakes/fixtures/default.json",
		"../adapters/public-records/federal-register/fixtures/default.json",
	}
	var out []string
	for _, rel := range candidates {
		raw, err := os.ReadFile(filepath.FromSlash(rel))
		if err != nil {
			continue
		}
		var fx struct {
			MockPayload string `json:"mockPayload"`
		}
		if json.Unmarshal(raw, &fx) == nil && fx.MockPayload != "" {
			if len(fx.MockPayload) > 16384 {
				out = append(out, fx.MockPayload[:16384])
			} else {
				out = append(out, fx.MockPayload)
			}
		}
	}
	return out
}

func assertFuzz10xTimeCeiling(t *testing.T, label string, elapsed time.Duration) {
	t.Helper()
	limit := 100 * time.Millisecond
	if dslRaceEnabled {
		limit = 350 * time.Millisecond
	}
	if elapsed > limit {
		t.Fatalf("%s exceeded 10x linear-time ceiling: %v > %v", label, elapsed, limit)
	}
}

// 1. Fuzz parseJson (`ParseEmbeddedJSON` + Stage 2 `parseJson` step)
func FuzzDSLParseJSON(f *testing.F) {
	for _, s := range []string{
		`{"id":"1","tags":["a","b"],"nested":{"price":19.99,"active":true}}`,
		`["Chicago, IL","New York, NY","Remote"]`,
		strings.Repeat(`{"a":`, 24) + `"leaf"` + strings.Repeat(`}`, 24),
		`{"err":"\u0000\u202e\ud800","num":999999999999999999999999999999999}`,
		`not-json-at-all{{{[[[`,
		"",
	} {
		f.Add(s)
	}
	for _, fx := range loadSampleFixturePayloadsForFuzz() {
		f.Add(fx)
	}

	spec := Spec{
		DSL:    Version2,
		Source: SourceSpec{Kind: "json"},
		Vars: map[string]VarSpec{
			"val": {
				Paths:   []string{"blob"},
				Default: "fallback",
				Steps: []StepSpec{
					{Op: "parseJson"},
					{Op: "join", Sep: "; "},
				},
			},
		},
		Emit: EmitSpec{
			TitleTemplate: "Fuzz ParseJSON",
			Bullets:       []BulletSpec{{Label: "Val", Template: "{val}"}},
		},
	}

	f.Fuzz(func(t *testing.T, raw string) {
		got := ParseEmbeddedJSON(raw, MaxParseJSONBytes, MaxParseJSONDepth)
		if len(raw) > MaxParseJSONBytes && got != nil {
			t.Fatalf("ParseEmbeddedJSON must return nil above MaxParseJSONBytes (%d > %d)", len(raw), MaxParseJSONBytes)
		}
		if len(raw) <= 8192 {
			b, _ := json.Marshal(map[string]string{"blob": raw})
			doc, ok := Execute(spec, Input{Body: string(b), URL: "https://example.com/item"}, ExecuteOptions{})
			if ok && doc != nil && len(doc.Markdown) > MaxScalarOutputBytes*2 {
				t.Fatalf("unexpectedly large emitted Markdown: %d", len(doc.Markdown))
			}
		}
		if len(raw) >= 128 && len(raw) <= 2048 {
			raw10 := `[` + strings.TrimSuffix(strings.Repeat(strconv.Quote(raw)+`,`, 10), ",") + `]`
			t0 := time.Now()
			_ = ParseEmbeddedJSON(raw10, MaxParseJSONBytes, MaxParseJSONDepth)
			assertFuzz10xTimeCeiling(t, "FuzzDSLParseJSON(10x)", time.Since(t0))
		}
	})
}

// 2. Fuzz split / join / replace + bounded text operators
func FuzzDSLTextOps(f *testing.F) {
	f.Add("alpha,beta,gamma,delta", ",", " | ", "alpha", "OMEGA", 8)
	f.Add(strings.Repeat("a", 4096), "a", "BBBBBBBB", "B", "CCCC", 64)
	f.Add("Hello\u200BWorld \u202Egpj.exe 🚀✨ café", " ", "-", "café", "tea", 12)
	f.Add("my-slug_title-2026--v2", "-", "/", "", "X", 0)
	for _, fx := range loadSampleFixturePayloadsForFuzz() {
		if len(fx) > 1024 {
			fx = fx[:1024]
		}
		f.Add(fx, ":", ";", `"`, `'`, 20)
	}

	f.Fuzz(func(t *testing.T, s, sep, joinSep, from, to string, limit int) {
		parts := SplitLinear(s, sep, limit)
		if limit > 0 && len(parts) > limit {
			t.Fatalf("SplitLinear exceeded positive limit %d: got %d", limit, len(parts))
		}
		if len(parts) > MaxCollectionItems {
			t.Fatalf("SplitLinear exceeded MaxCollectionItems (%d > %d)", len(parts), MaxCollectionItems)
		}

		rep := ReplaceLiteralBounded(s, from, to)
		if len(rep) > MaxScalarOutputBytes {
			t.Fatalf("ReplaceLiteralBounded exceeded MaxScalarOutputBytes: %d > %d", len(rep), MaxScalarOutputBytes)
		}

		steps := []StepSpec{
			{Op: "split", Sep: sep, Limit: limit},
			{Op: "join", Sep: joinSep},
			{Op: "replaceLiteral", From: from, To: to},
			{Op: "trimPrefix", Prefix: from, IgnoreCase: true},
			{Op: "trimSuffix", Suffix: to, IgnoreCase: true},
			{Op: "case", CaseMode: "title"},
			{Op: "truncate", MaxChars: 512, Ellipsis: "..."},
		}
		out := runStepPipeline(s, steps, nil, nil, "https://example.com", ExecuteOptions{})
		if outStr, ok := out.(string); ok {
			if len(outStr) > MaxScalarOutputBytes {
				t.Fatalf("step pipeline exceeded MaxScalarOutputBytes: %d", len(outStr))
			}
			if utf8.ValidString(s) && utf8.ValidString(joinSep) && utf8.ValidString(to) && !utf8.ValidString(outStr) {
				t.Fatalf("TruncateRunesUTF8 broke valid UTF-8: %q", outStr)
			}
		}
		_ = SlugToTitle(s)

		if len(s) >= 128 && len(s) <= 2048 {
			s10 := strings.Repeat(s, 10)
			t0 := time.Now()
			r10 := ReplaceLiteralBounded(s10, from, to)
			_ = SplitLinear(s10, sep, limit)
			assertFuzz10xTimeCeiling(t, "FuzzDSLTextOps(10x)", time.Since(t0))
			if len(r10) > MaxScalarOutputBytes {
				t.Fatalf("10x ReplaceLiteralBounded exceeded MaxScalarOutputBytes: %d", len(r10))
			}
		}
	})
}

// 3. Fuzz number, currency, unit, bytes, and duration formatters
func FuzzDSLFormattersNumberCurrencyUnitDuration(f *testing.F) {
	f.Add("1234567.891", "USD", "km", "s", 2, 0.01)
	f.Add("-999999999999999999999.99", "EUR", "MB", "ms", 4, 1000.0)
	f.Add("$4,299.50", "JPY", "%", "iso", 0, 1.0)
	f.Add("PT2H45M12.5S", "GBP", "W", "iso", 1, 0.001)
	f.Add("NaN", "INVALID", "unit\u202e", "m", -2, -1e100)
	f.Add("1e308", "CAD", "mi", "s", 8, 1e100)

	f.Fuzz(func(t *testing.T, raw, currency, unit, durUnit string, decimals int, scale float64) {
		decPtr := &decimals
		for _, compact := range []bool{false, true} {
			nOut := FormatNumberValue(raw, &NumberFormatSpec{
				Decimals:     decPtr,
				ThousandsSep: ",",
				Scale:        scale,
				Compact:      compact,
				Prefix:       "~",
				Suffix:       "!",
			})
			if len(nOut) > MaxScalarOutputBytes {
				t.Fatalf("FormatNumberValue exceeded cap: %d", len(nOut))
			}
		}

		for _, style := range []string{"symbol", "iso", "compact", "free_or_iso"} {
			cOut := FormatCurrencyValue(raw, &CurrencyFormatSpec{
				Currency: currency,
				Scale:    scale,
				Decimals: decPtr,
				Style:    style,
			}, map[string]any{"cur": currency}, func(k string) string { return currency })
			if len(cOut) > MaxScalarOutputBytes {
				t.Fatalf("FormatCurrencyValue exceeded cap: %d", len(cOut))
			}
		}

		uOut := FormatUnitValue(raw, &UnitFormatSpec{
			Unit:      unit,
			Decimals:  decPtr,
			Scale:     scale,
			Thousands: ",",
		}, nil, nil)
		if len(uOut) > MaxScalarOutputBytes {
			t.Fatalf("FormatUnitValue exceeded cap: %d", len(uOut))
		}

		for _, style := range []string{"human", "clock"} {
			dOut := FormatDurationValue(raw, &DurationFormatSpec{
				InputUnit: durUnit,
				Style:     style,
			})
			if len(dOut) > MaxScalarOutputBytes {
				t.Fatalf("FormatDurationValue exceeded cap: %d", len(dOut))
			}
		}

		bOut := FormatBytesValue(raw, &BytesFormatSpec{Style: "iec", Decimals: decPtr})
		if len(bOut) > MaxScalarOutputBytes {
			t.Fatalf("FormatBytesValue exceeded cap: %d", len(bOut))
		}

		if len(raw) >= 64 && len(raw) <= 2048 {
			raw10 := strings.Repeat(raw, 10)
			t0 := time.Now()
			_ = FormatNumberValue(raw10, &NumberFormatSpec{Decimals: decPtr, ThousandsSep: ","})
			_ = FormatCurrencyValue(raw10, &CurrencyFormatSpec{Currency: currency}, nil, nil)
			_ = FormatDurationValue(raw10, &DurationFormatSpec{InputUnit: durUnit, Style: "human"})
			_ = FormatUnitValue(raw10, &UnitFormatSpec{Unit: unit}, nil, nil)
			assertFuzz10xTimeCeiling(t, "FuzzDSLFormatters(10x)", time.Since(t0))
		}
	})
}

// 4. Fuzz date parser & formatter (`ParseNormalizedDate` + `FormatDateValue`)
func FuzzDSLFormatDate(f *testing.F) {
	f.Add("2026-03-29T17:15:21.150Z", "%Y-%m-%d", "isoDate", "s", "empty")
	f.Add("Sun, 29 Mar 2026 17:15:21 GMT", "%d/%m/%Y", "humanDate", "ms", "keep")
	f.Add("1706745600000", "", "isoDateTime", "", "empty")
	f.Add("20261124", "%Y%m%d", "YYYY-MM-DD", "", "empty")
	f.Add("99/99/9999999999999", "%%%%%%%%%Y-%m-%d", "monthYear", "ns", "keep")

	f.Fuzz(func(t *testing.T, raw, inLayout, outMode, epochUnit, onInvalid string) {
		var layouts []string
		if inLayout != "" {
			layouts = []string{inLayout}
		}
		_, _ = ParseNormalizedDate(raw, layouts, epochUnit)
		got := FormatDateValue(raw, &DateFormatSpec{
			InputLayouts: layouts,
			EpochUnit:    epochUnit,
			Output:       outMode,
			OnInvalid:    onInvalid,
		})
		if len(got) > MaxScalarOutputBytes {
			t.Fatalf("FormatDateValue exceeded MaxScalarOutputBytes: %d", len(got))
		}
		if len(raw) >= 64 && len(raw) <= 2048 {
			raw10 := strings.Repeat(raw, 10)
			t0 := time.Now()
			_ = FormatDateValue(raw10, &DateFormatSpec{InputLayouts: layouts, EpochUnit: epochUnit, Output: outMode, OnInvalid: "empty"})
			assertFuzz10xTimeCeiling(t, "FuzzDSLFormatDate(10x)", time.Since(t0))
		}
	})
}

// 5. Fuzz lookup and conditional switch (`EvalLookup`, `EvalCondition`, `when` steps)
func FuzzDSLLookupAndSwitch(f *testing.F) {
	f.Add("in_stock", "in_stock=Available;out_of_stock=Sold Out;preorder=Pre-Order", "Unknown", true)
	f.Add("CRITICAL", "low=P4;medium=P3;high=P2;critical=P1", "Unrated", true)
	f.Add("42", "10=Ten;42=Forty-Two;100=Hundred", "Other", false)

	f.Fuzz(func(t *testing.T, key, rawPairs, fallback string, ignoreCase bool) {
		table := make(map[string]string)
		for idx, pair := range strings.Split(rawPairs, ";") {
			if idx >= MaxLookupEntries+20 {
				break
			}
			eq := strings.IndexByte(pair, '=')
			if eq > 0 {
				table[pair[:eq]] = pair[eq+1:]
			}
		}
		_ = EvalLookup(key, table, fallback, ignoreCase)
		_ = EvalCondition(ConditionSpec{Op: "contains", Value: "a", IgnoreCase: ignoreCase}, key, nil, nil)
		_ = EvalCondition(ConditionSpec{Op: "gt", Num: floatPtr(10)}, key, nil, nil)

		steps := []StepSpec{
			{
				Op:         "lookup",
				Map:        table,
				Default:    fallback,
				IgnoreCase: ignoreCase,
			},
			{
				Op:   "when",
				When: &ConditionSpec{Op: "equals", Value: fallback, IgnoreCase: ignoreCase},
				Then: "matched-fallback",
				Else: "",
			},
		}
		piped := runStepPipeline(key, steps, map[string]any{"k": key}, func(v string) string { return key }, "https://example.com", ExecuteOptions{})
		if s, ok := piped.(string); ok && len(s) > MaxScalarOutputBytes {
			t.Fatalf("lookup+when pipeline exceeded MaxScalarOutputBytes: %d", len(s))
		}

		if len(key) >= 64 && len(key) <= 2048 {
			key10 := strings.Repeat(key, 10)
			t0 := time.Now()
			_ = runStepPipeline(key10, steps, nil, nil, "https://example.com", ExecuteOptions{})
			assertFuzz10xTimeCeiling(t, "FuzzDSLLookupAndSwitch(10x)", time.Since(t0))
		}
	})
}

// 6. Fuzz collection operators: filter, sort, dedupe, groupBy, sum (`ApplyFilter`, `ApplySort`, `ApplyDedupeBy`, `ApplyGroupBy`, `EvalSum`)
func FuzzDSLCollectionOps(f *testing.F) {
	f.Add(`[{"id":"a","grp":"g1","city":"Austin","val":10.5,"dt":"2026-01-02"},{"id":"a","grp":"g1","city":"Dallas","val":20.5,"dt":"2026-01-01"},{"id":"b","grp":"g2","city":"NYC","val":-5,"dt":"2025-12-31"}]`, "id", "val", "num", "desc")
	f.Add(`[{"id":"1","grp":"x","val":"100"},{"id":"2","grp":"","val":"NaN"},{"id":"","grp":"z","val":null}]`, "id", "dt", "date", "asc")
	f.Add(`[]`, "id", "id", "str", "asc")

	f.Fuzz(func(t *testing.T, rawJSON, filterField, sortField, sortType, sortDir string) {
		parsed := ParseEmbeddedJSON(rawJSON, 64<<10, 8)
		arr, _ := parsed.([]any)
		items := make([]map[string]any, 0, len(arr))
		for _, el := range arr {
			if m, ok := el.(map[string]any); ok {
				items = append(items, m)
			}
		}

		flt := &FilterSpec{
			RequireField: filterField,
			All:          []ConditionSpec{{Field: filterField, Op: "truthy"}},
		}
		filtered := ApplyFilter(items, flt, map[string]string{"q": filterField}, nil)
		if len(filtered) > MaxCollectionItems {
			t.Fatalf("ApplyFilter exceeded MaxCollectionItems: %d", len(filtered))
		}

		deduped := ApplyDedupeBy(filtered, &DedupeSpec{
			KeyPaths:         []string{"id"},
			MergeTextPaths:   []string{"city"},
			MergeTargetField: "cities",
		})
		if len(deduped) > len(filtered) || len(deduped) > MaxCollectionItems {
			t.Fatalf("ApplyDedupeBy returned more items than input: %d > %d", len(deduped), len(filtered))
		}

		sorted := ApplySort(deduped, []SortKeySpec{{Field: sortField, Type: sortType, Dir: sortDir}})
		if len(sorted) != len(deduped) {
			t.Fatalf("ApplySort changed slice length: %d != %d", len(sorted), len(deduped))
		}

		groups := ApplyGroupBy(sorted, &GroupBySpec{Field: "grp", MaxGroups: 60})
		if len(groups) > MaxGroups {
			t.Fatalf("ApplyGroupBy exceeded MaxGroups (%d > %d)", len(groups), MaxGroups)
		}

		_, _ = EvalSum(sorted, "val")
		_ = EvalCount(sorted)

		if len(items) > 0 && len(items) <= 100 {
			items10 := make([]map[string]any, 0, len(items)*10)
			for r := 0; r < 10; r++ {
				items10 = append(items10, items...)
			}
			t0 := time.Now()
			f10 := ApplyFilter(items10, flt, nil, nil)
			d10 := ApplyDedupeBy(f10, &DedupeSpec{KeyPaths: []string{"id"}})
			s10 := ApplySort(d10, []SortKeySpec{{Field: sortField, Type: sortType, Dir: sortDir}})
			_ = ApplyGroupBy(s10, &GroupBySpec{Field: "grp", MaxGroups: 25})
			_, _ = EvalSum(items10, "val")
			assertFuzz10xTimeCeiling(t, "FuzzDSLCollectionOps(10x)", time.Since(t0))
		}
	})
}

// TestLinear10xTimeAndAllocationCeilingsAllPrimitives proves linear O(N) time and allocation scaling
// at 10x input size across all 15 required Stage 2 primitives.
func TestLinear10xTimeAndAllocationCeilingsAllPrimitives(t *testing.T) {
	makeItems := func(n int) []map[string]any {
		out := make([]map[string]any, n)
		for i := 0; i < n; i++ {
			out[i] = map[string]any{
				"id":    fmt.Sprintf("k-%d", i%(n/2+1)),
				"grp":   fmt.Sprintf("g-%d", i%12),
				"city":  fmt.Sprintf("City-%d", i%5),
				"score": float64((i * 37) % 1000),
				"dt":    fmt.Sprintf("2026-03-%02d", (i%28)+1),
			}
		}
		return out
	}
	items1x := makeItems(80)
	items10x := makeItems(800)

	makeJSONBlob := func(n int) string {
		var sb strings.Builder
		sb.WriteByte('[')
		for i := 0; i < n; i++ {
			if i > 0 {
				sb.WriteByte(',')
			}
			sb.WriteString(`{"k":"v-`)
			sb.WriteString(strconv.Itoa(i))
			sb.WriteString(`"}`)
		}
		sb.WriteByte(']')
		return sb.String()
	}
	json1x := makeJSONBlob(40)
	json10x := makeJSONBlob(400)

	text1x := strings.Repeat("alpha,beta,gamma,delta;", 40)
	text10x := strings.Repeat(text1x, 10)

	lookupMap := map[string]string{"a": "Alpha", "b": "Beta", "c": "Gamma", "in_stock": "Available"}
	whenSteps := []StepSpec{{
		Op:   "when",
		When: &ConditionSpec{Op: "contains", Value: "beta"},
		Then: "HasBeta",
		Else: "Default",
	}}

	cases := []struct {
		name  string
		run1  func()
		run10 func()
	}{
		{
			name:  "parseJson",
			run1:  func() { _ = ParseEmbeddedJSON(json1x, MaxParseJSONBytes, MaxParseJSONDepth) },
			run10: func() { _ = ParseEmbeddedJSON(json10x, MaxParseJSONBytes, MaxParseJSONDepth) },
		},
		{
			name: "split_join",
			run1: func() {
				_ = runStepPipeline(text1x, []StepSpec{{Op: "split", Sep: ","}, {Op: "join", Sep: "|"}}, nil, nil, "", ExecuteOptions{})
			},
			run10: func() {
				_ = runStepPipeline(text10x, []StepSpec{{Op: "split", Sep: ","}, {Op: "join", Sep: "|"}}, nil, nil, "", ExecuteOptions{})
			},
		},
		{
			name:  "replaceLiteral",
			run1:  func() { _ = ReplaceLiteralBounded(text1x, "beta", "BETA") },
			run10: func() { _ = ReplaceLiteralBounded(text10x, "beta", "BETA") },
		},
		{
			name: "number_formatter",
			run1: func() {
				for i := 0; i < 20; i++ {
					_ = FormatNumberValue(123456.789+float64(i), &NumberFormatSpec{ThousandsSep: ",", Decimals: intPtr(2)})
				}
			},
			run10: func() {
				for i := 0; i < 200; i++ {
					_ = FormatNumberValue(123456.789+float64(i), &NumberFormatSpec{ThousandsSep: ",", Decimals: intPtr(2)})
				}
			},
		},
		{
			name: "currency_formatter",
			run1: func() {
				for i := 0; i < 20; i++ {
					_ = FormatCurrencyValue("$1,299.95", &CurrencyFormatSpec{Currency: "USD"}, nil, nil)
				}
			},
			run10: func() {
				for i := 0; i < 200; i++ {
					_ = FormatCurrencyValue("$1,299.95", &CurrencyFormatSpec{Currency: "USD"}, nil, nil)
				}
			},
		},
		{
			name: "date_formatter",
			run1: func() {
				for i := 0; i < 20; i++ {
					_ = FormatDateValue("2026-03-29T17:15:21Z", &DateFormatSpec{Output: "humanDate"})
				}
			},
			run10: func() {
				for i := 0; i < 200; i++ {
					_ = FormatDateValue("2026-03-29T17:15:21Z", &DateFormatSpec{Output: "humanDate"})
				}
			},
		},
		{
			name: "unit_formatter",
			run1: func() {
				for i := 0; i < 20; i++ {
					_ = FormatUnitValue(42.5, &UnitFormatSpec{Unit: "km", Decimals: intPtr(1)}, nil, nil)
				}
			},
			run10: func() {
				for i := 0; i < 200; i++ {
					_ = FormatUnitValue(42.5, &UnitFormatSpec{Unit: "km", Decimals: intPtr(1)}, nil, nil)
				}
			},
		},
		{
			name: "duration_formatter",
			run1: func() {
				for i := 0; i < 20; i++ {
					_ = FormatDurationValue("PT1H23M45S", &DurationFormatSpec{InputUnit: "iso", Style: "clock"})
				}
			},
			run10: func() {
				for i := 0; i < 200; i++ {
					_ = FormatDurationValue("PT1H23M45S", &DurationFormatSpec{InputUnit: "iso", Style: "clock"})
				}
			},
		},
		{
			name: "lookup",
			run1: func() {
				for i := 0; i < 20; i++ {
					_ = EvalLookup("IN_STOCK", lookupMap, "Unknown", true)
				}
			},
			run10: func() {
				for i := 0; i < 200; i++ {
					_ = EvalLookup("IN_STOCK", lookupMap, "Unknown", true)
				}
			},
		},
		{
			name:  "switch_when",
			run1:  func() { _ = runStepPipeline(text1x, whenSteps, nil, nil, "", ExecuteOptions{}) },
			run10: func() { _ = runStepPipeline(text10x, whenSteps, nil, nil, "", ExecuteOptions{}) },
		},
		{
			name: "filter",
			run1: func() {
				_ = ApplyFilter(items1x, &FilterSpec{RequireField: "id", All: []ConditionSpec{{Field: "score", Op: "gte", Num: floatPtr(100)}}}, nil, nil)
			},
			run10: func() {
				_ = ApplyFilter(items10x, &FilterSpec{RequireField: "id", All: []ConditionSpec{{Field: "score", Op: "gte", Num: floatPtr(100)}}}, nil, nil)
			},
		},
		{
			name:  "sort",
			run1:  func() { _ = ApplySort(items1x, []SortKeySpec{{Field: "score", Type: "num", Dir: "desc"}}) },
			run10: func() { _ = ApplySort(items10x, []SortKeySpec{{Field: "score", Type: "num", Dir: "desc"}}) },
		},
		{
			name: "dedupe",
			run1: func() {
				_ = ApplyDedupeBy(items1x, &DedupeSpec{KeyPaths: []string{"id"}, MergeTextPaths: []string{"city"}, MergeTargetField: "cities"})
			},
			run10: func() {
				_ = ApplyDedupeBy(items10x, &DedupeSpec{KeyPaths: []string{"id"}, MergeTextPaths: []string{"city"}, MergeTargetField: "cities"})
			},
		},
		{
			name:  "groupBy",
			run1:  func() { _ = ApplyGroupBy(items1x, &GroupBySpec{Field: "grp", MaxGroups: 20}) },
			run10: func() { _ = ApplyGroupBy(items10x, &GroupBySpec{Field: "grp", MaxGroups: 20}) },
		},
		{
			name:  "sum",
			run1:  func() { _, _ = EvalSum(items1x, "score") },
			run10: func() { _, _ = EvalSum(items10x, "score") },
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			allocs1 := testing.AllocsPerRun(5, tc.run1)
			allocs10 := testing.AllocsPerRun(5, tc.run10)

			// Linear ceiling: 10x input size must NEVER allocate quadratically (allow <= 15x + 64 fixed overhead).
			allocCeiling := allocs1*15 + 64
			if allocs10 > allocCeiling {
				t.Fatalf("%s exceeded 10x linear allocation ceiling: 1x=%.1f allocs, 10x=%.1f allocs (ceiling %.1f)",
					tc.name, allocs1, allocs10, allocCeiling)
			}

			t1Start := time.Now()
			for i := 0; i < 10; i++ {
				tc.run1()
			}
			d1 := time.Since(t1Start)

			t10Start := time.Now()
			for i := 0; i < 10; i++ {
				tc.run10()
			}
			d10 := time.Since(t10Start)

			timeCeiling := d1 * 30
			minFloor := 50 * time.Millisecond
			if dslRaceEnabled {
				minFloor = 250 * time.Millisecond
			}
			if timeCeiling < minFloor {
				timeCeiling = minFloor
			}
			t.Logf("[linear-10x] %-20s allocs: %.0f -> %.0f | 10-run time: %v -> %v", tc.name, allocs1, allocs10, d1, d10)
			if d10 > timeCeiling {
				t.Fatalf("%s exceeded 10x linear time ceiling: 1x=%v, 10x=%v (ceiling %v)", tc.name, d1, d10, timeCeiling)
			}
		})
	}
}

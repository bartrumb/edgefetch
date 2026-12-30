package extract

import (
	"encoding/json"
	"math"
	"strconv"
	"strings"
	"testing"
)

func TestSafeFloatToIntBounds(t *testing.T) {
	if _, ok := safeFloatToInt64(0x1p63); ok {
		t.Fatal("safeFloatToInt64(0x1p63) must reject 2^63")
	}
	if _, ok := safeFloatToInt64(1e20); ok {
		t.Fatal("safeFloatToInt64(1e20) must reject overflow")
	}
	if _, ok := safeFloatToInt64(-0x1p63 - 2048); ok {
		t.Fatal("safeFloatToInt64(-2^63-2048) must reject underflow")
	}
	if _, ok := safeFloatToInt64(math.NaN()); ok {
		t.Fatal("safeFloatToInt64(NaN) must fail")
	}
	if _, ok := safeFloatToInt64(math.Inf(1)); ok {
		t.Fatal("safeFloatToInt64(+Inf) must fail")
	}
	if _, ok := safeFloatToInt64(math.Inf(-1)); ok {
		t.Fatal("safeFloatToInt64(-Inf) must fail")
	}
	if n, ok := safeFloatToInt64(-0x1p63); !ok || n != math.MinInt64 {
		t.Fatalf("safeFloatToInt64(-2^63) = (%d, %v), want (%d, true)", n, ok, int64(math.MinInt64))
	}
	if n, ok := safeFloatToInt64(9223372036854774784.0); !ok || n != 9223372036854774784 {
		t.Fatalf("safeFloatToInt64(max representable int64 float) = (%d, %v)", n, ok)
	}

	if _, ok := safeFloatToInt(0x1p63); ok {
		t.Fatal("safeFloatToInt(0x1p63) must reject 2^63")
	}
	if _, ok := safeFloatToInt(1e20); ok {
		t.Fatal("safeFloatToInt(1e20) must reject overflow")
	}
	if _, ok := safeFloatToInt(math.NaN()); ok {
		t.Fatal("safeFloatToInt(NaN) must fail")
	}
	n3e9, ok3e9 := safeFloatToInt(3e9)
	if strconv.IntSize == 32 {
		if ok3e9 {
			t.Fatalf("safeFloatToInt(3e9) on 32-bit int must fail, got %d", n3e9)
		}
	} else if !ok3e9 || int64(n3e9) != int64(3_000_000_000) {
		t.Fatalf("safeFloatToInt(3e9) on 64-bit int = (%d, %v), want (3000000000, true)", n3e9, ok3e9)
	}

	if _, ok := safeRoundInt64(0x1p63); ok {
		t.Fatal("safeRoundInt64(0x1p63) must reject out-of-range")
	}
	if _, ok := safeRoundInt64(1e20); ok {
		t.Fatal("safeRoundInt64(1e20) must reject out-of-range")
	}
	if n, ok := safeRoundInt64(1234.6); !ok || n != 1235 {
		t.Fatalf("safeRoundInt64(1234.6) = (%d, %v), want (1235, true)", n, ok)
	}
}

func TestWordPressRestPostIDFloatOverflow(t *testing.T) {
	for _, tc := range []struct {
		name      string
		rawID     string
		wantInt64 bool
		wantVal   int64
	}{
		{"normal id", "42", true, 42},
		{"2^63 boundary", "9223372036854775808", false, 0},
		{"1e20 overflow", "1e20", false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := `{"id":` + tc.rawID + `,"type":"post","slug":"sample","title":{"rendered":"Sample Post"},"content":{"rendered":"<p>This body paragraph contains more than twenty five distinct words so that the WordPress REST post formatter accepts the payload and populates the structured metadata map including the numeric post identifier field cleanly.</p>"}}`
			got := FormatWordPressRestPostJSON(raw, "https://example.com/sample", nil)
			if got == nil {
				t.Fatal("FormatWordPressRestPostJSON returned nil")
			}
			idVal := got.Structured["id"]
			if tc.wantInt64 {
				if v, ok := idVal.(int64); !ok || v != tc.wantVal {
					t.Fatalf("id = %#v (%T), want int64(%d)", idVal, idVal, tc.wantVal)
				}
			} else {
				if v, ok := idVal.(int64); ok {
					t.Fatalf("overflow id unexpectedly converted to int64(%d)", v)
				}
				if f, ok := idVal.(float64); !ok || f <= 0 {
					t.Fatalf("overflow id = %#v (%T), want positive float64", idVal, idVal)
				}
			}
		})
	}
}

func TestSchemaOrgBoundedFloatConversions(t *testing.T) {
	// QAPage upvoteCount with 0x1p63 and 1e20 must not wrap to negative int64.
	qaObj := map[string]any{
		"@type": "QAPage",
		"mainEntity": map[string]any{
			"@type":    "Question",
			"headline": "Overflow Check",
			"text":     "How are large counts handled?",
			"acceptedAnswer": map[string]any{
				"@type":       "Answer",
				"text":        "Bounded conversions prevent negative wraparound.",
				"upvoteCount": float64(0x1p63),
			},
			"suggestedAnswer": []any{
				map[string]any{
					"@type":       "Answer",
					"text":        "Another answer with 1e20 upvotes.",
					"upvoteCount": float64(1e20),
				},
				map[string]any{
					"@type":       "Answer",
					"text":        "Normal answer.",
					"upvoteCount": float64(7),
				},
			},
		},
	}
	qaRes := extractQAOrForumThreadSchema(qaObj, "QAPage", "https://example.com/q/1", nil)
	if qaRes == nil || len(qaRes.Records) != 3 {
		t.Fatalf("unexpected QAPage result: %#v", qaRes)
	}
	if _, isInt := qaRes.Records[0]["upvoteCount"].(int64); isInt {
		t.Fatalf("0x1p63 upvoteCount must not wrap to int64: %#v", qaRes.Records[0]["upvoteCount"])
	}
	if _, isInt := qaRes.Records[1]["upvoteCount"].(int64); isInt {
		t.Fatalf("1e20 upvoteCount must not wrap to int64: %#v", qaRes.Records[1]["upvoteCount"])
	}
	if v, ok := qaRes.Records[2]["upvoteCount"].(int64); !ok || v != 7 {
		t.Fatalf("normal upvoteCount = %#v, want int64(7)", qaRes.Records[2]["upvoteCount"])
	}

	// ItemList position and numberOfItems with 0x1p63 / 1e20 / 3e9.
	listObj := map[string]any{
		"@type":         "ItemList",
		"name":          "Items",
		"numberOfItems": float64(1e20),
		"itemListElement": []any{
			map[string]any{"@type": "ListItem", "position": float64(0x1p63), "name": "First"},
			map[string]any{"@type": "ListItem", "position": float64(1e20), "name": "Second"},
			map[string]any{"@type": "ListItem", "position": float64(3e9), "name": "Third"},
		},
	}
	listRes := extractItemListSchema(listObj, "ItemList", "https://example.com/list")
	if listRes == nil || len(listRes.Records) != 3 {
		t.Fatalf("unexpected ItemList result: %#v", listRes)
	}
	if listRes.Records[0]["position"] != 1 {
		t.Fatalf("0x1p63 position = %#v, want fallback 1", listRes.Records[0]["position"])
	}
	if listRes.Records[1]["position"] != 2 {
		t.Fatalf("1e20 position = %#v, want fallback 2", listRes.Records[1]["position"])
	}
	if pos3, ok := listRes.Records[2]["position"].(int); !ok || pos3 <= 0 {
		t.Fatalf("3e9 position must be positive int, got %#v", listRes.Records[2]["position"])
	}
	if listRes.Total != 3 {
		t.Fatalf("1e20 numberOfItems total = %d, want fallback 3", listRes.Total)
	}
}

func TestConvertToSchemaTypeIntegerOverflow(t *testing.T) {
	if got := convertToSchemaType("42", "integer"); got != int64(42) {
		t.Fatalf("convertToSchemaType(42) = %#v, want int64(42)", got)
	}
	for _, raw := range []string{"9223372036854775808", "100000000000000000000"} {
		if got := convertToSchemaType(raw, "integer"); got != raw {
			t.Fatalf("convertToSchemaType(%q) = %#v, want original string unchanged", raw, got)
		}
	}
}

func TestDeclarativeFormatBoundedFloatConversions(t *testing.T) {
	eval := func(format string, val any) string {
		return formatExtractedJSONValue(val, DeclarativeVarSpec{Format: format}, "https://example.com")
	}

	if got := eval("int_comma", float64(0x1p63)); got != "" {
		t.Fatalf("int_comma(0x1p63) = %q, want empty", got)
	}
	if got := eval("int_comma", float64(1e20)); got != "" {
		t.Fatalf("int_comma(1e20) = %q, want empty", got)
	}
	if got := eval("int_comma", float64(12345)); got != "12,345" {
		t.Fatalf("int_comma(12345) = %q, want 12,345", got)
	}

	if got := eval("epoch_sec_date", float64(1e20)); got != "" {
		t.Fatalf("epoch_sec_date(1e20) = %q, want empty", got)
	}
	if got := eval("epoch_sec_date", float64(253402300800)); got != "" {
		t.Fatalf("epoch_sec_date(year 10000) = %q, want empty", got)
	}
	if got := eval("epoch_ms_date", float64(1e20)); got != "" {
		t.Fatalf("epoch_ms_date(1e20) = %q, want empty", got)
	}
	if got := eval("epoch_ms_date", float64(1700000000000)); got != "2023-11-14" {
		t.Fatalf("epoch_ms_date(valid) = %q, want 2023-11-14", got)
	}

	if got := eval("date_parts", []any{float64(2024), float64(1e20), float64(5)}); got != "2024-05" {
		t.Fatalf("date_parts with 1e20 = %q, want 2024-05", got)
	}

	// Column format int_comma and epoch_ms_date
	colInt := renderTableColumnCell(map[string]any{"v": float64(0x1p63)}, DeclarativeTableColumn{Paths: []string{"v"}, Format: "int_comma"}, func(string) string { return "" }, nil)
	if colInt != "-" {
		t.Fatalf("column int_comma(0x1p63) = %q, want -", colInt)
	}
	colDate := renderTableColumnCell(map[string]any{"v": float64(1e20)}, DeclarativeTableColumn{Paths: []string{"v"}, Format: "epoch_ms_date"}, func(string) string { return "" }, nil)
	if colDate != "-" {
		t.Fatalf("column epoch_ms_date(1e20) = %q, want -", colDate)
	}

	// Inverted abstract with overflow positions
	abstract := reconstructInvertedAbstract(map[string]any{
		"hello": []any{float64(0), float64(1e20), float64(3e9)},
		"world": []any{float64(1), float64(0x1p63)},
	})
	if abstract != "hello world" {
		t.Fatalf("reconstructInvertedAbstract = %q, want %q", abstract, "hello world")
	}

	// Twin string formatters must not wrap 1e20 to negative int64.
	for name, got := range map[string]string{
		"devInfra":         devInfraStringVal(float64(1e20)),
		"regulatorsHealth": regulatorsHealthStringVal(float64(1e20)),
		"securityIntel":    secStringVal(float64(1e20)),
	} {
		if strings.HasPrefix(got, "-") {
			t.Fatalf("%sStringVal(1e20) wrapped negative: %q", name, got)
		}
	}
	if _, ok := jsonIntHydrate(json.Number("9223372036854775807")); strconv.IntSize == 32 && ok {
		t.Fatal("jsonIntHydrate must reject MaxInt64 on 32-bit int")
	}
}

func TestYouTubeWatchFloatOverflow(t *testing.T) {
	html := `<script>var ytInitialPlayerResponse = {"videoDetails":{"videoId":"dQw4w9WgXcQ","title":"Overflow Test","author":"Tester","lengthSeconds":1e20,"viewCount":9223372036854775808,"shortDescription":"Desc"}};</script>`
	meta := ExtractYouTubeWatchMetadataFromHTML(html, "https://www.youtube.com/watch?v=dQw4w9WgXcQ")
	if meta == nil {
		t.Fatal("ExtractYouTubeWatchMetadataFromHTML returned nil")
	}
	if strings.Contains(meta.Markdown, "-") && (strings.Contains(meta.Markdown, "Duration**: -") || strings.Contains(meta.Markdown, "Views**: -")) {
		t.Fatalf("overflow produced negative duration or views in Markdown:\n%s", meta.Markdown)
	}
	if strings.Contains(meta.Markdown, "9223372036854775808") {
		t.Fatalf("overflow viewCount should not be rendered as wrapped int64:\n%s", meta.Markdown)
	}
}

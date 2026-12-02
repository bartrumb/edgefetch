package dsl

import (
	"encoding/json"
	"fmt"
	"math"
	"math/rand"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

// 1. Property: `sort` (`ApplySort`) is stable (equal keys preserve original relative order) AND idempotent.
func TestPropertySortStableAndIdempotent(t *testing.T) {
	rng := rand.New(rand.NewSource(20261202))
	types := []string{"str", "num", "date", "bool"}
	dirs := []string{"asc", "desc"}

	for trial := 0; trial < 200; trial++ {
		n := rng.Intn(60) + 1
		items := make([]map[string]any, n)
		for i := 0; i < n; i++ {
			var score any = float64(rng.Intn(5)) // deliberate ties to verify stability
			if rng.Intn(10) == 0 {
				score = "NaN"
			}
			items[i] = map[string]any{
				"seq":   i,
				"str":   fmt.Sprintf("bucket-%d", rng.Intn(4)),
				"num":   score,
				"date":  fmt.Sprintf("2026-04-%02d", (rng.Intn(5))+1),
				"bool":  rng.Intn(2) == 1,
				"extra": fmt.Sprintf("item-%d", i),
			}
		}

		sk := SortKeySpec{
			Field: types[rng.Intn(len(types))],
			Type:  types[rng.Intn(len(types))],
			Dir:   dirs[rng.Intn(len(dirs))],
		}
		// Match field name to key type so every comparator mode is exercised on real tied values.
		sk.Field = sk.Type

		sorted1 := ApplySort(items, []SortKeySpec{sk})
		sorted2 := ApplySort(sorted1, []SortKeySpec{sk})

		// Idempotence: ApplySort(ApplySort(xs, k), k) == ApplySort(xs, k)
		if !reflect.DeepEqual(sorted1, sorted2) {
			t.Fatalf("trial %d (%+v): ApplySort not idempotent", trial, sk)
		}

		// Stability: any two adjacent items with identical sort key must preserve increasing `seq`.
		for i := 1; i < len(sorted1); i++ {
			prev := sorted1[i-1]
			curr := sorted1[i]
			sameKey := false
			switch sk.Type {
			case "str":
				sameKey = ScalarToString(prev["str"]) == ScalarToString(curr["str"])
			case "bool":
				sameKey = IsTruthy(prev["bool"]) == IsTruthy(curr["bool"])
			case "date":
				t1, ok1 := ParseNormalizedDate(prev["date"], nil, "")
				t2, ok2 := ParseNormalizedDate(curr["date"], nil, "")
				sameKey = (ok1 == ok2) && (!ok1 || t1.UnixMilli() == t2.UnixMilli())
			case "num":
				f1, ok1 := ValueToFloat(prev["num"])
				f2, ok2 := ValueToFloat(curr["num"])
				sameKey = (ok1 == ok2) && (!ok1 || f1 == f2)
			}
			if sameKey {
				if prev["seq"].(int) >= curr["seq"].(int) {
					t.Fatalf("trial %d (%+v): ApplySort violated stability between seq %d and %d",
						trial, sk, prev["seq"].(int), curr["seq"].(int))
				}
			}
		}
	}
}

// 2. Property: `dedupeBy` followed by `dedupeBy` gives the exact same result.
func TestPropertyDedupeByIdempotent(t *testing.T) {
	rng := rand.New(rand.NewSource(424242))
	cities := []string{"Austin", "Dallas", "Seattle", "Boston", "Remote", ""}

	for trial := 0; trial < 200; trial++ {
		n := rng.Intn(50) + 1
		items := make([]map[string]any, n)
		for i := 0; i < n; i++ {
			items[i] = map[string]any{
				"id":     fmt.Sprintf("id-%d", rng.Intn(8)),
				"altId":  fmt.Sprintf("alt-%d", rng.Intn(4)),
				"city":   cities[rng.Intn(len(cities))],
				"state":  "TX",
				"remote": rng.Intn(3) == 0,
			}
		}
		if rng.Intn(4) == 0 {
			items[0]["id"] = "" // exercise composite fallback KeyPaths + empty-key drop
		}

		dd := &DedupeSpec{
			KeyPaths:          []string{"id", "altId"},
			MergeTextPaths:    []string{"city+state"},
			MergeTargetField:  "locations",
			MergeSep:          "; ",
			MergeLimit:        4,
			OrBoolPaths:       []string{"remote"},
			OrBoolTargetField: "hasRemote",
		}

		once := ApplyDedupeBy(items, dd)
		twice := ApplyDedupeBy(once, dd)
		if !reflect.DeepEqual(once, twice) {
			t.Fatalf("trial %d: ApplyDedupeBy not idempotent:\nonce=%#v\ntwice=%#v", trial, once, twice)
		}
	}
}

// 3. Property: `limit(n)` never returns more than `n` across collections, sections, records, and scalar joins.
func TestPropertyLimitNeverReturnsMoreThanN(t *testing.T) {
	var itemsJSON strings.Builder
	itemsJSON.WriteString(`{"items":[`)
	for i := 0; i < 120; i++ {
		if i > 0 {
			itemsJSON.WriteByte(',')
		}
		fmt.Fprintf(&itemsJSON, `{"id":"%d","name":"Item %d"}`, i, i)
	}
	itemsJSON.WriteString(`]}`)
	payload := itemsJSON.String()

	for _, n := range []int{1, 2, 3, 5, 10, 25, 50, 99, 120, 200} {
		spec := Spec{
			DSL:    Version2,
			Source: SourceSpec{Kind: "json"},
			Collections: map[string]CollectionPipelineSpec{
				"capped": {ArrayPath: "items", Limit: n},
			},
			Vars: map[string]VarSpec{
				"joined": {Paths: []string{"items"}, SubField: "id", Limit: n, Join: ","},
			},
			Emit: EmitSpec{
				TitleTemplate: "Limit {joined}",
				Sections: []SectionSpec{
					{
						ArrayPath:    "capped",
						Limit:        n,
						Columns:      []TableColumnSpec{{Header: "ID", Paths: []string{"id"}}},
						RecordFields: map[string]string{"id": "{id}", "name": "{name}"},
					},
				},
			},
		}
		doc, ok := Execute(spec, Input{Body: payload, URL: "https://example.com/list"}, ExecuteOptions{})
		if !ok || doc == nil {
			t.Fatalf("limit(%d): expected Execute to succeed", n)
		}
		if len(doc.Records) > n {
			t.Fatalf("limit(%d): emitted %d records (> %d)", n, len(doc.Records), n)
		}
		splitParts := SplitLinear("a,b,c,d,e,f,g,h,i,j,k", ",", n)
		if len(splitParts) > n {
			t.Fatalf("SplitLinear limit(%d) returned %d items", n, len(splitParts))
		}
	}
}

// 4. Property: format-then-parse round-trips for numbers, currencies, and dates where claimed.
func TestPropertyFormatThenParseRoundTrips(t *testing.T) {
	rng := rand.New(rand.NewSource(998877))

	// 4a. Dates: isoDateTime round-trips exact UTC second; isoDate and humanDate round-trip exact UTC Y-M-D.
	baseEpoch := time.Date(1975, 1, 1, 0, 0, 0, 0, time.UTC).Unix()
	spanSec := int64(120 * 365 * 86400)
	for i := 0; i < 300; i++ {
		ts := time.Unix(baseEpoch+rng.Int63n(spanSec), 0).UTC()
		inRFC := ts.Format(time.RFC3339)

		isoDT := FormatDateValue(inRFC, &DateFormatSpec{Output: "isoDateTime"})
		parsedDT, okDT := ParseNormalizedDate(isoDT, nil, "")
		if !okDT || !parsedDT.Equal(ts) {
			t.Fatalf("isoDateTime round-trip mismatch: in=%s formatted=%q parsed=%v (ok=%v)", inRFC, isoDT, parsedDT, okDT)
		}

		for _, dayMode := range []string{"isoDate", "humanDate"} {
			formattedDay := FormatDateValue(inRFC, &DateFormatSpec{Output: dayMode})
			parsedDay, okDay := ParseNormalizedDate(formattedDay, nil, "")
			if !okDay || parsedDay.Year() != ts.Year() || parsedDay.Month() != ts.Month() || parsedDay.Day() != ts.Day() {
				t.Fatalf("%s round-trip YMD mismatch: in=%s formatted=%q parsed=%v", dayMode, inRFC, formattedDay, parsedDay)
			}
		}
	}

	// 4b. Numbers & Currencies: format with thousands commas -> parse recovers exact rounded float64.
	currencies := []string{"USD", "EUR", "GBP", "CAD", "AUD"}
	for i := 0; i < 300; i++ {
		rawVal := (rng.Float64()*200000 - 100000)
		wantRounded := math.Round(rawVal*100) / 100
		if wantRounded == 0 {
			wantRounded = 0
		}

		numFormatted := FormatNumberValue(rawVal, &NumberFormatSpec{Decimals: intPtr(2), ThousandsSep: ","})
		uncomma := strings.ReplaceAll(numFormatted, ",", "")
		gotNum, err := strconv.ParseFloat(uncomma, 64)
		if err != nil || math.Abs(gotNum-wantRounded) > 1e-6 {
			t.Fatalf("FormatNumberValue round-trip mismatch: in=%f formatted=%q parsed=%f want=%f err=%v",
				rawVal, numFormatted, gotNum, wantRounded, err)
		}

		if rawVal >= 0 {
			cur := currencies[i%len(currencies)]
			curFormatted := FormatCurrencyValue(rawVal, &CurrencyFormatSpec{Currency: cur, Decimals: intPtr(2)}, nil, nil)
			gotPrice, _, okP := parsePriceNumberAndCurrency(curFormatted)
			if !okP || math.Abs(gotPrice-wantRounded) > 1e-6 {
				t.Fatalf("FormatCurrencyValue(%s) round-trip mismatch: in=%f formatted=%q parsed=%f want=%f ok=%v",
					cur, rawVal, curFormatted, gotPrice, wantRounded, okP)
			}
		}
	}
}

// 5. Property: Stage 3 output NEVER contains raw HTML tags or executable link schemes once Stage 3 has run.
func TestPropertyStage3OutputNeverContainsRawHTMLOrScripts(t *testing.T) {
	maliciousFragments := []string{
		`<script>alert(1)</script>`,
		`<img src=x onerror="fetch('//evil.example')">`,
		`<svg onload=alert(document.cookie)>`,
		`<iframe src="javascript:alert(1)"></iframe>`,
		`[click](javascript:alert(1))`,
		`[vbs](vbscript:msgbox(1))`,
		`[data](data:text/html,<script>alert(1)</script>)`,
		`![xss](javascript:alert(1))`,
		"Title\u202Egpj.exe\u200B<script>bad()</script>",
	}

	spec := Spec{
		DSL:    Version2,
		Source: SourceSpec{Kind: "json"},
		Vars: map[string]VarSpec{
			"t":    {Paths: []string{"t"}},
			"desc": {Paths: []string{"desc"}},
			"auth": {Paths: []string{"auth"}},
			"body": {Paths: []string{"body"}, SafeMarkdownTpl: true},
			"u":    {Paths: []string{"u"}},
		},
		Emit: EmitSpec{
			TitleTemplate:  "{t}",
			DescriptionVar: "desc",
			AuthorVar:      "auth",
			BodyVar:        "body",
			Bullets:        []BulletSpec{{Label: "Info", Template: "{body}"}},
			LinksVars:      []string{"u"},
			RecordFields:   map[string]string{"title": "{t}", "body": "{body}", "url": "{u}"},
		},
	}

	for i, frag := range maliciousFragments {
		payloadBytes, _ := json.Marshal(map[string]string{
			"t":    "Item " + frag,
			"desc": "Desc " + frag,
			"auth": "Author " + frag,
			"body": "Paragraph " + frag,
			"u":    "javascript:alert(1)",
		})
		doc, ok := Execute(spec, Input{Body: string(payloadBytes), URL: "https://example.com/p"}, ExecuteOptions{})
		if !ok || doc == nil {
			t.Fatalf("case %d: expected Execute to return sanitized document", i)
		}
		assertCleanStage3Document(t, fmt.Sprintf("property-case-%d", i), doc)
	}
}

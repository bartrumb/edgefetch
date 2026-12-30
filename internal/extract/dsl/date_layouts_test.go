package dsl

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestFormatDateLayoutsTable covers each DateLayoutTable row, ordering, bounds and onInvalid.
func TestFormatDateLayoutsTable(t *testing.T) {
	cases := []struct {
		name string
		raw  any
		spec DateFormatSpec
		want string
	}{
		{"epoch seconds number", json.Number("1700000000"), DateFormatSpec{Layouts: []string{"epoch"}, Output: "isoDateTime"}, "2023-11-14T22:13:20Z"},
		{"epoch millis auto", json.Number("1600000000000"), DateFormatSpec{Layouts: []string{"epoch"}, Output: "isoDateTime"}, "2020-09-13T12:26:40Z"},
		{"epoch numeric string trimmed", " 1700000000 ", DateFormatSpec{Layouts: []string{"epoch"}, Output: "isoDateTime"}, "2023-11-14T22:13:20Z"},
		{"epoch exponent string", "1.7e9", DateFormatSpec{Layouts: []string{"epoch"}, Output: "isoDate"}, "2023-11-14"},
		{"epoch rejects zero", json.Number("0"), DateFormatSpec{Layouts: []string{"epoch"}}, ""},
		{"epoch rejects negative", "-5", DateFormatSpec{Layouts: []string{"epoch"}}, ""},
		{"epoch rejects bool", true, DateFormatSpec{Layouts: []string{"epoch"}}, ""},
		{"epoch rejects a date string", "2023-01-01", DateFormatSpec{Layouts: []string{"epoch"}}, ""},
		{"epochSeconds never auto-switches to ms (past year 9999 is rejected)", json.Number("1700000000000"), DateFormatSpec{Layouts: []string{"epochSeconds"}, Output: "isoDate"}, ""},
		{"epochSeconds at the year-9999 cap", json.Number("253402300799"), DateFormatSpec{Layouts: []string{"epochSeconds"}, Output: "isoDate"}, "9999-12-31"},
		{"epochMillis", json.Number("1700000000"), DateFormatSpec{Layouts: []string{"epochMillis"}, Output: "isoDateTime"}, "1970-01-20T16:13:20Z"},
		{"rfc3339 with offset", "2024-03-01T10:00:00+02:00", DateFormatSpec{Layouts: []string{"rfc3339"}, Output: "isoDateTime"}, "2024-03-01T08:00:00Z"},
		{"rfc3339 fraction", "2024-03-01T10:00:00.123Z", DateFormatSpec{Layouts: []string{"rfc3339"}, Output: "isoDateTime"}, "2024-03-01T10:00:00Z"},
		{"rfc1123", "Fri, 01 Mar 2024 10:00:00 GMT", DateFormatSpec{Layouts: []string{"rfc1123"}}, "2024-03-01"},
		{"rfc1123 one-digit day", "Fri, 1 Mar 2024 10:00:00 +0000", DateFormatSpec{Layouts: []string{"rfc1123"}}, "2024-03-01"},
		{"rfc822", "01 Mar 24 10:00 UTC", DateFormatSpec{Layouts: []string{"rfc822"}}, "2024-03-01"},
		{"isoDate", "2024-03-01", DateFormatSpec{Layouts: []string{"isoDate"}, Output: "isoDateTime"}, "2024-03-01T00:00:00Z"},
		{"isoDateTimeLocal space", "2024-03-01 10:11:12", DateFormatSpec{Layouts: []string{"isoDateTimeLocal"}, Output: "isoDateTime"}, "2024-03-01T10:11:12Z"},
		{"mdy one digit", "3/1/2024", DateFormatSpec{Layouts: []string{"mdy"}}, "2024-03-01"},
		{"mdy two digit", "03/01/2024", DateFormatSpec{Layouts: []string{"mdy"}}, "2024-03-01"},
		{"yyyymmdd string", "20240301", DateFormatSpec{Layouts: []string{"yyyymmdd"}}, "2024-03-01"},
		{"yyyymmdd number", json.Number("20240301"), DateFormatSpec{Layouts: []string{"yyyymmdd"}}, "2024-03-01"},
		{"humanDate", "March 1, 2024", DateFormatSpec{Layouts: []string{"humanDate"}}, "2024-03-01"},
		{"dayMonthYear", "1 Mar 2024", DateFormatSpec{Layouts: []string{"dayMonthYear"}}, "2024-03-01"},
		{"layouts exclude the built-in list", "March 1, 2024", DateFormatSpec{Layouts: []string{"isoDate"}}, ""},
		{"order: yyyymmdd before epoch", json.Number("20240301"), DateFormatSpec{Layouts: []string{"yyyymmdd", "epoch"}}, "2024-03-01"},
		{"order: epoch before yyyymmdd", json.Number("20240301"), DateFormatSpec{Layouts: []string{"epoch", "yyyymmdd"}}, "1970-08-23"},
		{"min inclusive", json.Number("946684800"), DateFormatSpec{Layouts: []string{"epoch"}, Min: "2000-01-01", Output: "isoDateTime"}, "2000-01-01T00:00:00Z"},
		{"below min", json.Number("946684799"), DateFormatSpec{Layouts: []string{"epoch"}, Min: "2000-01-01"}, ""},
		{"max inclusive", json.Number("4102444800"), DateFormatSpec{Layouts: []string{"epoch"}, Max: "2100-01-01", Output: "isoDateTime"}, "2100-01-01T00:00:00Z"},
		{"max whole seconds", json.Number("4102444800.7"), DateFormatSpec{Layouts: []string{"epoch"}, Max: "2100-01-01", Output: "isoDateTime"}, "2100-01-01T00:00:00Z"},
		{"above max", json.Number("4102444801"), DateFormatSpec{Layouts: []string{"epoch"}, Max: "2100-01-01"}, ""},
		{"bounds on the built-in parser", "2024-03-01", DateFormatSpec{Max: "2000-01-01T00:00:00Z"}, ""},
		{"out of range keeps the raw value", "1999-12-31", DateFormatSpec{Layouts: []string{"isoDate"}, Min: "2000-01-01", OnInvalid: "keep"}, "1999-12-31"},
		{"isoDateKeepTime honors bounds", "2024-03-01T10:00:00Z", DateFormatSpec{Output: "isoDateKeepTime", Max: "2000-01-01"}, ""},
		{"isoDateKeepTime keeps the raw time in bounds", "2024-03-01T10:00:00Z", DateFormatSpec{Output: "isoDateKeepTime", Min: "2000-01-01"}, "2024-03-01T10:00:00Z"},
		{"unknown name is skipped at runtime", "2024-03-01", DateFormatSpec{Layouts: []string{"nope", "isoDate"}}, "2024-03-01"},
		{"over-long string", strings.Repeat("1", MaxDateInputBytes+1), DateFormatSpec{Layouts: []string{"epoch", "yyyymmdd"}}, ""},
		{"aspNetDate valid with offset", "/Date(1700000000000+0200)/", DateFormatSpec{Layouts: []string{"aspNetDate"}, Output: "isoDateTime"}, "2023-11-14T22:13:20Z"},
		{"aspNetDate min valid UTC year 0001", "/Date(-62135596800000)/", DateFormatSpec{Layouts: []string{"aspNetDate"}, Output: "isoDate"}, "0001-01-01"},
		{"aspNetDate max valid UTC year 9999", "/Date(253402300799999)/", DateFormatSpec{Layouts: []string{"aspNetDate"}, Output: "isoDate"}, "9999-12-31"},
		{"aspNetDate rejects year 0000", "/Date(-62135596800001)/", DateFormatSpec{Layouts: []string{"aspNetDate"}, Output: "isoDate"}, ""},
		{"aspNetDate rejects year 10000", "/Date(253402300800000)/", DateFormatSpec{Layouts: []string{"aspNetDate"}, Output: "isoDate"}, ""},
		{"aspNetDate rejects max int64 ms", "/Date(9223372036854775807)/", DateFormatSpec{Layouts: []string{"aspNetDate"}, Output: "isoDateTime"}, ""},
		{"aspNetDate rejects min int64 ms", "/Date(-9223372036854775808)/", DateFormatSpec{Layouts: []string{"aspNetDate"}, Output: "isoDateTime"}, ""},
		{"communityPassThrough rejects max int64 ms", "/Date(9223372036854775807)/", DateFormatSpec{Output: DateOutputCommunityPassThrough}, ""},
		{"communityPassThrough rejects min int64 ms", "/Date(-9223372036854775808)/", DateFormatSpec{Output: DateOutputCommunityPassThrough}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			spec := tc.spec
			if got := FormatDateValue(tc.raw, &spec); got != tc.want {
				t.Fatalf("FormatDateValue(%v, %+v) = %q, want %q", tc.raw, tc.spec, got, tc.want)
			}
		})
	}
}

// TestDateLayoutTableRowsAreData pins that every row is either an epoch row or a Go-layout row, with a unique name.
func TestDateLayoutTableRowsAreData(t *testing.T) {
	seen := map[string]bool{}
	for _, row := range DateLayoutTable {
		if row.Name == "" || seen[row.Name] {
			t.Fatalf("row name %q empty or repeated", row.Name)
		}
		seen[row.Name] = true
		switch {
		case row.EpochUnit != "" && len(row.GoLayouts) == 0:
			if row.EpochUnit != "auto" && row.EpochUnit != "s" && row.EpochUnit != "ms" && row.EpochUnit != "aspNet" {
				t.Fatalf("row %s: epoch unit %q", row.Name, row.EpochUnit)
			}
		case row.EpochUnit == "" && len(row.GoLayouts) > 0:
		default:
			t.Fatalf("row %s must set exactly one of EpochUnit and GoLayouts", row.Name)
		}
	}
	if ValidateDateFormatSpec(&DateFormatSpec{Layouts: DateLayoutNames()[:MaxDateLayouts]}) != "" {
		t.Fatal("the first MaxDateLayouts names must validate")
	}
}

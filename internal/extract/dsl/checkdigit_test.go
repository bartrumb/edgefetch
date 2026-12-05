package dsl

import (
	"strings"
	"testing"
)

func TestCheckDigitStep(t *testing.T) {
	cases := []struct {
		scheme, normalize, in, want string
	}{
		// GTIN (GS1 mod-10), all four lengths.
		{"gtin", "", "96385074", "96385074"},           // GTIN-8
		{"gtin", "", "96385075", ""},                   // GTIN-8 bad check digit
		{"gtin", "", "036000291452", "036000291452"},   // UPC-A
		{"gtin", "", "036000291453", ""},               // UPC-A bad
		{"gtin", "", "4006381333931", "4006381333931"}, // EAN-13
		{"gtin", "", "4006381333932", ""},
		{"gtin", "", "10614141000415", "10614141000415"}, // GTIN-14
		{"gtin", "", "10614141000416", ""},
		{"gtin", "", " 0 36000 29145 2 ", "036000291452"}, // spaces stripped
		{"gtin", "", "400-6381-33393-1", "4006381333931"}, // hyphens stripped
		{"gtin", "", "4006381333931X", ""},                // X not allowed for gtin
		{"gtin", "", "40063813339", ""},                   // 11 digits
		{"gtin", "", "978030640615", ""},                  // 12 digits, bad
		{"gtin", "", "40O6381333931", ""},                 // letter O
		{"gtin", "", "４００６３８１３３３９３１", ""},                 // full-width digits
		{"gtin", "", "", ""},
		{"gtin", "", "   ", ""},
		{"gtin", "", "0000000000000", "0000000000000"},
		{"gtin", "gtin14", "036000291452", "00036000291452"},
		{"gtin", "gtin14", "96385074", "00000096385074"},
		{"gtin", "gtin14", "10614141000415", "10614141000415"},
		{"gtin", "gtin14", "036000291453", ""},
		// ISBN-13.
		{"isbn13", "", "978-0-306-40615-7", "9780306406157"},
		{"isbn13", "", "9780306406158", ""},
		{"isbn13", "", "4006381333931", ""}, // valid EAN, not a 978/979 bookland prefix
		{"isbn13", "", "979-10-90636-07-1", "9791090636071"},
		// ISBN-10 (mod-11, X = 10).
		{"isbn10", "", "0-306-40615-2", "0306406152"},
		{"isbn10", "", "0306406153", ""},
		{"isbn10", "", "080442957X", "080442957X"},
		{"isbn10", "", "080442957x", "080442957X"},
		{"isbn10", "", "08044295X7", ""}, // X not in the last position
		{"isbn10", "", "030640615", ""},
		// ISSN.
		{"issn", "", "0317-8471", "03178471"},
		{"issn", "", "0317-8472", ""},
		{"issn", "", "2434-561X", "2434561X"},
		{"issn", "", "1050-124X", "1050124X"},
		{"issn", "", "2434-5611", ""},
		// Luhn.
		{"luhn", "", "79927398713", "79927398713"},
		{"luhn", "", "79927398710", ""},
		{"luhn", "", "4111 1111 1111 1111", "4111111111111111"},
		{"luhn", "", "0", ""},
		{"luhn", "", "1234567812345670", "1234567812345670"},
		// Bounds: more than 18 significant characters.
		{"luhn", "", strings.Repeat("0", 19), ""},
		{"luhn", "", strings.Repeat("0", 18), strings.Repeat("0", 18)},
		{"gtin", "", strings.Repeat(" ", 100) + "96385074", ""}, // over the raw length cap
	}
	for _, c := range cases {
		got := evalCheckDigitStep(c.in, StepSpec{Op: "checkDigit", Scheme: c.scheme, Normalize: c.normalize})
		if got != c.want {
			t.Errorf("checkDigit(%s/%s, %q) = %q, want %q", c.scheme, c.normalize, c.in, got, c.want)
		}
	}
}

func TestCheckDigitPipeline(t *testing.T) {
	steps := []StepSpec{
		{Op: "checkDigit", Scheme: "gtin", Normalize: "gtin14"},
		{Op: "coalesce", Values: []string{"invalid"}},
	}
	for in, want := range map[any]string{
		"036000291452": "00036000291452",
		"036000291453": "invalid",
		nil:            "invalid",
	} {
		got := ScalarToString(runStepPipeline(in, steps, nil, nil, "https://example.com", ExecuteOptions{}))
		if got != want {
			t.Errorf("pipeline(%v) = %q, want %q", in, got, want)
		}
	}
}

func TestValidateCheckDigitStep(t *testing.T) {
	ok := []StepSpec{
		{Op: "checkDigit", Scheme: "gtin"},
		{Op: "checkDigit", Scheme: "gtin", Normalize: "gtin14"},
		{Op: "checkDigit", Scheme: "isbn10"},
		{Op: "checkDigit", Scheme: "isbn13"},
		{Op: "checkDigit", Scheme: "issn"},
		{Op: "checkDigit", Scheme: "luhn"},
	}
	for _, st := range ok {
		if err := ValidateScalarStep(st); err != nil {
			t.Errorf("%+v: unexpected error %v", st, err)
		}
	}
	bad := []StepSpec{
		{Op: "checkDigit"},
		{Op: "checkDigit", Scheme: "ean"},
		{Op: "checkDigit", Scheme: "isbn13", Normalize: "gtin14"},
		{Op: "checkDigit", Scheme: "gtin", Normalize: "gtin13"},
		{Op: "trim", Scheme: "gtin"},
		{Op: "trim", Normalize: "gtin14"},
	}
	for _, st := range bad {
		if err := ValidateScalarStep(st); err == nil {
			t.Errorf("%+v: expected an error", st)
		}
	}
}

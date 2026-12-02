package dsl

import (
	"math"
	"testing"
)

func TestCurrencyFormatterAndParserRoundTripAllSupportedCurrencies(t *testing.T) {
	currencies := []string{
		"USD", "EUR", "GBP", "JPY", "CNY", "KRW", "INR",
		"CAD", "AUD", "NZD", "HKD", "SGD", "MXN", "BRL",
		"CHF", "SEK", "NOK", "DKK", "PLN",
	}
	for _, cur := range currencies {
		formatted := FormatCurrencyValue(1234.50, &CurrencyFormatSpec{Currency: cur, Decimals: intPtr(2)}, nil, nil)
		if formatted == "" {
			t.Fatalf("FormatCurrencyValue(%s) returned empty string", cur)
		}
		reformatted := FormatCurrencyValue(formatted, &CurrencyFormatSpec{Currency: cur, Decimals: intPtr(2)}, nil, nil)
		if reformatted != formatted {
			t.Fatalf("FormatCurrencyValue(%s) failed round-trip on its own output %q: got %q", cur, formatted, reformatted)
		}
		amt, _, ok := parsePriceNumberAndCurrency(formatted)
		if !ok || math.Abs(amt-1234.50) > 1e-6 {
			t.Fatalf("parsePriceNumberAndCurrency(%q) for %s failed: amt=%f ok=%v", formatted, cur, amt, ok)
		}
	}
}

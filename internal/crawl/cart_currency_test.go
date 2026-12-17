package crawl

import (
	"net/http"
	"strings"
	"testing"
)

func TestExtractSafeResponseHeadersReportsCartCurrencyOnly(t *testing.T) {
	h := http.Header{}
	h.Add("Set-Cookie", "_shopify_y=abc123; Path=/; HttpOnly")
	h.Add("Set-Cookie", "cart_currency=CAD; path=/; expires=Thu, 31 Dec 2026 00:00:00 GMT; SameSite=Lax")
	h.Set("Content-Language", "en-CA")
	h.Set("Content-Type", "application/json")
	got := extractSafeResponseHeaders(h)
	if got[CartCurrencyHeader] != "CAD" || got["content-language"] != "en-CA" {
		t.Fatalf("headers = %v", got)
	}
	for k, v := range got {
		if strings.EqualFold(k, "set-cookie") || strings.Contains(v, "abc123") || strings.Contains(v, "_shopify") {
			t.Fatalf("cookie data forwarded: %s=%q", k, v)
		}
	}

	for _, bad := range []string{"cart_currency=; path=/", "cart_currency=US Dollars", "cart_currency=1AB", "cart_currencyx=USD"} {
		h := http.Header{"Set-Cookie": []string{bad}}
		if got := extractSafeResponseHeaders(h); got[CartCurrencyHeader] != "" {
			t.Errorf("%q reported %q", bad, got[CartCurrencyHeader])
		}
	}
	if got := extractSafeResponseHeaders(http.Header{"Set-Cookie": []string{`Cart_Currency="usd"`}}); got[CartCurrencyHeader] != "USD" {
		t.Errorf("quoted lower-case value: %v", got)
	}
}

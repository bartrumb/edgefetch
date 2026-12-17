package extract

import "strings"

// CartCurrencyHeader is the response header a node adds with the ISO 4217 code a storefront priced the response in,
// read from Shopify's `Set-Cookie: cart_currency=XXX` (crawl.CartCurrencyHeader). Only the code leaves the node.
const CartCurrencyHeader = "x-edgefetch-cart-currency"

// ResponseCurrency returns the currency a storefront response was priced in, as the node reported it, or "".
func ResponseCurrency(headers map[string]string) string {
	for k, v := range headers {
		if !strings.EqualFold(k, CartCurrencyHeader) {
			continue
		}
		cur := strings.ToUpper(strings.TrimSpace(v))
		if len(cur) == 3 && isUpperASCIILetter(cur[0]) && isUpperASCIILetter(cur[1]) && isUpperASCIILetter(cur[2]) {
			return cur
		}
	}
	return ""
}

func isUpperASCIILetter(c byte) bool { return c >= 'A' && c <= 'Z' }

// WithResponseHeaders returns the match to format a twin body fetched with these response headers: the currency
// the node reported (ResponseCurrency) becomes the adapter's `{currency}` parameter, so a storefront twin prices
// its document in the currency of the response it parsed instead of assuming one. A route that captured its own
// `currency` keeps it. The receiver is not changed.
func (m *DeclarativeTwinMatch) WithResponseHeaders(headers map[string]string) *DeclarativeTwinMatch {
	if m == nil {
		return nil
	}
	cur := ResponseCurrency(headers)
	if cur == "" || m.params["currency"] != "" {
		return m
	}
	out := *m
	out.params = make(map[string]string, len(m.params)+1)
	for k, v := range m.params {
		out.params[k] = v
	}
	out.params["currency"] = cur
	return &out
}

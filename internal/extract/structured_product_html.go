package extract

import (
	"net/url"
	"strconv"
	"strings"
)

var (
	reMicrodataProductTypeSliceGo = newLazyRegexp(`(?i)^(?:https?://schema\.org/|schema:)?(?:Product|ProductGroup|IndividualProduct|ProductModel|SomeProducts)$`)
	reMicrodataOfferTypeSliceGo   = newLazyRegexp(`(?i)(?:^|\s)(?:https?://schema\.org/|schema:)?(?:Offer|AggregateOffer)(?:\s|$)`)
	reMicrodataRatingTypeSliceGo  = newLazyRegexp(`(?i)(?:^|\s)(?:https?://schema\.org/|schema:)?AggregateRating(?:\s|$)`)
	reMicrodataImageTypeSliceGo   = newLazyRegexp(`(?i)(?:^|\s)(?:https?://schema\.org/|schema:)?ImageObject(?:\s|$)`)
	reCurrencyCodeWordSliceGo     = newLazyRegexp(`(?i)\b(USD|EUR|GBP|CAD|AUD|CHF|JPY|CNY|SEK|NOK|DKK|PLN|NZD|INR)\b`)
	reParenSuffixSliceGo          = newLazyRegexp(`\s*\([^)]{1,40}\)\s*$`)
	reNonProductLdTypeSliceGo     = newLazyRegexp(`(?i)^(?:schema:)?(?:JobPosting|Article|NewsArticle|BlogPosting|TechArticle|ScholarlyArticle|QAPage|FAQPage|DiscussionForumPosting|HowTo|Recipe|Event|Person|Course|Dataset)$`)
	reSkipProductImageNameSliceGo = newLazyRegexp(`(?i)(?:logo|icon|favicon|avatar|badge|spinner|placeholder|1x1|pixel|spacer)`)
	reAlnumDigitCodeSliceGo       = newLazyRegexp(`[0-9]`)
	reCurrencyPrefixedPriceHintGo = newLazyRegexp(`(?i)(?:[$£€¥₹]\s*\d|\b(?:USD|EUR|GBP|CAD|AUD)\s+\d|\d+(?:[.,]\d{2})\s*[€£])`)
	reStrictCurrencySpanSliceGo   = newLazyRegexp(`^(?:(?:US|CA|AU)?[$£€¥₹]\s*\d[\d,]*(?:[.,]\d{1,2})?|(?:USD|EUR|GBP|CAD|AUD)\s+\d[\d,]*(?:[.,]\d{1,2})?|\d[\d,]*(?:[.,]\d{1,2})\s*(?:€|£|USD|EUR|GBP))$`)
)

// resolveStructuredProductURLSliceGo resolves a product URL candidate against finalURL while blocking
// unsafe schemes (`javascript:`, `data:`, `vbscript:`, `file:`, `mailto:`, etc.), backslashes, credentials,
// non-standard ports, and loopback/private/SSRF hostnames. Falls back to finalURL on invalid inputs.
func resolveStructuredProductURLSliceGo(rawURL, finalURL string) string {
	cleaned := strings.TrimSpace(StripInvisibleSchemaChars(rawURL))
	if cleaned == "" {
		return finalURL
	}
	if strings.HasPrefix(cleaned, `\`) || hasBackslashInAuthoritySchemaGo(cleaned) {
		return finalURL
	}
	// Check unsafe schemes (including HTML entity / whitespace obfuscated schemes) before url.Parse.
	// Protocol-relative `//` is handled explicitly below because IsDisallowedMarkdownLinkDestination rejects all `//`.
	if !strings.HasPrefix(cleaned, "//") && IsDisallowedMarkdownLinkDestination(cleaned) {
		return finalURL
	}

	var baseParsed *url.URL
	if strings.TrimSpace(finalURL) != "" {
		if bp, err := url.Parse(preEncodeWhitespaceForURLParseSchemaGo(strings.TrimSpace(finalURL))); err == nil {
			bpScheme := asciiLowerSliceGo(bp.Scheme)
			if (bpScheme == "https" || bpScheme == "http") && bp.Hostname() != "" {
				bp.Scheme = bpScheme
				baseParsed = bp
			}
		}
	}

	var resolved *url.URL
	if strings.HasPrefix(cleaned, "//") {
		if len(cleaned) <= 2 || cleaned[2] == '/' || cleaned[2] == '\\' {
			return finalURL
		}
		candidate := preEncodeWhitespaceForURLParseSchemaGo(cleaned)
		if baseParsed != nil {
			ref, err := url.Parse(candidate)
			if err != nil {
				return finalURL
			}
			resolved = baseParsed.ResolveReference(ref)
		} else {
			u, err := url.Parse("https:" + candidate)
			if err != nil {
				return finalURL
			}
			resolved = u
		}
	} else {
		preEncoded := preEncodeWhitespaceForURLParseSchemaGo(cleaned)
		ref, err := url.Parse(preEncoded)
		if err != nil {
			return finalURL
		}
		if ref.IsAbs() {
			resolved = ref
		} else if baseParsed != nil {
			resolved = baseParsed.ResolveReference(ref)
		} else {
			return finalURL
		}
	}

	if resolved == nil {
		return finalURL
	}
	scheme := asciiLowerSliceGo(resolved.Scheme)
	if scheme != "https" && scheme != "http" {
		return finalURL
	}
	resolved.Scheme = scheme
	if resolved.User != nil {
		return finalURL
	}
	port := resolved.Port()
	if port != "" && port != "80" && port != "443" {
		return finalURL
	}
	hostname := asciiLowerSliceGo(resolved.Hostname())
	if !IsSafePublicHostname(hostname) {
		return finalURL
	}
	if (scheme == "https" && port == "443") || (scheme == "http" && port == "80") || port == "" {
		resolved.Host = hostname
	} else {
		resolved.Host = hostname + ":" + port
	}
	if resolved.Path == "" {
		resolved.Path = "/"
	}
	return PercentEncodeUnsafeRecordURLChars(resolved.String())
}

// parseNumericPriceSpanSliceGo parses standard (`$1,299.00`) and European comma-decimal (`€199,99`, `1.299,00 €`) prices.
func parseNumericPriceSpanSliceGo(raw string) (float64, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, false
	}
	var span strings.Builder
	started := false
	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		if (c >= '0' && c <= '9') || (started && (c == '.' || c == ',')) {
			span.WriteByte(c)
			started = true
		} else if started {
			break
		}
	}
	s := span.String()
	if s == "" {
		return 0, false
	}
	// Trim any trailing '.' or ',' from the span.
	s = strings.TrimRight(s, ".,")
	if s == "" {
		return 0, false
	}
	lastComma := strings.LastIndexByte(s, ',')
	lastDot := strings.LastIndexByte(s, '.')
	var normalized string
	if lastComma > lastDot {
		afterComma := s[lastComma+1:]
		if len(afterComma) == 1 || len(afterComma) == 2 {
			// European decimal comma (e.g. "199,99" or "1.299,00").
			normalized = strings.ReplaceAll(s[:lastComma], ".", "") + "." + afterComma
		} else {
			// Thousands separator comma (e.g. "1,299").
			normalized = strings.ReplaceAll(s, ",", "")
		}
	} else {
		// Dot decimal or integer; strip grouping commas.
		normalized = strings.ReplaceAll(s, ",", "")
	}
	f, err := strconv.ParseFloat(normalized, 64)
	if err != nil {
		return 0, false
	}
	return f, true
}

func inferPriceCurrencySliceGo(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if m := reCurrencyCodeWordSliceGo.FindStringSubmatch(trimmed); len(m) >= 2 {
		return strings.ToUpper(m[1])
	}
	upper := strings.ToUpper(trimmed)
	switch {
	case strings.Contains(upper, "US$"):
		return "USD"
	case strings.Contains(upper, "CA$"), strings.Contains(upper, "C$"):
		return "CAD"
	case strings.Contains(upper, "AU$"), strings.Contains(upper, "A$"):
		return "AUD"
	case strings.Contains(trimmed, "£"):
		return "GBP"
	case strings.Contains(trimmed, "€"):
		return "EUR"
	}
	return ""
}

func normalizeAvailabilitySliceGo(raw string) string {
	s := strings.TrimSpace(reSchemaOrgPrefixSliceGo.ReplaceAllString(strings.TrimSpace(raw), ""))
	if s == "" {
		return ""
	}
	low := asciiLowerSliceGo(strings.Join(strings.Fields(s), " "))
	switch {
	case strings.Contains(low, "not in stock"), strings.Contains(low, "not-in-stock"), strings.Contains(low, "not instock"),
		strings.Contains(low, "not available"), strings.Contains(low, "no longer available"),
		strings.Contains(low, "out of stock"), strings.Contains(low, "outofstock"), strings.Contains(low, "sold out"), strings.Contains(low, "unavailable"):
		return "OutOfStock"
	case strings.Contains(low, "preorder"), strings.Contains(low, "pre-order"):
		return "PreOrder"
	case strings.Contains(low, "backorder"), strings.Contains(low, "back-order"):
		return "BackOrder"
	case strings.Contains(low, "in stock"), strings.Contains(low, "instock"), low == "available":
		return "InStock"
	default:
		return SanitizePlainMetadataText(s, 80)
	}
}

func firstNonEmptySliceGo(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func appendUniqueImageSliceGo(dst []string, rawImg, finalURL string) []string {
	norm := normalizePublicProductImageURLSliceGo(rawImg, finalURL)
	if norm == "" {
		return dst
	}
	for _, existing := range dst {
		if existing == norm {
			return dst
		}
	}
	return append(dst, norm)
}

func hasItemTypeTokenSliceGo(el *domNodeDOM, re *lazyRegexp) bool {
	if el == nil || el.attribs == nil {
		return false
	}
	raw, ok := el.attribs["itemtype"]
	if !ok || strings.TrimSpace(raw) == "" {
		return false
	}
	for _, tok := range strings.Fields(raw) {
		if re.MatchString(tok) {
			return true
		}
	}
	return false
}

func hasAttribDOM(el *domNodeDOM, name string) bool {
	if el == nil || el.attribs == nil {
		return false
	}
	_, ok := el.attribs[name]
	return ok
}

func microdataPropValueSliceGo(el *domNodeDOM, prop string, budget *visitBudgetDOM) string {
	if el == nil {
		return ""
	}
	switch prop {
	case "url", "image", "availability", "itemcondition":
		switch el.name {
		case "a", "area", "link":
			if v := strings.TrimSpace(el.attribs["href"]); v != "" {
				return v
			}
		case "img", "source":
			if v := firstNonEmptySliceGo(el.attribs["src"], el.attribs["data-src"]); v != "" {
				return v
			}
		}
		if v := strings.TrimSpace(el.attribs["content"]); v != "" {
			return v
		}
		return extractCleanNodeTextDOM(el, budget)
	default:
		if v := strings.TrimSpace(el.attribs["content"]); v != "" {
			return v
		}
		if el.name == "data" || el.name == "meter" || el.name == "input" {
			if v := strings.TrimSpace(el.attribs["value"]); v != "" {
				return v
			}
		}
		if el.name == "time" {
			if v := strings.TrimSpace(el.attribs["datetime"]); v != "" {
				return v
			}
		}
		return extractCleanNodeTextDOM(el, budget)
	}
}

func collectScopedMicrodataProps(root *domNodeDOM, budget *visitBudgetDOM, onProp func(prop string, el *domNodeDOM, isScope bool)) {
	if root == nil || budget == nil {
		return
	}
	var walk func(node *domNodeDOM, isRoot bool)
	walk = func(node *domNodeDOM, isRoot bool) {
		if node == nil || budget.remaining <= 0 {
			return
		}
		budget.remaining--
		if node.kind == nodeElementDOM && !isRoot {
			rawProp := strings.TrimSpace(node.attribs["itemprop"])
			isScope := hasAttribDOM(node, "itemscope")
			if rawProp != "" {
				for _, tok := range strings.Fields(asciiLowerSliceGo(rawProp)) {
					onProp(tok, node, isScope)
				}
			}
			// Scope isolation: never descend past a nested itemscope so Brand.name / Offer.name / Review don't leak.
			if isScope {
				return
			}
		}
		for _, ch := range node.children {
			if ch.kind == nodeElementDOM {
				walk(ch, false)
			}
		}
	}
	walk(root, true)
}

func parseMicrodataOfferScope(offerNode *domNodeDOM, budget *visitBudgetDOM) map[string]any {
	offer := make(map[string]any)
	collectScopedMicrodataProps(offerNode, budget, func(prop string, el *domNodeDOM, isScope bool) {
		if isScope {
			if prop == "pricespecification" {
				nested := parseMicrodataOfferScope(el, budget)
				for _, k := range []string{"price", "lowPrice", "priceCurrency"} {
					if offer[k] == nil && nested[k] != nil {
						offer[k] = nested[k]
					}
				}
			}
			return
		}
		val := microdataPropValueSliceGo(el, prop, budget)
		if val == "" {
			return
		}
		switch prop {
		case "name":
			if offer["name"] == nil {
				offer["name"] = val
			}
		case "sku":
			if offer["sku"] == nil {
				offer["sku"] = val
			}
		case "mpn":
			if offer["mpn"] == nil {
				offer["mpn"] = val
			}
		case "price":
			if offer["price"] == nil {
				offer["price"] = val
			}
		case "lowprice":
			if offer["lowPrice"] == nil {
				offer["lowPrice"] = val
			}
		case "pricecurrency":
			if offer["priceCurrency"] == nil {
				offer["priceCurrency"] = val
			}
		case "availability":
			if offer["availability"] == nil {
				offer["availability"] = val
			}
		case "url":
			if offer["url"] == nil {
				offer["url"] = val
			}
		}
	})
	return offer
}

func isInsideChromeAncestorsDOM(el *domNodeDOM) bool {
	for cur := el.parent; cur != nil; cur = cur.parent {
		if cur.kind != nodeElementDOM {
			continue
		}
		switch cur.name {
		case "nav", "header", "footer", "aside":
			return true
		}
	}
	return false
}

func normalizeSpecKeySliceGo(rawKey string) (normKey string, baseKey string) {
	k := asciiLowerSliceGo(strings.Join(strings.Fields(rawKey), " "))
	k = strings.TrimRight(k, ": \t")
	base := strings.TrimSpace(reParenSuffixSliceGo.ReplaceAllString(k, ""))
	return k, base
}

func toCamelSpecKeySliceGo(baseKey string) string {
	fields := strings.FieldsFunc(baseKey, func(r rune) bool {
		return !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'))
	})
	if len(fields) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString(fields[0])
	for i := 1; i < len(fields); i++ {
		f := fields[i]
		if f == "" {
			continue
		}
		if f[0] >= 'a' && f[0] <= 'z' {
			sb.WriteByte(f[0] - ('a' - 'A'))
			sb.WriteString(f[1:])
		} else {
			sb.WriteString(f)
		}
	}
	return sb.String()
}

func looksLikePartCodeSliceGo(val string) bool {
	trimmed := strings.TrimSpace(val)
	if trimmed == "" || len(trimmed) > 64 {
		return false
	}
	if !reAlnumDigitCodeSliceGo.MatchString(trimmed) {
		return false
	}
	if len(strings.Fields(trimmed)) > 3 {
		return false
	}
	if strings.Contains(trimmed, ". ") || strings.ContainsAny(trimmed, ";!?") {
		return false
	}
	return true
}

// plausibleGTINGo returns the digits of `raw` when they form a GS1 GTIN length (8, 12, 13 or 14 digits; ISBN-13 is a
// GTIN-13), after dropping spaces and hyphens. Anything else (hex or alphanumeric store IDs, ISBN-10, partial codes)
// returns "" so it is never reported as `gtin`; the raw value still appears under `specs`. Check digits are not
// enforced: real catalogs sometimes publish codes with a bad check digit, and dropping those would hide real barcodes.
func plausibleGTINGo(raw string) string {
	var b strings.Builder
	for _, r := range raw {
		switch {
		case r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == ' ' || r == '-' || r == ' ':
			continue
		default:
			return ""
		}
	}
	switch d := b.String(); len(d) {
	case 8, 12, 13, 14:
		return d
	default:
		return ""
	}
}

// firstPlausibleGTINGo returns the first candidate that passes plausibleGTINGo, in priority order.
func firstPlausibleGTINGo(candidates ...string) string {
	for _, c := range candidates {
		if g := plausibleGTINGo(c); g != "" {
			return g
		}
	}
	return ""
}

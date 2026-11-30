package extract

import (
	"bytes"
	"encoding/json"
	"fmt"
	stdhtml "html"
	"math"
	"net/url"
	"strconv"
	"strings"
)

const (
	wave3ResaleMaxHTMLBytes    = 2 * 1024 * 1024
	wave3ResaleStdHTMLMaxBytes = 1 * 1024 * 1024
	wave3ResaleMaxJSONBytes    = 4 * 1024 * 1024
	wave3ResaleMaxRecords      = 25
)

var (
	wave3ResaleRxNotFoundTitle = newLazyRegexp(`(?i)(?:^|\b)(?:404|410|403\s+forbidden|forbidden|page\s+not\s+found|not\s+found|error\s*404|we\s+couldn'?t\s+find\s+that\s+page|access\s+denied|request\s+(?:rejected|blocked)|could\s+not\s+be\s+satisfied|unauthorized|attention\s+required|just\s+a\s+moment|blocked|listing\s+not\s+found|item\s+not\s+found|item\s+not\s+available|product\s+not\s+found|posting\s+(?:has\s+been\s+)?deleted)(?:\b|$)`)
	wave3ResaleRxMaintTitle    = newLazyRegexp(`(?i)(?:scheduled\s+maintenance|temporarily\s+unavailable|service\s+unavailable|site\s+maintenance|under\s+maintenance|502\s+bad\s+gateway|503\s+service|down\s+for\s+maintenance)`)
	wave3ResaleRxErrorTitle    = newLazyRegexp(`(?i)^(?:(?:(?:400|401|403|404|406|410|429|500|502|503)\s+)?(?:internal\s+)?server\s+error|application\s+error|system\s+error|unexpected\s+error|error\s+page|(?:400|401|403|404|406|410|429|500|502|503|http\s+\d{3})\s+error|error\s+(?:400|401|403|404|406|410|429|500|502|503)|error)(?:\s*[|\-\x{2013}\x{2014}:]\s*.*)?$|^.*(?:\s*[|\-\x{2013}\x{2014}:]\s*error)$`)
	wave3ResaleRxGenericTitle  = newLazyRegexp(`(?i)^(?:loading\.{0,3}|home|welcome|search|log\s*in|sign\s*in|facebook|marketplace|gumroad|lemon\s*squeezy|payhip|sellfy|back\s*market|swappa|mercari|poshmark|depop|grailed|pinkbike|upway|the\s+pro'?s\s+closet|bicycle\s+blue\s+book|chairish|1stdibs)$`)
	wave3ResaleRxHTMLTag       = newLazyRegexp(`<[^>]+>`)
	wave3ResaleRxSpace         = newLazyRegexp(`[ \t\r\n]+`)
	wave3ResaleRxGTIN          = newLazyRegexp(`^(?:\d{8}|\d{12}|\d{13}|\d{14})$`)
	wave3ResaleRxCurrency3     = newLazyRegexp(`^[A-Z]{3}$`)
	wave3ResaleRxTitleTag      = newLazyRegexp(`(?is)<title\b[^>]*>(.*?)</title>`)
	wave3ResaleRxMetaTag       = newLazyRegexp(`(?is)<meta\b[^>]*>`)
	wave3ResaleRxNextData      = newLazyRegexp(`(?is)<script\b[^>]*\bid\s*=\s*["']__NEXT_DATA__["'][^>]*>(.*?)</script>`)
	wave3ResaleRxBBBPriceRange = newLazyRegexp(`\$([0-9][0-9,]*(?:\.[0-9]{1,2})?)\s*[-\x{2013}\x{2014}]\s*\$([0-9][0-9,]*(?:\.[0-9]{1,2})?)`)
	wave3ResaleRxBBBMSRP       = newLazyRegexp(`(?i)(?:original\s+msrp|msrp)\s*:?\s*\$([0-9][0-9,]*(?:\.[0-9]{1,2})?)`)
	wave3ResaleRxBBBTradeIn    = newLazyRegexp(`(?i)trade[- ]?in(?:\s+value)?\s*:?\s*\$([0-9][0-9,]*(?:\.[0-9]{1,2})?)`)
	wave3ResaleRxBBBTrend      = newLazyRegexp(`(?i)12[- ]?month\s+projected\s+trend\s*:?\s*([+-]?\s*\d+(?:\.\d+)?)\s*%`)
	wave3ResaleRxDimText       = newLazyRegexp(`(?i)\b(?:dimensions?|measurements?)\s*:?\s*([^\n<]{3,140})`)
	wave3ResaleRxCondText      = newLazyRegexp(`(?i)\bcondition\s*:?\s*([A-Za-z0-9 ,/&\-]{2,80})`)
)

// registerBuiltinHTMLModesWave3Resale registers this file's HTML modes; called once by ensureBuiltinHTMLModesRegistered.
func registerBuiltinHTMLModesWave3Resale() {
	registerWave3ResaleHTMLModes()
}

// RegisterWave3ResaleHTMLModes registers all Category P Resale & Marketplaces HTML modes lazily.
func RegisterWave3ResaleHTMLModes() {
	registerWave3ResaleHTMLModes()
}

func registerWave3ResaleHTMLModes() {
	for _, mode := range []string{
		"pinkbike_buysell_html",
		"used_bikes_shopify_html",
		"bicycle_blue_book_html",
		"back_market_swappa_html",
		"peer_resale_fashion_html",
		"local_classifieds_html",
		"creator_digital_stores_html",
		"chairish_1stdibs_html",
	} {
		m := mode
		registerExternalHTMLModeLazyBuiltin(m, func(rawHTML, baseURL string, _ func() string, extractorID string) *DeclarativePostFetchResult {
			return Wave3ResaleRunHTML(m, rawHTML, baseURL, extractorID)
		})
	}
}

// IsWave3ResaleHTMLMode reports whether mode is one of the 8 Category P HTML modes (#360-#367).
func IsWave3ResaleHTMLMode(mode string) bool {
	switch mode {
	case "pinkbike_buysell_html",
		"used_bikes_shopify_html",
		"bicycle_blue_book_html",
		"back_market_swappa_html",
		"peer_resale_fashion_html",
		"local_classifieds_html",
		"creator_digital_stores_html",
		"chairish_1stdibs_html":
		return true
	default:
		return false
	}
}

// IsWave3ResaleJSONMode reports whether mode is one of the Category P JSON formatters (`reverb_listing_json`, `reverb_search_json`).
func IsWave3ResaleJSONMode(mode string) bool {
	switch mode {
	case "reverb_listing_json", "reverb_search_json":
		return true
	default:
		return false
	}
}

func wave3ResaleDefaultExtractorID(mode string) string {
	switch mode {
	case "reverb_listing_json", "reverb_search_json":
		return "reverb"
	case "pinkbike_buysell_html":
		return "pinkbike-buysell"
	case "used_bikes_shopify_html":
		return "used-bikes-shopify"
	case "bicycle_blue_book_html":
		return "bicycle-blue-book"
	case "back_market_swappa_html":
		return "back-market-swappa"
	case "peer_resale_fashion_html":
		return "peer-resale-fashion"
	case "local_classifieds_html":
		return "local-classifieds-marketplaces"
	case "creator_digital_stores_html":
		return "creator-digital-stores"
	case "chairish_1stdibs_html":
		return "chairish-1stdibs"
	default:
		return ""
	}
}

// Wave3ResaleRunHTML executes a Category P HTML extractor and returns DeclarativePostFetchResult.
func Wave3ResaleRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if !IsWave3ResaleHTMLMode(mode) || len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	maxHTML := wave3ResaleStdHTMLMaxBytes
	if mode == "peer_resale_fashion_html" || mode == "used_bikes_shopify_html" || mode == "local_classifieds_html" || mode == "chairish_1stdibs_html" {
		maxHTML = wave3ResaleMaxHTMLBytes
	}
	if len(rawHTML) > maxHTML {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, maxHTML)
	}
	trimmedStart := strings.TrimLeft(rawHTML, " \t\r\n")
	if trimmedStart == "" || trimmedStart[0] == '{' || trimmedStart[0] == '[' {
		return nil
	}
	probe := rawHTML
	if len(probe) > 65536 {
		probe = probe[:65536]
	}
	probeLower := asciiLowerExtractString(probe)
	urlLower := asciiLowerExtractString(baseURL)

	if !wave3ResaleMatchesModePrefilter(mode, probeLower, urlLower) {
		return nil
	}
	if wave3ResaleHasCommonNegativeShell(mode, rawHTML, probeLower, urlLower) {
		return nil
	}
	if extractorID == "" {
		extractorID = wave3ResaleDefaultExtractorID(mode)
	}

	var res *DeclarativePostFetchResult
	switch mode {
	case "pinkbike_buysell_html":
		res = wave3ResaleExtractPinkbikeHTML(rawHTML, baseURL, extractorID)
	case "used_bikes_shopify_html":
		res = wave3ResaleExtractUsedBikesHTML(rawHTML, baseURL, urlLower, extractorID)
	case "bicycle_blue_book_html":
		res = wave3ResaleExtractBicycleBlueBookHTML(rawHTML, baseURL, extractorID)
	case "back_market_swappa_html":
		res = wave3ResaleExtractBackMarketSwappaHTML(rawHTML, baseURL, extractorID)
	case "peer_resale_fashion_html":
		res = wave3ResaleExtractPeerResaleHTML(rawHTML, baseURL, extractorID)
	case "local_classifieds_html":
		res = wave3ResaleExtractLocalClassifiedsHTML(rawHTML, baseURL, urlLower, extractorID)
	case "creator_digital_stores_html":
		res = wave3ResaleExtractCreatorStoresHTML(rawHTML, baseURL, extractorID)
	case "chairish_1stdibs_html":
		res = wave3ResaleExtractChairish1stDibsHTML(rawHTML, baseURL, extractorID)
	}
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return nil
	}
	return wave3ResaleFinalizePostFetch(res)
}

// RunWave3ResaleHTMLMode executes a Category P HTML extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunWave3ResaleHTMLMode(mode, rawHTML, baseURL string) (string, bool) {
	res := Wave3ResaleRunHTML(mode, rawHTML, baseURL, wave3ResaleDefaultExtractorID(mode))
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return "", false
	}
	res = sanitizePostFetchResultDeclHTML(res)
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return "", false
	}
	encoded, err := json.Marshal(res)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// FormatWave3ResaleJSONDoc formats a Category P JSON twin payload into DeclarativeFormattedDoc.
func FormatWave3ResaleJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave3ResaleJSONMode(mode) || len(raw) == 0 || len(raw) > wave3ResaleMaxJSONBytes {
		return nil, false
	}
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte("\xEF\xBB\xBF")))
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, false
	}
	parsed, ok := decodeJSONWithNumbers(trimmed)
	if !ok || parsed == nil {
		return nil, false
	}
	obj, isObj := parsed.(map[string]any)
	if !isObj || wave3ResaleIsGenericJSONError(obj) {
		return nil, false
	}
	var doc *DeclarativeFormattedDoc
	var handled bool
	switch mode {
	case "reverb_listing_json":
		doc, handled = wave3ResaleFormatReverbListingJSON(obj, origURL)
	case "reverb_search_json":
		doc, handled = wave3ResaleFormatReverbSearchJSON(obj, origURL)
	}
	if !handled || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return wave3ResaleFinalizeDoc(doc), true
}

// FormatWave3ResaleJSONMode formats a Category P JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave3ResaleJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave3ResaleJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// ── Prefilters & Shared Hygiene Helpers ──────────────────────────────────────────────────────────

func wave3ResaleMatchesModePrefilter(mode, probeLower, urlLower string) bool {
	switch mode {
	case "pinkbike_buysell_html":
		return strings.Contains(urlLower, "pinkbike.com") ||
			strings.Contains(probeLower, "pinkbike") ||
			strings.Contains(probeLower, "buysell")
	case "used_bikes_shopify_html":
		return strings.Contains(urlLower, "upway.co") ||
			strings.Contains(urlLower, "theproscloset.com") ||
			strings.Contains(probeLower, "data-upway-hydrogen") ||
			strings.Contains(probeLower, "upway") ||
			strings.Contains(probeLower, "theproscloset") ||
			strings.Contains(probeLower, "application/ld+json")
	case "bicycle_blue_book_html":
		return strings.Contains(urlLower, "bicyclebluebook.com") ||
			strings.Contains(probeLower, "bicyclebluebook") ||
			strings.Contains(probeLower, "bicycle blue book") ||
			strings.Contains(probeLower, "original msrp")
	case "back_market_swappa_html":
		return strings.Contains(urlLower, "backmarket.com") ||
			strings.Contains(urlLower, "swappa.com") ||
			strings.Contains(probeLower, "backmarket") ||
			strings.Contains(probeLower, "back market") ||
			strings.Contains(probeLower, "swappa")
	case "peer_resale_fashion_html":
		return strings.Contains(urlLower, "poshmark.com") ||
			strings.Contains(urlLower, "mercari.com") ||
			strings.Contains(urlLower, "depop.com") ||
			strings.Contains(urlLower, "grailed.com") ||
			strings.Contains(probeLower, "poshmark") ||
			strings.Contains(probeLower, "mercari") ||
			strings.Contains(probeLower, "depop") ||
			strings.Contains(probeLower, "grailed")
	case "local_classifieds_html":
		return strings.Contains(urlLower, "craigslist.org") ||
			strings.Contains(urlLower, "offerup.com") ||
			strings.Contains(urlLower, "facebook.com") ||
			strings.Contains(probeLower, "craigslist") ||
			strings.Contains(probeLower, "offerup") ||
			strings.Contains(probeLower, "postingbody") ||
			strings.Contains(probeLower, "marketplace")
	case "creator_digital_stores_html":
		return strings.Contains(urlLower, "gumroad.com") ||
			strings.Contains(urlLower, "lemonsqueezy.com") ||
			strings.Contains(urlLower, "payhip.com") ||
			strings.Contains(urlLower, "sellfy.") ||
			strings.Contains(probeLower, "gumroad") ||
			strings.Contains(probeLower, "lemonsqueezy") ||
			strings.Contains(probeLower, "lemon squeezy") ||
			strings.Contains(probeLower, "payhip") ||
			strings.Contains(probeLower, "sellfy")
	case "chairish_1stdibs_html":
		return strings.Contains(urlLower, "chairish.com") ||
			strings.Contains(urlLower, "1stdibs.com") ||
			strings.Contains(probeLower, "chairish") ||
			strings.Contains(probeLower, "1stdibs")
	default:
		return false
	}
}

func wave3ResaleIsNegativeURL(urlLower string) bool {
	if urlLower == "" {
		return false
	}
	if strings.Contains(urlLower, "/404") ||
		strings.Contains(urlLower, "/not-found") ||
		strings.Contains(urlLower, "/page-not-found") ||
		strings.Contains(urlLower, "/maintenance") ||
		strings.Contains(urlLower, "error=true") ||
		strings.Contains(urlLower, "error=1") {
		return true
	}
	pathOnly := urlLower
	if idx := strings.Index(pathOnly, "://"); idx >= 0 {
		rest := pathOnly[idx+3:]
		if slash := strings.IndexByte(rest, '/'); slash >= 0 {
			pathOnly = rest[slash:]
		} else {
			pathOnly = "/"
		}
	}
	if cut := strings.IndexAny(pathOnly, "?#"); cut >= 0 {
		pathOnly = pathOnly[:cut]
	}
	return strings.HasSuffix(pathOnly, "/error") ||
		strings.Contains(pathOnly, "/error/") ||
		strings.HasSuffix(pathOnly, "/error.html") ||
		strings.HasSuffix(pathOnly, "/error.htm") ||
		strings.HasSuffix(pathOnly, "/error.aspx") ||
		strings.HasSuffix(pathOnly, "/login") ||
		strings.Contains(pathOnly, "/login/") ||
		strings.Contains(pathOnly, "/testchallengepage")
}

func wave3ResaleIsNegativeTitle(title string) bool {
	t := strings.TrimSpace(title)
	if t == "" {
		return false
	}
	return wave3ResaleRxNotFoundTitle.MatchString(t) ||
		wave3ResaleRxMaintTitle.MatchString(t) ||
		wave3ResaleRxErrorTitle.MatchString(t)
}

func wave3ResaleIsGenericTitle(title string) bool {
	return wave3ResaleRxGenericTitle.MatchString(strings.TrimSpace(title))
}

func wave3ResaleContainsASCIIFold(haystack, needleLower string) bool {
	return indexFoldASCIIExtract(haystack, needleLower) >= 0
}

func wave3ResaleSlimHTMLForDOM(rawHTML string, maxBytes int) string {
	slim := stripScriptsAndStylesDeclHTML(rawHTML)
	if maxBytes > 0 && len(slim) > maxBytes {
		slim = truncateUTF8SafeFullDocGo(slim, maxBytes)
	}
	return slim
}

func wave3ResaleExtractTitleBounded(rawHTML string) string {
	head := rawHTML
	if len(head) > 65536 {
		head = head[:65536]
	}
	if !wave3ResaleContainsASCIIFold(head, "<title") {
		return ""
	}
	if m := wave3ResaleRxTitleTag.FindStringSubmatch(head); len(m) >= 2 {
		return wave3ResaleCleanText(m[1])
	}
	return ""
}

func wave3ResaleExtractMetaBounded(rawHTML, targetKey string) string {
	head := rawHTML
	if len(head) > 65536 {
		head = head[:65536]
	}
	if !wave3ResaleContainsASCIIFold(head, "<meta") || !wave3ResaleContainsASCIIFold(head, strings.ToLower(targetKey)) {
		return ""
	}
	for _, tag := range wave3ResaleRxMetaTag.FindAllString(head, 80) {
		attrs := parseHTMLTagAttrsGo(tag)
		k := strings.ToLower(wave3ResaleFirstNonEmpty(attrs["property"], attrs["name"]))
		if strings.EqualFold(k, targetKey) {
			if c := strings.TrimSpace(attrs["content"]); c != "" {
				return stdhtml.UnescapeString(c)
			}
		}
	}
	return ""
}

func wave3ResaleHasCommonNegativeShell(mode, rawHTML, probeLower, urlLower string) bool {
	if wave3ResaleIsNegativeURL(urlLower) {
		return true
	}
	for _, marker := range []string{
		"cf-browser-verification",
		"cf-mitigated",
		"_cf_chl_opt",
		"cf_chl_opt",
		"attention required! | cloudflare",
		"just a moment...",
		"checking your browser",
		"errors.edgesuite.net",
		"error from cloudfront",
		"the request could not be satisfied",
		"you don't have permission to access",
		"the requested url was rejected",
		"your support id is",
		"geo.captcha-delivery.com",
		"captcha-delivery.com",
		"vercel security checkpoint",
		"failed to verify your browser",
		"scheduled maintenance",
		"down for maintenance",
		"temporarily unavailable",
		"site maintenance",
		"bot-need-challenge",
		"testchallengepage",
		"forbidden - depop",
		"this posting has been deleted",
		"this posting has expired",
		"listing not found",
		"whoops, we couldn't find that page",
		"log in to facebook",
		"you must log in to continue",
		`id="login_form"`,
		`name="login_form"`,
	} {
		if strings.Contains(probeLower, marker) {
			return true
		}
	}

	title := wave3ResaleExtractTitleBounded(rawHTML)
	if wave3ResaleIsNegativeTitle(title) {
		return true
	}
	if canon := strings.ToLower(wave3ResaleExtractMetaBounded(rawHTML, "og:url")); strings.HasSuffix(canon, "/404") || strings.Contains(canon, "/404?") {
		return true
	}

	rawLower := probeLower
	if len(rawHTML) > len(probeLower) && len(rawHTML) <= 256*1024 {
		rawLower = asciiLowerExtractString(rawHTML)
	}
	// Password input without Product/ItemList JSON-LD indicates a login wall.
	if (strings.Contains(rawLower, `type="password"`) || strings.Contains(rawLower, `type='password'`)) &&
		!strings.Contains(rawLower, `"product"`) && !strings.Contains(rawLower, `"itemlist"`) {
		return true
	}

	hasRichMarkers := hasJSONLDScriptToken(rawLower) ||
		strings.Contains(rawLower, "<h1") ||
		strings.Contains(rawLower, "<article") ||
		strings.Contains(rawLower, "<table") ||
		strings.Contains(rawLower, "__next_data__") ||
		strings.Contains(rawLower, "__initial_state__") ||
		strings.Contains(rawLower, "postingbody") ||
		strings.Contains(rawLower, "buysell") ||
		(strings.Contains(rawLower, "data-page=") && (strings.Contains(rawLower, "&quot;props&quot;") || strings.Contains(rawLower, `"props"`)))
	if !hasRichMarkers && len(rawHTML) > 65536 {
		tail := rawHTML[65536:]
		hasRichMarkers = indexFoldASCIIExtract(tail, "<h1") >= 0 ||
			indexFoldASCIIExtract(tail, "<table") >= 0 ||
			indexFoldASCIIExtract(tail, "application/ld+json") >= 0 ||
			(indexFoldASCIIExtract(tail, "data-page=") >= 0 && (indexFoldASCIIExtract(tail, `"props"`) >= 0 || indexFoldASCIIExtract(tail, "&quot;props&quot;") >= 0))
	}
	if (strings.Contains(probeLower, "challenge-platform") || strings.Contains(probeLower, "cf-turnstile")) &&
		len(rawHTML) < 16384 && !hasRichMarkers {
		return true
	}
	if (wave3HasEmptyRootDivShell(rawHTML, probeLower, true) || strings.Contains(rawLower, `id="mount_0_0"`)) && !hasRichMarkers {
		return true
	}
	return false
}

func wave3ResaleIsGenericJSONError(obj map[string]any) bool {
	if obj == nil {
		return true
	}
	if succ, ok := obj["success"].(bool); ok && !succ {
		return true
	}
	if errFlag, ok := obj["error"].(bool); ok && errFlag {
		return true
	}
	for _, k := range []string{"error", "errors", "errorMessages", "error_message", "errorMessage", "errorCode", "error_description", "fault"} {
		if v, exists := obj[k]; exists && v != nil {
			switch tv := v.(type) {
			case string:
				if strings.TrimSpace(tv) != "" {
					return true
				}
			case []any:
				if len(tv) > 0 {
					return true
				}
			case map[string]any:
				if len(tv) > 0 {
					return true
				}
			case bool:
				if tv {
					return true
				}
			}
		}
	}
	for _, k := range []string{"error_code", "statusCode", "status_code", "status"} {
		if f, ok := wave3ResaleFloatVal(obj[k]); ok && f >= 400 {
			return true
		}
	}
	for _, mk := range []string{"message", "detail"} {
		if msg := wave3ResalePlain(obj[mk], 240); msg != "" && len(obj) <= 4 {
			lm := strings.ToLower(msg)
			if strings.Contains(lm, "not found") ||
				strings.Contains(lm, "unauthorized") ||
				strings.Contains(lm, "invalid") ||
				strings.Contains(lm, "forbidden") ||
				strings.Contains(lm, "does not exist") ||
				strings.Contains(lm, "accept-version") {
				return true
			}
		}
	}
	return false
}

func wave3ResaleIntPtr(n int) *int    { return &n }
func wave3ResaleBoolPtr(b bool) *bool { return &b }

func wave3ResaleFinalizeDoc(doc *DeclarativeFormattedDoc) *DeclarativeFormattedDoc {
	if doc == nil {
		return nil
	}
	if len(doc.Records) > wave3ResaleMaxRecords {
		if doc.Total == nil {
			doc.Total = wave3ResaleIntPtr(len(doc.Records))
		}
		doc.Records = doc.Records[:wave3ResaleMaxRecords]
		doc.Returned = wave3ResaleIntPtr(len(doc.Records))
		doc.Truncated = wave3ResaleBoolPtr(true)
		if doc.NextCursor == "" {
			doc.NextCursor = strconv.Itoa(len(doc.Records))
		}
	}
	if sanitized, ok := sanitizeDeclarativeFormattedDocGo(doc); ok && sanitized != nil {
		return sanitized
	}
	return nil
}

func wave3ResaleFinalizePostFetch(res *DeclarativePostFetchResult) *DeclarativePostFetchResult {
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return nil
	}
	if len(res.Records) > wave3ResaleMaxRecords {
		if res.Total == nil {
			res.Total = wave3ResaleIntPtr(len(res.Records))
		}
		res.Records = res.Records[:wave3ResaleMaxRecords]
		res.Returned = wave3ResaleIntPtr(len(res.Records))
		res.Truncated = wave3ResaleBoolPtr(true)
		if res.NextCursor == "" {
			res.NextCursor = strconv.Itoa(len(res.Records))
		}
	}
	return res
}

func wave3ResaleCleanText(s string) string {
	if s == "" {
		return ""
	}
	if strings.IndexByte(s, '<') >= 0 {
		s = wave3ResaleRxHTMLTag.ReplaceAllString(s, " ")
	}
	if strings.IndexByte(s, '&') >= 0 {
		s = stdhtml.UnescapeString(s)
		if strings.IndexByte(s, '<') >= 0 {
			s = wave3ResaleRxHTMLTag.ReplaceAllString(s, " ")
		}
	}
	if !strings.ContainsAny(s, "\t\r\n") && !strings.Contains(s, "  ") {
		return strings.TrimSpace(s)
	}
	return strings.TrimSpace(wave3ResaleRxSpace.ReplaceAllString(s, " "))
}

func wave3ResaleStringVal(v any) string {
	switch tv := v.(type) {
	case string:
		return strings.TrimSpace(tv)
	case json.Number:
		return tv.String()
	case float64:
		if math.IsNaN(tv) || math.IsInf(tv, 0) {
			return ""
		}
		if tv == math.Trunc(tv) {
			return strconv.FormatInt(int64(tv), 10)
		}
		return strconv.FormatFloat(tv, 'f', -1, 64)
	case int:
		return strconv.Itoa(tv)
	case int64:
		return strconv.FormatInt(tv, 10)
	case bool:
		if tv {
			return "true"
		}
		return "false"
	default:
		return ""
	}
}

func wave3ResaleFloatVal(v any) (float64, bool) {
	switch tv := v.(type) {
	case float64:
		if math.IsNaN(tv) || math.IsInf(tv, 0) {
			return 0, false
		}
		return tv, true
	case int:
		return float64(tv), true
	case int64:
		return float64(tv), true
	case json.Number:
		f, err := tv.Float64()
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	case string:
		s := strings.TrimSpace(strings.ReplaceAll(strings.TrimPrefix(strings.TrimSpace(tv), "$"), ",", ""))
		if s == "" {
			return 0, false
		}
		f, err := strconv.ParseFloat(s, 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	default:
		return 0, false
	}
}

func wave3ResalePlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(wave3ResaleCleanText(wave3ResaleStringVal(v)), maxLen)
}

func wave3ResaleFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func wave3ResaleValidGTIN(raw string) string {
	s := strings.TrimSpace(raw)
	if wave3ResaleRxGTIN.MatchString(s) {
		return s
	}
	return ""
}

func wave3ResaleValidCurrency(raw string) string {
	s := strings.ToUpper(strings.TrimSpace(raw))
	if wave3ResaleRxCurrency3.MatchString(s) {
		return s
	}
	return ""
}

func wave3ResaleFormatPrice(amount any, currency string) (string, string, string) {
	cur := wave3ResaleValidCurrency(currency)
	f, ok := wave3ResaleFloatVal(amount)
	if !ok || f < 0 {
		return "", "", cur
	}
	numStr := strconv.FormatFloat(f, 'f', 2, 64)
	if cur != "" {
		return fmt.Sprintf("%s %s", numStr, cur), numStr, cur
	}
	return numStr, numStr, ""
}

func wave3ResaleCapitalizeWords(s string) string {
	parts := strings.Fields(s)
	for i, p := range parts {
		if len(p) > 0 && p[0] >= 'a' && p[0] <= 'z' {
			parts[i] = string(p[0]-'a'+'A') + p[1:]
		}
	}
	return strings.Join(parts, " ")
}

func wave3ResaleAddLink(links *[]string, seen map[string]bool, raw, base string) {
	u := SanitizeSchemaHTTPSURL(raw, base)
	if u != "" && !seen[u] {
		seen[u] = true
		*links = append(*links, u)
	}
}

func wave3ResaleNestedMap(obj map[string]any, keys ...string) map[string]any {
	cur := obj
	for _, k := range keys {
		if cur == nil {
			return nil
		}
		next, ok := cur[k].(map[string]any)
		if !ok {
			return nil
		}
		cur = next
	}
	return cur
}

func wave3ResaleExtractTitle(doc *HTMLDoc, rawHTML string) string {
	if doc != nil {
		if h1 := SanitizeSchemaPlainField(wave3ResaleCleanText(doc.Text("h1")), 240); h1 != "" && !wave3ResaleIsGenericTitle(h1) && !wave3ResaleIsNegativeTitle(h1) {
			return h1
		}
	}
	if og := SanitizeSchemaPlainField(wave3ResaleExtractMetaBounded(rawHTML, "og:title"), 240); og != "" && !wave3ResaleIsGenericTitle(og) && !wave3ResaleIsNegativeTitle(og) {
		return og
	}
	if t := SanitizeSchemaPlainField(wave3ResaleExtractTitleBounded(rawHTML), 240); t != "" && !wave3ResaleIsGenericTitle(t) && !wave3ResaleIsNegativeTitle(t) {
		return t
	}
	return ""
}

func wave3ResaleExtractMetaDesc(rawHTML string) string {
	return wave3ResaleFirstNonEmpty(
		SanitizeSchemaPlainField(wave3ResaleExtractMetaBounded(rawHTML, "og:description"), 600),
		SanitizeSchemaPlainField(wave3ResaleExtractMetaBounded(rawHTML, "description"), 600),
	)
}

func wave3ResaleHasSchemaType(obj map[string]any, wanted ...string) bool {
	if obj == nil {
		return false
	}
	check := func(s string) bool {
		low := strings.ToLower(strings.TrimSpace(s))
		if idx := strings.LastIndexByte(low, '/'); idx >= 0 {
			low = low[idx+1:]
		}
		for _, w := range wanted {
			if low == strings.ToLower(w) {
				return true
			}
		}
		return false
	}
	switch t := obj["@type"].(type) {
	case string:
		return check(t)
	case []any:
		for _, it := range t {
			if s, ok := it.(string); ok && check(s) {
				return true
			}
		}
	}
	return false
}

func wave3ResaleCleanSchemaEnum(raw string) string {
	s := strings.TrimSpace(raw)
	if idx := strings.LastIndexByte(s, '/'); idx >= 0 && idx+1 < len(s) {
		s = s[idx+1:]
	}
	return SanitizeSchemaPlainField(s, 80)
}

func wave3ResaleExtractBrandName(v any) string {
	switch tv := v.(type) {
	case string:
		return SanitizeSchemaPlainField(tv, 120)
	case map[string]any:
		return SanitizeSchemaPlainField(wave3ResaleStringVal(tv["name"]), 120)
	case []any:
		for _, el := range tv {
			if n := wave3ResaleExtractBrandName(el); n != "" {
				return n
			}
		}
	}
	return ""
}

func wave3ResaleExtractJSONLDProduct(ldObjs []map[string]any) map[string]any {
	for _, obj := range ldObjs {
		if wave3ResaleHasSchemaType(obj, "Product", "IndividualProduct", "ProductModel") {
			return obj
		}
	}
	for _, obj := range ldObjs {
		if wave3ResaleHasSchemaType(obj, "ProductGroup") {
			return obj
		}
	}
	return nil
}

type wave3ResaleOfferInfo struct {
	Price        string
	Currency     string
	LowPrice     string
	HighPrice    string
	OfferCount   string
	Availability string
	Condition    string
	Seller       string
	URL          string
}

func wave3ResaleParseOffers(v any, baseURL string) []wave3ResaleOfferInfo {
	var out []wave3ResaleOfferInfo
	parseOne := func(m map[string]any) {
		if m == nil {
			return
		}
		cur := wave3ResaleValidCurrency(wave3ResaleStringVal(m["priceCurrency"]))
		var info wave3ResaleOfferInfo
		info.Currency = cur
		if _, pStr, _ := wave3ResaleFormatPrice(m["price"], cur); pStr != "" {
			info.Price = pStr
		} else if ps, okP := wave3ResaleNestedMap(m, "priceSpecification"), true; okP && ps != nil {
			if pCur := wave3ResaleFirstNonEmpty(cur, wave3ResaleValidCurrency(wave3ResaleStringVal(ps["priceCurrency"]))); pCur != "" {
				info.Currency = pCur
			}
			if _, pStr2, _ := wave3ResaleFormatPrice(ps["price"], info.Currency); pStr2 != "" {
				info.Price = pStr2
			}
		}
		if _, lp, _ := wave3ResaleFormatPrice(m["lowPrice"], cur); lp != "" {
			info.LowPrice = lp
		}
		if _, hp, _ := wave3ResaleFormatPrice(m["highPrice"], cur); hp != "" {
			info.HighPrice = hp
		}
		if f, ok := wave3ResaleFloatVal(m["offerCount"]); ok && f >= 0 {
			info.OfferCount = strconv.Itoa(int(f))
		}
		info.Availability = wave3ResaleCleanSchemaEnum(wave3ResaleStringVal(m["availability"]))
		info.Condition = wave3ResaleCleanSchemaEnum(wave3ResaleStringVal(m["itemCondition"]))
		info.Seller = wave3ResaleExtractBrandName(m["seller"])
		info.URL = SanitizeSchemaHTTPSURL(wave3ResaleStringVal(m["url"]), baseURL)
		if info.Price != "" || info.LowPrice != "" || info.Availability != "" || info.Condition != "" {
			out = append(out, info)
		}
	}
	switch tv := v.(type) {
	case map[string]any:
		if nested, hasNested := tv["offers"]; hasNested {
			out = append(out, wave3ResaleParseOffers(nested, baseURL)...)
		}
		if len(out) == 0 {
			parseOne(tv)
		}
	case []any:
		for _, el := range tv {
			if len(out) >= 12 {
				break
			}
			if em, ok := el.(map[string]any); ok {
				parseOne(em)
			}
		}
	}
	return out
}

func wave3ResaleExtractNextDataObj(rawHTML string) map[string]any {
	if !strings.Contains(rawHTML, "__NEXT_DATA__") && !wave3ResaleContainsASCIIFold(rawHTML, "__next_data__") {
		return nil
	}
	m := wave3ResaleRxNextData.FindStringSubmatch(rawHTML)
	if len(m) < 2 {
		return nil
	}
	raw := strings.TrimSpace(m[1])
	if raw == "" || raw[0] != '{' {
		return nil
	}
	parsed, ok := decodeJSONWithNumbers([]byte(raw))
	if !ok {
		return nil
	}
	obj, _ := parsed.(map[string]any)
	return obj
}

func wave3ResaleExtractBalancedJSONField(src, key string) (string, bool) {
	needle := `"` + key + `"`
	pos := 0
	for pos < len(src) {
		rel := strings.Index(src[pos:], needle)
		if rel < 0 {
			return "", false
		}
		after := pos + rel + len(needle)
		for after < len(src) && (src[after] == ' ' || src[after] == '\t' || src[after] == '\r' || src[after] == '\n') {
			after++
		}
		if after < len(src) && src[after] == ':' {
			if raw, _, ok := ExtractBalancedJSONAt(src, after+1, 512*1024); ok {
				return raw, true
			}
		}
		pos += rel + len(needle)
	}
	return "", false
}

func wave3ResaleExtractInitStateObj(rawHTML string) map[string]any {
	idx := indexFoldASCIIExtract(rawHTML, "window.__initial_state__")
	if idx < 0 {
		return nil
	}
	rawJSON, _, ok := ExtractBalancedJSONAt(rawHTML, idx+len("window.__INITIAL_STATE__"), 1_200_000)
	if !ok || rawJSON == "" || rawJSON[0] != '{' {
		return nil
	}

	// Fast bounded path for Poshmark's $_listing.listing without full-tree 500KB JSON decode.
	if subRaw, okSub := wave3ResaleExtractBalancedJSONField(rawJSON, "$_listing"); okSub {
		if lstRaw, okLst := wave3ResaleExtractBalancedJSONField(subRaw, "listing"); okLst {
			if parsedLst, okParse := decodeJSONWithNumbers([]byte(lstRaw)); okParse {
				if lstMap, okMap := parsedLst.(map[string]any); okMap {
					return map[string]any{"$_listing": map[string]any{"listing": lstMap}}
				}
			}
		}
	}

	// Streaming top-level key decoder fallback (skips unrelated Vuex/Redux state).
	dec := json.NewDecoder(strings.NewReader(rawJSON))
	dec.UseNumber()
	tok, err := dec.Token()
	if err != nil {
		return nil
	}
	if d, okD := tok.(json.Delim); !okD || d != '{' {
		return nil
	}
	out := make(map[string]any)
	for dec.More() {
		kTok, errK := dec.Token()
		if errK != nil {
			break
		}
		key, _ := kTok.(string)
		var valRaw json.RawMessage
		if errV := dec.Decode(&valRaw); errV != nil {
			break
		}
		if key == "$_listing" || key == "listing" {
			if parsed, okP := decodeJSONWithNumbers(valRaw); okP {
				out[key] = parsed
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func wave3ResaleTitleFromURLSlug(itemURL string) string {
	u, err := url.Parse(strings.TrimSpace(itemURL))
	if err != nil {
		return ""
	}
	p := strings.Trim(u.Path, "/")
	if p == "" {
		return ""
	}
	if idx := strings.LastIndexByte(p, '/'); idx >= 0 {
		p = p[idx+1:]
	}
	for _, ext := range []string{".html", ".htm", ".php"} {
		if strings.HasSuffix(strings.ToLower(p), ext) {
			p = p[:len(p)-len(ext)]
			break
		}
	}
	if strings.Contains(p, "%") {
		if unesc, uErr := url.PathUnescape(p); uErr == nil {
			p = unesc
		}
	}
	p = strings.NewReplacer("-", " ", "_", " ").Replace(p)
	tokens := strings.Fields(p)
	if len(tokens) == 0 {
		return ""
	}
	// Drop trailing Poshmark-style hex ID (e.g. 6a67deaeb6af921bbc5288a4) or numeric ID when descriptive words precede it.
	if len(tokens) >= 2 {
		last := tokens[len(tokens)-1]
		isHex := len(last) >= 12
		isDigits := len(last) >= 4
		for i := 0; i < len(last); i++ {
			c := last[i]
			if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
				isHex = false
			}
			if c < '0' || c > '9' {
				isDigits = false
			}
		}
		if isHex || isDigits {
			tokens = tokens[:len(tokens)-1]
		}
	}
	joined := strings.Join(tokens, " ")
	hasAlpha := false
	hasUpper := false
	for i := 0; i < len(joined); i++ {
		c := joined[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') {
			hasAlpha = true
		}
		if c >= 'A' && c <= 'Z' {
			hasUpper = true
		}
	}
	if !hasAlpha {
		return ""
	}
	low := strings.ToLower(joined)
	switch low {
	case "listing", "item", "product", "women", "men", "category", "discover":
		return ""
	}
	if !hasUpper {
		joined = wave3ResaleCapitalizeWords(joined)
	}
	return SanitizeSchemaPlainField(joined, 200)
}

func wave3ResaleExtractItemList(ldObjs []map[string]any, baseURL string) ([]map[string]any, [][]string, []string) {
	var recs []map[string]any
	var rows [][]string
	var links []string
	seen := make(map[string]bool)

	pushItem := func(title, price, cur, cond, itemURL string) {
		if title == "" || len(recs) >= wave3ResaleMaxRecords {
			return
		}
		priceCell := "-"
		if price != "" {
			if cur != "" {
				priceCell = price + " " + cur
			} else {
				priceCell = price
			}
		}
		condCell := wave3ResaleFirstNonEmpty(cond, "-")
		rows = append(rows, []string{escapeDeclMarkdownBrackets(title), priceCell, condCell})
		rec := map[string]any{"title": title}
		if price != "" {
			rec["price"] = price
		}
		if cur != "" {
			rec["currency"] = cur
		}
		if cond != "" {
			rec["condition"] = cond
		}
		if itemURL != "" {
			rec["url"] = itemURL
			wave3ResaleAddLink(&links, seen, itemURL, baseURL)
		}
		recs = append(recs, rec)
	}

	for _, obj := range ldObjs {
		if !wave3ResaleHasSchemaType(obj, "ItemList", "SearchResultsPage", "CollectionPage") {
			continue
		}
		var elems []any
		if arr, ok := obj["itemListElement"].([]any); ok {
			elems = arr
		} else if mainEnt := wave3ResaleNestedMap(obj, "mainEntity"); mainEnt != nil {
			if arr, ok := mainEnt["itemListElement"].([]any); ok {
				elems = arr
			}
		}
		for _, rawEl := range elems {
			if len(recs) >= wave3ResaleMaxRecords {
				break
			}
			el, ok := rawEl.(map[string]any)
			if !ok {
				continue
			}
			target := el
			if sub, okSub := el["item"].(map[string]any); okSub && sub != nil {
				target = sub
			}
			itemURL := wave3ResaleFirstNonEmpty(
				SanitizeSchemaHTTPSURL(wave3ResaleStringVal(target["url"]), baseURL),
				SanitizeSchemaHTTPSURL(wave3ResaleStringVal(el["url"]), baseURL),
			)
			title := wave3ResaleFirstNonEmpty(
				wave3ResalePlain(target["name"], 200),
				wave3ResalePlain(el["name"], 200),
				wave3ResalePlain(target["alternateName"], 200),
				wave3ResalePlain(el["alternateName"], 200),
			)
			if title == "" && itemURL != "" {
				title = wave3ResaleTitleFromURLSlug(itemURL)
			}
			var price, cur, cond string
			if offers := wave3ResaleParseOffers(target["offers"], baseURL); len(offers) > 0 {
				price = wave3ResaleFirstNonEmpty(offers[0].Price, offers[0].LowPrice)
				cur = offers[0].Currency
				cond = offers[0].Condition
			}
			pushItem(title, price, cur, cond, itemURL)
		}
	}
	return recs, rows, links
}

// ── #359 Reverb (`reverb_listing_json`, `reverb_search_json`) ────────────────────────────────────

func wave3ResaleFormatReverbListingJSON(obj map[string]any, origURL string) (*DeclarativeFormattedDoc, bool) {
	title := wave3ResalePlain(obj["title"], 240)
	idStr := wave3ResalePlain(obj["id"], 48)
	if title == "" || idStr == "" {
		return nil, false
	}
	makeName := wave3ResalePlain(obj["make"], 120)
	modelName := wave3ResalePlain(obj["model"], 120)
	finish := wave3ResalePlain(obj["finish"], 120)
	year := wave3ResalePlain(obj["year"], 32)
	shopName := wave3ResalePlain(obj["shop_name"], 120)
	if shopName == "" {
		if shop := wave3ResaleNestedMap(obj, "shop"); shop != nil {
			shopName = wave3ResalePlain(shop["name"], 120)
		}
	}
	condition := ""
	if cm := wave3ResaleNestedMap(obj, "condition"); cm != nil {
		condition = wave3ResaleFirstNonEmpty(wave3ResalePlain(cm["display_name"], 80), wave3ResalePlain(cm["name"], 80))
	} else {
		condition = wave3ResalePlain(obj["condition"], 80)
	}
	var priceDisp, priceNum, priceCur string
	if pm := wave3ResaleNestedMap(obj, "price"); pm != nil {
		priceDisp, priceNum, priceCur = wave3ResaleFormatPrice(pm["amount"], wave3ResaleStringVal(pm["currency"]))
	}
	var shipDisp string
	if sm := wave3ResaleNestedMap(obj, "shipping"); sm != nil {
		if rm := wave3ResaleNestedMap(sm, "rate"); rm != nil {
			shipDisp, _, _ = wave3ResaleFormatPrice(rm["amount"], wave3ResaleStringVal(rm["currency"]))
		} else if freeExp, ok := sm["free_expedited_shipping"].(bool); ok && freeExp {
			shipDisp = "Free Expedited Shipping"
		}
	}
	var location string
	if lm := wave3ResaleNestedMap(obj, "location"); lm != nil {
		location = wave3ResalePlain(lm["display_location"], 140)
		if location == "" {
			var parts []string
			for _, k := range []string{"locality", "region", "country_code"} {
				if p := wave3ResalePlain(lm[k], 60); p != "" {
					parts = append(parts, p)
				}
			}
			location = strings.Join(parts, ", ")
		}
	}
	var cats []string
	if catArr, ok := obj["categories"].([]any); ok {
		for _, rc := range catArr {
			if cm, okC := rc.(map[string]any); okC {
				if cn := wave3ResaleFirstNonEmpty(wave3ResalePlain(cm["full_name"], 120), wave3ResalePlain(cm["name"], 80)); cn != "" {
					cats = append(cats, cn)
				}
			}
		}
	}
	inventory := wave3ResalePlain(obj["inventory"], 32)
	stateStr := ""
	if stm := wave3ResaleNestedMap(obj, "state"); stm != nil {
		stateStr = wave3ResaleFirstNonEmpty(wave3ResalePlain(stm["description"], 64), wave3ResalePlain(stm["slug"], 64))
	} else {
		stateStr = wave3ResalePlain(obj["state"], 64)
	}
	upc := wave3ResaleValidGTIN(wave3ResaleStringVal(obj["upc"]))
	desc := wave3ResalePlain(obj["description"], 1800)

	var links []string
	seen := make(map[string]bool)
	var webURL string
	if wm := wave3ResaleNestedMap(obj, "_links", "web"); wm != nil {
		webURL = SanitizeSchemaHTTPSURL(wave3ResaleStringVal(wm["href"]), origURL)
		wave3ResaleAddLink(&links, seen, webURL, origURL)
	}

	var bullets []string
	bullets = append(bullets, "- **Listing ID**: "+idStr)
	if makeName != "" || modelName != "" {
		bullets = append(bullets, "- **Make / Model**: "+strings.TrimSpace(makeName+" "+modelName))
	}
	if finish != "" {
		bullets = append(bullets, "- **Finish**: "+finish)
	}
	if year != "" {
		bullets = append(bullets, "- **Year**: "+year)
	}
	if condition != "" {
		bullets = append(bullets, "- **Condition**: "+condition)
	}
	if priceDisp != "" {
		bullets = append(bullets, "- **Price**: "+priceDisp)
	}
	if shipDisp != "" {
		bullets = append(bullets, "- **Shipping**: "+shipDisp)
	}
	if shopName != "" {
		bullets = append(bullets, "- **Seller / Shop**: "+shopName)
	}
	if location != "" {
		bullets = append(bullets, "- **Location**: "+location)
	}
	if len(cats) > 0 {
		bullets = append(bullets, "- **Categories**: "+strings.Join(cats, " | "))
	}
	if inventory != "" {
		bullets = append(bullets, "- **Inventory**: "+inventory)
	}
	if stateStr != "" {
		bullets = append(bullets, "- **State**: "+stateStr)
	}
	if upc != "" {
		bullets = append(bullets, "- **GTIN / UPC**: "+upc)
	}
	if webURL != "" {
		bullets = append(bullets, "- **Listing URL**: "+webURL)
	}

	blocks := []string{"# " + title, strings.Join(bullets, "\n")}
	if desc != "" {
		blocks = append(blocks, "## Description\n\n"+desc)
	}
	rec := map[string]any{
		"id":    idStr,
		"title": title,
	}
	if makeName != "" {
		rec["make"] = makeName
	}
	if modelName != "" {
		rec["model"] = modelName
	}
	if priceNum != "" {
		rec["price"] = priceNum
	}
	if priceCur != "" {
		rec["currency"] = priceCur
	}
	if condition != "" {
		rec["condition"] = condition
	}
	if upc != "" {
		rec["gtin"] = upc
	}
	if webURL != "" {
		rec["url"] = webURL
	}

	return &DeclarativeFormattedDoc{
		Title:       title,
		Description: sliceRunesMax(desc, 260),
		Author:      shopName,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     []map[string]any{rec},
	}, true
}

func wave3ResaleFormatReverbSearchJSON(obj map[string]any, origURL string) (*DeclarativeFormattedDoc, bool) {
	listings, ok := obj["listings"].([]any)
	if !ok || len(listings) == 0 {
		return nil, false
	}
	var recs []map[string]any
	var rows [][]string
	var links []string
	seen := make(map[string]bool)

	for _, rawItem := range listings {
		if len(recs) >= wave3ResaleMaxRecords {
			break
		}
		it, okIt := rawItem.(map[string]any)
		if !okIt {
			continue
		}
		title := wave3ResalePlain(it["title"], 200)
		idStr := wave3ResalePlain(it["id"], 48)
		if title == "" {
			continue
		}
		cond := ""
		if cm := wave3ResaleNestedMap(it, "condition"); cm != nil {
			cond = wave3ResaleFirstNonEmpty(wave3ResalePlain(cm["display_name"], 64), wave3ResalePlain(cm["name"], 64))
		}
		var priceDisp, priceNum, priceCur string
		if pm := wave3ResaleNestedMap(it, "price"); pm != nil {
			priceDisp, priceNum, priceCur = wave3ResaleFormatPrice(pm["amount"], wave3ResaleStringVal(pm["currency"]))
		}
		shopName := wave3ResalePlain(it["shop_name"], 100)
		stateStr := ""
		if stm := wave3ResaleNestedMap(it, "state"); stm != nil {
			stateStr = wave3ResaleFirstNonEmpty(wave3ResalePlain(stm["description"], 48), wave3ResalePlain(stm["slug"], 48))
		}
		var itemURL string
		if wm := wave3ResaleNestedMap(it, "_links", "web"); wm != nil {
			itemURL = SanitizeSchemaHTTPSURL(wave3ResaleStringVal(wm["href"]), origURL)
			wave3ResaleAddLink(&links, seen, itemURL, origURL)
		}
		rows = append(rows, []string{
			escapeDeclMarkdownBrackets(title),
			wave3ResaleFirstNonEmpty(cond, "-"),
			wave3ResaleFirstNonEmpty(priceDisp, "-"),
			wave3ResaleFirstNonEmpty(shopName, "-"),
			wave3ResaleFirstNonEmpty(stateStr, "-"),
		})
		rec := map[string]any{"title": title}
		if idStr != "" {
			rec["id"] = idStr
		}
		if priceNum != "" {
			rec["price"] = priceNum
		}
		if priceCur != "" {
			rec["currency"] = priceCur
		}
		if cond != "" {
			rec["condition"] = cond
		}
		if shopName != "" {
			rec["shop"] = shopName
		}
		if itemURL != "" {
			rec["url"] = itemURL
		}
		recs = append(recs, rec)
	}
	if len(recs) == 0 {
		return nil, false
	}

	title := "Reverb Listings Search"
	if q := wave3ResalePlain(wave3ResaleNestedMap(obj, "humanized_params")["query"], 100); q != "" {
		title = "Reverb Search: " + q
	}
	var bullets []string
	if totalF, okT := wave3ResaleFloatVal(obj["total"]); okT && totalF >= 0 {
		bullets = append(bullets, fmt.Sprintf("- **Total Matches**: %d", int(totalF)))
	}
	if curP, okCP := wave3ResaleFloatVal(obj["current_page"]); okCP && curP > 0 {
		if totP, okTP := wave3ResaleFloatVal(obj["total_pages"]); okTP && totP > 0 {
			bullets = append(bullets, fmt.Sprintf("- **Page**: %d of %d", int(curP), int(totP)))
		}
	}

	blocks := []string{"# " + title}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	blocks = append(blocks, formatDeclarativeGFMTable([]string{"Listing", "Condition", "Price", "Shop", "State"}, rows))
	doc := &DeclarativeFormattedDoc{
		Title:    title,
		Markdown: strings.Join(blocks, "\n\n"),
		Links:    links,
		Records:  recs,
	}
	if totalF, okT := wave3ResaleFloatVal(obj["total"]); okT && totalF >= 0 {
		doc.Total = wave3ResaleIntPtr(int(totalF))
		if int(totalF) > len(recs) {
			doc.Truncated = wave3ResaleBoolPtr(true)
			doc.Returned = wave3ResaleIntPtr(len(recs))
		}
	}
	return doc, true
}

// ── #360 Pinkbike BuySell (`pinkbike_buysell_html`) ──────────────────────────────────────────────

func wave3ResaleExtractPinkbikeHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	ldObjs := extractJSONLDObjectsDeclHTML(rawHTML, 20)
	prod := wave3ResaleExtractJSONLDProduct(ldObjs)
	hasGridMarker := strings.Contains(rawHTML, "bsitem") || strings.Contains(rawHTML, "buysell-item") || strings.Contains(rawHTML, "data-buysell-id")
	hasDetailMarker := strings.Contains(rawHTML, "buysell-container") || strings.Contains(rawHTML, "buysell-details") || strings.Contains(rawHTML, "buysell-item-details") || strings.Contains(rawHTML, "buysell-price")
	if prod == nil && !hasGridMarker && !hasDetailMarker {
		return nil
	}
	var doc *HTMLDoc
	ensureDoc := func() *HTMLDoc {
		if doc == nil {
			doc = ParseHTMLDoc(rawHTML, wave3ResaleStdHTMLMaxBytes)
		}
		return doc
	}
	title := wave3ResaleExtractTitle(nil, rawHTML)
	if title == "" && (strings.Contains(rawHTML, "<h1") || strings.Contains(rawHTML, "<H1")) {
		title = wave3ResaleExtractTitle(ensureDoc(), rawHTML)
	}

	// Single item listing via Product JSON-LD or Pinkbike DOM
	if prod != nil {
		name := wave3ResaleFirstNonEmpty(wave3ResalePlain(prod["name"], 220), title)
		if name != "" {
			desc := wave3ResaleFirstNonEmpty(wave3ResalePlain(prod["description"], 1600), wave3ResaleExtractMetaDesc(rawHTML))
			offers := wave3ResaleParseOffers(prod["offers"], baseURL)
			var bullets []string
			rec := map[string]any{"title": name}
			if len(offers) > 0 && offers[0].Price != "" {
				disp := offers[0].Price
				if offers[0].Currency != "" {
					disp += " " + offers[0].Currency
					rec["currency"] = offers[0].Currency
				}
				bullets = append(bullets, "- **Price**: "+disp)
				rec["price"] = offers[0].Price
			}
			if len(offers) > 0 && offers[0].Condition != "" {
				bullets = append(bullets, "- **Condition**: "+offers[0].Condition)
				rec["condition"] = offers[0].Condition
			}
			if len(offers) > 0 && offers[0].Seller != "" {
				bullets = append(bullets, "- **Seller**: "+offers[0].Seller)
			}
			if strings.Contains(rawHTML, "<dl") || strings.Contains(rawHTML, "<DL") {
				if d := ensureDoc(); d != nil {
					dlMap := d.DLMap("dl")
					for _, k := range []string{"frame size", "wheel size", "location", "condition", "category"} {
						if v := SanitizeSchemaPlainField(dlMap[k], 120); v != "" {
							bullets = append(bullets, fmt.Sprintf("- **%s**: %s", wave3ResaleCapitalizeWords(k), v))
						}
					}
				}
			}
			blocks := []string{"# " + name}
			if len(bullets) > 0 {
				blocks = append(blocks, strings.Join(bullets, "\n"))
			}
			if desc != "" {
				blocks = append(blocks, "## Description\n\n"+desc)
			}
			return &DeclarativePostFetchResult{
				ExtractorID: extractorID,
				Title:       name,
				Description: sliceRunesMax(desc, 260),
				Markdown:    strings.Join(blocks, "\n\n"),
				Records:     []map[string]any{rec},
			}
		}
	}

	if hasGridMarker {
		d := ensureDoc()
		if d == nil {
			return nil
		}
		// Category / search listing grid (.bsitem)
		items := d.Select(".bsitem, .buysell-item, [data-buysell-id]", wave3ResaleMaxRecords)
		if len(items) > 0 {
			var rows [][]string
			var recs []map[string]any
			var links []string
			seen := make(map[string]bool)
			for _, it := range items {
				itTitle := SanitizeSchemaPlainField(wave3ResaleCleanText(it.Text("a.bsitem-title, .bsitem-title, h2, h3, a")), 180)
				if itTitle == "" {
					continue
				}
				itPrice := SanitizeSchemaPlainField(wave3ResaleCleanText(it.Text(".bsitem-price, .price")), 64)
				itLoc := SanitizeSchemaPlainField(wave3ResaleCleanText(it.Text(".bsitem-location, .location")), 100)
				href := SanitizeSchemaHTTPSURL(it.AttrOf("a", "href"), baseURL)
				rows = append(rows, []string{
					escapeDeclMarkdownBrackets(itTitle),
					wave3ResaleFirstNonEmpty(itPrice, "-"),
					wave3ResaleFirstNonEmpty(itLoc, "-"),
				})
				rec := map[string]any{"title": itTitle}
				if itPrice != "" {
					rec["price"] = itPrice
				}
				if itLoc != "" {
					rec["location"] = itLoc
				}
				if href != "" {
					rec["url"] = href
					wave3ResaleAddLink(&links, seen, href, baseURL)
				}
				recs = append(recs, rec)
			}
			if len(recs) > 0 {
				if title == "" {
					title = "Pinkbike BuySell Listings"
				}
				md := "# " + title + "\n\n" + formatDeclarativeGFMTable([]string{"Listing", "Price", "Location"}, rows)
				return &DeclarativePostFetchResult{
					ExtractorID: extractorID,
					Title:       title,
					Markdown:    md,
					Links:       links,
					Records:     recs,
				}
			}
		}
	}

	// Single detail DOM fallback (#buysell-container / .buysell-details)
	if hasDetailMarker && title != "" {
		if d := ensureDoc(); d != nil && d.First("#buysell-container, .buysell-details, .buysell-item-details, .buysell-price") != nil {
			price := SanitizeSchemaPlainField(wave3ResaleCleanText(d.Text(".buysell-price, .price")), 64)
			desc := SanitizeSchemaPlainField(wave3ResaleCleanText(d.Text(".buysell-description, #buysell-description, .description")), 1600)
			dlMap := d.DLMap("dl")
			var bullets []string
			if price != "" {
				bullets = append(bullets, "- **Price**: "+price)
			}
			for k, v := range dlMap {
				if cv := SanitizeSchemaPlainField(v, 120); cv != "" {
					bullets = append(bullets, fmt.Sprintf("- **%s**: %s", SanitizeSchemaPlainField(k, 48), cv))
				}
			}
			if len(bullets) > 0 || desc != "" {
				blocks := []string{"# " + title}
				if len(bullets) > 0 {
					blocks = append(blocks, strings.Join(bullets, "\n"))
				}
				if desc != "" {
					blocks = append(blocks, "## Description\n\n"+desc)
				}
				rec := map[string]any{"title": title}
				if price != "" {
					rec["price"] = price
				}
				return &DeclarativePostFetchResult{
					ExtractorID: extractorID,
					Title:       title,
					Description: sliceRunesMax(desc, 260),
					Markdown:    strings.Join(blocks, "\n\n"),
					Records:     []map[string]any{rec},
				}
			}
		}
	}
	return nil
}

// ── #361 Used Bikes Shopify + Upway Hydrogen (`used_bikes_shopify_html`) ───────────────────────

func wave3ResaleExtractUsedBikesHTML(rawHTML, baseURL, urlLower, extractorID string) *DeclarativePostFetchResult {
	// Reject .js / .json paths that fall through to an HTML homepage/404 shell.
	if strings.HasSuffix(urlLower, ".js") || strings.HasSuffix(urlLower, ".json") ||
		strings.Contains(urlLower, ".js?") || strings.Contains(urlLower, ".json?") {
		return nil
	}
	ldObjs := extractJSONLDObjectsDeclHTML(rawHTML, 24)
	prod := wave3ResaleExtractJSONLDProduct(ldObjs)
	recsList, listRows, listLinks := wave3ResaleExtractItemList(ldObjs, baseURL)
	if prod == nil && len(recsList) == 0 {
		return nil
	}

	var doc *HTMLDoc
	ensureDoc := func() *HTMLDoc {
		if doc == nil {
			slim := wave3ResaleSlimHTMLForDOM(rawHTML, 512*1024)
			doc = ParseHTMLDoc(slim, 512*1024)
		}
		return doc
	}
	title := wave3ResaleExtractTitle(nil, rawHTML)
	if title == "" && (strings.Contains(rawHTML, "<h1") || strings.Contains(rawHTML, "<H1")) {
		title = wave3ResaleExtractTitle(ensureDoc(), rawHTML)
	}

	if prod != nil {
		name := wave3ResaleFirstNonEmpty(wave3ResalePlain(prod["name"], 240), title)
		if name == "" {
			return nil
		}
		brand := wave3ResaleExtractBrandName(prod["brand"])
		sku := wave3ResalePlain(prod["sku"], 80)
		gtin := wave3ResaleValidGTIN(wave3ResaleFirstNonEmpty(
			wave3ResaleStringVal(prod["gtin13"]),
			wave3ResaleStringVal(prod["gtin12"]),
			wave3ResaleStringVal(prod["gtin"]),
		))
		desc := wave3ResaleFirstNonEmpty(wave3ResalePlain(prod["description"], 1800), wave3ResaleExtractMetaDesc(rawHTML))
		offers := wave3ResaleParseOffers(prod["offers"], baseURL)

		var bullets []string
		rec := map[string]any{"title": name}
		if brand != "" {
			bullets = append(bullets, "- **Brand**: "+brand)
			rec["brand"] = brand
		}
		if len(offers) > 0 {
			o := offers[0]
			if o.Price != "" {
				disp := o.Price
				if o.Currency != "" {
					disp += " " + o.Currency
					rec["currency"] = o.Currency
				}
				bullets = append(bullets, "- **Price**: "+disp)
				rec["price"] = o.Price
			}
			if o.Condition != "" {
				bullets = append(bullets, "- **Condition**: "+o.Condition)
				rec["condition"] = o.Condition
			}
			if o.Availability != "" {
				bullets = append(bullets, "- **Availability**: "+o.Availability)
			}
		}
		if sku != "" {
			bullets = append(bullets, "- **SKU**: "+sku)
			rec["sku"] = sku
		}
		if gtin != "" {
			bullets = append(bullets, "- **GTIN**: "+gtin)
			rec["gtin"] = gtin
		}

		// Collect bike/e-bike spec pairs from DOM (<dl> or <table>)
		var specRows [][]string
		if strings.Contains(rawHTML, "<dl") || strings.Contains(rawHTML, "<DL") || strings.Contains(rawHTML, "<table") || strings.Contains(rawHTML, "<TABLE") {
			if d := ensureDoc(); d != nil {
				dlMap := d.DLMap("dl")
				for _, k := range []string{"frame material", "frame size", "drivetrain", "motor", "battery", "mileage", "year", "wheel size", "weight", "condition"} {
					if v := SanitizeSchemaPlainField(dlMap[k], 120); v != "" {
						specRows = append(specRows, []string{wave3ResaleCapitalizeWords(k), v})
					}
				}
				if len(specRows) == 0 {
					for _, r := range d.TableRows("table") {
						if len(r) == 2 {
							k := SanitizeSchemaPlainField(r[0], 64)
							v := SanitizeSchemaPlainField(r[1], 140)
							if k != "" && v != "" {
								specRows = append(specRows, []string{k, v})
							}
						}
						if len(specRows) >= 20 {
							break
						}
					}
				}
			}
		}

		blocks := []string{"# " + name}
		if len(bullets) > 0 {
			blocks = append(blocks, strings.Join(bullets, "\n"))
		}
		if len(specRows) > 0 {
			blocks = append(blocks, "## Specifications\n\n"+formatDeclarativeGFMTable([]string{"Spec", "Value"}, specRows))
		}
		if desc != "" {
			blocks = append(blocks, "## Description\n\n"+desc)
		}
		return &DeclarativePostFetchResult{
			ExtractorID: extractorID,
			Title:       name,
			Description: sliceRunesMax(desc, 260),
			Author:      brand,
			Markdown:    strings.Join(blocks, "\n\n"),
			Records:     []map[string]any{rec},
		}
	}

	if len(recsList) > 0 {
		if title == "" {
			title = "Certified Pre-Owned Bikes"
		}
		md := "# " + title + "\n\n" + formatDeclarativeGFMTable([]string{"Bike", "Price", "Condition"}, listRows)
		return &DeclarativePostFetchResult{
			ExtractorID: extractorID,
			Title:       title,
			Markdown:    md,
			Links:       listLinks,
			Records:     recsList,
		}
	}
	return nil
}

// ── #362 Bicycle Blue Book (`bicycle_blue_book_html`) ────────────────────────────────────────────

func wave3ResaleExtractBicycleBlueBookHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	ldObjs := extractJSONLDObjectsDeclHTML(rawHTML, 24)
	doc := ParseHTMLDoc(rawHTML, wave3ResaleStdHTMLMaxBytes)
	title := wave3ResaleExtractTitle(doc, rawHTML)
	if title == "" {
		return nil
	}
	desc := wave3ResaleExtractMetaDesc(rawHTML)

	plainBody := ""
	if doc != nil {
		plainBody = wave3ResaleCleanText(doc.Text("main, body"))
	}
	msrp := ""
	if m := wave3ResaleRxBBBMSRP.FindStringSubmatch(plainBody); len(m) >= 2 {
		msrp = "$" + strings.ReplaceAll(m[1], ",", "")
	}
	usedRange := ""
	if m := wave3ResaleRxBBBPriceRange.FindStringSubmatch(plainBody); len(m) >= 3 {
		usedRange = "$" + strings.ReplaceAll(m[1], ",", "") + " - $" + strings.ReplaceAll(m[2], ",", "")
	}
	tradeIn := ""
	if m := wave3ResaleRxBBBTradeIn.FindStringSubmatch(plainBody); len(m) >= 2 {
		tradeIn = "$" + strings.ReplaceAll(m[1], ",", "")
	}
	trendPct := ""
	if m := wave3ResaleRxBBBTrend.FindStringSubmatch(plainBody); len(m) >= 2 {
		trendPct = strings.ReplaceAll(strings.TrimSpace(m[1]), " ", "") + "%"
	}

	recsList, listRows, listLinks := wave3ResaleExtractItemList(ldObjs, baseURL)

	// Extract DOM model links if ItemList JSON-LD was absent
	if len(recsList) == 0 && doc != nil {
		seen := make(map[string]bool)
		for _, a := range doc.Select("a[href*='/value-guide/']", wave3ResaleMaxRecords) {
			href := SanitizeSchemaHTTPSURL(a.AttrOrEmpty("href"), baseURL)
			txt := SanitizeSchemaPlainField(wave3ResaleCleanText(a.Text()), 140)
			if href == "" || txt == "" || len(txt) < 3 {
				continue
			}
			if seen[href] {
				continue
			}
			seen[href] = true
			listLinks = append(listLinks, href)
			listRows = append(listRows, []string{escapeDeclMarkdownBrackets(txt), "-", "-"})
			recsList = append(recsList, map[string]any{"title": txt, "url": href})
		}
	}

	if msrp == "" && usedRange == "" && tradeIn == "" && trendPct == "" && len(recsList) == 0 {
		return nil
	}

	var bullets []string
	rec := map[string]any{"title": title}
	if msrp != "" {
		bullets = append(bullets, "- **Original MSRP**: "+msrp)
		rec["msrp"] = msrp
	}
	if usedRange != "" {
		bullets = append(bullets, "- **Used Estimate Range**: "+usedRange)
		rec["usedEstimateRange"] = usedRange
	}
	if tradeIn != "" {
		bullets = append(bullets, "- **Trade-In Value**: "+tradeIn)
		rec["tradeInValue"] = tradeIn
	}
	if trendPct != "" {
		bullets = append(bullets, "- **12-Month Projected Trend**: "+trendPct)
		rec["projectedTrend12Mo"] = trendPct
	}

	blocks := []string{"# " + title}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	var outRecs []map[string]any
	if len(recsList) > 0 {
		blocks = append(blocks, "## Models\n\n"+formatDeclarativeGFMTable([]string{"Model", "Price", "Condition"}, listRows))
		outRecs = recsList
	} else {
		outRecs = []map[string]any{rec}
	}
	if desc != "" {
		blocks = append(blocks, "## Overview\n\n"+desc)
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: sliceRunesMax(desc, 260),
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       listLinks,
		Records:     outRecs,
	}
}

// ── #363 Back Market & Swappa (`back_market_swappa_html`) ────────────────────────────────────────

func wave3ResaleExtractBackMarketSwappaHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	ldObjs := extractJSONLDObjectsDeclHTML(rawHTML, 24)
	prod := wave3ResaleExtractJSONLDProduct(ldObjs)
	recsList, listRows, listLinks := wave3ResaleExtractItemList(ldObjs, baseURL)
	if prod == nil && len(recsList) == 0 {
		return nil
	}
	doc := ParseHTMLDoc(rawHTML, wave3ResaleStdHTMLMaxBytes)
	title := wave3ResaleExtractTitle(doc, rawHTML)

	if prod != nil {
		name := wave3ResaleFirstNonEmpty(wave3ResalePlain(prod["name"], 240), title)
		if name == "" {
			return nil
		}
		brand := wave3ResaleExtractBrandName(prod["brand"])
		sku := wave3ResalePlain(prod["sku"], 80)
		gtin := wave3ResaleValidGTIN(wave3ResaleFirstNonEmpty(
			wave3ResaleStringVal(prod["gtin13"]),
			wave3ResaleStringVal(prod["gtin12"]),
			wave3ResaleStringVal(prod["gtin"]),
		))
		desc := wave3ResaleFirstNonEmpty(wave3ResalePlain(prod["description"], 1600), wave3ResaleExtractMetaDesc(rawHTML))
		offers := wave3ResaleParseOffers(prod["offers"], baseURL)

		var bullets []string
		rec := map[string]any{"title": name}
		if brand != "" {
			bullets = append(bullets, "- **Brand**: "+brand)
			rec["brand"] = brand
		}
		if len(offers) > 0 {
			o := offers[0]
			if o.LowPrice != "" && o.HighPrice != "" {
				disp := o.LowPrice + " - " + o.HighPrice
				if o.Currency != "" {
					disp += " " + o.Currency
					rec["currency"] = o.Currency
				}
				bullets = append(bullets, "- **Price Range**: "+disp)
				rec["lowPrice"] = o.LowPrice
				rec["highPrice"] = o.HighPrice
			} else if o.Price != "" {
				disp := o.Price
				if o.Currency != "" {
					disp += " " + o.Currency
					rec["currency"] = o.Currency
				}
				bullets = append(bullets, "- **Price**: "+disp)
				rec["price"] = o.Price
			}
			if o.OfferCount != "" {
				bullets = append(bullets, "- **Offer Count**: "+o.OfferCount)
				rec["offerCount"] = o.OfferCount
			}
			if o.Condition != "" {
				bullets = append(bullets, "- **Condition**: "+o.Condition)
				rec["condition"] = o.Condition
			}
			if o.Availability != "" {
				bullets = append(bullets, "- **Availability**: "+o.Availability)
			}
		}
		if ar := wave3ResaleNestedMap(prod, "aggregateRating"); ar != nil {
			rv := wave3ResalePlain(ar["ratingValue"], 16)
			rc := wave3ResaleFirstNonEmpty(wave3ResalePlain(ar["reviewCount"], 16), wave3ResalePlain(ar["ratingCount"], 16))
			if rv != "" {
				if rc != "" {
					bullets = append(bullets, fmt.Sprintf("- **Rating**: %s (%s reviews)", rv, rc))
				} else {
					bullets = append(bullets, "- **Rating**: "+rv)
				}
			}
		}
		if sku != "" {
			bullets = append(bullets, "- **SKU**: "+sku)
		}
		if gtin != "" {
			bullets = append(bullets, "- **GTIN**: "+gtin)
			rec["gtin"] = gtin
		}

		var specRows [][]string
		if doc != nil {
			for _, r := range doc.TableRows("table") {
				if len(r) == 2 {
					k := SanitizeSchemaPlainField(r[0], 64)
					v := SanitizeSchemaPlainField(r[1], 140)
					if k != "" && v != "" {
						specRows = append(specRows, []string{k, v})
					}
				}
				if len(specRows) >= 16 {
					break
				}
			}
			if len(specRows) == 0 {
				for k, v := range doc.DLMap("dl") {
					if cv := SanitizeSchemaPlainField(v, 140); cv != "" {
						specRows = append(specRows, []string{SanitizeSchemaPlainField(k, 64), cv})
					}
					if len(specRows) >= 16 {
						break
					}
				}
			}
		}

		blocks := []string{"# " + name}
		if len(bullets) > 0 {
			blocks = append(blocks, strings.Join(bullets, "\n"))
		}
		if len(specRows) > 0 {
			blocks = append(blocks, "## Specifications\n\n"+formatDeclarativeGFMTable([]string{"Spec", "Value"}, specRows))
		}
		if desc != "" {
			blocks = append(blocks, "## Description\n\n"+desc)
		}
		return &DeclarativePostFetchResult{
			ExtractorID: extractorID,
			Title:       name,
			Description: sliceRunesMax(desc, 260),
			Author:      brand,
			Markdown:    strings.Join(blocks, "\n\n"),
			Records:     []map[string]any{rec},
		}
	}

	if title == "" {
		title = "Refurbished Electronics Listings"
	}
	md := "# " + title + "\n\n" + formatDeclarativeGFMTable([]string{"Product", "Price", "Condition"}, listRows)
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    md,
		Links:       listLinks,
		Records:     recsList,
	}
}

// ── #364 Peer Resale Fashion (`peer_resale_fashion_html`) ─────────────────────────────────────────

func wave3ResaleExtractPeerResaleHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	ldObjs := extractJSONLDObjectsDeclHTML(rawHTML, 24)
	prod := wave3ResaleExtractJSONLDProduct(ldObjs)
	recsList, listRows, listLinks := wave3ResaleExtractItemList(ldObjs, baseURL)

	// Extract hydration state (Poshmark __INITIAL_STATE__ or Next.js __NEXT_DATA__)
	var hydTitle, hydBrand, hydSize, hydPrice, hydCur, hydCond, hydSeller, hydDesc string
	if initState := wave3ResaleExtractInitStateObj(rawHTML); initState != nil {
		// Poshmark listing structure: $_listing.listing or listing
		var lst map[string]any
		if dl := wave3ResaleNestedMap(initState, "$_listing", "listing"); dl != nil {
			lst = dl
		} else if dl2 := wave3ResaleNestedMap(initState, "listing"); dl2 != nil {
			lst = dl2
		}
		if lst != nil {
			hydTitle = wave3ResalePlain(lst["title"], 220)
			hydBrand = wave3ResalePlain(lst["brand"], 100)
			hydSize = wave3ResalePlain(lst["size"], 64)
			hydCond = wave3ResalePlain(lst["condition"], 64)
			hydDesc = wave3ResalePlain(lst["description"], 1600)
			hydSeller = wave3ResalePlain(lst["creator_username"], 80)
			if pm := wave3ResaleNestedMap(lst, "price_amount"); pm != nil {
				_, hydPrice, hydCur = wave3ResaleFormatPrice(pm["val"], wave3ResaleStringVal(pm["currency_code"]))
			}
		}
	}
	if hydTitle == "" {
		if nd := wave3ResaleExtractNextDataObj(rawHTML); nd != nil {
			if pp := wave3ResaleNestedMap(nd, "props", "pageProps"); pp != nil {
				for _, k := range []string{"listing", "product", "item"} {
					if m := wave3ResaleNestedMap(pp, k); m != nil {
						hydTitle = wave3ResaleFirstNonEmpty(wave3ResalePlain(m["title"], 220), wave3ResalePlain(m["name"], 220))
						hydBrand = wave3ResaleExtractBrandName(m["brand"])
						hydSize = wave3ResalePlain(m["size"], 64)
						hydCond = wave3ResalePlain(m["condition"], 64)
						hydDesc = wave3ResalePlain(m["description"], 1600)
						_, hydPrice, hydCur = wave3ResaleFormatPrice(m["price"], wave3ResaleFirstNonEmpty(wave3ResaleStringVal(m["currency"]), "USD"))
						if hydTitle != "" {
							break
						}
					}
				}
			}
		}
	}

	var doc *HTMLDoc
	ensureDoc := func() *HTMLDoc {
		if doc == nil {
			slim := wave3ResaleSlimHTMLForDOM(rawHTML, 512*1024)
			doc = ParseHTMLDoc(slim, 512*1024)
		}
		return doc
	}
	title := wave3ResaleExtractTitle(nil, rawHTML)
	if title == "" && (strings.Contains(rawHTML, "<h1") || strings.Contains(rawHTML, "<H1")) {
		title = wave3ResaleExtractTitle(ensureDoc(), rawHTML)
	}

	if prod != nil || hydTitle != "" {
		var name, brand, desc, price, cur, cond, seller, sku string
		if prod != nil {
			name = wave3ResalePlain(prod["name"], 240)
			brand = wave3ResaleExtractBrandName(prod["brand"])
			sku = wave3ResalePlain(prod["sku"], 80)
			desc = wave3ResalePlain(prod["description"], 1600)
			if offers := wave3ResaleParseOffers(prod["offers"], baseURL); len(offers) > 0 {
				price = wave3ResaleFirstNonEmpty(offers[0].Price, offers[0].LowPrice)
				cur = offers[0].Currency
				cond = offers[0].Condition
				seller = offers[0].Seller
			}
		}
		name = wave3ResaleFirstNonEmpty(name, hydTitle, title)
		if name == "" {
			return nil
		}
		brand = wave3ResaleFirstNonEmpty(brand, hydBrand)
		price = wave3ResaleFirstNonEmpty(price, hydPrice)
		cur = wave3ResaleFirstNonEmpty(cur, hydCur)
		cond = wave3ResaleFirstNonEmpty(cond, hydCond)
		seller = wave3ResaleFirstNonEmpty(seller, hydSeller)
		desc = wave3ResaleFirstNonEmpty(desc, hydDesc, wave3ResaleExtractMetaDesc(rawHTML))

		var bullets []string
		rec := map[string]any{"title": name}
		if brand != "" {
			bullets = append(bullets, "- **Brand**: "+brand)
			rec["brand"] = brand
		}
		if hydSize != "" {
			bullets = append(bullets, "- **Size**: "+hydSize)
			rec["size"] = hydSize
		}
		if price != "" {
			disp := price
			if cur != "" {
				disp += " " + cur
				rec["currency"] = cur
			}
			bullets = append(bullets, "- **Price**: "+disp)
			rec["price"] = price
		}
		if cond != "" {
			bullets = append(bullets, "- **Condition**: "+cond)
			rec["condition"] = cond
		}
		if seller != "" {
			bullets = append(bullets, "- **Seller**: "+seller)
		}
		if sku != "" {
			bullets = append(bullets, "- **SKU**: "+sku)
		}
		blocks := []string{"# " + name}
		if len(bullets) > 0 {
			blocks = append(blocks, strings.Join(bullets, "\n"))
		}
		if desc != "" {
			blocks = append(blocks, "## Description\n\n"+desc)
		}
		return &DeclarativePostFetchResult{
			ExtractorID: extractorID,
			Title:       name,
			Description: sliceRunesMax(desc, 260),
			Author:      seller,
			Markdown:    strings.Join(blocks, "\n\n"),
			Records:     []map[string]any{rec},
		}
	}

	if len(recsList) == 0 && strings.Contains(strings.ToLower(baseURL), "poshmark.com") {
		if d := ensureDoc(); d != nil {
			var rows [][]string
			var recs []map[string]any
			var links []string
			seen := make(map[string]bool)
			for _, card := range d.Select(".tile, [data-et-name='listing'], .card--small", wave3ResaleMaxRecords) {
				href := SanitizeSchemaHTTPSURL(card.AttrOf("a[href*='/listing/'], a[href]", "href"), baseURL)
				ct := SanitizeSchemaPlainField(wave3ResaleCleanText(card.Text(".tile__title, .title__condition__container a, a[href*='/listing/']")), 200)
				if ct == "" && href != "" {
					ct = wave3ResaleTitleFromURLSlug(href)
				}
				if ct == "" {
					continue
				}
				cp := SanitizeSchemaPlainField(wave3ResaleCleanText(card.Text(".p--t--1, .fw--bold, .price")), 48)
				rows = append(rows, []string{escapeDeclMarkdownBrackets(ct), wave3ResaleFirstNonEmpty(cp, "-"), "-"})
				rec := map[string]any{"title": ct}
				if cp != "" {
					rec["price"] = cp
				}
				if href != "" {
					rec["url"] = href
					wave3ResaleAddLink(&links, seen, href, baseURL)
				}
				recs = append(recs, rec)
			}
			if len(recs) > 0 {
				recsList, listRows, listLinks = recs, rows, links
			}
		}
	}

	if len(recsList) > 0 {
		if title == "" {
			title = "Peer Resale Fashion Listings"
		}
		md := "# " + title + "\n\n" + formatDeclarativeGFMTable([]string{"Item", "Price", "Condition"}, listRows)
		return &DeclarativePostFetchResult{
			ExtractorID: extractorID,
			Title:       title,
			Markdown:    md,
			Links:       listLinks,
			Records:     recsList,
		}
	}

	// DOM fallback for listing detail when neither JSON-LD nor hydration was embedded
	if title != "" && (strings.Contains(rawHTML, "listing-price") || strings.Contains(rawHTML, "listing__price") || strings.Contains(rawHTML, "itemprop") || strings.Contains(rawHTML, "price")) {
		d := ensureDoc()
		if d != nil {
			domPrice := SanitizeSchemaPlainField(wave3ResaleCleanText(d.Text("[data-testid='listing-price'], .listing__price, [itemprop='price'], .price")), 64)
			domDesc := SanitizeSchemaPlainField(wave3ResaleCleanText(d.Text("[data-testid='listing-description'], .listing__description, [itemprop='description']")), 1600)
			if domPrice != "" && domDesc != "" {
				md := fmt.Sprintf("# %s\n\n- **Price**: %s\n\n## Description\n\n%s", title, domPrice, domDesc)
				return &DeclarativePostFetchResult{
					ExtractorID: extractorID,
					Title:       title,
					Description: sliceRunesMax(domDesc, 260),
					Markdown:    md,
					Records:     []map[string]any{{"title": title, "price": domPrice}},
				}
			}
		}
	}
	return nil
}

// ── #365 Local Classifieds Marketplaces (`local_classifieds_html`) ───────────────────────────────

func wave3ResaleExtractLocalClassifiedsHTML(rawHTML, baseURL, urlLower, extractorID string) *DeclarativePostFetchResult {
	ldObjs := extractJSONLDObjectsDeclHTML(rawHTML, 30)
	prod := wave3ResaleExtractJSONLDProduct(ldObjs)
	recsList, listRows, listLinks := wave3ResaleExtractItemList(ldObjs, baseURL)

	var doc *HTMLDoc
	ensureDoc := func() *HTMLDoc {
		if doc == nil {
			slim := wave3ResaleSlimHTMLForDOM(rawHTML, 512*1024)
			doc = ParseHTMLDoc(slim, 512*1024)
		}
		return doc
	}
	title := wave3ResaleExtractTitle(nil, rawHTML)
	if title == "" && (strings.Contains(rawHTML, "<h1") || strings.Contains(rawHTML, "<H1")) {
		title = wave3ResaleExtractTitle(ensureDoc(), rawHTML)
	}

	// Guard against Facebook CSR shell with only WebSite/DataFeed JSON-LD and no Product/ItemList
	if strings.Contains(urlLower, "facebook.com") && prod == nil && len(recsList) == 0 {
		hasListingCard := (strings.Contains(rawHTML, "marketplace_listing") || strings.Contains(rawHTML, "marketplace_pdp")) &&
			ensureDoc() != nil && ensureDoc().First("[data-testid='marketplace_listing'], [data-testid='marketplace_pdp']") != nil
		if !hasListingCard {
			return nil
		}
	}

	// OfferUp Next.js __NEXT_DATA__ fallback when JSON-LD is sparse
	if prod == nil && len(recsList) == 0 && strings.Contains(urlLower, "offerup.com") {
		if nd := wave3ResaleExtractNextDataObj(rawHTML); nd != nil {
			if pp := wave3ResaleNestedMap(nd, "props", "pageProps"); pp != nil {
				if lst := wave3ResaleNestedMap(pp, "listing"); lst != nil {
					lTitle := wave3ResalePlain(lst["title"], 220)
					_, lPrice, lCur := wave3ResaleFormatPrice(lst["price"], "USD")
					lDesc := wave3ResalePlain(lst["description"], 1600)
					lLoc := wave3ResalePlain(lst["locationName"], 120)
					if lTitle != "" {
						var bullets []string
						rec := map[string]any{"title": lTitle}
						if lPrice != "" {
							bullets = append(bullets, "- **Price**: "+lPrice+" "+lCur)
							rec["price"] = lPrice
							rec["currency"] = lCur
						}
						if lLoc != "" {
							bullets = append(bullets, "- **Location**: "+lLoc)
							rec["location"] = lLoc
						}
						blocks := []string{"# " + lTitle}
						if len(bullets) > 0 {
							blocks = append(blocks, strings.Join(bullets, "\n"))
						}
						if lDesc != "" {
							blocks = append(blocks, "## Description\n\n"+lDesc)
						}
						return &DeclarativePostFetchResult{
							ExtractorID: extractorID,
							Title:       lTitle,
							Description: sliceRunesMax(lDesc, 260),
							Markdown:    strings.Join(blocks, "\n\n"),
							Records:     []map[string]any{rec},
						}
					}
				}
			}
		}
	}

	hasCLDetail := strings.Contains(rawHTML, "postingbody") || strings.Contains(rawHTML, "titletextonly")
	hasCLGrid := strings.Contains(rawHTML, "cl-search-result") || strings.Contains(rawHTML, "result-row")
	if prod == nil && len(recsList) == 0 && !hasCLDetail && !hasCLGrid {
		return nil
	}

	// Craigslist single posting DOM + JSON-LD (#titletextonly, .price, #postingbody, .attrgroup)
	var clTitle, clPrice, clBody, clLoc string
	var clAttrs []string
	if hasCLDetail {
		if d := ensureDoc(); d != nil {
			clTitle = SanitizeSchemaPlainField(wave3ResaleCleanText(d.Text("#titletextonly")), 220)
			clPrice = SanitizeSchemaPlainField(wave3ResaleCleanText(d.Text(".price")), 64)
			clBody = SanitizeSchemaPlainField(wave3ResaleCleanText(d.Text("#postingbody")), 1800)
			clBody = strings.TrimSpace(strings.TrimPrefix(clBody, "QR Code Link to This Post"))
			for _, ag := range d.Select(".attrgroup span", 24) {
				if txt := SanitizeSchemaPlainField(wave3ResaleCleanText(ag.Text()), 120); txt != "" {
					clAttrs = append(clAttrs, txt)
				}
			}
		}
	}

	// Extract location from Place / PostalAddress JSON-LD
	for _, obj := range ldObjs {
		if wave3ResaleHasSchemaType(obj, "Place", "PostalAddress") {
			clLoc = wave3ResaleFirstNonEmpty(
				wave3ResalePlain(obj["name"], 120),
				wave3ResalePlain(obj["addressLocality"], 80),
			)
			if clLoc != "" {
				break
			}
		}
		if place := wave3ResaleNestedMap(obj, "availableAtOrFrom"); place != nil && clLoc == "" {
			clLoc = wave3ResalePlain(place["name"], 120)
			if clLoc == "" {
				if addr := wave3ResaleNestedMap(place, "address"); addr != nil {
					clLoc = wave3ResaleFirstNonEmpty(wave3ResalePlain(addr["addressLocality"], 80), wave3ResalePlain(addr["addressRegion"], 40))
				}
			}
		}
	}

	if prod != nil || clBody != "" {
		var name, desc, price, cur, cond string
		if prod != nil {
			name = wave3ResalePlain(prod["name"], 240)
			desc = wave3ResalePlain(prod["description"], 1800)
			if offers := wave3ResaleParseOffers(prod["offers"], baseURL); len(offers) > 0 {
				price = wave3ResaleFirstNonEmpty(offers[0].Price, offers[0].LowPrice)
				cur = offers[0].Currency
				cond = offers[0].Condition
				if clLoc == "" {
					if place := wave3ResaleNestedMap(prod, "offers", "availableAtOrFrom"); place != nil {
						clLoc = wave3ResalePlain(place["name"], 120)
					}
				}
			}
		}
		name = wave3ResaleFirstNonEmpty(clTitle, name, title)
		if name == "" {
			return nil
		}
		desc = wave3ResaleFirstNonEmpty(clBody, desc, wave3ResaleExtractMetaDesc(rawHTML))
		if price == "" && clPrice != "" {
			_, pNum, pCur := wave3ResaleFormatPrice(clPrice, "USD")
			if pNum != "" {
				price = pNum
				cur = pCur
			}
		}
		var bullets []string
		rec := map[string]any{"title": name}
		if price != "" {
			disp := price
			if cur != "" {
				disp += " " + cur
				rec["currency"] = cur
			}
			bullets = append(bullets, "- **Price**: "+disp)
			rec["price"] = price
		} else if clPrice != "" {
			bullets = append(bullets, "- **Price**: "+clPrice)
			rec["price"] = clPrice
		}
		if cond != "" {
			bullets = append(bullets, "- **Condition**: "+cond)
			rec["condition"] = cond
		}
		if clLoc != "" {
			bullets = append(bullets, "- **Location**: "+clLoc)
			rec["location"] = clLoc
		}
		if len(clAttrs) > 0 {
			bullets = append(bullets, "- **Attributes**: "+strings.Join(clAttrs, "; "))
		}
		blocks := []string{"# " + name}
		if len(bullets) > 0 {
			blocks = append(blocks, strings.Join(bullets, "\n"))
		}
		if desc != "" {
			blocks = append(blocks, "## Description\n\n"+desc)
		}
		return &DeclarativePostFetchResult{
			ExtractorID: extractorID,
			Title:       name,
			Description: sliceRunesMax(desc, 260),
			Markdown:    strings.Join(blocks, "\n\n"),
			Records:     []map[string]any{rec},
		}
	}

	if len(recsList) > 0 {
		if title == "" {
			title = "Local Classifieds Listings"
		}
		md := "# " + title + "\n\n" + formatDeclarativeGFMTable([]string{"Listing", "Price", "Condition"}, listRows)
		return &DeclarativePostFetchResult{
			ExtractorID: extractorID,
			Title:       title,
			Markdown:    md,
			Links:       listLinks,
			Records:     recsList,
		}
	}

	// Craigslist DOM search results fallback
	if hasCLGrid {
		if d := ensureDoc(); d != nil {
			clCards := d.Select(".cl-search-result, .result-row", wave3ResaleMaxRecords)
			if len(clCards) > 0 {
				var rows [][]string
				var recs []map[string]any
				var links []string
				seen := make(map[string]bool)
				for _, card := range clCards {
					ct := SanitizeSchemaPlainField(wave3ResaleCleanText(card.Text(".titlestring, .result-title, a.posting-title, a")), 180)
					if ct == "" {
						continue
					}
					cp := SanitizeSchemaPlainField(wave3ResaleCleanText(card.Text(".priceinfo, .result-price")), 48)
					cl := SanitizeSchemaPlainField(wave3ResaleCleanText(card.Text(".meta, .result-hood")), 80)
					href := SanitizeSchemaHTTPSURL(card.AttrOf("a", "href"), baseURL)
					rows = append(rows, []string{
						escapeDeclMarkdownBrackets(ct),
						wave3ResaleFirstNonEmpty(cp, "-"),
						wave3ResaleFirstNonEmpty(cl, "-"),
					})
					rec := map[string]any{"title": ct}
					if cp != "" {
						rec["price"] = cp
					}
					if cl != "" {
						rec["location"] = cl
					}
					if href != "" {
						rec["url"] = href
						wave3ResaleAddLink(&links, seen, href, baseURL)
					}
					recs = append(recs, rec)
				}
				if len(recs) > 0 {
					if title == "" {
						title = "Craigslist Search Results"
					}
					md := "# " + title + "\n\n" + formatDeclarativeGFMTable([]string{"Listing", "Price", "Location"}, rows)
					return &DeclarativePostFetchResult{
						ExtractorID: extractorID,
						Title:       title,
						Markdown:    md,
						Links:       links,
						Records:     recs,
					}
				}
			}
		}
	}
	return nil
}

// ── #366 Creator Digital Stores (`creator_digital_stores_html`) ──────────────────────────────────

func wave3ResaleExtractInertiaPageProps(rawHTML string) map[string]any {
	pos := 0
	for pos < len(rawHTML) {
		rel := indexFoldASCIIExtract(rawHTML[pos:], "data-page=")
		if rel < 0 {
			return nil
		}
		idx := pos + rel + len("data-page=")
		for idx < len(rawHTML) && (rawHTML[idx] == ' ' || rawHTML[idx] == '\t') {
			idx++
		}
		if idx >= len(rawHTML) {
			return nil
		}
		quote := rawHTML[idx]
		if quote != '"' && quote != '\'' {
			pos = idx + 1
			continue
		}
		valStart := idx + 1
		maxEnd := valStart + 512*1024
		if maxEnd > len(rawHTML) {
			maxEnd = len(rawHTML)
		}
		valEnd := -1
		for i := valStart; i < maxEnd; i++ {
			if rawHTML[i] == quote {
				valEnd = i
				break
			}
		}
		if valEnd < 0 {
			return nil
		}
		rawVal := strings.TrimSpace(rawHTML[valStart:valEnd])
		var jsonStr string
		if strings.HasPrefix(rawVal, "{") || strings.HasPrefix(rawVal, "&quot;") || strings.HasPrefix(rawVal, "&#") {
			jsonStr = strings.TrimSpace(stdhtml.UnescapeString(rawVal))
		} else {
			// Inertia v2 <script data-page="app" type="application/json">{...}</script>
			gt := strings.IndexByte(rawHTML[valEnd:], '>')
			if gt >= 0 {
				bodyStart := valEnd + gt + 1
				if rawJSON, _, ok := ExtractBalancedJSONAt(rawHTML, bodyStart, 512*1024); ok {
					jsonStr = rawJSON
				}
			}
		}
		if strings.HasPrefix(jsonStr, "{") {
			if parsed, ok := decodeJSONWithNumbers([]byte(jsonStr)); ok {
				if obj, okObj := parsed.(map[string]any); okObj {
					if props, okP := obj["props"].(map[string]any); okP {
						return props
					}
					return obj
				}
			}
		}
		pos = valEnd + 1
	}
	return nil
}

func wave3ResaleInertiaProductFields(pm map[string]any, baseURL string) (name, creator, price, cur, itemURL, desc string, ok bool) {
	if pm == nil {
		return
	}
	name = wave3ResaleFirstNonEmpty(wave3ResalePlain(pm["name"], 200), wave3ResalePlain(pm["title"], 200))
	if name == "" {
		return
	}
	creator = wave3ResaleFirstNonEmpty(
		wave3ResalePlain(wave3ResaleNestedMap(pm, "seller")["name"], 100),
		wave3ResalePlain(wave3ResaleNestedMap(pm, "creator")["name"], 100),
		wave3ResalePlain(pm["seller_name"], 100),
		wave3ResalePlain(pm["creator_name"], 100),
	)
	if s := wave3ResaleNestedMap(pm, "seller"); s != nil && creator == "" {
		creator = wave3ResalePlain(s["username"], 100)
	}
	curHint := wave3ResaleFirstNonEmpty(wave3ResaleStringVal(pm["currency_code"]), wave3ResaleStringVal(pm["currency"]), "USD")
	if cents, okC := wave3ResaleFloatVal(pm["price_cents"]); okC && cents >= 0 {
		_, price, cur = wave3ResaleFormatPrice(cents/100.0, curHint)
	}
	if price == "" {
		for _, pk := range []string{"price_formatted", "formatted_price", "price"} {
			if pv := pm[pk]; pv != nil {
				_, price, cur = wave3ResaleFormatPrice(pv, curHint)
				if price != "" {
					break
				}
			}
		}
	}
	itemURL = wave3ResaleFirstNonEmpty(
		SanitizeSchemaHTTPSURL(wave3ResaleStringVal(pm["url"]), baseURL),
		SanitizeSchemaHTTPSURL(wave3ResaleStringVal(pm["short_url"]), baseURL),
	)
	if itemURL == "" {
		if perm := wave3ResalePlain(pm["permalink"], 120); perm != "" && strings.Contains(strings.ToLower(baseURL), "gumroad.com") {
			itemURL = SanitizeSchemaHTTPSURL("https://gumroad.com/l/"+strings.TrimPrefix(perm, "/"), baseURL)
		}
	}
	desc = wave3ResaleFirstNonEmpty(wave3ResalePlain(pm["description"], 600), wave3ResalePlain(pm["summary"], 600))
	ok = price != "" || itemURL != "" || creator != ""
	return
}

func wave3ResaleExtractInertiaCreatorProducts(rawHTML, baseURL string) ([]map[string]any, [][]string, []string) {
	if indexFoldASCIIExtract(rawHTML, "data-page=") < 0 {
		return nil, nil, nil
	}
	props := wave3ResaleExtractInertiaPageProps(rawHTML)
	if props == nil {
		return nil, nil, nil
	}
	var recs []map[string]any
	var rows [][]string
	var links []string
	seenURL := make(map[string]bool)
	seenTitle := make(map[string]bool)

	pushProd := func(pm map[string]any) {
		if len(recs) >= wave3ResaleMaxRecords {
			return
		}
		name, creator, price, cur, itemURL, desc, ok := wave3ResaleInertiaProductFields(pm, baseURL)
		if !ok {
			return
		}
		dedupKey := itemURL
		if dedupKey == "" {
			dedupKey = strings.ToLower(name)
		}
		if seenTitle[dedupKey] {
			return
		}
		seenTitle[dedupKey] = true
		priceCell := "-"
		if price != "" {
			priceCell = price
			if cur != "" {
				priceCell += " " + cur
			}
		}
		creatorCell := wave3ResaleFirstNonEmpty(creator, "-")
		rows = append(rows, []string{escapeDeclMarkdownBrackets(name), priceCell, escapeDeclMarkdownBrackets(creatorCell)})
		rec := map[string]any{"title": name}
		if creator != "" {
			rec["creator"] = creator
		}
		if price != "" {
			rec["price"] = price
		}
		if cur != "" {
			rec["currency"] = cur
		}
		if desc != "" {
			rec["description"] = desc
		}
		if itemURL != "" {
			rec["url"] = itemURL
			wave3ResaleAddLink(&links, seenURL, itemURL, baseURL)
		}
		recs = append(recs, rec)
	}

	var walk func(v any, depth int)
	walk = func(v any, depth int) {
		if depth > 4 || len(recs) >= wave3ResaleMaxRecords {
			return
		}
		switch tv := v.(type) {
		case map[string]any:
			for _, k := range []string{"products", "curated_products", "recommended_products", "featured_products", "search_results", "sections", "items", "results", "product"} {
				if sub, exists := tv[k]; exists {
					walk(sub, depth+1)
				}
			}
			if _, hasName := tv["name"]; hasName {
				pushProd(tv)
			} else if _, hasTitle := tv["title"]; hasTitle {
				pushProd(tv)
			}
		case []any:
			for _, el := range tv {
				if len(recs) >= wave3ResaleMaxRecords {
					break
				}
				if em, ok := el.(map[string]any); ok {
					pushProd(em)
					if len(recs) < wave3ResaleMaxRecords {
						if subProds, okSP := em["products"].([]any); okSP {
							walk(subProds, depth+1)
						}
					}
				}
			}
		}
	}
	walk(props, 0)
	return recs, rows, links
}

func wave3ResaleExtractCreatorStoresHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	ldObjs := extractJSONLDObjectsDeclHTML(rawHTML, 24)
	prod := wave3ResaleExtractJSONLDProduct(ldObjs)
	recsList, listRows, listLinks := wave3ResaleExtractItemList(ldObjs, baseURL)
	var inertiaRecs []map[string]any
	var inertiaRows [][]string
	var inertiaLinks []string
	if prod == nil && len(recsList) == 0 {
		inertiaRecs, inertiaRows, inertiaLinks = wave3ResaleExtractInertiaCreatorProducts(rawHTML, baseURL)
	}
	slim := wave3ResaleSlimHTMLForDOM(rawHTML, 512*1024)
	doc := ParseHTMLDoc(slim, 512*1024)
	title := wave3ResaleExtractTitle(doc, rawHTML)

	ogPrice := wave3ResaleFirstNonEmpty(
		wave3ResaleExtractMetaBounded(rawHTML, "product:price:amount"),
		wave3ResaleExtractMetaBounded(rawHTML, "og:price:amount"),
	)
	ogCur := wave3ResaleFirstNonEmpty(
		wave3ResaleExtractMetaBounded(rawHTML, "product:price:currency"),
		wave3ResaleExtractMetaBounded(rawHTML, "og:price:currency"),
	)

	if prod != nil {
		name := wave3ResaleFirstNonEmpty(wave3ResalePlain(prod["name"], 240), title)
		if name == "" {
			return nil
		}
		brand := wave3ResaleExtractBrandName(prod["brand"])
		sku := wave3ResalePlain(prod["sku"], 80)
		desc := wave3ResaleFirstNonEmpty(wave3ResalePlain(prod["description"], 1600), wave3ResaleExtractMetaDesc(rawHTML))
		offers := wave3ResaleParseOffers(prod["offers"], baseURL)

		var bullets []string
		rec := map[string]any{"title": name}
		if brand != "" {
			bullets = append(bullets, "- **Creator / Brand**: "+brand)
			rec["creator"] = brand
		}
		var price, cur string
		if len(offers) > 0 {
			price = wave3ResaleFirstNonEmpty(offers[0].Price, offers[0].LowPrice)
			cur = offers[0].Currency
		}
		if price == "" && ogPrice != "" {
			_, price, cur = wave3ResaleFormatPrice(ogPrice, wave3ResaleFirstNonEmpty(ogCur, "USD"))
		}
		if price != "" {
			disp := price
			if cur != "" {
				disp += " " + cur
				rec["currency"] = cur
			}
			bullets = append(bullets, "- **Price**: "+disp)
			rec["price"] = price
		}
		if ar := wave3ResaleNestedMap(prod, "aggregateRating"); ar != nil {
			rv := wave3ResalePlain(ar["ratingValue"], 16)
			rc := wave3ResaleFirstNonEmpty(wave3ResalePlain(ar["ratingCount"], 16), wave3ResalePlain(ar["reviewCount"], 16))
			if rv != "" {
				if rc != "" {
					bullets = append(bullets, fmt.Sprintf("- **Rating**: %s (%s ratings)", rv, rc))
					rec["ratingCount"] = rc
				} else {
					bullets = append(bullets, "- **Rating**: "+rv)
				}
				rec["ratingValue"] = rv
			}
		}
		if sku != "" {
			bullets = append(bullets, "- **SKU**: "+sku)
			rec["sku"] = sku
		}
		blocks := []string{"# " + name}
		if len(bullets) > 0 {
			blocks = append(blocks, strings.Join(bullets, "\n"))
		}
		if desc != "" {
			blocks = append(blocks, "## Description\n\n"+desc)
		}
		return &DeclarativePostFetchResult{
			ExtractorID: extractorID,
			Title:       name,
			Description: sliceRunesMax(desc, 260),
			Author:      brand,
			Markdown:    strings.Join(blocks, "\n\n"),
			Records:     []map[string]any{rec},
		}
	}

	if len(recsList) > 0 {
		if title == "" {
			title = "Creator Digital Products"
		}
		md := "# " + title + "\n\n" + formatDeclarativeGFMTable([]string{"Product", "Price", "Condition"}, listRows)
		return &DeclarativePostFetchResult{
			ExtractorID: extractorID,
			Title:       title,
			Markdown:    md,
			Links:       listLinks,
			Records:     recsList,
		}
	}

	if len(inertiaRecs) > 0 {
		if title == "" {
			title = "Creator Digital Products"
		}
		md := "# " + title + "\n\n" + formatDeclarativeGFMTable([]string{"Product", "Price", "Creator"}, inertiaRows)
		return &DeclarativePostFetchResult{
			ExtractorID: extractorID,
			Title:       title,
			Markdown:    md,
			Links:       inertiaLinks,
			Records:     inertiaRecs,
		}
	}

	// OpenGraph + DOM fallback
	if title != "" && (ogPrice != "" || (doc != nil && doc.First("[data-testid='product-price'], .price, [itemprop='price']") != nil)) {
		domPrice := ogPrice
		domCur := wave3ResaleValidCurrency(ogCur)
		if domPrice == "" && doc != nil {
			rawP := wave3ResaleCleanText(doc.Text("[data-testid='product-price'], .price, [itemprop='price']"))
			_, domPrice, domCur = wave3ResaleFormatPrice(rawP, "USD")
		}
		desc := wave3ResaleExtractMetaDesc(rawHTML)
		if desc == "" && doc != nil {
			desc = SanitizeSchemaPlainField(wave3ResaleCleanText(doc.Text("main p, .description, [itemprop='description']")), 1600)
		}
		if domPrice != "" {
			disp := domPrice
			if domCur != "" {
				disp += " " + domCur
			}
			blocks := []string{"# " + title, "- **Price**: " + disp}
			if desc != "" {
				blocks = append(blocks, "## Description\n\n"+desc)
			}
			rec := map[string]any{"title": title, "price": domPrice}
			if domCur != "" {
				rec["currency"] = domCur
			}
			return &DeclarativePostFetchResult{
				ExtractorID: extractorID,
				Title:       title,
				Description: sliceRunesMax(desc, 260),
				Markdown:    strings.Join(blocks, "\n\n"),
				Records:     []map[string]any{rec},
			}
		}
	}
	return nil
}

// ── #367 Chairish & 1stDibs (`chairish_1stdibs_html`) ────────────────────────────────────────────

func wave3ResaleExtractChairish1stDibsHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	ldObjs := extractJSONLDObjectsDeclHTML(rawHTML, 24)
	prod := wave3ResaleExtractJSONLDProduct(ldObjs)
	recsList, listRows, listLinks := wave3ResaleExtractItemList(ldObjs, baseURL)
	if prod == nil && len(recsList) == 0 {
		return nil
	}
	doc := ParseHTMLDoc(rawHTML, wave3ResaleMaxHTMLBytes)
	title := wave3ResaleExtractTitle(doc, rawHTML)

	if prod != nil {
		name := wave3ResaleFirstNonEmpty(wave3ResalePlain(prod["name"], 240), title)
		if name == "" {
			return nil
		}
		brand := wave3ResaleFirstNonEmpty(wave3ResaleExtractBrandName(prod["brand"]), wave3ResaleExtractBrandName(prod["creator"]))
		sku := wave3ResalePlain(prod["sku"], 80)
		material := wave3ResalePlain(prod["material"], 120)
		desc := wave3ResaleFirstNonEmpty(wave3ResalePlain(prod["description"], 1800), wave3ResaleExtractMetaDesc(rawHTML))
		offers := wave3ResaleParseOffers(prod["offers"], baseURL)

		// Extract dimensions & condition from JSON-LD or DOM
		var dimParts []string
		for _, dk := range []string{"width", "height", "depth", "weight"} {
			if v := prod[dk]; v != nil {
				var dv string
				if vm, ok := v.(map[string]any); ok {
					val := wave3ResalePlain(vm["value"], 32)
					unit := wave3ResaleFirstNonEmpty(wave3ResalePlain(vm["unitText"], 24), wave3ResalePlain(vm["unitCode"], 16))
					dv = strings.TrimSpace(val + " " + unit)
				} else {
					dv = wave3ResalePlain(v, 48)
				}
				if dv != "" {
					dimParts = append(dimParts, wave3ResaleCapitalizeWords(dk)+": "+dv)
				}
			}
		}
		dimensions := strings.Join(dimParts, " | ")
		condition := ""
		if len(offers) > 0 {
			condition = offers[0].Condition
		}

		if doc != nil {
			dlMap := doc.DLMap("dl")
			if dimensions == "" {
				dimensions = SanitizeSchemaPlainField(wave3ResaleFirstNonEmpty(
					dlMap["dimensions"],
					dlMap["size"],
					dlMap["measurements"],
					wave3ResaleCleanText(doc.Text(".dimensions, [data-testid='dimensions'], [data-tn='pdp-dimensions']")),
				), 180)
			}
			if condition == "" {
				condition = SanitizeSchemaPlainField(wave3ResaleFirstNonEmpty(
					dlMap["condition"],
					wave3ResaleCleanText(doc.Text(".condition, [data-testid='condition'], [data-tn='pdp-condition']")),
				), 120)
			}
			if dimensions == "" || condition == "" {
				bodyTxt := wave3ResaleCleanText(doc.Text("main, body"))
				if dimensions == "" {
					if m := wave3ResaleRxDimText.FindStringSubmatch(bodyTxt); len(m) >= 2 {
						dimensions = SanitizeSchemaPlainField(m[1], 140)
					}
				}
				if condition == "" {
					if m := wave3ResaleRxCondText.FindStringSubmatch(bodyTxt); len(m) >= 2 {
						condition = SanitizeSchemaPlainField(m[1], 80)
					}
				}
			}
		}

		var bullets []string
		rec := map[string]any{"title": name}
		if brand != "" {
			bullets = append(bullets, "- **Creator / Brand**: "+brand)
			rec["brand"] = brand
		}
		if len(offers) > 0 && offers[0].Price != "" {
			disp := offers[0].Price
			if offers[0].Currency != "" {
				disp += " " + offers[0].Currency
				rec["currency"] = offers[0].Currency
			}
			bullets = append(bullets, "- **Primary Price**: "+disp)
			rec["price"] = offers[0].Price
		}
		if condition != "" {
			bullets = append(bullets, "- **Condition**: "+condition)
			rec["condition"] = condition
		}
		if dimensions != "" {
			bullets = append(bullets, "- **Dimensions**: "+dimensions)
			rec["dimensions"] = dimensions
		}
		if material != "" {
			bullets = append(bullets, "- **Material**: "+material)
		}
		if sku != "" {
			bullets = append(bullets, "- **SKU**: "+sku)
			rec["sku"] = sku
		}

		blocks := []string{"# " + name}
		if len(bullets) > 0 {
			blocks = append(blocks, strings.Join(bullets, "\n"))
		}
		if len(offers) > 1 {
			var offerRows [][]string
			for _, o := range offers {
				if o.Price == "" {
					continue
				}
				offerRows = append(offerRows, []string{
					wave3ResaleFirstNonEmpty(o.Currency, "-"),
					o.Price,
					wave3ResaleFirstNonEmpty(o.Availability, "-"),
					wave3ResaleFirstNonEmpty(o.Condition, "-"),
				})
			}
			if len(offerRows) > 0 {
				blocks = append(blocks, "## Multi-Currency Offers\n\n"+formatDeclarativeGFMTable([]string{"Currency", "Price", "Availability", "Condition"}, offerRows))
			}
		}
		if desc != "" {
			blocks = append(blocks, "## Description\n\n"+desc)
		}
		return &DeclarativePostFetchResult{
			ExtractorID: extractorID,
			Title:       name,
			Description: sliceRunesMax(desc, 260),
			Author:      brand,
			Markdown:    strings.Join(blocks, "\n\n"),
			Records:     []map[string]any{rec},
		}
	}

	if title == "" {
		title = "Chairish & 1stDibs Listings"
	}
	md := "# " + title + "\n\n" + formatDeclarativeGFMTable([]string{"Item", "Price", "Condition"}, listRows)
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    md,
		Links:       listLinks,
		Records:     recsList,
	}
}

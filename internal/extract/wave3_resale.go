package extract

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"
)

const (
	wave3ResaleMaxHTMLBytes = 2 * 1024 * 1024
	wave3ResaleMaxJSONBytes = 4 * 1024 * 1024
	wave3ResaleMaxRecords   = 25
)

var (
	wave3ResaleRxGTIN = newLazyRegexp(`^(?:\d{8}|\d{12}|\d{13}|\d{14})$`)
)

var wave3ResaleTitleOpts = waveNegativeTitleOpts{
	ExtraNotFoundWordTokens: []string{
		"forbidden", "blocked", "listing not found", "item not found",
		"item not available", "product not found", "posting deleted", "posting has been deleted",
	},
	ExtraGenericTitles: []string{
		"search", "login", "log in", "signin", "sign in",
		"facebook", "marketplace", "gumroad", "lemonsqueezy", "lemon squeezy",
		"payhip", "sellfy", "backmarket", "back market", "swappa", "mercari",
		"poshmark", "depop", "grailed", "pinkbike", "upway",
		"the pro's closet", "the pros closet", "bicycle blue book", "chairish", "1stdibs",
	},
}

var wave3ResaleNegShellOpts = waveNegativeShellOpts{
	URL: waveNegativeURLOpts{
		RejectPageNotFound:  true,
		RejectError1:        true,
		RejectErrorAspx:     true,
		RejectLoginPaths:    true,
		ExtraPathSubstrings: []string{"/testchallengepage"},
	},
	Title:                 wave3ResaleTitleOpts,
	GateChallengePlatform: true,
	CheckOGURL404:         true,
	CheckPasswordWall:     true,
	PasswordExemptMarkers: []string{`"product"`, `"itemlist"`},
	SPAShellMaxBytes:      0,
	UseRootDivRegex:       true,
	IncludeMainContentDiv: true,
	ExtraSPAShellMarkers:  []string{`id="mount_0_0"`},
	ExtraRichBodyMarkers:  []string{"__initial_state__", "postingbody", "buysell", "&quot;props&quot;"},
	HardBodyMarkers: []string{
		"cf-mitigated", "just a moment...", "checking your browser",
		"error from cloudfront", "the request could not be satisfied",
		"the requested url was rejected", "your support id is",
		"geo.captcha-delivery.com", "captcha-delivery.com",
		"vercel security checkpoint", "failed to verify your browser",
		"scheduled maintenance", "down for maintenance", "temporarily unavailable",
		"site maintenance", "bot-need-challenge", "testchallengepage",
		"forbidden - depop", "this posting has been deleted",
		"this posting has expired", "listing not found",
		"whoops, we couldn't find that page", "log in to facebook",
		"you must log in to continue", `id="login_form"`, `name="login_form"`,
	},
}

var wave3ResaleJSONErrOpts = waveJSONErrorOpts{
	CheckMessageMaxKeys:    4,
	ExtraMessageSubstrings: []string{"accept-version"},
}

var wave3ResaleFinalizeOpts = waveFinalizeOpts{MaxRecords: wave3ResaleMaxRecords}

// registerBuiltinHTMLModesWave3Resale registers this file's HTML modes; called once by ensureBuiltinHTMLModesRegistered.
func registerBuiltinHTMLModesWave3Resale() {
	registerWave3ResaleHTMLModes()
}

// RegisterWave3ResaleHTMLModes registers all Category P Resale & Marketplaces HTML modes lazily.
func RegisterWave3ResaleHTMLModes() {
	registerWave3ResaleHTMLModes()
}

func registerWave3ResaleHTMLModes() {
	registerExternalHTMLModeLazyBuiltin("used_bikes_shopify_html", func(rawHTML, baseURL string, _ func() string, extractorID string) *DeclarativePostFetchResult {
		return Wave3ResaleRunHTML("used_bikes_shopify_html", rawHTML, baseURL, extractorID)
	})
}

// IsWave3ResaleHTMLMode reports whether mode is handled by Category P HTML extractors (#361).
func IsWave3ResaleHTMLMode(mode string) bool {
	return mode == "used_bikes_shopify_html"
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
	case "used_bikes_shopify_html":
		return "used-bikes-shopify"
	default:
		return ""
	}
}

// Wave3ResaleRunHTML executes a Category P HTML extractor and returns DeclarativePostFetchResult.
func Wave3ResaleRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if !IsWave3ResaleHTMLMode(mode) || len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	maxHTML := wave3ResaleMaxHTMLBytes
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
	if waveCommonHasNegativeShell(mode, rawHTML, probeLower, urlLower, &wave3ResaleNegShellOpts) {
		return nil
	}
	if extractorID == "" {
		extractorID = wave3ResaleDefaultExtractorID(mode)
	}

	var res *DeclarativePostFetchResult
	if mode == "used_bikes_shopify_html" {
		res = wave3ResaleExtractUsedBikesHTML(rawHTML, baseURL, urlLower, extractorID)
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
	if !isObj || waveCommonIsJSONError(obj, &wave3ResaleJSONErrOpts) {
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
	return waveCommonFinalizeDoc(doc, wave3ResaleFinalizeOpts), true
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
	if mode != "used_bikes_shopify_html" {
		return false
	}
	return strings.Contains(urlLower, "upway.co") ||
		strings.Contains(urlLower, "theproscloset.com") ||
		strings.Contains(probeLower, "data-upway-hydrogen") ||
		strings.Contains(probeLower, "upway") ||
		strings.Contains(probeLower, "theproscloset") ||
		strings.Contains(probeLower, "application/ld+json")
}

func wave3ResaleSlimHTMLForDOM(rawHTML string, maxBytes int) string {
	slim := stripScriptsAndStylesDeclHTML(rawHTML)
	if maxBytes > 0 && len(slim) > maxBytes {
		slim = truncateUTF8SafeFullDocGo(slim, maxBytes)
	}
	return slim
}

func wave3ResaleIntPtr(n int) *int    { return &n }
func wave3ResaleBoolPtr(b bool) *bool { return &b }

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
	return SanitizeSchemaPlainField(waveCommonCleanText(wave3ResaleStringVal(v)), maxLen)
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
	if waveCommonIsCurrency3(s, false) {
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
		if waveCommonHasJSONLDType(obj, "Product", "IndividualProduct", "ProductModel") {
			return obj
		}
	}
	for _, obj := range ldObjs {
		if waveCommonHasJSONLDType(obj, "ProductGroup") {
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
		if !waveCommonHasJSONLDType(obj, "ItemList", "SearchResultsPage", "CollectionPage") {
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
	title := waveCommonExtractDocTitle(nil, rawHTML, &wave3ResaleTitleOpts, true, false)
	if title == "" && (strings.Contains(rawHTML, "<h1") || strings.Contains(rawHTML, "<H1")) {
		title = waveCommonExtractDocTitle(ensureDoc(), rawHTML, &wave3ResaleTitleOpts, true, false)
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
		desc := wave3ResaleFirstNonEmpty(wave3ResalePlain(prod["description"], 1800), waveCommonExtractMetaDesc(rawHTML))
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

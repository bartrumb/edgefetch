package extract

import (
	"encoding/json"
	"math"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
)

const (
	wave2dRetailMaxRecords   = 25
	wave2dRetailMaxJSONBytes = 4 * 1024 * 1024
	wave2dRetailMaxXMLBytes  = 4 * 1024 * 1024
	wave2dRetailMaxHTMLBytes = 512 * 1024
)

var (
	wave2dRetailRxYear4       = newLazyRegexp(`^(19\d{2}|20\d{2}|2100)$`)
	wave2dRetailRxSpecKVColon = newLazyRegexp(`^([A-Za-z0-9][A-Za-z0-9\s/&().#-]{1,64}):\s+(.+)$`)

	wave2dRetailNegShellOpts = waveNegativeShellOpts{
		GateChallengePlatform: true,
		GateTurnstileBodyMaxB: 1, // original wave2d_retail rejected challenge-platform via HardBodyMarkers, not cf-turnstile
		SPAShellMaxBytes:      4096,
		Title: waveNegativeTitleOpts{
			ExtraNotFoundWordTokens: []string{"missing key", "invalid key", "invalid api key"},
			ExtraGenericTitles:      []string{"search", "product details", "item details", "store"},
		},
		HardBodyMarkers: []string{"challenge-platform"},
	}
)

// ── Exported Integration Entrypoints ──────────────────────────────────────────────────────────────

// IsWave2dRetailJSONMode reports whether mode is handled by Wave 2D Category P JSON formatters (#131-135).
func IsWave2dRetailJSONMode(mode string) bool {
	switch mode {
	case "bestbuy_json",
		"walmart_json",
		"ebay_json",
		"etsy_json",
		"kroger_json":
		return true
	default:
		return false
	}
}

// FormatWave2dRetailJSONDoc formats a Category P retail API JSON payload into a DeclarativeFormattedDoc.
func FormatWave2dRetailJSONDoc(mode string, raw []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave2dRetailJSONMode(mode) {
		return nil, false
	}
	if len(raw) == 0 || len(raw) > wave2dRetailMaxJSONBytes {
		return nil, false
	}
	trimmed := strings.TrimSpace(strings.TrimPrefix(string(raw), "\ufeff"))
	if trimmed == "" || (trimmed[0] != '{' && trimmed[0] != '[') {
		return nil, false
	}
	// DSL v2 batch 32: all five Category P retail JSON adapters are 100% pure-data dslV2.
	switch mode {
	case "bestbuy_json":
		return formatAdapterDSLV2CompanionJSON("bestbuy", []byte(trimmed), origURL)
	case "walmart_json":
		return formatAdapterDSLV2CompanionJSON("walmart", []byte(trimmed), origURL)
	case "ebay_json":
		return formatAdapterDSLV2CompanionJSON("ebay", []byte(trimmed), origURL)
	case "etsy_json":
		return formatAdapterDSLV2CompanionJSON("etsy", []byte(trimmed), origURL)
	case "kroger_json":
		return formatAdapterDSLV2CompanionJSON("kroger", []byte(trimmed), origURL)
	default:
		return nil, false
	}
}

// FormatWave2dRetailJSONMode formats a Category P JSON payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave2dRetailJSONMode(mode string, raw []byte, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave2dRetailJSONDoc(mode, raw, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// IsWave2dRetailTextMode reports whether mode is handled by Wave 2D Category P XML/Atom feed formatters (#143).
func IsWave2dRetailTextMode(mode string) bool {
	return mode == "google_shopping_feed_xml"
}

// FormatWave2dRetailTextDoc formats a Category P XML/Atom/RSS feed payload into a DeclarativeFormattedDoc.
func FormatWave2dRetailTextDoc(mode string, rawBody string, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if !IsWave2dRetailTextMode(mode) {
		return nil, false
	}
	if len(rawBody) == 0 || len(rawBody) > wave2dRetailMaxXMLBytes {
		return nil, false
	}
	// DSL v2 batch 32: commerce-social/google-shopping-feed is 100% pure-data dslV2 (P12 XML tree).
	return formatAdapterDSLV2CompanionText("google-shopping-feed", "", rawBody, origURL)
}

// FormatWave2dRetailTextMode formats a Category P XML/Atom feed payload and returns JSON-marshaled DeclarativeFormattedDoc.
func FormatWave2dRetailTextMode(mode string, rawBody string, params map[string]string, origURL string) (string, bool) {
	doc, ok := FormatWave2dRetailTextDoc(mode, rawBody, params, origURL)
	if !ok || doc == nil {
		return "", false
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// IsWave2dRetailHTMLMode reports whether mode is handled by Wave 2D Category P HTML extractors (#137, #139-142).
func IsWave2dRetailHTMLMode(mode string) bool {
	switch mode {
	case "home_depot_lowes_html",
		"electronics_retail_specs_html",
		"home_goods_jsonld_html",
		"auto_parts_fitment_html",
		"hardware_farm_specs_html":
		return true
	default:
		return false
	}
}

// Wave2dRetailRunHTML executes a Category P HTML extractor and returns DeclarativePostFetchResult.
func Wave2dRetailRunHTML(mode string, ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	if !IsWave2dRetailHTMLMode(mode) || ctx == nil || ctx.rawHTML == "" || strings.IndexByte(ctx.rawHTML, '<') < 0 || strings.IndexByte(ctx.rawHTML, '>') < 0 {
		return nil
	}
	trimmedStart := strings.TrimLeft(ctx.rawHTML, " \t\r\n")
	if trimmedStart == "" || trimmedStart[0] == '{' || trimmedStart[0] == '[' {
		return nil
	}
	if waveCommonHasNegativeShell("", ctx.rawHTML, "", ctx.baseURL, &wave2dRetailNegShellOpts) {
		return nil
	}
	if extractorID == "" {
		extractorID = wave2dRetailDefaultExtractorID(mode)
	}
	switch mode {
	case "home_depot_lowes_html":
		return wave2dRetailRunHomeDepotLowesHTML(ctx, extractorID)
	case "electronics_retail_specs_html":
		return wave2dRetailRunElectronicsSpecsHTML(ctx, extractorID)
	case "home_goods_jsonld_html":
		return wave2dRetailRunHomeGoodsJSONLDHTML(ctx, extractorID)
	case "auto_parts_fitment_html":
		return wave2dRetailRunAutoPartsFitmentHTML(ctx, extractorID)
	case "hardware_farm_specs_html":
		return wave2dRetailRunHardwareFarmSpecsHTML(ctx, extractorID)
	default:
		return nil
	}
}

// RunWave2dRetailHTMLMode executes a Category P HTML extractor and returns JSON-marshaled DeclarativePostFetchResult.
func RunWave2dRetailHTMLMode(mode string, rawHTML string, baseURL string) (string, bool) {
	if !IsWave2dRetailHTMLMode(mode) || strings.TrimSpace(rawHTML) == "" {
		return "", false
	}
	trimmedBase := strings.TrimSpace(baseURL)
	u, err := url.Parse(trimmedBase)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		return "", false
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	rawParts := splitNonEmptyEscapedSegments(u.EscapedPath())
	decodedParts := make([]string, len(rawParts))
	for i, rp := range rawParts {
		if dec, dErr := url.PathUnescape(rp); dErr == nil {
			decodedParts[i] = dec
		} else {
			decodedParts[i] = rp
		}
	}
	ctx := &htmlExtractContextDeclHTML{
		u:       u,
		baseURL: trimmedBase,
		host:    host,
		path:    u.Path,
		parts:   decodedParts,
		rawHTML: rawHTML,
	}
	res := Wave2dRetailRunHTML(mode, ctx, wave2dRetailDefaultExtractorID(mode))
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

func wave2dRetailDefaultExtractorID(mode string) string {
	switch mode {
	case "home_depot_lowes_html":
		return "home-depot-lowes"
	case "electronics_retail_specs_html":
		return "electronics-retail-specs"
	case "home_goods_jsonld_html":
		return "home-goods-jsonld"
	case "auto_parts_fitment_html":
		return "auto-parts-fitment"
	case "hardware_farm_specs_html":
		return "hardware-farm-specs"
	default:
		return ""
	}
}

// ── Shared Sanitizers & Validators ────────────────────────────────────────────────────────────────

func wave2dRetailIntPtr(n int) *int {
	v := n
	return &v
}

func wave2dRetailBoolPtr(b bool) *bool {
	v := b
	return &v
}

func wave2dRetailPlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(jsonScalarToString(v), maxLen)
}

func wave2dRetailFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}


func wave2dRetailNormalizeCurrency(raw any, fallback string) string {
	s := strings.ToUpper(strings.TrimSpace(jsonScalarToString(raw)))
	if waveCommonIsCurrency3(s, false) {
		return s
	}
	return fallback
}

func wave2dRetailFormatPrice(raw any, defaultCurrency string) (string, string) {
	if f, ok := jsonValueToFloat(raw); ok {
		if f > 0 && f <= 1_000_000 && !math.IsNaN(f) && !math.IsInf(f, 0) {
			return strconv.FormatFloat(f, 'f', 2, 64), defaultCurrency
		}
		return "", ""
	}
	cleaned := strings.ReplaceAll(strings.TrimSpace(jsonScalarToString(raw)), "$$", "$")
	if cleaned == "" || strings.HasPrefix(cleaned, "-") {
		return "", ""
	}
	cur := defaultCurrency
	upper := strings.ToUpper(cleaned)
	switch {
	case strings.Contains(upper, "USD") || strings.Contains(cleaned, "$"):
		cur = "USD"
	case strings.Contains(upper, "CAD"):
		cur = "CAD"
	case strings.Contains(upper, "EUR") || strings.Contains(cleaned, "€"):
		cur = "EUR"
	case strings.Contains(upper, "GBP") || strings.Contains(cleaned, "£"):
		cur = "GBP"
	case strings.Contains(upper, "AUD"):
		cur = "AUD"
	}
	rawNum := waveCommonExtractPriceNum(cleaned)
	if rawNum == "" {
		return "", ""
	}
	numStr := strings.ReplaceAll(rawNum, ",", "")
	val, err := strconv.ParseFloat(numStr, 64)
	if err != nil || val <= 0 || val > 1_000_000 || math.IsNaN(val) || math.IsInf(val, 0) {
		return "", ""
	}
	return strconv.FormatFloat(val, 'f', 2, 64), cur
}


// ── Shared HTML Product JSON-LD Helpers ───────────────────────────────────────────────────────────

type wave2dRetailProductLD struct {
	found        bool
	name         string
	description  string
	brand        string
	sku          string
	mpn          string
	partNumber   string
	productID    string
	gtin         string
	price        string
	currency     string
	availability string
	material     string
	color        string
	dimensions   string
	raw          map[string]any
}

func wave2dRetailExtractProductLD(rawHTML string) wave2dRetailProductLD {
	var out wave2dRetailProductLD
	for _, ld := range extractJSONLDObjectsDeclHTML(rawHTML, 32) {
		if !jsonLDHasType(ld, "Product") && !jsonLDHasType(ld, "ProductGroup") && !jsonLDHasType(ld, "IndividualProduct") {
			continue
		}
		name := wave2dRetailPlain(ld["name"], 240)
		if name == "" || waveCommonIsNegativeTitle(name, &wave2dRetailNegShellOpts.Title) {
			continue
		}
		out.found = true
		out.raw = ld
		out.name = name
		out.description = wave2dRetailPlain(ld["description"], 1200)
		out.sku = wave2dRetailPlain(ld["sku"], 64)
		out.mpn = wave2dRetailPlain(ld["mpn"], 64)
		out.partNumber = wave2dRetailPlain(ld["partNumber"], 64)
		out.productID = wave2dRetailPlain(ld["productID"], 64)
		out.material = wave2dRetailPlain(ld["material"], 120)
		out.color = wave2dRetailPlain(ld["color"], 80)

		for _, gKey := range []string{"gtin13", "gtin12", "gtin14", "gtin8", "gtin"} {
			if g := NormalizeStrictGTIN(jsonScalarToString(ld[gKey])); g != "" {
				out.gtin = g
				break
			}
		}
		switch b := ld["brand"].(type) {
		case string:
			out.brand = SanitizeSchemaPlainField(b, 120)
		case map[string]any:
			out.brand = wave2dRetailPlain(b["name"], 120)
		}

		var dimParts []string
		for _, dk := range []string{"width", "height", "depth", "weight"} {
			if v := ld[dk]; v != nil {
				switch tv := v.(type) {
				case map[string]any:
					val := wave2dRetailPlain(tv["value"], 32)
					unit := wave2dRetailPlain(tv["unitText"], 24)
					if unit == "" {
						unit = wave2dRetailPlain(tv["unitCode"], 24)
					}
					if val != "" {
						dimParts = append(dimParts, dk+": "+strings.TrimSpace(val+" "+unit))
					}
				default:
					if val := wave2dRetailPlain(tv, 48); val != "" {
						dimParts = append(dimParts, dk+": "+val)
					}
				}
			}
		}
		if len(dimParts) > 0 {
			out.dimensions = strings.Join(dimParts, ", ")
		}

		parseOffer := func(o map[string]any) {
			if out.price == "" {
				cur := wave2dRetailNormalizeCurrency(o["priceCurrency"], "USD")
				p, c := wave2dRetailFormatPrice(o["price"], cur)
				if p == "" {
					p, c = wave2dRetailFormatPrice(o["lowPrice"], cur)
				}
				if p != "" {
					out.price = p
					out.currency = c
				}
			}
			if out.availability == "" {
				out.availability = normalizeAvailabilityDeclHTML(jsonScalarToString(o["availability"]))
			}
		}
		switch off := ld["offers"].(type) {
		case map[string]any:
			parseOffer(off)
		case []any:
			for _, elem := range off {
				if om, okO := elem.(map[string]any); okO {
					parseOffer(om)
					if out.price != "" {
						break
					}
				}
			}
		}
		break
	}
	return out
}

func wave2dRetailExtractWebPageFallbackHTML(rawHTML, baseURL, extractorID, source string) *DeclarativePostFetchResult {
	var ldName, ldID, ldDesc string
	for _, ld := range extractJSONLDObjectsDeclHTML(rawHTML, 16) {
		if jsonLDHasType(ld, "WebPage") || jsonLDHasType(ld, "ItemPage") {
			n := wave2dRetailPlain(ld["name"], 240)
			if n != "" && !waveCommonIsNegativeTitle(n, &wave2dRetailNegShellOpts.Title) && !waveCommonIsGenericTitle(n, &wave2dRetailNegShellOpts.Title) {
				ldName = n
				ldID = wave2dRetailPlain(ld["identifier"], 96)
				ldDesc = wave2dRetailPlain(ld["description"], 1000)
				break
			}
		}
	}
	if ldName == "" || (ldID == "" && ldDesc == "") {
		return nil
	}
	doc := ParseHTMLDoc(rawHTML, wave2dRetailMaxHTMLBytes)
	var paras []string
	for _, p := range doc.Select("main p, section p, p", 8) {
		txt := SanitizeSchemaPlainField(p.Text(), 600)
		if len(txt) >= 12 {
			paras = append(paras, txt)
		}
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(ldName)}
	if ldID != "" {
		blocks = append(blocks, "- **Identifier**: `"+ldID+"`")
	}
	if ldDesc != "" {
		blocks = append(blocks, escapeDeclMarkdownBlock(ldDesc))
	}
	if len(paras) > 0 {
		blocks = append(blocks, strings.Join(paras, "\n\n"))
	}
	rec := map[string]any{
		"source": source,
		"name":   ldName,
		"url":    baseURL,
	}
	if ldID != "" {
		rec["identifier"] = ldID
	}
	if ldDesc != "" {
		rec["description"] = ldDesc
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       ldName,
		Description: ldDesc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       []string{baseURL},
		Records:     []map[string]any{rec},
		Total:       wave2dRetailIntPtr(1),
		Returned:    wave2dRetailIntPtr(1),
		Truncated:   wave2dRetailBoolPtr(false),
	}
}

func wave2dRetailExtractSpecRows(doc *HTMLDoc, includeMicroCenter bool) ([][]string, []map[string]any) {
	var specRows [][]string
	var specRecs []map[string]any
	seen := make(map[string]bool)
	addSpec := func(k, v string) {
		k = SanitizeSchemaPlainField(k, 100)
		v = SanitizeSchemaPlainField(v, 400)
		if k == "" || v == "" || len(k) > 80 {
			return
		}
		lk := strings.ToLower(k)
		if seen[lk] {
			return
		}
		seen[lk] = true
		specRows = append(specRows, []string{k, v})
		if len(specRecs) < wave2dRetailMaxRecords-1 {
			specRecs = append(specRecs, map[string]any{"type": "spec", "name": k, "value": v})
		}
	}

	if includeMicroCenter {
		for _, sb := range doc.Select("div.spec-body", 40) {
			if sb.node != nil {
				var parts []string
				for _, ch := range sb.node.children {
					if ch.kind == nodeElementDOM {
						txt := SanitizeSchemaPlainField((&HTMLNode{node: ch}).Text(), 400)
						if txt != "" {
							parts = append(parts, txt)
						}
					}
				}
				if len(parts) >= 2 {
					addSpec(parts[0], parts[1])
					continue
				}
			}
			if m := wave2dRetailRxSpecKVColon.FindStringSubmatch(SanitizeSchemaPlainField(sb.Text(), 480)); len(m) >= 3 {
				addSpec(m[1], m[2])
			}
		}
	}

	if len(specRows) == 0 {
		for _, sel := range []string{"table.tech-specs", "#specs table", ".product-specs table", "table.specs", "table"} {
			tbl := doc.First(sel)
			if tbl == nil {
				continue
			}
			for _, r := range tbl.TableRows() {
				if len(r) >= 2 && r[0] != "" && r[1] != "" {
					addSpec(r[0], r[1])
				}
			}
			if len(specRows) > 0 {
				break
			}
		}
	}
	if len(specRows) == 0 {
		dl := doc.DLMap("dl")
		keys := make([]string, 0, len(dl))
		for k := range dl {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			addSpec(k, dl[k])
		}
	}
	return specRows, specRecs
}

func wave2dRetailBuildProductResult(
	source, extractorID, baseURL string,
	ld wave2dRetailProductLD,
	specRows [][]string,
	specRecs []map[string]any,
	extraBullets []string,
) *DeclarativePostFetchResult {
	bullets := append([]string(nil), extraBullets...)
	if ld.brand != "" {
		bullets = append(bullets, "- **Brand**: "+ld.brand)
	}
	if ld.sku != "" {
		bullets = append(bullets, "- **SKU**: `"+ld.sku+"`")
	}
	if ld.mpn != "" && ld.mpn != ld.sku {
		bullets = append(bullets, "- **MPN**: `"+ld.mpn+"`")
	}
	if ld.productID != "" && ld.productID != ld.sku {
		bullets = append(bullets, "- **Product ID**: `"+ld.productID+"`")
	}
	if ld.gtin != "" {
		bullets = append(bullets, "- **GTIN**: `"+ld.gtin+"`")
	}
	if ld.price != "" {
		bullets = append(bullets, "- **Price**: "+ld.price+" "+ld.currency)
	}
	if ld.availability != "" {
		bullets = append(bullets, "- **Availability**: "+ld.availability)
	}
	if ld.material != "" {
		bullets = append(bullets, "- **Material**: "+ld.material)
	}
	if ld.color != "" {
		bullets = append(bullets, "- **Color**: "+ld.color)
	}
	if ld.dimensions != "" {
		bullets = append(bullets, "- **Dimensions**: "+ld.dimensions)
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(ld.name)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if ld.description != "" {
		blocks = append(blocks, escapeDeclMarkdownBlock(ld.description))
	}
	if len(specRows) > 0 {
		blocks = append(blocks, "## Technical Specifications\n\n"+formatDeclarativeGFMTable([]string{"Specification", "Value"}, specRows))
	}

	prodRec := map[string]any{
		"source": source,
		"type":   "product",
		"name":   ld.name,
		"url":    baseURL,
	}
	if ld.brand != "" {
		prodRec["brand"] = ld.brand
	}
	if ld.sku != "" {
		prodRec["sku"] = ld.sku
	}
	if ld.mpn != "" {
		prodRec["mpn"] = ld.mpn
	}
	if ld.productID != "" {
		prodRec["productID"] = ld.productID
	}
	if ld.gtin != "" {
		prodRec["gtin"] = ld.gtin
	}
	if ld.price != "" {
		prodRec["price"] = ld.price
		prodRec["currency"] = ld.currency
	}
	if ld.availability != "" {
		prodRec["availability"] = ld.availability
	}
	if ld.material != "" {
		prodRec["material"] = ld.material
	}
	if ld.color != "" {
		prodRec["color"] = ld.color
	}
	if ld.dimensions != "" {
		prodRec["dimensions"] = ld.dimensions
	}

	recs := append([]map[string]any{prodRec}, specRecs...)
	totalRecs := len(recs)
	if len(recs) > wave2dRetailMaxRecords {
		recs = recs[:wave2dRetailMaxRecords]
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       ld.name,
		Description: ld.description,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       []string{baseURL},
		Records:     recs,
		Total:       wave2dRetailIntPtr(totalRecs),
		Returned:    wave2dRetailIntPtr(len(recs)),
		Truncated:   wave2dRetailBoolPtr(totalRecs > len(recs)),
	}
}

// ── #137 Home Depot / Lowe's HTML Mode (JSON-LD Product/ProductGroup ONLY) ────────────────────────

func wave2dRetailRunHomeDepotLowesHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	ld := wave2dRetailExtractProductLD(ctx.rawHTML)
	if !ld.found {
		return nil
	}
	return wave2dRetailBuildProductResult("home-depot-lowes", extractorID, ctx.baseURL, ld, nil, nil, nil)
}

// ── #139 Electronics Retail Specs HTML Mode ───────────────────────────────────────────────────────

func wave2dRetailRunElectronicsSpecsHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	ld := wave2dRetailExtractProductLD(ctx.rawHTML)
	doc := ParseHTMLDoc(ctx.rawHTML, wave2dRetailMaxHTMLBytes)
	specRows, specRecs := wave2dRetailExtractSpecRows(doc, true)
	if ld.found {
		return wave2dRetailBuildProductResult("electronics-retail-specs", extractorID, ctx.baseURL, ld, specRows, specRecs, nil)
	}
	if len(specRows) > 0 {
		title := wave2dRetailFirstNonEmpty(
			SanitizeSchemaPlainField(doc.Text("h1"), 240),
			SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "og:title"), 240),
			SanitizeSchemaPlainField(doc.Text("title"), 240),
		)
		if title == "" || waveCommonIsNegativeTitle(title, &wave2dRetailNegShellOpts.Title) || waveCommonIsGenericTitle(title, &wave2dRetailNegShellOpts.Title) {
			return nil
		}
		ld.found = true
		ld.name = title
		ld.description = SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "description"), 800)
		return wave2dRetailBuildProductResult("electronics-retail-specs", extractorID, ctx.baseURL, ld, specRows, specRecs, nil)
	}
	return wave2dRetailExtractWebPageFallbackHTML(ctx.rawHTML, ctx.baseURL, extractorID, "electronics-retail-specs")
}

// ── #140 Home Goods JSON-LD HTML Mode ─────────────────────────────────────────────────────────────

func wave2dRetailRunHomeGoodsJSONLDHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	ld := wave2dRetailExtractProductLD(ctx.rawHTML)
	if ld.found {
		return wave2dRetailBuildProductResult("home-goods-jsonld", extractorID, ctx.baseURL, ld, nil, nil, nil)
	}
	return wave2dRetailExtractWebPageFallbackHTML(ctx.rawHTML, ctx.baseURL, extractorID, "home-goods-jsonld")
}

// ── #141 Auto Parts Fitment HTML Mode ─────────────────────────────────────────────────────────────

type wave2dRetailVehicleFitment struct {
	Year     string `json:"year,omitempty"`
	Make     string `json:"make,omitempty"`
	Model    string `json:"model,omitempty"`
	Engine   string `json:"engine,omitempty"`
	Submodel string `json:"submodel,omitempty"`
}

func (f wave2dRetailVehicleFitment) isPopulated() bool {
	return f.Year != "" || f.Make != "" || f.Model != "" || f.Engine != ""
}

func (f wave2dRetailVehicleFitment) toMap() map[string]any {
	m := make(map[string]any, 5)
	if f.Year != "" {
		m["year"] = f.Year
	}
	if f.Make != "" {
		m["make"] = f.Make
	}
	if f.Model != "" {
		m["model"] = f.Model
	}
	if f.Engine != "" {
		m["engine"] = f.Engine
	}
	if f.Submodel != "" {
		m["submodel"] = f.Submodel
	}
	return m
}

func wave2dRetailExtractVehicleFromMap(vm map[string]any) wave2dRetailVehicleFitment {
	var f wave2dRetailVehicleFitment
	if vm == nil {
		return f
	}
	yr := wave2dRetailPlain(vm["vehicleModelDate"], 16)
	if yr == "" {
		yr = wave2dRetailPlain(vm["year"], 16)
	}
	if wave2dRetailRxYear4.MatchString(yr) {
		f.Year = yr
	}
	switch mk := vm["manufacturer"].(type) {
	case string:
		f.Make = SanitizeSchemaPlainField(mk, 80)
	case map[string]any:
		f.Make = wave2dRetailPlain(mk["name"], 80)
	}
	if f.Make == "" {
		switch br := vm["brand"].(type) {
		case string:
			f.Make = SanitizeSchemaPlainField(br, 80)
		case map[string]any:
			f.Make = wave2dRetailPlain(br["name"], 80)
		}
	}
	switch md := vm["model"].(type) {
	case string:
		f.Model = SanitizeSchemaPlainField(md, 80)
	case map[string]any:
		f.Model = wave2dRetailPlain(md["name"], 80)
	}
	switch eng := vm["vehicleEngine"].(type) {
	case string:
		f.Engine = SanitizeSchemaPlainField(eng, 120)
	case map[string]any:
		f.Engine = wave2dRetailPlain(eng["name"], 120)
	}
	f.Submodel = wave2dRetailPlain(vm["vehicleConfiguration"], 80)
	return f
}

func wave2dRetailRunAutoPartsFitmentHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	ld := wave2dRetailExtractProductLD(ctx.rawHTML)
	doc := ParseHTMLDoc(ctx.rawHTML, wave2dRetailMaxHTMLBytes)

	var fitments []wave2dRetailVehicleFitment
	var propFit wave2dRetailVehicleFitment
	var propPartSKU string

	if ld.found && ld.raw != nil {
		for _, relKey := range []string{"isRelatedTo", "isAccessoryOrSparePartFor"} {
			switch rv := ld.raw[relKey].(type) {
			case map[string]any:
				if f := wave2dRetailExtractVehicleFromMap(rv); f.isPopulated() {
					fitments = append(fitments, f)
				}
			case []any:
				for _, el := range rv {
					if len(fitments) >= wave2dRetailMaxRecords-1 {
						break
					}
					if em, okE := el.(map[string]any); okE {
						if f := wave2dRetailExtractVehicleFromMap(em); f.isPopulated() {
							fitments = append(fitments, f)
						}
					}
				}
			}
		}

		if props, okP := ld.raw["additionalProperty"].([]any); okP {
			for _, el := range props {
				pm, okPM := el.(map[string]any)
				if !okPM {
					continue
				}
				pk := strings.ToLower(wave2dRetailPlain(pm["name"], 64))
				pv := wave2dRetailPlain(pm["value"], 120)
				if pk == "" || pv == "" {
					continue
				}
				switch pk {
				case "year", "vehiclemodeldate":
					if wave2dRetailRxYear4.MatchString(pv) {
						propFit.Year = pv
					}
				case "make", "manufacturer":
					propFit.Make = pv
				case "model":
					propFit.Model = pv
				case "engine", "vehicleengine":
					propFit.Engine = pv
				case "submodel", "trim":
					propFit.Submodel = pv
				case "sku", "part", "partnumber", "part_number":
					if propPartSKU == "" {
						propPartSKU = pv
					}
				}
			}
		}
	}

	if ld.sku == "" {
		ld.sku = wave2dRetailFirstNonEmpty(ld.partNumber, ld.mpn, propPartSKU)
	}

	if propFit.isPopulated() {
		if len(fitments) == 0 {
			fitments = append(fitments, propFit)
		} else {
			if fitments[0].Year == "" {
				fitments[0].Year = propFit.Year
			}
			if fitments[0].Make == "" {
				fitments[0].Make = propFit.Make
			}
			if fitments[0].Model == "" {
				fitments[0].Model = propFit.Model
			}
			if fitments[0].Engine == "" {
				fitments[0].Engine = propFit.Engine
			} else if propFit.Engine != "" && !strings.EqualFold(fitments[0].Engine, propFit.Engine) {
				fitments = append(fitments, propFit)
			}
			if fitments[0].Submodel == "" {
				fitments[0].Submodel = propFit.Submodel
			}
		}
	}

	// HTML fitment table augmentation / fallback
	var tableFitments []wave2dRetailVehicleFitment
	for _, sel := range []string{"section.fitment-table table", "table.fitment", "#fitment table", "table"} {
		tbl := doc.First(sel)
		if tbl == nil {
			continue
		}
		rows := tbl.TableRows()
		if len(rows) < 2 {
			continue
		}
		yearCol, makeCol, modelCol, engCol := -1, -1, -1, -1
		for idx, h := range rows[0] {
			lh := strings.ToLower(strings.TrimSpace(h))
			switch {
			case lh == "year" || strings.Contains(lh, "year"):
				yearCol = idx
			case lh == "make" || strings.Contains(lh, "make"):
				makeCol = idx
			case lh == "model" && !strings.Contains(lh, "sub"):
				modelCol = idx
			case lh == "engine" || strings.Contains(lh, "engine"):
				engCol = idx
			}
		}
		if yearCol < 0 && makeCol < 0 && modelCol < 0 {
			continue
		}
		for _, r := range rows[1:] {
			if len(tableFitments) >= wave2dRetailMaxRecords-1 {
				break
			}
			var tf wave2dRetailVehicleFitment
			if yearCol >= 0 && yearCol < len(r) && wave2dRetailRxYear4.MatchString(strings.TrimSpace(r[yearCol])) {
				tf.Year = strings.TrimSpace(r[yearCol])
			}
			if makeCol >= 0 && makeCol < len(r) {
				tf.Make = SanitizeSchemaPlainField(r[makeCol], 80)
			}
			if modelCol >= 0 && modelCol < len(r) {
				tf.Model = SanitizeSchemaPlainField(r[modelCol], 80)
			}
			if engCol >= 0 && engCol < len(r) {
				tf.Engine = SanitizeSchemaPlainField(r[engCol], 120)
			}
			if tf.isPopulated() {
				tableFitments = append(tableFitments, tf)
			}
		}
		if len(tableFitments) > 0 {
			break
		}
	}

	if len(fitments) == 0 && len(tableFitments) > 0 {
		fitments = tableFitments
	} else if len(fitments) > 0 && len(tableFitments) > 0 {
		seenFit := make(map[string]bool)
		for _, f := range fitments {
			seenFit[strings.ToLower(f.Year+"|"+f.Make+"|"+f.Model+"|"+f.Engine)] = true
		}
		for _, tf := range tableFitments {
			key := strings.ToLower(tf.Year + "|" + tf.Make + "|" + tf.Model + "|" + tf.Engine)
			if !seenFit[key] && len(fitments) < wave2dRetailMaxRecords-1 {
				seenFit[key] = true
				fitments = append(fitments, tf)
			}
		}
	}

	if !ld.found && len(fitments) == 0 {
		return nil
	}
	if !ld.found {
		title := wave2dRetailFirstNonEmpty(
			SanitizeSchemaPlainField(doc.Text("h1"), 240),
			SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "og:title"), 240),
			SanitizeSchemaPlainField(doc.Text("title"), 240),
		)
		if title == "" || waveCommonIsNegativeTitle(title, &wave2dRetailNegShellOpts.Title) || waveCommonIsGenericTitle(title, &wave2dRetailNegShellOpts.Title) {
			return nil
		}
		ld.found = true
		ld.name = title
		ld.description = SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "description"), 800)
	}

	var fitRecs []map[string]any
	var fitRows [][]string
	for _, f := range fitments {
		if len(fitRecs) < wave2dRetailMaxRecords-1 {
			fr := f.toMap()
			fr["type"] = "fitment"
			if ld.sku != "" {
				fr["sku"] = ld.sku
			}
			fitRecs = append(fitRecs, fr)
		}
		fitRows = append(fitRows, []string{
			wave2dRetailFirstNonEmpty(f.Year, "-"),
			wave2dRetailFirstNonEmpty(f.Make, "-"),
			wave2dRetailFirstNonEmpty(f.Model, "-"),
			wave2dRetailFirstNonEmpty(f.Engine, "-"),
		})
	}

	res := wave2dRetailBuildProductResult("auto-parts-fitment", extractorID, ctx.baseURL, ld, nil, fitRecs, nil)
	if len(fitments) > 0 && len(res.Records) > 0 {
		res.Records[0]["fitment"] = fitments[0].toMap()
		if ld.partNumber != "" {
			res.Records[0]["partNumber"] = ld.partNumber
		}
		res.Markdown += "\n\n## Vehicle Fitment\n\n" + formatDeclarativeGFMTable(
			[]string{"Year", "Make", "Model", "Engine"},
			fitRows,
		)
	}
	return res
}

// ── #142 Hardware & Farm Specs HTML Mode ──────────────────────────────────────────────────────────

func wave2dRetailExtractHarborFreightApolloLD(rawHTML string) wave2dRetailProductLD {
	var out wave2dRetailProductLD
	if indexFoldASCIIExtract(rawHTML, "__apollo_state__") < 0 {
		return out
	}
	scripts := extractLinearScriptByPredDeclHTML(rawHTML, nil, 1024*1024)
	for _, sc := range scripts {
		idx := indexFoldASCIIExtract(sc, "__apollo_state__")
		if idx < 0 {
			continue
		}
		rawJSON, _, ok := ExtractBalancedJSONAt(sc, idx+len("__APOLLO_STATE__"), 1_000_000)
		if !ok || rawJSON == "" {
			continue
		}
		parsed, okP := decodeJSONWithNumbers([]byte(rawJSON))
		if !okP {
			continue
		}
		stateMap, okM := parsed.(map[string]any)
		if !okM {
			continue
		}
		for k, v := range stateMap {
			if !strings.HasPrefix(k, "SimpleProduct:") && !strings.HasPrefix(k, "ConfigurableProduct:") {
				continue
			}
			pm, okPM := v.(map[string]any)
			if !okPM {
				continue
			}
			name := wave2dRetailPlain(pm["name"], 240)
			if name == "" || waveCommonIsNegativeTitle(name, &wave2dRetailNegShellOpts.Title) {
				continue
			}
			out.found = true
			out.name = name
			out.sku = wave2dRetailPlain(pm["sku"], 64)
			out.description = wave2dRetailPlain(pm["short_description"], 800)
			if out.description == "" {
				out.description = wave2dRetailPlain(pm["description"], 800)
			}
			if pr, okPR := pm["price_range"].(map[string]any); okPR {
				if mp, okMP := pr["minimum_price"].(map[string]any); okMP {
					if fp, okFP := mp["final_price"].(map[string]any); okFP {
						cur := wave2dRetailNormalizeCurrency(fp["currency"], "USD")
						out.price, out.currency = wave2dRetailFormatPrice(fp["value"], cur)
					}
				}
			}
			if out.price == "" {
				out.price, out.currency = wave2dRetailFormatPrice(pm["price"], "USD")
			}
			if g := NormalizeStrictGTIN(jsonScalarToString(pm["upc"])); g != "" {
				out.gtin = g
			}
			out.brand = wave2dRetailPlain(pm["brand"], 120)
			return out
		}
	}
	return out
}

// wave2dRetailHarborFreightSpecRows reads Harbor Freight's own specification list: the `#productSpecificationsWrap`
// <dl> (DOM order, original label case), else the Product JSON-LD `additionalProperty` PropertyValue list. Product
// pages also embed a "tale of the tape" HERCULES-vs-competitor comparison <table>, which is never this product's spec
// sheet, so the generic first-<table> fallback is only used when no such comparison table is present.
func wave2dRetailHarborFreightSpecRows(doc *HTMLDoc, ld wave2dRetailProductLD) ([][]string, []map[string]any) {
	var specRows [][]string
	var specRecs []map[string]any
	seen := make(map[string]bool)
	addSpec := func(k, v string) {
		k = SanitizeSchemaPlainField(k, 100)
		v = SanitizeSchemaPlainField(v, 400)
		if k == "" || v == "" || len(k) > 80 {
			return
		}
		lk := strings.ToLower(k)
		// The "CA Residents" row is a Prop 65 warning link, not a specification.
		if seen[lk] || lk == "ca residents" || strings.Contains(strings.ToLower(v), "prop 65") {
			return
		}
		seen[lk] = true
		specRows = append(specRows, []string{k, v})
		if len(specRecs) < wave2dRetailMaxRecords-1 {
			specRecs = append(specRecs, map[string]any{"type": "spec", "name": k, "value": v})
		}
	}

	dts := doc.Select("#productSpecificationsWrap dt", 120)
	dds := doc.Select("#productSpecificationsWrap dd", 120)
	if len(dts) > 0 && len(dts) == len(dds) {
		for i := range dts {
			addSpec(dts[i].Text(), dds[i].Text())
		}
	}
	if len(specRows) == 0 && ld.raw != nil {
		if props, ok := ld.raw["additionalProperty"].([]any); ok {
			for i, p := range props {
				if i >= 120 {
					break
				}
				if pm, okP := p.(map[string]any); okP {
					addSpec(wave2dRetailPlain(pm["name"], 100), wave2dRetailPlain(pm["value"], 400))
				}
			}
		}
	}
	if len(specRows) == 0 && doc.First("table.tale-of-tape-table") == nil {
		return wave2dRetailExtractSpecRows(doc, false)
	}
	return specRows, specRecs
}

func wave2dRetailIsHarborFreightHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	return h == "harborfreight.com" || h == "www.harborfreight.com"
}

func wave2dRetailRunHardwareFarmSpecsHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	ld := wave2dRetailExtractProductLD(ctx.rawHTML)
	if !ld.found {
		// A retired/renamed product URL answers HTTP 200 with a site shell whose real 301 lives in
		// `__APOLLO_STATE__`; that shell is not this product and must not be formatted as one.
		if _, _, redirected := classify.ApolloRouteSoftRedirect(ctx.rawHTML); redirected {
			return nil
		}
		ld = wave2dRetailExtractHarborFreightApolloLD(ctx.rawHTML)
	}
	doc := ParseHTMLDoc(ctx.rawHTML, wave2dRetailMaxHTMLBytes)
	var specRows [][]string
	var specRecs []map[string]any
	if wave2dRetailIsHarborFreightHost(ctx.host) {
		specRows, specRecs = wave2dRetailHarborFreightSpecRows(doc, ld)
	} else {
		specRows, specRecs = wave2dRetailExtractSpecRows(doc, false)
	}
	if ld.found {
		return wave2dRetailBuildProductResult("hardware-farm-specs", extractorID, ctx.baseURL, ld, specRows, specRecs, nil)
	}
	if len(specRows) > 0 {
		title := wave2dRetailFirstNonEmpty(
			SanitizeSchemaPlainField(doc.Text("h1"), 240),
			SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "og:title"), 240),
			SanitizeSchemaPlainField(doc.Text("title"), 240),
		)
		if title == "" || waveCommonIsNegativeTitle(title, &wave2dRetailNegShellOpts.Title) || waveCommonIsGenericTitle(title, &wave2dRetailNegShellOpts.Title) {
			return nil
		}
		ld.found = true
		ld.name = title
		ld.description = SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "description"), 800)
		return wave2dRetailBuildProductResult("hardware-farm-specs", extractorID, ctx.baseURL, ld, specRows, specRecs, nil)
	}
	return wave2dRetailExtractWebPageFallbackHTML(ctx.rawHTML, ctx.baseURL, extractorID, "hardware-farm-specs")
}

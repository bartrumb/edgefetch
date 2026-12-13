package extract

import (
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
)

// Frozen copy of the Go formatters that DSL v2 batch 48 replaced (GTIN and equipment identity pages), for
// dsl_v2_batch48_parity_test.go only.
//
// Intended differences between this Go and the specs:
//   - Live pages read: upcitemdb (product line as title, trail category, store prices, other names, a barcode repeated
//     as model is dropped), icecat (attribute blocks, Dataset description, brochure), fccid.io (every details table,
//     frequencies, applicant), opengtindb (the entry inside the layout tables), gs1us.org (a comparison table is no
//     list of facts).
//   - Rows with an empty cell are left out; the Go printed "-". Column names lose their trailing colon.
//   - dl rows keep the page's order and letter case; the Go sorted lowercased names.
//   - Cloudflare's passive script and an empty app mount do not refuse a page that has the data. A bare "search" title,
//     a not-found heading and a small page with maintenance wording do.
//   - fccid.io: the card description is the page's own summary, not its first grant note.
const (
	b48FrozenWave3GTINMaxHTMLBytes = 2 * 1024 * 1024
	b48FrozenWave3GTINMaxJSONBytes = maxSiteJSONBytes
	b48FrozenWave3GTINMaxTextBytes = 2 * 1024 * 1024
	b48FrozenWave3GTINMaxRecords   = 25
	b48FrozenWave3GTINMaxLinks     = 25
)

var (
	b48FrozenWave3GTINTitleOpts = waveNegativeTitleOpts{
		ExtraNotFoundWordTokens: []string{"forbidden", "upc not found", "product not found", "chemical not found"},
		ExtraGenericTitles: []string{
			"search", "login", "log in", "signin", "sign in",
			"gs1us", "gs1 us", "icecat", "upcitemdb",
			"barcodelookup", "barcode lookup", "energystar", "energy star",
			"prop65", "prop 65",
		},
	}
	b48FrozenWave3GTINNegShellOpts = waveNegativeShellOpts{
		GateChallengePlatform: true,
		GateTurnstileBodyMaxB: 1, // challenge-platform in HardBodyMarkers, cf-turnstile not blocked
		SPAShellMaxBytes:      -1,
		URL: waveNegativeURLOpts{
			RejectPageNotFound: true,
			RejectError1:       true,
			RejectErrorAspx:    true,
			RejectLoginPaths:   true,
		},
		Title: b48FrozenWave3GTINTitleOpts,
		HardBodyMarkers: []string{
			"/_incapsula_resource", "incapsula incident id",
			"cf-mitigated", "challenge-platform", "/_fs-ch-", "/__meb_verify",
			"barcode lookup security verification", "security check | fcc id",
			"enable javascript and cookies to continue", "__next_error__",
		},
		CustomCheck: func(mode, rawHTML, probeLower, urlLower, _ string, _ bool) bool {
			if mode == "fcc_id_html" && strings.Contains(urlLower, "/viewexhibitreport.cfm") {
				return true
			}
			if strings.Contains(probeLower, `name="robots"`) && strings.Contains(probeLower, "noindex") && strings.Contains(probeLower, "nofollow") {
				if wave3GTINVisibleBodyTextLen(rawHTML) < 40 {
					return true
				}
			}
			if strings.Contains(probeLower, "scheduled maintenance") ||
				strings.Contains(probeLower, "down for maintenance") ||
				strings.Contains(probeLower, "this site is undergoing maintenance") ||
				strings.Contains(probeLower, "temporarily unavailable") {
				if wave3GTINVisibleBodyTextLen(rawHTML) < 500 {
					return true
				}
			}
			if mode == "energy_star_html" && strings.Contains(probeLower, `id="main"`) && strings.Contains(probeLower, `data-basepath="/productfinder`) {
				if wave3GTINVisibleBodyTextLen(rawHTML) < 80 {
					return true
				}
			}
			hasHydration := strings.Contains(probeLower, "application/ld+json") || strings.Contains(probeLower, "__next_data__")
			if !hasHydration {
				isEmptyRoot := strings.Contains(probeLower, `<div id="root"></div>`) ||
					strings.Contains(probeLower, `<div id="__next"></div>`) ||
					strings.Contains(probeLower, `<div id="app"></div>`) ||
					strings.Contains(probeLower, `<app-root></app-root>`)
				if isEmptyRoot && wave3GTINVisibleBodyTextLen(rawHTML) < 80 {
					return true
				}
			}
			return false
		},
	}
	wave3GTINRxFCCIDHeading = newLazyRegexp(`(?i)\bFCC\s*ID\s*[:#]?\s*([A-Z0-9][A-Z0-9\-]{2,31})\b`)
)

func b48FrozenIsWave3GTINIdentityHTMLMode(mode string) bool {
	switch mode {
	case "gs1_us_html",
		"open_icecat_html",
		"upcitemdb_barcodelookup_html",
		"open_product_wikidata_html",
		"energy_star_html",
		"fcc_test_report_html",
		"fcc_id_html",
		"prop65_warnings_html":
		return true
	default:
		return false
	}
}

func b48FrozenWave3GTINDefaultExtractorID(mode string) string {
	switch mode {
	case "gs1_us_html", "gs1_us_json":
		return "gs1-us-datahub"
	case "open_icecat_html", "open_icecat_json":
		return "open-icecat"
	case "upcitemdb_barcodelookup_html", "upcitemdb_json", "barcodelookup_json":
		return "upcitemdb-barcodelookup"
	case "open_product_wikidata_html", "wikidata_gtin_sparql_json", "opengtindb_text":
		return "open-product-wikidata-gtin"
	case "energy_star_html":
		return "energy-star"
	case "fcc_test_report_html", "fcc_test_report_json":
		return "fcc-test-report"
	case "fcc_id_html":
		return "fcc-id"
	default:
		return ""
	}
}

func b48FrozenWave3GTINIdentityRunHTML(mode, rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	if !b48FrozenIsWave3GTINIdentityHTMLMode(mode) || len(rawHTML) == 0 || strings.IndexByte(rawHTML, '<') < 0 || strings.IndexByte(rawHTML, '>') < 0 {
		return nil
	}
	if len(rawHTML) > b48FrozenWave3GTINMaxHTMLBytes {
		rawHTML = truncateUTF8SafeFullDocGo(rawHTML, b48FrozenWave3GTINMaxHTMLBytes)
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

	// Cheap byte prefilter BEFORE negative-shell checks or DOM parsing.
	if !b48FrozenWave3GTINMatchesModePrefilter(mode, probeLower, urlLower) {
		return nil
	}
	if waveCommonHasNegativeShell(mode, rawHTML, probeLower, urlLower, &b48FrozenWave3GTINNegShellOpts) {
		return nil
	}
	if extractorID == "" {
		extractorID = b48FrozenWave3GTINDefaultExtractorID(mode)
	}

	var res *DeclarativePostFetchResult
	switch mode {
	case "gs1_us_html":
		res = wave3GTINExtractGS1USHTML(rawHTML, baseURL, extractorID)
	case "open_icecat_html":
		res = wave3GTINExtractOpenIcecatHTML(rawHTML, baseURL, extractorID)
	case "upcitemdb_barcodelookup_html":
		res = wave3GTINExtractUPCItemDBBarcodeLookupHTML(rawHTML, baseURL, extractorID)
	case "open_product_wikidata_html":
		res = wave3GTINExtractOpenProductWikidataHTML(rawHTML, baseURL, extractorID)
	case "energy_star_html":
		res = wave3GTINExtractEnergyStarHTML(rawHTML, probeLower, baseURL, extractorID)
	case "fcc_test_report_html":
		res = wave3GTINExtractFCCTestReportHTML(rawHTML, probeLower, baseURL, extractorID)
	case "fcc_id_html":
		res = wave3GTINExtractFCCIDHTML(rawHTML, baseURL, extractorID)
	}
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return nil
	}
	return b48FrozenWave3GTINFinalizePostFetch(res)
}

func b48FrozenWave3GTINMatchesModePrefilter(mode, probeLower, urlLower string) bool {
	switch mode {
	case "gs1_us_html":
		return strings.Contains(urlLower, "gs1us.org") ||
			strings.Contains(urlLower, "gs1.org") ||
			strings.Contains(probeLower, "gs1") ||
			strings.Contains(probeLower, "gepir") ||
			strings.Contains(probeLower, "gtin") ||
			strings.Contains(probeLower, "company prefix")
	case "open_icecat_html":
		return strings.Contains(urlLower, "icecat.biz") ||
			strings.Contains(urlLower, "icecat.us") ||
			strings.Contains(probeLower, "icecat") ||
			strings.Contains(probeLower, "__next_data__") ||
			strings.Contains(probeLower, "application/ld+json")
	case "upcitemdb_barcodelookup_html":
		return strings.Contains(urlLower, "upcitemdb.com") ||
			strings.Contains(urlLower, "barcodelookup.com") ||
			strings.Contains(probeLower, "upcitemdb") ||
			strings.Contains(probeLower, "barcodelookup") ||
			strings.Contains(probeLower, "detail-list") ||
			strings.Contains(probeLower, "upc-a:")
	case "open_product_wikidata_html":
		return strings.Contains(urlLower, "opengtindb.org") ||
			strings.Contains(urlLower, "wikidata.org") ||
			strings.Contains(probeLower, "opengtindb") ||
			strings.Contains(probeLower, "wikidata") ||
			strings.Contains(probeLower, "gtin")
	case "energy_star_html":
		return strings.Contains(urlLower, "energystar.gov") ||
			strings.Contains(probeLower, "energystar") ||
			strings.Contains(probeLower, "energy star") ||
			strings.Contains(probeLower, "productfinder")
	case "fcc_test_report_html":
		return strings.Contains(urlLower, "apps.fcc.gov") ||
			strings.Contains(probeLower, "oetcf") ||
			strings.Contains(probeLower, "equipment authorization") ||
			strings.Contains(probeLower, "viewexhibitreport") ||
			strings.Contains(probeLower, "fcc id") ||
			strings.Contains(probeLower, "fcc_id")
	case "fcc_id_html":
		return strings.Contains(urlLower, "fccid.io") ||
			strings.Contains(probeLower, "fcc id") ||
			strings.Contains(probeLower, "fccid.io") ||
			strings.Contains(probeLower, "grantee")
	default:
		return false
	}
}

func wave3GTINValidStrict(raw string) string {
	return NormalizeStrictGTIN(raw)
}

func wave3GTINValidStrictFormatted(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || len(s) > 32 {
		return ""
	}
	var digits strings.Builder
	digits.Grow(16)
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= '0' && c <= '9' {
			digits.WriteByte(c)
		} else if c != ' ' && c != '-' {
			return ""
		}
	}
	return NormalizeStrictGTIN(digits.String())
}

func wave3GTINStringVal(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return strings.TrimSpace(t)
	case json.Number:
		return t.String()
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	case int:
		return strconv.Itoa(t)
	case int64:
		return strconv.FormatInt(t, 10)
	case bool:
		if t {
			return "true"
		}
		return "false"
	default:
		return ""
	}
}

func wave3GTINFloatVal(v any) (float64, bool) {
	switch t := v.(type) {
	case json.Number:
		f, err := t.Float64()
		return f, err == nil
	case float64:
		return t, true
	case int:
		return float64(t), true
	case int64:
		return float64(t), true
	case string:
		s := strings.TrimSpace(strings.ReplaceAll(t, ",", ""))
		s = strings.TrimPrefix(s, "$")
		if s == "" {
			return 0, false
		}
		f, err := strconv.ParseFloat(s, 64)
		return f, err == nil
	default:
		return 0, false
	}
}

func wave3GTINPlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(waveCommonCleanText(wave3GTINStringVal(v)), maxLen)
}

func b48FrozenWave3GTINFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func wave3GTINNestedMap(obj map[string]any, keys ...string) map[string]any {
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

func wave3GTINAddLink(links *[]string, seen map[string]bool, raw, base string) {
	if len(*links) >= b48FrozenWave3GTINMaxLinks {
		return
	}
	u := SanitizeSchemaHTTPSURL(raw, base)
	if u != "" && !seen[u] {
		seen[u] = true
		*links = append(*links, u)
	}
}

func b48FrozenWave3GTINFinalizePostFetch(res *DeclarativePostFetchResult) *DeclarativePostFetchResult {
	if res == nil {
		return nil
	}
	res.Title = SanitizeSchemaPlainField(res.Title, 240)
	res.Description = SanitizeSchemaPlainField(res.Description, 600)
	res.Author = SanitizeSchemaPlainField(res.Author, 160)
	res.PublishedTime = SanitizeSchemaPlainField(res.PublishedTime, 64)
	if len(res.Records) > b48FrozenWave3GTINMaxRecords {
		res.Records = res.Records[:b48FrozenWave3GTINMaxRecords]
	}
	if len(res.Links) > b48FrozenWave3GTINMaxLinks {
		res.Links = res.Links[:b48FrozenWave3GTINMaxLinks]
	}
	return sanitizePostFetchResultDeclHTML(res)
}

func wave3GTINExtractQueryParam(origURL string, keys ...string) string {
	u, err := url.Parse(origURL)
	if err != nil {
		return ""
	}
	q := u.Query()
	for qk, qvals := range q {
		for _, k := range keys {
			if strings.EqualFold(qk, k) && len(qvals) > 0 {
				return strings.TrimSpace(qvals[0])
			}
		}
	}
	return ""
}

func wave3GTINCollectStrictGTINs(vals ...any) []string {
	seen := make(map[string]bool)
	var out []string
	add := func(raw string) {
		g := wave3GTINValidStrictFormatted(raw)
		if g != "" && !seen[g] {
			seen[g] = true
			out = append(out, g)
		}
	}
	for _, v := range vals {
		switch t := v.(type) {
		case string:
			add(t)
		case json.Number:
			add(t.String())
		case []any:
			for _, el := range t {
				add(wave3GTINStringVal(el))
			}
		case []string:
			for _, el := range t {
				add(el)
			}
		}
	}
	return out
}

func wave3GTINExtractGS1USHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, b48FrozenWave3GTINMaxHTMLBytes)
	title := waveCommonExtractDocTitle(doc, rawHTML, &b48FrozenWave3GTINTitleOpts, true, false)
	if title == "" {
		return nil
	}
	desc := waveCommonExtractMetaDesc(rawHTML)

	kv := make(map[string]string)
	var kvOrder []string
	addKV := func(k, v string) {
		ck := SanitizeSchemaPlainField(k, 80)
		cv := SanitizeSchemaPlainField(v, 240)
		if ck == "" || cv == "" {
			return
		}
		lk := strings.ToLower(ck)
		if _, exists := kv[lk]; !exists {
			kv[lk] = cv
			kvOrder = append(kvOrder, ck)
		}
	}

	var gtin string
	if doc != nil {
		dl := doc.DLMap("dl")
		dlKeys := make([]string, 0, len(dl))
		for k := range dl {
			dlKeys = append(dlKeys, k)
		}
		sort.Strings(dlKeys)
		for _, k := range dlKeys {
			v := dl[k]
			if strings.Contains(k, "gtin") || strings.Contains(k, "upc") || strings.Contains(k, "ean") {
				if g := wave3GTINValidStrictFormatted(v); g != "" {
					if gtin == "" {
						gtin = g
					}
					addKV(k, g)
				}
				continue
			}
			addKV(k, v)
		}
		for _, row := range doc.TableRows("table") {
			if len(row) >= 2 {
				lk := strings.ToLower(row[0])
				if strings.Contains(lk, "gtin") || strings.Contains(lk, "upc") || strings.Contains(lk, "ean") {
					if g := wave3GTINValidStrictFormatted(row[1]); g != "" {
						if gtin == "" {
							gtin = g
						}
						addKV(row[0], g)
					}
					continue
				}
				addKV(row[0], row[1])
			}
		}
	}

	var paras []string
	if doc != nil {
		for _, pNode := range doc.Select("main p, article p, .cmp-text p, .text p", 8) {
			pt := SanitizeSchemaPlainField(strings.TrimSpace(waveCommonCollapseSpace(pNode.Text())), 500)
			if len(pt) >= 24 {
				paras = append(paras, pt)
			}
		}
	}
	if len(paras) == 0 && len(kvOrder) == 0 && desc == "" {
		return nil
	}

	rec := map[string]any{"title": title}
	if gtin != "" {
		rec["gtin"] = gtin
	}
	var bullets []string
	if gtin != "" {
		bullets = append(bullets, "- **GTIN**: `"+gtin+"`")
	}
	for _, k := range kvOrder {
		v := kv[strings.ToLower(k)]
		bullets = append(bullets, fmt.Sprintf("- **%s**: %s", escapeDeclMarkdownBrackets(k), escapeDeclMarkdownBrackets(v)))
		if len(bullets) >= 12 {
			break
		}
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if len(paras) > 0 {
		blocks = append(blocks, "## Overview\n\n"+escapeDeclPlainTextPreservingNewlines(strings.Join(paras, "\n\n")))
	} else if desc != "" {
		blocks = append(blocks, "## Overview\n\n"+escapeDeclMarkdownBlock(desc))
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: b48FrozenWave3GTINFirstNonEmpty(desc, sliceRunesMax(strings.Join(paras, " "), 260)),
		Markdown:    strings.Join(blocks, "\n\n"),
		Records:     []map[string]any{rec},
	}
}

func wave3GTINExtractOpenIcecatHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	ldObjs := extractJSONLDObjectsDeclHTML(rawHTML, 16)
	var prod map[string]any
	for _, o := range ldObjs {
		if t, _ := o["@type"].(string); strings.EqualFold(t, "Product") {
			prod = o
			break
		}
	}
	doc := ParseHTMLDoc(rawHTML, b48FrozenWave3GTINMaxHTMLBytes)
	title := waveCommonExtractDocTitle(doc, rawHTML, &b48FrozenWave3GTINTitleOpts, true, false)
	if prod != nil {
		if n := wave3GTINPlain(prod["name"], 240); n != "" {
			title = n
		}
	}
	if title == "" {
		return nil
	}

	var gtin, brand, mpn, desc string
	if prod != nil {
		gtins := wave3GTINCollectStrictGTINs(prod["gtin14"], prod["gtin13"], prod["gtin12"], prod["gtin8"], prod["gtin"])
		if len(gtins) > 0 {
			gtin = gtins[0]
		}
		if bm, ok := prod["brand"].(map[string]any); ok {
			brand = wave3GTINPlain(bm["name"], 120)
		} else {
			brand = wave3GTINPlain(prod["brand"], 120)
		}
		mpn = wave3GTINPlain(prod["mpn"], 120)
		desc = wave3GTINPlain(prod["description"], 1200)
	}
	if desc == "" {
		desc = waveCommonExtractMetaDesc(rawHTML)
	}

	var rows [][]string
	if doc != nil {
		for _, r := range doc.TableRows("table") {
			if len(r) >= 2 {
				if gtin == "" && (strings.Contains(strings.ToLower(r[0]), "gtin") || strings.Contains(strings.ToLower(r[0]), "ean") || strings.Contains(strings.ToLower(r[0]), "upc")) {
					gtin = wave3GTINValidStrictFormatted(r[1])
				}
				rows = append(rows, []string{
					escapeDeclMarkdownBrackets(SanitizeSchemaPlainField(r[0], 100)),
					escapeDeclMarkdownBrackets(SanitizeSchemaPlainField(r[1], 180)),
				})
				if len(rows) >= 25 {
					break
				}
			}
		}
	}
	if prod == nil && len(rows) == 0 && desc == "" {
		return nil
	}

	rec := map[string]any{"title": title}
	var bullets []string
	if gtin != "" {
		rec["gtin"] = gtin
		bullets = append(bullets, "- **GTIN**: `"+gtin+"`")
	}
	if brand != "" {
		rec["brand"] = brand
		bullets = append(bullets, "- **Brand**: "+escapeDeclMarkdownBrackets(brand))
	}
	if mpn != "" {
		rec["mpn"] = mpn
		bullets = append(bullets, "- **MPN**: `"+sanitizeDeclInlineCodeVal(mpn)+"`")
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if desc != "" {
		blocks = append(blocks, "## Description\n\n"+escapeDeclMarkdownBlock(desc))
	}
	if len(rows) > 0 {
		blocks = append(blocks, "## Datasheet\n\n"+formatDeclarativeGFMTable([]string{"Attribute", "Value"}, rows))
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: sliceRunesMax(desc, 260),
		Author:      brand,
		Markdown:    strings.Join(blocks, "\n\n"),
		Records:     []map[string]any{rec},
	}
}

func wave3GTINExtractUPCItemDBBarcodeLookupHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, b48FrozenWave3GTINMaxHTMLBytes)
	title := waveCommonExtractDocTitle(doc, rawHTML, &b48FrozenWave3GTINTitleOpts, true, false)
	if title == "" {
		return nil
	}

	var gtin, brand, model, category string
	var detailRows [][]string
	if doc != nil {
		for _, row := range doc.TableRows("table.detail-list, table") {
			if len(row) < 2 {
				continue
			}
			label := strings.TrimSuffix(SanitizeSchemaPlainField(row[0], 80), ":")
			val := SanitizeSchemaPlainField(row[1], 180)
			if label == "" || val == "" {
				continue
			}
			ll := strings.ToLower(label)
			if strings.Contains(ll, "upc") || strings.Contains(ll, "ean") || strings.Contains(ll, "gtin") {
				if g := wave3GTINValidStrictFormatted(val); g != "" {
					if gtin == "" {
						gtin = g
					}
					detailRows = append(detailRows, []string{escapeDeclMarkdownBrackets(label), g})
				}
				continue
			}
			if strings.Contains(ll, "brand") && brand == "" {
				brand = val
			}
			if strings.Contains(ll, "model") && model == "" {
				model = val
			}
			if strings.Contains(ll, "category") && category == "" {
				category = val
			}
			detailRows = append(detailRows, []string{escapeDeclMarkdownBrackets(label), escapeDeclMarkdownBrackets(val)})
			if len(detailRows) >= 20 {
				break
			}
		}
	}
	desc := waveCommonExtractMetaDesc(rawHTML)
	if len(detailRows) == 0 && gtin == "" && desc == "" {
		return nil
	}

	rec := map[string]any{"title": title}
	var bullets []string
	if gtin != "" {
		rec["gtin"] = gtin
		bullets = append(bullets, "- **GTIN**: `"+gtin+"`")
	}
	if brand != "" {
		rec["brand"] = brand
		bullets = append(bullets, "- **Brand**: "+escapeDeclMarkdownBrackets(brand))
	}
	if model != "" {
		rec["model"] = model
		bullets = append(bullets, "- **Model**: "+escapeDeclMarkdownBrackets(model))
	}
	if category != "" {
		rec["category"] = category
		bullets = append(bullets, "- **Category**: "+escapeDeclMarkdownBrackets(category))
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if len(detailRows) > 0 {
		blocks = append(blocks, "## Product Details\n\n"+formatDeclarativeGFMTable([]string{"Field", "Value"}, detailRows))
	} else if desc != "" {
		blocks = append(blocks, "## Description\n\n"+escapeDeclMarkdownBlock(desc))
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: sliceRunesMax(desc, 260),
		Author:      brand,
		Markdown:    strings.Join(blocks, "\n\n"),
		Records:     []map[string]any{rec},
	}
}

func wave3GTINExtractOpenProductWikidataHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, b48FrozenWave3GTINMaxHTMLBytes)
	title := waveCommonExtractDocTitle(doc, rawHTML, &b48FrozenWave3GTINTitleOpts, true, false)
	if title == "" {
		return nil
	}
	var rows [][]string
	var gtin string
	if doc != nil {
		for _, r := range doc.TableRows("table") {
			if len(r) >= 2 {
				k := SanitizeSchemaPlainField(r[0], 80)
				v := SanitizeSchemaPlainField(r[1], 180)
				lk := strings.ToLower(k)
				if strings.Contains(lk, "gtin") || strings.Contains(lk, "ean") || strings.Contains(lk, "upc") {
					if g := wave3GTINValidStrictFormatted(v); g != "" {
						if gtin == "" {
							gtin = g
						}
						rows = append(rows, []string{escapeDeclMarkdownBrackets(k), g})
					}
					continue
				}
				if k != "" && v != "" {
					rows = append(rows, []string{escapeDeclMarkdownBrackets(k), escapeDeclMarkdownBrackets(v)})
				}
				if len(rows) >= 20 {
					break
				}
			}
		}
	}
	desc := waveCommonExtractMetaDesc(rawHTML)
	if len(rows) == 0 && desc == "" {
		return nil
	}
	rec := map[string]any{"title": title}
	if gtin != "" {
		rec["gtin"] = gtin
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if gtin != "" {
		blocks = append(blocks, "- **GTIN**: `"+gtin+"`")
	}
	if len(rows) > 0 {
		blocks = append(blocks, "## Attributes\n\n"+formatDeclarativeGFMTable([]string{"Field", "Value"}, rows))
	} else if desc != "" {
		blocks = append(blocks, "## Overview\n\n"+escapeDeclMarkdownBlock(desc))
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: sliceRunesMax(desc, 260),
		Markdown:    strings.Join(blocks, "\n\n"),
		Records:     []map[string]any{rec},
	}
}

func wave3GTINExtractEnergyStarHTML(rawHTML, probeLower, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, b48FrozenWave3GTINMaxHTMLBytes)
	title := waveCommonExtractDocTitle(doc, rawHTML, &b48FrozenWave3GTINTitleOpts, true, false)
	if title == "" {
		return nil
	}
	desc := waveCommonExtractMetaDesc(rawHTML)

	var kvRows [][]string
	if doc != nil {
		dl := doc.DLMap("dl")
		dlKeys := make([]string, 0, len(dl))
		for k := range dl {
			dlKeys = append(dlKeys, k)
		}
		sort.Strings(dlKeys)
		for _, k := range dlKeys {
			kvRows = append(kvRows, []string{
				escapeDeclMarkdownBrackets(SanitizeSchemaPlainField(k, 80)),
				escapeDeclMarkdownBrackets(SanitizeSchemaPlainField(dl[k], 180)),
			})
			if len(kvRows) >= 20 {
				break
			}
		}
		for _, r := range doc.TableRows("table") {
			if len(r) >= 2 {
				kvRows = append(kvRows, []string{
					escapeDeclMarkdownBrackets(SanitizeSchemaPlainField(r[0], 80)),
					escapeDeclMarkdownBrackets(SanitizeSchemaPlainField(r[1], 180)),
				})
				if len(kvRows) >= 25 {
					break
				}
			}
		}
	}
	var paras []string
	if doc != nil {
		for _, pNode := range doc.Select("main p, article p", 8) {
			pt := SanitizeSchemaPlainField(strings.TrimSpace(waveCommonCollapseSpace(pNode.Text())), 500)
			if len(pt) >= 24 {
				paras = append(paras, pt)
			}
		}
	}
	if len(kvRows) == 0 && len(paras) == 0 {
		return nil
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(kvRows) > 0 {
		blocks = append(blocks, "## Certified Specifications\n\n"+formatDeclarativeGFMTable([]string{"Attribute", "Value"}, kvRows))
	}
	if len(paras) > 0 {
		blocks = append(blocks, "## Summary\n\n"+escapeDeclPlainTextPreservingNewlines(strings.Join(paras, "\n\n")))
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: b48FrozenWave3GTINFirstNonEmpty(desc, sliceRunesMax(strings.Join(paras, " "), 260)),
		Markdown:    strings.Join(blocks, "\n\n"),
		Records:     []map[string]any{{"title": title}},
	}
}

func wave3GTINIsFCCExhibitLink(href, label string) bool {
	lh := strings.ToLower(href)
	ll := strings.ToLower(label)
	if strings.Contains(lh, "/viewexhibitreport.cfm") || strings.Contains(lh, "subscribe.php") || strings.Contains(lh, "/frequency") {
		return false
	}
	if strings.HasSuffix(lh, ".pdf") || strings.Contains(lh, ".pdf?") {
		return true
	}
	for _, kw := range []string{"test-report", "test report", "rf-exposure", "rf exposure", "user-manual", "user manual", "internal-photos", "external-photos", "block-diagram", "schematics", "exhibit", "eas/reports/getapplication"} {
		if strings.Contains(lh, kw) || strings.Contains(ll, kw) {
			return true
		}
	}
	return false
}

func wave3GTINExtractFCCTestReportHTML(rawHTML, probeLower, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, b48FrozenWave3GTINMaxHTMLBytes)
	title := waveCommonExtractDocTitle(doc, rawHTML, &b48FrozenWave3GTINTitleOpts, true, false)
	if title == "" {
		return nil
	}

	var tableRows [][]string
	if doc != nil {
		for _, r := range doc.TableRows("table") {
			if len(r) >= 2 {
				k := SanitizeSchemaPlainField(r[0], 90)
				v := SanitizeSchemaPlainField(r[1], 180)
				if k != "" && v != "" {
					tableRows = append(tableRows, []string{escapeDeclMarkdownBrackets(k), escapeDeclMarkdownBrackets(v)})
				}
				if len(tableRows) >= 25 {
					break
				}
			}
		}
	}

	var exhibitRows [][]string
	var links []string
	seenLinks := make(map[string]bool)
	for _, a := range waveCommonExtractAnchors(rawHTML, 250) {
		rawHref := strings.TrimSpace(a[0])
		label := SanitizeSchemaPlainField(waveCommonCleanText(a[1]), 140)
		if !wave3GTINIsFCCExhibitLink(rawHref, label) {
			continue
		}
		abs := SanitizeSchemaHTTPSURL(rawHref, baseURL)
		if abs == "" {
			continue
		}
		if !seenLinks[abs] && len(links) < b48FrozenWave3GTINMaxLinks {
			seenLinks[abs] = true
			links = append(links, abs)
			exhibitRows = append(exhibitRows, []string{escapeDeclMarkdownBrackets(b48FrozenWave3GTINFirstNonEmpty(label, "Exhibit")), abs})
		}
	}

	// Reject bare empty search form shells (e.g. GenericSearch.cfm without grant/exhibit data)
	if len(tableRows) == 0 && len(exhibitRows) == 0 {
		return nil
	}

	fccID := wave3GTINExtractQueryParam(baseURL, "fcc_id", "fccId")
	if fccID == "" {
		if m := wave3GTINRxFCCIDHeading.FindStringSubmatch(title); len(m) >= 2 {
			fccID = m[1]
		}
	}

	rec := map[string]any{"title": title}
	if fccID != "" {
		rec["fccId"] = fccID
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if fccID != "" {
		blocks = append(blocks, "- **FCC ID**: `"+sanitizeDeclInlineCodeVal(fccID)+"`")
	}
	if len(tableRows) > 0 {
		blocks = append(blocks, "## Equipment Authorization Details\n\n"+formatDeclarativeGFMTable([]string{"Field", "Value"}, tableRows))
	}
	if len(exhibitRows) > 0 {
		blocks = append(blocks, "## Test Reports & Exhibits\n\n"+formatDeclarativeGFMTable([]string{"Exhibit", "URL"}, exhibitRows))
	}

	return &DeclarativePostFetchResult{
		ExtractorID:  extractorID,
		Title:        title,
		Markdown:     strings.Join(blocks, "\n\n"),
		Links:        links,
		ReplaceLinks: true,
		Records:      []map[string]any{rec},
	}
}

func wave3GTINExtractFCCIDHTML(rawHTML, baseURL, extractorID string) *DeclarativePostFetchResult {
	doc := ParseHTMLDoc(rawHTML, b48FrozenWave3GTINMaxHTMLBytes)
	title := waveCommonExtractDocTitle(doc, rawHTML, &b48FrozenWave3GTINTitleOpts, true, false)
	if title == "" {
		return nil
	}

	fccID := ""
	if u, err := url.Parse(baseURL); err == nil {
		segs := splitNonEmptyEscapedSegments(u.EscapedPath())
		if len(segs) > 0 {
			cand, errUnesc := url.PathUnescape(segs[0])
			if errUnesc == nil && cand != "" && !strings.EqualFold(cand, "ViewExhibitReport.cfm") {
				fccID = SanitizeSchemaPlainField(cand, 64)
			}
		}
	}
	if fccID == "" {
		if m := wave3GTINRxFCCIDHeading.FindStringSubmatch(title); len(m) >= 2 {
			fccID = m[1]
		}
	}

	var paras []string
	var tableRows [][]string
	if doc != nil {
		for _, pNode := range doc.Select("main p, article p", 6) {
			pt := SanitizeSchemaPlainField(strings.TrimSpace(waveCommonCollapseSpace(pNode.Text())), 400)
			if len(pt) >= 12 {
				paras = append(paras, pt)
			}
		}
		for _, r := range doc.TableRows("table") {
			if len(r) >= 2 {
				k := SanitizeSchemaPlainField(r[0], 90)
				v := SanitizeSchemaPlainField(r[1], 180)
				if k != "" && v != "" {
					tableRows = append(tableRows, []string{escapeDeclMarkdownBrackets(k), escapeDeclMarkdownBrackets(v)})
				}
				if len(tableRows) >= 25 {
					break
				}
			}
		}
	}

	var exhibitRows [][]string
	var links []string
	seenLinks := make(map[string]bool)
	for _, a := range waveCommonExtractAnchors(rawHTML, 300) {
		rawHref := strings.TrimSpace(a[0])
		label := SanitizeSchemaPlainField(waveCommonCleanText(a[1]), 140)
		if !wave3GTINIsFCCExhibitLink(rawHref, label) {
			continue
		}
		abs := SanitizeSchemaHTTPSURL(rawHref, baseURL)
		if abs == "" {
			continue
		}
		if !seenLinks[abs] && len(links) < b48FrozenWave3GTINMaxLinks {
			seenLinks[abs] = true
			links = append(links, abs)
			exhibitRows = append(exhibitRows, []string{escapeDeclMarkdownBrackets(b48FrozenWave3GTINFirstNonEmpty(label, "Exhibit")), abs})
		}
	}

	rec := map[string]any{"title": title}
	if fccID != "" {
		rec["fccId"] = fccID
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if fccID != "" {
		blocks = append(blocks, "- **FCC ID**: `"+sanitizeDeclInlineCodeVal(fccID)+"`")
	}
	desc := ""
	if len(paras) > 0 {
		desc = sliceRunesMax(paras[0], 260)
		blocks = append(blocks, escapeDeclPlainTextPreservingNewlines(strings.Join(paras, "\n\n")))
	} else {
		desc = waveCommonExtractMetaDesc(rawHTML)
		if desc != "" {
			blocks = append(blocks, escapeDeclMarkdownBlock(desc))
		}
	}
	if len(tableRows) > 0 {
		blocks = append(blocks, "## Technical Specifications\n\n"+formatDeclarativeGFMTable([]string{"Parameter", "Value"}, tableRows))
	}
	if len(exhibitRows) > 0 {
		blocks = append(blocks, "## Exhibit & Test Report Links\n\n"+formatDeclarativeGFMTable([]string{"Document", "URL"}, exhibitRows))
	}

	return &DeclarativePostFetchResult{
		ExtractorID:  extractorID,
		Title:        title,
		Description:  desc,
		Markdown:     strings.Join(blocks, "\n\n"),
		Links:        links,
		ReplaceLinks: true,
		Records:      []map[string]any{rec},
	}
}

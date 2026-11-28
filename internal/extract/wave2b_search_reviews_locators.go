package extract

import (
	"fmt"
	stdhtml "html"
	"math"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	wave2bMaxKMLTokens   = 40_000
	wave2bMaxKMLDepth    = 32
	wave2bMaxKMLScanCap  = 2_000
	wave2bMaxExtDataKeys = 8
)

var (
	reWave2bSlashDate = newLazyRegexp(`^(\d{4})/(\d{2})/(\d{2})(?:\s+(\d{2}:\d{2}(?::\d{2})?))?$`)
	reWave2bISOCurr   = newLazyRegexp(`^[A-Z]{3}$`)
)

func isWave2bJSONMode(mode string) bool {
	switch mode {
	case "constructor_io",
		"bloomreach_discovery",
		"klevu",
		"coveo",
		"small_search",
		"okendo_reviews",
		"judgeme_reviews",
		"stamped_loox_junip_reviews",
		"dealer_locator_pack",
		"bike_index_json",
		"trailforks_api_json",
		"confluence_public",
		"notion_public_site",
		"vanilla_forums",
		"status_page_pack",
		"changelog_roadmap_json",
		"headless_cms_doc",
		"hubspot_hubdb_json":
		return true
	default:
		return false
	}
}

func isWave2aOr2bJSONMode(mode string) bool {
	if isWave2bJSONMode(mode) {
		return true
	}
	switch mode {
	case "algolia_search",
		"searchspring_search",
		"bazaarvoice_reviews",
		"powerreviews_reviews",
		"yotpo_reviews",
		"stockist_locations",
		"storemapper_locations",
		"storerocket_locations",
		"yext_locator",
		"khoros_message",
		"statuspage_v2",
		"aem_model",
		"arc_xp_ans",
		"townnews_blox_json":
		return true
	default:
		return false
	}
}

func formatWave2bJSONMode(mode string, parsed any, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	switch mode {
	case "constructor_io":
		return formatConstructorIOJSON(parsed, params, origURL)
	case "bloomreach_discovery":
		return formatBloomreachDiscoveryJSON(parsed, origURL)
	case "klevu":
		return formatKlevuJSON(parsed, origURL)
	case "coveo":
		return formatCoveoJSON(parsed, origURL)
	case "small_search":
		return formatSmallSearchJSON(parsed, origURL)
	case "okendo_reviews":
		return formatOkendoReviewsJSON(parsed, origURL)
	case "judgeme_reviews":
		return formatJudgeMeReviewsJSON(parsed, origURL)
	case "stamped_loox_junip_reviews":
		return formatStampedLooxJunipJSON(parsed, origURL)
	case "dealer_locator_pack":
		return formatDealerLocatorPackJSON(parsed, origURL)
	case "bike_index_json", "trailforks_api_json":
		return formatWave2bCyclingJSONMode(mode, parsed, origURL)
	case "confluence_public", "notion_public_site":
		return formatWave2bHelpCenterJSONMode(mode, parsed, params, origURL)
	case "vanilla_forums":
		return formatWave2bCommunityJSONMode(mode, parsed, origURL)
	case "status_page_pack", "changelog_roadmap_json", "headless_cms_doc", "hubspot_hubdb_json":
		return formatWave2bStatusChangelogCMSJSONMode(mode, parsed, origURL)
	default:
		return nil, false
	}
}

func runWave2bHTMLMode(mode string, ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	if ctx == nil || ctx.rawHTML == "" {
		return nil
	}
	switch mode {
	case "constructor_io_html",
		"bloomreach_discovery_html",
		"klevu_html",
		"coveo_html",
		"small_search_html",
		"okendo_html",
		"judgeme_html",
		"stamped_loox_junip_html",
		"dealer_locator_pack_html":
		// Widget/companion-only modes always return nil in HTML extraction so they never preempt
		// commerce/content extractors in alphabetical reg.universal order or block Tier 1A/1B fallback.
		return nil
	case "trustpilot_html":
		return runTrustpilotHTML(ctx, extractorID)
	case "bike_index_html",
		"specialized_html",
		"outdoor_retail_specs_html",
		"trailforks_mtb_html",
		"ebike_state_laws_html",
		"cpsc_ebike_battery_html":
		return runWave2bCyclingHTMLMode(mode, ctx, extractorID)
	case "freshdesk_portal_html",
		"intercom_help_html",
		"helpscout_docs_html",
		"kb_platform_pack_html",
		"servicenow_kb_html",
		"salesforce_knowledge_html",
		"confluence_public_html",
		"notion_public_site_html":
		return runWave2bHelpCenterHTMLMode(mode, ctx, extractorID)
	case "vanilla_forums_html",
		"classic_forum_pack_html",
		"modern_community_pack_html":
		return runWave2bCommunityHTMLMode(mode, ctx, extractorID)
	case "status_page_pack_html",
		"changelog_roadmap_html",
		"headless_cms_html",
		"hubspot_cms_html":
		return runWave2bStatusChangelogCMSHTMLMode(mode, ctx, extractorID)
	default:
		return nil
	}
}

func isWave2bJSONErrorObject(obj map[string]any) bool {
	if obj == nil {
		return true
	}
	if succ, ok := obj["success"].(bool); ok && !succ {
		return true
	}
	for _, errKey := range []string{"error", "errors", "errorMessage", "errorCode", "exception"} {
		if v, exists := obj[errKey]; exists && v != nil {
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
	for _, statusKey := range []string{"status_code", "statusCode"} {
		if f, ok := jsonValueToFloat(obj[statusKey]); ok && f >= 400 {
			return true
		}
	}
	if meta, okM := obj["meta"].(map[string]any); okM {
		if rc, okRC := jsonValueToFloat(meta["responseCode"]); okRC && rc >= 400 {
			return true
		}
	}
	return false
}

func normalizeCurrencyWave2b(raw any) string {
	s := strings.ToUpper(strings.TrimSpace(jsonScalarToString(raw)))
	if reWave2bISOCurr.MatchString(s) {
		return s
	}
	return ""
}

func normalizeRating1To5Wave2b(v any) string {
	f, ok := jsonValueToFloat(v)
	if !ok {
		s := strings.TrimSpace(jsonScalarToString(v))
		if s == "" {
			return ""
		}
		parsed, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return ""
		}
		f = parsed
	}
	if math.IsNaN(f) || math.IsInf(f, 0) || f < 1.0 || f > 5.0 {
		return ""
	}
	if f == math.Trunc(f) {
		return strconv.Itoa(int(f))
	}
	return strings.TrimRight(strings.TrimRight(strconv.FormatFloat(f, 'f', 2, 64), "0"), ".")
}

func normalizeDateWave2b(raw string) string {
	s := SanitizeSchemaPlainField(raw, 64)
	if s == "" {
		return ""
	}
	if iso := normalizeISODateWave2a(s); iso != "" {
		return iso
	}
	if m := reWave2bSlashDate.FindStringSubmatch(s); len(m) >= 4 {
		cand := fmt.Sprintf("%s-%s-%s", m[1], m[2], m[3])
		if _, err := time.Parse("2006-01-02", cand); err == nil {
			return cand
		}
	}
	return ""
}

func parseValidLatLngWave2b(latVal, lngVal any) (float64, float64, bool) {
	lat, okLat := parseFiniteFloatWave2b(latVal)
	lng, okLng := parseFiniteFloatWave2b(lngVal)
	if !okLat || !okLng {
		return 0, 0, false
	}
	if lat < -90 || lat > 90 || lng < -180 || lng > 180 {
		return 0, 0, false
	}
	if lat == 0 && lng == 0 {
		return 0, 0, false
	}
	return math.Round(lat*1e6) / 1e6, math.Round(lng*1e6) / 1e6, true
}

func parseFiniteFloatWave2b(v any) (float64, bool) {
	if f, ok := jsonValueToFloat(v); ok {
		if !math.IsNaN(f) && !math.IsInf(f, 0) {
			return f, true
		}
		return 0, false
	}
	s := strings.TrimSpace(jsonScalarToString(v))
	if s == "" {
		return 0, false
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	return f, true
}

func extractQueryFromOrigURLWave2b(origURL string) string {
	u, err := url.Parse(strings.TrimSpace(origURL))
	if err != nil {
		return ""
	}
	q := u.Query()
	for _, key := range []string{"q", "query", "term", "search", "keyword"} {
		if val := SanitizeSchemaPlainField(q.Get(key), 200); val != "" {
			return val
		}
	}
	return ""
}

func buildSearchResultDocWave2b(title, query string, totalCount int, recs []map[string]any, rows [][]string, links []string, truncated bool) *DeclarativeFormattedDoc {
	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	var bullets []string
	if query != "" {
		bullets = append(bullets, "- **Query**: `"+query+"`")
	}
	bullets = append(bullets, fmt.Sprintf("- **Total Results**: %d", totalCount))
	blocks = append(blocks, strings.Join(bullets, "\n"))
	if len(rows) > 0 {
		blocks = append(blocks, "## Results\n\n"+formatDeclarativeGFMTable([]string{"Product", "ID / SKU", "Brand", "Price"}, rows))
	} else {
		blocks = append(blocks, "No results returned.")
	}
	outDoc := &DeclarativeFormattedDoc{
		Title:    title,
		Markdown: strings.Join(blocks, "\n\n"),
		Links:    links,
		Records:  recs,
		Total:    wave2aIntPtr(totalCount),
		Returned: wave2aIntPtr(len(recs)),
	}
	if truncated || totalCount > len(recs) {
		outDoc.Truncated = wave2aBoolPtr(true)
		outDoc.NextCursor = strconv.Itoa(len(recs))
	}
	return outDoc
}

// #18 constructor-io
func formatConstructorIOJSON(parsed any, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || isWave2bJSONErrorObject(obj) {
		return nil, false
	}
	resp, okR := obj["response"].(map[string]any)
	if !okR {
		return nil, false
	}
	results, okRes := resp["results"].([]any)
	if !okRes {
		return nil, false
	}
	reqObj, _ := obj["request"].(map[string]any)
	query := firstNonEmptyWave2a(
		wave2aPlain(reqObj["term"], 200),
		wave2aPlain(params["query"], 200),
		extractQueryFromOrigURLWave2b(origURL),
	)
	if len(results) == 0 && query == "" {
		return nil, false
	}
	totalCount := len(results)
	if tn, okTN := jsonValueToFloat(resp["total_num_results"]); okTN && !math.IsNaN(tn) && !math.IsInf(tn, 0) && tn >= 0 {
		totalCount = int(tn)
	}

	var recs []map[string]any
	var rows [][]string
	var links []string
	truncated := false
	for _, rr := range results {
		if len(recs) >= maxWave2aExtractRecords {
			truncated = true
			break
		}
		rm, okRM := rr.(map[string]any)
		if !okRM {
			continue
		}
		data, _ := rm["data"].(map[string]any)
		itemURL := SanitizeSchemaHTTPSURL(data["url"], origURL)
		id := firstNonEmptyWave2a(wave2aPlain(data["id"], 120), wave2aPlain(data["variation_id"], 120))
		name := firstNonEmptyWave2a(
			wave2aPlain(rm["value"], 240),
			wave2aPlain(data["title"], 240),
			wave2aPlain(data["name"], 240),
			ExtractSlugTitleFromURL(itemURL),
			id,
		)
		if name == "" {
			continue
		}
		brand := wave2aPlain(data["brand"], 120)
		desc := wave2aPlain(data["description"], 240)
		priceNum, priceStr, hasPrice := normalizePriceWave2a(data["price"])
		curr := normalizeCurrencyWave2b(data["currency"])
		if itemURL != "" {
			links = append(links, itemURL)
		}
		rec := map[string]any{"title": name}
		if id != "" {
			rec["id"] = id
		}
		if brand != "" {
			rec["brand"] = brand
		}
		if desc != "" {
			rec["description"] = desc
		}
		if hasPrice {
			rec["price"] = priceNum
			if curr != "" {
				rec["currency"] = curr
			}
		}
		if itemURL != "" {
			rec["url"] = itemURL
		}
		recs = append(recs, rec)
		priceCell := firstNonEmptyWave2a(priceStr, "-")
		if hasPrice && curr != "" && !strings.Contains(strings.ToUpper(priceCell), curr) {
			priceCell = curr + " " + priceStr
		}
		rows = append(rows, []string{
			escapeDeclMarkdownBrackets(name),
			"`" + firstNonEmptyWave2a(id, "-") + "`",
			firstNonEmptyWave2a(brand, "-"),
			priceCell,
		})
	}
	if len(recs) == 0 && query == "" {
		return nil, false
	}
	title := ExtractSlugTitleFromURL(origURL)
	if query != "" {
		title = "Search Results: " + query
	} else if len(recs) > 0 {
		title = firstNonEmptyWave2a(wave2aPlain(recs[0]["title"], 240), title)
	}
	if title == "" {
		return nil, false
	}
	return buildSearchResultDocWave2b(title, query, totalCount, recs, rows, links, truncated), true
}

// #19 bloomreach-discovery
func formatBloomreachDiscoveryJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || isWave2bJSONErrorObject(obj) {
		return nil, false
	}
	resp, okR := obj["response"].(map[string]any)
	if !okR {
		return nil, false
	}
	docs, okD := resp["docs"].([]any)
	if !okD {
		return nil, false
	}
	query := extractQueryFromOrigURLWave2b(origURL)
	if len(docs) == 0 && query == "" {
		return nil, false
	}
	totalCount := len(docs)
	if nf, okNF := jsonValueToFloat(resp["numFound"]); okNF && !math.IsNaN(nf) && !math.IsInf(nf, 0) && nf >= 0 {
		totalCount = int(nf)
	}

	var recs []map[string]any
	var rows [][]string
	var links []string
	truncated := false
	for _, rd := range docs {
		if len(recs) >= maxWave2aExtractRecords {
			truncated = true
			break
		}
		dm, okDM := rd.(map[string]any)
		if !okDM {
			continue
		}
		itemURL := SanitizeSchemaHTTPSURL(dm["url"], origURL)
		pid := firstNonEmptyWave2a(wave2aPlain(dm["pid"], 120), wave2aPlain(dm["id"], 120))
		title := firstNonEmptyWave2a(
			wave2aPlain(dm["title"], 240),
			wave2aPlain(dm["name"], 240),
			ExtractSlugTitleFromURL(itemURL),
			pid,
		)
		if title == "" {
			continue
		}
		brand := wave2aPlain(dm["brand"], 120)
		priceVal := dm["sale_price"]
		if priceVal == nil {
			priceVal = dm["price"]
		}
		priceNum, priceStr, hasPrice := normalizePriceWave2a(priceVal)
		curr := normalizeCurrencyWave2b(dm["currency"])
		if itemURL != "" {
			links = append(links, itemURL)
		}
		rec := map[string]any{"title": title}
		if pid != "" {
			rec["pid"] = pid
		}
		if brand != "" {
			rec["brand"] = brand
		}
		if hasPrice {
			rec["price"] = priceNum
			if curr != "" {
				rec["currency"] = curr
			}
		}
		if itemURL != "" {
			rec["url"] = itemURL
		}
		recs = append(recs, rec)
		priceCell := firstNonEmptyWave2a(priceStr, "-")
		if hasPrice && curr != "" && !strings.Contains(strings.ToUpper(priceCell), curr) {
			priceCell = curr + " " + priceStr
		}
		rows = append(rows, []string{
			escapeDeclMarkdownBrackets(title),
			"`" + firstNonEmptyWave2a(pid, "-") + "`",
			firstNonEmptyWave2a(brand, "-"),
			priceCell,
		})
	}
	if len(recs) == 0 && query == "" {
		return nil, false
	}
	docTitle := ExtractSlugTitleFromURL(origURL)
	if query != "" {
		docTitle = "Search Results: " + query
	} else if len(recs) > 0 {
		docTitle = firstNonEmptyWave2a(wave2aPlain(recs[0]["title"], 240), docTitle)
	}
	if docTitle == "" {
		return nil, false
	}
	return buildSearchResultDocWave2b(docTitle, query, totalCount, recs, rows, links, truncated), true
}

// #20 klevu
func formatKlevuJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || isWave2bJSONErrorObject(obj) {
		return nil, false
	}
	qArr, okQ := obj["queryResults"].([]any)
	if !okQ || len(qArr) == 0 {
		return nil, false
	}
	var rawRecords []any
	var qMeta map[string]any
	hasRecordsField := false
	for _, rq := range qArr {
		qm, okQM := rq.(map[string]any)
		if !okQM {
			continue
		}
		if recs, okR := qm["records"].([]any); okR {
			rawRecords = recs
			qMeta, _ = qm["meta"].(map[string]any)
			hasRecordsField = true
			break
		}
	}
	if !hasRecordsField {
		return nil, false
	}
	query := firstNonEmptyWave2a(wave2aPlain(qMeta["searchedTerm"], 200), extractQueryFromOrigURLWave2b(origURL))
	if len(rawRecords) == 0 && query == "" {
		return nil, false
	}
	totalCount := len(rawRecords)
	if tr, okTR := jsonValueToFloat(qMeta["totalResultsFound"]); okTR && !math.IsNaN(tr) && !math.IsInf(tr, 0) && tr >= 0 {
		totalCount = int(tr)
	}

	var recs []map[string]any
	var rows [][]string
	var links []string
	truncated := false
	for _, rr := range rawRecords {
		if len(recs) >= maxWave2aExtractRecords {
			truncated = true
			break
		}
		rm, okRM := rr.(map[string]any)
		if !okRM {
			continue
		}
		itemURL := SanitizeSchemaHTTPSURL(rm["url"], origURL)
		id := firstNonEmptyWave2a(wave2aPlain(rm["id"], 120), wave2aPlain(rm["itemGroupId"], 120))
		sku := wave2aPlain(rm["sku"], 120)
		// Klevu v2 omits `name` unless explicitly requested; derive honestly via URL slug, then SKU/ID.
		name := firstNonEmptyWave2a(
			wave2aPlain(rm["name"], 240),
			wave2aPlain(rm["title"], 240),
			ExtractSlugTitleFromURL(itemURL),
			sku,
			id,
		)
		if name == "" {
			continue
		}
		brand := wave2aPlain(rm["brand"], 120)
		priceVal := rm["salePrice"]
		if priceVal == nil {
			priceVal = rm["price"]
		}
		if priceVal == nil {
			priceVal = rm["basePrice"]
		}
		priceNum, priceStr, hasPrice := normalizePriceWave2a(priceVal)
		curr := normalizeCurrencyWave2b(rm["currency"])
		if itemURL != "" {
			links = append(links, itemURL)
		}
		rec := map[string]any{"title": name}
		if id != "" {
			rec["id"] = id
		}
		if sku != "" {
			rec["sku"] = sku
		}
		if brand != "" {
			rec["brand"] = brand
		}
		if hasPrice {
			rec["price"] = priceNum
			if curr != "" {
				rec["currency"] = curr
			}
		}
		if itemURL != "" {
			rec["url"] = itemURL
		}
		recs = append(recs, rec)
		priceCell := firstNonEmptyWave2a(priceStr, "-")
		if hasPrice && curr != "" {
			priceCell = curr + " " + strconv.FormatFloat(priceNum, 'f', 2, 64)
		}
		rows = append(rows, []string{
			escapeDeclMarkdownBrackets(name),
			"`" + firstNonEmptyWave2a(sku, id, "-") + "`",
			firstNonEmptyWave2a(brand, "-"),
			priceCell,
		})
	}
	if len(recs) == 0 && query == "" {
		return nil, false
	}
	title := ExtractSlugTitleFromURL(origURL)
	if query != "" {
		title = "Search Results: " + query
	} else if len(recs) > 0 {
		title = firstNonEmptyWave2a(wave2aPlain(recs[0]["title"], 240), title)
	}
	if title == "" {
		return nil, false
	}
	return buildSearchResultDocWave2b(title, query, totalCount, recs, rows, links, truncated), true
}

// #21 coveo
func formatCoveoJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || isWave2bJSONErrorObject(obj) {
		return nil, false
	}
	results, okR := obj["results"].([]any)
	if !okR {
		return nil, false
	}
	query := extractQueryFromOrigURLWave2b(origURL)
	if len(results) == 0 && query == "" {
		return nil, false
	}
	totalCount := len(results)
	if tc, okTC := jsonValueToFloat(obj["totalCount"]); okTC && !math.IsNaN(tc) && !math.IsInf(tc, 0) && tc >= 0 {
		totalCount = int(tc)
	} else if tcf, okTCF := jsonValueToFloat(obj["totalCountFiltered"]); okTCF && !math.IsNaN(tcf) && !math.IsInf(tcf, 0) && tcf >= 0 {
		totalCount = int(tcf)
	}

	var recs []map[string]any
	var rows [][]string
	var links []string
	truncated := false
	for _, rr := range results {
		if len(recs) >= maxWave2aExtractRecords {
			truncated = true
			break
		}
		rm, okRM := rr.(map[string]any)
		if !okRM {
			continue
		}
		itemURL := SanitizeSchemaHTTPSURL(firstNonEmptyWave2a(
			wave2aPlain(rm["clickUri"], 500),
			wave2aPlain(rm["printableUri"], 500),
			wave2aPlain(rm["uri"], 500),
		), origURL)
		uid := wave2aPlain(rm["uniqueId"], 120)
		title := firstNonEmptyWave2a(
			wave2aPlain(rm["title"], 240),
			ExtractSlugTitleFromURL(itemURL),
			uid,
		)
		if title == "" {
			continue
		}
		excerpt := wave2aPlain(rm["excerpt"], 240)
		rawMap, _ := rm["raw"].(map[string]any)
		source := wave2aPlain(rawMap["source"], 120)
		brand := wave2aPlain(rawMap["ec_brand"], 120)
		priceNum, priceStr, hasPrice := normalizePriceWave2a(rawMap["ec_price"])
		curr := normalizeCurrencyWave2b(rawMap["ec_currency"])
		if itemURL != "" {
			links = append(links, itemURL)
		}
		rec := map[string]any{"title": title}
		if uid != "" {
			rec["id"] = uid
		}
		if excerpt != "" {
			rec["excerpt"] = excerpt
		}
		if source != "" {
			rec["source"] = source
		}
		if brand != "" {
			rec["brand"] = brand
		}
		if hasPrice {
			rec["price"] = priceNum
			if curr != "" {
				rec["currency"] = curr
			}
		}
		if itemURL != "" {
			rec["url"] = itemURL
		}
		recs = append(recs, rec)
		priceCell := firstNonEmptyWave2a(priceStr, "-")
		if hasPrice && curr != "" && !strings.Contains(strings.ToUpper(priceCell), curr) {
			priceCell = curr + " " + priceStr
		}
		rows = append(rows, []string{
			escapeDeclMarkdownBrackets(title),
			"`" + firstNonEmptyWave2a(uid, "-") + "`",
			firstNonEmptyWave2a(brand, source, "-"),
			priceCell,
		})
	}
	if len(recs) == 0 && query == "" {
		return nil, false
	}
	docTitle := ExtractSlugTitleFromURL(origURL)
	if query != "" {
		docTitle = "Search Results: " + query
	} else if len(recs) > 0 {
		docTitle = firstNonEmptyWave2a(wave2aPlain(recs[0]["title"], 240), docTitle)
	}
	if docTitle == "" {
		return nil, false
	}
	return buildSearchResultDocWave2b(docTitle, query, totalCount, recs, rows, links, truncated), true
}

// #22 small-search (Searchanise, Doofinder, Findify, Nosto)
func formatSmallSearchJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || isWave2bJSONErrorObject(obj) {
		return nil, false
	}

	// 1. Nosto (`data.search.products.hits` / `data.products.hits` / `products.hits`)
	var nostoProducts map[string]any
	var nostoQuery string
	if dataObj, okD := obj["data"].(map[string]any); okD {
		if searchObj, okS := dataObj["search"].(map[string]any); okS {
			nostoQuery = wave2aPlain(searchObj["query"], 200)
			if pObj, okP := searchObj["products"].(map[string]any); okP {
				nostoProducts = pObj
			}
		}
		if nostoProducts == nil {
			if pObj, okP := dataObj["products"].(map[string]any); okP {
				nostoProducts = pObj
			}
		}
	} else if pObj, okP := obj["products"].(map[string]any); okP {
		nostoProducts = pObj
	}
	if nostoProducts != nil {
		if hits, okH := nostoProducts["hits"].([]any); okH {
			query := firstNonEmptyWave2a(nostoQuery, extractQueryFromOrigURLWave2b(origURL))
			if len(hits) == 0 && query == "" {
				return nil, false
			}
			totalCount := len(hits)
			if tot, okT := jsonValueToFloat(nostoProducts["total"]); okT && !math.IsNaN(tot) && !math.IsInf(tot, 0) && tot >= 0 {
				totalCount = int(tot)
			}
			var recs []map[string]any
			var rows [][]string
			var links []string
			truncated := false
			for _, rh := range hits {
				if len(recs) >= maxWave2aExtractRecords {
					truncated = true
					break
				}
				hm, okHM := rh.(map[string]any)
				if !okHM {
					continue
				}
				itemURL := SanitizeSchemaHTTPSURL(hm["url"], origURL)
				pid := firstNonEmptyWave2a(wave2aPlain(hm["productId"], 120), wave2aPlain(hm["id"], 120))
				name := firstNonEmptyWave2a(wave2aPlain(hm["name"], 240), wave2aPlain(hm["title"], 240), ExtractSlugTitleFromURL(itemURL), pid)
				if name == "" {
					continue
				}
				brand := wave2aPlain(hm["brand"], 120)
				priceNum, priceStr, hasPrice := normalizePriceWave2a(hm["price"])
				curr := normalizeCurrencyWave2b(firstNonEmptyWave2a(wave2aPlain(hm["priceCurrencyCode"], 12), wave2aPlain(hm["currency"], 12)))
				if itemURL != "" {
					links = append(links, itemURL)
				}
				rec := map[string]any{"title": name}
				if pid != "" {
					rec["id"] = pid
				}
				if brand != "" {
					rec["brand"] = brand
				}
				if hasPrice {
					rec["price"] = priceNum
					if curr != "" {
						rec["currency"] = curr
					}
				}
				if itemURL != "" {
					rec["url"] = itemURL
				}
				recs = append(recs, rec)
				priceCell := firstNonEmptyWave2a(priceStr, "-")
				if hasPrice && curr != "" && !strings.Contains(strings.ToUpper(priceCell), curr) {
					priceCell = curr + " " + priceStr
				}
				rows = append(rows, []string{escapeDeclMarkdownBrackets(name), "`" + firstNonEmptyWave2a(pid, "-") + "`", firstNonEmptyWave2a(brand, "-"), priceCell})
			}
			if len(recs) == 0 && query == "" {
				return nil, false
			}
			docTitle := ExtractSlugTitleFromURL(origURL)
			if query != "" {
				docTitle = "Search Results: " + query
			} else if len(recs) > 0 {
				docTitle = firstNonEmptyWave2a(wave2aPlain(recs[0]["title"], 240), docTitle)
			}
			if docTitle == "" {
				return nil, false
			}
			return buildSearchResultDocWave2b(docTitle, query, totalCount, recs, rows, links, truncated), true
		}
	}

	// 2. Findify (`items` + `meta` with `rid`/`q`/`limit`/`total`)
	if items, okI := obj["items"].([]any); okI {
		metaObj, hasMeta := obj["meta"].(map[string]any)
		_, hasTotalItems := obj["totalItems"]
		_, hasCurrentCount := obj["currentItemCount"]
		if hasMeta && !hasTotalItems && !hasCurrentCount {
			query := firstNonEmptyWave2a(wave2aPlain(metaObj["q"], 200), extractQueryFromOrigURLWave2b(origURL))
			if len(items) == 0 && query == "" {
				return nil, false
			}
			totalCount := len(items)
			if tot, okT := jsonValueToFloat(metaObj["total"]); okT && !math.IsNaN(tot) && !math.IsInf(tot, 0) && tot >= 0 {
				totalCount = int(tot)
			}
			var recs []map[string]any
			var rows [][]string
			var links []string
			truncated := false
			for _, ri := range items {
				if len(recs) >= maxWave2aExtractRecords {
					truncated = true
					break
				}
				im, okIM := ri.(map[string]any)
				if !okIM {
					continue
				}
				itemURL := SanitizeSchemaHTTPSURL(firstNonEmptyWave2a(wave2aPlain(im["product_url"], 500), wave2aPlain(im["url"], 500)), origURL)
				id := wave2aPlain(im["id"], 120)
				name := firstNonEmptyWave2a(wave2aPlain(im["title"], 240), wave2aPlain(im["name"], 240), ExtractSlugTitleFromURL(itemURL), id)
				if name == "" {
					continue
				}
				brand := wave2aPlain(im["brand"], 120)
				priceRaw := im["price"]
				if pArr, okPA := priceRaw.([]any); okPA && len(pArr) > 0 {
					priceRaw = pArr[0]
				}
				priceNum, priceStr, hasPrice := normalizePriceWave2a(priceRaw)
				curr := normalizeCurrencyWave2b(im["currency"])
				if itemURL != "" {
					links = append(links, itemURL)
				}
				rec := map[string]any{"title": name}
				if id != "" {
					rec["id"] = id
				}
				if brand != "" {
					rec["brand"] = brand
				}
				if hasPrice {
					rec["price"] = priceNum
					if curr != "" {
						rec["currency"] = curr
					}
				}
				if itemURL != "" {
					rec["url"] = itemURL
				}
				recs = append(recs, rec)
				priceCell := firstNonEmptyWave2a(priceStr, "-")
				if hasPrice && curr != "" && !strings.Contains(strings.ToUpper(priceCell), curr) {
					priceCell = curr + " " + priceStr
				}
				rows = append(rows, []string{escapeDeclMarkdownBrackets(name), "`" + firstNonEmptyWave2a(id, "-") + "`", firstNonEmptyWave2a(brand, "-"), priceCell})
			}
			if len(recs) == 0 && query == "" {
				return nil, false
			}
			docTitle := ExtractSlugTitleFromURL(origURL)
			if query != "" {
				docTitle = "Search Results: " + query
			} else if len(recs) > 0 {
				docTitle = firstNonEmptyWave2a(wave2aPlain(recs[0]["title"], 240), docTitle)
			}
			if docTitle == "" {
				return nil, false
			}
			return buildSearchResultDocWave2b(docTitle, query, totalCount, recs, rows, links, truncated), true
		}

		// 3. Searchanise (`items` + `totalItems` / `currentItemCount` / `itemsPerPage`)
		if hasTotalItems || hasCurrentCount || obj["itemsPerPage"] != nil || obj["hasItems"] != nil {
			query := extractQueryFromOrigURLWave2b(origURL)
			if len(items) == 0 && query == "" {
				return nil, false
			}
			totalCount := len(items)
			if tot, okT := jsonValueToFloat(obj["totalItems"]); okT && !math.IsNaN(tot) && !math.IsInf(tot, 0) && tot >= 0 {
				totalCount = int(tot)
			}
			var recs []map[string]any
			var rows [][]string
			var links []string
			truncated := false
			for _, ri := range items {
				if len(recs) >= maxWave2aExtractRecords {
					truncated = true
					break
				}
				im, okIM := ri.(map[string]any)
				if !okIM {
					continue
				}
				itemURL := SanitizeSchemaHTTPSURL(firstNonEmptyWave2a(wave2aPlain(im["link"], 500), wave2aPlain(im["url"], 500)), origURL)
				pid := firstNonEmptyWave2a(wave2aPlain(im["product_id"], 120), wave2aPlain(im["id"], 120))
				sku := wave2aPlain(im["product_code"], 120)
				title := firstNonEmptyWave2a(wave2aPlain(im["title"], 240), wave2aPlain(im["name"], 240), ExtractSlugTitleFromURL(itemURL), sku, pid)
				if title == "" {
					continue
				}
				brand := wave2aPlain(im["brand"], 120)
				priceNum, priceStr, hasPrice := normalizePriceWave2a(im["price"])
				curr := normalizeCurrencyWave2b(im["currency"])
				if itemURL != "" {
					links = append(links, itemURL)
				}
				rec := map[string]any{"title": title}
				if pid != "" {
					rec["id"] = pid
				}
				if sku != "" {
					rec["sku"] = sku
				}
				if brand != "" {
					rec["brand"] = brand
				}
				if hasPrice {
					rec["price"] = priceNum
					if curr != "" {
						rec["currency"] = curr
					}
				}
				if itemURL != "" {
					rec["url"] = itemURL
				}
				recs = append(recs, rec)
				priceCell := firstNonEmptyWave2a(priceStr, "-")
				if hasPrice && curr != "" && !strings.Contains(strings.ToUpper(priceCell), curr) {
					priceCell = curr + " " + priceStr
				}
				rows = append(rows, []string{escapeDeclMarkdownBrackets(title), "`" + firstNonEmptyWave2a(sku, pid, "-") + "`", firstNonEmptyWave2a(brand, "-"), priceCell})
			}
			if len(recs) == 0 && query == "" {
				return nil, false
			}
			docTitle := ExtractSlugTitleFromURL(origURL)
			if query != "" {
				docTitle = "Search Results: " + query
			} else if len(recs) > 0 {
				docTitle = firstNonEmptyWave2a(wave2aPlain(recs[0]["title"], 240), docTitle)
			}
			if docTitle == "" {
				return nil, false
			}
			return buildSearchResultDocWave2b(docTitle, query, totalCount, recs, rows, links, truncated), true
		}
	}

	// 4. Doofinder (`results` + `total` / `results_per_page` / `query_name`)
	if results, okR := obj["results"].([]any); okR {
		query := firstNonEmptyWave2a(wave2aPlain(obj["query"], 200), extractQueryFromOrigURLWave2b(origURL))
		if len(results) == 0 && query == "" {
			return nil, false
		}
		totalCount := len(results)
		if tot, okT := jsonValueToFloat(obj["total"]); okT && !math.IsNaN(tot) && !math.IsInf(tot, 0) && tot >= 0 {
			totalCount = int(tot)
		}
		var recs []map[string]any
		var rows [][]string
		var links []string
		truncated := false
		for _, rr := range results {
			if len(recs) >= maxWave2aExtractRecords {
				truncated = true
				break
			}
			rm, okRM := rr.(map[string]any)
			if !okRM {
				continue
			}
			itemURL := SanitizeSchemaHTTPSURL(firstNonEmptyWave2a(wave2aPlain(rm["link"], 500), wave2aPlain(rm["url"], 500)), origURL)
			id := wave2aPlain(rm["id"], 120)
			title := firstNonEmptyWave2a(wave2aPlain(rm["title"], 240), wave2aPlain(rm["name"], 240), ExtractSlugTitleFromURL(itemURL), id)
			if title == "" {
				continue
			}
			brand := wave2aPlain(rm["brand"], 120)
			priceVal := rm["sale_price"]
			if priceVal == nil {
				priceVal = rm["price"]
			}
			priceNum, priceStr, hasPrice := normalizePriceWave2a(priceVal)
			curr := normalizeCurrencyWave2b(rm["currency"])
			if itemURL != "" {
				links = append(links, itemURL)
			}
			rec := map[string]any{"title": title}
			if id != "" {
				rec["id"] = id
			}
			if brand != "" {
				rec["brand"] = brand
			}
			if hasPrice {
				rec["price"] = priceNum
				if curr != "" {
					rec["currency"] = curr
				}
			}
			if itemURL != "" {
				rec["url"] = itemURL
			}
			recs = append(recs, rec)
			priceCell := firstNonEmptyWave2a(priceStr, "-")
			if hasPrice && curr != "" && !strings.Contains(strings.ToUpper(priceCell), curr) {
				priceCell = curr + " " + priceStr
			}
			rows = append(rows, []string{escapeDeclMarkdownBrackets(title), "`" + firstNonEmptyWave2a(id, "-") + "`", firstNonEmptyWave2a(brand, "-"), priceCell})
		}
		if len(recs) == 0 && query == "" {
			return nil, false
		}
		docTitle := ExtractSlugTitleFromURL(origURL)
		if query != "" {
			docTitle = "Search Results: " + query
		} else if len(recs) > 0 {
			docTitle = firstNonEmptyWave2a(wave2aPlain(recs[0]["title"], 240), docTitle)
		}
		if docTitle == "" {
			return nil, false
		}
		return buildSearchResultDocWave2b(docTitle, query, totalCount, recs, rows, links, truncated), true
	}

	return nil, false
}

// #26 okendo
func formatOkendoReviewsJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || isWave2bJSONErrorObject(obj) {
		return nil, false
	}

	// Aggregate endpoint shape: `{"reviewAggregate": {...}}`
	if agg, okAgg := obj["reviewAggregate"].(map[string]any); okAgg {
		prodName := wave2aPlain(agg["productName"], 240)
		rc := 0
		if f, okF := jsonValueToFloat(agg["reviewCount"]); okF && f >= 0 {
			rc = int(f)
		} else if f2, okF2 := jsonValueToFloat(agg["ratingAndReviewCount"]); okF2 && f2 >= 0 {
			rc = int(f2)
		}
		avgRating := ""
		if cnt, okC := jsonValueToFloat(agg["ratingAndReviewCount"]); okC && cnt > 0 {
			if totVal, okTV := jsonValueToFloat(agg["ratingAndReviewValuesTotal"]); okTV && totVal > 0 {
				avgRating = normalizeRating1To5Wave2b(totVal / cnt)
			}
		}
		if avgRating == "" {
			avgRating = normalizeRating1To5Wave2b(agg["averageRating"])
		}
		if prodName == "" && rc == 0 && avgRating == "" {
			return nil, false
		}
		title := firstNonEmptyWave2a(prodName, ExtractSlugTitleFromURL(origURL))
		if title == "" {
			return nil, false
		}
		return formatReviewsCommon(title, avgRating, rc, nil, false), true
	}

	rawRevs, okR := obj["reviews"].([]any)
	if !okR {
		return nil, false
	}
	prodName := wave2aPlain(obj["productName"], 240)
	avgRating := normalizeRating1To5Wave2b(obj["averageRating"])
	totalCount := len(rawRevs)
	if tot, okT := jsonValueToFloat(obj["total"]); okT && !math.IsNaN(tot) && !math.IsInf(tot, 0) && tot >= 0 {
		totalCount = int(tot)
	}

	var reviews []map[string]any
	truncated := false
	for _, rr := range rawRevs {
		if len(reviews) >= maxWave2aExtractRecords {
			truncated = true
			break
		}
		rm, okRM := rr.(map[string]any)
		if !okRM {
			continue
		}
		if prodName == "" {
			prodName = wave2aPlain(rm["productName"], 240)
		}
		rec := make(map[string]any)
		if id := firstNonEmptyWave2a(wave2aPlain(rm["reviewId"], 80), wave2aPlain(rm["id"], 80)); id != "" {
			rec["id"] = id
		}
		if t := wave2aPlain(rm["title"], 200); t != "" {
			rec["title"] = t
		}
		if txt := firstNonEmptyWave2a(wave2aPlain(rm["body"], wave2aCompactRecordChars), wave2aPlain(rm["text"], wave2aCompactRecordChars)); txt != "" {
			rec["text"] = txt
		}
		if rat := normalizeRating1To5Wave2b(rm["rating"]); rat != "" {
			rec["rating"] = rat
		}
		revObj, _ := rm["reviewer"].(map[string]any)
		if au := firstNonEmptyWave2a(wave2aPlain(revObj["displayName"], 120), wave2aPlain(rm["author"], 120)); au != "" {
			rec["author"] = au
		}
		if dt := normalizeDateWave2b(firstNonEmptyWave2a(jsonScalarToString(rm["dateCreated"]), jsonScalarToString(rm["createdAt"]))); dt != "" {
			rec["date"] = dt
		}
		if len(rec) > 0 {
			reviews = append(reviews, rec)
		}
	}
	if len(reviews) == 0 && prodName == "" {
		return nil, false
	}
	title := firstNonEmptyWave2a(prodName, ExtractSlugTitleFromURL(origURL))
	if title == "" {
		return nil, false
	}
	return formatReviewsCommon(title, avgRating, totalCount, reviews, truncated), true
}

// #27 judge-me
func formatJudgeMeReviewsJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || isWave2bJSONErrorObject(obj) {
		return nil, false
	}

	// Shape A: Pure JSON (`reviews[]` from json_request=true or /api/v1/reviews)
	if rawRevs, okR := obj["reviews"].([]any); okR {
		prodObj, _ := obj["product"].(map[string]any)
		pagObj, _ := obj["pagination"].(map[string]any)
		prodName := firstNonEmptyWave2a(wave2aPlain(prodObj["title"], 240), wave2aPlain(obj["productName"], 240))
		avgRating := normalizeRating1To5Wave2b(prodObj["average_rating"])
		totalCount := len(rawRevs)
		if tc, okTC := jsonValueToFloat(pagObj["total_count"]); okTC && tc >= 0 {
			totalCount = int(tc)
		} else if rc, okRC := jsonValueToFloat(prodObj["review_count"]); okRC && rc >= 0 {
			totalCount = int(rc)
		}
		var reviews []map[string]any
		truncated := false
		for _, rr := range rawRevs {
			if len(reviews) >= maxWave2aExtractRecords {
				truncated = true
				break
			}
			rm, okRM := rr.(map[string]any)
			if !okRM {
				continue
			}
			if prodName == "" {
				prodName = wave2aPlain(rm["product_title"], 240)
			}
			rec := make(map[string]any)
			if id := wave2aPlain(rm["id"], 80); id != "" {
				rec["id"] = id
			}
			if t := wave2aPlain(rm["title"], 200); t != "" {
				rec["title"] = t
			}
			if txt := firstNonEmptyWave2a(wave2aPlain(rm["body"], wave2aCompactRecordChars), wave2aPlain(rm["text"], wave2aCompactRecordChars)); txt != "" {
				rec["text"] = txt
			}
			if rat := normalizeRating1To5Wave2b(rm["rating"]); rat != "" {
				rec["rating"] = rat
			}
			revObj, _ := rm["reviewer"].(map[string]any)
			if au := firstNonEmptyWave2a(wave2aPlain(rm["reviewer_name"], 120), wave2aPlain(revObj["name"], 120), wave2aPlain(rm["author"], 120)); au != "" {
				rec["author"] = au
			}
			if dt := normalizeDateWave2b(jsonScalarToString(rm["created_at"])); dt != "" {
				rec["date"] = dt
			}
			if len(rec) > 0 {
				reviews = append(reviews, rec)
			}
		}
		if len(reviews) == 0 && prodName == "" {
			return nil, false
		}
		title := firstNonEmptyWave2a(prodName, ExtractSlugTitleFromURL(origURL))
		if title == "" {
			return nil, false
		}
		return formatReviewsCommon(title, avgRating, totalCount, reviews, truncated), true
	}

	// Shape B: HTML-in-JSON (`{"html":"<div class='jdgm-rev'...","total_count":...}`)
	htmlStr, okH := obj["html"].(string)
	if !okH || strings.TrimSpace(htmlStr) == "" || !strings.Contains(htmlStr, "jdgm-rev") {
		return nil, false
	}
	doc := ParseHTMLDoc(htmlStr, 512*1024)
	prodName := ""
	avgRating := ""
	totalCount := 0
	if tc, okTC := jsonValueToFloat(obj["total_count"]); okTC && !math.IsNaN(tc) && !math.IsInf(tc, 0) && tc >= 0 {
		totalCount = int(tc)
	}
	if ar := doc.AttrOf(".jdgm-rev-widg", "data-average-rating"); ar != "" {
		avgRating = normalizeRating1To5Wave2b(ar)
	}
	if totalCount == 0 {
		if nr := doc.AttrOf(".jdgm-rev-widg", "data-number-of-reviews"); nr != "" {
			if n, err := strconv.Atoi(strings.TrimSpace(nr)); err == nil && n >= 0 {
				totalCount = n
			}
		}
	}

	revNodes := doc.Select(".jdgm-rev", 200)
	if totalCount == 0 {
		totalCount = len(revNodes)
	}
	var reviews []map[string]any
	truncated := false
	for _, rn := range revNodes {
		if len(reviews) >= maxWave2aExtractRecords {
			truncated = true
			break
		}
		if prodName == "" {
			if pt, okPT := rn.Attr("data-product-title"); okPT {
				prodName = SanitizeSchemaPlainField(pt, 240)
			}
		}
		rec := make(map[string]any)
		if rid, okID := rn.Attr("data-review-id"); okID {
			if cleanID := SanitizeSchemaPlainField(rid, 80); cleanID != "" {
				rec["id"] = cleanID
			}
		}
		if t := SanitizeSchemaPlainField(rn.Text(".jdgm-rev__title"), 200); t != "" {
			rec["title"] = t
		}
		if txt := SanitizeSchemaPlainField(rn.Text(".jdgm-rev__body"), wave2aCompactRecordChars); txt != "" {
			rec["text"] = txt
		}
		if sc := rn.AttrOf(".jdgm-rev__rating", "data-score"); sc != "" {
			if rat := normalizeRating1To5Wave2b(sc); rat != "" {
				rec["rating"] = rat
			}
		}
		if au := SanitizeSchemaPlainField(rn.Text(".jdgm-rev__author"), 120); au != "" {
			rec["author"] = au
		}
		if dtAttr := rn.AttrOf(".jdgm-rev__timestamp", "datetime"); dtAttr != "" {
			if dt := normalizeDateWave2b(dtAttr); dt != "" {
				rec["date"] = dt
			}
		}
		if len(rec) > 0 {
			reviews = append(reviews, rec)
		}
	}
	if len(reviews) == 0 && prodName == "" {
		return nil, false
	}
	title := firstNonEmptyWave2a(prodName, ExtractSlugTitleFromURL(origURL))
	if title == "" {
		return nil, false
	}
	return formatReviewsCommon(title, avgRating, totalCount, reviews, truncated), true
}

// #28 stamped-loox-junip
func formatStampedLooxJunipJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || isWave2bJSONErrorObject(obj) {
		return nil, false
	}

	// 1. Stamped (`data[]` with reviewRating/reviewMessage/reviewTitle)
	if dataArr, okD := obj["data"].([]any); okD {
		prodName := ""
		avgRating := firstNonEmptyWave2a(normalizeRating1To5Wave2b(obj["rating"]), normalizeRating1To5Wave2b(obj["ratingAll"]))
		totalCount := len(dataArr)
		if t, okT := jsonValueToFloat(obj["total"]); okT && t >= 0 {
			totalCount = int(t)
		} else if ta, okTA := jsonValueToFloat(obj["totalAll"]); okTA && ta >= 0 {
			totalCount = int(ta)
		}
		var reviews []map[string]any
		truncated := false
		for _, rr := range dataArr {
			if len(reviews) >= maxWave2aExtractRecords {
				truncated = true
				break
			}
			rm, okRM := rr.(map[string]any)
			if !okRM {
				continue
			}
			if prodName == "" {
				prodName = wave2aPlain(rm["productName"], 240)
			}
			rec := make(map[string]any)
			if id := wave2aPlain(rm["id"], 80); id != "" {
				rec["id"] = id
			}
			if t := firstNonEmptyWave2a(wave2aPlain(rm["reviewTitle"], 200), wave2aPlain(rm["title"], 200)); t != "" {
				rec["title"] = t
			}
			if txt := firstNonEmptyWave2a(wave2aPlain(rm["reviewMessage"], wave2aCompactRecordChars), wave2aPlain(rm["body"], wave2aCompactRecordChars)); txt != "" {
				rec["text"] = txt
			}
			if rat := firstNonEmptyWave2a(normalizeRating1To5Wave2b(rm["reviewRating"]), normalizeRating1To5Wave2b(rm["rating"])); rat != "" {
				rec["rating"] = rat
			}
			if au := wave2aPlain(rm["author"], 120); au != "" {
				rec["author"] = au
			}
			if dt := firstNonEmptyWave2a(normalizeDateWave2b(jsonScalarToString(rm["dateCreated"])), normalizeDateWave2b(jsonScalarToString(rm["reviewDate"]))); dt != "" {
				rec["date"] = dt
			}
			if len(rec) > 0 {
				reviews = append(reviews, rec)
			}
		}
		if len(reviews) == 0 && prodName == "" && avgRating == "" {
			return nil, false
		}
		title := firstNonEmptyWave2a(prodName, ExtractSlugTitleFromURL(origURL))
		if title == "" {
			return nil, false
		}
		return formatReviewsCommon(title, avgRating, totalCount, reviews, truncated), true
	}

	// 2. Junip (`product_reviews[]` or `product{}` or `display_settings`)
	if jRevs, okJR := obj["product_reviews"].([]any); okJR {
		prodName := ""
		var reviews []map[string]any
		truncated := false
		for _, rr := range jRevs {
			if len(reviews) >= maxWave2aExtractRecords {
				truncated = true
				break
			}
			rm, okRM := rr.(map[string]any)
			if !okRM {
				continue
			}
			if prodName == "" {
				prodName = wave2aPlain(rm["target_title"], 240)
			}
			rec := make(map[string]any)
			if id := wave2aPlain(rm["id"], 80); id != "" {
				rec["id"] = id
			}
			if t := wave2aPlain(rm["title"], 200); t != "" {
				rec["title"] = t
			}
			if txt := wave2aPlain(rm["body"], wave2aCompactRecordChars); txt != "" {
				rec["text"] = txt
			}
			if rat := normalizeRating1To5Wave2b(rm["rating"]); rat != "" {
				rec["rating"] = rat
			}
			if au := firstNonEmptyWave2a(wave2aPlain(rm["author"], 120), wave2aPlain(rm["respondent_display_name"], 120)); au != "" {
				rec["author"] = au
			}
			if dt := normalizeDateWave2b(jsonScalarToString(rm["created_at"])); dt != "" {
				rec["date"] = dt
			}
			if len(rec) > 0 {
				reviews = append(reviews, rec)
			}
		}
		if len(reviews) == 0 && prodName == "" {
			return nil, false
		}
		title := firstNonEmptyWave2a(prodName, ExtractSlugTitleFromURL(origURL))
		if title == "" {
			return nil, false
		}
		return formatReviewsCommon(title, "", len(jRevs), reviews, truncated), true
	}
	if jProd, okJP := obj["product"].(map[string]any); okJP {
		prodName := wave2aPlain(jProd["title"], 240)
		avgRating := normalizeRating1To5Wave2b(jProd["rating_average"])
		rc := 0
		if f, okF := jsonValueToFloat(jProd["rating_count"]); okF && f >= 0 {
			rc = int(f)
		}
		if prodName == "" && avgRating == "" && rc == 0 {
			return nil, false
		}
		title := firstNonEmptyWave2a(prodName, ExtractSlugTitleFromURL(origURL))
		if title == "" {
			return nil, false
		}
		return formatReviewsCommon(title, avgRating, rc, nil, false), true
	}
	if obj["display_settings"] != nil || obj["store"] != nil {
		return formatJunipDisplaySettingsJSON(obj, origURL)
	}

	// 3. Loox (`reviews[]` with `reviewer.name` or `totalReviews`/`averageRating`)
	if lRevs, okLR := obj["reviews"].([]any); okLR {
		prodName := wave2aPlain(obj["productName"], 240)
		avgRating := normalizeRating1To5Wave2b(obj["averageRating"])
		totalCount := len(lRevs)
		if pag, okP := obj["pagination"].(map[string]any); okP {
			if tot, okT := jsonValueToFloat(pag["total"]); okT && tot >= 0 {
				totalCount = int(tot)
			}
		} else if tr, okTR := jsonValueToFloat(obj["totalReviews"]); okTR && tr >= 0 {
			totalCount = int(tr)
		}
		var reviews []map[string]any
		truncated := false
		for _, rr := range lRevs {
			if len(reviews) >= maxWave2aExtractRecords {
				truncated = true
				break
			}
			rm, okRM := rr.(map[string]any)
			if !okRM {
				continue
			}
			rec := make(map[string]any)
			if id := wave2aPlain(rm["id"], 80); id != "" {
				rec["id"] = id
			}
			if t := wave2aPlain(rm["title"], 200); t != "" {
				rec["title"] = t
			}
			if txt := firstNonEmptyWave2a(wave2aPlain(rm["body"], wave2aCompactRecordChars), wave2aPlain(rm["text"], wave2aCompactRecordChars)); txt != "" {
				rec["text"] = txt
			}
			if rat := normalizeRating1To5Wave2b(rm["rating"]); rat != "" {
				rec["rating"] = rat
			}
			revObj, _ := rm["reviewer"].(map[string]any)
			if au := firstNonEmptyWave2a(wave2aPlain(revObj["name"], 120), wave2aPlain(rm["author"], 120)); au != "" {
				rec["author"] = au
			}
			if dt := firstNonEmptyWave2a(normalizeDateWave2b(jsonScalarToString(rm["date"])), normalizeDateWave2b(jsonScalarToString(rm["created_at"]))); dt != "" {
				rec["date"] = dt
			}
			if len(rec) > 0 {
				reviews = append(reviews, rec)
			}
		}
		if len(reviews) == 0 && prodName == "" && avgRating == "" {
			return nil, false
		}
		title := firstNonEmptyWave2a(prodName, ExtractSlugTitleFromURL(origURL))
		if title == "" {
			return nil, false
		}
		return formatReviewsCommon(title, avgRating, totalCount, reviews, truncated), true
	}
	if obj["totalReviews"] != nil || obj["averageRating"] != nil {
		avgRating := normalizeRating1To5Wave2b(obj["averageRating"])
		rc := 0
		if tr, okTR := jsonValueToFloat(obj["totalReviews"]); okTR && tr >= 0 {
			rc = int(tr)
		}
		if avgRating == "" && rc == 0 {
			return nil, false
		}
		title := firstNonEmptyWave2a(wave2aPlain(obj["productName"], 240), ExtractSlugTitleFromURL(origURL))
		if title == "" {
			return nil, false
		}
		return formatReviewsCommon(title, avgRating, rc, nil, false), true
	}

	return nil, false
}

func normalizeJunipStoreURLWave2b(raw any, origURL string) string {
	s := strings.TrimSpace(jsonScalarToString(raw))
	if s == "" {
		return ""
	}
	if !strings.Contains(s, "://") && !strings.Contains(s, ":") && strings.Contains(s, ".") && !strings.HasPrefix(s, "/") {
		s = "https://" + s
	}
	return SanitizeSchemaHTTPSURL(s, origURL)
}

func formatJunipDisplaySettingsJSON(obj map[string]any, origURL string) (*DeclarativeFormattedDoc, bool) {
	var dsItems []map[string]any
	switch rawDS := obj["display_settings"].(type) {
	case []any:
		for _, item := range rawDS {
			if m, ok := item.(map[string]any); ok && len(m) > 0 {
				dsItems = append(dsItems, m)
			}
		}
	case map[string]any:
		if len(rawDS) > 0 {
			dsItems = append(dsItems, rawDS)
		}
	}

	storeObj, _ := obj["store"].(map[string]any)
	if len(storeObj) == 0 {
		for _, ds := range dsItems {
			if nestedStore, ok := ds["store"].(map[string]any); ok && len(nestedStore) > 0 {
				storeObj = nestedStore
				break
			}
		}
	}

	storeName := ""
	storeDesc := ""
	storeURL := ""
	locale := ""
	avgRating := ""
	ratingCount := 0
	hasRatingCount := false
	recPct := -1.0
	recCount := 0
	hasRecCount := false
	if len(storeObj) > 0 {
		storeName = firstNonEmptyWave2a(wave2aPlain(storeObj["name"], 240), wave2aPlain(storeObj["slug"], 120))
		storeDesc = wave2aPlain(storeObj["profile_description"], 400)
		storeURL = normalizeJunipStoreURLWave2b(storeObj["url"], origURL)
		locale = wave2aPlain(storeObj["primary_locale"], 32)
		avgRating = normalizeRating1To5Wave2b(storeObj["rating_average"])
		if rc, okRC := jsonValueToFloat(storeObj["rating_count"]); okRC && !math.IsNaN(rc) && !math.IsInf(rc, 0) && rc >= 0 {
			ratingCount = int(rc)
			hasRatingCount = true
		}
		if rp, okRP := jsonValueToFloat(storeObj["recommended_percentage"]); okRP && !math.IsNaN(rp) && !math.IsInf(rp, 0) && rp >= 0 && rp <= 100 {
			recPct = math.Round(rp*10) / 10
		}
		if rcnt, okRCNT := jsonValueToFloat(storeObj["recommended_count"]); okRCNT && !math.IsNaN(rcnt) && !math.IsInf(rcnt, 0) && rcnt >= 0 {
			recCount = int(rcnt)
			hasRecCount = true
		}
	}

	var recs []map[string]any
	var rows [][]string
	truncated := false
	for _, ds := range dsItems {
		if len(recs) >= maxWave2aExtractRecords {
			truncated = true
			break
		}
		rec := make(map[string]any)
		if id := wave2aPlain(ds["id"], 80); id != "" {
			rec["id"] = id
		}
		if sid := wave2aPlain(ds["store_id"], 80); sid != "" {
			rec["storeId"] = sid
		}
		itemStore, _ := ds["store"].(map[string]any)
		if len(itemStore) == 0 {
			itemStore = storeObj
		}
		itemStoreName := ""
		itemAvg := ""
		if len(itemStore) > 0 {
			itemStoreName = firstNonEmptyWave2a(wave2aPlain(itemStore["name"], 240), wave2aPlain(itemStore["slug"], 120))
			if itemStoreName != "" {
				rec["storeName"] = itemStoreName
			}
			itemAvg = normalizeRating1To5Wave2b(itemStore["rating_average"])
			if itemAvg != "" {
				rec["rating"] = itemAvg
			}
			if rc, okRC := jsonValueToFloat(itemStore["rating_count"]); okRC && !math.IsNaN(rc) && !math.IsInf(rc, 0) && rc >= 0 {
				rec["ratingCount"] = int(rc)
			}
			if u := normalizeJunipStoreURLWave2b(itemStore["url"], origURL); u != "" {
				rec["url"] = u
			}
		}
		layout := wave2aPlain(ds["review_feed_layout"], 64)
		if layout != "" {
			rec["reviewFeedLayout"] = layout
		}
		sortOrder := wave2aPlain(ds["review_sort_order"], 64)
		if sortOrder != "" {
			rec["reviewSortOrder"] = sortOrder
		}
		pageSizeStr := "-"
		if ps, okPS := jsonValueToFloat(ds["review_page_size"]); okPS && !math.IsNaN(ps) && !math.IsInf(ps, 0) && ps >= 0 {
			psInt := int(ps)
			rec["reviewPageSize"] = psInt
			pageSizeStr = strconv.Itoa(psInt)
		}
		if v, okB := ds["onsite_enabled"].(bool); okB {
			rec["onsiteEnabled"] = v
		}
		if v, okB := ds["review_media_enabled"].(bool); okB {
			rec["reviewMediaEnabled"] = v
		}
		if v, okB := ds["search_enabled"].(bool); okB {
			rec["searchEnabled"] = v
		}
		if dt := normalizeDateWave2b(jsonScalarToString(ds["updated_at"])); dt != "" {
			rec["updatedAt"] = dt
		}
		if len(rec) > 0 {
			recs = append(recs, rec)
			rows = append(rows, []string{
				firstNonEmptyWave2a(escapeDeclMarkdownBrackets(itemStoreName), wave2aPlain(ds["id"], 40), "-"),
				firstNonEmptyWave2a(layout, "-"),
				firstNonEmptyWave2a(sortOrder, "-"),
				pageSizeStr,
				firstNonEmptyWave2a(itemAvg, "-"),
			})
		}
	}

	if len(recs) == 0 && len(storeObj) > 0 && (storeName != "" || avgRating != "" || ratingCount > 0) {
		rec := make(map[string]any)
		if id := wave2aPlain(storeObj["id"], 80); id != "" {
			rec["id"] = id
		}
		if storeName != "" {
			rec["storeName"] = storeName
		}
		if avgRating != "" {
			rec["rating"] = avgRating
		}
		if hasRatingCount {
			rec["ratingCount"] = ratingCount
		}
		if storeURL != "" {
			rec["url"] = storeURL
		}
		if len(rec) > 0 {
			recs = append(recs, rec)
		}
	}

	if len(recs) == 0 && storeName == "" && avgRating == "" && ratingCount == 0 {
		return nil, false
	}

	title := firstNonEmptyWave2a(storeName, ExtractSlugTitleFromURL(origURL))
	if title == "" {
		return nil, false
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	if storeDesc != "" {
		blocks = append(blocks, escapeDeclMarkdownBrackets(storeDesc))
	}
	var bullets []string
	if storeURL != "" {
		bullets = append(bullets, "- **Website**: "+storeURL)
	}
	if locale != "" {
		bullets = append(bullets, "- **Locale**: "+escapeDeclMarkdownBrackets(locale))
	}
	if avgRating != "" {
		bullets = append(bullets, "- **Average Rating**: "+avgRating)
	}
	if hasRatingCount {
		bullets = append(bullets, fmt.Sprintf("- **Total Reviews**: %d", ratingCount))
	}
	if recPct >= 0 {
		recLine := fmt.Sprintf("- **Recommended**: %.1f%%", recPct)
		if hasRecCount {
			recLine += fmt.Sprintf(" (%d)", recCount)
		}
		bullets = append(bullets, recLine)
	}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if len(rows) > 0 {
		blocks = append(blocks, "## Display Settings\n\n"+formatDeclarativeGFMTable([]string{"Store", "Layout", "Sort Order", "Page Size", "Average Rating"}, rows))
	}

	var links []string
	if storeURL != "" {
		links = append(links, storeURL)
	}
	totalItems := len(dsItems)
	if totalItems == 0 {
		totalItems = len(recs)
	}
	outDoc := &DeclarativeFormattedDoc{
		Title:       title,
		Description: storeDesc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     recs,
		Total:       wave2aIntPtr(totalItems),
		Returned:    wave2aIntPtr(len(recs)),
	}
	if truncated || totalItems > len(recs) {
		outDoc.Truncated = wave2aBoolPtr(true)
		outDoc.NextCursor = strconv.Itoa(len(recs))
	}
	return outDoc, true
}

// #29 trustpilot
func runTrustpilotHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	if ctx == nil || strings.TrimSpace(ctx.rawHTML) == "" {
		return nil
	}

	// 1. Primary: `<script id="__NEXT_DATA__">`
	if nextJSON := extractNextDataJSONDeclHTML(ctx.rawHTML); nextJSON != "" {
		if parsed, okP := decodeJSONWithNumbers([]byte(nextJSON)); okP {
			if root, okM := parsed.(map[string]any); okM {
				if props, okPr := root["props"].(map[string]any); okPr {
					if pp, okPP := props["pageProps"].(map[string]any); okPP {
						if sc, okSC := jsonValueToFloat(pp["statusCode"]); okSC && sc >= 400 {
							return nil
						}
						if nf, okNF := pp["notFound"].(bool); okNF && nf {
							return nil
						}
						if ie, okIE := pp["isError"].(bool); okIE && ie {
							return nil
						}
						if isWave2bJSONErrorObject(pp) {
							return nil
						}
						if res := formatTrustpilotPageProps(pp, ctx.baseURL, extractorID); res != nil {
							return res
						}
					}
				}
			}
		}
	}

	// 2. Fallback: JSON-LD (`Organization` / `LocalBusiness` / `AggregateRating` / `Review`)
	ldObjs := ExtractJSONLDObjects(ctx.rawHTML, 50)
	var bizName string
	var bizWebsite string
	var avgRating string
	totalCount := 0
	var reviews []map[string]any

	for _, ld := range ldObjs {
		t := strings.ToLower(jsonScalarToString(ld["@type"]))
		if strings.Contains(t, "organization") || strings.Contains(t, "localbusiness") || strings.Contains(t, "store") || strings.Contains(t, "product") {
			if bizName == "" {
				bizName = wave2aPlain(ld["name"], 240)
			}
			if bizWebsite == "" {
				bizWebsite = SanitizeSchemaHTTPSURL(ld["sameAs"], ctx.baseURL)
			}
			if agg, okA := ld["aggregateRating"].(map[string]any); okA {
				if avgRating == "" {
					avgRating = normalizeRating1To5Wave2b(agg["ratingValue"])
				}
				if totalCount == 0 {
					if rc, okRC := jsonValueToFloat(agg["reviewCount"]); okRC && rc >= 0 {
						totalCount = int(rc)
					} else if rc2, okRC2 := jsonValueToFloat(agg["ratingCount"]); okRC2 && rc2 >= 0 {
						totalCount = int(rc2)
					}
				}
			}
			if revs, okR := ld["review"].([]any); okR {
				for _, rr := range revs {
					if len(reviews) >= maxWave2aExtractRecords {
						break
					}
					if rm, okRM := rr.(map[string]any); okRM {
						if rec := trustpilotReviewFromJSONLD(rm); len(rec) > 0 {
							reviews = append(reviews, rec)
						}
					}
				}
			}
		} else if strings.Contains(t, "review") {
			if len(reviews) < maxWave2aExtractRecords {
				if rec := trustpilotReviewFromJSONLD(ld); len(rec) > 0 {
					reviews = append(reviews, rec)
				}
			}
		}
	}

	if bizName == "" || (avgRating == "" && totalCount == 0 && len(reviews) == 0) {
		return nil
	}
	if totalCount == 0 {
		totalCount = len(reviews)
	}
	doc := formatReviewsCommon(bizName, avgRating, totalCount, reviews, totalCount > len(reviews))
	var links []string
	if bizWebsite != "" {
		links = append(links, bizWebsite)
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       doc.Title,
		Markdown:    doc.Markdown,
		Links:       links,
		Records:     doc.Records,
		Total:       doc.Total,
		Returned:    doc.Returned,
		Truncated:   doc.Truncated,
		NextCursor:  doc.NextCursor,
	}
}

func extractNextDataJSONDeclHTML(rawHTML string) string {
	pos := 0
	limit := len(rawHTML)
	if limit > 2*1024*1024 {
		limit = 2 * 1024 * 1024
	}
	scan := rawHTML[:limit]
	for pos < len(scan) {
		open, ok := findOpenTagLinearDeclHTML(scan, "script", func(attrStr string) bool {
			idVal, hasID := getAttrValueLinearDeclHTML(attrStr, "id")
			return hasID && strings.TrimSpace(idVal) == "__NEXT_DATA__"
		}, pos)
		if !ok {
			return ""
		}
		if open.selfClosing {
			pos = open.openEnd
			continue
		}
		closeStart, closeEnd, okClose := findCloseTagLinearDeclHTML(scan, "script", open.openEnd)
		if !okClose {
			return ""
		}
		if closeStart > open.openEnd && closeStart-open.openEnd <= 2*1024*1024 {
			return strings.TrimSpace(scan[open.openEnd:closeStart])
		}
		pos = closeEnd
	}
	return ""
}

func formatTrustpilotPageProps(pp map[string]any, baseURL, extractorID string) *DeclarativePostFetchResult {
	bu, _ := pp["businessUnit"].(map[string]any)
	rawRevs, _ := pp["reviews"].([]any)
	if bu == nil && len(rawRevs) == 0 {
		return nil
	}
	bizName := firstNonEmptyWave2a(
		wave2aPlain(bu["displayName"], 240),
		wave2aPlain(bu["identifyingName"], 240),
	)
	avgRating := firstNonEmptyWave2a(
		normalizeRating1To5Wave2b(bu["trustScore"]),
		normalizeRating1To5Wave2b(bu["stars"]),
	)
	totalCount := len(rawRevs)
	if nr, okNR := bu["numberOfReviews"].(map[string]any); okNR {
		if tot, okT := jsonValueToFloat(nr["total"]); okT && tot >= 0 {
			totalCount = int(tot)
		}
	} else if rc, okRC := jsonValueToFloat(bu["reviewCount"]); okRC && rc >= 0 {
		totalCount = int(rc)
	}
	bizWebsite := SanitizeSchemaHTTPSURL(bu["websiteUrl"], baseURL)

	var reviews []map[string]any
	truncated := false
	for _, rr := range rawRevs {
		if len(reviews) >= maxWave2aExtractRecords {
			truncated = true
			break
		}
		rm, okRM := rr.(map[string]any)
		if !okRM {
			continue
		}
		rec := make(map[string]any)
		if id := wave2aPlain(rm["id"], 80); id != "" {
			rec["id"] = id
		}
		if t := wave2aPlain(rm["title"], 200); t != "" {
			rec["title"] = t
		}
		if txt := wave2aPlain(rm["text"], wave2aCompactRecordChars); txt != "" {
			rec["text"] = txt
		}
		if rat := normalizeRating1To5Wave2b(rm["rating"]); rat != "" {
			rec["rating"] = rat
		}
		cons, _ := rm["consumer"].(map[string]any)
		if au := wave2aPlain(cons["displayName"], 120); au != "" {
			rec["author"] = au
		}
		datesObj, _ := rm["dates"].(map[string]any)
		if dt := firstNonEmptyWave2a(
			normalizeDateWave2b(jsonScalarToString(datesObj["publishedDate"])),
			normalizeDateWave2b(jsonScalarToString(datesObj["experiencedDate"])),
		); dt != "" {
			rec["date"] = dt
		}
		if len(rec) > 0 {
			reviews = append(reviews, rec)
		}
	}
	if bizName == "" && len(reviews) == 0 {
		return nil
	}
	title := firstNonEmptyWave2a(bizName, ExtractSlugTitleFromURL(baseURL))
	if title == "" {
		return nil
	}
	doc := formatReviewsCommon(title, avgRating, totalCount, reviews, truncated)
	var links []string
	if bizWebsite != "" {
		links = append(links, bizWebsite)
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       doc.Title,
		Markdown:    doc.Markdown,
		Links:       links,
		Records:     doc.Records,
		Total:       doc.Total,
		Returned:    doc.Returned,
		Truncated:   doc.Truncated,
		NextCursor:  doc.NextCursor,
	}
}

func trustpilotReviewFromJSONLD(rm map[string]any) map[string]any {
	rec := make(map[string]any)
	if t := firstNonEmptyWave2a(wave2aPlain(rm["headline"], 200), wave2aPlain(rm["name"], 200)); t != "" {
		rec["title"] = t
	}
	if txt := wave2aPlain(rm["reviewBody"], wave2aCompactRecordChars); txt != "" {
		rec["text"] = txt
	}
	if rr, okRR := rm["reviewRating"].(map[string]any); okRR {
		if rat := normalizeRating1To5Wave2b(rr["ratingValue"]); rat != "" {
			rec["rating"] = rat
		}
	}
	if am, okAM := rm["author"].(map[string]any); okAM {
		if au := wave2aPlain(am["name"], 120); au != "" {
			rec["author"] = au
		}
	} else if au := wave2aPlain(rm["author"], 120); au != "" {
		rec["author"] = au
	}
	if dt := normalizeDateWave2b(jsonScalarToString(rm["datePublished"])); dt != "" {
		rec["date"] = dt
	}
	return rec
}

// #34 dealer-locator-pack (Bullseye, Storepoint, MetaLocator, Where2GetIt)
func formatDealerLocatorPackJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	var rawLocs []any
	totalHint := 0

	switch v := parsed.(type) {
	case []any:
		rawLocs = v
	case map[string]any:
		if isWave2bJSONErrorObject(v) {
			return nil, false
		}
		if tr, okTR := jsonValueToFloat(v["TotalResults"]); okTR && tr >= 0 {
			totalHint = int(tr)
		}
		if rl, okRL := v["ResultList"].([]any); okRL {
			rawLocs = rl
		} else if locs, okL := v["Locations"].([]any); okL {
			rawLocs = locs
		} else if dataObj, okD := v["data"].(map[string]any); okD {
			if locs, okL := dataObj["locations"].([]any); okL {
				rawLocs = locs
			}
		} else if resObj, okR := v["results"].(map[string]any); okR {
			if locs, okL := resObj["locations"].([]any); okL {
				rawLocs = locs
			}
		} else if resArr, okRA := v["results"].([]any); okRA {
			rawLocs = resArr
		} else if respObj, okRP := v["response"].(map[string]any); okRP {
			if col, okC := respObj["collection"].([]any); okC {
				rawLocs = col
			}
		} else if col, okC := v["collection"].([]any); okC {
			rawLocs = col
		} else if locs, okL := v["locations"].([]any); okL {
			rawLocs = locs
		}
	default:
		return nil, false
	}

	if len(rawLocs) == 0 {
		return nil, false
	}
	if totalHint < len(rawLocs) {
		totalHint = len(rawLocs)
	}

	var recs []map[string]any
	var rows [][]string
	var links []string
	truncated := false
	for _, rl := range rawLocs {
		if len(recs) >= maxWave2aExtractRecords {
			truncated = true
			break
		}
		lm, okLM := rl.(map[string]any)
		if !okLM {
			continue
		}
		id := firstNonEmptyWave2a(wave2aPlain(lm["id"], 80), wave2aPlain(lm["Id"], 80), wave2aPlain(lm["ID"], 80))
		name := firstNonEmptyWave2a(
			wave2aPlain(lm["name"], 200),
			wave2aPlain(lm["Name"], 200),
			wave2aPlain(lm["Title"], 200),
			wave2aPlain(lm["title"], 200),
			wave2aPlain(lm["store_name"], 200),
		)
		if name == "" {
			continue
		}
		addr := firstNonEmptyWave2a(
			wave2aPlain(lm["address"], 200),
			wave2aPlain(lm["Address"], 200),
			wave2aPlain(lm["Address1"], 200),
			wave2aPlain(lm["address1"], 200),
			wave2aPlain(lm["address_line_1"], 200),
			wave2aPlain(lm["street"], 200),
		)
		city := firstNonEmptyWave2a(wave2aPlain(lm["city"], 100), wave2aPlain(lm["City"], 100))
		state := firstNonEmptyWave2a(wave2aPlain(lm["state"], 80), wave2aPlain(lm["State"], 80), wave2aPlain(lm["region"], 80), wave2aPlain(lm["province"], 80))
		postal := firstNonEmptyWave2a(
			wave2aPlain(lm["postal_code"], 40),
			wave2aPlain(lm["postalCode"], 40),
			wave2aPlain(lm["PostalCode"], 40),
			wave2aPlain(lm["PostCode"], 40),
			wave2aPlain(lm["postcode"], 40),
			wave2aPlain(lm["postalcode"], 40),
			wave2aPlain(lm["zip"], 40),
		)
		country := firstNonEmptyWave2a(wave2aPlain(lm["country"], 40), wave2aPlain(lm["Country"], 40), wave2aPlain(lm["country_code"], 40))
		phone := firstNonEmptyWave2a(wave2aPlain(lm["phone"], 60), wave2aPlain(lm["Phone"], 60), wave2aPlain(lm["PhoneNumber"], 60), wave2aPlain(lm["phone_number"], 60))
		siteURL := SanitizeSchemaHTTPSURL(firstNonEmptyWave2a(
			wave2aPlain(lm["url"], 400),
			wave2aPlain(lm["URL"], 400),
			wave2aPlain(lm["website"], 400),
			wave2aPlain(lm["WebSite"], 400),
			wave2aPlain(lm["websiteUrl"], 400),
		), origURL)
		latRaw := lm["lat"]
		if latRaw == nil {
			latRaw = lm["latitude"]
		}
		if latRaw == nil {
			latRaw = lm["Latitude"]
		}
		lngRaw := lm["lng"]
		if lngRaw == nil {
			lngRaw = lm["lon"]
		}
		if lngRaw == nil {
			lngRaw = lm["longitude"]
		}
		if lngRaw == nil {
			lngRaw = lm["Longitude"]
		}
		lat, lng, hasCoords := parseValidLatLngWave2b(latRaw, lngRaw)

		if siteURL != "" {
			links = append(links, siteURL)
		}
		rec := map[string]any{"name": name}
		if id != "" {
			rec["id"] = id
		}
		if addr != "" {
			rec["address"] = addr
		}
		if city != "" {
			rec["city"] = city
		}
		if state != "" {
			rec["state"] = state
		}
		if postal != "" {
			rec["postalCode"] = postal
		}
		if country != "" {
			rec["country"] = country
		}
		if phone != "" {
			rec["phone"] = phone
		}
		if siteURL != "" {
			rec["url"] = siteURL
		}
		if hasCoords {
			rec["lat"] = lat
			rec["lng"] = lng
		}
		recs = append(recs, rec)
		cityState := strings.TrimSpace(strings.Trim(fmt.Sprintf("%s, %s %s", city, state, postal), ", "))
		coordStr := "-"
		if hasCoords {
			coordStr = fmt.Sprintf("%.5f, %.5f", lat, lng)
		}
		rows = append(rows, []string{
			escapeDeclMarkdownBrackets(name),
			firstNonEmptyWave2a(addr, "-"),
			firstNonEmptyWave2a(cityState, "-"),
			firstNonEmptyWave2a(phone, "-"),
			coordStr,
		})
	}
	if len(recs) == 0 {
		return nil, false
	}
	title := firstNonEmptyWave2a(wave2aPlain(recs[0]["name"], 200), ExtractSlugTitleFromURL(origURL))
	if title == "" {
		return nil, false
	}
	md := "# " + escapeDeclMarkdownBrackets(title) + "\n\n" +
		fmt.Sprintf("- **Locations**: %d\n\n", totalHint) +
		"## Locations\n\n" +
		formatDeclarativeGFMTable([]string{"Name", "Address", "City / State / Postal", "Phone", "Coordinates"}, rows)
	outDoc := &DeclarativeFormattedDoc{
		Title:    title,
		Markdown: md,
		Links:    links,
		Records:  recs,
		Total:    wave2aIntPtr(totalHint),
		Returned: wave2aIntPtr(len(recs)),
	}
	if truncated || totalHint > len(recs) {
		outDoc.Truncated = wave2aBoolPtr(true)
		outDoc.NextCursor = strconv.Itoa(len(recs))
	}
	return outDoc, true
}

// #35 google-my-maps-kml
func formatKMLPlacemarksGo(rawBody, origURL string) (*DeclarativeFormattedDoc, bool) {
	clean := stripInvisibleAndNUL(rawBody)
	if strings.TrimSpace(clean) == "" || isLikelyHTMLSoft404(clean) {
		return nil, false
	}
	head := clean
	if len(head) > 32_768 {
		head = head[:32_768]
	}
	headLow := strings.ToLower(head)
	if !strings.Contains(headLow, "<kml") && !strings.Contains(headLow, "<placemark") {
		return nil, false
	}

	type kmlPlacemark struct {
		name      string
		folder    string
		desc      string
		coordsRaw string
		extData   map[string]string
		links     []string
	}

	var stack []string
	var folderNames []string
	var docName string
	var docDesc string
	var curPM *kmlPlacemark
	var curDataName string
	var textBuf strings.Builder
	capturingText := false
	capturingTarget := ""

	var allPlacemarks []kmlPlacemark
	tokens := 0
	scannedPlacemarks := 0
	validCountSoFar := 0

	unescapeKMLText := func(s string) string {
		if strings.IndexByte(s, '&') >= 0 {
			return stdhtml.UnescapeString(s)
		}
		return s
	}

	flushCaptured := func() {
		if !capturingText {
			return
		}
		rawVal := textBuf.String()
		switch capturingTarget {
		case "name:document":
			if docName == "" {
				docName = SanitizeSchemaPlainField(rawVal, 240)
			}
		case "name:folder":
			if len(folderNames) > 0 && folderNames[len(folderNames)-1] == "" {
				folderNames[len(folderNames)-1] = SanitizeSchemaPlainField(rawVal, 160)
			}
		case "name:placemark":
			if curPM != nil && curPM.name == "" {
				curPM.name = SanitizeSchemaPlainField(rawVal, 200)
			}
		case "desc:document":
			if docDesc == "" {
				docDesc = SanitizeSchemaPlainField(stripTagsInlineLinear(rawVal), 400)
			}
		case "desc:placemark":
			if curPM != nil && curPM.desc == "" {
				if validCountSoFar < maxWave2aExtractRecords {
					curPM.desc = SanitizeSchemaPlainField(stripTagsInlineLinear(rawVal), 320)
				} else if strings.TrimSpace(rawVal) != "" {
					curPM.desc = "1"
				}
			}
		case "coords":
			if curPM != nil && curPM.coordsRaw == "" {
				curPM.coordsRaw = strings.TrimSpace(rawVal)
			}
		case "data_value":
			if curPM != nil && curDataName != "" {
				if validCountSoFar < maxWave2aExtractRecords {
					cleanVal := SanitizeSchemaPlainField(stripTagsInlineLinear(rawVal), 200)
					if cleanVal != "" {
						if strings.EqualFold(curDataName, "gx_media_links") {
							for _, part := range strings.Fields(cleanVal) {
								if safeU := SanitizeSchemaHTTPSURL(part, origURL); safeU != "" {
									curPM.links = append(curPM.links, safeU)
								}
							}
						} else {
							if curPM.extData == nil {
								curPM.extData = make(map[string]string)
							}
							if len(curPM.extData) < wave2bMaxExtDataKeys {
								curPM.extData[curDataName] = cleanVal
							}
						}
					}
				} else if strings.TrimSpace(rawVal) != "" {
					if curPM.extData == nil {
						curPM.extData = map[string]string{"_": "1"}
					}
				}
				curDataName = ""
			}
		}
		capturingText = false
		capturingTarget = ""
		textBuf.Reset()
	}

	extractAttrNameXML := func(attrStr string) string {
		if attrStr == "" {
			return ""
		}
		attrs := parseHTMLTagAttrsGo("<x " + attrStr + ">")
		return attrs["name"]
	}

	pos := 0
	n := len(clean)
	for pos < n && tokens < wave2bMaxKMLTokens {
		ltRel := strings.IndexByte(clean[pos:], '<')
		if ltRel < 0 {
			if capturingText && textBuf.Len() < 16_384 {
				textBuf.WriteString(unescapeKMLText(clean[pos:]))
			}
			break
		}
		if ltRel > 0 && capturingText && textBuf.Len() < 16_384 {
			textBuf.WriteString(unescapeKMLText(clean[pos : pos+ltRel]))
		}
		lt := pos + ltRel
		if lt+1 >= n {
			break
		}
		c1 := clean[lt+1]
		if c1 == '!' {
			if lt+3 < n && clean[lt+2] == '-' && clean[lt+3] == '-' {
				endRel := strings.Index(clean[lt+4:], "-->")
				if endRel < 0 {
					break
				}
				pos = lt + 4 + endRel + 3
				tokens++
				continue
			}
			if lt+8 < n && strings.HasPrefix(clean[lt+2:], "[CDATA[") {
				endRel := strings.Index(clean[lt+9:], "]]>")
				if endRel < 0 {
					break
				}
				if capturingText && textBuf.Len() < 16_384 {
					rem := 16_384 - textBuf.Len()
					chunk := clean[lt+9 : lt+9+endRel]
					if len(chunk) > rem {
						chunk = chunk[:rem]
					}
					textBuf.WriteString(chunk)
				}
				pos = lt + 9 + endRel + 3
				tokens++
				continue
			}
			gtRel := strings.IndexByte(clean[lt+2:], '>')
			if gtRel < 0 {
				break
			}
			pos = lt + 2 + gtRel + 1
			tokens++
			continue
		}
		if c1 == '?' {
			endRel := strings.Index(clean[lt+2:], "?>")
			if endRel < 0 {
				gtRel := strings.IndexByte(clean[lt+2:], '>')
				if gtRel < 0 {
					break
				}
				pos = lt + 2 + gtRel + 1
			} else {
				pos = lt + 2 + endRel + 2
			}
			tokens++
			continue
		}

		isClosing := false
		nameStart := lt + 1
		if c1 == '/' {
			isClosing = true
			nameStart++
		}
		p := nameStart
		colonPos := -1
		for p < n {
			b := clean[p]
			if b == ':' {
				colonPos = p
				p++
			} else if (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '-' || b == '_' {
				p++
			} else {
				break
			}
		}
		localStart := nameStart
		if colonPos >= nameStart {
			localStart = colonPos + 1
		}
		fullTag := clean[nameStart:p]
		local := internLowerTagNameFullDocGo(clean[localStart:p])

		// Quote-aware scan to '>'
		j := p
		var quote byte
		for j < n {
			b := clean[j]
			if quote != 0 {
				if qRel := strings.IndexByte(clean[j:], quote); qRel >= 0 {
					j += qRel
					quote = 0
				} else {
					j = n
					break
				}
			} else {
				if b == '"' || b == '\'' {
					quote = b
				} else if b == '>' {
					break
				}
			}
			j++
		}
		if j >= n {
			break
		}
		tagEnd := j + 1
		pos = tagEnd
		tokens++

		if isClosing {
			flushCaptured()
			switch local {
			case "placemark":
				if curPM != nil {
					scannedPlacemarks++
					if len(allPlacemarks) < wave2bMaxKMLScanCap {
						allPlacemarks = append(allPlacemarks, *curPM)
						if validCountSoFar < maxWave2aExtractRecords {
							_, _, hasC := parseKMLCoordinatesWave2b(curPM.coordsRaw)
							if curPM.name != "" || hasC || curPM.desc != "" || len(curPM.extData) > 0 {
								validCountSoFar++
							}
						}
					}
					curPM = nil
				}
			case "folder":
				if len(folderNames) > 0 {
					folderNames = folderNames[:len(folderNames)-1]
				}
			}
			for idx := len(stack) - 1; idx >= 0; idx-- {
				if stack[idx] == local {
					stack = stack[:idx]
					break
				}
			}
			continue
		}

		selfClosing := j > p && clean[j-1] == '/'
		attrEnd := j
		if selfClosing {
			attrEnd--
		}
		attrStr := ""
		if attrEnd > p {
			attrStr = clean[p:attrEnd]
		}

		// Skip heavy geometry & style subtrees that never contain Placemarks/Folders/Data
		if !selfClosing && (local == "style" || local == "stylemap" || local == "linestring" || local == "polygon" || local == "linearring" || local == "multigeometry" || local == "lookat" || local == "camera") {
			closeIdx := findNextValidCloseTagFoldGo(clean, "</"+strings.ToLower(fullTag), tagEnd)
			if closeIdx >= 0 {
				if closeGt := strings.IndexByte(clean[closeIdx:], '>'); closeGt >= 0 {
					pos = closeIdx + closeGt + 1
					continue
				}
			}
		}

		if len(stack) >= wave2bMaxKMLDepth {
			continue
		}
		parent := ""
		if len(stack) > 0 {
			parent = stack[len(stack)-1]
		}
		if !selfClosing {
			stack = append(stack, local)
		}

		switch local {
		case "folder":
			if !selfClosing {
				folderNames = append(folderNames, "")
			}
		case "placemark":
			if !selfClosing && scannedPlacemarks < wave2bMaxKMLScanCap {
				fName := ""
				for i := len(folderNames) - 1; i >= 0; i-- {
					if folderNames[i] != "" {
						fName = folderNames[i]
						break
					}
				}
				curPM = &kmlPlacemark{folder: fName}
			}
		case "name":
			if !selfClosing && (parent == "document" || parent == "folder" || (parent == "placemark" && curPM != nil)) {
				capturingText = true
				capturingTarget = "name:" + parent
				textBuf.Reset()
			}
		case "description":
			if !selfClosing && (parent == "document" || (parent == "placemark" && curPM != nil)) {
				capturingText = true
				capturingTarget = "desc:" + parent
				textBuf.Reset()
			}
		case "coordinates":
			if !selfClosing && curPM != nil && parent == "point" {
				capturingText = true
				capturingTarget = "coords"
				textBuf.Reset()
			}
		case "data":
			if !selfClosing && curPM != nil {
				curDataName = SanitizeSchemaPlainField(extractAttrNameXML(attrStr), 64)
			}
		case "value":
			if !selfClosing && curPM != nil && parent == "data" && curDataName != "" {
				capturingText = true
				capturingTarget = "data_value"
				textBuf.Reset()
			}
		case "simpledata":
			if !selfClosing && curPM != nil {
				curDataName = SanitizeSchemaPlainField(extractAttrNameXML(attrStr), 64)
				if curDataName != "" {
					capturingText = true
					capturingTarget = "data_value"
					textBuf.Reset()
				}
			}
		}
	}

	if scannedPlacemarks == 0 && docName == "" {
		return nil, false
	}

	var recs []map[string]any
	var rows [][]string
	var links []string
	truncated := false
	validPlacemarks := 0

	for _, pm := range allPlacemarks {
		lat, lng, hasCoords := parseKMLCoordinatesWave2b(pm.coordsRaw)
		if pm.name == "" && !hasCoords && pm.desc == "" && len(pm.extData) == 0 {
			continue
		}
		name := pm.name
		if name == "" && len(pm.extData) > 0 {
			name = firstNonEmptyWave2a(pm.extData["name"], pm.extData["Name"], pm.extData["title"], pm.extData["Title"])
		}
		if name == "" && hasCoords {
			name = fmt.Sprintf("%.5f, %.5f", lat, lng)
		}
		if name == "" {
			continue
		}
		validPlacemarks++
		if len(recs) >= maxWave2aExtractRecords {
			truncated = true
			continue
		}

		rec := map[string]any{"name": name}
		if pm.folder != "" {
			rec["folder"] = pm.folder
		}
		if hasCoords {
			rec["lat"] = lat
			rec["lng"] = lng
		}
		if pm.desc != "" {
			rec["description"] = pm.desc
		}
		if len(pm.extData) > 0 {
			rec["extendedData"] = pm.extData
		}
		links = append(links, pm.links...)
		recs = append(recs, rec)

		coordCell := "-"
		if hasCoords {
			coordCell = fmt.Sprintf("%.5f, %.5f", lat, lng)
		}
		detailCell := firstNonEmptyWave2a(pm.desc, "-")
		rows = append(rows, []string{
			escapeDeclMarkdownBrackets(name),
			firstNonEmptyWave2a(escapeDeclMarkdownBrackets(pm.folder), "-"),
			coordCell,
			escapeDeclMarkdownBrackets(detailCell),
		})
	}

	if len(recs) == 0 && docName == "" {
		return nil, false
	}
	title := firstNonEmptyWave2a(docName, ExtractSlugTitleFromURL(origURL))
	if title == "" {
		return nil, false
	}
	totalFound := validPlacemarks

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	if docDesc != "" {
		blocks = append(blocks, docDesc)
	}
	blocks = append(blocks, fmt.Sprintf("- **Total Placemarks**: %d", totalFound))
	if len(rows) > 0 {
		blocks = append(blocks, "## Placemarks\n\n"+formatDeclarativeGFMTable([]string{"Name", "Folder", "Coordinates", "Details"}, rows))
	}

	outDoc := &DeclarativeFormattedDoc{
		Title:       title,
		Description: docDesc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     recs,
		Total:       wave2aIntPtr(totalFound),
		Returned:    wave2aIntPtr(len(recs)),
	}
	if truncated || totalFound > len(recs) {
		outDoc.Truncated = wave2aBoolPtr(true)
		outDoc.NextCursor = strconv.Itoa(len(recs))
	}
	return outDoc, true
}

func parseKMLCoordinatesWave2b(raw string) (float64, float64, bool) {
	fields := strings.Fields(raw)
	if len(fields) == 0 {
		return 0, 0, false
	}
	parts := strings.Split(fields[0], ",")
	if len(parts) < 2 {
		return 0, 0, false
	}
	// KML coordinates are `lng,lat[,alt]` — swap to `(lat, lng)`.
	return parseValidLatLngWave2b(parts[1], parts[0])
}

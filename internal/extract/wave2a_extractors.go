package extract

import (
	"fmt"
	"math"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	wave2aMaxJSONBytes       = 4 * 1024 * 1024
	aemMaxWalkDepth          = 24
	aemMaxWalkNodes          = 500
	maxWave2aExtractRecords  = 25
	wave2aCompactRecordChars = 400
)

var reISODatePrefixWave2a = newLazyRegexp(`^\d{4}-(?:0[1-9]|1[0-2])-(?:0[1-9]|[12]\d|3[01])(?:$|T\d{2}:\d{2}(?::\d{2})?(?:\.\d+)?(?:Z|[+-]\d{2}:?\d{2})?$| \d{2}:\d{2}(?::\d{2})?)`)

// ExtractSlugTitleFromURL derives an honest human-readable fallback title from the URL path slug or hostname.
func ExtractSlugTitleFromURL(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	for i := len(parts) - 1; i >= 0; i-- {
		seg := strings.TrimSpace(parts[i])
		if seg == "" {
			continue
		}
		if decoded, dErr := url.PathUnescape(seg); dErr == nil {
			seg = decoded
		}
		low := strings.ToLower(seg)
		for _, ext := range []string{".html", ".htm", ".json", ".xml"} {
			if strings.HasSuffix(low, ext) {
				seg = seg[:len(seg)-len(ext)]
				low = strings.ToLower(seg)
				break
			}
		}
		if seg == "" || low == "all" || low == "query" || low == "search" || low == "summary" || low == "reviews" || low == "locations" || low == "stores" || low == "entities" || low == "api" || low == "v1" || low == "v2" || low == "v3" || low == "pub" || low == "products" || low == "catalog" || low == "indexes" || low == "ccstore" || low == "occ" || low == "wcs" || low == "resources" {
			continue
		}
		if len(seg) >= 3 && strings.ContainsAny(seg, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ") {
			clean := strings.ReplaceAll(strings.ReplaceAll(seg, "-", " "), "_", " ")
			if s := SanitizeSchemaPlainField(clean, 160); s != "" {
				return s
			}
		}
	}
	h := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if h != "" {
		return h
	}
	return ""
}

func normalizeISODateWave2a(raw string) string {
	s := SanitizeSchemaPlainField(raw, 64)
	if s == "" {
		return ""
	}
	if reISODatePrefixWave2a.MatchString(s) {
		if _, err := time.Parse("2006-01-02", s[:10]); err != nil {
			return ""
		}
		if len(s) == 10 {
			return s
		}
		for _, layout := range []string{
			time.RFC3339,
			time.RFC3339Nano,
			"2006-01-02T15:04:05-0700",
			"2006-01-02T15:04:05.999999999-0700",
			"2006-01-02T15:04:05",
			"2006-01-02T15:04",
			"2006-01-02 15:04:05",
			"2006-01-02 15:04",
		} {
			if _, err := time.Parse(layout, s); err == nil {
				return s
			}
		}
		return ""
	}
	for _, layout := range []string{time.RFC3339, time.RFC3339Nano, time.RFC1123, time.RFC1123Z, time.RFC822, time.RFC822Z} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC().Format(time.RFC3339)
		}
	}
	return ""
}

func normalizePriceWave2a(v any) (float64, string, bool) {
	if f, ok := jsonValueToFloat(v); ok {
		if !math.IsNaN(f) && !math.IsInf(f, 0) && f >= 0 {
			return f, strconv.FormatFloat(f, 'f', 2, 64), true
		}
		return 0, "", false
	}
	s := strings.TrimSpace(jsonScalarToString(v))
	if s == "" {
		return 0, "", false
	}
	clean := strings.TrimSpace(strings.TrimLeft(s, "$€£¥"))
	clean = strings.ReplaceAll(clean, ",", "")
	f, err := strconv.ParseFloat(clean, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f < 0 {
		return 0, "", false
	}
	return f, SanitizeSchemaPlainField(s, 40), true
}

func normalizeRatingWave2a(v any) string {
	s := strings.TrimSpace(jsonScalarToString(v))
	if s == "" {
		return ""
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f < 0 || f > 10 {
		return ""
	}
	return SanitizeSchemaPlainField(s, 16)
}

func wave2aBoolPtr(b bool) *bool {
	v := b
	return &v
}

func firstNonEmptyWave2a(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func wave2aHTMLToMD(frag, baseURL string, htmlToMD func(frag, base string) (string, []string)) (string, []string) {
	trimmed := strings.TrimSpace(frag)
	if trimmed == "" {
		return "", nil
	}
	if !strings.Contains(trimmed, "<") {
		return SanitizeSchemaPlainField(trimmed, 8000), nil
	}
	if htmlToMD != nil {
		return htmlToMD(trimmed, baseURL)
	}
	ext := ExtractHTMLDocumentFull("<!doctype html><html><body>"+trimmed+"</body></html>", FullExtractOptions{
		BaseURL:         baseURL,
		OnlyMainContent: false,
		IncludeImages:   true,
		IsFragment:      true,
	})
	return ext.Markdown, ext.Links
}

func wave2aPlain(v any, maxLen int) string {
	return SanitizeSchemaPlainField(jsonScalarToString(v), maxLen)
}

func wave2aIntPtr(n int) *int {
	v := n
	return &v
}

// formatWave2aJSONMode dispatches Wave 2A jsonMode twin formatters.
func formatWave2aJSONMode(mode string, rawBytes []byte, params map[string]string, origURL string) (*DeclarativeFormattedDoc, bool) {
	if mode == "" || !isWave2aOr2bJSONMode(mode) || len(rawBytes) == 0 || len(rawBytes) > wave2aMaxJSONBytes {
		return nil, false
	}
	parsed, ok := decodeJSONWithNumbers(rawBytes)
	if !ok || parsed == nil {
		return nil, false
	}
	switch mode {
	case "algolia_search":
		return formatAlgoliaSearchJSON(parsed, origURL)
	case "searchspring_search":
		return formatSearchspringJSON(parsed, origURL)
	case "bazaarvoice_reviews":
		return formatBazaarvoiceReviewsJSON(parsed, origURL)
	case "powerreviews_reviews":
		return formatPowerReviewsJSON(parsed, origURL)
	case "yotpo_reviews":
		return formatYotpoReviewsJSON(parsed, origURL)
	case "stockist_locations":
		return formatStockistLocationsJSON(parsed, origURL)
	case "storemapper_locations":
		return formatStoremapperLocationsJSON(parsed, origURL)
	case "storerocket_locations":
		return formatStoreRocketLocationsJSON(parsed, origURL)
	case "yext_locator":
		return formatYextLocatorJSON(parsed, origURL)
	case "khoros_message":
		return formatKhorosMessageJSON(parsed, origURL, nil)
	case "statuspage_v2":
		return formatStatuspageV2JSON(parsed, origURL)
	case "aem_model":
		return formatAEMModelJSON(parsed, origURL, nil)
	case "arc_xp_ans":
		return formatArcXPANSJSON(parsed, origURL, nil)
	case "townnews_blox_json":
		return formatTownNewsBloxJSON(parsed, origURL, nil)
	default:
		return formatWave2bJSONMode(mode, parsed, params, origURL)
	}
}

// FormatWave2aJSONPublic exposes Wave 2A jsonMode formatting for companion twin pipelines.
func FormatWave2aJSONPublic(mode string, rawBytes []byte, origURL string, htmlToMD func(frag, base string) (string, []string)) (*DeclarativeFormattedDoc, bool) {
	if mode == "" || len(rawBytes) == 0 || len(rawBytes) > wave2aMaxJSONBytes {
		return nil, false
	}
	if mode == "changelog_beamer_html" {
		return formatChangelogBeamerHTML(rawBytes, origURL, htmlToMD)
	}
	if IsRound2JSONMode(mode) {
		return FormatRound2JSONDoc(mode, rawBytes, nil, origURL)
	}
	if IsWave3StoreAddonsJSONMode(mode) {
		return FormatWave3StoreAddonsJSONDoc(mode, rawBytes, nil, origURL)
	}
	if !isWave2aOr2bJSONMode(mode) {
		return nil, false
	}
	parsed, ok := decodeJSONWithNumbers(rawBytes)
	if !ok || parsed == nil {
		return nil, false
	}
	switch mode {
	case "khoros_message":
		return formatKhorosMessageJSON(parsed, origURL, htmlToMD)
	case "aem_model":
		return formatAEMModelJSON(parsed, origURL, htmlToMD)
	case "arc_xp_ans":
		return formatArcXPANSJSON(parsed, origURL, htmlToMD)
	case "townnews_blox_json":
		return formatTownNewsBloxJSON(parsed, origURL, htmlToMD)
	default:
		return formatWave2aJSONMode(mode, rawBytes, nil, origURL)
	}
}

func formatAlgoliaSearchJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok {
		return nil, false
	}
	if resArr, okRes := obj["results"].([]any); okRes && len(resArr) > 0 {
		if first, okF := resArr[0].(map[string]any); okF {
			obj = first
		}
	}
	hits, okHits := obj["hits"].([]any)
	if !okHits {
		return nil, false
	}
	query := wave2aPlain(obj["query"], 200)
	if len(hits) == 0 && query == "" {
		return nil, false
	}
	title := ExtractSlugTitleFromURL(origURL)
	if query != "" {
		title = "Search Results: " + query
	}
	if title == "" {
		title = "Search Results"
	}
	totalCount := len(hits)
	if nb, okNB := jsonValueToFloat(obj["nbHits"]); okNB && !math.IsNaN(nb) && !math.IsInf(nb, 0) && nb >= 0 {
		totalCount = int(nb)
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
		hm, okH := rh.(map[string]any)
		if !okH {
			continue
		}
		id := wave2aPlain(hm["objectID"], 120)
		name := firstNonEmptyWave2a(wave2aPlain(hm["title"], 240), wave2aPlain(hm["name"], 240), id)
		if name == "" {
			continue
		}
		sku := wave2aPlain(hm["sku"], 120)
		brand := wave2aPlain(hm["brand"], 120)
		priceNum, priceStr, hasPrice := normalizePriceWave2a(hm["price"])
		itemURL := SanitizeSchemaHTTPSURL(hm["url"], origURL)
		if itemURL != "" {
			links = append(links, itemURL)
		}
		rec := map[string]any{
			"title": name,
		}
		if id != "" {
			rec["objectID"] = id
		}
		if sku != "" {
			rec["sku"] = sku
		}
		if brand != "" {
			rec["brand"] = brand
		}
		if hasPrice {
			rec["price"] = priceNum
		}
		if itemURL != "" {
			rec["url"] = itemURL
		}
		recs = append(recs, rec)
		rows = append(rows, []string{
			escapeDeclMarkdownBrackets(name),
			"`" + firstNonEmptyWave2a(sku, id, "-") + "`",
			firstNonEmptyWave2a(brand, "-"),
			firstNonEmptyWave2a(priceStr, "-"),
		})
	}
	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	var bullets []string
	if query != "" {
		bullets = append(bullets, "- **Query**: `"+query+"`")
	}
	bullets = append(bullets, fmt.Sprintf("- **Total Hits**: %d", totalCount))
	blocks = append(blocks, strings.Join(bullets, "\n"))
	if len(rows) > 0 {
		blocks = append(blocks, "## Hits\n\n"+formatDeclarativeGFMTable([]string{"Title", "SKU / ID", "Brand", "Price"}, rows))
	} else {
		blocks = append(blocks, "No hits returned.")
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
	return outDoc, true
}

func formatSearchspringJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok {
		return nil, false
	}
	results, okR := obj["results"].([]any)
	if !okR {
		if hits, okH := obj["hits"].([]any); okH {
			results = hits
			okR = true
		}
	}
	if !okR {
		return nil, false
	}
	totalCount := len(results)
	if pag, okP := obj["pagination"].(map[string]any); okP {
		if tr, okTR := jsonValueToFloat(pag["totalResults"]); okTR && !math.IsNaN(tr) && !math.IsInf(tr, 0) && tr >= 0 {
			totalCount = int(tr)
		}
	} else if nb, okNB := jsonValueToFloat(obj["nbHits"]); okNB && !math.IsNaN(nb) && !math.IsInf(nb, 0) && nb >= 0 {
		totalCount = int(nb)
	}
	query := wave2aPlain(obj["query"], 200)
	if query == "" {
		if parsedU, uErr := url.Parse(origURL); uErr == nil {
			query = wave2aPlain(parsedU.Query().Get("q"), 200)
		}
	}
	title := ""
	if query != "" {
		title = "Search Results: " + query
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
		name := firstNonEmptyWave2a(wave2aPlain(rm["name"], 240), wave2aPlain(rm["title"], 240))
		uid := firstNonEmptyWave2a(wave2aPlain(rm["uid"], 120), wave2aPlain(rm["id"], 120), wave2aPlain(rm["objectID"], 120))
		sku := wave2aPlain(rm["sku"], 120)
		if name == "" && sku == "" {
			continue
		}
		brand := wave2aPlain(rm["brand"], 120)
		priceNum, priceStr, hasPrice := normalizePriceWave2a(rm["price"])
		itemURL := SanitizeSchemaHTTPSURL(rm["url"], origURL)
		if itemURL != "" {
			links = append(links, itemURL)
		}
		rec := map[string]any{
			"title": firstNonEmptyWave2a(name, sku),
		}
		if id := firstNonEmptyWave2a(uid, sku); id != "" {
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
		}
		if itemURL != "" {
			rec["url"] = itemURL
		}
		recs = append(recs, rec)
		rows = append(rows, []string{
			escapeDeclMarkdownBrackets(firstNonEmptyWave2a(name, sku)),
			"`" + firstNonEmptyWave2a(sku, uid, "-") + "`",
			firstNonEmptyWave2a(brand, "-"),
			firstNonEmptyWave2a(priceStr, "-"),
		})
	}
	if title == "" {
		if len(recs) > 0 {
			if t0, _ := recs[0]["title"].(string); t0 != "" {
				title = t0
			}
		}
		if title == "" {
			title = ExtractSlugTitleFromURL(origURL)
		}
		if title == "" {
			title = "Search Results"
		}
	} else if len(recs) == 1 {
		if t0, _ := recs[0]["title"].(string); t0 != "" {
			title = t0
		}
	}
	blocks := []string{
		"# " + escapeDeclMarkdownBrackets(title),
		fmt.Sprintf("- **Total Results**: %d", totalCount),
	}
	if len(rows) > 0 {
		blocks = append(blocks, "## Results\n\n"+formatDeclarativeGFMTable([]string{"Product", "SKU", "Brand", "Price"}, rows))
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
	return outDoc, true
}

func formatReviewsCommon(title string, avgRating string, totalCount int, reviews []map[string]any, truncated bool) *DeclarativeFormattedDoc {
	var blocks []string
	if title != "" {
		blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	}
	var bullets []string
	if avgRating != "" {
		bullets = append(bullets, "- **Average Rating**: "+avgRating)
	}
	bullets = append(bullets, fmt.Sprintf("- **Total Reviews**: %d", totalCount))
	blocks = append(blocks, strings.Join(bullets, "\n"))

	var revLines []string
	for _, r := range reviews {
		author := wave2aPlain(r["author"], 120)
		rating := wave2aPlain(r["rating"], 16)
		headline := wave2aPlain(r["title"], 200)
		body := wave2aPlain(r["text"], 800)
		var entryParts []string
		if headline != "" {
			entryParts = append(entryParts, "### "+escapeDeclMarkdownBrackets(headline))
		}
		var metaParts []string
		if author != "" {
			metaParts = append(metaParts, "**Author**: "+escapeDeclMarkdownBrackets(author))
		}
		if rating != "" {
			metaParts = append(metaParts, "**Rating**: "+rating)
		}
		if len(metaParts) > 0 {
			entryParts = append(entryParts, strings.Join(metaParts, " | "))
		}
		if body != "" {
			entryParts = append(entryParts, escapeDeclMarkdownBrackets(body))
		}
		if len(entryParts) > 0 {
			revLines = append(revLines, strings.Join(entryParts, "\n"))
		}
	}
	if len(revLines) > 0 {
		blocks = append(blocks, "## Reviews\n\n"+strings.Join(revLines, "\n\n"))
	}
	outDoc := &DeclarativeFormattedDoc{
		Title:    title,
		Markdown: strings.Join(blocks, "\n\n"),
		Records:  reviews,
		Total:    wave2aIntPtr(totalCount),
		Returned: wave2aIntPtr(len(reviews)),
	}
	if truncated || totalCount > len(reviews) {
		outDoc.Truncated = wave2aBoolPtr(true)
		outDoc.NextCursor = strconv.Itoa(len(reviews))
	}
	return outDoc
}

func formatBazaarvoiceReviewsJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok {
		return nil, false
	}
	var rawRevs []any
	if res, okR := obj["Results"].([]any); okR {
		rawRevs = res
	} else if revs, okRv := obj["reviews"].([]any); okRv {
		rawRevs = revs
	} else {
		return nil, false
	}
	prodName := wave2aPlain(obj["productName"], 240)
	avgRating := normalizeRatingWave2a(obj["averageRating"])
	if inc, okInc := obj["Includes"].(map[string]any); okInc {
		if prods, okP := inc["Products"].(map[string]any); okP {
			for _, pv := range prods {
				if pm, okPM := pv.(map[string]any); okPM {
					if prodName == "" {
						prodName = wave2aPlain(pm["Name"], 240)
					}
					if rs, okRS := pm["ReviewStatistics"].(map[string]any); okRS && avgRating == "" {
						avgRating = normalizeRatingWave2a(rs["AverageOverallRating"])
					}
					break
				}
			}
		}
	}
	totalCount := len(rawRevs)
	if tr, okTR := jsonValueToFloat(obj["TotalResults"]); okTR && !math.IsNaN(tr) && !math.IsInf(tr, 0) && tr >= 0 {
		totalCount = int(tr)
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
		rec := make(map[string]any)
		if id := firstNonEmptyWave2a(wave2aPlain(rm["Id"], 80), wave2aPlain(rm["id"], 80)); id != "" {
			rec["id"] = id
		}
		if t := firstNonEmptyWave2a(wave2aPlain(rm["Title"], 200), wave2aPlain(rm["title"], 200)); t != "" {
			rec["title"] = t
		}
		if txt := firstNonEmptyWave2a(wave2aPlain(rm["ReviewText"], wave2aCompactRecordChars), wave2aPlain(rm["text"], wave2aCompactRecordChars)); txt != "" {
			rec["text"] = txt
		}
		if rat := firstNonEmptyWave2a(normalizeRatingWave2a(rm["Rating"]), normalizeRatingWave2a(rm["rating"])); rat != "" {
			rec["rating"] = rat
		}
		if au := firstNonEmptyWave2a(wave2aPlain(rm["UserNickname"], 120), wave2aPlain(rm["author"], 120)); au != "" {
			rec["author"] = au
		}
		if dt := normalizeISODateWave2a(jsonScalarToString(rm["SubmissionTime"])); dt != "" {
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
	return formatReviewsCommon(title, avgRating, totalCount, reviews, truncated), true
}

func formatPowerReviewsJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok {
		return nil, false
	}
	prodName := wave2aPlain(obj["productName"], 240)
	avgRating := normalizeRatingWave2a(obj["averageRating"])
	var rawRevs []any
	totalCount := 0

	if resArr, okRes := obj["results"].([]any); okRes && len(resArr) > 0 {
		if r0, okR0 := resArr[0].(map[string]any); okR0 {
			if rollup, okRU := r0["rollup"].(map[string]any); okRU {
				if avgRating == "" {
					avgRating = normalizeRatingWave2a(rollup["average_rating"])
				}
				if rc, okRC := jsonValueToFloat(rollup["review_count"]); okRC && !math.IsNaN(rc) && !math.IsInf(rc, 0) && rc >= 0 {
					totalCount = int(rc)
				}
			}
			if revs, okRv := r0["reviews"].([]any); okRv {
				rawRevs = revs
			}
		}
	} else if revs, okRv := obj["reviews"].([]any); okRv {
		rawRevs = revs
	} else {
		return nil, false
	}
	if totalCount == 0 {
		totalCount = len(rawRevs)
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
		det, _ := rm["details"].(map[string]any)
		met, _ := rm["metrics"].(map[string]any)
		if prodName == "" && det != nil {
			prodName = wave2aPlain(det["product_name"], 240)
		}
		rec := make(map[string]any)
		if id := firstNonEmptyWave2a(wave2aPlain(rm["ugc_id"], 80), wave2aPlain(rm["id"], 80)); id != "" {
			rec["id"] = id
		}
		if t := firstNonEmptyWave2a(wave2aPlain(det["headline"], 200), wave2aPlain(rm["title"], 200)); t != "" {
			rec["title"] = t
		}
		if txt := firstNonEmptyWave2a(wave2aPlain(det["comments"], wave2aCompactRecordChars), wave2aPlain(rm["text"], wave2aCompactRecordChars)); txt != "" {
			rec["text"] = txt
		}
		if rat := firstNonEmptyWave2a(normalizeRatingWave2a(met["rating"]), normalizeRatingWave2a(rm["rating"])); rat != "" {
			rec["rating"] = rat
		}
		if au := firstNonEmptyWave2a(wave2aPlain(det["nickname"], 120), wave2aPlain(rm["author"], 120)); au != "" {
			rec["author"] = au
		}
		if len(rec) > 0 {
			reviews = append(reviews, rec)
		}
	}
	if len(reviews) == 0 && prodName == "" {
		return nil, false
	}
	title := firstNonEmptyWave2a(prodName, ExtractSlugTitleFromURL(origURL))
	return formatReviewsCommon(title, avgRating, totalCount, reviews, truncated), true
}

func formatYotpoReviewsJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok {
		return nil, false
	}
	prodName := wave2aPlain(obj["productName"], 240)
	avgRating := normalizeRatingWave2a(obj["averageRating"])
	var rawRevs []any
	totalCount := 0

	if resp, okResp := obj["response"].(map[string]any); okResp {
		if bl, okBL := resp["bottomline"].(map[string]any); okBL {
			avgRating = firstNonEmptyWave2a(avgRating, normalizeRatingWave2a(bl["average_score"]))
			if tr, okTR := jsonValueToFloat(bl["total_review"]); okTR && !math.IsNaN(tr) && !math.IsInf(tr, 0) && tr >= 0 {
				totalCount = int(tr)
			}
		}
		if prods, okP := resp["products"].([]any); okP && len(prods) > 0 {
			if p0, okP0 := prods[0].(map[string]any); okP0 && prodName == "" {
				prodName = wave2aPlain(p0["name"], 240)
			}
		}
		if revs, okRv := resp["reviews"].([]any); okRv {
			rawRevs = revs
		}
	} else if revs, okRv := obj["reviews"].([]any); okRv {
		rawRevs = revs
	} else {
		return nil, false
	}
	if totalCount == 0 {
		totalCount = len(rawRevs)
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
		userObj, _ := rm["user"].(map[string]any)
		rec := make(map[string]any)
		if id := wave2aPlain(rm["id"], 80); id != "" {
			rec["id"] = id
		}
		if t := wave2aPlain(rm["title"], 200); t != "" {
			rec["title"] = t
		}
		if txt := firstNonEmptyWave2a(wave2aPlain(rm["content"], wave2aCompactRecordChars), wave2aPlain(rm["text"], wave2aCompactRecordChars)); txt != "" {
			rec["text"] = txt
		}
		if rat := firstNonEmptyWave2a(normalizeRatingWave2a(rm["score"]), normalizeRatingWave2a(rm["rating"])); rat != "" {
			rec["rating"] = rat
		}
		if au := firstNonEmptyWave2a(wave2aPlain(userObj["display_name"], 120), wave2aPlain(rm["author"], 120)); au != "" {
			rec["author"] = au
		}
		if dt := normalizeISODateWave2a(jsonScalarToString(rm["created_at"])); dt != "" {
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
	return formatReviewsCommon(title, avgRating, totalCount, reviews, truncated), true
}

func formatLocationsCommon(rawLocs []any, origURL string) (*DeclarativeFormattedDoc, bool) {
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
		id := firstNonEmptyWave2a(wave2aPlain(lm["id"], 80), wave2aPlain(lm["slug"], 80))
		if meta, okM := lm["meta"].(map[string]any); okM && id == "" {
			id = wave2aPlain(meta["id"], 80)
		}
		name := wave2aPlain(lm["name"], 200)
		if name == "" {
			continue
		}
		addr := firstNonEmptyWave2a(
			wave2aPlain(lm["address_line_1"], 200),
			wave2aPlain(lm["address_line_one"], 200),
			wave2aPlain(lm["address"], 200),
		)
		city := wave2aPlain(lm["city"], 100)
		state := wave2aPlain(lm["state"], 80)
		postal := firstNonEmptyWave2a(
			wave2aPlain(lm["postal_code"], 40),
			wave2aPlain(lm["postalCode"], 40),
			wave2aPlain(lm["postcode"], 40),
			wave2aPlain(lm["zip"], 40),
		)
		country := wave2aPlain(lm["country"], 40)
		phone := firstNonEmptyWave2a(wave2aPlain(lm["phone"], 60), wave2aPlain(lm["mainPhone"], 60))
		siteURL := SanitizeSchemaHTTPSURL(firstNonEmptyWave2a(
			wave2aPlain(lm["website"], 400),
			wave2aPlain(lm["websiteUrl"], 400),
			wave2aPlain(lm["url"], 400),
		), origURL)
		if addrObj, okAO := lm["address"].(map[string]any); okAO {
			addr = firstNonEmptyWave2a(addr, wave2aPlain(addrObj["line1"], 200))
			city = firstNonEmptyWave2a(city, wave2aPlain(addrObj["city"], 100))
			state = firstNonEmptyWave2a(state, wave2aPlain(addrObj["region"], 80))
			postal = firstNonEmptyWave2a(postal, wave2aPlain(addrObj["postalCode"], 40))
			country = firstNonEmptyWave2a(country, wave2aPlain(addrObj["countryCode"], 40))
		}
		if siteURL != "" {
			links = append(links, siteURL)
		}
		rec := map[string]any{
			"name": name,
		}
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
		recs = append(recs, rec)
		cityState := strings.TrimSpace(strings.Trim(fmt.Sprintf("%s, %s %s", city, state, postal), ", "))
		rows = append(rows, []string{
			escapeDeclMarkdownBrackets(name),
			firstNonEmptyWave2a(addr, "-"),
			firstNonEmptyWave2a(cityState, "-"),
			firstNonEmptyWave2a(phone, "-"),
		})
	}
	if len(recs) == 0 {
		return nil, false
	}
	title := firstNonEmptyWave2a(wave2aPlain(recs[0]["name"], 200), ExtractSlugTitleFromURL(origURL))
	md := "# " + escapeDeclMarkdownBrackets(title) + "\n\n" +
		fmt.Sprintf("- **Locations**: %d\n\n", len(rawLocs)) +
		"## Locations\n\n" +
		formatDeclarativeGFMTable([]string{"Name", "Address", "City / State / Postal", "Phone"}, rows)
	outDoc := &DeclarativeFormattedDoc{
		Title:    title,
		Markdown: md,
		Links:    links,
		Records:  recs,
		Total:    wave2aIntPtr(len(rawLocs)),
		Returned: wave2aIntPtr(len(recs)),
	}
	if truncated {
		outDoc.Truncated = wave2aBoolPtr(true)
		outDoc.NextCursor = strconv.Itoa(len(recs))
	}
	return outDoc, true
}

func formatStockistLocationsJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	switch v := parsed.(type) {
	case []any:
		return formatLocationsCommon(v, origURL)
	case map[string]any:
		if locs, ok := v["locations"].([]any); ok {
			return formatLocationsCommon(locs, origURL)
		}
		if stores, ok := v["stores"].([]any); ok {
			return formatLocationsCommon(stores, origURL)
		}
	}
	return nil, false
}

func formatStoremapperLocationsJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	switch v := parsed.(type) {
	case []any:
		return formatLocationsCommon(v, origURL)
	case map[string]any:
		if stores, ok := v["stores"].([]any); ok {
			return formatLocationsCommon(stores, origURL)
		}
		if locs, ok := v["locations"].([]any); ok {
			return formatLocationsCommon(locs, origURL)
		}
	}
	return nil, false
}

func formatStoreRocketLocationsJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	switch v := parsed.(type) {
	case []any:
		return formatLocationsCommon(v, origURL)
	case map[string]any:
		if res, okR := v["results"].(map[string]any); okR {
			if locs, okL := res["locations"].([]any); okL {
				return formatLocationsCommon(locs, origURL)
			}
		}
		if locs, okL := v["locations"].([]any); okL {
			return formatLocationsCommon(locs, origURL)
		}
	}
	return nil, false
}

func formatYextLocatorJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok {
		return nil, false
	}
	if resp, okR := obj["response"].(map[string]any); okR {
		if ents, okE := resp["entities"].([]any); okE {
			return formatLocationsCommon(ents, origURL)
		}
		if mods, okM := resp["modules"].([]any); okM {
			var combined []any
			for _, rm := range mods {
				if mm, okMM := rm.(map[string]any); okMM {
					if resArr, okRA := mm["results"].([]any); okRA {
						for _, rr := range resArr {
							if rObj, okRO := rr.(map[string]any); okRO {
								if data, okD := rObj["data"].(map[string]any); okD {
									combined = append(combined, data)
								}
							}
						}
					}
				}
			}
			if len(combined) > 0 {
				return formatLocationsCommon(combined, origURL)
			}
		}
	}
	if locs, okL := obj["locations"].([]any); okL {
		return formatLocationsCommon(locs, origURL)
	}
	return nil, false
}

func formatKhorosMessageJSON(parsed any, origURL string, htmlToMD func(frag, base string) (string, []string)) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok {
		return nil, false
	}
	data, okD := obj["data"].(map[string]any)
	if !okD {
		data = obj
	}
	if items, okItems := data["items"].([]any); okItems && len(items) > 0 {
		var rows [][]string
		var recs []map[string]any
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
			subj := wave2aPlain(im["subject"], 240)
			if subj == "" {
				continue
			}
			id := wave2aPlain(im["id"], 64)
			auObj, _ := im["author"].(map[string]any)
			author := wave2aPlain(auObj["login"], 100)
			rows = append(rows, []string{escapeDeclMarkdownBrackets(subj), firstNonEmptyWave2a(author, "-"), "`" + firstNonEmptyWave2a(id, "-") + "`"})
			rec := map[string]any{"subject": subj}
			if id != "" {
				rec["id"] = id
			}
			if author != "" {
				rec["author"] = author
			}
			recs = append(recs, rec)
		}
		if len(recs) > 0 {
			title := firstNonEmptyWave2a(ExtractSlugTitleFromURL(origURL), wave2aPlain(recs[0]["subject"], 240))
			outDoc := &DeclarativeFormattedDoc{
				Title:    title,
				Markdown: "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + formatDeclarativeGFMTable([]string{"Subject", "Author", "ID"}, rows),
				Records:  recs,
				Total:    wave2aIntPtr(len(items)),
				Returned: wave2aIntPtr(len(recs)),
			}
			if truncated {
				outDoc.Truncated = wave2aBoolPtr(true)
				outDoc.NextCursor = strconv.Itoa(len(recs))
			}
			return outDoc, true
		}
	}
	subj := firstNonEmptyWave2a(wave2aPlain(data["subject"], 350), wave2aPlain(data["title"], 350))
	if subj == "" {
		return nil, false
	}
	auObj, _ := data["author"].(map[string]any)
	author := firstNonEmptyWave2a(wave2aPlain(auObj["login"], 120), wave2aPlain(data["author"], 120))
	boardObj, _ := data["board"].(map[string]any)
	boardTitle := wave2aPlain(boardObj["title"], 160)
	pubTime := firstNonEmptyWave2a(
		normalizeISODateWave2a(jsonScalarToString(data["post_time"])),
		normalizeISODateWave2a(jsonScalarToString(data["publishedTime"])),
	)
	rawBody := firstNonEmptyWave2a(jsonScalarToString(data["body"]), jsonScalarToString(data["summary"]))
	bodyMD, links := wave2aHTMLToMD(rawBody, origURL, htmlToMD)

	var bullets []string
	if author != "" {
		bullets = append(bullets, "- **Author**: "+escapeDeclMarkdownBrackets(author))
	}
	if boardTitle != "" {
		bullets = append(bullets, "- **Board**: "+escapeDeclMarkdownBrackets(boardTitle))
	}
	if pubTime != "" {
		bullets = append(bullets, "- **Posted**: "+pubTime)
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(subj)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if bodyMD != "" {
		blocks = append(blocks, bodyMD)
	}
	rec := map[string]any{"subject": subj}
	if id := wave2aPlain(data["id"], 64); id != "" {
		rec["id"] = id
	}
	if author != "" {
		rec["author"] = author
	}
	if pubTime != "" {
		rec["publishedTime"] = pubTime
	}
	return &DeclarativeFormattedDoc{
		Title:         subj,
		Author:        author,
		PublishedTime: pubTime,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       []map[string]any{rec},
	}, true
}

func formatStatuspageV2JSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok {
		return nil, false
	}
	pageObj, _ := obj["page"].(map[string]any)
	statusObj, _ := obj["status"].(map[string]any)
	comps, _ := obj["components"].([]any)
	incs, _ := obj["incidents"].([]any)
	if pageObj == nil && statusObj == nil && comps == nil && incs == nil {
		return nil, false
	}
	title := firstNonEmptyWave2a(wave2aPlain(pageObj["name"], 240), ExtractSlugTitleFromURL(origURL))
	if title == "" {
		return nil, false
	}
	indicator := wave2aPlain(statusObj["indicator"], 64)
	statusDesc := wave2aPlain(statusObj["description"], 240)
	updatedAt := normalizeISODateWave2a(jsonScalarToString(pageObj["updated_at"]))

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	var bullets []string
	if statusDesc != "" && indicator != "" {
		bullets = append(bullets, fmt.Sprintf("- **Status**: %s (%s)", statusDesc, indicator))
	} else if statusDesc != "" {
		bullets = append(bullets, "- **Status**: "+statusDesc)
	} else if indicator != "" {
		bullets = append(bullets, "- **Status**: "+indicator)
	}
	if updatedAt != "" {
		bullets = append(bullets, "- **Updated**: "+updatedAt)
	}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}

	var recs []map[string]any
	totalItems := len(comps) + len(incs)
	truncated := false

	// Prioritize unresolved/active incidents first (before resolved/postmortem/completed).
	var activeIncs []map[string]any
	var resolvedIncs []map[string]any
	for _, ri := range incs {
		im, okIM := ri.(map[string]any)
		if !okIM {
			continue
		}
		if wave2aPlain(im["name"], 240) == "" {
			continue
		}
		stLow := strings.ToLower(wave2aPlain(im["status"], 64))
		if stLow == "resolved" || stLow == "postmortem" || stLow == "completed" {
			resolvedIncs = append(resolvedIncs, im)
		} else {
			activeIncs = append(activeIncs, im)
		}
	}
	orderedIncs := append(activeIncs, resolvedIncs...)

	incCap := 15
	if len(orderedIncs) < incCap {
		incCap = len(orderedIncs)
	}
	compCap := maxWave2aExtractRecords - incCap
	if compCap < 10 {
		compCap = 10
	}

	if len(comps) > 0 {
		var rows [][]string
		for _, rc := range comps {
			if len(rows) >= compCap {
				truncated = true
				break
			}
			cm, okCM := rc.(map[string]any)
			if !okCM {
				continue
			}
			cn := wave2aPlain(cm["name"], 200)
			cs := wave2aPlain(cm["status"], 64)
			if cn == "" {
				continue
			}
			rows = append(rows, []string{escapeDeclMarkdownBrackets(cn), firstNonEmptyWave2a(cs, "-")})
			rec := map[string]any{"type": "component", "name": cn}
			if cid := wave2aPlain(cm["id"], 64); cid != "" {
				rec["id"] = cid
			}
			if cs != "" {
				rec["status"] = cs
			}
			recs = append(recs, rec)
		}
		if len(rows) > 0 {
			blocks = append(blocks, "## Components\n\n"+formatDeclarativeGFMTable([]string{"Component", "Status"}, rows))
		}
	}
	if len(orderedIncs) > 0 {
		var incLines []string
		for _, im := range orderedIncs {
			if len(recs) >= maxWave2aExtractRecords {
				truncated = true
				break
			}
			inName := wave2aPlain(im["name"], 240)
			inStat := wave2aPlain(im["status"], 64)
			inImp := wave2aPlain(im["impact"], 64)
			line := fmt.Sprintf("- **%s**", escapeDeclMarkdownBrackets(inName))
			if inStat != "" && inImp != "" {
				line += fmt.Sprintf(" (`%s`, impact: `%s`)", inStat, inImp)
			} else if inStat != "" {
				line += fmt.Sprintf(" (`%s`)", inStat)
			}
			incLines = append(incLines, line)
			rec := map[string]any{"type": "incident", "name": inName}
			if iid := wave2aPlain(im["id"], 64); iid != "" {
				rec["id"] = iid
			}
			if inStat != "" {
				rec["status"] = inStat
			}
			if inImp != "" {
				rec["impact"] = inImp
			}
			recs = append(recs, rec)
		}
		if len(incLines) > 0 {
			blocks = append(blocks, "## Incidents\n\n"+strings.Join(incLines, "\n"))
		}
	}
	outDoc := &DeclarativeFormattedDoc{
		Title:         title,
		Description:   statusDesc,
		PublishedTime: updatedAt,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         []string{},
		Records:       recs,
		Total:         wave2aIntPtr(totalItems),
		Returned:      wave2aIntPtr(len(recs)),
	}
	if truncated || totalItems > len(recs) {
		outDoc.Truncated = wave2aBoolPtr(true)
	}
	return outDoc, true
}

func hasAEMSlingMarkers(obj map[string]any) bool {
	if obj == nil {
		return false
	}
	for _, k := range []string{":type", ":items", ":itemsOrder", "jcr:primaryType", "jcr:content", "cq:template", "sling:resourceType"} {
		if _, ok := obj[k]; ok {
			return true
		}
	}
	return false
}

func formatAEMModelJSON(parsed any, origURL string, htmlToMD func(frag, base string) (string, []string)) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || !hasAEMSlingMarkers(obj) {
		return nil, false
	}
	target := obj
	if jc, okJC := obj["jcr:content"].(map[string]any); okJC {
		target = jc
	}

	title := firstNonEmptyWave2a(
		wave2aPlain(target["title"], 350),
		wave2aPlain(target["jcr:title"], 350),
		wave2aPlain(target["pageTitle"], 350),
		wave2aPlain(obj["title"], 350),
		wave2aPlain(obj["jcr:title"], 350),
	)
	desc := firstNonEmptyWave2a(
		wave2aPlain(target["description"], 600),
		wave2aPlain(target["jcr:description"], 600),
	)
	pubTime := firstNonEmptyWave2a(
		normalizeISODateWave2a(jsonScalarToString(target["cq:lastModified"])),
		normalizeISODateWave2a(jsonScalarToString(target["jcr:created"])),
	)

	var bodyParts []string
	var recs []map[string]any
	var links []string
	nodesVisited := 0
	totalComponents := 0

	var walkSling func(node map[string]any, depth int)
	walkSling = func(node map[string]any, depth int) {
		if node == nil || depth > aemMaxWalkDepth || nodesVisited >= aemMaxWalkNodes {
			return
		}
		nodesVisited++
		resType := firstNonEmptyWave2a(wave2aPlain(node[":type"], 160), wave2aPlain(node["sling:resourceType"], 160))
		heading := firstNonEmptyWave2a(wave2aPlain(node["heading"], 240), wave2aPlain(node["jcr:title"], 240))
		if depth > 0 && heading != "" && heading != title {
			bodyParts = append(bodyParts, "## "+escapeDeclMarkdownBrackets(heading))
		}
		if txt := jsonScalarToString(node["text"]); strings.TrimSpace(txt) != "" {
			if isRich, okRich := node["isRichText"].(bool); (okRich && isRich) || strings.Contains(txt, "<") {
				mdFrag, lks := wave2aHTMLToMD(txt, origURL, htmlToMD)
				if mdFrag != "" {
					bodyParts = append(bodyParts, mdFrag)
				}
				links = append(links, lks...)
			} else {
				cleanTxt := SanitizeSchemaPlainField(txt, 8000)
				if cleanTxt != "" {
					bodyParts = append(bodyParts, cleanTxt)
				}
			}
		}
		if lk := SanitizeSchemaHTTPSURL(firstNonEmptyWave2a(wave2aPlain(node["linkURL"], 400), wave2aPlain(node["actionLink"], 400)), origURL); lk != "" {
			links = append(links, lk)
		}
		if resType != "" {
			totalComponents++
			if len(recs) < maxWave2aExtractRecords {
				rec := map[string]any{"component": resType}
				if heading != "" {
					rec["heading"] = heading
				}
				recs = append(recs, rec)
			}
		}

		// Walk ordered `:items` first if present
		if itemsMap, okIM := node[":items"].(map[string]any); okIM {
			var order []string
			seen := make(map[string]bool)
			if ordArr, okOrd := node[":itemsOrder"].([]any); okOrd {
				for _, ro := range ordArr {
					if k, okK := ro.(string); okK && !seen[k] {
						seen[k] = true
						order = append(order, k)
					}
				}
			}
			var rest []string
			for k := range itemsMap {
				if !seen[k] {
					rest = append(rest, k)
				}
			}
			sort.Strings(rest)
			order = append(order, rest...)
			for _, k := range order {
				if child, okC := itemsMap[k].(map[string]any); okC {
					walkSling(child, depth+1)
				}
			}
		}
		// Walk direct child JCR component maps (for `.infinity.json`)
		var childKeys []string
		for k, v := range node {
			if k == ":items" || strings.HasPrefix(k, ":") {
				continue
			}
			if _, isMap := v.(map[string]any); isMap {
				childKeys = append(childKeys, k)
			}
		}
		sort.Strings(childKeys)
		for _, k := range childKeys {
			if child, okC := node[k].(map[string]any); okC {
				walkSling(child, depth+1)
			}
		}
	}

	walkSling(target, 0)
	if title == "" && len(bodyParts) == 0 {
		return nil, false
	}
	if title == "" {
		title = ExtractSlugTitleFromURL(origURL)
	}
	var blocks []string
	if title != "" {
		blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	}
	if desc != "" {
		blocks = append(blocks, desc)
	}
	blocks = append(blocks, bodyParts...)
	outDoc := &DeclarativeFormattedDoc{
		Title:         title,
		Description:   desc,
		PublishedTime: pubTime,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       recs,
	}
	if totalComponents > len(recs) {
		outDoc.Truncated = wave2aBoolPtr(true)
		outDoc.Total = wave2aIntPtr(totalComponents)
		outDoc.Returned = wave2aIntPtr(len(recs))
	}
	return outDoc, true
}

func formatArcXPANSJSON(parsed any, origURL string, htmlToMD func(frag, base string) (string, []string)) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok {
		return nil, false
	}
	if gc, okGC := obj["globalContent"].(map[string]any); okGC {
		obj = gc
	}
	hl, _ := obj["headlines"].(map[string]any)
	subhl, _ := obj["subheadlines"].(map[string]any)
	descObj, _ := obj["description"].(map[string]any)
	title := firstNonEmptyWave2a(wave2aPlain(hl["basic"], 350), wave2aPlain(obj["title"], 350))
	if title == "" {
		return nil, false
	}
	desc := firstNonEmptyWave2a(wave2aPlain(subhl["basic"], 600), wave2aPlain(descObj["basic"], 600))
	pubDate := firstNonEmptyWave2a(
		normalizeISODateWave2a(jsonScalarToString(obj["publish_date"])),
		normalizeISODateWave2a(jsonScalarToString(obj["display_date"])),
	)
	var authors []string
	if credits, okCr := obj["credits"].(map[string]any); okCr {
		if byArr, okBy := credits["by"].([]any); okBy {
			for _, rb := range byArr {
				if bm, okBM := rb.(map[string]any); okBM {
					if nm := wave2aPlain(bm["name"], 120); nm != "" {
						authors = append(authors, nm)
					}
				}
			}
		}
	}
	author := strings.Join(authors, ", ")

	var bodyParts []string
	var links []string
	if elems, okEl := obj["content_elements"].([]any); okEl {
		for _, re := range elems {
			em, okEM := re.(map[string]any)
			if !okEM {
				continue
			}
			et := wave2aPlain(em["type"], 40)
			content := jsonScalarToString(em["content"])
			switch et {
			case "header":
				if txt := SanitizeSchemaPlainField(content, 400); txt != "" {
					bodyParts = append(bodyParts, "## "+escapeDeclMarkdownBrackets(txt))
				}
			case "quote":
				mdFrag, lks := wave2aHTMLToMD(content, origURL, htmlToMD)
				if mdFrag != "" {
					bodyParts = append(bodyParts, "> "+strings.ReplaceAll(mdFrag, "\n", "\n> "))
				}
				links = append(links, lks...)
			case "list":
				if items, okIt := em["items"].([]any); okIt {
					var liLines []string
					for _, ri := range items {
						if im, okIM := ri.(map[string]any); okIM {
							if txt := SanitizeSchemaPlainField(jsonScalarToString(im["content"]), 600); txt != "" {
								liLines = append(liLines, "- "+txt)
							}
						}
					}
					if len(liLines) > 0 {
						bodyParts = append(bodyParts, strings.Join(liLines, "\n"))
					}
				}
			default:
				if strings.TrimSpace(content) != "" {
					mdFrag, lks := wave2aHTMLToMD(content, origURL, htmlToMD)
					if mdFrag != "" {
						bodyParts = append(bodyParts, mdFrag)
					}
					links = append(links, lks...)
				}
			}
		}
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	if author != "" || pubDate != "" {
		var meta []string
		if author != "" {
			meta = append(meta, "- **By**: "+escapeDeclMarkdownBrackets(author))
		}
		if pubDate != "" {
			meta = append(meta, "- **Published**: "+pubDate)
		}
		blocks = append(blocks, strings.Join(meta, "\n"))
	}
	if desc != "" {
		blocks = append(blocks, desc)
	}
	blocks = append(blocks, bodyParts...)
	rec := map[string]any{"title": title}
	if id := wave2aPlain(obj["_id"], 80); id != "" {
		rec["id"] = id
	}
	if pubDate != "" {
		rec["publishedTime"] = pubDate
	}
	return &DeclarativeFormattedDoc{
		Title:         title,
		Description:   desc,
		Author:        author,
		PublishedTime: pubDate,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       []map[string]any{rec},
	}, true
}

func formatTownNewsBloxJSON(parsed any, origURL string, htmlToMD func(frag, base string) (string, []string)) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok {
		return nil, false
	}
	if assets, okAs := obj["assets"].([]any); okAs && len(assets) > 0 {
		var rows [][]string
		var recs []map[string]any
		truncated := false
		for _, ra := range assets {
			if len(recs) >= maxWave2aExtractRecords {
				truncated = true
				break
			}
			am, okAM := ra.(map[string]any)
			if !okAM {
				continue
			}
			t := wave2aPlain(am["title"], 240)
			if t == "" {
				continue
			}
			uuid := wave2aPlain(am["uuid"], 80)
			pub := normalizeISODateWave2a(jsonScalarToString(am["published_date"]))
			rows = append(rows, []string{escapeDeclMarkdownBrackets(t), firstNonEmptyWave2a(pub, "-")})
			rec := map[string]any{"title": t}
			if uuid != "" {
				rec["uuid"] = uuid
			}
			if pub != "" {
				rec["published_date"] = pub
			}
			recs = append(recs, rec)
		}
		if len(recs) > 0 {
			title := firstNonEmptyWave2a(ExtractSlugTitleFromURL(origURL), wave2aPlain(recs[0]["title"], 240))
			outDoc := &DeclarativeFormattedDoc{
				Title:    title,
				Markdown: "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + formatDeclarativeGFMTable([]string{"Title", "Published"}, rows),
				Records:  recs,
				Total:    wave2aIntPtr(len(assets)),
				Returned: wave2aIntPtr(len(recs)),
			}
			if truncated {
				outDoc.Truncated = wave2aBoolPtr(true)
				outDoc.NextCursor = strconv.Itoa(len(recs))
			}
			return outDoc, true
		}
	}
	asset := obj
	if sub, okSub := obj["asset"].(map[string]any); okSub {
		asset = sub
	}
	title := wave2aPlain(asset["title"], 350)
	if title == "" {
		return nil, false
	}
	uuid := wave2aPlain(asset["uuid"], 80)
	pubDate := firstNonEmptyWave2a(
		normalizeISODateWave2a(jsonScalarToString(asset["published_date"])),
		normalizeISODateWave2a(jsonScalarToString(asset["start_time"])),
	)
	author := wave2aPlain(asset["byline"], 160)
	if author == "" {
		if auArr, okAu := asset["authors"].([]any); okAu && len(auArr) > 0 {
			var names []string
			for _, ra := range auArr {
				if am, okAM := ra.(map[string]any); okAM {
					if nm := wave2aPlain(am["name"], 100); nm != "" {
						names = append(names, nm)
					}
				}
			}
			author = strings.Join(names, ", ")
		}
	}
	summary := wave2aPlain(firstNonEmptyWave2a(jsonScalarToString(asset["summary"]), jsonScalarToString(asset["description"])), 600)
	rawBody := firstNonEmptyWave2a(jsonScalarToString(asset["body"]), jsonScalarToString(asset["content"]))
	bodyMD, links := wave2aHTMLToMD(rawBody, origURL, htmlToMD)

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	var bullets []string
	if author != "" {
		bullets = append(bullets, "- **By**: "+escapeDeclMarkdownBrackets(author))
	}
	if pubDate != "" {
		bullets = append(bullets, "- **Published**: "+pubDate)
	}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if summary != "" {
		blocks = append(blocks, summary)
	}
	if bodyMD != "" {
		blocks = append(blocks, bodyMD)
	}
	singleRec := map[string]any{"title": title}
	if uuid != "" {
		singleRec["uuid"] = uuid
	}
	if pubDate != "" {
		singleRec["published_date"] = pubDate
	}
	return &DeclarativeFormattedDoc{
		Title:         title,
		Description:   summary,
		Author:        author,
		PublishedTime: pubDate,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       []map[string]any{singleRec},
	}, true
}

func runWave2aHTMLMode(mode string, ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	if ctx == nil || ctx.rawHTML == "" {
		return nil
	}
	switch mode {
	case "aem_html", "algolia_html", "searchspring_html", "bazaarvoice_html", "powerreviews_html",
		"yotpo_html", "stockist_html", "storemapper_html", "storerocket_html", "yext_locator_html":
		// Widget/companion-only modes always return nil in HTML extraction so they never preempt
		// commerce/content extractors in alphabetical reg.universal order or block Tier 1A
		// UniversalSchemaOrg / Tier 1B CMS Auto-Twins on empty-body or thin SPA shells.
		// Post-HTML companion discovery continues via DiscoverPlatformCompanionTwin.
		return nil
	}
	slice := ctx.rawHTML
	if len(slice) > 150_000 {
		slice = slice[:150_000]
	}

	switch mode {
	case "arc_xp_html":
		if idx := strings.Index(ctx.rawHTML, "Fusion.globalContent"); idx >= 0 {
			tail := ctx.rawHTML[idx:]
			if braceRel := strings.IndexByte(tail, '{'); braceRel >= 0 && braceRel <= 64 {
				if rawJSON, _, ok := ExtractBalancedJSONAt(tail, braceRel, 512*1024); ok {
					if parsed, okP := decodeJSONWithNumbers([]byte(rawJSON)); okP {
						if doc, okF := formatArcXPANSJSON(parsed, ctx.baseURL, ctx.htmlToMD); okF && doc != nil {
							return &DeclarativePostFetchResult{
								ExtractorID:   extractorID,
								Title:         doc.Title,
								Description:   doc.Description,
								Author:        doc.Author,
								PublishedTime: doc.PublishedTime,
								Markdown:      doc.Markdown,
								Links:         doc.Links,
								Records:       doc.Records,
							}
						}
					}
				}
			}
		}
		if !strings.Contains(slice, "Fusion.contextPath") &&
			!strings.Contains(slice, "Fusion.layout") &&
			!strings.Contains(slice, "fusion-metadata") &&
			!strings.Contains(slice, "/pf/resources/") &&
			!strings.Contains(slice, "arcpublishing.com/pf/") &&
			!strings.Contains(slice, "arcpublishing.com/resizer/") {
			return nil
		}
		return extractWave2aSchemaFallbackHTML(ctx, extractorID, []string{"NewsArticle", "Article"})

	case "khoros_html":
		if !strings.Contains(slice, "lia-message") &&
			!strings.Contains(slice, "lia-page") &&
			!strings.Contains(slice, "lia-component-") &&
			!strings.Contains(slice, "lia-quilt-") &&
			!strings.Contains(slice, "LITHIUM.CommunityJsonObject") &&
			!strings.Contains(slice, "LITHIUM.") {
			return nil
		}
		doc := ParseHTMLDoc(ctx.rawHTML, 512*1024)
		msgSubj := SanitizeSchemaPlainField(doc.Text(".lia-message-subject"), 350)
		msgBodyHTML := doc.HTML(".lia-message-body-content")
		if msgSubj == "" && strings.TrimSpace(msgBodyHTML) == "" {
			return nil
		}
		subj := firstNonEmptyWave2a(
			msgSubj,
			SanitizeSchemaPlainField(doc.Text("h1"), 350),
			SanitizeSchemaPlainField(doc.AttrOf(`meta[property="og:site_name"]`, "content"), 350),
			SanitizeSchemaPlainField(doc.Text("title"), 350),
			ExtractSlugTitleFromURL(ctx.baseURL),
		)
		bodyHTML := firstNonEmptyWave2a(msgBodyHTML, doc.HTML("article"))
		author := SanitizeSchemaPlainField(doc.Text(".lia-user-name-link"), 120)
		bodyMD, links := wave2aHTMLToMD(bodyHTML, ctx.baseURL, ctx.htmlToMD)
		title := subj
		var mdParts []string
		if title != "" {
			mdParts = append(mdParts, "# "+escapeDeclMarkdownBrackets(title))
		}
		if author != "" {
			mdParts = append(mdParts, "- **Author**: "+escapeDeclMarkdownBrackets(author))
		}
		if bodyMD != "" {
			mdParts = append(mdParts, bodyMD)
		}
		if len(mdParts) == 0 {
			return nil
		}
		return &DeclarativePostFetchResult{
			ExtractorID: extractorID,
			Title:       title,
			Author:      author,
			Markdown:    strings.Join(mdParts, "\n\n"),
			Links:       links,
		}

	case "statuspage_html":
		if !strings.Contains(slice, "cdn.statuspage.io") &&
			!strings.Contains(slice, "statuspage.io/assets/") &&
			!strings.Contains(slice, "statuspage.io/api/v2/") &&
			!strings.Contains(slice, "sp-container") &&
			!strings.Contains(slice, "component-inner-container") &&
			!strings.Contains(slice, "Powered by Statuspage") &&
			!strings.Contains(slice, "data-component-id") {
			return nil
		}
		doc := ParseHTMLDoc(ctx.rawHTML, 512*1024)
		status := SanitizeSchemaPlainField(doc.Text(".page-status .status"), 200)
		allComps := doc.Select(".component-inner-container", 200)
		var compRows [][]string
		var recs []map[string]any
		truncated := false
		for _, comp := range allComps {
			cname := SanitizeSchemaPlainField(comp.Text(".name"), 160)
			if cname == "" {
				continue
			}
			if len(recs) >= maxWave2aExtractRecords {
				truncated = true
				break
			}
			cstat := SanitizeSchemaPlainField(comp.Text(".component-status"), 120)
			if cstat == "" {
				if attrStat, okAS := comp.Attr("data-component-status"); okAS {
					cstat = SanitizeSchemaPlainField(attrStat, 120)
				}
			}
			if cstat != "" {
				compRows = append(compRows, []string{cname, cstat})
			} else {
				compRows = append(compRows, []string{cname, "-"})
			}
			rec := map[string]any{"type": "component", "name": cname}
			if cid, okID := comp.Attr("data-component-id"); okID {
				if cleanID := SanitizeSchemaPlainField(cid, 64); cleanID != "" {
					rec["id"] = cleanID
				}
			}
			if cstat != "" {
				rec["status"] = cstat
			}
			recs = append(recs, rec)
		}
		if status == "" && len(compRows) == 0 {
			return nil
		}
		title := SanitizeSchemaPlainField(firstNonEmptyWave2a(
			doc.Text(".page-name"),
			doc.Text("h1"),
			doc.AttrOf(`meta[property="og:site_name"]`, "content"),
			doc.Text("title"),
			ExtractSlugTitleFromURL(ctx.baseURL),
		), 240)
		var mdParts []string
		if title != "" {
			mdParts = append(mdParts, "# "+escapeDeclMarkdownBrackets(title))
		}
		if status != "" {
			mdParts = append(mdParts, "- **Status**: "+escapeDeclMarkdownBrackets(status))
		}
		if len(compRows) > 0 {
			mdParts = append(mdParts, formatDeclarativeGFMTable([]string{"Component", "Status"}, compRows))
		}
		res := &DeclarativePostFetchResult{
			ExtractorID: extractorID,
			Title:       title,
			Description: status,
			Markdown:    strings.Join(mdParts, "\n\n"),
			Records:     recs,
		}
		if len(recs) > 0 {
			totalComps := len(allComps)
			if totalComps < len(recs) {
				totalComps = len(recs)
			}
			res.Total = wave2aIntPtr(totalComps)
			res.Returned = wave2aIntPtr(len(recs))
			if truncated {
				res.Truncated = wave2aBoolPtr(true)
			}
		}
		return res

	case "townnews_blox_html":
		if !strings.Contains(slice, "cdn.bloxcms.com") &&
			!strings.Contains(slice, "bloxcms.com/shared-content/") &&
			!strings.Contains(slice, "bloxcms.com/content/") &&
			!strings.Contains(slice, "tncms-") &&
			!strings.Contains(slice, "TN.Asset") {
			return nil
		}
		return extractWave2aSchemaFallbackHTML(ctx, extractorID, []string{"NewsArticle", "Article"})

	default:
		return nil
	}
}

func extractWave2aSchemaFallbackHTML(ctx *htmlExtractContextDeclHTML, extractorID string, wantTypes []string) *DeclarativePostFetchResult {
	ldObjs := ExtractJSONLDObjects(ctx.rawHTML, 50)
	for _, ld := range ldObjs {
		t := strings.ToLower(jsonScalarToString(ld["@type"]))
		for _, want := range wantTypes {
			if strings.Contains(t, strings.ToLower(want)) {
				name := firstNonEmptyWave2a(wave2aPlain(ld["headline"], 350), wave2aPlain(ld["name"], 350))
				desc := wave2aPlain(ld["description"], 1000)
				author := wave2aPlain(ld["author"], 200)
				if author == "" {
					if am, okAM := ld["author"].(map[string]any); okAM {
						author = wave2aPlain(am["name"], 200)
					} else if aa, okAA := ld["author"].([]any); okAA && len(aa) > 0 {
						var names []string
						for _, el := range aa {
							if s := wave2aPlain(el, 120); s != "" {
								names = append(names, s)
							} else if am, okAM := el.(map[string]any); okAM {
								if s2 := wave2aPlain(am["name"], 120); s2 != "" {
									names = append(names, s2)
								}
							}
						}
						author = strings.Join(names, ", ")
					}
				}
				pubDate := normalizeISODateWave2a(wave2aPlain(ld["datePublished"], 64))
				artBody := wave2aPlain(ld["articleBody"], 8000)
				if name != "" {
					if curMD := ctx.getMD(); strings.TrimSpace(curMD) != "" {
						return &DeclarativePostFetchResult{
							ExtractorID:   extractorID,
							Title:         name,
							Description:   desc,
							Author:        author,
							PublishedTime: pubDate,
							Markdown:      curMD,
						}
					}
					var parts []string
					parts = append(parts, "# "+escapeDeclMarkdownBrackets(name))
					var meta []string
					if author != "" {
						meta = append(meta, "- **By**: "+escapeDeclMarkdownBrackets(author))
					}
					if pubDate != "" {
						meta = append(meta, "- **Published**: "+pubDate)
					}
					if len(meta) > 0 {
						parts = append(parts, strings.Join(meta, "\n"))
					}
					if desc != "" {
						parts = append(parts, desc)
					}
					if artBody != "" {
						parts = append(parts, artBody)
					}
					return &DeclarativePostFetchResult{
						ExtractorID:   extractorID,
						Title:         name,
						Description:   desc,
						Author:        author,
						PublishedTime: pubDate,
						Markdown:      strings.Join(parts, "\n\n"),
					}
				}
			}
		}
	}
	return extractWave2aGenericHTMLFallback(ctx, extractorID)
}

func extractWave2aGenericHTMLFallback(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	if _, err := url.Parse(ctx.baseURL); err != nil {
		return nil
	}
	if curMD := ctx.getMD(); strings.TrimSpace(curMD) != "" {
		return &DeclarativePostFetchResult{
			ExtractorID: extractorID,
			Markdown:    curMD,
		}
	}
	doc := ParseHTMLDoc(ctx.rawHTML, 512*1024)
	title := SanitizeSchemaPlainField(firstNonEmptyWave2a(
		doc.Text("h1"),
		doc.AttrOf(`meta[property="og:site_name"]`, "content"),
		doc.Text("title"),
		ExtractSlugTitleFromURL(ctx.baseURL),
	), 350)
	bodyText := SanitizeSchemaPlainField(firstNonEmptyWave2a(doc.Text("main"), doc.Text("article"), doc.Text("body")), 8000)
	if title == "" && bodyText == "" {
		return nil
	}
	md := ""
	if title != "" {
		md = "# " + escapeDeclMarkdownBrackets(title)
	}
	if bodyText != "" {
		if md != "" {
			md += "\n\n"
		}
		md += bodyText
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Markdown:    md,
	}
}

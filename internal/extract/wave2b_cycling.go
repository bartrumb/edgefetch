package extract

import (
	"encoding/json"
	"fmt"
	stdhtml "html"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	wave2bCyclingMaxRecords   = 25
	wave2bCyclingMaxHTMLBytes = 512 * 1024
)

var (
	reWave2bCyclingNotFoundTitle = newLazyRegexp(`(?i)(?:^|\b)(?:404|page\s+not\s+found|not\s+found|error\s*404|we\s+couldn'?t\s+find\s+that\s+page|access\s+denied|attention\s+required|just\s+a\s+moment)(?:\b|$)`)
	reWave2bCyclingMaintTitle    = newLazyRegexp(`(?i)(?:scheduled\s+maintenance|temporarily\s+unavailable|service\s+unavailable|site\s+maintenance|under\s+maintenance|503\s+service)`)
	reWave2bCyclingErrorTitle    = newLazyRegexp(`(?i)^(?:(?:(?:403|404|500|502|503)\s+)?(?:internal\s+)?server\s+error|application\s+error|system\s+error|unexpected\s+error|error\s+page|(?:403|404|500|502|503|http\s+\d{3})\s+error|error\s+(?:403|404|500|502|503)|error)(?:\s*[|\-\x{2013}\x{2014}:]\s*.*)?$|^.*(?:\s*[|\-\x{2013}\x{2014}:]\s*error)$`)
	reWave2bCyclingPriceNum      = newLazyRegexp(`(?:USD|CAD|EUR|GBP|AUD|CHF|JPY|\$|€|£)?\s*([0-9][0-9,]*(?:\.[0-9]{1,2})?)`)
	reWave2bCyclingULStd         = newLazyRegexp(`(?i)\b((?:ANSI/CAN/)?UL\s*(?:2849|2271|2272|2580)|16\s*CFR\s*(?:Part\s*)?120[0-9]|ASTM\s*[A-Z]\d+(?:-\d+)?)\b`)
	reWave2bCyclingSpecKVColon   = newLazyRegexp(`^([A-Za-z0-9][A-Za-z0-9\s/&().-]{1,64}):\s+(.+)$`)
)

func formatWave2bCyclingJSONMode(mode string, parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	switch mode {
	case "bike_index_json":
		return formatBikeIndexJSON(parsed, origURL)
	case "trailforks_api_json":
		return formatTrailforksAPIJSON(parsed, origURL)
	default:
		return nil, false
	}
}

func runWave2bCyclingHTMLMode(mode string, ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	if ctx == nil || ctx.rawHTML == "" {
		return nil
	}
	switch mode {
	case "bike_index_html":
		return runBikeIndexHTML(ctx, extractorID)
	case "specialized_html":
		return runSpecializedHTML(ctx, extractorID)
	case "outdoor_retail_specs_html":
		return runOutdoorRetailSpecsHTML(ctx, extractorID)
	case "trailforks_mtb_html":
		return runTrailforksMTBHTML(ctx, extractorID)
	case "ebike_state_laws_html":
		return runEbikeStateLawsHTML(ctx, extractorID)
	case "cpsc_ebike_battery_html":
		return runCpscEbikeBatteryHTML(ctx, extractorID)
	default:
		return nil
	}
}

func isCyclingNegativeTitleDeclHTML(title string) bool {
	if title == "" {
		return false
	}
	return reWave2bCyclingNotFoundTitle.MatchString(title) ||
		reWave2bCyclingMaintTitle.MatchString(title) ||
		reWave2bCyclingErrorTitle.MatchString(title)
}

func hasCyclingNegativeURLDeclHTML(baseURL string) bool {
	uLower := strings.ToLower(strings.TrimSpace(baseURL))
	if uLower == "" {
		return false
	}
	if strings.Contains(uLower, "/404") ||
		strings.Contains(uLower, "/not-found") ||
		strings.Contains(uLower, "/maintenance") ||
		strings.Contains(uLower, "error=true") {
		return true
	}
	pathOnly := uLower
	if schemeIdx := strings.Index(pathOnly, "://"); schemeIdx >= 0 {
		rest := pathOnly[schemeIdx+3:]
		if slashIdx := strings.IndexByte(rest, '/'); slashIdx >= 0 {
			pathOnly = rest[slashIdx:]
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
		strings.HasSuffix(pathOnly, "/error.htm")
}

func hasCyclingNegativeShellDeclHTML(rawHTML, baseURL string) bool {
	if len(rawHTML) == 0 {
		return true
	}
	if hasCyclingNegativeURLDeclHTML(baseURL) {
		return true
	}

	probe := rawHTML
	if len(probe) > 65536 {
		probe = probe[:65536]
	}
	lower := asciiLowerExtractString(probe)
	if strings.Contains(lower, "cf-browser-verification") ||
		strings.Contains(lower, "challenge-platform") ||
		strings.Contains(lower, "errors.edgesuite.net") ||
		strings.Contains(lower, "<title>access denied</title>") ||
		strings.Contains(lower, "you don't have permission to access") ||
		strings.Contains(lower, "attention required! | cloudflare") {
		return true
	}

	title := extractTitleLinearQuick(probe)
	if isCyclingNegativeTitleDeclHTML(title) {
		return true
	}

	// Fast empty SPA shell guard: <div id="root"></div> / <div id="app"></div> / <div id="__next"></div> with negligible visible text.
	if len(rawHTML) < 4096 &&
		(strings.Contains(lower, `<div id="root"></div>`) ||
			strings.Contains(lower, `<div id="app"></div>`) ||
			strings.Contains(lower, `<div id="__next"></div>`)) &&
		!strings.Contains(lower, "<article") &&
		!strings.Contains(lower, "<table") &&
		!strings.Contains(lower, "<h1") &&
		!strings.Contains(lower, "application/ld+json") {
		return true
	}
	return false
}

func extractTitleLinearQuick(probe string) string {
	src := probe
	if strings.Contains(src, "<!--") {
		src = stripHtmlCommentsLinearGo(src, false)
	}
	if indexFoldASCIIExtract(src, "<svg") >= 0 {
		src = stripHTMLDropTagsDeclHTML(src, map[string]bool{"svg": true})
	}
	open, ok := findOpenTagLinearDeclHTML(src, "title", nil, 0)
	if !ok {
		return ""
	}
	cStart, _, cOk := findCloseTagLinearDeclHTML(src, "title", open.openEnd)
	if !cOk || cStart < open.openEnd || cStart-open.openEnd > 512 {
		return ""
	}
	return SanitizeSchemaPlainField(stdhtml.UnescapeString(src[open.openEnd:cStart]), 256)
}

func extractLinearScriptByPredDeclHTML(rawHTML string, pred func(attrStr string) bool, maxBytes int) []string {
	limit := len(rawHTML)
	if limit > maxBytes {
		limit = maxBytes
	}
	src := rawHTML[:limit]
	var out []string
	pos := 0
	for pos < len(src) && len(out) < 16 {
		open, ok := findOpenTagLinearDeclHTML(src, "script", pred, pos)
		if !ok {
			break
		}
		if open.selfClosing {
			pos = open.openEnd
			continue
		}
		cStart, cEnd, cOk := findCloseTagLinearDeclHTML(src, "script", open.openEnd)
		if !cOk {
			break
		}
		if cStart > open.openEnd && cStart-open.openEnd <= 512*1024 {
			body := strings.TrimSpace(src[open.openEnd:cStart])
			if body != "" {
				out = append(out, body)
			}
		}
		pos = cEnd
	}
	return out
}

func jsonLDHasType(obj map[string]any, wanted string) bool {
	if obj == nil {
		return false
	}
	wantLower := strings.ToLower(wanted)
	check := func(s string) bool {
		s = strings.TrimSpace(strings.ToLower(s))
		if idx := strings.LastIndexAny(s, "/:"); idx >= 0 {
			s = s[idx+1:]
		}
		return s == wantLower
	}
	switch t := obj["@type"].(type) {
	case string:
		return check(t)
	case []any:
		for _, item := range t {
			if str, ok := item.(string); ok && check(str) {
				return true
			}
		}
	}
	return false
}

func parseStrictCyclingPrice(raw string) (string, string) {
	cleaned := strings.ReplaceAll(strings.TrimSpace(raw), "$$", "$")
	if cleaned == "" || strings.HasPrefix(cleaned, "-") {
		return "", ""
	}
	var currency string
	upper := strings.ToUpper(cleaned)
	switch {
	case strings.Contains(upper, "USD") || strings.Contains(cleaned, "$"):
		currency = "USD"
	case strings.Contains(upper, "EUR") || strings.Contains(cleaned, "€"):
		currency = "EUR"
	case strings.Contains(upper, "GBP") || strings.Contains(cleaned, "£"):
		currency = "GBP"
	case strings.Contains(upper, "CAD"):
		currency = "CAD"
	case strings.Contains(upper, "AUD"):
		currency = "AUD"
	}
	m := reWave2bCyclingPriceNum.FindStringSubmatch(cleaned)
	if len(m) < 2 {
		return "", ""
	}
	numStr := strings.ReplaceAll(m[1], ",", "")
	val, err := strconv.ParseFloat(numStr, 64)
	if err != nil || val <= 0 || val > 1_000_000 {
		return "", ""
	}
	return strconv.FormatFloat(val, 'f', 2, 64), currency
}

func normalizeBikeIndexUnixTimestamp(v any) string {
	f, ok := parseFiniteFloatWave2b(v)
	if !ok || f <= 0 {
		return normalizeDateWave2b(jsonScalarToString(v))
	}
	sec := int64(f)
	if sec < 631152000 || sec > 4102444800 { // 1990-01-01 .. 2100-01-01
		return ""
	}
	return time.Unix(sec, 0).UTC().Format(time.RFC3339)
}

func normalizeAvailabilityDeclHTML(raw string) string {
	lower := strings.ToLower(strings.TrimSpace(raw))
	switch {
	case lower == "":
		return ""
	case strings.Contains(lower, "outofstock") ||
		strings.Contains(lower, "out of stock") ||
		strings.Contains(lower, "sold out") ||
		strings.Contains(lower, "not available") ||
		strings.Contains(lower, "unavailable") ||
		strings.Contains(lower, "discontinued"):
		return "OutOfStock"
	case strings.Contains(lower, "preorder") || strings.Contains(lower, "pre-order"):
		return "PreOrder"
	case strings.Contains(lower, "backorder") || strings.Contains(lower, "back-order"):
		return "BackOrder"
	case strings.Contains(lower, "limitedavailability") || strings.Contains(lower, "limited availability"):
		return "LimitedAvailability"
	case strings.Contains(lower, "instock") ||
		strings.Contains(lower, "in stock") ||
		strings.Contains(lower, "available") ||
		strings.Contains(lower, "onlineonly") ||
		strings.Contains(lower, "instoreonly"):
		return "InStock"
	default:
		return ""
	}
}

func formatBikeIndexBikeRecord(b map[string]any, origURL string) (map[string]any, []string, string) {
	id := wave2aPlain(b["id"], 64)
	title := wave2aPlain(b["title"], 256)
	serial := wave2aPlain(b["serial"], 128)
	mfr := wave2aPlain(b["manufacturer_name"], 128)
	model := wave2aPlain(b["frame_model"], 128)
	yearStr := ""
	if y, ok := parseFiniteFloatWave2b(b["year"]); ok && y >= 1900 && y <= 2035 {
		yearStr = strconv.Itoa(int(y))
	}
	frameSize := wave2aPlain(b["frame_size"], 64)
	stolen, _ := b["stolen"].(bool)
	dateStolen := normalizeBikeIndexUnixTimestamp(b["date_stolen"])
	stolenLoc := wave2aPlain(b["stolen_location"], 200)
	if stolenLoc == "" {
		stolenLoc = wave2aPlain(b["location_found"], 200)
	}
	status := wave2aPlain(b["status"], 64)
	desc := wave2aPlain(b["description"], 1000)
	bikeURL := SanitizeSchemaHTTPSURL(b["url"], origURL)
	if bikeURL == "" && id != "" {
		bikeURL = "https://bikeindex.org/bikes/" + id
	}

	var colors []string
	if rawColors, ok := b["frame_colors"].([]any); ok {
		for _, c := range rawColors {
			if cs := wave2aPlain(c, 48); cs != "" {
				colors = append(colors, cs)
			}
			if len(colors) >= 8 {
				break
			}
		}
	}

	rec := map[string]any{
		"source": "bike-index",
	}
	if id != "" {
		rec["id"] = id
	}
	if title != "" {
		rec["title"] = title
	}
	if serial != "" {
		rec["serial"] = serial
	}
	if mfr != "" {
		rec["manufacturer"] = mfr
	}
	if model != "" {
		rec["frameModel"] = model
	}
	if yearStr != "" {
		rec["year"] = yearStr
	}
	if frameSize != "" {
		rec["frameSize"] = frameSize
	}
	if len(colors) > 0 {
		rec["colors"] = colors
	}
	rec["stolen"] = stolen
	if dateStolen != "" {
		rec["dateStolen"] = dateStolen
	}
	if stolenLoc != "" {
		rec["stolenLocation"] = stolenLoc
	}
	if status != "" {
		rec["status"] = status
	}
	if sr, ok := b["stolen_record"].(map[string]any); ok {
		if lat, lng, okGeo := parseValidLatLngWave2b(sr["latitude"], sr["longitude"]); okGeo {
			rec["latitude"] = lat
			rec["longitude"] = lng
		}
	}
	if desc != "" {
		rec["description"] = desc
	}
	if bikeURL != "" {
		rec["url"] = bikeURL
	}

	statusLabel := status
	if statusLabel == "" {
		if stolen {
			statusLabel = "Stolen"
		} else {
			statusLabel = "Registered"
		}
	}
	displayTitle := title
	if displayTitle == "" {
		displayTitle = strings.TrimSpace(yearStr + " " + mfr + " " + model)
	}
	if displayTitle == "" {
		displayTitle = "Bike #" + id
	}
	row := []string{
		displayTitle,
		mfr,
		serial,
		statusLabel,
		stolenLoc,
	}
	return rec, row, bikeURL
}

func formatBikeIndexJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok {
		return nil, false
	}
	if isWave2bJSONErrorObject(obj) {
		return nil, false
	}

	// Single bike endpoint: /api/v3/bikes/{id} -> {"bike": {...}}
	if bikeObj, hasBike := obj["bike"].(map[string]any); hasBike && len(bikeObj) > 0 {
		rec, _, bikeURL := formatBikeIndexBikeRecord(bikeObj, origURL)
		title := wave2aPlain(rec["title"], 256)
		if title == "" {
			title = "Bike Index Record"
		}
		var bullets []string
		if id := wave2aPlain(rec["id"], 64); id != "" {
			bullets = append(bullets, "- **Bike Index ID**: `"+id+"`")
		}
		if mfr := wave2aPlain(rec["manufacturer"], 128); mfr != "" {
			bullets = append(bullets, "- **Manufacturer**: "+mfr)
		}
		if model := wave2aPlain(rec["frameModel"], 128); model != "" {
			bullets = append(bullets, "- **Model**: "+model)
		}
		if yr := wave2aPlain(rec["year"], 16); yr != "" {
			bullets = append(bullets, "- **Year**: "+yr)
		}
		if ser := wave2aPlain(rec["serial"], 128); ser != "" {
			bullets = append(bullets, "- **Serial**: `"+ser+"`")
		}
		if fs := wave2aPlain(rec["frameSize"], 64); fs != "" {
			bullets = append(bullets, "- **Frame Size**: "+fs)
		}
		if stolen, _ := rec["stolen"].(bool); stolen {
			bullets = append(bullets, "- **Status**: Stolen")
		} else if st := wave2aPlain(rec["status"], 64); st != "" {
			bullets = append(bullets, "- **Status**: "+st)
		}
		if loc := wave2aPlain(rec["stolenLocation"], 200); loc != "" {
			bullets = append(bullets, "- **Location**: "+loc)
		}
		if ds := wave2aPlain(rec["dateStolen"], 64); ds != "" {
			bullets = append(bullets, "- **Date Stolen**: "+ds)
		}
		if bikeURL != "" {
			bullets = append(bullets, "- **URL**: ["+escapeDeclMarkdownBrackets(title)+"]("+bikeURL+")")
		}
		blocks := []string{"# " + escapeDeclMarkdownBrackets(title), strings.Join(bullets, "\n")}
		if desc := wave2aPlain(rec["description"], 1000); desc != "" {
			blocks = append(blocks, desc)
		}
		var links []string
		if bikeURL != "" {
			links = append(links, bikeURL)
		}
		return &DeclarativeFormattedDoc{
			Title:         title,
			Description:   wave2aPlain(rec["description"], 300),
			PublishedTime: wave2aPlain(rec["dateStolen"], 64),
			Markdown:      strings.Join(blocks, "\n\n"),
			Links:         links,
			Records:       []map[string]any{rec},
			Total:         wave2aIntPtr(1),
			Returned:      wave2aIntPtr(1),
			Truncated:     wave2aBoolPtr(false),
		}, true
	}

	// Search endpoint: /api/v3/search -> {"bikes": [...]}
	bikesRaw, hasBikes := obj["bikes"].([]any)
	if !hasBikes {
		return nil, false
	}
	totalCount := len(bikesRaw)
	var recs []map[string]any
	var rows [][]string
	var links []string
	seenLinks := make(map[string]bool)
	for _, item := range bikesRaw {
		bMap, okMap := item.(map[string]any)
		if !okMap || len(bMap) == 0 {
			continue
		}
		if len(recs) >= wave2bCyclingMaxRecords {
			break
		}
		rec, row, bikeURL := formatBikeIndexBikeRecord(bMap, origURL)
		recs = append(recs, rec)
		rows = append(rows, row)
		if bikeURL != "" && !seenLinks[bikeURL] {
			seenLinks[bikeURL] = true
			links = append(links, bikeURL)
		}
	}
	if len(recs) == 0 && len(bikesRaw) > 0 {
		return nil, false
	}

	title := "Bike Index Registry Results"
	if q := extractQueryFromOrigURLWave2b(origURL); q != "" {
		title = "Bike Index Search: " + q
	}
	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	blocks = append(blocks, fmt.Sprintf("- **Returned**: %d of %d", len(recs), totalCount))
	if len(rows) > 0 {
		blocks = append(blocks, "## Bikes\n\n"+formatDeclarativeGFMTable([]string{"Title", "Manufacturer", "Serial", "Status", "Location"}, rows))
	} else {
		blocks = append(blocks, "No matching bikes found.")
	}
	truncated := totalCount > len(recs)
	outDoc := &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  strings.Join(blocks, "\n\n"),
		Links:     links,
		Records:   recs,
		Total:     wave2aIntPtr(totalCount),
		Returned:  wave2aIntPtr(len(recs)),
		Truncated: wave2aBoolPtr(truncated),
	}
	if truncated {
		outDoc.NextCursor = strconv.Itoa(len(recs))
	}
	return outDoc, true
}

func runBikeIndexHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	if hasCyclingNegativeShellDeclHTML(ctx.rawHTML, ctx.baseURL) {
		return nil
	}
	doc := ParseHTMLDoc(ctx.rawHTML, wave2bCyclingMaxHTMLBytes)
	title := SanitizeSchemaPlainField(doc.Text("h1"), 256)
	if title == "" {
		title = SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "og:title"), 256)
	}
	if title == "" {
		title = SanitizeSchemaPlainField(doc.Text("title"), 256)
	}
	if title == "" || isCyclingNegativeTitleDeclHTML(title) {
		return nil
	}

	desc := SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "og:description"), 1000)
	if desc == "" {
		desc = SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "description"), 1000)
	}

	specs := doc.DLMap("dl")
	rec := map[string]any{
		"source": "bike-index",
		"title":  title,
		"url":    ctx.baseURL,
	}
	var bullets []string
	if len(ctx.parts) >= 2 && strings.EqualFold(ctx.parts[0], "bikes") {
		rec["id"] = ctx.parts[1]
		bullets = append(bullets, "- **Bike Index ID**: `"+ctx.parts[1]+"`")
	}
	keys := make([]string, 0, len(specs))
	for k := range specs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v := SanitizeSchemaPlainField(specs[k], 256)
		if v == "" {
			continue
		}
		bullets = append(bullets, "- **"+escapeDeclMarkdownBrackets(k)+"**: "+v)
		switch {
		case strings.Contains(k, "serial"):
			rec["serial"] = v
		case strings.Contains(k, "manufacturer") || strings.Contains(k, "make"):
			rec["manufacturer"] = v
		case strings.Contains(k, "model"):
			rec["frameModel"] = v
		case strings.Contains(k, "year"):
			rec["year"] = v
		case strings.Contains(k, "location"):
			rec["stolenLocation"] = v
		}
	}
	if len(bullets) == 0 && desc == "" {
		return nil
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if desc != "" {
		blocks = append(blocks, desc)
	}
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       []string{ctx.baseURL},
		Records:     []map[string]any{rec},
		Total:       wave2aIntPtr(1),
		Returned:    wave2aIntPtr(1),
		Truncated:   wave2aBoolPtr(false),
	}
}

func runSpecializedHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	if hasCyclingNegativeShellDeclHTML(ctx.rawHTML, ctx.baseURL) {
		return nil
	}
	doc := ParseHTMLDoc(ctx.rawHTML, wave2bCyclingMaxHTMLBytes)
	title := SanitizeSchemaPlainField(doc.Text("h1"), 256)
	if title == "" {
		title = SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "og:title"), 256)
	}
	if title == "" {
		title = SanitizeSchemaPlainField(doc.Text("title"), 256)
	}
	if title == "" || isCyclingNegativeTitleDeclHTML(title) {
		return nil
	}

	desc := SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "og:description"), 1200)
	if desc == "" {
		desc = SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "description"), 1200)
	}

	var sku, price, currency, availability string
	// Optional Product JSON-LD fallback if present
	for _, ld := range extractJSONLDObjectsDeclHTML(ctx.rawHTML, 32) {
		if !jsonLDHasType(ld, "Product") && !jsonLDHasType(ld, "ProductGroup") {
			continue
		}
		if s := wave2aPlain(ld["sku"], 64); s != "" {
			sku = s
		}
		if mpn := wave2aPlain(ld["mpn"], 64); sku == "" && mpn != "" {
			sku = mpn
		}
		extractOffer := func(o map[string]any) {
			if price == "" {
				p, c := parseStrictCyclingPrice(jsonScalarToString(o["price"]))
				if p != "" {
					price = p
					if nc := normalizeCurrencyWave2b(o["priceCurrency"]); nc != "" {
						currency = nc
					} else {
						currency = c
					}
				}
			}
			if availability == "" {
				availability = normalizeAvailabilityDeclHTML(jsonScalarToString(o["availability"]))
			}
		}
		switch off := ld["offers"].(type) {
		case map[string]any:
			extractOffer(off)
		case []any:
			for _, elem := range off {
				if m, ok := elem.(map[string]any); ok {
					extractOffer(m)
					if price != "" {
						break
					}
				}
			}
		}
	}

	// Specialized live PDP selectors (`[data-testid="pdp-pricing"]`, `[data-testid="in-stock-attribute"]`)
	if price == "" {
		if priceText := doc.Text(`[data-testid="pdp-pricing"]`); priceText != "" {
			p, c := parseStrictCyclingPrice(priceText)
			if p != "" {
				price = p
				currency = c
			}
		}
	}
	if currency == "" && price != "" {
		if metaCurr := normalizeCurrencyWave2b(extractMetaContentDeclHTML(ctx.rawHTML, "product:price:currency")); metaCurr != "" {
			currency = metaCurr
		} else if ogCurr := normalizeCurrencyWave2b(extractMetaContentDeclHTML(ctx.rawHTML, "og:price:currency")); ogCurr != "" {
			currency = ogCurr
		} else {
			currency = "USD"
		}
	}
	if availability == "" {
		for _, availNode := range doc.Select(`[data-testid="in-stock-attribute"]`, 20) {
			if norm := normalizeAvailabilityDeclHTML(availNode.Text()); norm != "" {
				availability = norm
				break
			}
		}
	}
	if sku == "" && len(ctx.parts) >= 2 {
		for i := 0; i+1 < len(ctx.parts); i++ {
			if ctx.parts[i] == "p" && ctx.parts[i+1] != "" {
				sku = SanitizeSchemaPlainField(ctx.parts[i+1], 64)
				break
			}
		}
	}

	// Technical Specifications (`[data-testid="tech-specs-accordion-children"]` / `#technical-specifications`)
	var specRows [][]string
	var specRecs []map[string]any
	specContainer := doc.First(`[data-testid="tech-specs-accordion-children"]`)
	if specContainer == nil {
		specContainer = doc.First("#technical-specifications")
	}
	if specContainer != nil {
		// Specialized renders <h4> category headings and component divs containing sibling <p> key/value pairs,
		// with <p>Key: Value</p>, <dl>, and <table> as fallbacks.
		nodes := specContainer.Select("h4, p", 240)
		currentCategory := ""
		seenSpecs := make(map[string]bool)
		addSpec := func(k, v, cat string) {
			k = SanitizeSchemaPlainField(strings.TrimSuffix(strings.TrimSpace(k), ":"), 100)
			v = SanitizeSchemaPlainField(strings.TrimSpace(v), 400)
			if k == "" || v == "" {
				return
			}
			dedupKey := strings.ToLower(k) + "\x00" + strings.ToLower(v)
			if seenSpecs[dedupKey] {
				return
			}
			seenSpecs[dedupKey] = true
			if len(specRows) < 40 {
				specRows = append(specRows, []string{k, v})
			}
			if len(specRecs) < 40 {
				rec := map[string]any{"type": "spec", "name": k, "value": v}
				if cat != "" {
					rec["category"] = cat
				}
				specRecs = append(specRecs, rec)
			}
		}
		for i := 0; i < len(nodes); i++ {
			nd := nodes[i]
			if nd.Tag() == "h4" {
				currentCategory = SanitizeSchemaPlainField(nd.Text(), 80)
				continue
			}
			txt := SanitizeSchemaPlainField(nd.Text(), 500)
			if txt == "" {
				continue
			}
			if i+1 < len(nodes) && nodes[i+1].Tag() == "p" && nd.node != nil && nodes[i+1].node != nil && nd.node.parent != nil && nd.node.parent == nodes[i+1].node.parent {
				nextTxt := SanitizeSchemaPlainField(nodes[i+1].Text(), 500)
				pCount := 0
				for _, ch := range nd.node.parent.children {
					if ch.kind == nodeElementDOM && ch.name == "p" {
						pCount++
					}
				}
				kvCur := reWave2bCyclingSpecKVColon.MatchString(txt)
				kvNext := reWave2bCyclingSpecKVColon.MatchString(nextTxt)
				if nextTxt != "" && ((pCount == 2 && nd.node.parent != specContainer.node && (!kvCur || !kvNext)) || (!kvCur && !kvNext && len(txt) <= 80)) {
					addSpec(txt, nextTxt, currentCategory)
					i++
					continue
				}
			}
			if m := reWave2bCyclingSpecKVColon.FindStringSubmatch(txt); len(m) >= 3 {
				addSpec(m[1], m[2], currentCategory)
			}
		}
		if len(specRows) == 0 {
			dl := specContainer.DLMap()
			keys := make([]string, 0, len(dl))
			for k := range dl {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				v := SanitizeSchemaPlainField(dl[k], 400)
				if v == "" {
					continue
				}
				specRows = append(specRows, []string{k, v})
				if len(specRecs) < wave2bCyclingMaxRecords-1 {
					specRecs = append(specRecs, map[string]any{"type": "spec", "name": k, "value": v})
				}
			}
		}
		if len(specRows) == 0 {
			for _, tr := range specContainer.TableRows() {
				if len(tr) >= 2 && tr[0] != "" && tr[1] != "" {
					k := SanitizeSchemaPlainField(tr[0], 100)
					v := SanitizeSchemaPlainField(tr[1], 400)
					specRows = append(specRows, []string{k, v})
					if len(specRecs) < wave2bCyclingMaxRecords-1 {
						specRecs = append(specRecs, map[string]any{"type": "spec", "name": k, "value": v})
					}
				}
			}
		}
	}

	// Geometry Table (`#geometry table` or `.geometry-table table`)
	var geoHeaders []string
	var geoRows [][]string
	geoTable := doc.First("#geometry table")
	if geoTable == nil {
		geoTable = doc.First(".geometry-table table")
	}
	if geoTable == nil {
		geoTable = doc.First(".geometry table")
	}
	if geoTable != nil {
		rawRows := geoTable.TableRows()
		if len(rawRows) >= 2 && len(rawRows[0]) >= 2 {
			geoHeaders = rawRows[0]
			for _, r := range rawRows[1:] {
				if len(r) == len(geoHeaders) {
					geoRows = append(geoRows, r)
				}
			}
		}
	}
	if len(specRows) == 0 {
		for _, sel := range []string{"table.tech-specs", "#specs table", ".product-specs table"} {
			if tbl := doc.First(sel); tbl != nil {
				for _, tr := range tbl.TableRows() {
					if len(tr) >= 2 && tr[0] != "" && tr[1] != "" {
						k := SanitizeSchemaPlainField(tr[0], 100)
						v := SanitizeSchemaPlainField(tr[1], 400)
						specRows = append(specRows, []string{k, v})
						if len(specRecs) < wave2bCyclingMaxRecords-2 {
							specRecs = append(specRecs, map[string]any{"type": "spec", "name": k, "value": v})
						}
					}
				}
				if len(specRows) > 0 {
					break
				}
			}
		}
	}

	// Manuals / Downloads (`#manual-downloads a[href]`)
	var manualLinks []string
	var manualBullets []string
	seenManuals := make(map[string]bool)
	if manuals := doc.First("#manual-downloads"); manuals != nil {
		for _, a := range manuals.Select("a", 20) {
			href := SanitizeSchemaHTTPSURL(a.AttrOrEmpty("href"), ctx.baseURL)
			if href == "" || seenManuals[href] {
				continue
			}
			seenManuals[href] = true
			label := SanitizeSchemaPlainField(a.Text(), 120)
			if label == "" {
				label = "Manual PDF"
			}
			manualLinks = append(manualLinks, href)
			manualBullets = append(manualBullets, "- ["+escapeDeclMarkdownBrackets(label)+"]("+href+")")
		}
	}

	if price == "" && len(specRows) == 0 && len(geoRows) == 0 && desc == "" {
		return nil
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	var bullets []string
	bullets = append(bullets, "- **Brand**: Specialized")
	if sku != "" {
		bullets = append(bullets, "- **SKU**: `"+sku+"`")
	}
	if price != "" {
		bullets = append(bullets, "- **Price**: "+price+" "+currency)
	}
	if availability != "" {
		bullets = append(bullets, "- **Availability**: "+availability)
	}
	blocks = append(blocks, strings.Join(bullets, "\n"))
	if desc != "" {
		blocks = append(blocks, desc)
	}
	if len(specRows) > 0 {
		blocks = append(blocks, "## Technical Specifications\n\n"+formatDeclarativeGFMTable([]string{"Specification", "Value"}, specRows))
	}
	if len(geoRows) > 0 {
		blocks = append(blocks, "## Geometry\n\n"+formatDeclarativeGFMTable(geoHeaders, geoRows))
	}
	if len(manualBullets) > 0 {
		blocks = append(blocks, "## Manuals & Downloads\n\n"+strings.Join(manualBullets, "\n"))
	}

	prodRec := map[string]any{
		"type":  "product",
		"brand": "Specialized",
		"title": title,
		"url":   ctx.baseURL,
	}
	if sku != "" {
		prodRec["sku"] = sku
	}
	if price != "" {
		prodRec["price"] = price
		prodRec["currency"] = currency
	}
	if availability != "" {
		prodRec["availability"] = availability
	}

	recs := append([]map[string]any{prodRec}, specRecs...)
	totalRecs := len(recs)
	if len(recs) > wave2bCyclingMaxRecords {
		recs = recs[:wave2bCyclingMaxRecords]
	}

	links := append([]string{ctx.baseURL}, manualLinks...)
	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       links,
		Records:     recs,
		Total:       wave2aIntPtr(totalRecs),
		Returned:    wave2aIntPtr(len(recs)),
		Truncated:   wave2aBoolPtr(totalRecs > len(recs)),
	}
}

func runOutdoorRetailSpecsHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	if hasCyclingNegativeShellDeclHTML(ctx.rawHTML, ctx.baseURL) {
		return nil
	}
	doc := ParseHTMLDoc(ctx.rawHTML, wave2bCyclingMaxHTMLBytes)
	title := SanitizeSchemaPlainField(doc.Text("h1"), 256)
	if title == "" {
		title = SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "og:title"), 256)
	}
	if title == "" {
		title = SanitizeSchemaPlainField(doc.Text("title"), 256)
	}
	if title == "" || isCyclingNegativeTitleDeclHTML(title) {
		return nil
	}

	var brand, sku, gtin, price, currency, availability, desc string
	for _, ld := range extractJSONLDObjectsDeclHTML(ctx.rawHTML, 32) {
		if !jsonLDHasType(ld, "Product") && !jsonLDHasType(ld, "ProductGroup") {
			continue
		}
		if n := wave2aPlain(ld["name"], 256); n != "" {
			title = n
		}
		if d := wave2aPlain(ld["description"], 1200); d != "" {
			desc = d
		}
		if s := wave2aPlain(ld["sku"], 64); s != "" {
			sku = s
		} else if mpn := wave2aPlain(ld["mpn"], 64); sku == "" && mpn != "" {
			sku = mpn
		}
		for _, gKey := range []string{"gtin13", "gtin12", "gtin14", "gtin8", "gtin"} {
			if rawG := jsonScalarToString(ld[gKey]); rawG != "" {
				if strictG := NormalizeStrictGTIN(rawG); strictG != "" {
					gtin = strictG
					break
				}
			}
		}
		switch b := ld["brand"].(type) {
		case string:
			brand = SanitizeSchemaPlainField(b, 128)
		case map[string]any:
			brand = wave2aPlain(b["name"], 128)
		}
		parseOffer := func(o map[string]any) {
			if price == "" {
				p, c := parseStrictCyclingPrice(jsonScalarToString(o["price"]))
				if p != "" {
					price = p
					if nc := normalizeCurrencyWave2b(o["priceCurrency"]); nc != "" {
						currency = nc
					} else {
						currency = c
					}
				}
			}
			if availability == "" {
				availability = normalizeAvailabilityDeclHTML(jsonScalarToString(o["availability"]))
			}
		}
		switch off := ld["offers"].(type) {
		case map[string]any:
			parseOffer(off)
		case []any:
			for _, elem := range off {
				if m, ok := elem.(map[string]any); ok {
					parseOffer(m)
					if price != "" {
						break
					}
				}
			}
		}
	}

	if desc == "" {
		desc = SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "og:description"), 1200)
	}
	if desc == "" {
		desc = SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "description"), 1200)
	}
	if brand == "" {
		brand = SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "og:site_name"), 128)
	}
	if brand == "" {
		switch {
		case strings.Contains(ctx.host, "rei.com"):
			brand = "REI Co-op"
		case strings.Contains(ctx.host, "backcountry.com"):
			brand = "Backcountry"
		case strings.Contains(ctx.host, "competitivecyclist.com"):
			brand = "Competitive Cyclist"
		}
	}

	var specRows [][]string
	var specRecs []map[string]any
	for _, sel := range []string{"table.tech-specs", "#specs table", ".product-specs table", "table"} {
		tbl := doc.First(sel)
		if tbl == nil {
			continue
		}
		for _, r := range tbl.TableRows() {
			if len(r) >= 2 && r[0] != "" && r[1] != "" {
				k := SanitizeSchemaPlainField(r[0], 100)
				v := SanitizeSchemaPlainField(r[1], 400)
				specRows = append(specRows, []string{k, v})
				if len(specRecs) < wave2bCyclingMaxRecords-1 {
					specRecs = append(specRecs, map[string]any{"type": "spec", "name": k, "value": v})
				}
			}
		}
		if len(specRows) > 0 {
			break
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
			v := SanitizeSchemaPlainField(dl[k], 400)
			if v == "" {
				continue
			}
			specRows = append(specRows, []string{k, v})
			if len(specRecs) < wave2bCyclingMaxRecords-1 {
				specRecs = append(specRecs, map[string]any{"type": "spec", "name": k, "value": v})
			}
		}
	}

	if price == "" && sku == "" && gtin == "" && len(specRows) == 0 {
		return nil
	}

	var bullets []string
	if brand != "" {
		bullets = append(bullets, "- **Brand**: "+brand)
	}
	if sku != "" {
		bullets = append(bullets, "- **SKU**: `"+sku+"`")
	}
	if gtin != "" {
		bullets = append(bullets, "- **GTIN**: `"+gtin+"`")
	}
	if price != "" {
		if currency == "" {
			currency = "USD"
		}
		bullets = append(bullets, "- **Price**: "+price+" "+currency)
	}
	if availability != "" {
		bullets = append(bullets, "- **Availability**: "+availability)
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if desc != "" {
		blocks = append(blocks, desc)
	}
	if len(specRows) > 0 {
		blocks = append(blocks, "## Technical Specifications\n\n"+formatDeclarativeGFMTable([]string{"Attribute", "Value"}, specRows))
	}

	prodRec := map[string]any{
		"type":  "product",
		"title": title,
		"url":   ctx.baseURL,
	}
	if brand != "" {
		prodRec["brand"] = brand
	}
	if sku != "" {
		prodRec["sku"] = sku
	}
	if gtin != "" {
		prodRec["gtin"] = gtin
	}
	if price != "" {
		prodRec["price"] = price
		prodRec["currency"] = currency
	}
	if availability != "" {
		prodRec["availability"] = availability
	}

	recs := append([]map[string]any{prodRec}, specRecs...)
	totalRecs := len(recs)
	if len(recs) > wave2bCyclingMaxRecords {
		recs = recs[:wave2bCyclingMaxRecords]
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       []string{ctx.baseURL},
		Records:     recs,
		Total:       wave2aIntPtr(totalRecs),
		Returned:    wave2aIntPtr(len(recs)),
		Truncated:   wave2aBoolPtr(totalRecs > len(recs)),
	}
}

func formatTrailforksTrailRecord(t map[string]any, origURL string) (map[string]any, []string, string) {
	id := wave2aPlain(t["trailid"], 64)
	if id == "" {
		id = wave2aPlain(t["id"], 64)
	}
	title := wave2aPlain(t["title"], 256)
	if title == "" {
		title = wave2aPlain(t["name"], 256)
	}
	diff := wave2aPlain(t["difficulty"], 64)
	status := wave2aPlain(t["status"], 64)
	if status == "" {
		status = wave2aPlain(t["condition"], 64)
	}
	dist := wave2aPlain(t["distance_km"], 32)
	if dist == "" {
		dist = wave2aPlain(t["distance"], 32)
	}
	if dist == "" {
		dist = wave2aPlain(t["length"], 32)
	}
	elev := wave2aPlain(t["elevation_gain"], 32)
	if elev == "" {
		elev = wave2aPlain(t["climb"], 32)
	}
	rating := normalizeRating1To5Wave2b(t["rating"])
	region := wave2aPlain(t["region"], 128)
	if region == "" {
		region = wave2aPlain(t["city"], 128)
	}
	desc := wave2aPlain(t["description"], 1000)
	trailURL := SanitizeSchemaHTTPSURL(t["url"], origURL)
	if trailURL == "" && id != "" {
		trailURL = "https://www.trailforks.com/trails/" + id + "/"
	}

	rec := map[string]any{
		"source": "trailforks",
	}
	if id != "" {
		rec["id"] = id
		rec["trailid"] = id
	}
	if title != "" {
		rec["title"] = title
	}
	if diff != "" {
		rec["difficulty"] = diff
	}
	if status != "" {
		rec["status"] = status
	}
	if dist != "" {
		rec["distance"] = dist
	}
	if elev != "" {
		rec["elevationGain"] = elev
	}
	if rating != "" {
		rec["rating"] = rating
	}
	if region != "" {
		rec["region"] = region
	}
	if lat, lng, okGeo := parseValidLatLngWave2b(t["latitude"], t["longitude"]); okGeo {
		rec["latitude"] = lat
		rec["longitude"] = lng
	} else if lat, lng, okGeo2 := parseValidLatLngWave2b(t["lat"], t["lng"]); okGeo2 {
		rec["latitude"] = lat
		rec["longitude"] = lng
	}
	if desc != "" {
		rec["description"] = desc
	}
	if trailURL != "" {
		rec["url"] = trailURL
	}
	row := []string{title, diff, dist, status, region}
	return rec, row, trailURL
}

func formatTrailforksAPIJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok {
		return nil, false
	}
	if isWave2bJSONErrorObject(obj) {
		return nil, false
	}
	if st, hasStatus := parseFiniteFloatWave2b(obj["status"]); hasStatus && st == 0 {
		return nil, false
	}

	// Support BOTH {"return": {...}} (E2E fixture shape) and {"status": 1, "data": {...} | [...]}
	var items []map[string]any
	if retObj, okRet := obj["return"].(map[string]any); okRet && len(retObj) > 0 {
		items = append(items, retObj)
	} else if dataObj, okData := obj["data"].(map[string]any); okData && len(dataObj) > 0 {
		items = append(items, dataObj)
	} else if dataArr, okArr := obj["data"].([]any); okArr {
		for _, el := range dataArr {
			if m, okM := el.(map[string]any); okM && len(m) > 0 {
				items = append(items, m)
			}
		}
	}
	if len(items) == 0 {
		return nil, false
	}

	totalCount := len(items)
	var recs []map[string]any
	var rows [][]string
	var links []string
	seen := make(map[string]bool)
	for _, it := range items {
		if len(recs) >= wave2bCyclingMaxRecords {
			break
		}
		rec, row, u := formatTrailforksTrailRecord(it, origURL)
		recs = append(recs, rec)
		rows = append(rows, row)
		if u != "" && !seen[u] {
			seen[u] = true
			links = append(links, u)
		}
	}

	if len(recs) == 1 {
		rec := recs[0]
		title := wave2aPlain(rec["title"], 256)
		if title == "" {
			title = "Trailforks Trail"
		}
		var bullets []string
		if id := wave2aPlain(rec["trailid"], 64); id != "" {
			bullets = append(bullets, "- **Trail ID**: `"+id+"`")
		}
		if diff := wave2aPlain(rec["difficulty"], 64); diff != "" {
			bullets = append(bullets, "- **Difficulty**: "+diff)
		}
		if dist := wave2aPlain(rec["distance"], 32); dist != "" {
			bullets = append(bullets, "- **Distance**: "+dist)
		}
		if elev := wave2aPlain(rec["elevationGain"], 32); elev != "" {
			bullets = append(bullets, "- **Elevation Gain**: "+elev)
		}
		if st := wave2aPlain(rec["status"], 64); st != "" {
			bullets = append(bullets, "- **Status**: "+st)
		}
		if rat := wave2aPlain(rec["rating"], 16); rat != "" {
			bullets = append(bullets, "- **Rating**: "+rat)
		}
		if reg := wave2aPlain(rec["region"], 128); reg != "" {
			bullets = append(bullets, "- **Region**: "+reg)
		}
		blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
		if len(bullets) > 0 {
			blocks = append(blocks, strings.Join(bullets, "\n"))
		}
		if desc := wave2aPlain(rec["description"], 1000); desc != "" {
			blocks = append(blocks, desc)
		}
		return &DeclarativeFormattedDoc{
			Title:       title,
			Description: wave2aPlain(rec["description"], 300),
			Markdown:    strings.Join(blocks, "\n\n"),
			Links:       links,
			Records:     recs,
			Total:       wave2aIntPtr(1),
			Returned:    wave2aIntPtr(1),
			Truncated:   wave2aBoolPtr(false),
		}, true
	}

	title := "Trailforks Trails"
	blocks := []string{
		"# " + title,
		fmt.Sprintf("- **Returned**: %d of %d", len(recs), totalCount),
		"## Trails\n\n" + formatDeclarativeGFMTable([]string{"Trail", "Difficulty", "Distance", "Status", "Region"}, rows),
	}
	truncated := totalCount > len(recs)
	return &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  strings.Join(blocks, "\n\n"),
		Links:     links,
		Records:   recs,
		Total:     wave2aIntPtr(totalCount),
		Returned:  wave2aIntPtr(len(recs)),
		Truncated: wave2aBoolPtr(truncated),
	}, true
}

func runTrailforksMTBHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	if hasCyclingNegativeShellDeclHTML(ctx.rawHTML, ctx.baseURL) {
		return nil
	}
	doc := ParseHTMLDoc(ctx.rawHTML, wave2bCyclingMaxHTMLBytes)
	title := SanitizeSchemaPlainField(doc.Text("h1#trail-title"), 256)
	if title == "" {
		title = SanitizeSchemaPlainField(doc.Text("h1"), 256)
	}
	if title == "" {
		title = SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "og:title"), 256)
	}
	if title == "" || isCyclingNegativeTitleDeclHTML(title) {
		return nil
	}

	statsText := SanitizeSchemaPlainField(doc.Text("#trail-stats-bar"), 600)
	if statsText == "" {
		statsText = SanitizeSchemaPlainField(doc.Text(".trail-stats"), 600)
	}
	bodyText := SanitizeSchemaPlainField(doc.Text("#trail-text"), 3000)
	if bodyText == "" {
		bodyText = SanitizeSchemaPlainField(doc.Text(".trail-description"), 3000)
	}
	desc := SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "og:description"), 1000)
	if desc == "" {
		desc = SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "description"), 1000)
	}
	if bodyText == "" {
		bodyText = desc
	}

	var lat, lng float64
	var hasGeo bool
	var breadcrumbs []string
	for _, ld := range extractJSONLDObjectsDeclHTML(ctx.rawHTML, 32) {
		if jsonLDHasType(ld, "BreadcrumbList") {
			if elems, ok := ld["itemListElement"].([]any); ok {
				for _, el := range elems {
					if m, okM := el.(map[string]any); okM {
						name := wave2aPlain(m["name"], 96)
						if name == "" {
							if it, okIt := m["item"].(map[string]any); okIt {
								name = wave2aPlain(it["name"], 96)
							}
						}
						if name != "" {
							breadcrumbs = append(breadcrumbs, name)
						}
					}
				}
			}
		}
		if geo, okG := ld["geo"].(map[string]any); okG && !hasGeo {
			lat, lng, hasGeo = parseValidLatLngWave2b(geo["latitude"], geo["longitude"])
		}
	}

	if statsText == "" && bodyText == "" && !hasGeo && len(breadcrumbs) == 0 {
		return nil
	}

	rec := map[string]any{
		"source": "trailforks-mtb-project",
		"title":  title,
		"url":    ctx.baseURL,
	}
	if statsText != "" {
		rec["stats"] = statsText
	}
	if len(breadcrumbs) > 0 {
		rec["region"] = strings.Join(breadcrumbs, " > ")
	}
	if hasGeo {
		rec["latitude"] = lat
		rec["longitude"] = lng
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	var bullets []string
	if len(breadcrumbs) > 0 {
		bullets = append(bullets, "- **Region**: "+strings.Join(breadcrumbs, " > "))
	}
	if statsText != "" {
		bullets = append(bullets, "- **Trail Stats**: "+statsText)
	}
	if hasGeo {
		bullets = append(bullets, fmt.Sprintf("- **Coordinates**: %.6f, %.6f", lat, lng))
	}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if bodyText != "" {
		blocks = append(blocks, bodyText)
	}

	return &DeclarativePostFetchResult{
		ExtractorID: extractorID,
		Title:       title,
		Description: desc,
		Markdown:    strings.Join(blocks, "\n\n"),
		Links:       []string{ctx.baseURL},
		Records:     []map[string]any{rec},
		Total:       wave2aIntPtr(1),
		Returned:    wave2aIntPtr(1),
		Truncated:   wave2aBoolPtr(false),
	}
}

func runEbikeStateLawsHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	if hasCyclingNegativeShellDeclHTML(ctx.rawHTML, ctx.baseURL) {
		return nil
	}

	// BikeLeague critical negative check: HTTP 200 OK with empty <div id="lab-state-content"></div> on invalid state slugs!
	if strings.Contains(ctx.host, "bikeleague.org") {
		doc := ParseHTMLDoc(ctx.rawHTML, wave2bCyclingMaxHTMLBytes)
		lab := doc.First("#lab-state-content")
		if lab != nil && strings.TrimSpace(lab.Text()) == "" {
			return nil
		}
		if lab != nil {
			title := SanitizeSchemaPlainField(lab.Text("h3"), 256)
			if title == "" {
				title = SanitizeSchemaPlainField(doc.Text("h1"), 256)
			}
			if title == "" || reWave2bCyclingNotFoundTitle.MatchString(title) {
				return nil
			}
			var bullets []string
			var recs []map[string]any
			for _, p := range lab.Select("p", 60) {
				txt := SanitizeSchemaPlainField(p.Text(), 1200)
				if txt == "" {
					continue
				}
				label := SanitizeSchemaPlainField(p.Text("strong"), 96)
				bullets = append(bullets, "- "+txt)
				if len(recs) < wave2bCyclingMaxRecords {
					rec := map[string]any{
						"source": "bikeleague",
						"state":  title,
						"text":   txt,
						"url":    ctx.baseURL,
					}
					if label != "" {
						rec["category"] = strings.TrimSuffix(label, ":")
					}
					recs = append(recs, rec)
				}
			}
			if len(recs) == 0 {
				return nil
			}
			blocks := []string{
				"# " + escapeDeclMarkdownBrackets(title),
				strings.Join(bullets, "\n"),
			}
			return &DeclarativePostFetchResult{
				ExtractorID: extractorID,
				Title:       title,
				Markdown:    strings.Join(blocks, "\n\n"),
				Links:       []string{ctx.baseURL},
				Records:     recs,
				Total:       wave2aIntPtr(len(recs)),
				Returned:    wave2aIntPtr(len(recs)),
				Truncated:   wave2aBoolPtr(false),
			}
		}
	}

	// PeopleForBikes __NEXT_DATA__ (Prismic CMS) on /electric-bikes/state-laws or detail /policy pages
	nextScripts := extractLinearScriptByPredDeclHTML(ctx.rawHTML, func(attrStr string) bool {
		return strings.Contains(strings.ToLower(attrStr), `id="__next_data__"`) ||
			strings.Contains(strings.ToLower(attrStr), `id='__next_data__'`)
	}, wave2bCyclingMaxHTMLBytes)
	for _, rawNext := range nextScripts {
		var nextObj map[string]any
		if err := json.Unmarshal([]byte(rawNext), &nextObj); err != nil {
			continue
		}
		props, _ := nextObj["props"].(map[string]any)
		pageProps, _ := props["pageProps"].(map[string]any)
		if pages, ok := pageProps["page"].([]any); ok && len(pages) > 0 {
			totalCount := len(pages)
			var recs []map[string]any
			var rows [][]string
			var links []string
			seen := make(map[string]bool)
			for _, p := range pages {
				if len(recs) >= wave2bCyclingMaxRecords {
					break
				}
				pMap, _ := p.(map[string]any)
				node, _ := pMap["node"].(map[string]any)
				if node == nil {
					node = pMap
				}
				var stateName string
				if locArr, okLoc := node["location"].([]any); okLoc && len(locArr) > 0 {
					if l0, okL0 := locArr[0].(map[string]any); okL0 {
						stateName = wave2aPlain(l0["text"], 128)
					}
				}
				meta, _ := node["_meta"].(map[string]any)
				uid := wave2aPlain(meta["uid"], 128)
				pubDate := normalizeDateWave2b(jsonScalarToString(meta["lastPublicationDate"]))
				var lawURL string
				if eb, okEb := node["ebike_laws"].(map[string]any); okEb {
					lawURL = SanitizeSchemaHTTPSURL(eb["url"], ctx.baseURL)
				}
				if stateName == "" {
					stateName = uid
				}
				if stateName == "" {
					continue
				}
				rec := map[string]any{
					"source": "peopleforbikes",
					"state":  stateName,
				}
				if uid != "" {
					rec["uid"] = uid
				}
				if pubDate != "" {
					rec["publishedDate"] = pubDate
				}
				if lawURL != "" {
					rec["lawPdfUrl"] = lawURL
					if !seen[lawURL] {
						seen[lawURL] = true
						links = append(links, lawURL)
					}
				}
				recs = append(recs, rec)
				rows = append(rows, []string{stateName, uid, pubDate, lawURL})
			}
			if len(recs) > 0 {
				title := "PeopleForBikes Electric Bicycle State Laws"
				blocks := []string{
					"# " + title,
					fmt.Sprintf("- **Total Jurisdictions**: %d\n- **Returned**: %d", totalCount, len(recs)),
					"## State E-Bike Laws\n\n" + formatDeclarativeGFMTable([]string{"Jurisdiction", "UID", "Published", "Summary PDF"}, rows),
				}
				truncated := totalCount > len(recs)
				out := &DeclarativePostFetchResult{
					ExtractorID: extractorID,
					Title:       title,
					Markdown:    strings.Join(blocks, "\n\n"),
					Links:       links,
					Records:     recs,
					Total:       wave2aIntPtr(totalCount),
					Returned:    wave2aIntPtr(len(recs)),
					Truncated:   wave2aBoolPtr(truncated),
				}
				if truncated {
					out.NextCursor = strconv.Itoa(len(recs))
				}
				return out
			}
		}
	}

	// Generic HTML state law / policy fallback for PeopleForBikes & BikeLeague subpages
	doc := ParseHTMLDoc(ctx.rawHTML, wave2bCyclingMaxHTMLBytes)
	title := SanitizeSchemaPlainField(doc.Text("h1"), 256)
	if title == "" {
		title = SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "og:title"), 256)
	}
	if title == "" || isCyclingNegativeTitleDeclHTML(title) {
		return nil
	}
	desc := SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "description"), 1000)
	if desc == "" {
		desc = SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "og:description"), 1000)
	}
	author := SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "author"), 128)
	pubTime := normalizeDateWave2b(extractMetaContentDeclHTML(ctx.rawHTML, "article:modified_time"))
	if pubTime == "" {
		pubTime = normalizeDateWave2b(extractMetaContentDeclHTML(ctx.rawHTML, "article:published_time"))
	}

	var sections []string
	var lawPNodes []*HTMLNode
	if mainEl := doc.First("main"); mainEl != nil {
		lawPNodes = mainEl.Select("p", 30)
	} else if artEl := doc.First("article"); artEl != nil {
		lawPNodes = artEl.Select("p", 30)
	} else {
		lawPNodes = doc.Select("p", 30)
	}
	for _, p := range lawPNodes {
		txt := SanitizeSchemaPlainField(p.Text(), 1000)
		if len(txt) >= 24 {
			sections = append(sections, txt)
		}
	}
	if len(sections) == 0 && desc == "" {
		return nil
	}

	blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
	if desc != "" {
		blocks = append(blocks, desc)
	}
	if len(sections) > 0 {
		blocks = append(blocks, strings.Join(sections, "\n\n"))
	}
	rec := map[string]any{
		"source": "ebike-state-laws",
		"title":  title,
		"url":    ctx.baseURL,
	}
	if pubTime != "" {
		rec["publishedTime"] = pubTime
	}

	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Description:   desc,
		Author:        author,
		PublishedTime: pubTime,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         []string{ctx.baseURL},
		Records:       []map[string]any{rec},
		Total:         wave2aIntPtr(1),
		Returned:      wave2aIntPtr(1),
		Truncated:     wave2aBoolPtr(false),
	}
}

func runCpscEbikeBatteryHTML(ctx *htmlExtractContextDeclHTML, extractorID string) *DeclarativePostFetchResult {
	if hasCyclingNegativeShellDeclHTML(ctx.rawHTML, ctx.baseURL) {
		return nil
	}
	doc := ParseHTMLDoc(ctx.rawHTML, wave2bCyclingMaxHTMLBytes)
	title := SanitizeSchemaPlainField(doc.Text("h1"), 256)
	if title == "" {
		title = SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "og:title"), 256)
	}
	if title == "" {
		title = SanitizeSchemaPlainField(doc.Text("title"), 256)
	}
	if title == "" || isCyclingNegativeTitleDeclHTML(title) {
		return nil
	}

	desc := SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "og:description"), 1000)
	if desc == "" {
		desc = SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "description"), 1000)
	}
	author := SanitizeSchemaPlainField(extractMetaContentDeclHTML(ctx.rawHTML, "author"), 128)
	pubTime := normalizeDateWave2b(extractMetaContentDeclHTML(ctx.rawHTML, "article:modified_time"))
	if pubTime == "" {
		pubTime = normalizeDateWave2b(extractMetaContentDeclHTML(ctx.rawHTML, "article:published_time"))
	}

	for _, ld := range extractJSONLDObjectsDeclHTML(ctx.rawHTML, 32) {
		if pubTime == "" {
			if dm := normalizeDateWave2b(jsonScalarToString(ld["dateModified"])); dm != "" {
				pubTime = dm
			} else if dp := normalizeDateWave2b(jsonScalarToString(ld["datePublished"])); dp != "" {
				pubTime = dp
			}
		}
		if desc == "" {
			desc = wave2aPlain(ld["description"], 1000)
		}
		if author == "" {
			switch a := ld["author"].(type) {
			case string:
				author = SanitizeSchemaPlainField(a, 128)
			case map[string]any:
				author = wave2aPlain(a["name"], 128)
			}
		}
	}

	var paragraphs []string
	seenP := make(map[string]bool)
	var cpscPNodes []*HTMLNode
	if mainEl := doc.First("main"); mainEl != nil {
		cpscPNodes = mainEl.Select("p", 40)
	} else if artEl := doc.First("article"); artEl != nil {
		cpscPNodes = artEl.Select("p", 40)
	} else {
		cpscPNodes = doc.Select("p", 40)
	}
	for _, p := range cpscPNodes {
		txt := SanitizeSchemaPlainField(p.Text(), 1000)
		if len(txt) < 24 || seenP[txt] {
			continue
		}
		seenP[txt] = true
		paragraphs = append(paragraphs, txt)
		if len(paragraphs) >= 12 {
			break
		}
	}
	if len(paragraphs) == 0 && desc == "" {
		return nil
	}

	combinedText := title + " " + desc + " " + strings.Join(paragraphs, " ")
	lowerCombo := strings.ToLower(combinedText + " " + ctx.path)
	hasStd := strings.Contains(lowerCombo, "ul 2849") ||
		strings.Contains(lowerCombo, "ul2849") ||
		strings.Contains(lowerCombo, "ul 2271") ||
		strings.Contains(lowerCombo, "ul2271") ||
		strings.Contains(lowerCombo, "en 15194")
	hasEbikeTopic := strings.Contains(lowerCombo, "e-bike") ||
		strings.Contains(lowerCombo, "ebike") ||
		strings.Contains(lowerCombo, "electric bike") ||
		strings.Contains(lowerCombo, "electric bicycle") ||
		strings.Contains(lowerCombo, "micromobility") ||
		strings.Contains(lowerCombo, "battery")
	if !hasStd || !hasEbikeTopic {
		return nil
	}
	stdMatches := reWave2bCyclingULStd.FindAllString(combinedText, 12)
	var standards []string
	seenStd := make(map[string]bool)
	for _, s := range stdMatches {
		norm := strings.ToUpper(strings.Join(strings.Fields(s), " "))
		if norm != "" && !seenStd[norm] {
			seenStd[norm] = true
			standards = append(standards, norm)
		}
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	var bullets []string
	if len(standards) > 0 {
		bullets = append(bullets, "- **Standards**: "+strings.Join(standards, ", "))
	}
	if pubTime != "" {
		bullets = append(bullets, "- **Updated**: "+pubTime)
	}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if desc != "" {
		blocks = append(blocks, desc)
	}
	if len(paragraphs) > 0 {
		blocks = append(blocks, strings.Join(paragraphs, "\n\n"))
	}

	rec := map[string]any{
		"source": "ul-ebike-battery",
		"title":  title,
		"url":    ctx.baseURL,
	}
	if len(standards) > 0 {
		rec["standards"] = standards
	}
	if pubTime != "" {
		rec["updatedDate"] = pubTime
	}

	return &DeclarativePostFetchResult{
		ExtractorID:   extractorID,
		Title:         title,
		Description:   desc,
		Author:        author,
		PublishedTime: pubTime,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         []string{ctx.baseURL},
		Records:       []map[string]any{rec},
		Total:         wave2aIntPtr(1),
		Returned:      wave2aIntPtr(1),
		Truncated:     wave2aBoolPtr(false),
	}
}

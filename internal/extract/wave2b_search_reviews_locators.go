package extract

import (
	"fmt"
	stdhtml "html"
	"math"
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

var wave2bJSONErrorOpts = waveJSONErrorOpts{
	CheckMetaResponseCode: true,
}

func isWave2bJSONMode(mode string) bool {
	switch mode {
	case "constructor_io",
		"bloomreach_discovery",
		"klevu",
		"coveo",
		// small_search is pure-data dslV2 (DSL v2 batch 20); the name stays for the platform twin and packs.
		"small_search",
		"okendo_reviews",
		"judgeme_reviews",
		"stamped_loox_junip_reviews",
		"dealer_locator_pack",
		// bike_index_json is pure-data dslV2 (DSL v2 batch 22); the name stays for packs.
		"bike_index_json",
		"trailforks_api_json",
		"confluence_public", // runs the confluence-public adapter's dslV2 route (PRIMITIVES-RFC P3)
		"notion_public_site",
		"vanilla_forums",
		"status_page_pack",
		"changelog_roadmap_json",
		// headless_cms_doc is pure-data dslV2 (DSL v2 batch 19); the name stays for the platform twin and packs.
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
	case "dealer_locator_pack":
		return formatDealerLocatorPackJSON(parsed, origURL)
	case "trailforks_api_json":
		return formatWave2bCyclingJSONMode(mode, parsed, origURL)
	case "notion_public_site":
		return formatWave2bHelpCenterJSONMode(mode, parsed, params, origURL)
	case "changelog_roadmap_json", "hubspot_hubdb_json":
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
		"hubspot_cms_html":
		return runWave2bStatusChangelogCMSHTMLMode(mode, ctx, extractorID)
	default:
		return nil
	}
}

func normalizeCurrencyWave2b(raw any) string {
	s := strings.ToUpper(strings.TrimSpace(jsonScalarToString(raw)))
	if waveCommonIsCurrency3(s, false) {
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
	if yyyy, mm, dd, ok := waveCommonParseYMDSlashDate(s, 1, true); ok {
		cand := fmt.Sprintf("%s-%s-%s", yyyy, mm, dd)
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

// #34 dealer-locator-pack (Bullseye, Storepoint, MetaLocator, Where2GetIt)
func formatDealerLocatorPackJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	var rawLocs []any
	totalHint := 0

	switch v := parsed.(type) {
	case []any:
		rawLocs = v
	case map[string]any:
		if waveCommonIsJSONError(v, &wave2bJSONErrorOpts) {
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

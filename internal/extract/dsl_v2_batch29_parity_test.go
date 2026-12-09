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
	"testing"
	"time"
)

// DSL v2 batch 29 parity: frozen copies of the 9 deleted Wave 2A/2B/2D JSON formatters
// (changelog_roadmap_json, dealer_locator_pack, trailforks_api_json, arc_xp_ans,
// strava_segments_json, eventbrite_json, google_places_json, foursquare_places_json,
// yelp_fusion_json), verified against the live pure-data dslV2 manifests across 13,500
// fixture-seeded differential JSON mutation trials.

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

// 1. changelog_roadmap_json (developer/changelog-roadmap-pack)
func frozenBatch29ChangelogRoadmapJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	var rawItems []any
	title := ""
	switch tv := parsed.(type) {
	case []any:
		rawItems = tv
	case map[string]any:
		if waveCommonIsJSONError(tv, &wave2bJSONErrorOpts) {
			return nil, false
		}
		title = SanitizeSchemaPlainField(firstNonEmptyWave2a(jsonScalarToString(tv["title"]), jsonScalarToString(tv["name"])), 240)
		for _, k := range []string{"releases", "updates", "entries", "items", "changelogEntries", "posts"} {
			if arr, okA := tv[k].([]any); okA {
				rawItems = arr
				break
			}
		}
	default:
		return nil, false
	}
	if len(rawItems) == 0 {
		return nil, false
	}
	var recs []map[string]any
	var rows [][]string
	total := 0
	for _, item := range rawItems {
		m, okM := item.(map[string]any)
		if !okM {
			continue
		}
		itTitle := SanitizeSchemaPlainField(firstNonEmptyWave2a(jsonScalarToString(m["title"]), jsonScalarToString(m["name"])), 220)
		if itTitle == "" {
			continue
		}
		total++
		if len(recs) >= wave2bStatusCMSMaxRecords {
			continue
		}
		pub := normalizeCommunityDate(firstNonEmptyWave2a(jsonScalarToString(m["publishedAt"]), jsonScalarToString(m["created"]), jsonScalarToString(m["date"])))
		cat := SanitizeSchemaPlainField(firstNonEmptyWave2a(jsonScalarToString(m["category"]), jsonScalarToString(m["status"])), 80)
		rec := map[string]any{"title": itTitle}
		if pub != "" {
			rec["publishedAt"] = pub
		}
		if cat != "" {
			rec["category"] = cat
		}
		recs = append(recs, rec)
		rows = append(rows, []string{escapeMarkdownBracketsOnlyGo(itTitle), firstNonEmptyWave2a(cat, "-"), firstNonEmptyWave2a(pub, "-")})
	}
	if len(recs) == 0 {
		return nil, false
	}
	if title == "" {
		title = firstNonEmptyWave2a(ExtractSlugTitleFromURL(origURL), "Changelog")
	}
	md := "# " + escapeMarkdownBracketsOnlyGo(title) + "\n\n" + formatMarkdownTable([]string{"Release", "Category", "Date"}, rows)
	return &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  md,
		Records:   recs,
		Total:     wave2aIntPtr(total),
		Returned:  wave2aIntPtr(len(recs)),
		Truncated: wave2aBoolPtr(total > len(recs)),
	}, true
}

// 2. dealer_locator_pack (commerce-social/dealer-locator-pack)
func frozenBatch29DealerLocatorPackJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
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

// 3. trailforks_api_json (commerce-social/trailforks-mtb-project)
func frozenBatch29TrailforksTrailRecord(t map[string]any, origURL string) (map[string]any, []string, string) {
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

func frozenBatch29TrailforksAPIJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok {
		return nil, false
	}
	if waveCommonIsJSONError(obj, &wave2bJSONErrorOpts) {
		return nil, false
	}
	if st, hasStatus := parseFiniteFloatWave2b(obj["status"]); hasStatus && st == 0 {
		return nil, false
	}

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
		rec, row, u := frozenBatch29TrailforksTrailRecord(it, origURL)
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

// 4. arc_xp_ans (commerce-social/arc-xp)
func frozenBatch29ArcXPANSJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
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
				mdFrag, lks := wave2aHTMLToMD(content, origURL, nil)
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
					mdFrag, lks := wave2aHTMLToMD(content, origURL, nil)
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

// 5. strava_segments_json (commerce-social/strava-segments)
func frozenBatch29StravaJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj := wave2dSportsMap(parsed)
	if obj == nil || waveCommonIsJSONError(obj, &wave2dSportsJSONErrorOpts) {
		return nil, false
	}
	name := wave2dSportsPlain(obj["name"], 200)
	if name == "" || wave2dSportsIsGenericTitle(name) {
		return nil, false
	}
	id := wave2dSportsPlain(obj["id"], 32)
	actType := wave2dSportsPlain(obj["activity_type"], 40)
	city := wave2dSportsPlain(obj["city"], 80)
	state := wave2dSportsPlain(obj["state"], 80)
	country := wave2dSportsPlain(obj["country"], 80)
	created := wave2dSportsNormalizeDate(wave2dSportsPlain(obj["created_at"], 48))

	distStr := ""
	if d, ok := wave2dSportsFloatFromAny(obj["distance"]); ok && d > 0 {
		distStr = fmt.Sprintf("%.2f km (%.0f m)", d/1000.0, d)
	}
	avgGrade := ""
	if g, ok := wave2dSportsFloatFromAny(obj["average_grade"]); ok {
		avgGrade = fmt.Sprintf("%.1f%%", g)
	}
	maxGrade := ""
	if g, ok := wave2dSportsFloatFromAny(obj["maximum_grade"]); ok {
		maxGrade = fmt.Sprintf("%.1f%%", g)
	}
	elevGain := ""
	if eg, ok := wave2dSportsFloatFromAny(obj["total_elevation_gain"]); ok && eg >= 0 {
		elevGain = fmt.Sprintf("%.1f m", eg)
	}
	climbCat := wave2dSportsPlain(obj["climb_category"], 16)
	effortCount := wave2dSportsPlain(obj["effort_count"], 24)
	athleteCount := wave2dSportsPlain(obj["athlete_count"], 24)

	var locParts []string
	for _, p := range []string{city, state, country} {
		if p != "" {
			locParts = append(locParts, p)
		}
	}
	location := strings.Join(locParts, ", ")

	var bullets []string
	if actType != "" {
		bullets = append(bullets, "- **Activity Type**: "+escapeDeclMarkdownBrackets(actType))
	}
	if location != "" {
		bullets = append(bullets, "- **Location**: "+escapeDeclMarkdownBrackets(location))
	}
	if distStr != "" {
		bullets = append(bullets, "- **Distance**: "+distStr)
	}
	if avgGrade != "" {
		bullets = append(bullets, "- **Average Grade**: "+avgGrade)
	}
	if maxGrade != "" {
		bullets = append(bullets, "- **Max Grade**: "+maxGrade)
	}
	if elevGain != "" {
		bullets = append(bullets, "- **Elevation Gain**: "+elevGain)
	}
	if climbCat != "" {
		bullets = append(bullets, "- **Climb Category**: "+climbCat)
	}
	if effortCount != "" || athleteCount != "" {
		bullets = append(bullets, fmt.Sprintf("- **Community**: %s efforts by %s athletes",
			wave2dSportsFirstNonEmpty(effortCount, "0"),
			wave2dSportsFirstNonEmpty(athleteCount, "0")))
	}

	rec := map[string]any{
		"source": "strava-segments",
		"name":   name,
	}
	if id != "" {
		rec["id"] = id
	}
	if actType != "" {
		rec["activityType"] = actType
	}
	if location != "" {
		rec["location"] = location
	}
	if distStr != "" {
		rec["distance"] = distStr
	}
	if avgGrade != "" {
		rec["averageGrade"] = avgGrade
	}
	if elevGain != "" {
		rec["elevationGain"] = elevGain
	}
	if created != "" {
		rec["createdAt"] = created
	}

	md := "# " + escapeDeclMarkdownBrackets(name)
	if len(bullets) > 0 {
		md += "\n\n" + strings.Join(bullets, "\n")
	}
	_ = origURL
	doc := &DeclarativeFormattedDoc{
		Title:         name,
		Description:   location,
		PublishedTime: created,
		Markdown:      md,
		Records:       []map[string]any{rec},
		Total:         wave2dSportsIntPtr(1),
		Returned:      wave2dSportsIntPtr(1),
		Truncated:     wave2dSportsBoolPtr(false),
	}
	if strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return waveCommonFinalizeDoc(doc, wave2dSportsFinalizeOpts), true
}

// Frozen Wave 2D Local helpers & formatters (#183-#186)
func frozenBatch29LocalHTMLToPlain(frag string, maxLen int) string {
	clean := strings.TrimSpace(frag)
	if clean == "" {
		return ""
	}
	if strings.IndexByte(clean, '<') < 0 {
		return SanitizeSchemaPlainField(stdhtml.UnescapeString(clean), maxLen)
	}
	ext := ExtractHTMLDocumentFull("<!doctype html><html><body>"+clean+"</body></html>", FullExtractOptions{
		OnlyMainContent: false,
		IncludeImages:   false,
		IsFragment:      true,
	})
	txt := strings.TrimSpace(ext.Markdown)
	if txt == "" {
		txt = SanitizeSchemaPlainField(stdhtml.UnescapeString(stripTagsInlineLinear(clean)), maxLen)
	}
	if maxLen > 0 && len(txt) > maxLen {
		txt = sliceRunesMax(txt, maxLen)
	}
	return txt
}

func frozenBatch29LocalNormalizeDate(raw string) string {
	s := SanitizeSchemaPlainField(raw, 64)
	if s == "" {
		return ""
	}
	if _, ok := waveCommonMatchISODatePrefix(s, true); ok {
		if _, err := time.Parse("2006-01-02", s[:10]); err == nil {
			return s
		}
		return ""
	}
	if mm, dd, yyyy, _, ok := waveCommonParseUSSlashDate(s, false); ok {
		mo, _ := strconv.Atoi(mm)
		dy, _ := strconv.Atoi(dd)
		yr, _ := strconv.Atoi(yyyy)
		if yr >= 1900 && yr <= 2100 && mo >= 1 && mo <= 12 && dy >= 1 && dy <= 31 {
			cand := fmt.Sprintf("%04d-%02d-%02d", yr, mo, dy)
			if _, err := time.Parse("2006-01-02", cand); err == nil {
				return cand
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

func frozenBatch29FinalizeLocal(doc *DeclarativeFormattedDoc, ok bool) (*DeclarativeFormattedDoc, bool) {
	if !ok || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return waveCommonFinalizeDoc(doc, wave2dLocalFinalizeOpts), true
}

// 6. eventbrite_json (commerce-social/eventbrite)
func frozenBatch29EventbriteRecord(m map[string]any, origURL string) (map[string]any, []string, string) {
	id := wave2dLocalPlain(m["id"], 64)
	name := ""
	if nm := wave2dLocalMap(m["name"]); nm != nil {
		name = wave2dLocalFirstNonEmpty(wave2dLocalPlain(nm["text"], 240), frozenBatch29LocalHTMLToPlain(jsonScalarToString(nm["html"]), 240))
	} else {
		name = wave2dLocalPlain(m["name"], 240)
	}
	if name == "" || waveCommonIsNegativeTitle(name, &wave2dLocalNegShellOpts.Title) || id == "" {
		return nil, nil, ""
	}
	startDate := ""
	if st := wave2dLocalMap(m["start"]); st != nil {
		startDate = frozenBatch29LocalNormalizeDate(wave2dLocalFirstNonEmpty(jsonScalarToString(st["utc"]), jsonScalarToString(st["local"])))
	}
	endDate := ""
	if en := wave2dLocalMap(m["end"]); en != nil {
		endDate = frozenBatch29LocalNormalizeDate(wave2dLocalFirstNonEmpty(jsonScalarToString(en["utc"]), jsonScalarToString(en["local"])))
	}
	desc := ""
	if dm := wave2dLocalMap(m["description"]); dm != nil {
		desc = wave2dLocalFirstNonEmpty(wave2dLocalPlain(dm["text"], 800), frozenBatch29LocalHTMLToPlain(jsonScalarToString(dm["html"]), 800))
	}
	evURL := SanitizeSchemaHTTPSURL(jsonScalarToString(m["url"]), origURL)
	status := wave2dLocalPlain(m["status"], 40)
	venueName := ""
	if vm := wave2dLocalMap(m["venue"]); vm != nil {
		venueName = wave2dLocalPlain(vm["name"], 160)
	}
	orgName := ""
	if om := wave2dLocalMap(m["organizer"]); om != nil {
		orgName = wave2dLocalPlain(om["name"], 160)
	}

	rec := map[string]any{
		"source": "eventbrite",
		"id":     id,
		"name":   name,
	}
	if startDate != "" {
		rec["startDate"] = startDate
	}
	if endDate != "" {
		rec["endDate"] = endDate
	}
	if status != "" {
		rec["status"] = status
	}
	if online, okO := m["online_event"].(bool); okO {
		rec["onlineEvent"] = online
	}
	if isFree, okF := m["is_free"].(bool); okF {
		rec["isFree"] = isFree
	}
	if venueName != "" {
		rec["venue"] = venueName
	}
	if orgName != "" {
		rec["organizer"] = orgName
	}
	if evURL != "" {
		rec["url"] = evURL
	}
	if desc != "" {
		rec["description"] = desc
	}

	row := []string{
		name,
		wave2dLocalFirstNonEmpty(startDate, "-"),
		wave2dLocalFirstNonEmpty(venueName, "-"),
		wave2dLocalFirstNonEmpty(status, "-"),
		wave2dLocalFirstNonEmpty(evURL, "-"),
	}
	return rec, row, evURL
}

func frozenBatch29EventbriteJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj := wave2dLocalMap(parsed)
	if obj == nil || waveCommonIsJSONError(obj, &wave2dLocalJSONErrorOpts) {
		return nil, false
	}

	if events := wave2dLocalSlice(obj["events"]); events != nil {
		if len(events) == 0 {
			return nil, false
		}
		totalCount := len(events)
		if pg := wave2dLocalMap(obj["pagination"]); pg != nil {
			if tc, okTC := wave2dLocalParseFloat(pg["object_count"]); okTC && int(tc) > totalCount {
				totalCount = int(tc)
			}
		}
		var recs []map[string]any
		var rows [][]string
		var links []string
		seen := make(map[string]bool)
		for _, el := range events {
			if len(recs) >= wave2dLocalMaxRecords {
				break
			}
			em := wave2dLocalMap(el)
			if em == nil {
				continue
			}
			rec, row, u := frozenBatch29EventbriteRecord(em, origURL)
			if rec == nil {
				continue
			}
			recs = append(recs, rec)
			rows = append(rows, row)
			wave2dLocalAddLink(&links, seen, u, origURL)
		}
		if len(recs) == 0 {
			return nil, false
		}
		trunc := totalCount > len(recs)
		title := fmt.Sprintf("Eventbrite Events (%d of %d)", len(recs), totalCount)
		doc := &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  "# " + title + "\n\n" + formatDeclarativeGFMTable([]string{"Event", "Start", "Venue", "Status", "URL"}, rows),
			Links:     links,
			Records:   recs,
			Total:     wave2dLocalIntPtr(totalCount),
			Returned:  wave2dLocalIntPtr(len(recs)),
			Truncated: wave2dLocalBoolPtr(trunc),
		}
		if trunc {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return frozenBatch29FinalizeLocal(doc, true)
	}

	rec, _, evURL := frozenBatch29EventbriteRecord(obj, origURL)
	if rec == nil {
		return nil, false
	}
	name, _ := rec["name"].(string)
	desc, _ := rec["description"].(string)
	startDate, _ := rec["startDate"].(string)
	var bullets []string
	bullets = append(bullets, "- **Event ID**: `"+fmt.Sprint(rec["id"])+"`")
	if startDate != "" {
		bullets = append(bullets, "- **Start**: "+startDate)
	}
	if endDate, _ := rec["endDate"].(string); endDate != "" {
		bullets = append(bullets, "- **End**: "+endDate)
	}
	if v, _ := rec["venue"].(string); v != "" {
		bullets = append(bullets, "- **Venue**: "+v)
	}
	if o, _ := rec["organizer"].(string); o != "" {
		bullets = append(bullets, "- **Organizer**: "+o)
	}
	if st, _ := rec["status"].(string); st != "" {
		bullets = append(bullets, "- **Status**: "+st)
	}
	if isFree, ok := rec["isFree"].(bool); ok {
		if isFree {
			bullets = append(bullets, "- **Admission**: Free")
		} else {
			bullets = append(bullets, "- **Admission**: Paid")
		}
	}
	blocks := []string{
		"# " + escapeDeclMarkdownBrackets(name),
		strings.Join(bullets, "\n"),
	}
	if desc != "" {
		blocks = append(blocks, escapeDeclMarkdownBlock(desc))
	}
	var links []string
	seen := make(map[string]bool)
	wave2dLocalAddLink(&links, seen, evURL, origURL)
	wave2dLocalAddLink(&links, seen, origURL, "")
	return frozenBatch29FinalizeLocal(&DeclarativeFormattedDoc{
		Title:         name,
		Description:   desc,
		PublishedTime: startDate,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       []map[string]any{rec},
		Total:         wave2dLocalIntPtr(1),
		Returned:      wave2dLocalIntPtr(1),
		Truncated:     wave2dLocalBoolPtr(false),
	}, true)
}

// 7. google_places_json (commerce-social/google-places)
func frozenBatch29GooglePlaceRecord(m map[string]any, origURL string) (map[string]any, []string, string) {
	id := wave2dLocalPlain(m["id"], 120)
	if id == "" {
		rawName := wave2dLocalPlain(m["name"], 160)
		if strings.HasPrefix(rawName, "places/") {
			id = strings.TrimPrefix(rawName, "places/")
		}
	}
	displayName := ""
	if dn := wave2dLocalMap(m["displayName"]); dn != nil {
		displayName = wave2dLocalPlain(dn["text"], 220)
	}
	if displayName == "" {
		displayName = wave2dLocalPlain(m["formattedAddress"], 220)
	}
	if displayName == "" || waveCommonIsNegativeTitle(displayName, &wave2dLocalNegShellOpts.Title) || (id == "" && m["formattedAddress"] == nil && m["rating"] == nil) {
		return nil, nil, ""
	}

	addr := wave2dLocalPlain(m["formattedAddress"], 260)
	primaryType := wave2dLocalPlain(m["primaryType"], 80)
	phone := wave2dLocalFirstNonEmpty(wave2dLocalPlain(m["nationalPhoneNumber"], 48), wave2dLocalPlain(m["internationalPhoneNumber"], 48))
	website := SanitizeSchemaHTTPSURL(jsonScalarToString(m["websiteUri"]), origURL)
	mapsURL := SanitizeSchemaHTTPSURL(jsonScalarToString(m["googleMapsUri"]), origURL)
	bizStatus := wave2dLocalPlain(m["businessStatus"], 48)
	priceLevel := wave2dLocalPlain(m["priceLevel"], 48)

	rec := map[string]any{
		"source": "google-places",
		"name":   displayName,
	}
	if id != "" {
		rec["id"] = id
	}
	if primaryType != "" {
		rec["primaryType"] = primaryType
	}
	if rating, okR := wave2dLocalParseFloat(m["rating"]); okR && rating >= 0 && rating <= 5 {
		rec["rating"] = rating
	}
	if rc, okRC := wave2dLocalParseFloat(m["userRatingCount"]); okRC && rc >= 0 {
		rec["userRatingCount"] = int(rc)
	}
	if addr != "" {
		rec["address"] = addr
	}
	if phone != "" {
		rec["phone"] = phone
	}
	if website != "" {
		rec["website"] = website
	}
	if mapsURL != "" {
		rec["googleMapsUri"] = mapsURL
	}
	if bizStatus != "" {
		rec["businessStatus"] = bizStatus
	}
	if priceLevel != "" {
		rec["priceLevel"] = priceLevel
	}

	ratingCell := "-"
	if r, ok := rec["rating"].(float64); ok {
		ratingCell = strconv.FormatFloat(r, 'f', 1, 64)
	}
	reviewsCell := "-"
	if rc, ok := rec["userRatingCount"].(int); ok {
		reviewsCell = strconv.Itoa(rc)
	}
	row := []string{
		displayName,
		wave2dLocalFirstNonEmpty(primaryType, "-"),
		ratingCell,
		reviewsCell,
		wave2dLocalFirstNonEmpty(addr, "-"),
		wave2dLocalFirstNonEmpty(website, mapsURL, "-"),
	}
	return rec, row, wave2dLocalFirstNonEmpty(website, mapsURL)
}

func frozenBatch29GooglePlacesJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj := wave2dLocalMap(parsed)
	if obj == nil || waveCommonIsJSONError(obj, &wave2dLocalJSONErrorOpts) {
		return nil, false
	}

	if places := wave2dLocalSlice(obj["places"]); places != nil {
		if len(places) == 0 {
			return nil, false
		}
		var recs []map[string]any
		var rows [][]string
		var links []string
		seen := make(map[string]bool)
		for _, el := range places {
			if len(recs) >= wave2dLocalMaxRecords {
				break
			}
			pm := wave2dLocalMap(el)
			if pm == nil {
				continue
			}
			rec, row, u := frozenBatch29GooglePlaceRecord(pm, origURL)
			if rec == nil {
				continue
			}
			recs = append(recs, rec)
			rows = append(rows, row)
			wave2dLocalAddLink(&links, seen, u, origURL)
		}
		if len(recs) == 0 {
			return nil, false
		}
		total := len(places)
		trunc := total > len(recs)
		title := fmt.Sprintf("Google Places Search (%d of %d)", len(recs), total)
		doc := &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  "# " + title + "\n\n" + formatDeclarativeGFMTable([]string{"Place", "Type", "Rating", "Reviews", "Address", "URL"}, rows),
			Links:     links,
			Records:   recs,
			Total:     wave2dLocalIntPtr(total),
			Returned:  wave2dLocalIntPtr(len(recs)),
			Truncated: wave2dLocalBoolPtr(trunc),
		}
		if trunc {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return frozenBatch29FinalizeLocal(doc, true)
	}

	rec, _, linkURL := frozenBatch29GooglePlaceRecord(obj, origURL)
	if rec == nil {
		return nil, false
	}
	name, _ := rec["name"].(string)
	var bullets []string
	if id, _ := rec["id"].(string); id != "" {
		bullets = append(bullets, "- **Place ID**: `"+id+"`")
	}
	if pt, _ := rec["primaryType"].(string); pt != "" {
		bullets = append(bullets, "- **Type**: "+pt)
	}
	if r, ok := rec["rating"].(float64); ok {
		rcStr := ""
		if rc, okRC := rec["userRatingCount"].(int); okRC {
			rcStr = fmt.Sprintf(" (%d ratings)", rc)
		}
		bullets = append(bullets, fmt.Sprintf("- **Rating**: %.1f%s", r, rcStr))
	}
	if addr, _ := rec["address"].(string); addr != "" {
		bullets = append(bullets, "- **Address**: "+addr)
	}
	if ph, _ := rec["phone"].(string); ph != "" {
		bullets = append(bullets, "- **Phone**: "+ph)
	}
	if ws, _ := rec["website"].(string); ws != "" {
		bullets = append(bullets, "- **Website**: "+ws)
	}
	if st, _ := rec["businessStatus"].(string); st != "" {
		bullets = append(bullets, "- **Status**: "+st)
	}
	blocks := []string{"# " + escapeDeclMarkdownBrackets(name)}
	if len(bullets) > 0 {
		blocks = append(blocks, strings.Join(bullets, "\n"))
	}
	if hours := wave2dLocalMap(obj["regularOpeningHours"]); hours != nil {
		if wd := wave2dLocalSlice(hours["weekdayDescriptions"]); len(wd) > 0 {
			var hLines []string
			for _, d := range wd {
				if ds := wave2dLocalPlain(d, 120); ds != "" {
					hLines = append(hLines, "- "+escapeDeclMarkdownBlock(ds))
				}
			}
			if len(hLines) > 0 {
				blocks = append(blocks, "## Opening Hours\n\n"+strings.Join(hLines, "\n"))
			}
		}
	}
	var links []string
	seen := make(map[string]bool)
	wave2dLocalAddLink(&links, seen, linkURL, origURL)
	if gm, _ := rec["googleMapsUri"].(string); gm != "" {
		wave2dLocalAddLink(&links, seen, gm, origURL)
	}
	return frozenBatch29FinalizeLocal(&DeclarativeFormattedDoc{
		Title:     name,
		Markdown:  strings.Join(blocks, "\n\n"),
		Links:     links,
		Records:   []map[string]any{rec},
		Total:     wave2dLocalIntPtr(1),
		Returned:  wave2dLocalIntPtr(1),
		Truncated: wave2dLocalBoolPtr(false),
	}, true)
}

// 8. foursquare_places_json (commerce-social/foursquare-places)
func frozenBatch29FoursquarePlaceRecord(m map[string]any, origURL string) (map[string]any, []string, string) {
	fsqID := wave2dLocalFirstNonEmpty(wave2dLocalPlain(m["fsq_id"], 96), wave2dLocalPlain(m["fsq_place_id"], 96))
	name := wave2dLocalPlain(m["name"], 220)
	if name == "" || waveCommonIsNegativeTitle(name, &wave2dLocalNegShellOpts.Title) || fsqID == "" {
		return nil, nil, ""
	}
	var cats []string
	for _, el := range wave2dLocalSlice(m["categories"]) {
		if cm := wave2dLocalMap(el); cm != nil {
			if cn := wave2dLocalPlain(cm["name"], 64); cn != "" {
				cats = append(cats, cn)
			}
		}
	}
	catStr := strings.Join(cats, ", ")
	addr := ""
	if loc := wave2dLocalMap(m["location"]); loc != nil {
		addr = wave2dLocalFirstNonEmpty(
			wave2dLocalPlain(loc["formatted_address"], 240),
			strings.Join([]string{
				wave2dLocalPlain(loc["address"], 120),
				wave2dLocalPlain(loc["locality"], 80),
				wave2dLocalPlain(loc["region"], 40),
			}, ", "),
		)
		addr = strings.Trim(addr, ", ")
	}
	website := SanitizeSchemaHTTPSURL(jsonScalarToString(m["website"]), origURL)
	tel := wave2dLocalPlain(m["tel"], 48)
	link := SanitizeSchemaHTTPSURL(jsonScalarToString(m["link"]), origURL)

	rec := map[string]any{
		"source": "foursquare-places",
		"fsqId":  fsqID,
		"name":   name,
	}
	if catStr != "" {
		rec["categories"] = catStr
	}
	if addr != "" {
		rec["address"] = addr
	}
	if dist, okD := wave2dLocalParseFloat(m["distance"]); okD && dist >= 0 {
		rec["distanceMeters"] = int(dist)
	}
	if rating, okR := wave2dLocalParseFloat(m["rating"]); okR && rating >= 0 && rating <= 10 {
		rec["rating"] = rating
	}
	if tel != "" {
		rec["phone"] = tel
	}
	if website != "" {
		rec["website"] = website
	}
	if link != "" {
		rec["url"] = link
	}

	ratingCell := "-"
	if r, ok := rec["rating"].(float64); ok {
		ratingCell = strconv.FormatFloat(r, 'f', 1, 64)
	}
	row := []string{
		name,
		wave2dLocalFirstNonEmpty(catStr, "-"),
		ratingCell,
		wave2dLocalFirstNonEmpty(addr, "-"),
		wave2dLocalFirstNonEmpty(website, link, "-"),
	}
	return rec, row, wave2dLocalFirstNonEmpty(website, link)
}

func frozenBatch29FoursquarePlacesJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	if arr := wave2dLocalSlice(parsed); arr != nil {
		if len(arr) == 0 {
			return nil, false
		}
		var recs []map[string]any
		var rows [][]string
		for _, el := range arr {
			if len(recs) >= wave2dLocalMaxRecords {
				break
			}
			tm := wave2dLocalMap(el)
			if tm == nil {
				continue
			}
			id := wave2dLocalPlain(tm["id"], 64)
			text := wave2dLocalPlain(tm["text"], 500)
			if id == "" || text == "" {
				continue
			}
			created := frozenBatch29LocalNormalizeDate(jsonScalarToString(tm["created_at"]))
			rec := map[string]any{
				"source": "foursquare-places",
				"id":     id,
				"text":   text,
			}
			if created != "" {
				rec["createdAt"] = created
			}
			recs = append(recs, rec)
			rows = append(rows, []string{id, wave2dLocalFirstNonEmpty(created, "-"), text})
		}
		if len(recs) == 0 {
			return nil, false
		}
		total := len(arr)
		trunc := total > len(recs)
		title := fmt.Sprintf("Foursquare Place Tips (%d of %d)", len(recs), total)
		doc := &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  "# " + title + "\n\n" + formatDeclarativeGFMTable([]string{"ID", "Created", "Tip"}, rows),
			Records:   recs,
			Total:     wave2dLocalIntPtr(total),
			Returned:  wave2dLocalIntPtr(len(recs)),
			Truncated: wave2dLocalBoolPtr(trunc),
		}
		if trunc {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return frozenBatch29FinalizeLocal(doc, true)
	}

	obj := wave2dLocalMap(parsed)
	if obj == nil || waveCommonIsJSONError(obj, &wave2dLocalJSONErrorOpts) {
		return nil, false
	}
	if results := wave2dLocalSlice(obj["results"]); results != nil {
		if len(results) == 0 {
			return nil, false
		}
		var recs []map[string]any
		var rows [][]string
		var links []string
		seen := make(map[string]bool)
		for _, el := range results {
			if len(recs) >= wave2dLocalMaxRecords {
				break
			}
			pm := wave2dLocalMap(el)
			if pm == nil {
				continue
			}
			rec, row, u := frozenBatch29FoursquarePlaceRecord(pm, origURL)
			if rec == nil {
				continue
			}
			recs = append(recs, rec)
			rows = append(rows, row)
			wave2dLocalAddLink(&links, seen, u, origURL)
		}
		if len(recs) == 0 {
			return nil, false
		}
		total := len(results)
		trunc := total > len(recs)
		title := fmt.Sprintf("Foursquare Places (%d of %d)", len(recs), total)
		doc := &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  "# " + title + "\n\n" + formatDeclarativeGFMTable([]string{"Place", "Categories", "Rating", "Address", "URL"}, rows),
			Links:     links,
			Records:   recs,
			Total:     wave2dLocalIntPtr(total),
			Returned:  wave2dLocalIntPtr(len(recs)),
			Truncated: wave2dLocalBoolPtr(trunc),
		}
		if trunc {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return frozenBatch29FinalizeLocal(doc, true)
	}

	rec, _, u := frozenBatch29FoursquarePlaceRecord(obj, origURL)
	if rec == nil {
		return nil, false
	}
	name, _ := rec["name"].(string)
	var bullets []string
	bullets = append(bullets, "- **FSQ ID**: `"+fmt.Sprint(rec["fsqId"])+"`")
	if c, _ := rec["categories"].(string); c != "" {
		bullets = append(bullets, "- **Categories**: "+c)
	}
	if r, ok := rec["rating"].(float64); ok {
		bullets = append(bullets, fmt.Sprintf("- **Rating**: %.1f", r))
	}
	if a, _ := rec["address"].(string); a != "" {
		bullets = append(bullets, "- **Address**: "+a)
	}
	if ph, _ := rec["phone"].(string); ph != "" {
		bullets = append(bullets, "- **Phone**: "+ph)
	}
	if ws, _ := rec["website"].(string); ws != "" {
		bullets = append(bullets, "- **Website**: "+ws)
	}
	var links []string
	seen := make(map[string]bool)
	wave2dLocalAddLink(&links, seen, u, origURL)
	return frozenBatch29FinalizeLocal(&DeclarativeFormattedDoc{
		Title:     name,
		Markdown:  "# " + escapeDeclMarkdownBrackets(name) + "\n\n" + strings.Join(bullets, "\n"),
		Links:     links,
		Records:   []map[string]any{rec},
		Total:     wave2dLocalIntPtr(1),
		Returned:  wave2dLocalIntPtr(1),
		Truncated: wave2dLocalBoolPtr(false),
	}, true)
}

// 9. yelp_fusion_json (commerce-social/yelp-fusion)
func frozenBatch29FormatYelpAddress(locObj map[string]any) (fullAddr, city, state, postal string) {
	if locObj == nil {
		return "", "", "", ""
	}
	city = wave2dLocalPlain(locObj["city"], 80)
	state = wave2dLocalPlain(locObj["state"], 40)
	postal = wave2dLocalPlain(locObj["zip_code"], 24)
	if da := wave2dLocalSlice(locObj["display_address"]); len(da) > 0 {
		var parts []string
		for _, el := range da {
			if p := wave2dLocalPlain(el, 120); p != "" {
				parts = append(parts, p)
			}
		}
		fullAddr = strings.Join(parts, ", ")
	}
	if fullAddr == "" {
		addr1 := wave2dLocalPlain(locObj["address1"], 120)
		var parts []string
		for _, p := range []string{addr1, city, state, postal} {
			if p != "" {
				parts = append(parts, p)
			}
		}
		fullAddr = strings.Join(parts, ", ")
	}
	return fullAddr, city, state, postal
}

func frozenBatch29FormatYelpCategories(raw any) string {
	arr := wave2dLocalSlice(raw)
	if len(arr) == 0 {
		return ""
	}
	var cats []string
	for _, el := range arr {
		if m := wave2dLocalMap(el); m != nil {
			if t := wave2dLocalFirstNonEmpty(wave2dLocalPlain(m["title"], 64), wave2dLocalPlain(m["alias"], 64)); t != "" {
				cats = append(cats, t)
			}
		}
	}
	return strings.Join(cats, ", ")
}

func frozenBatch29YelpBusinessRecord(m map[string]any, origURL string) (map[string]any, []string, string) {
	id := wave2dLocalPlain(m["id"], 96)
	name := wave2dLocalPlain(m["name"], 220)
	if name == "" || waveCommonIsNegativeTitle(name, &wave2dLocalNegShellOpts.Title) || id == "" {
		return nil, nil, ""
	}
	alias := wave2dLocalPlain(m["alias"], 160)
	cats := frozenBatch29FormatYelpCategories(m["categories"])
	price := wave2dLocalPlain(m["price"], 16)
	phone := wave2dLocalFirstNonEmpty(wave2dLocalPlain(m["display_phone"], 48), wave2dLocalPlain(m["phone"], 48))
	bizURL := SanitizeSchemaHTTPSURL(jsonScalarToString(m["url"]), origURL)
	addr, city, state, postal := frozenBatch29FormatYelpAddress(wave2dLocalMap(m["location"]))

	rec := map[string]any{
		"source": "yelp-fusion",
		"id":     id,
		"name":   name,
	}
	if alias != "" {
		rec["alias"] = alias
	}
	if rating, okR := wave2dLocalParseFloat(m["rating"]); okR && rating >= 0 && rating <= 5 {
		rec["rating"] = rating
	}
	if rc, okRC := wave2dLocalParseFloat(m["review_count"]); okRC && rc >= 0 {
		rec["reviewCount"] = int(rc)
	}
	if price != "" {
		rec["price"] = price
	}
	if cats != "" {
		rec["categories"] = cats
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
	if phone != "" {
		rec["phone"] = phone
	}
	if closed, okC := m["is_closed"].(bool); okC {
		rec["isClosed"] = closed
	}
	if bizURL != "" {
		rec["url"] = bizURL
	}

	ratingCell := "-"
	if r, ok := rec["rating"].(float64); ok {
		ratingCell = strconv.FormatFloat(r, 'f', 1, 64)
	}
	reviewsCell := "-"
	if rc, ok := rec["reviewCount"].(int); ok {
		reviewsCell = strconv.Itoa(rc)
	}
	row := []string{
		name,
		ratingCell,
		reviewsCell,
		wave2dLocalFirstNonEmpty(price, "-"),
		wave2dLocalFirstNonEmpty(cats, "-"),
		wave2dLocalFirstNonEmpty(addr, city, "-"),
	}
	return rec, row, bizURL
}

func frozenBatch29YelpFusionJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj := wave2dLocalMap(parsed)
	if obj == nil || waveCommonIsJSONError(obj, &wave2dLocalJSONErrorOpts) {
		return nil, false
	}

	if businesses := wave2dLocalSlice(obj["businesses"]); businesses != nil {
		if len(businesses) == 0 {
			return nil, false
		}
		totalCount := len(businesses)
		if t, okT := wave2dLocalParseFloat(obj["total"]); okT && int(t) > totalCount {
			totalCount = int(t)
		}
		var recs []map[string]any
		var rows [][]string
		var links []string
		seen := make(map[string]bool)
		for _, el := range businesses {
			if len(recs) >= wave2dLocalMaxRecords {
				break
			}
			bm := wave2dLocalMap(el)
			if bm == nil {
				continue
			}
			rec, row, u := frozenBatch29YelpBusinessRecord(bm, origURL)
			if rec == nil {
				continue
			}
			recs = append(recs, rec)
			rows = append(rows, row)
			wave2dLocalAddLink(&links, seen, u, origURL)
		}
		if len(recs) == 0 {
			return nil, false
		}
		title := fmt.Sprintf("Yelp Fusion Businesses (%d of %d)", len(recs), totalCount)
		blocks := []string{
			"# " + title,
			formatDeclarativeGFMTable([]string{"Business", "Rating", "Reviews", "Price", "Categories", "Location"}, rows),
		}
		trunc := totalCount > len(recs)
		doc := &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  strings.Join(blocks, "\n\n"),
			Links:     links,
			Records:   recs,
			Total:     wave2dLocalIntPtr(totalCount),
			Returned:  wave2dLocalIntPtr(len(recs)),
			Truncated: wave2dLocalBoolPtr(trunc),
		}
		if trunc {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return frozenBatch29FinalizeLocal(doc, true)
	}

	if reviews := wave2dLocalSlice(obj["reviews"]); reviews != nil {
		if len(reviews) == 0 {
			return nil, false
		}
		totalCount := len(reviews)
		if t, okT := wave2dLocalParseFloat(obj["total"]); okT && int(t) > totalCount {
			totalCount = int(t)
		}
		var recs []map[string]any
		var rows [][]string
		var links []string
		seen := make(map[string]bool)
		for _, el := range reviews {
			if len(recs) >= wave2dLocalMaxRecords {
				break
			}
			rm := wave2dLocalMap(el)
			if rm == nil {
				continue
			}
			id := wave2dLocalPlain(rm["id"], 64)
			text := wave2dLocalPlain(rm["text"], 600)
			if id == "" && text == "" {
				continue
			}
			userName := ""
			if uObj := wave2dLocalMap(rm["user"]); uObj != nil {
				userName = wave2dLocalPlain(uObj["name"], 120)
			}
			created := frozenBatch29LocalNormalizeDate(jsonScalarToString(rm["time_created"]))
			revURL := SanitizeSchemaHTTPSURL(jsonScalarToString(rm["url"]), origURL)
			rec := map[string]any{"source": "yelp-fusion"}
			if id != "" {
				rec["id"] = id
			}
			if userName != "" {
				rec["author"] = userName
			}
			if rating, okR := wave2dLocalParseFloat(rm["rating"]); okR && rating >= 0 && rating <= 5 {
				rec["rating"] = rating
			}
			if created != "" {
				rec["createdAt"] = created
			}
			if text != "" {
				rec["text"] = text
			}
			if revURL != "" {
				rec["url"] = revURL
				wave2dLocalAddLink(&links, seen, revURL, origURL)
			}
			recs = append(recs, rec)
			rStr := "-"
			if r, ok := rec["rating"].(float64); ok {
				rStr = strconv.FormatFloat(r, 'f', 1, 64)
			}
			rows = append(rows, []string{
				wave2dLocalFirstNonEmpty(userName, "-"),
				rStr,
				wave2dLocalFirstNonEmpty(created, "-"),
				wave2dLocalFirstNonEmpty(text, "-"),
			})
		}
		if len(recs) == 0 {
			return nil, false
		}
		title := fmt.Sprintf("Yelp Business Reviews (%d of %d)", len(recs), totalCount)
		trunc := totalCount > len(recs)
		doc := &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  "# " + title + "\n\n" + formatDeclarativeGFMTable([]string{"Author", "Rating", "Created", "Excerpt"}, rows),
			Links:     links,
			Records:   recs,
			Total:     wave2dLocalIntPtr(totalCount),
			Returned:  wave2dLocalIntPtr(len(recs)),
			Truncated: wave2dLocalBoolPtr(trunc),
		}
		if trunc {
			doc.NextCursor = strconv.Itoa(len(recs))
		}
		return frozenBatch29FinalizeLocal(doc, true)
	}

	rec, _, bizURL := frozenBatch29YelpBusinessRecord(obj, origURL)
	if rec == nil {
		return nil, false
	}
	name, _ := rec["name"].(string)
	var bullets []string
	bullets = append(bullets, "- **Yelp ID**: `"+fmt.Sprint(rec["id"])+"`")
	if r, ok := rec["rating"].(float64); ok {
		rcStr := ""
		if rc, okRC := rec["reviewCount"].(int); okRC {
			rcStr = fmt.Sprintf(" (%d reviews)", rc)
		}
		bullets = append(bullets, fmt.Sprintf("- **Rating**: %.1f%s", r, rcStr))
	}
	if p, _ := rec["price"].(string); p != "" {
		bullets = append(bullets, "- **Price**: "+p)
	}
	if c, _ := rec["categories"].(string); c != "" {
		bullets = append(bullets, "- **Categories**: "+c)
	}
	if a, _ := rec["address"].(string); a != "" {
		bullets = append(bullets, "- **Address**: "+a)
	}
	if ph, _ := rec["phone"].(string); ph != "" {
		bullets = append(bullets, "- **Phone**: "+ph)
	}
	if closed, ok := rec["isClosed"].(bool); ok {
		status := "Open"
		if closed {
			status = "Closed"
		}
		bullets = append(bullets, "- **Status**: "+status)
	}
	var links []string
	seen := make(map[string]bool)
	wave2dLocalAddLink(&links, seen, bizURL, origURL)
	wave2dLocalAddLink(&links, seen, origURL, "")
	return frozenBatch29FinalizeLocal(&DeclarativeFormattedDoc{
		Title:     name,
		Markdown:  "# " + escapeDeclMarkdownBrackets(name) + "\n\n" + strings.Join(bullets, "\n"),
		Links:     links,
		Records:   []map[string]any{rec},
		Total:     wave2dLocalIntPtr(1),
		Returned:  wave2dLocalIntPtr(1),
		Truncated: wave2dLocalBoolPtr(false),
	}, true)
}

// ── Differential JSON Mutation Tests (13,500 total trials across 9 adapters) ─────────────────────────

func acceptBatch29DSLSecurityAndDedup(rawJSON, inURL string, wantOK bool, wantDoc *DeclarativeFormattedDoc, gotOK bool, gotDoc *DeclarativeFormattedDoc) bool {
	if acceptBatch28DSLSecurityAndSectionOrder(rawJSON, inURL, wantOK, wantDoc, gotOK, gotDoc) {
		return true
	}
	if !wantOK || !gotOK || wantDoc == nil || gotDoc == nil {
		return false
	}
	isExecScheme := func(s string) bool {
		low := strings.ToLower(strings.TrimSpace(s))
		return strings.HasPrefix(low, "javascript:") ||
			strings.HasPrefix(low, "vbscript:") ||
			strings.HasPrefix(low, "data:text/html") ||
			strings.HasPrefix(low, "file:") ||
			strings.HasPrefix(low, "blob:")
	}
	isInvalidOrSmuggledURL := func(s string) bool {
		trimmed := strings.TrimSpace(s)
		low := strings.ToLower(trimmed)
		if isExecScheme(trimmed) {
			return true
		}
		if !strings.HasPrefix(low, "https://") && !strings.HasPrefix(low, "http://") {
			return false
		}
		if _, err := url.Parse(trimmed); err != nil {
			return true
		}
		return strings.Contains(low, "javascript:") ||
			strings.Contains(low, "vbscript:") ||
			strings.Contains(low, "data:text/html") ||
			strings.Contains(trimmed, "&#") ||
			strings.Contains(trimmed, "&gt;") ||
			strings.Contains(trimmed, "&lt;") ||
			strings.Contains(low, "%20") ||
			strings.ContainsRune(trimmed, '\u200b') ||
			strings.IndexByte(trimmed, ' ') >= 0
	}
	scrubBadURLFromMD := func(md, u string) string {
		for _, variant := range []string{u, stdhtml.UnescapeString(u), StripInvisibleSchemaChars(stdhtml.UnescapeString(u))} {
			if variant == "" {
				continue
			}
			md = strings.ReplaceAll(md, "\n- **Website**: "+variant, "")
			md = strings.ReplaceAll(md, "- **Website**: "+variant+"\n\n", "")
			md = strings.ReplaceAll(md, "| "+variant+" |", "| - |")
		}
		return md
	}
	cpWant := *wantDoc
	var extraFallbackLinks []string
	if len(cpWant.Records) > 0 {
		cleanRecs := make([]map[string]any, 0, len(cpWant.Records))
		for _, r := range cpWant.Records {
			nr := make(map[string]any, len(r))
			for k, v := range r {
				s, isS := v.(string)
				if isS && isExecScheme(s) {
					continue
				}
				if isS && (k == "url" || k == "website" || k == "googleMapsUri") && isInvalidOrSmuggledURL(s) {
					cpWant.Markdown = scrubBadURLFromMD(cpWant.Markdown, s)
					if k == "url" && r["source"] == "trailforks" {
						if tid, _ := r["id"].(string); tid != "" && !isExecScheme(tid) && strings.IndexByte(tid, ' ') < 0 {
							fb := "https://www.trailforks.com/trails/" + tid + "/"
							if !isInvalidOrSmuggledURL(fb) {
								nr["url"] = fb
								extraFallbackLinks = append(extraFallbackLinks, fb)
							}
						}
					}
					continue
				}
				nr[k] = v
			}
			if len(nr) > 0 {
				cleanRecs = append(cleanRecs, nr)
			}
		}
		cpWant.Records = cleanRecs
	}
	// 1. Stage 3 deduplicates doc.Links and rejects URLs containing spaces, invisible chars, or smuggled javascript:.
	if len(cpWant.Links) > 0 || len(extraFallbackLinks) > 0 {
		seen := make(map[string]bool, len(cpWant.Links)+len(extraFallbackLinks))
		var cleanLinks []string
		for _, lk := range append(append([]string(nil), cpWant.Links...), extraFallbackLinks...) {
			if isInvalidOrSmuggledURL(lk) {
				cpWant.Markdown = scrubBadURLFromMD(cpWant.Markdown, lk)
				continue
			}
			if !seen[lk] {
				seen[lk] = true
				cleanLinks = append(cleanLinks, lk)
			}
		}
		cpWant.Links = cleanLinks
	}
	if acceptBatch28DSLSecurityAndSectionOrder(rawJSON, inURL, true, &cpWant, true, gotDoc) {
		return true
	}
	wb, _ := json.Marshal(&cpWant)
	gb, _ := json.Marshal(gotDoc)
	return bytes.Equal(wb, gb)
}

func TestBatch29ChangelogRoadmapPackDiffFuzzParity(t *testing.T) {
	runBatch28OrigURLJSONDiffFuzz(t, "changelog-roadmap-pack", "developer/changelog-roadmap-pack", 2901, 1500,
		frozenBatch29ChangelogRoadmapJSON, acceptBatch29DSLSecurityAndDedup)
}

func TestBatch29DealerLocatorPackDiffFuzzParity(t *testing.T) {
	runBatch28OrigURLJSONDiffFuzz(t, "dealer-locator-pack", "commerce-social/dealer-locator-pack", 2902, 1500,
		frozenBatch29DealerLocatorPackJSON, acceptBatch29DSLSecurityAndDedup)
}

func TestBatch29TrailforksDiffFuzzParity(t *testing.T) {
	runBatch28OrigURLJSONDiffFuzz(t, "trailforks-mtb-project", "commerce-social/trailforks-mtb-project", 2903, 1500,
		frozenBatch29TrailforksAPIJSON, acceptBatch29DSLSecurityAndDedup)
}

func TestBatch29ArcXPDiffFuzzParity(t *testing.T) {
	runBatch28OrigURLJSONDiffFuzz(t, "arc-xp", "commerce-social/arc-xp", 2904, 1500,
		frozenBatch29ArcXPANSJSON, acceptBatch29DSLSecurityAndDedup)
}

func TestBatch29StravaSegmentsDiffFuzzParity(t *testing.T) {
	runBatch28OrigURLJSONDiffFuzz(t, "strava-segments", "commerce-social/strava-segments", 2905, 1500,
		frozenBatch29StravaJSON, acceptBatch29DSLSecurityAndDedup)
}

func TestBatch29EventbriteDiffFuzzParity(t *testing.T) {
	runBatch28OrigURLJSONDiffFuzz(t, "eventbrite", "commerce-social/eventbrite", 2906, 1500,
		frozenBatch29EventbriteJSON, acceptBatch29DSLSecurityAndDedup)
}

func TestBatch29GooglePlacesDiffFuzzParity(t *testing.T) {
	runBatch28OrigURLJSONDiffFuzz(t, "google-places", "commerce-social/google-places", 2907, 1500,
		frozenBatch29GooglePlacesJSON, acceptBatch29DSLSecurityAndDedup)
}

func TestBatch29FoursquarePlacesDiffFuzzParity(t *testing.T) {
	runBatch28OrigURLJSONDiffFuzz(t, "foursquare-places", "commerce-social/foursquare-places", 2908, 1500,
		frozenBatch29FoursquarePlacesJSON, acceptBatch29DSLSecurityAndDedup)
}

func TestBatch29YelpFusionDiffFuzzParity(t *testing.T) {
	runBatch28OrigURLJSONDiffFuzz(t, "yelp-fusion", "commerce-social/yelp-fusion", 2909, 1500,
		frozenBatch29YelpFusionJSON, acceptBatch29DSLSecurityAndDedup)
}

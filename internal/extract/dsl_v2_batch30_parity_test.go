package extract

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"math/rand"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// DSL v2 batch 30 parity: frozen copies of the 10 deleted Wave 2D / Wave 2C JSON formatters
// (ticketmaster_json, hud_user_json, fhfa_hpi_json, mlb_statsapi_json, bls_json,
// usda_fdc_json, rxnorm_json, fueleconomy_json, noaa_tides_json, nps_json), verified
// against the live pure-data dslV2 manifests across 15,000 fixture-seeded differential
// JSON mutation trials.

func frozenBatch30Finalize(doc *DeclarativeFormattedDoc, handled bool, opts waveFinalizeOpts) (*DeclarativeFormattedDoc, bool) {
	if !handled || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return waveCommonFinalizeDoc(doc, opts), true
}

func frozenBatch30NormalizeCurrency(raw any, fallback string) string {
	s := strings.ToUpper(strings.TrimSpace(jsonScalarToString(raw)))
	if waveCommonIsCurrency3(s, false) {
		return s
	}
	return fallback
}

func frozenBatch30FormatPrice(raw any, defaultCurrency string) (string, string) {
	if f, ok := jsonValueToFloat(raw); ok {
		if f >= 0 && f <= 100_000_000 && !math.IsNaN(f) && !math.IsInf(f, 0) {
			return strconv.FormatFloat(f, 'f', 2, 64), defaultCurrency
		}
		return "", ""
	}
	cleaned := strings.TrimSpace(jsonScalarToString(raw))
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
	if err != nil || val < 0 || val > 100_000_000 || math.IsNaN(val) || math.IsInf(val, 0) {
		return "", ""
	}
	return strconv.FormatFloat(val, 'f', 2, 64), cur
}

var wave2dLocalJSONErrorOpts = waveJSONErrorOpts{
	CheckStatusFailWords:   true,
	CheckTitleNeg:          true,
	CheckMessageMaxKeys:    3,
	ExtraMessageSubstrings: []string{"error"},
}

func frozenBatch30EconExtractQueryParam(rawURL string, keys ...string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	q := u.Query()
	for _, k := range keys {
		if val := SanitizeSchemaPlainField(q.Get(k), 160); val != "" {
			return val
		}
	}
	return ""
}

func frozenBatch30EconFormatInt(v any) string {
	f, ok := wave2cEconParseFloat(v)
	if !ok {
		return ""
	}
	return strconv.FormatInt(int64(math.Round(f)), 10)
}

func frozenBatch30HTValidateYear(v any) (int, bool) {
	f, ok := wave2cHTParseFloat(v)
	if !ok {
		return 0, false
	}
	yr := int(math.Round(f))
	if yr < 1950 || yr > 2030 {
		return 0, false
	}
	return yr, true
}

// 1. ticketmaster_json (commerce-social/ticketmaster-discovery)
func frozenBatch30TicketmasterEventRecord(m map[string]any, origURL string) (map[string]any, []string, string) {
	id := wave2dLocalPlain(m["id"], 64)
	name := wave2dLocalPlain(m["name"], 240)
	if name == "" || waveCommonIsNegativeTitle(name, &wave2dLocalNegShellOpts.Title) || id == "" {
		return nil, nil, ""
	}
	startDate := ""
	statusCode := ""
	if dates := wave2dLocalMap(m["dates"]); dates != nil {
		if start := wave2dLocalMap(dates["start"]); start != nil {
			startDate = wave2dLocalNormalizeDate(wave2dLocalFirstNonEmpty(
				jsonScalarToString(start["dateTime"]),
				jsonScalarToString(start["localDate"]),
			))
		}
		if st := wave2dLocalMap(dates["status"]); st != nil {
			statusCode = wave2dLocalPlain(st["code"], 40)
		}
	}

	venueName := ""
	cityState := ""
	if emb := wave2dLocalMap(m["_embedded"]); emb != nil {
		if venues := wave2dLocalSlice(emb["venues"]); len(venues) > 0 {
			if vm := wave2dLocalMap(venues[0]); vm != nil {
				venueName = wave2dLocalPlain(vm["name"], 160)
				city := ""
				if cm := wave2dLocalMap(vm["city"]); cm != nil {
					city = wave2dLocalPlain(cm["name"], 80)
				}
				state := ""
				if sm := wave2dLocalMap(vm["state"]); sm != nil {
					state = wave2dLocalFirstNonEmpty(wave2dLocalPlain(sm["stateCode"], 20), wave2dLocalPlain(sm["name"], 40))
				}
				cityState = strings.Trim(strings.Join([]string{city, state}, ", "), ", ")
			}
		}
	}

	priceRangeStr := ""
	minPrice := ""
	maxPrice := ""
	cur := ""
	if prs := wave2dLocalSlice(m["priceRanges"]); len(prs) > 0 {
		if pr := wave2dLocalMap(prs[0]); pr != nil {
			cur = frozenBatch30NormalizeCurrency(pr["currency"], "USD")
			minPrice, _ = frozenBatch30FormatPrice(pr["min"], cur)
			maxPrice, _ = frozenBatch30FormatPrice(pr["max"], cur)
			if minPrice != "" && maxPrice != "" {
				priceRangeStr = minPrice + "-" + maxPrice + " " + cur
			} else if minPrice != "" {
				priceRangeStr = minPrice + " " + cur
			}
		}
	}

	evURL := SanitizeSchemaHTTPSURL(jsonScalarToString(m["url"]), origURL)
	rec := map[string]any{
		"source": "ticketmaster-discovery",
		"id":     id,
		"name":   name,
	}
	if startDate != "" {
		rec["startDate"] = startDate
	}
	if statusCode != "" {
		rec["status"] = statusCode
	}
	if venueName != "" {
		rec["venue"] = venueName
	}
	if cityState != "" {
		rec["location"] = cityState
	}
	if minPrice != "" {
		rec["minPrice"] = minPrice
		rec["currency"] = cur
	}
	if maxPrice != "" {
		rec["maxPrice"] = maxPrice
	}
	if evURL != "" {
		rec["url"] = evURL
	}

	locCell := wave2dLocalFirstNonEmpty(venueName, cityState, "-")
	if venueName != "" && cityState != "" {
		locCell = venueName + " (" + cityState + ")"
	}
	row := []string{
		name,
		wave2dLocalFirstNonEmpty(startDate, "-"),
		locCell,
		wave2dLocalFirstNonEmpty(priceRangeStr, "-"),
		wave2dLocalFirstNonEmpty(statusCode, "-"),
	}
	return rec, row, evURL
}

func frozenBatch30TicketmasterJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	doc, ok := func() (*DeclarativeFormattedDoc, bool) {
		obj := wave2dLocalMap(parsed)
		if obj == nil || waveCommonIsJSONError(obj, &wave2dLocalJSONErrorOpts) {
			return nil, false
		}
		if emb := wave2dLocalMap(obj["_embedded"]); emb != nil {
			rawItems := wave2dLocalSlice(emb["events"])
			itemType := "Events"
			if len(rawItems) == 0 {
				rawItems = wave2dLocalSlice(emb["venues"])
				itemType = "Venues"
			}
			if len(rawItems) == 0 {
				rawItems = wave2dLocalSlice(emb["attractions"])
				itemType = "Attractions"
			}
			if len(rawItems) == 0 {
				return nil, false
			}
			totalCount := len(rawItems)
			if page := wave2dLocalMap(obj["page"]); page != nil {
				if te, okTE := wave2dLocalParseFloat(page["totalElements"]); okTE && int(te) > totalCount {
					totalCount = int(te)
				}
			}
			var recs []map[string]any
			var rows [][]string
			var links []string
			seen := make(map[string]bool)
			for _, el := range rawItems {
				if len(recs) >= wave2dLocalMaxRecords {
					break
				}
				em := wave2dLocalMap(el)
				if em == nil {
					continue
				}
				rec, row, u := frozenBatch30TicketmasterEventRecord(em, origURL)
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
			title := fmt.Sprintf("Ticketmaster %s (%d of %d)", itemType, len(recs), totalCount)
			d := &DeclarativeFormattedDoc{
				Title:     title,
				Markdown:  "# " + title + "\n\n" + formatDeclarativeGFMTable([]string{"Name", "Start", "Venue / Location", "Price Range", "Status"}, rows),
				Links:     links,
				Records:   recs,
				Total:     wave2dLocalIntPtr(totalCount),
				Returned:  wave2dLocalIntPtr(len(recs)),
				Truncated: wave2dLocalBoolPtr(trunc),
			}
			if trunc {
				d.NextCursor = strconv.Itoa(len(recs))
			}
			return d, true
		}

		rec, _, evURL := frozenBatch30TicketmasterEventRecord(obj, origURL)
		if rec == nil {
			return nil, false
		}
		name, _ := rec["name"].(string)
		startDate, _ := rec["startDate"].(string)
		var bullets []string
		bullets = append(bullets, "- **Ticketmaster ID**: `"+fmt.Sprint(rec["id"])+"`")
		if startDate != "" {
			bullets = append(bullets, "- **Start**: "+startDate)
		}
		if v, _ := rec["venue"].(string); v != "" {
			bullets = append(bullets, "- **Venue**: "+v)
		}
		if loc, _ := rec["location"].(string); loc != "" {
			bullets = append(bullets, "- **Location**: "+loc)
		}
		if minP, _ := rec["minPrice"].(string); minP != "" {
			cur, _ := rec["currency"].(string)
			if maxP, _ := rec["maxPrice"].(string); maxP != "" {
				bullets = append(bullets, "- **Price Range**: "+minP+" - "+maxP+" "+cur)
			} else {
				bullets = append(bullets, "- **Price**: "+minP+" "+cur)
			}
		}
		if st, _ := rec["status"].(string); st != "" {
			bullets = append(bullets, "- **Status**: "+st)
		}
		var links []string
		seen := make(map[string]bool)
		wave2dLocalAddLink(&links, seen, evURL, origURL)
		wave2dLocalAddLink(&links, seen, origURL, "")
		return &DeclarativeFormattedDoc{
			Title:         name,
			PublishedTime: startDate,
			Markdown:      "# " + escapeDeclMarkdownBrackets(name) + "\n\n" + strings.Join(bullets, "\n"),
			Links:         links,
			Records:       []map[string]any{rec},
			Total:         wave2dLocalIntPtr(1),
			Returned:      wave2dLocalIntPtr(1),
			Truncated:     wave2dLocalBoolPtr(false),
		}, true
	}()
	return frozenBatch30Finalize(doc, ok, wave2dLocalFinalizeOpts)
}

// 2. hud_user_json (public-records/hud-fhfa route 0)
func frozenBatch30HUDSingleDataObj(m map[string]any, origURL string) (*DeclarativeFormattedDoc, bool) {
	areaName := wave2dLocalFirstNonEmpty(
		wave2dLocalPlain(m["metro_name"], 180),
		wave2dLocalPlain(m["area_name"], 180),
		wave2dLocalPlain(m["county_name"], 180),
		wave2dLocalPlain(m["state_name"], 120),
	)
	if areaName == "" {
		return nil, false
	}
	year := wave2dLocalPlain(m["year"], 16)
	rec := map[string]any{
		"source": "hud-fhfa",
		"area":   areaName,
	}
	if year != "" {
		rec["year"] = year
	}
	var bullets []string
	if year != "" {
		bullets = append(bullets, "- **Year**: "+year)
	}
	for _, field := range []struct {
		keys  []string
		label string
		recK  string
	}{
		{[]string{"Efficiency", "fmr_0"}, "Efficiency", "efficiency"},
		{[]string{"One-Bedroom", "fmr_1"}, "1-Bedroom", "oneBedroom"},
		{[]string{"Two-Bedroom", "fmr_2"}, "2-Bedroom", "twoBedroom"},
		{[]string{"Three-Bedroom", "fmr_3"}, "3-Bedroom", "threeBedroom"},
		{[]string{"Four-Bedroom", "fmr_4"}, "4-Bedroom", "fourBedroom"},
	} {
		for _, k := range field.keys {
			if p, cur := frozenBatch30FormatPrice(m[k], "USD"); p != "" {
				rec[field.recK] = p
				bullets = append(bullets, "- **"+field.label+"**: "+p+" "+cur)
				break
			}
		}
	}
	if len(bullets) == 0 {
		return nil, false
	}
	title := "HUD Fair Market Rents — " + areaName
	var links []string
	seen := make(map[string]bool)
	wave2dLocalAddLink(&links, seen, origURL, "")
	return &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + strings.Join(bullets, "\n"),
		Links:     links,
		Records:   []map[string]any{rec},
		Total:     wave2dLocalIntPtr(1),
		Returned:  wave2dLocalIntPtr(1),
		Truncated: wave2dLocalBoolPtr(false),
	}, true
}

func frozenBatch30HUDFMRSeries(parent map[string]any, items []any, origURL string) (*DeclarativeFormattedDoc, bool) {
	areaTitle := wave2dLocalFirstNonEmpty(
		wave2dLocalPlain(parent["metro_name"], 160),
		wave2dLocalPlain(parent["area_name"], 160),
		wave2dLocalPlain(parent["county_name"], 160),
		wave2dLocalPlain(parent["state_name"], 120),
	)
	var recs []map[string]any
	var rows [][]string
	for _, el := range items {
		if len(recs) >= wave2dLocalMaxRecords {
			break
		}
		m := wave2dLocalMap(el)
		if m == nil {
			continue
		}
		name := wave2dLocalFirstNonEmpty(
			wave2dLocalPlain(m["county_name"], 120),
			wave2dLocalPlain(m["town_name"], 120),
			wave2dLocalPlain(m["metro_name"], 120),
			wave2dLocalPlain(m["zip_code"], 32),
			areaTitle,
		)
		eff, _ := frozenBatch30FormatPrice(m["Efficiency"], "USD")
		one, _ := frozenBatch30FormatPrice(m["One-Bedroom"], "USD")
		two, _ := frozenBatch30FormatPrice(m["Two-Bedroom"], "USD")
		three, _ := frozenBatch30FormatPrice(m["Three-Bedroom"], "USD")
		four, _ := frozenBatch30FormatPrice(m["Four-Bedroom"], "USD")
		if name == "" && two == "" && one == "" {
			continue
		}
		rec := map[string]any{
			"source": "hud-fhfa",
			"area":   name,
		}
		if fips := wave2dLocalPlain(m["fips_code"], 32); fips != "" {
			rec["fipsCode"] = fips
		}
		if eff != "" {
			rec["efficiency"] = eff
		}
		if one != "" {
			rec["oneBedroom"] = one
		}
		if two != "" {
			rec["twoBedroom"] = two
		}
		if three != "" {
			rec["threeBedroom"] = three
		}
		if four != "" {
			rec["fourBedroom"] = four
		}
		recs = append(recs, rec)
		rows = append(rows, []string{
			wave2dLocalFirstNonEmpty(name, "-"),
			wave2dLocalFirstNonEmpty(eff, "-"),
			wave2dLocalFirstNonEmpty(one, "-"),
			wave2dLocalFirstNonEmpty(two, "-"),
			wave2dLocalFirstNonEmpty(three, "-"),
			wave2dLocalFirstNonEmpty(four, "-"),
		})
	}
	if len(recs) == 0 {
		return nil, false
	}
	total := len(items)
	trunc := total > len(recs)
	title := "HUD User Dataset"
	if areaTitle != "" {
		title = "HUD Fair Market Rents — " + areaTitle
	}
	var links []string
	seen := make(map[string]bool)
	wave2dLocalAddLink(&links, seen, origURL, "")
	doc := &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + formatDeclarativeGFMTable([]string{"Area", "Efficiency", "1-BR", "2-BR", "3-BR", "4-BR"}, rows),
		Links:     links,
		Records:   recs,
		Total:     wave2dLocalIntPtr(total),
		Returned:  wave2dLocalIntPtr(len(recs)),
		Truncated: wave2dLocalBoolPtr(trunc),
	}
	if trunc {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return doc, true
}

func frozenBatch30HUDUserJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	doc, ok := func() (*DeclarativeFormattedDoc, bool) {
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
				m := wave2dLocalMap(el)
				if m == nil {
					continue
				}
				stateName := wave2dLocalPlain(m["state_name"], 80)
				stateCode := wave2dLocalPlain(m["state_code"], 16)
				stateNum := wave2dLocalPlain(m["state_num"], 16)
				category := wave2dLocalPlain(m["category"], 64)
				if stateName == "" && stateCode == "" {
					continue
				}
				rec := map[string]any{"source": "hud-fhfa"}
				if stateCode != "" {
					rec["stateCode"] = stateCode
				}
				if stateName != "" {
					rec["stateName"] = stateName
				}
				if stateNum != "" {
					rec["stateNum"] = stateNum
				}
				if category != "" {
					rec["category"] = category
				}
				recs = append(recs, rec)
				rows = append(rows, []string{
					wave2dLocalFirstNonEmpty(stateCode, "-"),
					wave2dLocalFirstNonEmpty(stateName, "-"),
					wave2dLocalFirstNonEmpty(stateNum, "-"),
					wave2dLocalFirstNonEmpty(category, "-"),
				})
			}
			if len(recs) == 0 {
				return nil, false
			}
			total := len(arr)
			trunc := total > len(recs)
			title := fmt.Sprintf("HUD User States (%d of %d)", len(recs), total)
			d := &DeclarativeFormattedDoc{
				Title:     title,
				Markdown:  "# " + title + "\n\n" + formatDeclarativeGFMTable([]string{"State Code", "State Name", "State Num", "Category"}, rows),
				Records:   recs,
				Total:     wave2dLocalIntPtr(total),
				Returned:  wave2dLocalIntPtr(len(recs)),
				Truncated: wave2dLocalBoolPtr(trunc),
			}
			if trunc {
				d.NextCursor = strconv.Itoa(len(recs))
			}
			return d, true
		}

		obj := wave2dLocalMap(parsed)
		if obj == nil || waveCommonIsJSONError(obj, &wave2dLocalJSONErrorOpts) {
			return nil, false
		}
		dataVal := obj["data"]
		if dataObj := wave2dLocalMap(dataVal); dataObj != nil {
			if bd := wave2dLocalSlice(dataObj["basicdata"]); len(bd) > 0 {
				return frozenBatch30HUDFMRSeries(dataObj, bd, origURL)
			}
			return frozenBatch30HUDSingleDataObj(dataObj, origURL)
		}
		if dataArr := wave2dLocalSlice(dataVal); len(dataArr) > 0 {
			return frozenBatch30HUDFMRSeries(obj, dataArr, origURL)
		}
		if _, hasFMR := obj["Two-Bedroom"]; hasFMR {
			return frozenBatch30HUDSingleDataObj(obj, origURL)
		}
		return nil, false
	}()
	return frozenBatch30Finalize(doc, ok, wave2dLocalFinalizeOpts)
}

// 3. fhfa_hpi_json (public-records/hud-fhfa route 1)
func frozenBatch30FHFAHPIJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	doc, ok := func() (*DeclarativeFormattedDoc, bool) {
		var arr []any
		if a := wave2dLocalSlice(parsed); a != nil {
			arr = a
		} else if obj := wave2dLocalMap(parsed); obj != nil {
			if waveCommonIsJSONError(obj, &wave2dLocalJSONErrorOpts) {
				return nil, false
			}
			arr = wave2dLocalSlice(obj["data"])
		}
		if len(arr) == 0 {
			return nil, false
		}

		var recs []map[string]any
		var rows [][]string
		for _, el := range arr {
			if len(recs) >= wave2dLocalMaxRecords {
				break
			}
			m := wave2dLocalMap(el)
			if m == nil {
				continue
			}
			placeID := wave2dLocalPlain(m["place_id"], 48)
			placeName := wave2dLocalPlain(m["place_name"], 160)
			yr := wave2dLocalPlain(m["yr"], 12)
			period := wave2dLocalPlain(m["period"], 12)
			if placeID == "" && placeName == "" {
				continue
			}
			rec := map[string]any{
				"source": "hud-fhfa",
			}
			if placeID != "" {
				rec["placeId"] = placeID
			}
			if placeName != "" {
				rec["placeName"] = placeName
			}
			if yr != "" {
				rec["year"] = yr
			}
			if period != "" {
				rec["period"] = period
			}
			if hpiType := wave2dLocalPlain(m["hpi_type"], 48); hpiType != "" {
				rec["hpiType"] = hpiType
			}
			if flavor := wave2dLocalPlain(m["hpi_flavor"], 48); flavor != "" {
				rec["hpiFlavor"] = flavor
			}
			if freq := wave2dLocalPlain(m["frequency"], 32); freq != "" {
				rec["frequency"] = freq
			}
			nsaStr := "-"
			if nsa, okN := wave2dLocalParseFloat(m["index_nsa"]); okN {
				rec["indexNsa"] = nsa
				nsaStr = strconv.FormatFloat(nsa, 'f', 2, 64)
			}
			saStr := "-"
			if sa, okS := wave2dLocalParseFloat(m["index_sa"]); okS {
				rec["indexSa"] = sa
				saStr = strconv.FormatFloat(sa, 'f', 2, 64)
			}
			recs = append(recs, rec)
			rows = append(rows, []string{
				wave2dLocalFirstNonEmpty(placeName, placeID, "-"),
				wave2dLocalFirstNonEmpty(placeID, "-"),
				wave2dLocalFirstNonEmpty(yr, "-"),
				wave2dLocalFirstNonEmpty(period, "-"),
				nsaStr,
				saStr,
			})
		}
		if len(recs) == 0 {
			return nil, false
		}
		total := len(arr)
		trunc := total > len(recs)
		title := fmt.Sprintf("FHFA House Price Index (%d of %d)", len(recs), total)
		var links []string
		seen := make(map[string]bool)
		wave2dLocalAddLink(&links, seen, origURL, "")
		d := &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  "# " + title + "\n\n" + formatDeclarativeGFMTable([]string{"Place", "Place ID", "Year", "Period", "Index NSA", "Index SA"}, rows),
			Links:     links,
			Records:   recs,
			Total:     wave2dLocalIntPtr(total),
			Returned:  wave2dLocalIntPtr(len(recs)),
			Truncated: wave2dLocalBoolPtr(trunc),
		}
		if trunc {
			d.NextCursor = strconv.Itoa(len(recs))
		}
		return d, true
	}()
	return frozenBatch30Finalize(doc, ok, wave2dLocalFinalizeOpts)
}

// 4. mlb_statsapi_json (commerce-social/mlb-statsapi)
func frozenBatch30MLBTeamSide(side map[string]any) (name, score string) {
	if side == nil {
		return "", ""
	}
	if tm := wave2dSportsMap(side["team"]); tm != nil {
		name = wave2dSportsPlain(tm["name"], 120)
	}
	score = wave2dSportsPlain(side["score"], 12)
	return name, score
}

func frozenBatch30MLBJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	doc, ok := func() (*DeclarativeFormattedDoc, bool) {
		obj := wave2dSportsMap(parsed)
		if obj == nil || waveCommonIsJSONError(obj, &wave2dSportsJSONErrorOpts) {
			return nil, false
		}

		if dates := wave2dSportsSlice(obj["dates"]); dates != nil {
			var games []map[string]any
			for _, dEl := range dates {
				dm := wave2dSportsMap(dEl)
				if dm == nil {
					continue
				}
				dateStr := wave2dSportsNormalizeDate(wave2dSportsPlain(dm["date"], 32))
				for _, gEl := range wave2dSportsSlice(dm["games"]) {
					gm := wave2dSportsMap(gEl)
					if gm == nil {
						continue
					}
					gmCopy := make(map[string]any, len(gm)+1)
					for k, v := range gm {
						gmCopy[k] = v
					}
					if dateStr != "" {
						gmCopy["_date"] = dateStr
					}
					games = append(games, gmCopy)
				}
			}
			if len(games) == 0 {
				return nil, false
			}
			total := len(games)
			var recs []map[string]any
			var rows [][]string
			for _, g := range games {
				if len(recs) >= wave2dSportsMaxRecords {
					break
				}
				gamePk := wave2dSportsPlain(g["gamePk"], 24)
				dateVal := wave2dSportsFirstNonEmpty(
					wave2dSportsNormalizeDate(wave2dSportsPlain(g["officialDate"], 32)),
					wave2dSportsPlain(g["_date"], 32),
				)
				status := ""
				if sm := wave2dSportsMap(g["status"]); sm != nil {
					status = wave2dSportsPlain(sm["detailedState"], 64)
				}
				venueName := ""
				if vm := wave2dSportsMap(g["venue"]); vm != nil {
					venueName = wave2dSportsPlain(vm["name"], 120)
				}
				teamsM := wave2dSportsMap(g["teams"])
				awayName, awayScore := frozenBatch30MLBTeamSide(wave2dSportsMap(teamsM["away"]))
				homeName, homeScore := frozenBatch30MLBTeamSide(wave2dSportsMap(teamsM["home"]))
				matchup := strings.TrimSpace(awayName + " @ " + homeName)
				if matchup == "@" {
					continue
				}
				scoreStr := "-"
				if awayScore != "" && homeScore != "" {
					scoreStr = awayScore + " - " + homeScore
				}
				rec := map[string]any{
					"source":  "mlb-statsapi",
					"matchup": matchup,
				}
				if gamePk != "" {
					rec["gamePk"] = gamePk
				}
				if dateVal != "" {
					rec["date"] = dateVal
				}
				if awayName != "" {
					rec["awayTeam"] = awayName
				}
				if awayScore != "" {
					rec["awayScore"] = awayScore
				}
				if homeName != "" {
					rec["homeTeam"] = homeName
				}
				if homeScore != "" {
					rec["homeScore"] = homeScore
				}
				if status != "" {
					rec["status"] = status
				}
				if venueName != "" {
					rec["venue"] = venueName
				}
				recs = append(recs, rec)
				rows = append(rows, []string{
					wave2dSportsFirstNonEmpty(dateVal, "-"),
					matchup,
					scoreStr,
					wave2dSportsFirstNonEmpty(status, "-"),
					wave2dSportsFirstNonEmpty(venueName, "-"),
				})
			}
			if len(recs) == 0 {
				return nil, false
			}
			truncated := total > len(recs)
			title := "MLB Schedule"
			if firstDate, okD := recs[0]["date"].(string); okD && firstDate != "" {
				title = "MLB Schedule — " + firstDate
			}
			d := &DeclarativeFormattedDoc{
				Title:     title,
				Markdown:  "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + formatDeclarativeGFMTable([]string{"Date", "Matchup", "Score", "Status", "Venue"}, rows),
				Records:   recs,
				Total:     wave2dSportsIntPtr(total),
				Returned:  wave2dSportsIntPtr(len(recs)),
				Truncated: wave2dSportsBoolPtr(truncated),
			}
			if truncated {
				d.NextCursor = strconv.Itoa(len(recs))
			}
			return d, true
		}

		if teams := wave2dSportsSlice(obj["teams"]); len(teams) > 0 {
			total := len(teams)
			var recs []map[string]any
			var rows [][]string
			for _, el := range teams {
				if len(recs) >= wave2dSportsMaxRecords {
					break
				}
				tm := wave2dSportsMap(el)
				if tm == nil {
					continue
				}
				name := wave2dSportsPlain(tm["name"], 140)
				if name == "" {
					continue
				}
				abbr := wave2dSportsPlain(tm["abbreviation"], 16)
				id := wave2dSportsPlain(tm["id"], 24)
				venue := ""
				if vm := wave2dSportsMap(tm["venue"]); vm != nil {
					venue = wave2dSportsPlain(vm["name"], 120)
				}
				league := ""
				if lm := wave2dSportsMap(tm["league"]); lm != nil {
					league = wave2dSportsPlain(lm["name"], 80)
				}
				division := ""
				if dm := wave2dSportsMap(tm["division"]); dm != nil {
					division = wave2dSportsPlain(dm["name"], 80)
				}
				firstYear := wave2dSportsValidYear4(wave2dSportsPlain(tm["firstYearOfPlay"], 16))
				rec := map[string]any{
					"source": "mlb-statsapi",
					"name":   name,
				}
				if id != "" {
					rec["id"] = id
				}
				if abbr != "" {
					rec["abbreviation"] = abbr
				}
				if league != "" {
					rec["league"] = league
				}
				if division != "" {
					rec["division"] = division
				}
				if venue != "" {
					rec["venue"] = venue
				}
				if firstYear != "" {
					rec["firstYearOfPlay"] = firstYear
				}
				recs = append(recs, rec)
				rows = append(rows, []string{
					name,
					wave2dSportsFirstNonEmpty(abbr, "-"),
					wave2dSportsFirstNonEmpty(division, league, "-"),
					wave2dSportsFirstNonEmpty(venue, "-"),
					wave2dSportsFirstNonEmpty(firstYear, "-"),
				})
			}
			if len(recs) == 0 {
				return nil, false
			}
			title := "MLB Teams"
			if len(recs) == 1 {
				if n, okN := recs[0]["name"].(string); okN && n != "" {
					title = n
				}
			}
			truncated := total > len(recs)
			d := &DeclarativeFormattedDoc{
				Title:     title,
				Markdown:  "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + formatDeclarativeGFMTable([]string{"Team", "Abbr", "Division", "Venue", "Est."}, rows),
				Records:   recs,
				Total:     wave2dSportsIntPtr(total),
				Returned:  wave2dSportsIntPtr(len(recs)),
				Truncated: wave2dSportsBoolPtr(truncated),
			}
			if truncated {
				d.NextCursor = strconv.Itoa(len(recs))
			}
			return d, true
		}

		if innings := wave2dSportsSlice(obj["innings"]); innings != nil {
			teamsM := wave2dSportsMap(obj["teams"])
			awayM := wave2dSportsMap(teamsM["away"])
			homeM := wave2dSportsMap(teamsM["home"])
			if awayM == nil && homeM == nil && len(innings) == 0 {
				return nil, false
			}
			var recs []map[string]any
			var rows [][]string
			for _, el := range innings {
				if len(recs) >= wave2dSportsMaxRecords {
					break
				}
				im := wave2dSportsMap(el)
				if im == nil {
					continue
				}
				num := wave2dSportsPlain(im["num"], 12)
				awayIn := wave2dSportsMap(im["away"])
				homeIn := wave2dSportsMap(im["home"])
				ar := wave2dSportsFirstNonEmpty(wave2dSportsPlain(awayIn["runs"], 8), "-")
				hr := wave2dSportsFirstNonEmpty(wave2dSportsPlain(homeIn["runs"], 8), "-")
				rec := map[string]any{
					"source": "mlb-statsapi",
					"inning": num,
					"away":   ar,
					"home":   hr,
				}
				recs = append(recs, rec)
				rows = append(rows, []string{num, ar, hr})
			}
			awayRuns := wave2dSportsPlain(awayM["runs"], 12)
			homeRuns := wave2dSportsPlain(homeM["runs"], 12)
			awayHits := wave2dSportsPlain(awayM["hits"], 12)
			homeHits := wave2dSportsPlain(homeM["hits"], 12)
			awayErr := wave2dSportsPlain(awayM["errors"], 12)
			homeErr := wave2dSportsPlain(homeM["errors"], 12)
			curInning := wave2dSportsPlain(obj["currentInningOrdinal"], 24)
			inningState := wave2dSportsPlain(obj["inningState"], 24)

			var blocks []string
			title := "MLB Game Linescore"
			blocks = append(blocks, "# "+title)
			var bullets []string
			if curInning != "" || inningState != "" {
				bullets = append(bullets, "- **Status**: "+strings.TrimSpace(inningState+" "+curInning))
			}
			if awayRuns != "" || homeRuns != "" {
				bullets = append(bullets, fmt.Sprintf("- **Totals**: Away %s R / %s H / %s E — Home %s R / %s H / %s E",
					wave2dSportsFirstNonEmpty(awayRuns, "0"),
					wave2dSportsFirstNonEmpty(awayHits, "0"),
					wave2dSportsFirstNonEmpty(awayErr, "0"),
					wave2dSportsFirstNonEmpty(homeRuns, "0"),
					wave2dSportsFirstNonEmpty(homeHits, "0"),
					wave2dSportsFirstNonEmpty(homeErr, "0")))
			}
			if len(bullets) > 0 {
				blocks = append(blocks, strings.Join(bullets, "\n"))
			}
			if len(rows) > 0 {
				blocks = append(blocks, formatDeclarativeGFMTable([]string{"Inning", "Away", "Home"}, rows))
			}
			if len(recs) == 0 && len(bullets) == 0 {
				return nil, false
			}
			total := len(innings)
			return &DeclarativeFormattedDoc{
				Title:     title,
				Markdown:  strings.Join(blocks, "\n\n"),
				Records:   recs,
				Total:     wave2dSportsIntPtr(total),
				Returned:  wave2dSportsIntPtr(len(recs)),
				Truncated: wave2dSportsBoolPtr(total > len(recs)),
			}, true
		}

		if recordsArr := wave2dSportsSlice(obj["records"]); len(recordsArr) > 0 {
			var allRows []map[string]any
			for _, rEl := range recordsArr {
				rm := wave2dSportsMap(rEl)
				if rm == nil {
					continue
				}
				divName := ""
				if dm := wave2dSportsMap(rm["division"]); dm != nil {
					divName = wave2dSportsPlain(dm["name"], 80)
				}
				for _, trEl := range wave2dSportsSlice(rm["teamRecords"]) {
					tr := wave2dSportsMap(trEl)
					if tr == nil {
						continue
					}
					clone := make(map[string]any, len(tr)+1)
					for k, v := range tr {
						clone[k] = v
					}
					if divName != "" {
						clone["_division"] = divName
					}
					allRows = append(allRows, clone)
				}
			}
			if len(allRows) == 0 {
				return nil, false
			}
			total := len(allRows)
			var recs []map[string]any
			var rows [][]string
			for _, tr := range allRows {
				if len(recs) >= wave2dSportsMaxRecords {
					break
				}
				teamName := ""
				if tm := wave2dSportsMap(tr["team"]); tm != nil {
					teamName = wave2dSportsPlain(tm["name"], 120)
				}
				if teamName == "" {
					continue
				}
				wins := wave2dSportsPlain(tr["wins"], 12)
				losses := wave2dSportsPlain(tr["losses"], 12)
				pct := wave2dSportsPlain(tr["winningPercentage"], 16)
				gb := wave2dSportsPlain(tr["gamesBack"], 16)
				div := wave2dSportsPlain(tr["_division"], 80)
				rec := map[string]any{
					"source": "mlb-statsapi",
					"team":   teamName,
					"wins":   wins,
					"losses": losses,
				}
				if div != "" {
					rec["division"] = div
				}
				if pct != "" {
					rec["pct"] = pct
				}
				if gb != "" {
					rec["gamesBack"] = gb
				}
				recs = append(recs, rec)
				rows = append(rows, []string{
					teamName,
					wave2dSportsFirstNonEmpty(div, "-"),
					wins,
					losses,
					wave2dSportsFirstNonEmpty(pct, "-"),
					wave2dSportsFirstNonEmpty(gb, "-"),
				})
			}
			if len(recs) == 0 {
				return nil, false
			}
			truncated := total > len(recs)
			d := &DeclarativeFormattedDoc{
				Title:     "MLB Standings",
				Markdown:  "# MLB Standings\n\n" + formatDeclarativeGFMTable([]string{"Team", "Division", "W", "L", "PCT", "GB"}, rows),
				Records:   recs,
				Total:     wave2dSportsIntPtr(total),
				Returned:  wave2dSportsIntPtr(len(recs)),
				Truncated: wave2dSportsBoolPtr(truncated),
			}
			if truncated {
				d.NextCursor = strconv.Itoa(len(recs))
			}
			return d, true
		}

		if people := wave2dSportsSlice(obj["people"]); len(people) > 0 {
			total := len(people)
			var recs []map[string]any
			var rows [][]string
			for _, el := range people {
				if len(recs) >= wave2dSportsMaxRecords {
					break
				}
				pm := wave2dSportsMap(el)
				if pm == nil {
					continue
				}
				name := wave2dSportsPlain(pm["fullName"], 140)
				if name == "" {
					continue
				}
				pos := ""
				if posM := wave2dSportsMap(pm["primaryPosition"]); posM != nil {
					pos = wave2dSportsPlain(posM["abbreviation"], 16)
				}
				team := ""
				if tm := wave2dSportsMap(pm["currentTeam"]); tm != nil {
					team = wave2dSportsPlain(tm["name"], 120)
				}
				num := wave2dSportsPlain(pm["primaryNumber"], 12)
				bdate := wave2dSportsNormalizeDate(wave2dSportsPlain(pm["birthDate"], 32))
				rec := map[string]any{
					"source": "mlb-statsapi",
					"name":   name,
				}
				if pos != "" {
					rec["position"] = pos
				}
				if team != "" {
					rec["team"] = team
				}
				if num != "" {
					rec["number"] = num
				}
				if bdate != "" {
					rec["birthDate"] = bdate
				}
				recs = append(recs, rec)
				rows = append(rows, []string{
					name,
					wave2dSportsFirstNonEmpty(num, "-"),
					wave2dSportsFirstNonEmpty(pos, "-"),
					wave2dSportsFirstNonEmpty(team, "-"),
				})
			}
			if len(recs) == 0 {
				return nil, false
			}
			title := "MLB Players"
			if len(recs) == 1 {
				if n, okN := recs[0]["name"].(string); okN && n != "" {
					title = n
				}
			}
			return &DeclarativeFormattedDoc{
				Title:     title,
				Markdown:  "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + formatDeclarativeGFMTable([]string{"Player", "#", "Pos", "Team"}, rows),
				Records:   recs,
				Total:     wave2dSportsIntPtr(total),
				Returned:  wave2dSportsIntPtr(len(recs)),
				Truncated: wave2dSportsBoolPtr(total > len(recs)),
			}, true
		}

		_ = origURL
		return nil, false
	}()
	return frozenBatch30Finalize(doc, ok, wave2dSportsFinalizeOpts)
}

// 5. bls_json (public-records/bls)
func frozenBatch30BlsJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	doc, ok := func() (*DeclarativeFormattedDoc, bool) {
		obj, okO := parsed.(map[string]any)
		if !okO || waveCommonIsJSONError(obj, &wave2cEconJSONErrorOpts) {
			return nil, false
		}
		status := strings.TrimSpace(jsonScalarToString(obj["status"]))
		if !strings.EqualFold(status, "REQUEST_SUCCEEDED") {
			return nil, false
		}
		resultsObj, okRes := obj["Results"].(map[string]any)
		if !okRes || resultsObj == nil {
			return nil, false
		}
		seriesArr, okSer := resultsObj["series"].([]any)
		if !okSer || len(seriesArr) == 0 {
			return nil, false
		}

		var recs []map[string]any
		var rows [][]string
		var seriesIDs []string
		var catalogBullets []string
		totalObs := 0

		for _, sItem := range seriesArr {
			sm, okSM := sItem.(map[string]any)
			if !okSM {
				continue
			}
			sid := wave2cEconPlain(sm["seriesID"], 64)
			if sid != "" {
				seriesIDs = append(seriesIDs, sid)
			}
			if cat, okCat := sm["catalog"].(map[string]any); okCat && len(cat) > 0 {
				sTitle := wave2cEconPlain(cat["series_title"], 200)
				survey := wave2cEconPlain(cat["survey_name"], 120)
				area := wave2cEconPlain(cat["area"], 120)
				if sTitle != "" {
					catalogBullets = append(catalogBullets, fmt.Sprintf("- **%s**: %s (%s)", sid, sTitle, wave2cEconFirstNonEmpty(area, survey, "BLS")))
				}
			}
			dataArr, _ := sm["data"].([]any)
			totalObs += len(dataArr)
			for _, dItem := range dataArr {
				if len(recs) >= wave2cEconMaxRecords {
					continue
				}
				dm, okDM := dItem.(map[string]any)
				if !okDM {
					continue
				}
				yr := wave2cEconPlain(dm["year"], 16)
				per := wave2cEconPlain(dm["period"], 16)
				perName := wave2cEconPlain(dm["periodName"], 48)
				val := wave2cEconPlain(dm["value"], 64)
				latest := wave2cEconPlain(dm["latest"], 16)
				if yr == "" && val == "" {
					continue
				}
				rec := map[string]any{
					"source":   "bls",
					"seriesId": sid,
					"year":     yr,
					"period":   per,
					"value":    val,
				}
				if perName != "" {
					rec["periodName"] = perName
				}
				if latest == "true" {
					rec["latest"] = true
				}
				recs = append(recs, rec)
				rows = append(rows, []string{sid, yr, wave2cEconFirstNonEmpty(perName, per), val, latest})
			}
		}

		if len(recs) == 0 {
			return nil, false
		}
		title := "BLS Time Series Data"
		if len(seriesIDs) == 1 {
			title = fmt.Sprintf("BLS Series %s", seriesIDs[0])
		} else if len(seriesIDs) > 1 {
			title = fmt.Sprintf("BLS Series (%d series)", len(seriesIDs))
		}

		var blocks []string
		blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
		var bullets []string
		bullets = append(bullets, "- **Status**: `"+status+"`")
		if len(seriesIDs) > 0 {
			bullets = append(bullets, "- **Series**: `"+strings.Join(seriesIDs, "`, `")+"`")
		}
		bullets = append(bullets, fmt.Sprintf("- **Observations**: %d returned of %d", len(recs), totalObs))
		bullets = append(bullets, catalogBullets...)
		blocks = append(blocks, strings.Join(bullets, "\n"))
		blocks = append(blocks, "## Observations\n\n"+formatDeclarativeGFMTable([]string{"Series ID", "Year", "Period", "Value", "Latest"}, rows))

		truncated := totalObs > len(recs)
		d := &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  strings.Join(blocks, "\n\n"),
			Records:   recs,
			Total:     wave2cEconIntPtr(totalObs),
			Returned:  wave2cEconIntPtr(len(recs)),
			Truncated: wave2cEconBoolPtr(truncated),
		}
		if truncated {
			d.NextCursor = strconv.Itoa(len(recs))
		}
		return d, true
	}()
	return frozenBatch30Finalize(doc, ok, wave2cEconFinalizeOpts)
}

// 6. usda_fdc_json (research-health/usda-nass-fdc routes 0..1)
func frozenBatch30UsdaFdcList(foodsArr []any, totalHits int, origURL string) (*DeclarativeFormattedDoc, bool) {
	if len(foodsArr) == 0 {
		return nil, false
	}
	var recs []map[string]any
	var rows [][]string
	var links []string
	seen := make(map[string]bool)
	for _, item := range foodsArr {
		if len(recs) >= wave2cEconMaxRecords {
			break
		}
		m, okM := item.(map[string]any)
		if !okM {
			continue
		}
		fid := frozenBatch30EconFormatInt(m["fdcId"])
		desc := wave2cEconPlain(m["description"], 200)
		dt := wave2cEconPlain(m["dataType"], 64)
		brand := wave2cEconFirstNonEmpty(wave2cEconPlain(m["brandOwner"], 100), wave2cEconPlain(m["brandName"], 100))
		pub := wave2cEconNormalizeDate(jsonScalarToString(m["publicationDate"]))
		if fid == "" && desc == "" {
			continue
		}
		rec := map[string]any{
			"source":      "usda-fdc",
			"fdcId":       fid,
			"description": desc,
			"dataType":    dt,
		}
		if brand != "" {
			rec["brand"] = brand
		}
		if pub != "" {
			rec["publicationDate"] = pub
		}
		if fid != "" {
			u := "https://fdc.nal.usda.gov/food-details/" + fid + "/nutrients"
			rec["url"] = u
			if !seen[u] {
				seen[u] = true
				links = append(links, u)
			}
		}
		recs = append(recs, rec)
		rows = append(rows, []string{fid, desc, dt, brand, pub})
	}
	if len(recs) == 0 {
		return nil, false
	}
	title := "USDA FoodData Central Search"
	if q := frozenBatch30EconExtractQueryParam(origURL, "query", "q"); q != "" {
		title = "USDA FoodData Central: " + q
	}
	blocks := []string{
		"# " + escapeDeclMarkdownBrackets(title),
		fmt.Sprintf("- **Returned**: %d of %d foods", len(recs), totalHits),
		"## Foods\n\n" + formatDeclarativeGFMTable([]string{"FDC ID", "Description", "Data Type", "Brand", "Published"}, rows),
	}
	truncated := totalHits > len(recs)
	doc := &DeclarativeFormattedDoc{
		Title:     title,
		Markdown:  strings.Join(blocks, "\n\n"),
		Links:     links,
		Records:   recs,
		Total:     wave2cEconIntPtr(totalHits),
		Returned:  wave2cEconIntPtr(len(recs)),
		Truncated: wave2cEconBoolPtr(truncated),
	}
	if truncated {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return doc, true
}

func frozenBatch30UsdaFdcJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	doc, ok := func() (*DeclarativeFormattedDoc, bool) {
		if arr, isArr := parsed.([]any); isArr {
			return frozenBatch30UsdaFdcList(arr, len(arr), origURL)
		}
		obj, okO := parsed.(map[string]any)
		if !okO || waveCommonIsJSONError(obj, &wave2cEconJSONErrorOpts) {
			return nil, false
		}

		if foodsArr, hasFoods := obj["foods"].([]any); hasFoods {
			totalHits := len(foodsArr)
			if th, okTH := wave2cEconParseFloat(obj["totalHits"]); okTH && int(th) > totalHits {
				totalHits = int(th)
			}
			return frozenBatch30UsdaFdcList(foodsArr, totalHits, origURL)
		}

		fdcID := frozenBatch30EconFormatInt(obj["fdcId"])
		desc := wave2cEconPlain(obj["description"], 240)
		if fdcID == "" && desc == "" {
			return nil, false
		}
		dataType := wave2cEconPlain(obj["dataType"], 64)
		brandOwner := wave2cEconFirstNonEmpty(wave2cEconPlain(obj["brandOwner"], 120), wave2cEconPlain(obj["brandName"], 120))
		pubDate := wave2cEconNormalizeDate(jsonScalarToString(obj["publicationDate"]))
		serving := ""
		if ss, okSS := wave2cEconParseFloat(obj["servingSize"]); okSS && ss > 0 {
			serving = strings.TrimRight(strings.TrimRight(strconv.FormatFloat(ss, 'f', 2, 64), "0"), ".")
			if su := wave2cEconPlain(obj["servingSizeUnit"], 32); su != "" {
				serving += " " + su
			}
		}

		var recs []map[string]any
		var rows [][]string
		nutrientsArr, _ := obj["foodNutrients"].([]any)
		for _, nItem := range nutrientsArr {
			if len(recs) >= wave2cEconMaxRecords {
				break
			}
			nm, okNM := nItem.(map[string]any)
			if !okNM {
				continue
			}
			var nName, nUnit string
			if nested, okNested := nm["nutrient"].(map[string]any); okNested && nested != nil {
				nName = wave2cEconPlain(nested["name"], 120)
				nUnit = wave2cEconPlain(nested["unitName"], 32)
			} else {
				nName = wave2cEconPlain(nm["nutrientName"], 120)
				nUnit = wave2cEconPlain(nm["unitName"], 32)
			}
			amt := wave2cEconPlain(wave2cEconFirstNonEmpty(jsonScalarToString(nm["amount"]), jsonScalarToString(nm["value"])), 32)
			if nName == "" {
				continue
			}
			recs = append(recs, map[string]any{
				"source":   "usda-fdc",
				"fdcId":    fdcID,
				"nutrient": nName,
				"amount":   amt,
				"unit":     nUnit,
			})
			rows = append(rows, []string{nName, amt, nUnit})
		}
		if len(recs) == 0 {
			recs = append(recs, map[string]any{
				"source":          "usda-fdc",
				"fdcId":           fdcID,
				"description":     desc,
				"dataType":        dataType,
				"publicationDate": pubDate,
			})
		}

		title := wave2cEconFirstNonEmpty(desc, "USDA FoodData Central #"+fdcID)
		var bullets []string
		if fdcID != "" {
			bullets = append(bullets, "- **FDC ID**: `"+fdcID+"`")
		}
		if dataType != "" {
			bullets = append(bullets, "- **Data Type**: "+dataType)
		}
		if brandOwner != "" {
			bullets = append(bullets, "- **Brand**: "+brandOwner)
		}
		if pubDate != "" {
			bullets = append(bullets, "- **Published**: "+pubDate)
		}
		if serving != "" {
			bullets = append(bullets, "- **Serving Size**: "+serving)
		}
		blocks := []string{
			"# " + escapeDeclMarkdownBrackets(title),
			strings.Join(bullets, "\n"),
		}
		if len(rows) > 0 {
			blocks = append(blocks, "## Nutrients\n\n"+formatDeclarativeGFMTable([]string{"Nutrient", "Amount", "Unit"}, rows))
		}
		var links []string
		if fdcID != "" {
			links = append(links, "https://fdc.nal.usda.gov/food-details/"+fdcID+"/nutrients")
		}
		totalCount := len(nutrientsArr)
		if totalCount < len(recs) {
			totalCount = len(recs)
		}
		truncated := totalCount > len(recs)
		d := &DeclarativeFormattedDoc{
			Title:         title,
			PublishedTime: pubDate,
			Markdown:      strings.Join(blocks, "\n\n"),
			Links:         links,
			Records:       recs,
			Total:         wave2cEconIntPtr(totalCount),
			Returned:      wave2cEconIntPtr(len(recs)),
			Truncated:     wave2cEconBoolPtr(truncated),
		}
		if truncated {
			d.NextCursor = strconv.Itoa(len(recs))
		}
		return d, true
	}()
	return frozenBatch30Finalize(doc, ok, wave2cEconFinalizeOpts)
}

// 7. rxnorm_json (research-health/rxnorm-rxnav)
func frozenBatch30RxNormJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	doc, ok := func() (*DeclarativeFormattedDoc, bool) {
		obj, okO := parsed.(map[string]any)
		if !okO || waveCommonIsJSONError(obj, &wave2cHTJSONErrorOpts) {
			return nil, false
		}

		if prop, okProp := obj["properties"].(map[string]any); okProp && len(prop) > 0 {
			rxcui := wave2cHTPlain(prop["rxcui"], 32)
			name := wave2cHTPlain(prop["name"], 240)
			if rxcui == "" || name == "" {
				return nil, false
			}
			tty := wave2cHTPlain(prop["tty"], 32)
			syn := wave2cHTPlain(prop["synonym"], 200)
			lang := wave2cHTPlain(prop["language"], 16)
			sup := wave2cHTPlain(prop["suppress"], 16)
			umls := wave2cHTPlain(prop["umlscui"], 32)

			var bullets []string
			bullets = append(bullets, "- **RxCUI**: `"+rxcui+"`")
			if tty != "" {
				bullets = append(bullets, "- **Term Type (TTY)**: `"+tty+"`")
			}
			if syn != "" {
				bullets = append(bullets, "- **Synonym**: "+syn)
			}
			if lang != "" {
				bullets = append(bullets, "- **Language**: "+lang)
			}
			if sup != "" {
				bullets = append(bullets, "- **Suppress**: "+sup)
			}
			if umls != "" {
				bullets = append(bullets, "- **UMLS CUI**: `"+umls+"`")
			}
			rec := map[string]any{
				"source": "rxnorm-rxnav",
				"rxcui":  rxcui,
				"name":   name,
			}
			if tty != "" {
				rec["tty"] = tty
			}
			if umls != "" {
				rec["umlscui"] = umls
			}
			title := fmt.Sprintf("%s (RxCUI %s)", name, rxcui)
			return &DeclarativeFormattedDoc{
				Title:     title,
				Markdown:  "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + strings.Join(bullets, "\n"),
				Links:     []string{"https://rxnav.nlm.nih.gov/REST/rxcui/" + url.PathEscape(rxcui) + "/properties.json"},
				Records:   []map[string]any{rec},
				Total:     wave2cHTIntPtr(1),
				Returned:  wave2cHTIntPtr(1),
				Truncated: wave2cHTBoolPtr(false),
			}, true
		}

		if idGroup, okIG := obj["idGroup"].(map[string]any); okIG {
			idsRaw, _ := idGroup["rxnormId"].([]any)
			if len(idsRaw) == 0 {
				return nil, false
			}
			qName := wave2cHTFirstNonEmpty(wave2cHTPlain(idGroup["name"], 160), wave2cHTExtractQueryParam(origURL, "name"))
			var recs []map[string]any
			var rows [][]string
			var links []string
			for _, idItem := range idsRaw {
				if len(recs) >= wave2cHTMaxRecords {
					break
				}
				idStr := wave2cHTPlain(idItem, 32)
				if idStr == "" {
					continue
				}
				u := "https://rxnav.nlm.nih.gov/REST/rxcui/" + url.PathEscape(idStr) + "/properties.json"
				links = append(links, u)
				rec := map[string]any{
					"source": "rxnorm-rxnav",
					"rxcui":  idStr,
					"url":    u,
				}
				if qName != "" {
					rec["queryName"] = qName
				}
				recs = append(recs, rec)
				rows = append(rows, []string{idStr, wave2cHTFirstNonEmpty(qName, "-"), u})
			}
			if len(recs) == 0 {
				return nil, false
			}
			title := "RxNorm Concept Lookup"
			if qName != "" {
				title = "RxNorm Lookup: " + qName
			}
			truncated := len(idsRaw) > len(recs)
			return &DeclarativeFormattedDoc{
				Title:     title,
				Markdown:  "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + formatDeclarativeGFMTable([]string{"RxCUI", "Name", "Properties URL"}, rows),
				Links:     links,
				Records:   recs,
				Total:     wave2cHTIntPtr(len(idsRaw)),
				Returned:  wave2cHTIntPtr(len(recs)),
				Truncated: wave2cHTBoolPtr(truncated),
			}, true
		}

		if dg, okDG := obj["drugGroup"].(map[string]any); okDG {
			cGroups, _ := dg["conceptGroup"].([]any)
			var recs []map[string]any
			var rows [][]string
			var links []string
			totalProps := 0
			for _, cgItem := range cGroups {
				cg, okCG := cgItem.(map[string]any)
				if !okCG {
					continue
				}
				tty := wave2cHTPlain(cg["tty"], 32)
				props, _ := cg["conceptProperties"].([]any)
				totalProps += len(props)
				for _, pItem := range props {
					if len(recs) >= wave2cHTMaxRecords {
						continue
					}
					pm, okPM := pItem.(map[string]any)
					if !okPM {
						continue
					}
					rxcui := wave2cHTPlain(pm["rxcui"], 32)
					name := wave2cHTPlain(pm["name"], 240)
					if rxcui == "" && name == "" {
						continue
					}
					pTTY := wave2cHTFirstNonEmpty(wave2cHTPlain(pm["tty"], 32), tty)
					syn := wave2cHTPlain(pm["synonym"], 160)
					rec := map[string]any{
						"source": "rxnorm-rxnav",
						"rxcui":  rxcui,
						"name":   name,
					}
					if pTTY != "" {
						rec["tty"] = pTTY
					}
					if syn != "" {
						rec["synonym"] = syn
					}
					if rxcui != "" && len(links) < wave2cHTMaxRecords {
						u := "https://rxnav.nlm.nih.gov/REST/rxcui/" + url.PathEscape(rxcui) + "/properties.json"
						rec["url"] = u
						links = append(links, u)
					}
					recs = append(recs, rec)
					rows = append(rows, []string{wave2cHTFirstNonEmpty(rxcui, "-"), wave2cHTFirstNonEmpty(pTTY, "-"), wave2cHTFirstNonEmpty(name, "-")})
				}
			}
			if len(recs) == 0 {
				return nil, false
			}
			dgName := wave2cHTFirstNonEmpty(wave2cHTPlain(dg["name"], 160), wave2cHTExtractQueryParam(origURL, "name"))
			title := "RxNorm Drugs"
			if dgName != "" {
				title = "RxNorm Drugs: " + dgName
			}
			truncated := totalProps > len(recs)
			d := &DeclarativeFormattedDoc{
				Title:     title,
				Markdown:  "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + fmt.Sprintf("- **Concepts**: %d returned of %d\n\n", len(recs), totalProps) + formatDeclarativeGFMTable([]string{"RxCUI", "TTY", "Name"}, rows),
				Links:     links,
				Records:   recs,
				Total:     wave2cHTIntPtr(totalProps),
				Returned:  wave2cHTIntPtr(len(recs)),
				Truncated: wave2cHTBoolPtr(truncated),
			}
			if truncated {
				d.NextCursor = strconv.Itoa(len(recs))
			}
			return d, true
		}

		if ag, okAG := obj["approximateGroup"].(map[string]any); okAG {
			cands, _ := ag["candidate"].([]any)
			if len(cands) == 0 {
				return nil, false
			}
			var recs []map[string]any
			var rows [][]string
			for _, cItem := range cands {
				if len(recs) >= wave2cHTMaxRecords {
					break
				}
				cm, okCM := cItem.(map[string]any)
				if !okCM {
					continue
				}
				rxcui := wave2cHTPlain(cm["rxcui"], 32)
				name := wave2cHTPlain(cm["name"], 200)
				score := wave2cHTPlain(cm["score"], 24)
				if rxcui == "" {
					continue
				}
				recs = append(recs, map[string]any{
					"source": "rxnorm-rxnav",
					"rxcui":  rxcui,
					"name":   name,
					"score":  score,
				})
				rows = append(rows, []string{rxcui, wave2cHTFirstNonEmpty(name, "-"), wave2cHTFirstNonEmpty(score, "-")})
			}
			if len(recs) == 0 {
				return nil, false
			}
			truncated := len(cands) > len(recs)
			return &DeclarativeFormattedDoc{
				Title:     "RxNorm Approximate Matches",
				Markdown:  "# RxNorm Approximate Matches\n\n" + formatDeclarativeGFMTable([]string{"RxCUI", "Name", "Score"}, rows),
				Records:   recs,
				Total:     wave2cHTIntPtr(len(cands)),
				Returned:  wave2cHTIntPtr(len(recs)),
				Truncated: wave2cHTBoolPtr(truncated),
			}, true
		}

		return nil, false
	}()
	return frozenBatch30Finalize(doc, ok, wave2cHTFinalizeOpts)
}

// 8. fueleconomy_json (public-records/epa-fueleconomy)
func frozenBatch30FuelEconomyJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	doc, ok := func() (*DeclarativeFormattedDoc, bool) {
		obj, okO := parsed.(map[string]any)
		if !okO || waveCommonIsJSONError(obj, &wave2cHTJSONErrorOpts) {
			return nil, false
		}

		if miRaw, okMI := obj["menuItem"]; okMI && miRaw != nil {
			var items []any
			switch tv := miRaw.(type) {
			case []any:
				items = tv
			case map[string]any:
				items = []any{tv}
			}
			if len(items) == 0 {
				return nil, false
			}
			var recs []map[string]any
			var rows [][]string
			for _, it := range items {
				if len(recs) >= wave2cHTMaxRecords {
					break
				}
				m, okM := it.(map[string]any)
				if !okM {
					continue
				}
				txt := wave2cHTPlain(m["text"], 160)
				val := wave2cHTPlain(m["value"], 160)
				if txt == "" && val == "" {
					continue
				}
				recs = append(recs, map[string]any{
					"source": "epa-fueleconomy",
					"text":   txt,
					"value":  val,
				})
				rows = append(rows, []string{wave2cHTFirstNonEmpty(txt, "-"), wave2cHTFirstNonEmpty(val, "-")})
			}
			if len(recs) == 0 {
				return nil, false
			}
			truncated := len(items) > len(recs)
			return &DeclarativeFormattedDoc{
				Title:     "EPA Fuel Economy Menu Options",
				Markdown:  "# EPA Fuel Economy Menu Options\n\n" + formatDeclarativeGFMTable([]string{"Option", "Value"}, rows),
				Records:   recs,
				Total:     wave2cHTIntPtr(len(items)),
				Returned:  wave2cHTIntPtr(len(recs)),
				Truncated: wave2cHTBoolPtr(truncated),
			}, true
		}

		vehID := wave2cHTPlain(obj["id"], 32)
		makeStr := wave2cHTPlain(obj["make"], 80)
		modelStr := wave2cHTPlain(obj["model"], 160)
		if vehID == "" || makeStr == "" || modelStr == "" {
			return nil, false
		}
		yr, yrOK := frozenBatch30HTValidateYear(obj["year"])
		rec := map[string]any{
			"source": "epa-fueleconomy",
			"id":     vehID,
			"make":   makeStr,
			"model":  modelStr,
		}
		var bullets []string
		bullets = append(bullets, "- **Vehicle ID**: `"+vehID+"`")
		if yrOK {
			rec["year"] = yr
			bullets = append(bullets, fmt.Sprintf("- **Year**: %d", yr))
		}
		bullets = append(bullets, "- **Make / Model**: "+makeStr+" "+modelStr)

		if vclass := wave2cHTPlain(obj["VClass"], 120); vclass != "" {
			rec["vehicleClass"] = vclass
			bullets = append(bullets, "- **Class**: "+vclass)
		}
		if fuel := wave2cHTPlain(obj["fuelType"], 80); fuel != "" {
			rec["fuelType"] = fuel
			bullets = append(bullets, "- **Fuel Type**: "+fuel)
		}
		if drive := wave2cHTPlain(obj["drive"], 80); drive != "" {
			rec["drive"] = drive
			bullets = append(bullets, "- **Drivetrain**: "+drive)
		}
		if trany := wave2cHTPlain(obj["trany"], 80); trany != "" {
			rec["transmission"] = trany
			bullets = append(bullets, "- **Transmission**: "+trany)
		}
		if city, okC := wave2cHTParseFloat(obj["city08"]); okC && city > 0 && city <= 300 {
			rec["cityMpg"] = int(math.Round(city))
			bullets = append(bullets, fmt.Sprintf("- **City MPG/MPGe**: %d", int(math.Round(city))))
		}
		if hwy, okH := wave2cHTParseFloat(obj["highway08"]); okH && hwy > 0 && hwy <= 300 {
			rec["highwayMpg"] = int(math.Round(hwy))
			bullets = append(bullets, fmt.Sprintf("- **Highway MPG/MPGe**: %d", int(math.Round(hwy))))
		}
		if comb, okCB := wave2cHTParseFloat(obj["comb08"]); okCB && comb > 0 && comb <= 300 {
			rec["combinedMpg"] = int(math.Round(comb))
			bullets = append(bullets, fmt.Sprintf("- **Combined MPG/MPGe**: %d", int(math.Round(comb))))
		}
		if rng, okR := wave2cHTParseFloat(obj["range"]); okR && rng > 0 && rng <= 2000 {
			rec["rangeMiles"] = int(math.Round(rng))
			bullets = append(bullets, fmt.Sprintf("- **Range**: %d mi", int(math.Round(rng))))
		}
		if co2, okCO2 := wave2cHTParseFloat(obj["co2"]); okCO2 && co2 >= 0 && co2 <= 2000 {
			rec["co2GramsPerMile"] = int(math.Round(co2))
			bullets = append(bullets, fmt.Sprintf("- **Tailpipe CO2**: %d g/mi", int(math.Round(co2))))
		}

		title := fmt.Sprintf("%s %s (EPA #%s)", makeStr, modelStr, vehID)
		if yrOK {
			title = fmt.Sprintf("%d %s %s (EPA #%s)", yr, makeStr, modelStr, vehID)
		}
		_ = origURL
		return &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + strings.Join(bullets, "\n"),
			Links:     []string{"https://www.fueleconomy.gov/feg/Find.do?action=sbs&id=" + url.QueryEscape(vehID)},
			Records:   []map[string]any{rec},
			Total:     wave2cHTIntPtr(1),
			Returned:  wave2cHTIntPtr(1),
			Truncated: wave2cHTBoolPtr(false),
		}, true
	}()
	return frozenBatch30Finalize(doc, ok, wave2cHTFinalizeOpts)
}

// 9. noaa_tides_json (research-health/noaa-tides-currents)
func frozenBatch30NoaaTidesJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	doc, ok := func() (*DeclarativeFormattedDoc, bool) {
		obj, okO := parsed.(map[string]any)
		if !okO || wave2cScienceIsGenericError(obj) {
			return nil, false
		}

		if stations, hasSt := obj["stations"].([]any); hasSt && len(stations) > 0 {
			var recs []map[string]any
			var rows [][]string
			var links []string
			seen := make(map[string]bool)
			for _, item := range stations {
				if len(recs) >= wave2cScienceMaxRecords {
					break
				}
				sm, okSM := item.(map[string]any)
				if !okSM {
					continue
				}
				sid := wave2cSciencePlain(sm["id"], 32)
				name := wave2cSciencePlain(sm["name"], 160)
				state := wave2cSciencePlain(sm["state"], 32)
				shef := wave2cSciencePlain(sm["shefcode"], 32)
				if sid == "" && name == "" {
					continue
				}
				rec := map[string]any{
					"source": "noaa-tides-currents",
					"kind":   "station",
				}
				if sid != "" {
					rec["stationId"] = sid
					wave2cScienceAddLink(&links, seen, "https://tidesandcurrents.noaa.gov/stationhome.html?id="+url.QueryEscape(sid), origURL)
				}
				if name != "" {
					rec["name"] = name
				}
				if state != "" {
					rec["state"] = state
				}
				if shef != "" {
					rec["shefcode"] = shef
				}
				coordStr := "-"
				if lat, lon, okC := wave2cScienceValidateCoords(sm["lat"], sm["lng"]); okC {
					rec["lat"] = lat
					rec["lon"] = lon
					coordStr = fmt.Sprintf("%s, %s", wave2cScienceFormatCoord(lat), wave2cScienceFormatCoord(lon))
				}
				recs = append(recs, rec)
				rows = append(rows, []string{
					wave2cScienceFirstNonEmpty(sid, "-"),
					wave2cScienceFirstNonEmpty(name, "-"),
					wave2cScienceFirstNonEmpty(state, "-"),
					coordStr,
					wave2cScienceFirstNonEmpty(shef, "-"),
				})
			}
			if len(recs) == 0 {
				return nil, false
			}
			title := "NOAA CO-OPS Tide & Current Stations"
			if len(recs) == 1 {
				if n, _ := recs[0]["name"].(string); n != "" {
					sid, _ := recs[0]["stationId"].(string)
					title = fmt.Sprintf("NOAA Station %s (%s)", n, sid)
				}
			}
			blocks := []string{
				"# " + escapeDeclMarkdownBrackets(title),
				fmt.Sprintf("- **Stations**: %d of %d", len(recs), len(stations)),
				"## Stations\n\n" + formatDeclarativeGFMTable([]string{"ID", "Station", "State", "Coordinates", "SHEF"}, rows),
			}
			truncated := len(stations) > len(recs)
			d := &DeclarativeFormattedDoc{
				Title:     title,
				Markdown:  strings.Join(blocks, "\n\n"),
				Links:     links,
				Records:   recs,
				Total:     wave2cScienceIntPtr(len(stations)),
				Returned:  wave2cScienceIntPtr(len(recs)),
				Truncated: wave2cScienceBoolPtr(truncated),
			}
			if truncated {
				d.NextCursor = strconv.Itoa(len(recs))
			}
			return d, true
		}

		var dataArr []any
		isPredictions := false
		if d, okD := obj["data"].([]any); okD && len(d) > 0 {
			dataArr = d
		} else if p, okP := obj["predictions"].([]any); okP && len(p) > 0 {
			dataArr = p
			isPredictions = true
		}
		if len(dataArr) == 0 {
			return nil, false
		}

		stationID := ""
		stationName := ""
		coordStr := ""
		if meta, okM := obj["metadata"].(map[string]any); okM {
			stationID = wave2cSciencePlain(meta["id"], 32)
			stationName = wave2cSciencePlain(meta["name"], 160)
			if lat, lon, okC := wave2cScienceValidateCoords(meta["lat"], meta["lon"]); okC {
				coordStr = fmt.Sprintf("%s, %s", wave2cScienceFormatCoord(lat), wave2cScienceFormatCoord(lon))
			}
		}

		var recs []map[string]any
		var rows [][]string
		for _, item := range dataArr {
			if len(recs) >= wave2cScienceMaxRecords {
				break
			}
			m, okM := item.(map[string]any)
			if !okM {
				continue
			}
			ts := wave2cScienceNormalizeDate(jsonScalarToString(m["t"]))
			if ts == "" {
				ts = wave2cSciencePlain(m["t"], 32)
			}
			valNum, okVal := wave2cScienceParseFloat(m["v"])
			valStr := wave2cSciencePlain(m["v"], 32)
			if ts == "" || valStr == "" {
				continue
			}
			rec := map[string]any{
				"source": "noaa-tides-currents",
				"time":   ts,
				"value":  valStr,
			}
			if okVal {
				rec["numericValue"] = valNum
			}
			if stationID != "" {
				rec["stationId"] = stationID
			}
			sigmaOrType := wave2cScienceFirstNonEmpty(wave2cSciencePlain(m["type"], 16), wave2cSciencePlain(m["s"], 16))
			qual := wave2cSciencePlain(m["q"], 16)
			if sigmaOrType != "" {
				if isPredictions {
					rec["tideType"] = sigmaOrType
				} else {
					rec["sigma"] = sigmaOrType
				}
			}
			if qual != "" {
				rec["quality"] = qual
			}
			recs = append(recs, rec)
			rows = append(rows, []string{
				ts,
				valStr,
				wave2cScienceFirstNonEmpty(sigmaOrType, "-"),
				wave2cScienceFirstNonEmpty(qual, "-"),
			})
		}
		if len(recs) == 0 {
			return nil, false
		}

		title := "NOAA CO-OPS Water Levels"
		if isPredictions {
			title = "NOAA CO-OPS Tide Predictions"
		}
		if stationName != "" && stationID != "" {
			title = fmt.Sprintf("%s — %s (%s)", title, stationName, stationID)
		}
		var bullets []string
		if stationID != "" {
			bullets = append(bullets, "- **Station ID**: `"+stationID+"`")
		}
		if stationName != "" {
			bullets = append(bullets, "- **Station Name**: "+stationName)
		}
		if coordStr != "" {
			bullets = append(bullets, "- **Coordinates**: "+coordStr)
		}
		bullets = append(bullets, fmt.Sprintf("- **Readings**: %d of %d", len(recs), len(dataArr)))
		col3 := "Sigma"
		if isPredictions {
			col3 = "Type"
		}
		blocks := []string{
			"# " + escapeDeclMarkdownBrackets(title),
			strings.Join(bullets, "\n"),
			"## Observations\n\n" + formatDeclarativeGFMTable([]string{"Time", "Value", col3, "Quality"}, rows),
		}
		var links []string
		if stationID != "" {
			links = append(links, "https://tidesandcurrents.noaa.gov/stationhome.html?id="+url.QueryEscape(stationID))
		}
		truncated := len(dataArr) > len(recs)
		d := &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  strings.Join(blocks, "\n\n"),
			Links:     links,
			Records:   recs,
			Total:     wave2cScienceIntPtr(len(dataArr)),
			Returned:  wave2cScienceIntPtr(len(recs)),
			Truncated: wave2cScienceBoolPtr(truncated),
		}
		if truncated {
			d.NextCursor = strconv.Itoa(len(recs))
		}
		return d, true
	}()
	return frozenBatch30Finalize(doc, ok, wave2cScienceFinalizeOpts)
}

// 10. nps_json (public-records/nps)
func frozenBatch30NpsJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	doc, ok := func() (*DeclarativeFormattedDoc, bool) {
		obj, okO := parsed.(map[string]any)
		if !okO || wave2cScienceIsGenericError(obj) {
			return nil, false
		}
		dataArr, okData := obj["data"].([]any)
		if !okData || len(dataArr) == 0 {
			return nil, false
		}
		totalCount := len(dataArr)
		if t, okT := wave2cScienceParseFloat(obj["total"]); okT && int(t) > totalCount {
			totalCount = int(t)
		}

		var recs []map[string]any
		var rows [][]string
		var links []string
		seen := make(map[string]bool)

		for _, item := range dataArr {
			if len(recs) >= wave2cScienceMaxRecords {
				break
			}
			m, okM := item.(map[string]any)
			if !okM {
				continue
			}
			parkCode := wave2cSciencePlain(m["parkCode"], 16)
			name := wave2cScienceFirstNonEmpty(
				wave2cSciencePlain(m["fullName"], 200),
				wave2cSciencePlain(m["title"], 200),
				wave2cSciencePlain(m["name"], 200),
			)
			desig := wave2cScienceFirstNonEmpty(wave2cSciencePlain(m["designation"], 80), wave2cSciencePlain(m["category"], 80))
			states := wave2cSciencePlain(m["states"], 48)
			desc := wave2cSciencePlain(m["description"], 360)
			itemID := wave2cSciencePlain(m["id"], 64)
			if name == "" && parkCode == "" {
				continue
			}
			rec := map[string]any{
				"source": "nps",
			}
			if itemID != "" {
				rec["id"] = itemID
			}
			if parkCode != "" {
				rec["parkCode"] = parkCode
			}
			if name != "" {
				rec["name"] = name
			}
			if desig != "" {
				rec["designation"] = desig
			}
			if states != "" {
				rec["states"] = states
			}
			if desc != "" && len(dataArr) <= 3 {
				rec["description"] = desc
			}
			if lat, lon, okC := wave2cScienceValidateCoords(m["latitude"], m["longitude"]); okC {
				rec["lat"] = lat
				rec["lon"] = lon
			} else if ll := strings.ToLower(jsonScalarToString(m["latLong"])); ll != "" {
				if match := wave2cScienceRxLatLonPair.FindStringSubmatch(ll); len(match) == 3 {
					if lat, lon, okC2 := wave2cScienceValidateCoords(match[1], match[2]); okC2 {
						rec["lat"] = lat
						rec["lon"] = lon
					}
				}
			}
			if u := SanitizeSchemaHTTPSURL(jsonScalarToString(m["url"]), origURL); u != "" {
				rec["url"] = u
				wave2cScienceAddLink(&links, seen, u, origURL)
			}
			recs = append(recs, rec)
			rows = append(rows, []string{
				wave2cScienceFirstNonEmpty(parkCode, "-"),
				wave2cScienceFirstNonEmpty(name, "-"),
				wave2cScienceFirstNonEmpty(desig, "-"),
				wave2cScienceFirstNonEmpty(states, "-"),
			})
		}
		if len(recs) == 0 {
			return nil, false
		}

		title := "National Park Service Results"
		if len(recs) == 1 {
			if n, _ := recs[0]["name"].(string); n != "" {
				title = n
			}
		}
		blocks := []string{
			"# " + escapeDeclMarkdownBrackets(title),
			fmt.Sprintf("- **Returned**: %d of %d records", len(recs), totalCount),
			"## Parks & Records\n\n" + formatDeclarativeGFMTable([]string{"Park Code", "Name", "Designation", "States"}, rows),
		}
		if len(dataArr) == 1 {
			if m0, ok0 := dataArr[0].(map[string]any); ok0 {
				if desc := wave2cSciencePlain(m0["description"], 1200); desc != "" {
					blocks = append(blocks, "## Description\n\n"+escapeDeclMarkdownBrackets(desc))
				}
			}
		}
		truncated := totalCount > len(recs)
		d := &DeclarativeFormattedDoc{
			Title:     title,
			Markdown:  strings.Join(blocks, "\n\n"),
			Links:     links,
			Records:   recs,
			Total:     wave2cScienceIntPtr(totalCount),
			Returned:  wave2cScienceIntPtr(len(recs)),
			Truncated: wave2cScienceBoolPtr(truncated),
		}
		if truncated {
			d.NextCursor = strconv.Itoa(len(recs))
		}
		return d, true
	}()
	return frozenBatch30Finalize(doc, ok, wave2cScienceFinalizeOpts)
}

func runBatch30FilteredOrigURLJSONDiffFuzz(
	t *testing.T,
	adapterID, adapterDir string,
	seed int64,
	trials int,
	urlFilter func(string) bool,
	legacyFn func(any, string) (*DeclarativeFormattedDoc, bool),
	acceptDiff func(rawJSON, inURL string, wantOK bool, wantDoc *DeclarativeFormattedDoc, gotOK bool, gotDoc *DeclarativeFormattedDoc) bool,
) {
	t.Helper()
	manifest := loadBatch26Manifest(t, adapterID)
	fixDir := filepath.Join("adapters", filepath.FromSlash(adapterDir), "fixtures")
	entries, err := os.ReadDir(fixDir)
	if err != nil {
		t.Fatalf("read fixtures %s: %v", fixDir, err)
	}
	type seedCase struct {
		inURL  string
		parsed any
	}
	var seeds []seedCase
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") || isLegacyDefectFixture(filepath.Join(fixDir, e.Name())) {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(fixDir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		var fx struct {
			Mode        string `json:"mode"`
			InputURL    string `json:"inputUrl"`
			MockPayload string `json:"mockPayload"`
		}
		if err := json.Unmarshal(raw, &fx); err != nil || fx.Mode != "twin" {
			continue
		}
		if urlFilter != nil && !urlFilter(fx.InputURL) {
			continue
		}
		if p, ok := decodeJSONWithNumbers([]byte(fx.MockPayload)); ok {
			seeds = append(seeds, seedCase{inURL: fx.InputURL, parsed: p})
		}
	}
	if len(seeds) == 0 {
		t.Fatalf("%s: no matching JSON twin fixture seeds", adapterDir)
	}
	if extractRaceSlowdown > 1 {
		trials = max(250, trials/extractRaceSlowdown)
	}
	rng := rand.New(rand.NewSource(seed))
	accepted := 0
	for i := 0; i < trials; i++ {
		sc := seeds[i%len(seeds)]
		mut := diffFuzzMutateJSON(rng, sc.parsed, 0)
		if rng.Intn(3) == 0 {
			mut = diffFuzzMutateJSON(rng, mut, 0)
		}
		payloadBytes, err := json.Marshal(mut)
		if err != nil {
			continue
		}
		payload := string(payloadBytes)
		reparsed, okDec := decodeJSONWithNumbers(payloadBytes)
		if !okDec {
			continue
		}
		u, err := url.Parse(sc.inURL)
		if err != nil {
			t.Fatal(err)
		}
		host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
		rawParts := splitNonEmptyEscapedSegments(u.EscapedPath())
		tw, okTw := resolveManifestTwinOnParsedURL(manifest, u, host, rawParts, DeclarativeResolveOptions{})
		if !okTw || tw == nil {
			t.Fatalf("resolveManifestTwinOnParsedURL(%s) failed", sc.inURL)
		}
		wantDoc, wantOK := legacyFn(reparsed, sc.inURL)
		gotDoc, gotOK := tw.Format(payload)
		if wantOK {
			accepted++
		}
		if wantOK != gotOK {
			if acceptDiff != nil && acceptDiff(payload, sc.inURL, wantOK, wantDoc, gotOK, gotDoc) {
				continue
			}
			t.Fatalf("%s trial %d (%s): legacy ok=%v (doc=%+v) != dslV2 ok=%v (doc=%+v)\npayload: %s",
				adapterDir, i, sc.inURL, wantOK, wantDoc, gotOK, gotDoc, payload)
		}
		if !wantOK {
			continue
		}
		wb, _ := json.Marshal(wantDoc)
		gb, _ := json.Marshal(gotDoc)
		if !bytes.Equal(wb, gb) {
			if acceptDiff != nil && acceptDiff(payload, sc.inURL, wantOK, wantDoc, gotOK, gotDoc) {
				continue
			}
			t.Fatalf("%s trial %d (%s): doc mismatch\nlegacy: %s\ndslV2:  %s\npayload: %s",
				adapterDir, i, sc.inURL, wb, gb, payload)
		}
	}
	if accepted == 0 {
		t.Fatalf("%s: 0/%d mutated payloads accepted", adapterDir, trials)
	}
}

func TestBatch30TicketmasterDiffFuzzParity(t *testing.T) {
	runBatch30FilteredOrigURLJSONDiffFuzz(t, "ticketmaster-discovery", "commerce-social/ticketmaster-discovery", 3001, 1500, nil,
		frozenBatch30TicketmasterJSON, acceptBatch29DSLSecurityAndDedup)
}

func TestBatch30HUDUserDiffFuzzParity(t *testing.T) {
	runBatch30FilteredOrigURLJSONDiffFuzz(t, "hud-fhfa", "public-records/hud-fhfa", 3002, 1500,
		func(u string) bool { return strings.Contains(u, "huduser.gov") },
		frozenBatch30HUDUserJSON, acceptBatch29DSLSecurityAndDedup)
}

func TestBatch30FHFAHPIDiffFuzzParity(t *testing.T) {
	runBatch30FilteredOrigURLJSONDiffFuzz(t, "hud-fhfa", "public-records/hud-fhfa", 3003, 1500,
		func(u string) bool { return strings.Contains(u, "fhfa.gov") && strings.HasSuffix(u, ".json") },
		frozenBatch30FHFAHPIJSON, acceptBatch29DSLSecurityAndDedup)
}

func TestBatch30MLBStatsAPIDiffFuzzParity(t *testing.T) {
	runBatch30FilteredOrigURLJSONDiffFuzz(t, "mlb-statsapi", "commerce-social/mlb-statsapi", 3004, 1500, nil,
		frozenBatch30MLBJSON, acceptBatch29DSLSecurityAndDedup)
}

func TestBatch30BLSDiffFuzzParity(t *testing.T) {
	runBatch30FilteredOrigURLJSONDiffFuzz(t, "bls", "public-records/bls", 3005, 1500, nil,
		frozenBatch30BlsJSON, acceptBatch29DSLSecurityAndDedup)
}

func TestBatch30USDAFDCDiffFuzzParity(t *testing.T) {
	runBatch30FilteredOrigURLJSONDiffFuzz(t, "usda-nass-fdc", "research-health/usda-nass-fdc", 3006, 1500,
		func(u string) bool { return strings.Contains(u, "api.nal.usda.gov") },
		frozenBatch30UsdaFdcJSON, acceptBatch29DSLSecurityAndDedup)
}

func TestBatch30RxNormDiffFuzzParity(t *testing.T) {
	runBatch30FilteredOrigURLJSONDiffFuzz(t, "rxnorm-rxnav", "research-health/rxnorm-rxnav", 3007, 1500, nil,
		frozenBatch30RxNormJSON, acceptBatch29DSLSecurityAndDedup)
}

func TestBatch30FuelEconomyDiffFuzzParity(t *testing.T) {
	runBatch30FilteredOrigURLJSONDiffFuzz(t, "epa-fueleconomy", "public-records/epa-fueleconomy", 3008, 1500, nil,
		frozenBatch30FuelEconomyJSON, acceptBatch29DSLSecurityAndDedup)
}

func TestBatch30NOAATidesDiffFuzzParity(t *testing.T) {
	runBatch30FilteredOrigURLJSONDiffFuzz(t, "noaa-tides-currents", "research-health/noaa-tides-currents", 3009, 1500, nil,
		frozenBatch30NoaaTidesJSON, acceptBatch29DSLSecurityAndDedup)
}

func TestBatch30NPSDiffFuzzParity(t *testing.T) {
	runBatch30FilteredOrigURLJSONDiffFuzz(t, "nps", "public-records/nps", 3010, 1500, nil,
		frozenBatch30NpsJSON, acceptBatch29DSLSecurityAndDedup)
}
